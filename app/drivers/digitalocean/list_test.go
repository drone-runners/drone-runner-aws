package digitalocean

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/drone-runners/drone-runner-aws/app/drivers"
)

func TestList_RequiresFilter(t *testing.T) {
	p := &config{}
	if _, err := p.List(context.Background(), nil); !errors.Is(err, drivers.ErrListFilterRequired) {
		t.Fatalf("got %v, want ErrListFilterRequired", err)
	}
}

func TestDropletTags_KeepsPoolTagsAndEncodesLabels(t *testing.T) {
	got := dropletTags([]string{"pool-tag"}, map[string]string{
		"pool_id":                    "linux",
		"harness-stage-execution-id": "stage.1/a",
	})
	want := []string{"pool-tag", "harness-stage-execution-id:stage_1_a", "pool_id:linux"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := dropletTags([]string{"pool-tag"}, nil); !reflect.DeepEqual(got, []string{"pool-tag"}) {
		t.Fatalf("no labels: got %v", got)
	}
}

func TestLabelTag_SanitizesAndTruncates(t *testing.T) {
	if got := labelTag("a:b c", "x:y z"); got != "a_b_c:x:y_z" {
		t.Fatalf("got %q", got)
	}
	if got := labelTag("k", strings.Repeat("v", 300)); len(got) != maxTagLen {
		t.Fatalf("len %d, want %d", len(got), maxTagLen)
	}
}

func TestTagLabels_RoundTrip(t *testing.T) {
	labels := map[string]string{"a": "1", "b": "x:y", "c": ""}
	got := tagLabels(append([]string{"plain-pool-tag"}, dropletTags(nil, labels)...))
	if !reflect.DeepEqual(got, labels) {
		t.Fatalf("got %v, want %v", got, labels)
	}
}

func dropletJSON(id int, name string, tags []string) map[string]any {
	return map[string]any{
		"id": id, "name": name, "tags": tags,
		"created_at": "2026-12-01T10:00:00Z",
		"size_slug":  "s-2vcpu-4gb",
		"region":     map[string]any{"slug": "nyc3"},
		"networks": map[string]any{"v4": []map[string]any{
			{"ip_address": "10.0.0.2", "type": "private"},
			{"ip_address": "159.1.1.1", "type": "public"},
		}},
	}
}

func TestListDroplets_PaginatesFiltersAndMaps(t *testing.T) {
	var tagsQueried, pages []string
	client := testGodo(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/droplets" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		tagsQueried = append(tagsQueried, r.URL.Query().Get("tag_name"))
		page := r.URL.Query().Get("page")
		pages = append(pages, page)
		w.Header().Set("Content-Type", "application/json")
		body := map[string]any{}
		if page == "1" {
			body["droplets"] = []any{
				dropletJSON(111, "vm-a", []string{"pool-tag", "harness-stage-execution-id:stage-1", "pool_id:linux"}),
				// Shares the queried tag but not the second filter label: dropped.
				dropletJSON(222, "vm-other-pool", []string{"harness-stage-execution-id:stage-1", "pool_id:windows"}),
			}
			body["links"] = map[string]any{"pages": map[string]any{
				"next": fmt.Sprintf("http://%s/v2/droplets?page=2&tag_name=x", r.Host),
				"last": fmt.Sprintf("http://%s/v2/droplets?page=2&tag_name=x", r.Host),
			}}
		} else {
			body["droplets"] = []any{dropletJSON(333, "vm-b", []string{"harness-stage-execution-id:stage-1", "pool_id:linux"})}
			body["links"] = map[string]any{"pages": map[string]any{
				"prev":  fmt.Sprintf("http://%s/v2/droplets?page=1&tag_name=x", r.Host),
				"first": fmt.Sprintf("http://%s/v2/droplets?page=1&tag_name=x", r.Host),
			}}
		}
		_ = json.NewEncoder(w).Encode(body)
	}))

	got, err := listDroplets(context.Background(), client, map[string]string{
		"pool_id":                    "linux",
		"harness-stage-execution-id": "stage-1",
	})
	if err != nil {
		t.Fatalf("listDroplets: %v", err)
	}
	if !reflect.DeepEqual(pages, []string{"1", "2"}) {
		t.Fatalf("pages requested: %v", pages)
	}
	if tagsQueried[0] != "harness-stage-execution-id:stage-1" {
		t.Errorf("queried tag: %q", tagsQueried[0])
	}
	if len(got) != 2 || got[0].ID != "111" || got[1].ID != "333" {
		t.Fatalf("got %+v", got)
	}
	a := got[0]
	if a.Name != "vm-a" || a.Region != "nyc3" || a.Address != "159.1.1.1" || a.Size != "s-2vcpu-4gb" || a.Provider != "digitalocean" {
		t.Errorf("vm-a mapped wrong: %+v", a)
	}
	if want := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC).Unix(); a.Started != want {
		t.Errorf("Started: got %d, want %d", a.Started, want)
	}
	var labels map[string]string
	if err := json.Unmarshal(a.Labels, &labels); err != nil || labels["pool_id"] != "linux" {
		t.Errorf("Labels: %s (%v)", a.Labels, err)
	}
	if _, ok := labels["pool-tag"]; ok {
		t.Errorf("plain pool tag must not appear as a label: %v", labels)
	}
}

func TestListDroplets_SanitizesFilterLikeCreate(t *testing.T) {
	var queried string
	client := testGodo(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queried = r.URL.Query().Get("tag_name")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"droplets": []any{
			dropletJSON(1, "vm", dropletTags(nil, map[string]string{"k": "a.b"})),
		}})
	}))
	got, err := listDroplets(context.Background(), client, map[string]string{"k": "a.b"})
	if err != nil {
		t.Fatal(err)
	}
	if queried != "k:a_b" || len(got) != 1 {
		t.Fatalf("queried %q, got %d instances", queried, len(got))
	}
}

func TestListDroplets_PropagatesAPIError(t *testing.T) {
	client := testGodo(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"id":"unauthorized","message":"bad token"}`))
	}))
	if _, err := listDroplets(context.Background(), client, map[string]string{"a": "b"}); err == nil {
		t.Fatal("expected error")
	}
}
