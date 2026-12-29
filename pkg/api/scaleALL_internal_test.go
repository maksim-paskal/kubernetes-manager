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
package api

import (
	"errors"
	"strings"
	"testing"

	"github.com/maksim-paskal/kubernetes-manager/pkg/webhook"
)

func TestStartFailedReason(t *testing.T) {
	t.Parallel()

	reason := startFailedReason([]error{errors.New("databases: capacity"), errors.New("scale: forbidden")})
	if want := "Start failed: databases: capacity; scale: forbidden"; reason != want {
		t.Fatalf("want %q, got %q", want, reason)
	}

	// reason must be single line without characters that break json in webhook templates and without urls (secrets)
	dirty := startFailedReason([]error{
		errors.New("httpcall: Post \"https://hooks.slack.com/services/T000/B000/SECRET\": timeout\nsecond \\ line\ttab"),
	})
	for _, bad := range []string{"\n", "\t", "\"", "\\", "SECRET", "hooks.slack.com"} {
		if strings.Contains(dirty, bad) {
			t.Fatalf("reason %q must not contain %q", dirty, bad)
		}
	}

	if !strings.Contains(dirty, "<url>") || !strings.Contains(dirty, "second") {
		t.Fatalf("unexpected reason %q", dirty)
	}

	control := startFailedReason([]error{errors.New("a\x00b\x1bc\u2028d\u2029e")})
	if control != "Start failed: a b c d e" {
		t.Fatalf("control characters must be replaced, got %q", control)
	}

	long := startFailedReason([]error{errors.New(strings.Repeat("я", startFailedReasonMaxLength*2))})
	if got := len([]rune(long)); got != startFailedReasonMaxLength+len("...") {
		t.Fatalf("reason must be truncated, got %d runes", got)
	}
}

func TestStartFailures(t *testing.T) {
	t.Parallel()

	scaleErr := errors.New("scale failed")
	notifyErr := &webhook.ProviderError{Provider: webhook.ProviderHTTPCall, Err: errors.New("slack is down")}
	awsErr := &webhook.ProviderError{Provider: "aws", Err: errors.New("no capacity")}

	// only notification failed - environment is started
	if got := startFailures(&webhook.EventError{Errors: []*webhook.ProviderError{notifyErr}}, nil); len(got) != 0 {
		t.Fatalf("notification error is not start failure, got %v", got)
	}

	got := startFailures(&webhook.EventError{Errors: []*webhook.ProviderError{notifyErr, awsErr}}, scaleErr)
	if len(got) != 2 || !errors.Is(got[0], scaleErr) || !errors.Is(got[1], awsErr) {
		t.Fatalf("unexpected failures %v", got)
	}

	if got := startFailures(nil, nil); len(got) != 0 {
		t.Fatalf("unexpected failures %v", got)
	}
}

func TestRedactAWSIdentifiers(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "rds arn keeps the name",
			in:   "databases: arn:aws:rds:us-east-1:680378825273:db:rds-main-stage: InsufficientDBInstanceCapacity",
			want: "databases: rds-main-stage: InsufficientDBInstanceCapacity",
		},
		{
			name: "arn with a slash and a trailing dot",
			in:   "not authorized to perform sts:AssumeRole on arn:aws:iam::680378825273:role/some-role.",
			want: "not authorized to perform sts:AssumeRole on some-role.",
		},
		{name: "account id", in: "account 680378825273 has no capacity", want: "account <id> has no capacity"},
		{name: "other numbers are kept", in: "retry in 20 seconds, request 1234567", want: "retry in 20 seconds, request 1234567"},
		{name: "no arn", in: "plain text", want: "plain text"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := redactAWSIdentifiers(tt.in); got != tt.want {
				t.Fatalf("want %q, got %q", tt.want, got)
			}
		})
	}
}

func TestStartFailedReasonHidesAWSIdentifiers(t *testing.T) {
	t.Parallel()

	reason := startFailedReason([]error{errors.New("arn:aws:rds:us-east-1:680378825273:db:rds-main-stage: no capacity")})

	if strings.Contains(reason, "680378825273") || strings.Contains(reason, "arn:aws") || !strings.Contains(reason, "rds-main-stage") {
		t.Fatalf("unexpected reason %q", reason)
	}
}

func TestStartFailuresRequiredHTTPCall(t *testing.T) {
	t.Parallel()

	required := &webhook.ProviderError{Provider: webhook.ProviderHTTPCall, Err: errors.New("trigger failed"), StartRequired: true}

	got := startFailures(&webhook.EventError{Errors: []*webhook.ProviderError{required}}, nil)
	if len(got) != 1 || !errors.Is(got[0], required) {
		t.Fatalf("httpcall with startRequired is a start failure, got %v", got)
	}
}
