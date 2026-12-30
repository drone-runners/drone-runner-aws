package google

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	compute "google.golang.org/api/compute/v1"
	"google.golang.org/api/option"

	"github.com/drone-runners/drone-runner-aws/app/drivers"
)

func newListTestConfig(t *testing.T, h http.HandlerFunc) *config {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	svc, err := compute.NewService(context.Background(), option.WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatalf("compute.NewService: %v", err)
	}
	svc.BasePath = srv.URL + "/"
	return &config{projectID: "proj", service: svc}
}

func TestList_RequiresFilter(t *testing.T) {
	p := &config{projectID: "proj"}
	if _, err := p.List(context.Background(), nil); !errors.Is(err, drivers.ErrListFilterRequired) {
		t.Fatalf("got %v, want ErrListFilterRequired", err)
	}
}

func TestList_FiltersPagesAndMaps(t *testing.T) {
	var filters []string
	p := newListTestConfig(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/projects/proj/aggregated/instances") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		filters = append(filters, r.URL.Query().Get("filter"))
		if r.URL.Query().Get("pageToken") == "" {
			writeJSON(w, http.StatusOK, map[string]any{
				"items": map[string]any{
					"zones/us-central1-a": map[string]any{"instances": []map[string]any{{
						"id": "111", "name": "vm-a",
						"zone":              "https://www.googleapis.com/compute/v1/projects/proj/zones/us-central1-a",
						"machineType":       "https://www.googleapis.com/compute/v1/projects/proj/zones/us-central1-a/machineTypes/e2-medium",
						"creationTimestamp": "2026-12-01T10:00:00Z",
						"labels":            map[string]string{"harness-stage-execution-id": "stage-1", "pool_id": "p1"},
						"networkInterfaces": []map[string]any{{
							"networkIP":     "10.0.0.2",
							"accessConfigs": []map[string]any{{"natIP": "34.1.1.1"}},
						}},
					}}},
				},
				"nextPageToken": "page-2",
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"items": map[string]any{
				"zones/us-east1-b": map[string]any{"instances": []map[string]any{
					{"id": "222", "name": "vm-b", "zone": "zones/us-east1-b", "labels": map[string]string{"harness-stage-execution-id": "stage-1"}},
					// The server should never return these two; List must still drop them.
					{"id": "333", "name": "vm-other", "zone": "zones/us-east1-b", "labels": map[string]string{"harness-stage-execution-id": "stage-2"}},
					{"id": "444", "name": "vm-stopping", "zone": "zones/us-east1-b", "status": "STOPPING", "labels": map[string]string{"harness-stage-execution-id": "stage-1"}},
					// Stopped VMs still exist and must be listed.
					{"id": "555", "name": "vm-terminated", "zone": "zones/us-east1-b", "status": "TERMINATED", "labels": map[string]string{"harness-stage-execution-id": "stage-1"}},
				}},
				"zones/us-east1-c": map[string]any{"warning": map[string]any{"code": "NO_RESULTS_ON_PAGE"}},
			},
		})
	})

	got, err := p.List(context.Background(), map[string]string{"harness-stage-execution-id": "stage-1"})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(filters) != 2 {
		t.Fatalf("expected 2 page requests, got %d", len(filters))
	}
	if filters[0] != `labels.harness-stage-execution-id = "stage-1" AND status != "STOPPING"` {
		t.Errorf("filter: got %q", filters[0])
	}
	if len(got) != 3 {
		t.Fatalf("got %d instances, want 3: %+v", len(got), got)
	}
	a := got[0]
	if a.ID != "111" || a.Name != "vm-a" || a.Zone != "us-central1-a" || a.Size != "e2-medium" || a.Address != "34.1.1.1" {
		t.Errorf("vm-a mapped wrong: %+v", a)
	}
	if want := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC).Unix(); a.Started != want {
		t.Errorf("Started: got %d", a.Started)
	}
	var labels map[string]string
	if err := json.Unmarshal(a.Labels, &labels); err != nil || labels["pool_id"] != "p1" {
		t.Errorf("Labels: got %s (%v)", a.Labels, err)
	}
	if got[1].ID != "222" || got[1].Zone != "us-east1-b" {
		t.Errorf("vm-b mapped wrong: %+v", got[1])
	}
	if got[2].ID != "555" {
		t.Errorf("stopped VM not listed: %+v", got[2])
	}
}

func TestList_PropagatesAPIError(t *testing.T) {
	p := newListTestConfig(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": map[string]any{"code": 403, "message": "denied"}})
	})
	if _, err := p.List(context.Background(), map[string]string{"a": "b"}); err == nil {
		t.Fatal("expected error")
	}
}

func TestGCPLabelFilter_SortedAndQuoted(t *testing.T) {
	got := gcpLabelFilter(map[string]string{"b": "2", "a": `x"y`})
	want := `labels.a = "x\"y" AND labels.b = "2"`
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
