package vmfusion

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/drone/runner-go/logger"

	"github.com/drone-runners/drone-runner-aws/app/drivers"
	"github.com/drone-runners/drone-runner-aws/types"
)

// labelFileName is the sidecar kept inside each <name>.vmwarevm bundle. VMware
// Fusion has no per-VM key/value metadata, so the labels are stored on disk
// next to the vmx file.
const labelFileName = "harness-labels.json"

// vmrunCmd runs vmrun. It is a variable so tests can stub it.
var vmrunCmd = vmrun

type labelRecord struct {
	ID      string            `json:"id"` // vmx path, used as the instance ID
	Name    string            `json:"name"`
	Created int64             `json:"created"`
	Labels  map[string]string `json:"labels"`
}

func labelPathForVMX(vmxPath string) string {
	return filepath.Join(filepath.Dir(vmxPath), labelFileName)
}

// saveLabels writes the sidecar for a VM. It is a no-op when there are no labels.
func saveLabels(vmxPath, name string, created time.Time, labels map[string]string) error {
	if len(labels) == 0 || vmxPath == "" {
		return nil
	}
	b, err := json.Marshal(labelRecord{ID: vmxPath, Name: name, Created: created.Unix(), Labels: labels})
	if err != nil {
		return err
	}
	path := labelPathForVMX(vmxPath)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil { //nolint:mnd
		return err
	}
	return os.Rename(tmp, path)
}

func removeLabels(vmxPath string) error {
	if vmxPath == "" {
		return nil
	}
	if err := os.Remove(labelPathForVMX(vmxPath)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// List returns the VMs under StorePath whose labels, saved at Create, contain
// every pair in labels. Sidecars whose vmx file is gone are removed. VMs
// created before label persistence existed are not returned.
func (p *config) List(ctx context.Context, labels map[string]string) ([]*types.Instance, error) {
	if len(labels) == 0 {
		return nil, drivers.ErrListFilterRequired
	}
	files, err := filepath.Glob(filepath.Join(p.StorePath, "*.vmwarevm", labelFileName))
	if err != nil {
		return nil, err
	}
	logr := logger.FromContext(ctx).WithField("driver", types.VMFusion)
	var out []*types.Instance
	for _, f := range files {
		b, readErr := os.ReadFile(f)
		if readErr != nil {
			logr.WithError(readErr).WithField("file", f).Warnln("vmfusion: cannot read label file")
			continue
		}
		var rec labelRecord
		if jsonErr := json.Unmarshal(b, &rec); jsonErr != nil || rec.ID == "" {
			logr.WithField("file", f).Warnln("vmfusion: invalid label file")
			continue
		}
		if _, statErr := os.Stat(rec.ID); errors.Is(statErr, os.ErrNotExist) {
			if rmErr := os.Remove(f); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				logr.WithError(rmErr).WithField("file", f).Warnln("vmfusion: cannot remove stale label file")
			}
			continue
		}
		if !drivers.MatchLabels(rec.Labels, labels) {
			continue
		}
		out = append(out, &types.Instance{
			ID:       rec.ID,
			Name:     rec.Name,
			Provider: types.VMFusion,
			Started:  rec.Created,
			Labels:   drivers.MarshalListLabels(rec.Labels),
		})
	}
	return out, nil
}
