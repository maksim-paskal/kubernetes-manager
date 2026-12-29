/*
Copyright paskal.maksim@gmail.com
Licensed under the Apache License, Version 2.0 (the "License")
you may not use this file except in compliance with the License.
You may obtain a copy of the License at
http://www.apache.org/licenses/LICENSE-2.0
Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/
package aws

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/rds"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"
	"github.com/aws/smithy-go"
)

// fakeRDS returns statuses one by one (the last one is repeated) and fails StartDBInstance with startErrs.
type fakeRDS struct {
	statuses   []string
	startErrs  []error
	describes  int
	starts     int
	stops      int
	describeFn func() error
}

func (f *fakeRDS) DescribeDBInstances(_ context.Context, _ *rds.DescribeDBInstancesInput, _ ...func(*rds.Options)) (*rds.DescribeDBInstancesOutput, error) {
	if f.describeFn != nil {
		if err := f.describeFn(); err != nil {
			return nil, err
		}
	}

	status := f.statuses[min(f.describes, len(f.statuses)-1)]
	f.describes++

	return &rds.DescribeDBInstancesOutput{
		DBInstances: []rdstypes.DBInstance{{
			DBInstanceIdentifier: aws.String("db"),
			DBInstanceStatus:     aws.String(status),
		}},
	}, nil
}

func (f *fakeRDS) StartDBInstance(_ context.Context, _ *rds.StartDBInstanceInput, _ ...func(*rds.Options)) (*rds.StartDBInstanceOutput, error) {
	var err error

	if f.starts < len(f.startErrs) {
		err = f.startErrs[f.starts]
	}

	f.starts++

	return &rds.StartDBInstanceOutput{}, err
}

func (f *fakeRDS) StopDBInstance(_ context.Context, _ *rds.StopDBInstanceInput, _ ...func(*rds.Options)) (*rds.StopDBInstanceOutput, error) {
	f.stops++

	return &rds.StopDBInstanceOutput{}, nil
}

func fastPolicy() retryPolicy {
	return retryPolicy{Delay: time.Millisecond, MaxDuration: 5 * time.Second}
}

func capacityError() error {
	return &rdstypes.InsufficientDBInstanceCapacityFault{
		Message: aws.String("no capacity for db.m9g.xlarge in us-east-1a"),
	}
}

func TestStartDatabase(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		client     *fakeRDS
		wantStarts int
		wantErr    bool
	}{
		{name: "stopped", client: &fakeRDS{statuses: []string{"stopped"}}, wantStarts: 1},
		{name: "already available", client: &fakeRDS{statuses: []string{"available"}}, wantStarts: 0},
		{name: "already starting", client: &fakeRDS{statuses: []string{"starting"}}, wantStarts: 0},
		{
			name:       "capacity then ok",
			client:     &fakeRDS{statuses: []string{"stopped"}, startErrs: []error{capacityError(), capacityError()}},
			wantStarts: 3,
		},
		{
			name:       "wait for stopping",
			client:     &fakeRDS{statuses: []string{"stopping", "stopping", "stopped"}},
			wantStarts: 1,
		},
		{name: "failed status", client: &fakeRDS{statuses: []string{"failed"}}, wantStarts: 0, wantErr: true},
		{name: "storage full", client: &fakeRDS{statuses: []string{"storage-full"}}, wantStarts: 0, wantErr: true},
		{name: "incompatible status", client: &fakeRDS{statuses: []string{"incompatible-network"}}, wantStarts: 0, wantErr: true},
		{
			name:       "other error is not retried",
			client:     &fakeRDS{statuses: []string{"stopped"}, startErrs: []error{&rdstypes.InvalidDBInstanceStateFault{}}},
			wantStarts: 1,
			wantErr:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			err := startDatabase(ctx, tt.client, aws.String("arn"), fastPolicy(), nil)
			if (err != nil) != tt.wantErr {
				t.Fatalf("wantErr=%v, got %v", tt.wantErr, err)
			}

			if tt.client.starts != tt.wantStarts {
				t.Fatalf("want %d starts, got %d", tt.wantStarts, tt.client.starts)
			}
		})
	}
}

func TestStartDatabaseContextDone(t *testing.T) {
	t.Parallel()

	client := &fakeRDS{statuses: []string{"stopped"}, startErrs: []error{
		capacityError(), capacityError(), capacityError(), capacityError(), capacityError(), capacityError(),
	}}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	err := startDatabase(ctx, client, aws.String("arn"), retryPolicy{Delay: 15 * time.Millisecond, MaxDuration: time.Minute}, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want deadline exceeded, got %v", err)
	}

	if !strings.Contains(err.Error(), "InsufficientDBInstanceCapacity") {
		t.Fatalf("error must contain the capacity reason, got %v", err)
	}
}

func TestStopDatabase(t *testing.T) {
	t.Parallel()

	for status, wantStops := range map[string]int{"available": 1, "stopped": 0} {
		client := &fakeRDS{statuses: []string{status}}

		if err := stopDatabase(context.Background(), client, aws.String("arn")); err != nil {
			t.Fatal(err)
		}

		if client.stops != wantStops {
			t.Fatalf("status %s: want %d stops, got %d", status, wantStops, client.stops)
		}
	}
}

func TestStartDatabaseMaxDuration(t *testing.T) {
	t.Parallel()

	errs := make([]error, 1000)
	for i := range errs {
		errs[i] = capacityError()
	}

	client := &fakeRDS{statuses: []string{"stopped"}, startErrs: errs}

	// context has no deadline, retries must be limited by policy
	err := startDatabase(context.Background(), client, aws.String("arn"), retryPolicy{Delay: 5 * time.Millisecond, MaxDuration: 30 * time.Millisecond}, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want deadline exceeded, got %v", err)
	}
}

// environment was paused while waiting for capacity, database must not be started later.
func TestStartDatabasePaused(t *testing.T) {
	t.Parallel()

	client := &fakeRDS{statuses: []string{"stopped"}, startErrs: []error{capacityError(), capacityError(), capacityError(), capacityError()}}

	checks := 0
	stillWanted := func(context.Context) bool {
		checks++

		return false
	}

	if err := startDatabase(context.Background(), client, aws.String("arn"), fastPolicy(), stillWanted); err != nil {
		t.Fatal(err)
	}

	// nothing is started while the environment is paused, retries are stopped only by consecutive checks
	if client.starts != 1 || checks != pausedChecksToStopRetries {
		t.Fatalf("want 1 start and %d checks, got %d starts and %d checks", pausedChecksToStopRetries, client.starts, checks)
	}
}

// one wrong check (namespace is still scaling up) must not stop retries.
func TestStartDatabaseStillWantedResets(t *testing.T) {
	t.Parallel()

	errs := make([]error, 10)
	for i := range errs {
		errs[i] = capacityError()
	}

	client := &fakeRDS{statuses: []string{"stopped"}, startErrs: errs}

	answers := []bool{false, true, false, false}
	// attempts: 1 (capacity), check false, check true, attempt 2 (capacity), check false, check false -> canceled
	wantStarts := 2
	checks := 0
	stillWanted := func(context.Context) bool {
		answer := answers[checks]
		checks++

		return answer
	}

	if err := startDatabase(context.Background(), client, aws.String("arn"), fastPolicy(), stillWanted); err != nil {
		t.Fatal(err)
	}

	if checks != len(answers) || client.starts != wantStarts {
		t.Fatalf("want %d checks and %d starts, got %d checks and %d starts", len(answers), wantStarts, checks, client.starts)
	}
}

// deadline during the attempt must not hide why we were waiting.
func TestRetryKeepsReasonOnDeadline(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	calls := 0
	err := retryUntilDone(ctx, "db", fastPolicy(), nil, func(ctx context.Context) (string, error) {
		calls++
		if calls == 1 {
			return "InsufficientDBInstanceCapacity", nil
		}

		cancel()

		return "", ctx.Err()
	})

	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "InsufficientDBInstanceCapacity") {
		t.Fatalf("error must contain the reason and ctx error, got %v", err)
	}

	// error without previous retry reason is returned as is
	err = retryUntilDone(context.Background(), "db", fastPolicy(), nil, func(context.Context) (string, error) {
		return "", errors.New("boom")
	})
	if err == nil || err.Error() != "boom" {
		t.Fatalf("unexpected error %v", err)
	}
}

func TestDatabaseName(t *testing.T) {
	t.Parallel()

	if got := databaseName(aws.String("arn:aws:rds:us-east-1:123456789012:db:rds-main-stage")); got != "rds-main-stage" {
		t.Fatalf("unexpected name %q", got)
	}

	if got := databaseName(nil); got != "" {
		t.Fatalf("unexpected name %q", got)
	}
}

type fakeEC2 struct {
	startErrs []error
	starts    int
}

func (f *fakeEC2) StartInstances(_ context.Context, _ *ec2.StartInstancesInput, _ ...func(*ec2.Options)) (*ec2.StartInstancesOutput, error) {
	var err error

	if f.starts < len(f.startErrs) {
		err = f.startErrs[f.starts]
	}

	f.starts++

	return &ec2.StartInstancesOutput{}, err
}

func (f *fakeEC2) StopInstances(_ context.Context, _ *ec2.StopInstancesInput, _ ...func(*ec2.Options)) (*ec2.StopInstancesOutput, error) {
	return &ec2.StopInstancesOutput{}, nil
}

func TestStartInstances(t *testing.T) {
	t.Parallel()

	capacity := &smithy.GenericAPIError{Code: errCodeInsufficientInstanceCapacity, Message: "no capacity"}
	denied := &smithy.GenericAPIError{Code: "UnauthorizedOperation", Message: "denied"}
	stopping := &smithy.GenericAPIError{Code: errCodeIncorrectInstanceState, Message: "instance is stopping"}

	client := &fakeEC2{startErrs: []error{capacity, capacity}}
	if err := startInstances(context.Background(), client, []string{"i-1"}, fastPolicy(), nil); err != nil {
		t.Fatal(err)
	}

	if client.starts != 3 {
		t.Fatalf("want 3 starts, got %d", client.starts)
	}

	// start right after the pause: instance is still stopping
	client = &fakeEC2{startErrs: []error{stopping, stopping}}
	if err := startInstances(context.Background(), client, []string{"i-1"}, fastPolicy(), nil); err != nil {
		t.Fatal(err)
	}

	if client.starts != 3 {
		t.Fatalf("want 3 starts, got %d", client.starts)
	}

	// other errors are not retried
	client = &fakeEC2{startErrs: []error{denied}}

	err := startInstances(context.Background(), client, []string{"i-1"}, fastPolicy(), nil)
	if err == nil || client.starts != 1 {
		t.Fatalf("want error without retries, got err=%v starts=%d", err, client.starts)
	}

	if !strings.Contains(err.Error(), "starting instances") {
		t.Fatalf("error must name instances, got %v", err)
	}
}
