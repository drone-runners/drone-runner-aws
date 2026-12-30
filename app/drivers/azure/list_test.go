package azure

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute"

	"github.com/drone-runners/drone-runner-aws/app/drivers"
	"github.com/drone-runners/drone-runner-aws/types"
)

type fakeCredential struct{}

func (fakeCredential) GetToken(context.Context, policy.TokenRequestOptions) (azcore.AccessToken, error) {
	return azcore.AccessToken{Token: "fake", ExpiresOn: time.Now().Add(time.Hour)}, nil
}

type fakeReply struct {
	status int
	body   interface{}
}

// fakeTransport answers each request with the next queued reply and
// records the request URLs it saw.
type fakeTransport struct {
	mu      sync.Mutex
	replies []fakeReply
	urls    []string
}

func (f *fakeTransport) Do(req *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.urls = append(f.urls, req.URL.String())
	if len(f.replies) == 0 {
		return nil, errors.New("unexpected request: " + req.URL.String())
	}
	next := f.replies[0]
	f.replies = f.replies[1:]
	b, err := json.Marshal(next.body)
	if err != nil {
		return nil, err
	}
	return &http.Response{
		StatusCode: next.status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(string(b))),
		Request:    req,
	}, nil
}

func newListTestConfig(t *testing.T, tr *fakeTransport) *config {
	t.Helper()
	client, err := armcompute.NewVirtualMachinesClient("sub-1", fakeCredential{}, &arm.ClientOptions{
		ClientOptions: policy.ClientOptions{
			Transport: tr,
			Retry:     policy.RetryOptions{MaxRetries: -1},
		},
	})
	if err != nil {
		t.Fatalf("NewVirtualMachinesClient: %v", err)
	}
	return &config{service: client, resourceGroupName: "rg-1", offer: "ubuntu", size: "Standard_B1s"}
}

const testVMCreated = "2026-01-02T03:04:05Z"

func vmJSON(name string, tags map[string]string) map[string]interface{} {
	return map[string]interface{}{
		"name":     name,
		"location": "eastus",
		"zones":    []string{"2"},
		"tags":     tags,
		"properties": map[string]interface{}{
			"hardwareProfile": map[string]interface{}{"vmSize": "Standard_D2s_v3"},
			"timeCreated":     testVMCreated,
		},
	}
}

func TestList_RequiresFilter(t *testing.T) {
	c := &config{}
	if _, err := c.List(context.Background(), nil); !errors.Is(err, drivers.ErrListFilterRequired) {
		t.Fatalf("expected ErrListFilterRequired, got %v", err)
	}
}

func TestList_FiltersPagesAndMaps(t *testing.T) {
	want := map[string]string{"harness-runner": "true", "stage": "s1"}
	nextLink := "https://management.azure.com/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/virtualMachines?page=2"

	tr := &fakeTransport{replies: []fakeReply{
		{http.StatusOK, map[string]interface{}{
			"value": []interface{}{
				vmJSON("vm-a", map[string]string{"harness-runner": "true", "stage": "s1", "extra": "x"}),
				vmJSON("vm-other-stage", map[string]string{"harness-runner": "true", "stage": "s2"}),
				vmJSON("vm-untagged", nil),
			},
			"nextLink": nextLink,
		}},
		{http.StatusOK, map[string]interface{}{
			"value": []interface{}{
				vmJSON("vm-b", map[string]string{"harness-runner": "true", "stage": "s1"}),
			},
		}},
	}}
	c := newListTestConfig(t, tr)

	got, err := c.List(context.Background(), want)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(tr.urls) != 2 {
		t.Fatalf("expected 2 requests, got %d: %v", len(tr.urls), tr.urls)
	}
	if !strings.Contains(tr.urls[0], "/resourceGroups/rg-1/providers/Microsoft.Compute/virtualMachines") {
		t.Errorf("first request not scoped to resource group: %s", tr.urls[0])
	}
	if !strings.Contains(tr.urls[1], "page=2") {
		t.Errorf("second request did not follow nextLink: %s", tr.urls[1])
	}
	if len(got) != 2 || got[0].ID != "vm-a" || got[1].ID != "vm-b" {
		t.Fatalf("unexpected instances: %+v", got)
	}

	inst := got[0]
	wantStarted, _ := time.Parse(time.RFC3339, testVMCreated)
	if inst.Name != "vm-a" || inst.Provider != types.Azure || inst.Region != "eastus" ||
		inst.Zone != "2" || inst.Size != "Standard_D2s_v3" || inst.Image != "ubuntu" ||
		inst.Started != wantStarted.Unix() {
		t.Errorf("unexpected mapping: %+v", inst)
	}
	var labels map[string]string
	if err := json.Unmarshal(inst.Labels, &labels); err != nil {
		t.Fatalf("labels not JSON: %v", err)
	}
	if labels["extra"] != "x" || labels["stage"] != "s1" {
		t.Errorf("unexpected labels: %v", labels)
	}
}

func TestList_DefaultResourceGroup(t *testing.T) {
	tr := &fakeTransport{replies: []fakeReply{
		{http.StatusOK, map[string]interface{}{"value": []interface{}{}}},
	}}
	c := newListTestConfig(t, tr)
	c.resourceGroupName = ""

	got, err := c.List(context.Background(), map[string]string{"k": "v"})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("expected no instances, got %d", len(got))
	}
	if !strings.Contains(tr.urls[0], "/resourceGroups/"+defaultResourceGroup+"/") {
		t.Errorf("expected default resource group in URL: %s", tr.urls[0])
	}
	if c.resourceGroupName != "" {
		t.Errorf("List must not mutate resourceGroupName")
	}
}

func TestList_PropagatesAPIError(t *testing.T) {
	tr := &fakeTransport{replies: []fakeReply{
		{http.StatusForbidden, map[string]interface{}{"error": map[string]string{"code": "AuthorizationFailed"}}},
	}}
	c := newListTestConfig(t, tr)

	_, err := c.List(context.Background(), map[string]string{"k": "v"})
	var respErr *azcore.ResponseError
	if !errors.As(err, &respErr) || respErr.StatusCode != http.StatusForbidden {
		t.Fatalf("expected wrapped 403 ResponseError, got %v", err)
	}
}
