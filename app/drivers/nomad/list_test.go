package nomad

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/drone-runners/drone-runner-aws/app/drivers"
	"github.com/drone-runners/drone-runner-aws/types"
)

func testNomad(t *testing.T, h http.HandlerFunc) *config {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := api.NewClient(&api.Config{Address: srv.URL})
	if err != nil {
		t.Fatalf("api.NewClient: %v", err)
	}
	nomadConfig := &types.NomadConfig{ResourceJobTimeout: 5 * time.Second}
	return &config{
		client:      c,
		noop:        true,
		vmCpus:      "1",
		vmMemoryGB:  "1",
		nomadConfig: nomadConfig,
		virtualizer: NewLinuxVirtualizer(nomadConfig),
	}
}

func writeJSON(t *testing.T, w http.ResponseWriter, v interface{}) {
	t.Helper()
	w.Header().Set("X-Nomad-Index", "10")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		t.Errorf("encode: %v", err)
	}
}

func TestNomadList_RequiresFilter(t *testing.T) {
	p := testNomad(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s", r.URL)
	})
	if _, err := p.List(context.Background(), nil); !errors.Is(err, drivers.ErrListFilterRequired) {
		t.Fatalf("err = %v, want ErrListFilterRequired", err)
	}
}

func TestResourceJobMeta(t *testing.T) {
	if m := resourceJobMeta(nil); m != nil {
		t.Errorf("resourceJobMeta(nil) = %v, want nil", m)
	}
	in := map[string]string{"pool_id": "linux"}
	m := resourceJobMeta(in)
	m["pool_id"] = "changed"
	if in["pool_id"] != "linux" {
		t.Errorf("resourceJobMeta must copy, input mutated to %q", in["pool_id"])
	}
}

func TestNomadCreateResourceJob_StoresVMLabelsInMeta(t *testing.T) {
	var mu sync.Mutex
	var registered *api.Job
	p := testNomad(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/v1/jobs":
			var req api.JobRegisterRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode register: %v", err)
			}
			mu.Lock()
			registered = req.Job
			mu.Unlock()
			writeJSON(t, w, api.JobRegisterResponse{EvalID: "e1"})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/job/"):
			id := strings.TrimPrefix(r.URL.Path, "/v1/job/")
			writeJSON(t, w, api.Job{ID: &id, Status: stringToPtr("running")})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	})

	labels := map[string]string{"pool_id": "linux", "harness-stage-execution-id": "stage-1"}
	vm, jobID, err := p.createAndRunResourceJob(context.Background(), &types.InstanceCreateOpts{VMLabels: labels})
	if err != nil {
		t.Fatalf("createAndRunResourceJob: %v", err)
	}
	if jobID != getResourceJobID(vm) {
		t.Errorf("jobID = %q, want %q", jobID, getResourceJobID(vm))
	}
	mu.Lock()
	defer mu.Unlock()
	if registered == nil {
		t.Fatal("no job registered")
	}
	if !drivers.MatchLabels(registered.Meta, labels) || len(registered.Meta) != len(labels) {
		t.Errorf("registered meta = %v, want %v", registered.Meta, labels)
	}
}

func TestNomadList_FiltersAndMaps(t *testing.T) {
	submit := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	want := map[string]string{"pool_id": "linux", "harness-stage-execution-id": "stage-1"}
	other := map[string]string{"pool_id": "mac", "harness-stage-execution-id": "stage-1"}
	stubs := []*api.JobListStub{
		{ID: getResourceJobID("vm1"), Status: "running", SubmitTime: submit.UnixNano(), Meta: want},
		{ID: getResourceJobID("vm2"), Status: "running", Meta: other},               // label mismatch
		{ID: getResourceJobID("vm3"), Status: "dead", Meta: want},                   // dead
		{ID: getResourceJobID("vm4"), Status: "running", Stop: true, Meta: want},    // stopped
		{ID: getResourceJobID("vm5"), Status: "pending", Meta: want},                // not placed
		{ID: getInitJobID("vm1"), Status: "running", Meta: want},                    // not a resource job
		{ID: getResourceJobID("vm6"), Status: "pending", Meta: map[string]string{}}, // no meta
	}
	p := testNomad(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/jobs":
			if got := r.URL.Query().Get("prefix"); got != resourceJobIDPrefix {
				t.Errorf("prefix = %q, want %q", got, resourceJobIDPrefix)
			}
			if got := r.URL.Query().Get("meta"); got != "true" {
				t.Errorf("meta = %q, want true", got)
			}
			writeJSON(t, w, stubs)
		case "/v1/job/" + getResourceJobID("vm1") + "/allocations":
			writeJSON(t, w, []*api.AllocationListStub{
				{ID: "a0", NodeID: "old-node", ClientStatus: api.AllocClientStatusFailed, DesiredStatus: api.AllocDesiredStatusStop},
				{ID: "a1", NodeID: "node-1", ClientStatus: api.AllocClientStatusRunning, DesiredStatus: api.AllocDesiredStatusRun},
			})
		case "/v1/job/" + getResourceJobID("vm6"):
			// Empty meta is omitted from the stub, so List reads the job; it has no labels.
			writeJSON(t, w, &api.Job{})
		case "/v1/job/" + getResourceJobID("vm5") + "/allocations":
			writeJSON(t, w, []*api.AllocationListStub{})
		default:
			t.Errorf("unexpected request %s", r.URL)
			http.NotFound(w, r)
		}
	})

	got, err := p.List(context.Background(), want)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d instances, want 1: %+v", len(got), got)
	}
	inst := got[0]
	if inst.ID != "vm1" || inst.Name != "vm1" {
		t.Errorf("ID/Name = %q/%q, want vm1", inst.ID, inst.Name)
	}
	if inst.NodeID != "node-1" {
		t.Errorf("NodeID = %q, want node-1", inst.NodeID)
	}
	if inst.Provider != types.Nomad {
		t.Errorf("Provider = %q, want nomad", inst.Provider)
	}
	if inst.Started != submit.Unix() {
		t.Errorf("Started = %d, want %d", inst.Started, submit.Unix())
	}
	var labels map[string]string
	if err := json.Unmarshal(inst.Labels, &labels); err != nil || !drivers.MatchLabels(labels, want) {
		t.Errorf("Labels = %s (err %v), want %v", inst.Labels, err, want)
	}
}

func TestNomadList_FallsBackToJobInfoWhenMetaOmitted(t *testing.T) {
	want := map[string]string{"pool_id": "linux"}
	jobID := getResourceJobID("vm1")
	p := testNomad(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/jobs":
			// Older servers ignore meta=true and send no Meta field.
			writeJSON(t, w, []*api.JobListStub{{ID: jobID, Status: "running"}})
		case "/v1/job/" + jobID:
			writeJSON(t, w, &api.Job{ID: &jobID, Meta: want})
		case "/v1/job/" + jobID + "/allocations":
			writeJSON(t, w, []*api.AllocationListStub{
				{ID: "a1", NodeID: "node-1", ClientStatus: api.AllocClientStatusRunning, DesiredStatus: api.AllocDesiredStatusRun},
			})
		default:
			t.Errorf("unexpected request %s", r.URL)
			http.NotFound(w, r)
		}
	})
	got, err := p.List(context.Background(), want)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got) != 1 || got[0].ID != "vm1" || got[0].NodeID != "node-1" {
		t.Fatalf("got %+v, want vm1 on node-1", got)
	}
}

func TestNomadList_SkipsJobPurgedBeforeInfo(t *testing.T) {
	jobID := getResourceJobID("gone")
	p := testNomad(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/jobs":
			writeJSON(t, w, []*api.JobListStub{{ID: jobID, Status: "running"}})
		case "/v1/job/" + jobID:
			http.Error(w, "job not found", http.StatusNotFound)
		default:
			t.Errorf("unexpected request %s", r.URL)
			http.NotFound(w, r)
		}
	})
	got, err := p.List(context.Background(), map[string]string{"pool_id": "linux"})
	if err != nil || len(got) != 0 {
		t.Fatalf("got %+v, err %v; want none, nil", got, err)
	}
}

func TestNomadList_PropagatesAPIError(t *testing.T) {
	p := testNomad(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "permission denied", http.StatusForbidden)
	})
	if _, err := p.List(context.Background(), map[string]string{"pool_id": "linux"}); err == nil {
		t.Fatal("want error")
	}
}
