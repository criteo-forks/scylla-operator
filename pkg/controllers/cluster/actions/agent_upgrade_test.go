package actions

import (
	"context"
	"testing"

	"github.com/scylladb/go-log"
	scyllav1 "github.com/scylladb/scylla-operator/pkg/api/v1"
	"github.com/scylladb/scylla-operator/pkg/controllers/cluster/resource"
	"github.com/scylladb/scylla-operator/pkg/controllers/cluster/util"
	"github.com/scylladb/scylla-operator/pkg/naming"
	"github.com/scylladb/scylla-operator/pkg/test/unit"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/record"
	crfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const (
	testAgentRepo   = "agent-repo"
	testOldAgentTag = "2.3.0-old"
	testNewAgentTag = "2.3.0-new"
	testNewVersion  = "2.3.2"
)

func testLogger() log.Logger {
	l, _ := log.NewProduction(log.Config{Level: zap.NewAtomicLevelAt(zapcore.DebugLevel)})
	return l
}

// newAgentTestCluster returns a cluster whose racks run the old agent image,
// and their StatefulSets.
func newAgentTestCluster(members ...int32) (*scyllav1.ScyllaCluster, []*appsv1.StatefulSet) {
	c := unit.NewMultiRackCluster(members...)
	c.Spec.AgentRepository = util.RefFromString(testAgentRepo)
	c.Spec.AgentVersion = util.RefFromString(testOldAgentTag)
	var stss []*appsv1.StatefulSet
	for _, r := range c.Spec.Datacenter.Racks {
		stss = append(stss, resource.StatefulSetForRack(r, c, "sidecar"))
	}
	return c, stss
}

func image(t *testing.T, sts *appsv1.StatefulSet, container string) string {
	t.Helper()
	idx, err := naming.FindContainerWithName(sts.Spec.Template.Spec.Containers, container)
	if err != nil {
		t.Fatal(err)
	}
	return sts.Spec.Template.Spec.Containers[idx].Image
}

// assertOnlyImagesChanged fails if the pod template changed beyond container images.
func assertOnlyImagesChanged(t *testing.T, before, after *appsv1.StatefulSet) {
	t.Helper()
	b, a := before.Spec.Template.DeepCopy(), after.Spec.Template.DeepCopy()
	for _, tpl := range []*corev1.PodTemplateSpec{a, b} {
		for i := range tpl.Spec.Containers {
			tpl.Spec.Containers[i].Image = ""
		}
	}
	if !apiequality.Semantic.DeepEqual(a, b) {
		t.Fatal("pod template changed beyond container images")
	}
}

func getSts(t *testing.T, kubeClient *fake.Clientset, sts *appsv1.StatefulSet) *appsv1.StatefulSet {
	t.Helper()
	got, err := kubeClient.AppsV1().StatefulSets(sts.Namespace).Get(context.Background(), sts.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestAgentUpgradeAction(t *testing.T) {
	ctx := context.Background()

	t.Run("agent-only change updates the first rack, agent image only", func(t *testing.T) {
		c, stss := newAgentTestCluster(1, 1)
		kubeClient := fake.NewSimpleClientset(stss[0].DeepCopy(), stss[1].DeepCopy())
		c.Spec.AgentVersion = util.RefFromString(testNewAgentTag)

		if err := NewAgentUpgrade(c, testAgentRepo+":"+testNewAgentTag, testLogger()).Execute(ctx, &State{kubeclient: kubeClient}); err != nil {
			t.Fatal(err)
		}

		first := getSts(t, kubeClient, stss[0])
		if got, want := image(t, first, naming.ScyllaManagerAgentContainerName), testAgentRepo+":"+testNewAgentTag; got != want {
			t.Errorf("rack 0 agent image = %s, expected %s", got, want)
		}
		if got, want := image(t, first, naming.ScyllaContainerName), image(t, stss[0], naming.ScyllaContainerName); got != want {
			t.Errorf("rack 0 scylla image = %s, expected it unchanged (%s)", got, want)
		}
		assertOnlyImagesChanged(t, stss[0], first)
		// One rack per Execute: the second waits until the first is ready.
		if second := getSts(t, kubeClient, stss[1]); !apiequality.Semantic.DeepEqual(second.Spec, stss[1].Spec) {
			t.Error("rack 1 changed in the same Execute")
		}
	})

	t.Run("rack with a pending scylla version change is left to the version upgrade", func(t *testing.T) {
		c, stss := newAgentTestCluster(1, 1)
		kubeClient := fake.NewSimpleClientset(stss[0].DeepCopy(), stss[1].DeepCopy())
		c.Spec.Version = testNewVersion
		c.Spec.AgentVersion = util.RefFromString(testNewAgentTag)

		if err := NewAgentUpgrade(c, testAgentRepo+":"+testNewAgentTag, testLogger()).Execute(ctx, &State{kubeclient: kubeClient}); err != nil {
			t.Fatal(err)
		}
		for i, sts := range stss {
			if got := getSts(t, kubeClient, sts); !apiequality.Semantic.DeepEqual(got.Spec, sts.Spec) {
				t.Errorf("rack %d changed although its scylla version change is pending", i)
			}
		}
	})
}

// Bumping Scylla and the agent together: the patch version upgrade sets both
// images in one patch, so each pod restarts once.
func TestPatchUpgradeCarriesAgentImage(t *testing.T) {
	ctx := context.Background()
	c, stss := newAgentTestCluster(1)
	sts := stss[0]
	c.Spec.Version = testNewVersion
	c.Spec.AgentVersion = util.RefFromString(testNewAgentTag)

	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	kubeClient := fake.NewSimpleClientset(sts.DeepCopy())
	a := NewClusterVersionUpgradeAction(c, testLogger())
	a.cc = crfake.NewClientBuilder().WithScheme(scheme).WithObjects(sts.DeepCopy()).Build()
	a.kubeClient = kubeClient
	a.recorder = record.NewFakeRecorder(10)

	if err := a.patchUpgrade(ctx); err != nil {
		t.Fatal(err)
	}

	got := getSts(t, kubeClient, sts)
	if img, want := image(t, got, naming.ScyllaContainerName), "repo:"+testNewVersion; img != want {
		t.Errorf("scylla image = %s, expected %s", img, want)
	}
	if img, want := image(t, got, naming.ScyllaManagerAgentContainerName), testAgentRepo+":"+testNewAgentTag; img != want {
		t.Errorf("agent image = %s, expected %s", img, want)
	}
	assertOnlyImagesChanged(t, sts, got)
}
