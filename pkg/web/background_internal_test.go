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
package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maksim-paskal/kubernetes-manager/pkg/api"
	"github.com/maksim-paskal/kubernetes-manager/pkg/config"
	"github.com/maksim-paskal/kubernetes-manager/pkg/types"
	"github.com/maksim-paskal/kubernetes-manager/pkg/user"
	"github.com/maksim-paskal/kubernetes-manager/pkg/webhook"
	"github.com/maksim-paskal/kubernetes-manager/pkg/webhook/httpcall"
)

// startTestServerContext replaces the global server context for the test, the returned func stops the "server".
func startTestServerContext(t *testing.T) context.CancelFunc {
	t.Helper()

	serverCtx, shutdown := context.WithCancel(context.Background())

	oldContext := parentContext
	parentContext = serverCtx //nolint:fatcontext

	t.Cleanup(func() {
		parentContext = oldContext

		shutdown()
	})

	return shutdown
}

// background operations must survive the server shutdown, otherwise a start is interrupted with "context canceled".
//
//nolint:paralleltest // changes the global parentContext
func TestBackgroundContextSurvivesShutdown(t *testing.T) {
	shutdown := startTestServerContext(t)

	requestCtx, cancelRequest := context.WithCancel(user.Set(context.Background(), user.User{Name: "alice"}))

	ctx, cancel := newBackgroundContext(requestCtx)
	defer cancel()

	// the request is finished and the server is stopping
	cancelRequest()
	shutdown()

	if err := ctx.Err(); err != nil {
		t.Fatalf("background context must not be canceled by shutdown, got %v", err)
	}

	if got := user.Get(ctx).Name; got != "alice" {
		t.Fatalf("user must be copied to the background context, got %q", got)
	}

	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) > scaleMaxTime {
		t.Fatalf("background context must have the %s timeout, got %v", scaleMaxTime, deadline)
	}
}

// registers the job in the global registry and removes it when the test is finished.
func registerTestJob(t *testing.T, environment *api.Environment, replicas int32) backgroundJob {
	t.Helper()

	job, ok := startBackgroundJob(environment, replicas)
	if !ok {
		t.Fatalf("job of %s with replicas=%d must be registered", environment.Namespace, replicas)
	}

	t.Cleanup(func() { finishBackgroundJob(job) })

	return job
}

//nolint:paralleltest // uses the global registry of background jobs
func TestWaitBackgroundJobs(t *testing.T) {
	if !WaitBackgroundJobs(time.Millisecond) {
		t.Fatal("nothing is running, must not wait")
	}

	job := registerTestJob(t, &api.Environment{Cluster: "cluster", Namespace: "wait"}, 1)

	if WaitBackgroundJobs(3 * backgroundWaitInterval) {
		t.Fatal("job is running, must return false after the timeout")
	}

	go func() {
		time.Sleep(backgroundWaitInterval)
		finishBackgroundJob(job)
	}()

	if !WaitBackgroundJobs(time.Minute) {
		t.Fatal("must return true when the job is finished")
	}
}

// repeated clicks must not start the same operation twice, but a start after a pause must not be lost:
// the running start is waiting for AWS capacity, it sees the pause and stops.
//
//nolint:paralleltest // uses the global registry of background jobs
func TestStartBackgroundJobIsNotDuplicated(t *testing.T) {
	environment := &api.Environment{Cluster: "cluster", Namespace: "dedup"}
	other := &api.Environment{Cluster: "cluster", Namespace: "dedup-other"}

	first := registerTestJob(t, environment, 1)

	if _, ok := startBackgroundJob(environment, 1); ok {
		t.Fatal("second start of the same environment must be skipped")
	}

	registerTestJob(t, other, 1)

	registerTestJob(t, environment, 0)

	// start - pause - start: the second start must not be lost
	second := registerTestJob(t, environment, 1)

	if second.id == first.id {
		t.Fatal("start after the pause must be a new job")
	}

	// the old job must not unregister the new one
	finishBackgroundJob(first)

	if !isBackgroundJobRunning(second) {
		t.Fatal("finish of the replaced job must not remove the new job")
	}

	if _, ok := startBackgroundJob(environment, 1); ok {
		t.Fatal("start is running again, a click must be skipped")
	}

	finishBackgroundJob(second)

	registerTestJob(t, environment, 1)
}

// repeated pause is skipped, but pause after a start that followed the previous pause must run.
//
//nolint:paralleltest // uses the global registry of background jobs
func TestPauseIsNotDuplicated(t *testing.T) {
	environment := &api.Environment{Cluster: "cluster", Namespace: "pause-dedup"}

	registerTestJob(t, environment, 0)

	if _, ok := startBackgroundJob(environment, 0); ok {
		t.Fatal("second pause of the same environment must be skipped")
	}

	registerTestJob(t, environment, 1)

	// pause - start - pause: the last pause must not be lost
	registerTestJob(t, environment, 0)
}

// nothing is kept for environments without running jobs.
//
//nolint:paralleltest // uses the global registry of background jobs
func TestBackgroundOperationsAreForgotten(t *testing.T) {
	environment := &api.Environment{Cluster: "cluster", Namespace: "forgotten"}

	job, _ := startBackgroundJob(environment, 1)
	pause, _ := startBackgroundJob(environment, 0)

	finishBackgroundJob(job)
	finishBackgroundJob(pause)

	backgroundJobsLock.Lock()
	defer backgroundJobsLock.Unlock()

	if _, ok := backgroundOperations[environmentKey(environment)]; ok {
		t.Fatal("counter of the environment must be removed when its jobs are finished")
	}
}

// operations are not accepted after the HTTP server is stopped.
//
//nolint:paralleltest // uses the global registry of background jobs
func TestCloseBackgroundJobs(t *testing.T) {
	t.Cleanup(func() {
		backgroundJobsLock.Lock()
		backgroundClosed = false
		backgroundJobsLock.Unlock()
	})

	environment := &api.Environment{Cluster: "cluster", Namespace: "closed"}

	CloseBackgroundJobs()

	if _, ok := startBackgroundJob(environment, 1); ok {
		t.Fatal("must not register the job after the close")
	}

	if err := scaleInBackground(t.Context(), environment, 1, "test"); !errors.Is(err, errBackgroundClosed) {
		t.Fatalf("want errBackgroundClosed, got %v", err)
	}
}

// only not finished starts are reported as interrupted.
//
//nolint:paralleltest // changes global config and the registry of background jobs
func TestNotifyInterruptedJobs(t *testing.T) {
	var (
		lock     sync.Mutex
		notified []string
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)

		lock.Lock()

		notified = append(notified, string(body))
		lock.Unlock()

		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	oldWebHooks := config.Get().WebHooks

	t.Cleanup(func() { config.Get().WebHooks = oldWebHooks })

	config.Get().WebHooks = []config.WebHook{{
		Provider: webhook.ProviderHTTPCall,
		IDs:      []string{"cluster:interrupted-start", "cluster:interrupted-pause", "cluster:interrupted-finished", "cluster:interrupted-superseded"},
		Events:   []types.Event{types.EventStartFailed},
		Config:   httpcall.ProviderConfig{URL: server.URL, Body: "{{ .Message.Namespace }}: {{ .Message.Reason }}"},
	}}

	registerTestJob(t, &api.Environment{Cluster: "cluster", Namespace: "interrupted-start"}, 1)
	registerTestJob(t, &api.Environment{Cluster: "cluster", Namespace: "interrupted-pause"}, 0)

	// start that was followed by the pause of the same environment: the user paused it on purpose
	registerTestJob(t, &api.Environment{Cluster: "cluster", Namespace: "interrupted-superseded"}, 1)
	registerTestJob(t, &api.Environment{Cluster: "cluster", Namespace: "interrupted-superseded"}, 0)

	finished := registerTestJob(t, &api.Environment{Cluster: "cluster", Namespace: "interrupted-finished"}, 1)
	finishBackgroundJob(finished)

	NotifyInterruptedJobs()

	lock.Lock()
	defer lock.Unlock()

	if len(notified) != 1 || !strings.HasPrefix(notified[0], "interrupted-start: ") || !strings.Contains(notified[0], "interrupted by restart") {
		t.Fatalf("want one notification about interrupted-start (pause, finished and superseded jobs are not reported), got %q", notified)
	}
}
