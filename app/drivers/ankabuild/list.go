package ankabuild

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/drone-runners/drone-runner-aws/app/drivers"
	"github.com/drone-runners/drone-runner-aws/types"
)

// Instance states after which the VM is already going away and must not be returned by List.
const (
	ankaStateTerminating = "Terminating"
	ankaStateTerminated  = "Terminated"
)

// externalIDFromLabels encodes the VM identity labels as JSON for the instance's external_id,
// an arbitrary caller-owned string the Anka Build controller stores and returns on list. This
// driver never set external_id before, so it is free to carry the labels.
func externalIDFromLabels(labels map[string]string) string {
	return string(drivers.MarshalListLabels(labels))
}

// labelsFromExternalID decodes the labels written by externalIDFromLabels. Anything that is not
// a JSON object of strings (unset, or set by something else) yields nil, i.e. never matches.
func labelsFromExternalID(v interface{}) map[string]string {
	s, ok := v.(string)
	if !ok || s == "" {
		return nil
	}
	var labels map[string]string
	if err := json.Unmarshal([]byte(s), &labels); err != nil {
		return nil
	}
	return labels
}

// List returns the controller's VM instances whose labels (stored as JSON in external_id by
// Create) contain every pair in labels. Terminating/terminated instances are skipped.
func (c *config) List(ctx context.Context, labels map[string]string) ([]*types.Instance, error) {
	if len(labels) == 0 {
		return nil, drivers.ErrListFilterRequired
	}
	resp, err := c.ankaClient.ListVM(ctx)
	if err != nil {
		return nil, fmt.Errorf("ankabuild: list vms: %w", err)
	}
	var out []*types.Instance
	for i := range resp.Body {
		item := &resp.Body[i]
		state := item.VM.InstanceState
		if state == ankaStateTerminating || state == ankaStateTerminated {
			continue
		}
		vmLabels := labelsFromExternalID(item.ExternalID)
		if !drivers.MatchLabels(vmLabels, labels) {
			continue
		}
		id := item.InstanceID
		if id == "" {
			id = item.VM.InstanceID
		}
		name := item.Name
		if name == "" {
			name = item.VM.Name
		}
		inst := &types.Instance{
			ID:       id, // Destroy deletes by instance ID.
			Name:     name,
			Provider: types.AnkaBuild,
			Labels:   drivers.MarshalListLabels(vmLabels),
		}
		if !item.VM.CrTime.IsZero() {
			inst.Started = item.VM.CrTime.Unix()
		}
		out = append(out, inst)
	}
	return out, nil
}
