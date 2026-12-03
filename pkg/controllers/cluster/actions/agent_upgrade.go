package actions

import (
	"github.com/pkg/errors"
	"github.com/scylladb/go-log"
	scyllav1 "github.com/scylladb/scylla-operator/pkg/api/v1"
	"github.com/scylladb/scylla-operator/pkg/controllers/cluster/resource"
	"github.com/scylladb/scylla-operator/pkg/naming"
	appsv1 "k8s.io/api/apps/v1"
)

const (
	AgentVersionUpgradeAction = "agent-upgrade"
)

// AgentUpgrade is the SidecarUpgrade counterpart for the Scylla Manager Agent
// container: it rolls a new agent image (spec.agentRepository /
// spec.agentVersion) out to existing racks, one rack at a time.
//
// The agent image is otherwise only set when a rack StatefulSet is created, so
// without this action an agent-only change never reaches running clusters.
//
// A rack whose Scylla version change is still pending is left to the version
// upgrade, which sets both images in one patch: changing the two images in
// separate pod-template revisions would restart every pod twice.
type AgentUpgrade struct {
	cluster    *scyllav1.ScyllaCluster
	agentImage string
}

func (a *AgentUpgrade) RackUpdated(_ scyllav1.RackSpec, sts *appsv1.StatefulSet) (bool, error) {
	scyllaVersion, err := naming.ScyllaVersion(sts.Spec.Template.Spec.Containers)
	if err != nil {
		return false, errors.Wrap(err, "get scylla container version")
	}
	if scyllaVersion != a.cluster.Spec.Version {
		// A Scylla upgrade is pending on this rack: patchUpgrade will set the
		// agent image in the same patch, so report the rack as done here.
		// Agent-only changes (Scylla version unchanged) go past this check.
		return true, nil
	}

	agentIdx, err := naming.FindScyllaManagerAgentContainer(sts.Spec.Template.Spec.Containers)
	if err != nil {
		return false, errors.Wrap(err, "find agent container in pod")
	}

	return sts.Spec.Template.Spec.Containers[agentIdx].Image == a.agentImage, nil
}

func (a *AgentUpgrade) Update(_ scyllav1.RackSpec, sts *appsv1.StatefulSet) error {
	agentIdx, err := naming.FindScyllaManagerAgentContainer(sts.Spec.Template.Spec.Containers)
	if err != nil {
		return errors.Wrap(err, "find agent container in existing sts")
	}

	sts.Spec.Template.Spec.Containers[agentIdx].Image = a.agentImage
	return nil
}

func NewAgentUpgrade(c *scyllav1.ScyllaCluster, agentImage string, l log.Logger) *rackSynchronizedAction {
	return &rackSynchronizedAction{
		subAction: &AgentUpgrade{
			cluster:    c,
			agentImage: agentImage,
		},
		cluster: c,
		logger:  l,
	}
}

func (a *AgentUpgrade) Name() string {
	return AgentVersionUpgradeAction
}

// desiredAgentImage returns the agent image a rack StatefulSet built from the
// current spec would run. The sidecar image does not affect the agent
// container, so none is passed.
func desiredAgentImage(rack scyllav1.RackSpec, c *scyllav1.ScyllaCluster) (string, error) {
	containers := resource.StatefulSetForRack(rack, c, "").Spec.Template.Spec.Containers
	agentIdx, err := naming.FindScyllaManagerAgentContainer(containers)
	if err != nil {
		return "", errors.Wrap(err, "find agent container in desired sts")
	}
	return containers[agentIdx].Image, nil
}
