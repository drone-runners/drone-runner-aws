package vmfusion

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/drone-runners/drone-runner-aws/app/drivers"
	"github.com/drone-runners/drone-runner-aws/types"
)

// makeVM creates <store>/<name>.vmwarevm/<name>.vmx and returns the vmx path.
func makeVM(t *testing.T, store, name string) string {
	t.Helper()
	p := &config{StorePath: store, MachineName: name}
	if err := os.MkdirAll(p.ResolveStorePath("."), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.vmxPath(), []byte("vmx"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p.vmxPath()
}

func TestList_EmptyFilter(t *testing.T) {
	p := &config{StorePath: t.TempDir()}
	if _, err := p.List(context.Background(), map[string]string{}); !errors.Is(err, drivers.ErrListFilterRequired) {
		t.Fatalf("want ErrListFilterRequired, got %v", err)
	}
}

func TestList_MatchesAndCleansStale(t *testing.T) {
	store := t.TempDir()
	p := &config{StorePath: store}
	created := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	stage := map[string]string{"harness-stage-execution-id": "s1", "pool_id": "p"}

	match := makeVM(t, store, "vm-match")
	other := makeVM(t, store, "vm-other")
	gone := makeVM(t, store, "vm-gone")
	noLabels := makeVM(t, store, "vm-nolabels")
	for vmx, labels := range map[string]map[string]string{
		match:    stage,
		other:    {"harness-stage-execution-id": "s2"},
		gone:     stage,
		noLabels: nil,
	} {
		if err := saveLabels(vmx, strings.TrimSuffix(filepath.Base(vmx), ".vmx"), created, labels); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(labelPathForVMX(noLabels)); !os.IsNotExist(err) {
		t.Fatalf("no label file expected for empty labels, stat err %v", err)
	}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}

	got, err := p.List(context.Background(), map[string]string{"harness-stage-execution-id": "s1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("want 1 instance, got %d", len(got))
	}
	inst := got[0]
	if inst.ID != match || inst.Name != "vm-match" || inst.Provider != types.VMFusion || inst.Started != created.Unix() {
		t.Fatalf("unexpected instance %+v", inst)
	}
	var labels map[string]string
	if err := json.Unmarshal(inst.Labels, &labels); err != nil || labels["pool_id"] != "p" {
		t.Fatalf("labels %s, err %v", inst.Labels, err)
	}
	if _, err := os.Stat(labelPathForVMX(gone)); !os.IsNotExist(err) {
		t.Fatalf("stale label file should be removed, stat err %v", err)
	}
	if _, err := os.Stat(labelPathForVMX(other)); err != nil {
		t.Fatalf("label file of live VM must stay: %v", err)
	}
}

func stubVmrun(t *testing.T, fail string) *[][]string {
	t.Helper()
	var calls [][]string
	orig := vmrunCmd
	vmrunCmd = func(args ...string) (string, string, error) {
		calls = append(calls, args)
		if len(args) > 0 && args[0] == fail {
			return "", "", errors.New("boom")
		}
		return "", "", nil
	}
	t.Cleanup(func() { vmrunCmd = orig })
	return &calls
}

func TestDestroy_RemovesLabelFile(t *testing.T) {
	store := t.TempDir()
	p := &config{StorePath: store}
	vmx := makeVM(t, store, "vm")
	if err := saveLabels(vmx, "vm", time.Now(), map[string]string{"a": "b"}); err != nil {
		t.Fatal(err)
	}
	calls := stubVmrun(t, "")

	if _, err := p.Destroy(context.Background(), []*types.Instance{{ID: vmx, Name: "vm"}}); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 2 || (*calls)[1][0] != "deleteVM" || (*calls)[1][1] != vmx {
		t.Fatalf("vmrun calls %v", *calls)
	}
	if _, err := os.Stat(labelPathForVMX(vmx)); !os.IsNotExist(err) {
		t.Fatalf("label file should be removed, stat err %v", err)
	}
}

func TestDestroy_KeepsLabelFileOnDeleteError(t *testing.T) {
	store := t.TempDir()
	p := &config{StorePath: store}
	vmx := makeVM(t, store, "vm")
	if err := saveLabels(vmx, "vm", time.Now(), map[string]string{"a": "b"}); err != nil {
		t.Fatal(err)
	}
	stubVmrun(t, "deleteVM")

	if _, err := p.Destroy(context.Background(), []*types.Instance{{ID: vmx, Name: "vm"}}); err == nil {
		t.Fatal("want error")
	}
	if _, err := os.Stat(labelPathForVMX(vmx)); err != nil {
		t.Fatalf("label file must stay so List can retry: %v", err)
	}
}
