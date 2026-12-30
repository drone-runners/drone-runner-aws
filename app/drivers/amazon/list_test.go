package amazon

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/drone-runners/drone-runner-aws/app/drivers"
	drtypes "github.com/drone-runners/drone-runner-aws/types"
)

func ec2Tags(m map[string]string) []types.Tag {
	out := make([]types.Tag, 0, len(m))
	for k, v := range m {
		out = append(out, types.Tag{Key: aws.String(k), Value: aws.String(v)})
	}
	return out
}

func TestList_RequiresFilter(t *testing.T) {
	p := &amazonConfig{service: &mockEC2Client{}}
	if _, err := p.List(context.Background(), map[string]string{}); !errors.Is(err, drivers.ErrListFilterRequired) {
		t.Fatalf("got %v, want ErrListFilterRequired", err)
	}
}

func TestList_FiltersPagesAndMaps(t *testing.T) {
	launch := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	var inputs []*ec2.DescribeInstancesInput
	client := &mockEC2Client{
		DescribeInstancesFunc: func(_ context.Context, in *ec2.DescribeInstancesInput, _ ...func(*ec2.Options)) (*ec2.DescribeInstancesOutput, error) {
			inputs = append(inputs, in)
			if in.NextToken == nil {
				return &ec2.DescribeInstancesOutput{
					Reservations: []types.Reservation{{Instances: []types.Instance{{
						InstanceId:       aws.String("i-111"),
						InstanceType:     types.InstanceTypeT3Medium,
						LaunchTime:       aws.Time(launch),
						Placement:        &types.Placement{AvailabilityZone: aws.String("us-east-1a")},
						PrivateIpAddress: aws.String("10.0.0.2"),
						PublicIpAddress:  aws.String("54.1.1.1"),
						Tags:             ec2Tags(map[string]string{"Name": "vm-a", "harness-stage-execution-id": "stage-1", "pool_id": "p1"}),
					}}}},
					NextToken: aws.String("page-2"),
				}, nil
			}
			return &ec2.DescribeInstancesOutput{
				Reservations: []types.Reservation{{Instances: []types.Instance{
					{InstanceId: aws.String("i-222"), Tags: ec2Tags(map[string]string{"harness-stage-execution-id": "stage-1"})},
					// The server should never return this; List must still drop it.
					{InstanceId: aws.String("i-333"), Tags: ec2Tags(map[string]string{"harness-stage-execution-id": "stage-2"})},
				}}},
			}, nil
		},
	}
	p := &amazonConfig{service: client, region: "us-east-1"}

	got, err := p.List(context.Background(), map[string]string{"pool_id": "p1", "harness-stage-execution-id": "stage-1"})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(inputs) != 2 {
		t.Fatalf("expected 2 page requests, got %d", len(inputs))
	}
	if aws.ToString(inputs[1].NextToken) != "page-2" {
		t.Errorf("second page token: got %q", aws.ToString(inputs[1].NextToken))
	}
	f := inputs[0].Filters
	if len(f) != 3 {
		t.Fatalf("expected 3 filters, got %d: %+v", len(f), f)
	}
	if aws.ToString(f[0].Name) != "tag:harness-stage-execution-id" || f[0].Values[0] != "stage-1" {
		t.Errorf("filter[0]: %+v", f[0])
	}
	if aws.ToString(f[1].Name) != "tag:pool_id" || f[1].Values[0] != "p1" {
		t.Errorf("filter[1]: %+v", f[1])
	}
	if aws.ToString(f[2].Name) != "instance-state-name" {
		t.Errorf("filter[2]: %+v", f[2])
	}
	for _, s := range f[2].Values {
		if s == string(types.InstanceStateNameTerminated) || s == string(types.InstanceStateNameShuttingDown) {
			t.Errorf("state filter must exclude %s", s)
		}
	}

	// i-222 lacks pool_id, i-333 has the wrong stage: both dropped client-side.
	if len(got) != 1 {
		t.Fatalf("got %d instances, want 1: %+v", len(got), got)
	}
	a := got[0]
	if a.ID != "i-111" || a.Name != "i-111" || a.Provider != drtypes.Amazon || a.Region != "us-east-1" ||
		a.Zone != "us-east-1a" || a.Size != "t3.medium" || a.Address != "10.0.0.2" || a.Started != launch.Unix() {
		t.Errorf("mapped wrong: %+v", a)
	}
	var labels map[string]string
	if err := json.Unmarshal(a.Labels, &labels); err != nil || labels["pool_id"] != "p1" {
		t.Errorf("Labels: got %s (%v)", a.Labels, err)
	}
}

func TestList_PublicIPWhenAllocated(t *testing.T) {
	client := &mockEC2Client{
		DescribeInstancesFunc: func(context.Context, *ec2.DescribeInstancesInput, ...func(*ec2.Options)) (*ec2.DescribeInstancesOutput, error) {
			return &ec2.DescribeInstancesOutput{Reservations: []types.Reservation{{Instances: []types.Instance{{
				InstanceId: aws.String("i-1"), PublicIpAddress: aws.String("54.1.1.1"),
				Tags: ec2Tags(map[string]string{"a": "b"}),
			}}}}}, nil
		},
	}
	p := &amazonConfig{service: client, allocPublicIP: true}
	got, err := p.List(context.Background(), map[string]string{"a": "b"})
	if err != nil || len(got) != 1 || got[0].Address != "54.1.1.1" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestList_PropagatesAPIError(t *testing.T) {
	client := &mockEC2Client{
		DescribeInstancesFunc: func(context.Context, *ec2.DescribeInstancesInput, ...func(*ec2.Options)) (*ec2.DescribeInstancesOutput, error) {
			return nil, errors.New("UnauthorizedOperation")
		},
	}
	p := &amazonConfig{service: client}
	if _, err := p.List(context.Background(), map[string]string{"a": "b"}); err == nil {
		t.Fatal("expected error")
	}
}
