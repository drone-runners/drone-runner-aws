package nomad

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/drone-runners/drone-runner-aws/app/drivers"
	"github.com/drone-runners/drone-runner-aws/types"
)

// resourceJobIDPrefix is the job ID prefix of resource jobs; see getResourceJobID.
var resourceJobIDPrefix = getResourceJobID("")

// resourceJobMeta copies the VM labels into resource job meta. Returns nil when
// there are no labels so the job definition is unchanged.
func resourceJobMeta(vmLabels map[string]string) map[string]string {
	if len(vmLabels) == 0 {
		return nil
	}
	meta := make(map[string]string, len(vmLabels))
	for k, v := range vmLabels {
		meta[k] = v
	}
	return meta
}

// List returns VMs whose resource job meta contains every label. A VM is
// represented by its resource job (init_job_resources_<vm>), which stays alive
// until the VM is destroyed. Jobs that are stopped, dead, or not yet placed on
// a node are skipped: Destroy needs the node ID to schedule the destroy job.
func (p *config) List(ctx context.Context, labels map[string]string) ([]*types.Instance, error) {
	if len(labels) == 0 {
		return nil, drivers.ErrListFilterRequired
	}

	q := (&api.QueryOptions{Prefix: resourceJobIDPrefix}).WithContext(ctx)
	stubs, _, err := p.client.Jobs().ListOptions(&api.JobListOptions{Fields: &api.JobListFields{Meta: true}}, q)
	if err != nil {
		return nil, fmt.Errorf("nomad: list jobs: %w", err)
	}

	var instances []*types.Instance
	for _, stub := range stubs {
		if stub == nil || stub.Stop || Status(stub.Status) == Dead {
			continue
		}
		if !strings.HasPrefix(stub.ID, resourceJobIDPrefix) {
			continue
		}
		if stub.Meta == nil {
			// Servers that predate meta=true on /v1/jobs omit Meta; read it from the job.
			meta, err := p.resourceJobMeta(ctx, stub.ID)
			if isNotFound(err) {
				continue // purged since the list call
			}
			if err != nil {
				return nil, fmt.Errorf("nomad: read job %s: %w", stub.ID, err)
			}
			stub.Meta = meta
		}
		if !drivers.MatchLabels(stub.Meta, labels) {
			continue
		}
		nodeID, err := p.resourceJobNodeID(ctx, stub.ID)
		if err != nil {
			return nil, fmt.Errorf("nomad: list allocations for job %s: %w", stub.ID, err)
		}
		if nodeID == "" {
			continue
		}
		instances = append(instances, listedJob(stub, nodeID))
	}
	return instances, nil
}

// resourceJobMeta fetches the meta of a single job.
func (p *config) resourceJobMeta(ctx context.Context, jobID string) (map[string]string, error) {
	job, _, err := p.client.Jobs().Info(jobID, (&api.QueryOptions{}).WithContext(ctx))
	if err != nil {
		return nil, err
	}
	return job.Meta, nil
}

// isNotFound reports whether err is a 404 from the Nomad API, which has no typed
// error for it in the vendored client.
func isNotFound(err error) bool {
	return err != nil && strings.Contains(err.Error(), "response code: 404")
}

// resourceJobNodeID returns the node the resource job is placed on, preferring
// a running allocation. Returns "" when the job has no placed allocation.
func (p *config) resourceJobNodeID(ctx context.Context, jobID string) (string, error) {
	allocs, _, err := p.client.Jobs().Allocations(jobID, false, (&api.QueryOptions{}).WithContext(ctx))
	if err != nil {
		return "", err
	}
	nodeID := ""
	for _, a := range allocs {
		if a == nil || a.NodeID == "" {
			continue
		}
		if a.ClientStatus == api.AllocClientStatusRunning {
			return a.NodeID, nil
		}
		if nodeID == "" && a.DesiredStatus == api.AllocDesiredStatusRun {
			nodeID = a.NodeID
		}
	}
	return nodeID, nil
}

func listedJob(stub *api.JobListStub, nodeID string) *types.Instance {
	vm := strings.TrimPrefix(stub.ID, resourceJobIDPrefix)
	var started int64
	if stub.SubmitTime > 0 {
		started = time.Unix(0, stub.SubmitTime).Unix()
	}
	return &types.Instance{
		ID:       vm,
		NodeID:   nodeID,
		Name:     vm,
		Provider: types.Nomad,
		Started:  started,
		Labels:   drivers.MarshalListLabels(stub.Meta),
	}
}
