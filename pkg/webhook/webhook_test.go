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
package webhook_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/maksim-paskal/kubernetes-manager/pkg/config"
	"github.com/maksim-paskal/kubernetes-manager/pkg/types"
	"github.com/maksim-paskal/kubernetes-manager/pkg/webhook"
	"github.com/maksim-paskal/kubernetes-manager/pkg/webhook/httpcall"
)

// one failed webhook must not skip the others and errors must be returned per provider.
func TestNewEvent(t *testing.T) { //nolint:paralleltest // changes global config
	var failedCalls, okCalls, otherEventCalls atomic.Int32

	failed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		failedCalls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer failed.Close()

	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		okCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer ok.Close()

	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		otherEventCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer other.Close()

	oldWebHooks := config.Get().WebHooks

	t.Cleanup(func() { config.Get().WebHooks = oldWebHooks })

	ids := []string{"cluster:namespace"}
	body := `{"text": "{{ .Message.Reason }}"}`

	config.Get().WebHooks = []config.WebHook{
		{Provider: webhook.ProviderHTTPCall, IDs: ids, Config: httpcall.ProviderConfig{URL: failed.URL, Body: body}},
		{Provider: webhook.ProviderHTTPCall, IDs: ids, Events: []types.Event{types.EventStartFailed}, Config: httpcall.ProviderConfig{URL: ok.URL, Body: body}},
		{Provider: webhook.ProviderHTTPCall, IDs: ids, Events: []types.Event{types.EventStop}, Config: httpcall.ProviderConfig{URL: other.URL, Body: body}},
		{Provider: webhook.ProviderHTTPCall, IDs: []string{"cluster:other"}, Config: httpcall.ProviderConfig{URL: other.URL, Body: body}},
	}

	err := webhook.NewEvent(t.Context(), types.WebhookMessage{
		Event:     types.EventStartFailed,
		Cluster:   "cluster",
		Namespace: "namespace",
		Reason:    "test",
	})

	var eventErr *webhook.EventError
	if !errors.As(err, &eventErr) {
		t.Fatalf("want EventError, got %v", err)
	}

	if len(eventErr.Errors) != 1 || !eventErr.Errors[0].IsNotification() {
		t.Fatalf("want one notification error, got %v", eventErr.Errors)
	}

	if failedCalls.Load() != 1 || okCalls.Load() != 1 || otherEventCalls.Load() != 0 {
		t.Fatalf("unexpected calls failed=%d ok=%d other=%d", failedCalls.Load(), okCalls.Load(), otherEventCalls.Load())
	}
}

// failed httpcall webhook is a start failure only if the webhook is marked as required for the start.
func TestNewEventStartRequired(t *testing.T) { //nolint:paralleltest // changes global config
	failed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer failed.Close()

	oldWebHooks := config.Get().WebHooks

	t.Cleanup(func() { config.Get().WebHooks = oldWebHooks })

	config.Get().WebHooks = []config.WebHook{
		{
			Provider:      webhook.ProviderHTTPCall,
			IDs:           []string{"cluster:namespace"},
			StartRequired: true,
			Config:        httpcall.ProviderConfig{URL: failed.URL, Body: "{}"},
		},
	}

	err := webhook.NewEvent(t.Context(), types.WebhookMessage{Event: types.EventStart, Cluster: "cluster", Namespace: "namespace"})

	var eventErr *webhook.EventError
	if !errors.As(err, &eventErr) || len(eventErr.Errors) != 1 {
		t.Fatalf("want one error, got %v", err)
	}

	if eventErr.Errors[0].IsNotification() {
		t.Fatal("startRequired webhook must not be treated as a notification")
	}
}
