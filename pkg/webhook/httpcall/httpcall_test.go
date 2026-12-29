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
package httpcall_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/maksim-paskal/kubernetes-manager/pkg/config"
	"github.com/maksim-paskal/kubernetes-manager/pkg/types"
	"github.com/maksim-paskal/kubernetes-manager/pkg/webhook/httpcall"
	"github.com/pkg/errors"
)

func testHandler(t *testing.T) *mux.Router {
	t.Helper()

	mux := mux.NewRouter()

	test := func(r *http.Request) error {
		if contentType := r.Header.Get("Content-Type"); contentType != "application/json" {
			return errors.Errorf("bad content type: %s", contentType)
		}

		defer r.Body.Close()

		body, err := io.ReadAll(r.Body)
		if err != nil {
			return errors.Wrap(err, "io.ReadAll")
		}

		if !strings.Contains(string(body), "testEvent") {
			return errors.Errorf("bad body: %s", string(body))
		}

		return nil
	}

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		err := test(r)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			t.Error(err)
		} else {
			w.WriteHeader(http.StatusOK)
		}
	})

	return mux
}

func TestNotify(t *testing.T) {
	t.Parallel()

	ts := httptest.NewServer(testHandler(t))

	provider := httpcall.Provider{}

	conditions := config.WebHook{
		Provider: "notify",
		Config: httpcall.ProviderConfig{
			URL: ts.URL,
			Headers: map[string]string{
				"Content-Type": "application/json",
			},
			Body: `
{
	"blocks": [
		{
			"type": "section",
			"text": {
				"type": "mrkdwn",
				"text": "{{ .Message.Event }}"
			}
		}
	]
}`,
		},
	}
	message := types.WebhookMessage{
		Event:     "testEvent",
		Name:      "testName",
		Cluster:   "testCluster",
		Namespace: "testNamespace",
	}

	err := provider.Init(conditions, message)
	if err != nil {
		t.Fatal(err)
	}

	err = provider.Process(t.Context())
	if err != nil {
		t.Fatal(err)
	}
}

// error text can contain quotes and new lines, request body must stay valid json.
func TestStartFailedBodyIsValidJSON(t *testing.T) {
	t.Parallel()

	bodies := make(chan []byte, 1)

	ts := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()

		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}

		bodies <- body
	}))
	defer ts.Close()

	provider := httpcall.Provider{}

	conditions := config.WebHook{
		Provider: "httpcall",
		Events:   []types.Event{types.EventStartFailed},
		Config: httpcall.ProviderConfig{
			URL:  ts.URL,
			Body: `{ "text": {{ printf ":x: %s: %s" .Message.Namespace .Message.Reason | toJson }} }`,
		},
	}
	message := types.WebhookMessage{
		Event:     types.EventStartFailed,
		Namespace: "testNamespace",
		Reason:    "Start failed: databases: \"db\": InsufficientDBInstanceCapacity\nscale: forbidden",
	}

	if err := provider.Init(conditions, message); err != nil {
		t.Fatal(err)
	}

	if err := provider.Process(t.Context()); err != nil {
		t.Fatal(err)
	}

	body := <-bodies

	result := struct{ Text string }{}
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatalf("invalid json %q: %v", body, err)
	}

	if !strings.Contains(result.Text, "InsufficientDBInstanceCapacity") {
		t.Fatalf("unexpected text %q", result.Text)
	}
}

// request url can contain secrets, it must not be in the error.
func TestErrorHasNoURL(t *testing.T) {
	t.Parallel()

	ts := httptest.NewServer(http.NotFoundHandler())
	url := ts.URL + "/services/SECRETTOKEN"

	ts.Close() // connection will be refused

	provider := httpcall.Provider{}

	conditions := config.WebHook{
		Provider: "httpcall",
		Config:   httpcall.ProviderConfig{URL: url, Body: "{}"},
	}

	if err := provider.Init(conditions, types.WebhookMessage{}); err != nil {
		t.Fatal(err)
	}

	err := provider.Process(t.Context())
	if err == nil {
		t.Fatal("error expected")
	}

	if strings.Contains(err.Error(), "SECRETTOKEN") {
		t.Fatalf("error must not contain url: %v", err)
	}
}

// invalid url is reported by http.NewRequest with the full url, it must not be in the error.
func TestInvalidURLHasNoSecret(t *testing.T) {
	t.Parallel()

	provider := httpcall.Provider{}

	conditions := config.WebHook{
		Provider: "httpcall",
		Config:   httpcall.ProviderConfig{URL: "https://hooks.slack.com/services/T0/B0/SECRETTOKEN%zz", Body: "{}"},
	}

	if err := provider.Init(conditions, types.WebhookMessage{}); err != nil {
		t.Fatal(err)
	}

	err := provider.Process(t.Context())
	if err == nil {
		t.Fatal("error expected")
	}

	if strings.Contains(err.Error(), "SECRETTOKEN") {
		t.Fatalf("error must not contain url: %v", err)
	}
}
