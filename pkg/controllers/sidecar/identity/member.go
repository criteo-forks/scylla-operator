package identity

import (
	"context"
	"fmt"
	"time"

	"github.com/pkg/errors"
	v1 "github.com/scylladb/scylla-operator/pkg/api/v1"
	"github.com/scylladb/scylla-operator/pkg/cmd/scylla-operator/options"
	"github.com/scylladb/scylla-operator/pkg/controllers/cluster/resource"
	"github.com/scylladb/scylla-operator/pkg/naming"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// Member encapsulates the identity for a single member
// of a Scylla Cluster.
type Member struct {
	// Name of the Pod
	Name string
	// Namespace of the Pod
	Namespace string
	// IP of the Pod, used as listen and broadcast address
	IP            string
	Rack          string
	Datacenter    string
	Cluster       string
	ServiceLabels map[string]string
}

func Retrieve(ctx context.Context, name, namespace string, kubeclient kubernetes.Interface) (*Member, error) {
	// Get the member's service
	var memberService *corev1.Service
	var err error
	const maxRetryCount = 5
	for retryCount := 0; ; retryCount++ {
		memberService, err = kubeclient.CoreV1().Services(namespace).Get(ctx, name, metav1.GetOptions{})
		if err == nil {
			break
		}
		if retryCount > maxRetryCount {
			return nil, errors.Wrap(err, "failed to get memberservice")
		}
		time.Sleep(500 * time.Millisecond)
	}

	// criteo: wait for pod to have advertized its ip
	var pod *corev1.Pod
	for retryCount := 0; ; retryCount++ {
		pod, err = kubeclient.CoreV1().Pods(namespace).Get(ctx, name, metav1.GetOptions{})
		if err == nil && pod.Status.PodIP != "" {
			break
		}
		if retryCount > maxRetryCount {
			if err != nil {
				return nil, errors.Wrap(err, "failed to get pod")
			}
			return nil, errors.Errorf("pod %s has no IP", name)
		}
		time.Sleep(500 * time.Millisecond)
	}

	rack := pod.Labels[naming.RackNameLabel]
	if snitchRack, ok := pod.Labels[naming.SnitchRackLabel]; ok {
		// The snitch-rack label wins whatever RACK_FROM_NODE says, and the node is not read.
		if snitchRack == "" {
			return nil, errors.Errorf("pod label %s is set but empty", naming.SnitchRackLabel)
		}
		rack = snitchRack
	} else if options.GetSidecarOptions().RackFromNode {
		node, err := kubeclient.CoreV1().Nodes().Get(ctx, pod.Spec.NodeName, metav1.GetOptions{})
		if err != nil {
			return nil, errors.Wrap(err, "failed to get node")
		}
		var ok bool
		rack, ok = node.Labels[naming.RackNameLabel]
		if !ok {
			return nil, errors.Errorf("failed to get rack name from label %s", naming.RackNameLabel)
		}
	}

	return &Member{
		Name:          name,
		Namespace:     namespace,
		IP:            pod.Status.PodIP,
		Rack:          rack,
		Datacenter:    pod.Labels[naming.DatacenterNameLabel],
		Cluster:       pod.Labels[naming.ClusterNameLabel],
		ServiceLabels: memberService.Labels,
	}, nil
}

func (m *Member) GetSeeds(ctx context.Context, kubeClient kubernetes.Interface, cluster *v1.ScyllaCluster) ([]string, error) {
	var services *corev1.ServiceList
	var err error

	sel := fmt.Sprintf("%s,%s=%s", naming.SeedLabel, naming.ClusterNameLabel, m.Cluster)

	// If the cluster is a multi DC cluster, not the initial cluster and is still bootstraping
	// we only take multi dc seeds service to ensure cluster will not bootstrap without joining the multi DC cluster seeds
	if cluster.Spec.MultiDcCluster.Enabled() && cluster.Status.Bootstrap != naming.BoostrapFinished && !cluster.Spec.MultiDcCluster.InitCluster {
		sel = fmt.Sprintf("%s=%s,%s=%s", naming.MultiDcSeedLabel, naming.LabelValueTrue, naming.ClusterNameLabel, m.Cluster)
	}

	const maxRetryCount = 5
	for retryCount := 0; ; retryCount++ {
		services, err = kubeClient.CoreV1().Services(m.Namespace).List(ctx, metav1.ListOptions{LabelSelector: sel})
		if err == nil && len(services.Items) > 0 {
			break
		}
		if retryCount > 5 {
			return nil, errors.New(fmt.Sprintf("failed to get seeds, error: %+v, len(services): %d", err, len(services.Items)))
		}
		time.Sleep(1000 * time.Millisecond)
	}

	seeds := []string{}
	for _, svc := range services.Items {
		seedIp, err := resource.GetIpFromService(&svc, cluster)
		if err != nil {
			return nil, err
		}
		seeds = append(seeds, seedIp)
	}
	return seeds, nil
}
