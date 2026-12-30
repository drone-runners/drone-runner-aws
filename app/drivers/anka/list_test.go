package anka

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/drone-runners/drone-runner-aws/app/drivers"
	"github.com/drone-runners/drone-runner-aws/types"
)

func stubAnkaList(t *testing.T, vms map[string]string, err error) {
	t.Helper()
	orig := listAnkaVMs
	listAnkaVMs = func(context.Context) (map[string]string, error) { return vms, err }
	t.Cleanup(func() { listAnkaVMs = orig })
}

func TestList_EmptyFilter(t *testing.T) {
	p := &config{labelsDir: t.TempDir()}
	if _, err := p.List(context.Background(), nil); !errors.Is(err, drivers.ErrListFilterRequired) {
		t.Fatalf("want ErrListFilterRequired, got %v", err)
	}
}

func TestList_NoLabelFilesSkipsCLI(t *testing.T) {
	p := &config{labelsDir: t.TempDir()}
	stubAnkaList(t, nil, errors.New("must not be called"))
	got, err := p.List(context.Background(), map[string]string{"a": "b"})
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestList_MatchesAndCleansStale(t *testing.T) {
	p := &config{labelsDir: t.TempDir()}
	created := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	stage := map[string]string{"harness-stage-execution-id": "s1", "pool_id": "p"}
	if err := p.saveLabels("vm-match", created, stage); err != nil {
		t.Fatal(err)
	}
	if err := p.saveLabels("vm-other", created, map[string]string{"harness-stage-execution-id": "s2"}); err != nil {
		t.Fatal(err)
	}
	if err := p.saveLabels("vm-gone", created, stage); err != nil {
		t.Fatal(err)
	}
	if err := p.saveLabels("vm-nolabels", created, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.labelsPath("vm-nolabels")); !os.IsNotExist(err) {
		t.Fatalf("no label file expected for empty labels, stat err %v", err)
	}
	stubAnkaList(t, map[string]string{"vm-match": "uuid-1", "vm-other": "uuid-2"}, nil)

	got, err := p.List(context.Background(), map[string]string{"harness-stage-execution-id": "s1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("want 1 instance, got %d", len(got))
	}
	inst := got[0]
	if inst.ID != "uuid-1" || inst.Name != "vm-match" || inst.Provider != types.Anka || inst.Started != created.Unix() {
		t.Fatalf("unexpected instance %+v", inst)
	}
	var labels map[string]string
	if err := json.Unmarshal(inst.Labels, &labels); err != nil || labels["pool_id"] != "p" {
		t.Fatalf("labels %s, err %v", inst.Labels, err)
	}
	if _, err := os.Stat(p.labelsPath("vm-gone")); !os.IsNotExist(err) {
		t.Fatalf("stale label file should be removed, stat err %v", err)
	}
	if _, err := os.Stat(p.labelsPath("vm-other")); err != nil {
		t.Fatalf("label file of live VM must stay: %v", err)
	}
}

func TestList_CLIError(t *testing.T) {
	p := &config{labelsDir: t.TempDir()}
	if err := p.saveLabels("vm", time.Now(), map[string]string{"a": "b"}); err != nil {
		t.Fatal(err)
	}
	stubAnkaList(t, nil, errors.New("boom"))
	if _, err := p.List(context.Background(), map[string]string{"a": "b"}); err == nil {
		t.Fatal("want error")
	}
	if _, err := os.Stat(p.labelsPath("vm")); err != nil {
		t.Fatalf("label file must not be removed on CLI error: %v", err)
	}
}

func TestDestroy_RemovesLabelFile(t *testing.T) {
	p := &config{labelsDir: t.TempDir()}
	if err := p.saveLabels("vm", time.Now(), map[string]string{"a": "b"}); err != nil {
		t.Fatal(err)
	}
	var deleted []string
	orig := deleteAnkaVM
	deleteAnkaVM = func(_ context.Context, id string) ([]byte, error) {
		deleted = append(deleted, id)
		return nil, nil
	}
	t.Cleanup(func() { deleteAnkaVM = orig })

	if _, err := p.Destroy(context.Background(), []*types.Instance{{ID: "uuid-1", Name: "vm"}}); err != nil {
		t.Fatal(err)
	}
	if len(deleted) != 1 || deleted[0] != "uuid-1" {
		t.Fatalf("deleted %v", deleted)
	}
	if _, err := os.Stat(p.labelsPath("vm")); !os.IsNotExist(err) {
		t.Fatalf("label file should be removed, stat err %v", err)
	}
}

func TestDestroy_KeepsLabelFileOnDeleteError(t *testing.T) {
	p := &config{labelsDir: t.TempDir()}
	if err := p.saveLabels("vm", time.Now(), map[string]string{"a": "b"}); err != nil {
		t.Fatal(err)
	}
	orig := deleteAnkaVM
	deleteAnkaVM = func(context.Context, string) ([]byte, error) { return nil, errors.New("boom") }
	t.Cleanup(func() { deleteAnkaVM = orig })

	if _, err := p.Destroy(context.Background(), []*types.Instance{{ID: "uuid-1", Name: "vm"}}); err == nil {
		t.Fatal("want error")
	}
	if _, err := os.Stat(p.labelsPath("vm")); err != nil {
		t.Fatalf("label file must stay so List can retry: %v", err)
	}
}

func TestParseAnkaList(t *testing.T) {
	out := []byte(`{"status":"OK","body":[{"uuid":"u1","name":"n1","status":"running"},{"uuid":"u2","name":"n2"}],"message":""}`)
	got, err := parseAnkaList(out)
	if err != nil {
		t.Fatal(err)
	}
	if got["n1"] != "u1" || got["n2"] != "u2" || len(got) != 2 {
		t.Fatalf("got %v", got)
	}
	if _, err := parseAnkaList([]byte(`{"status":"ERROR","message":"nope"}`)); err == nil {
		t.Fatal("want error for non-OK status")
	}
	if _, err := parseAnkaList([]byte(`not json`)); err == nil {
		t.Fatal("want error for invalid json")
	}
}
