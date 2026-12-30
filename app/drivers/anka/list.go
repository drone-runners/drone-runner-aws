package anka

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/drone/runner-go/logger"

	"github.com/drone-runners/drone-runner-aws/app/drivers"
	"github.com/drone-runners/drone-runner-aws/types"
)

const labelFileSuffix = ".labels.json"

// labelRecord is the sidecar file that keeps a VM's labels on the host. The
// anka CLI has no per-VM key/value metadata, so the labels are stored next to
// the runner, keyed by VM name (the UUID is not known until later in Create).
type labelRecord struct {
	Name    string            `json:"name"`
	Created int64             `json:"created"`
	Labels  map[string]string `json:"labels"`
}

// listAnkaVMs returns the VMs on this host as a map of VM name to UUID.
var listAnkaVMs = func(ctx context.Context) (map[string]string, error) {
	out, err := exec.CommandContext(ctx, BIN, "--machine-readable", "list").Output()
	if err != nil {
		return nil, fmt.Errorf("anka: list VMs: %w", err)
	}
	return parseAnkaList(out)
}

func parseAnkaList(out []byte) (map[string]string, error) {
	var resp struct {
		Status string `json:"status"`
		Body   []struct {
			UUID string `json:"uuid"`
			Name string `json:"name"`
		} `json:"body"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, fmt.Errorf("anka: parse VM list: %w", err)
	}
	if !strings.EqualFold(resp.Status, "OK") {
		return nil, fmt.Errorf("anka: list VMs: status %q: %s", resp.Status, resp.Message)
	}
	vms := make(map[string]string, len(resp.Body))
	for _, vm := range resp.Body {
		if vm.Name != "" {
			vms[vm.Name] = vm.UUID
		}
	}
	return vms, nil
}

// defaultLabelsDir is where label sidecars are kept.
func defaultLabelsDir() string {
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "drone-runner-aws", "anka-labels")
}

func (p *config) labelsDirectory() string {
	if p.labelsDir == "" {
		return defaultLabelsDir()
	}
	return p.labelsDir
}

func (p *config) labelsPath(name string) string {
	return filepath.Join(p.labelsDirectory(), filepath.Base(name)+labelFileSuffix)
}

// saveLabels writes the sidecar for a VM. It is a no-op when there are no labels.
func (p *config) saveLabels(name string, created time.Time, labels map[string]string) error {
	if len(labels) == 0 || name == "" {
		return nil
	}
	path := p.labelsPath(name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil { //nolint:mnd
		return err
	}
	b, err := json.Marshal(labelRecord{Name: name, Created: created.Unix(), Labels: labels})
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil { //nolint:mnd
		return err
	}
	return os.Rename(tmp, path)
}

func (p *config) removeLabels(name string) error {
	if name == "" {
		return nil
	}
	if err := os.Remove(p.labelsPath(name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// List returns the VMs on this host whose labels, saved at Create, contain
// every pair in labels. Sidecars for VMs that no longer exist are removed.
// VMs created before label persistence existed are not returned.
func (p *config) List(ctx context.Context, labels map[string]string) ([]*types.Instance, error) {
	if len(labels) == 0 {
		return nil, drivers.ErrListFilterRequired
	}
	files, err := filepath.Glob(filepath.Join(p.labelsDirectory(), "*"+labelFileSuffix))
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, nil
	}
	existing, err := listAnkaVMs(ctx)
	if err != nil {
		return nil, err
	}
	logr := logger.FromContext(ctx).WithField("driver", types.Anka)
	var out []*types.Instance
	for _, f := range files {
		b, readErr := os.ReadFile(f)
		if readErr != nil {
			logr.WithError(readErr).WithField("file", f).Warnln("anka: cannot read label file")
			continue
		}
		var rec labelRecord
		if jsonErr := json.Unmarshal(b, &rec); jsonErr != nil || rec.Name == "" {
			logr.WithField("file", f).Warnln("anka: invalid label file")
			continue
		}
		uuid, ok := existing[rec.Name]
		if !ok {
			if rmErr := p.removeLabels(rec.Name); rmErr != nil {
				logr.WithError(rmErr).WithField("name", rec.Name).Warnln("anka: cannot remove stale label file")
			}
			continue
		}
		if !drivers.MatchLabels(rec.Labels, labels) {
			continue
		}
		id := uuid
		if id == "" {
			id = rec.Name // anka delete accepts the VM name as well
		}
		out = append(out, &types.Instance{
			ID:       id,
			Name:     rec.Name,
			Provider: types.Anka,
			Started:  rec.Created,
			Labels:   drivers.MarshalListLabels(rec.Labels),
		})
	}
	return out, nil
}
