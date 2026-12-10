package google

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	compute "google.golang.org/api/compute/v1"
	"google.golang.org/api/option"

	"github.com/drone-runners/drone-runner-aws/types"
)

// fakeMetadataServer serves instances.get for a VM with existingItems and records the
// metadata body sent to instances.setMetadata.
type fakeMetadataServer struct {
	mu            sync.Mutex
	existingItems []*compute.MetadataItems
	sent          *compute.Metadata
}

func (f *fakeMetadataServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/instances/test-vm"):
		writeJSON(w, http.StatusOK, map[string]any{
			"name":     "test-vm",
			"metadata": map[string]any{"fingerprint": "fp-1", "items": f.existingItems},
		})
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/instances/test-vm/setMetadata"):
		var md compute.Metadata
		_ = json.NewDecoder(r.Body).Decode(&md)
		f.sent = &md
		writeJSON(w, http.StatusOK, map[string]any{"name": "op-setmetadata"})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func metadataValues(items []*compute.MetadataItems) map[string]string {
	out := make(map[string]string, len(items))
	for _, it := range items {
		if it.Value != nil {
			out[it.Key] = *it.Value
		}
	}
	return out
}

func TestSetTags_WritesCaseSensitiveMetadataKey(t *testing.T) {
	fake := &fakeMetadataServer{existingItems: []*compute.MetadataItems{
		{Key: "harness-stage-execution-id", Value: strPtr("stage-1")},
	}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	svc, err := compute.NewService(context.Background(), option.WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatalf("compute.NewService: %v", err)
	}
	svc.BasePath = srv.URL + "/"
	p := &config{projectID: "proj", service: svc}
	inst := &types.Instance{ID: "test-vm", Zone: "us-central1-a"}

	if err := p.SetTags(context.Background(), inst, map[string]string{"harnessAccountId": "Acc-AbC123"}); err != nil {
		t.Fatalf("SetTags: %v", err)
	}

	if fake.sent == nil {
		t.Fatal("setMetadata was not called")
	}
	got := metadataValues(fake.sent.Items)
	if got["harnessAccountId"] != "Acc-AbC123" {
		t.Errorf("harnessAccountId: got %q, want %q (key and value must keep their case); items=%v", got["harnessAccountId"], "Acc-AbC123", got)
	}
	if _, ok := got["harnessaccountid"]; ok {
		t.Error("key was lowercased; GCE metadata keys are case sensitive and must be sent as-is")
	}
	if got["harness-stage-execution-id"] != "stage-1" {
		t.Error("existing metadata items must be preserved")
	}
	if fake.sent.Fingerprint != "fp-1" {
		t.Errorf("fingerprint: got %q, want %q", fake.sent.Fingerprint, "fp-1")
	}
}

func strPtr(s string) *string { return &s }

func TestSetTagsAndLabels_DeletedInstanceIsNotRetried(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		writeJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"code": 404, "message": "not found"}})
	}))
	defer srv.Close()
	svc, err := compute.NewService(context.Background(), option.WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatalf("compute.NewService: %v", err)
	}
	svc.BasePath = srv.URL + "/"
	p := &config{projectID: "proj", service: svc}
	inst := &types.Instance{ID: "test-vm", Zone: "us-central1-a"}

	for name, call := range map[string]func() error{
		"SetTags":   func() error { return p.SetTags(context.Background(), inst, map[string]string{"k": "v"}) },
		"SetLabels": func() error { return p.SetLabels(context.Background(), inst, map[string]string{"k": "v"}) },
	} {
		mu.Lock()
		calls = 0
		mu.Unlock()
		start := time.Now()
		if err := call(); !isNotFound(err) {
			t.Errorf("%s: got %v, want a 404 error", name, err)
		}
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Errorf("%s: took %s, a 404 must not wait for retries", name, elapsed)
		}
		mu.Lock()
		if calls != 1 {
			t.Errorf("%s: made %d API calls, want 1 (no retry on 404)", name, calls)
		}
		mu.Unlock()
	}
}
