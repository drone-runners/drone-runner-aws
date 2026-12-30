package orka

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/drone-runners/drone-runner-aws/app/drivers"
	"github.com/drone-runners/drone-runner-aws/types"
)

// labelMetadataPrefix namespaces VM identity labels inside customMetadata so they never collide
// with customer-configured keys or startupScriptKey, and so List can tell them apart.
const labelMetadataPrefix = "harness-label-"

// List returns the VMs in the driver's namespace whose identity labels (stored in customMetadata
// by Create under labelMetadataPrefix) contain every pair in labels.
//
// Orka's documented VM response model does not include customMetadata; VMs are only matched if
// the controller echoes it back. VMs whose response carries no customMetadata never match, so
// List errs on the side of not returning (and therefore not destroying) anything it cannot prove
// belongs to the caller.
func (c *config) List(ctx context.Context, labels map[string]string) ([]*types.Instance, error) {
	if len(labels) == 0 {
		return nil, drivers.ErrListFilterRequired
	}
	vms, err := c.orkaClient.ListVMs(ctx, c.namespace)
	if err != nil {
		return nil, fmt.Errorf("orka: list vms: %w", err)
	}
	var out []*types.Instance
	for i := range vms {
		vmLabels := labelsFromMetadata(vms[i].CustomMetadata)
		if !drivers.MatchLabels(vmLabels, labels) {
			continue
		}
		out = append(out, listedInstance(&vms[i], vmLabels))
	}
	return out, nil
}

// labelsFromMetadata extracts the identity labels Create stored in customMetadata.
func labelsFromMetadata(md map[string]string) map[string]string {
	out := make(map[string]string)
	for k, v := range md {
		if key, ok := strings.CutPrefix(k, labelMetadataPrefix); ok && key != "" {
			out[key] = v
		}
	}
	return out
}

// listedInstance maps an Orka VM to the fields Destroy needs (Destroy deletes by instance.ID,
// which Create sets to the VM name).
func listedInstance(vm *getVMResponse, labels map[string]string) *types.Instance {
	inst := &types.Instance{
		ID:       vm.Name,
		Name:     vm.Name,
		Provider: types.Orka,
		Image:    vm.Image,
		Address:  vm.IP,
		Labels:   drivers.MarshalListLabels(labels),
	}
	if t, err := time.Parse(time.RFC3339, vm.DeployDate); err == nil {
		inst.Started = t.Unix()
	}
	return inst
}
