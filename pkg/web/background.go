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
	"strconv"
	"sync"
	"time"

	"github.com/maksim-paskal/kubernetes-manager/pkg/api"
	"github.com/maksim-paskal/kubernetes-manager/pkg/telemetry"
	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"
	"go.opentelemetry.io/otel/trace"
)

var errBackgroundClosed = errors.New("kubernetes-manager is shutting down, try again in a minute")

const (
	backgroundWaitInterval = 100 * time.Millisecond
	// time to send the notification about operations that were interrupted by the shutdown.
	interruptedNotifyTimeout = 10 * time.Second
)

type backgroundJob struct {
	environment *api.Environment
	replicas    int32
	// unique number of the job, the same environment can have an old and a new job with the same key
	id uint64
	// value of the operations counter of the environment when the job was registered
	operations uint64
}

var (
	backgroundJobsLock sync.Mutex
	// not finished start/pause operations, key is the environment and the direction of the operation.
	backgroundJobs = make(map[string]backgroundJob)
	// number of registered operations of every environment with not finished jobs.
	// A running job is repeated by the user (and must be skipped) only if nothing was registered after it:
	// start - pause - start is three operations, the first start sees the pause and stops, the last start must run.
	backgroundOperations = make(map[string]uint64)
	backgroundJobSeq     uint64
	// new operations are rejected after the HTTP server is stopped, nobody waits for them.
	backgroundClosed bool
)

func backgroundJobKey(environment *api.Environment, replicas int32) string {
	return environmentKey(environment) + ":" + strconv.Itoa(int(replicas))
}

func environmentKey(environment *api.Environment) string {
	return environment.Cluster + ":" + environment.Namespace
}

// startBackgroundJob registers the operation, returns false if the same operation is already running
// or new operations are not accepted any more.
func startBackgroundJob(environment *api.Environment, replicas int32) (backgroundJob, bool) {
	backgroundJobsLock.Lock()
	defer backgroundJobsLock.Unlock()

	if backgroundClosed {
		return backgroundJob{}, false
	}

	environmentKey := environmentKey(environment)
	key := backgroundJobKey(environment, replicas)

	if running, ok := backgroundJobs[key]; ok && running.operations == backgroundOperations[environmentKey] {
		return backgroundJob{}, false
	}

	backgroundOperations[environmentKey]++
	backgroundJobSeq++

	job := backgroundJob{
		environment: environment,
		replicas:    replicas,
		id:          backgroundJobSeq,
		operations:  backgroundOperations[environmentKey],
	}
	backgroundJobs[key] = job

	return job, true
}

func finishBackgroundJob(job backgroundJob) {
	backgroundJobsLock.Lock()
	defer backgroundJobsLock.Unlock()

	key := backgroundJobKey(job.environment, job.replicas)

	// the job can be replaced by a newer one
	if running, ok := backgroundJobs[key]; ok && running.id == job.id {
		delete(backgroundJobs, key)
	}

	// forget the environment when nothing is running for it
	_, startRunning := backgroundJobs[backgroundJobKey(job.environment, 1)]
	_, pauseRunning := backgroundJobs[backgroundJobKey(job.environment, 0)]

	if !startRunning && !pauseRunning {
		delete(backgroundOperations, environmentKey(job.environment))
	}
}

// isBackgroundJobRunning returns true if the job is registered and no other operation of the environment
// was registered after it (a start that was stopped by the following pause is not running any more).
func isBackgroundJobRunning(job backgroundJob) bool {
	backgroundJobsLock.Lock()
	defer backgroundJobsLock.Unlock()

	running, ok := backgroundJobs[backgroundJobKey(job.environment, job.replicas)]

	return ok && running.id == job.id && job.operations == backgroundOperations[environmentKey(job.environment)]
}

func runningBackgroundJobs() []backgroundJob {
	backgroundJobsLock.Lock()
	defer backgroundJobsLock.Unlock()

	jobs := make([]backgroundJob, 0, len(backgroundJobs))

	for _, job := range backgroundJobs {
		jobs = append(jobs, job)
	}

	return jobs
}

// CloseBackgroundJobs rejects new start/pause operations, call it when the HTTP server is stopped
// and before WaitBackgroundJobs: a request that is still running after the server shutdown timeout
// must not start an operation that nobody waits for.
func CloseBackgroundJobs() {
	backgroundJobsLock.Lock()
	defer backgroundJobsLock.Unlock()

	backgroundClosed = true
}

// newBackgroundContext returns context for operation that is running after the response is sent.
// It must not be canceled by the server shutdown (a pod is restarted by node rotation or deploy),
// otherwise a start is interrupted and the environment stays half started with "context canceled" error.
func newBackgroundContext(requestCtx context.Context) (context.Context, context.CancelFunc) {
	ctx := copyContextSecurity(requestCtx, context.WithoutCancel(parentContext))

	return context.WithTimeout(ctx, scaleMaxTime)
}

// scaleInBackground scales the environment after the response is sent,
// WaitBackgroundJobs waits for it on shutdown.
// The same operation of the same environment is not started twice (repeated clicks while a start is waiting
// for AWS capacity must not create parallel retries and duplicated notifications), but a start after a pause is always
// started: the previous start sees the pause and stops.
// It returns errBackgroundClosed when the server is shutting down.
func scaleInBackground(requestCtx context.Context, environment *api.Environment, replicas int32, spanName string) error {
	job, ok := startBackgroundJob(environment, replicas)
	if !ok {
		backgroundJobsLock.Lock()
		closed := backgroundClosed
		backgroundJobsLock.Unlock()

		if closed {
			return errBackgroundClosed
		}

		log.Infof("%s is already running for %s, skip", spanName, environment.ID)

		return nil
	}

	// context must be created before the goroutine, the request is finished after the response
	ctx, cancel := newBackgroundContext(requestCtx)

	go func() {
		defer finishBackgroundJob(job)
		defer cancel()

		ctx, span := telemetry.Start(ctx, spanName, trace.WithNewRoot())
		defer span.End()

		err := environment.ScaleALL(ctx, replicas)
		if err != nil {
			log.WithError(err).Error()
		}
	}()

	return nil
}

// WaitBackgroundJobs waits for not finished start/pause operations,
// returns false if some of them are still running after the timeout.
func WaitBackgroundJobs(timeout time.Duration) bool {
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	ticker := time.NewTicker(backgroundWaitInterval)
	defer ticker.Stop()

	for len(runningBackgroundJobs()) > 0 {
		select {
		case <-timer.C:
			return false
		case <-ticker.C:
		}
	}

	return true
}

// NotifyInterruptedJobs sends "start-failed" event for starts that are still running,
// call it before the exit when WaitBackgroundJobs returned false: nobody else will tell the users that they must start again.
func NotifyInterruptedJobs() {
	var wg sync.WaitGroup

	for _, job := range runningBackgroundJobs() {
		if job.replicas == 0 {
			continue
		}

		wg.Add(1)

		go func(job backgroundJob) {
			defer wg.Done()

			// the job can be finished or stopped by the following pause while we were collecting the list
			if !isBackgroundJobRunning(job) {
				return
			}

			job.environment.NotifyStartInterrupted(context.Background(), interruptedNotifyTimeout)
		}(job)
	}

	wg.Wait()
}
