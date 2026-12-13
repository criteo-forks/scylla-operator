// Copyright (C) 2026 ScyllaDB

// Package namespaced runs the cluster controller restricted to one namespace,
// as with --watch-namespace. It needs its own test binary: the manager cache
// is set when the test environment starts.
package namespaced

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/go-logr/zapr"
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	"github.com/pkg/errors"
	"github.com/scylladb/go-log"
	scyllav1 "github.com/scylladb/scylla-operator/pkg/api/v1"
	"github.com/scylladb/scylla-operator/pkg/cmd/scylla-operator/options"
	"github.com/scylladb/scylla-operator/pkg/controllers/cluster"
	"github.com/scylladb/scylla-operator/pkg/naming"
	"github.com/scylladb/scylla-operator/pkg/test/integration"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
)

const (
	watchedNamespace   = "watched"
	unwatchedNamespace = "unwatched"

	retryInterval = 200 * time.Millisecond
	timeout       = 60 * time.Second
	// How long the unwatched namespace is observed after the watched one was reconciled.
	unwatchedWait = 5 * time.Second
)

var testEnv *integration.TestEnvironment

func TestMain(m *testing.M) {
	ctx := log.WithNewTraceID(context.Background())
	logger, _ := log.NewProduction(log.Config{
		Level: zap.NewAtomicLevelAt(zapcore.DebugLevel),
	})
	zlogger, _ := zap.NewDevelopment()
	ctrl.SetLogger(zapr.NewLogger(zlogger))

	opts := options.GetOperatorOptions()
	opts.Image = "scylladb/scylla-operator:latest"
	opts.WatchNamespace = watchedNamespace

	var err error
	testEnv, err = integration.NewTestEnvironment(logger.Named("env"),
		integration.WithPollRetryInterval(retryInterval),
		integration.WithPollTimeout(timeout),
		integration.WithCacheOptions(opts.CacheOptions()),
	)
	if err != nil {
		panic(err)
	}

	go func() {
		if err := testEnv.StartManager(ctx); err != nil {
			panic(fmt.Sprintf("Failed to start the envtest manager: %v", err))
		}
	}()

	reconciler, err := cluster.New(ctx, testEnv.Manager, logger)
	if err != nil {
		panic(errors.Wrap(err, "create cluster reconciler"))
	}
	if err := reconciler.SetupWithManager(testEnv.Manager); err != nil {
		panic(errors.Wrap(err, "setup cluster reconciler"))
	}

	code := m.Run()

	if err := testEnv.Stop(); err != nil {
		panic(fmt.Sprintf("Failed to stop the envtest: %v", err))
	}
	opts.Image = ""
	opts.WatchNamespace = ""

	os.Exit(code)
}

// The ginkgo suite accepts the -ginkgo.* flags make test-integration passes to every package.
func TestNamespaced(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Namespaced Controller Suite")
}

var _ = Describe("Cluster controller watching one namespace", func() {
	It("only reconciles the ScyllaClusters of the watched namespace", func() {
		ctx := context.Background()

		// The manager client only caches the watched namespace: read and write through the API server.
		kubeClient := testEnv.KubeClient
		for _, name := range []string{watchedNamespace, unwatchedNamespace} {
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
			_, err := kubeClient.CoreV1().Namespaces().Create(ctx, ns, metav1.CreateOptions{})
			if !apierrors.IsAlreadyExists(err) {
				Expect(err).NotTo(HaveOccurred())
			}
		}

		watched := testEnv.SingleRackCluster(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: watchedNamespace}})
		unwatched := testEnv.SingleRackCluster(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: unwatchedNamespace}})
		for _, sc := range []*scyllav1.ScyllaCluster{watched, unwatched} {
			Expect(testEnv.Create(ctx, sc)).To(Succeed())
		}

		rack := watched.Spec.Datacenter.Racks[0]
		Eventually(func() error {
			_, err := kubeClient.AppsV1().StatefulSets(watchedNamespace).Get(ctx, naming.StatefulSetNameForRack(rack, watched), metav1.GetOptions{})
			return err
		}, timeout, retryInterval).Should(Succeed(), "the StatefulSet of the watched ScyllaCluster is created")

		Consistently(func() ([]string, error) {
			list, err := kubeClient.AppsV1().StatefulSets(unwatchedNamespace).List(ctx, metav1.ListOptions{})
			if err != nil {
				return nil, err
			}
			var names []string
			for _, sts := range list.Items {
				names = append(names, sts.Name)
			}
			return names, nil
		}, unwatchedWait, retryInterval).Should(BeEmpty(), "no StatefulSet is created in the unwatched namespace")
	})
})
