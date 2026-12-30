package orka

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/drone-runners/drone-runner-aws/app/drivers"
	"github.com/drone-runners/drone-runner-aws/types"
)

func TestList_RequiresFilter(t *testing.T) {
	c := &config{namespace: "harness-ci", orkaClient: &mockClient{
		ListVMsFunc: func(context.Context, string) ([]getVMResponse, error) {
			t.Fatal("ListVMs must not be called without a filter")
			return nil, nil
		},
	}}
	_, err := c.List(context.Background(), nil)
	assert.ErrorIs(t, err, drivers.ErrListFilterRequired)
}

func TestCreate_StoresVMLabelsInCustomMetadata(t *testing.T) {
	var got map[string]string
	mock := &mockClient{
		DeployVMFunc: func(_ context.Context, _ string, req *deployVMRequest) (*deployVMResponse, error) {
			got = req.CustomMetadata
			return &deployVMResponse{IP: "10.0.0.5", Status: vmStatusRunning}, nil
		},
	}
	c := newTestConfig(mock)
	c.customMetadata = map[string]string{"owner": "team-a"}
	opts := newTestOpts()
	opts.VMLabels = map[string]string{"harness-stage-execution-id": "stage-1", "pool_id": "p1"}

	_, err := c.Create(context.Background(), opts)
	require.NoError(t, err)

	assert.Equal(t, "stage-1", got["harness-label-harness-stage-execution-id"])
	assert.Equal(t, "p1", got["harness-label-pool_id"])
	assert.Equal(t, "team-a", got["owner"])
	assert.NotEmpty(t, got[startupScriptKey])
}

func TestList_FiltersAndMaps(t *testing.T) {
	deployed := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/api/v1/namespaces/harness-ci/vms", r.URL.Path)
		assert.Equal(t, "Bearer tok", r.Header.Get("Authorization"))
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []map[string]any{
			{
				"name": "runner-pool-match", "ip": "10.0.0.5", "image": "img:1",
				"deployDate": deployed.Format(time.RFC3339),
				"customMetadata": map[string]string{
					"harness-label-harness-stage-execution-id": "stage-1",
					"harness-label-pool_id":                    "p1",
					"owner":                                    "team-a",
					startupScriptKey:                           "c2NyaXB0",
				},
			},
			{
				"name": "runner-pool-other-stage",
				"customMetadata": map[string]string{
					"harness-label-harness-stage-execution-id": "stage-2",
					"harness-label-pool_id":                    "p1",
				},
			},
			// Unlabeled VM (e.g. created before labels were stored, or customMetadata not echoed).
			{"name": "runner-pool-unlabeled"},
			// Customer key with the same name as a label must not be mistaken for one.
			{
				"name":           "runner-pool-customer-key",
				"customMetadata": map[string]string{"harness-stage-execution-id": "stage-1"},
			},
		}})
	}))
	defer srv.Close()

	c := &config{namespace: "harness-ci", orkaClient: NewClient(srv.URL, "tok", "harness-ci")}
	got, err := c.List(context.Background(), map[string]string{"harness-stage-execution-id": "stage-1"})
	require.NoError(t, err)
	require.Len(t, got, 1)

	inst := got[0]
	assert.Equal(t, "runner-pool-match", inst.ID)
	assert.Equal(t, "runner-pool-match", inst.Name)
	assert.Equal(t, types.Orka, inst.Provider)
	assert.Equal(t, "10.0.0.5", inst.Address)
	assert.Equal(t, "img:1", inst.Image)
	assert.Equal(t, deployed.Unix(), inst.Started)

	var labels map[string]string
	require.NoError(t, json.Unmarshal(inst.Labels, &labels))
	assert.Equal(t, map[string]string{"harness-stage-execution-id": "stage-1", "pool_id": "p1"}, labels)
}

func TestList_PropagatesAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"forbidden","code":403}`))
	}))
	defer srv.Close()

	c := &config{namespace: "harness-ci", orkaClient: NewClient(srv.URL, "tok", "harness-ci")}
	_, err := c.List(context.Background(), map[string]string{"k": "v"})
	require.Error(t, err)
	var apiErr *APIError
	require.True(t, errors.As(err, &apiErr))
	assert.Equal(t, http.StatusForbidden, apiErr.StatusCode)
}

func TestLabelsFromMetadata(t *testing.T) {
	got := labelsFromMetadata(map[string]string{
		"harness-label-a": "1",
		"harness-label-":  "ignored-empty-key",
		"owner":           "team-a",
	})
	assert.Equal(t, map[string]string{"a": "1"}, got)
}
