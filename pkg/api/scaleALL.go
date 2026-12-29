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
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/maksim-paskal/kubernetes-manager/pkg/telemetry"
	"github.com/maksim-paskal/kubernetes-manager/pkg/types"
	"github.com/maksim-paskal/kubernetes-manager/pkg/webhook"
	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"
)

const (
	startFailedNotifyTimeout   = 30 * time.Second
	startFailedReasonMaxLength = 1000
)

var errStartInterrupted = errors.New("interrupted by restart of kubernetes-manager, start the environment again")

// ScaleALL scale namespace and process webhooks.
func (e *Environment) ScaleALL(ctx context.Context, replicas int32) error {
	ctx, span := telemetry.Start(ctx, "api.ScaleALL")
	defer span.End()

	// if scaleDown do nothing if environment have not pods
	if replicas == 0 {
		podInfo, err := e.GetPodsInfo(ctx)
		if err != nil {
			return errors.Wrap(err, "error while getting pods info")
		}

		if podInfo.PodsTotal == 0 {
			return nil
		}
	}

	processWebhook := make(chan error)
	processScale := make(chan error)

	go func() {
		eventType := types.EventStart
		eventReason := "Starting ..."
		eventEmoji := ":white_check_mark:"

		if replicas == 0 {
			eventType = types.EventStop
			eventReason = "Stopping ..."
			eventEmoji = ":no_entry:"
		}

		eventMessage := e.NewWebhookMessage(eventType)
		eventMessage.Reason = eventReason
		eventMessage.Properties["slackEmoji"] = eventEmoji

		processWebhook <- webhook.NewEvent(ctx, eventMessage)
	}()

	go func() {
		processScale <- e.ScaleNamespace(ctx, replicas)
	}()

	type Result struct {
		ErrProcessWebhook string
		ErrProcessScale   string
	}

	result := Result{}
	hasError := false

	webhookErr := <-processWebhook
	if webhookErr != nil {
		hasError = true
		result.ErrProcessWebhook = webhookErr.Error()
	}

	scaleErr := <-processScale
	if scaleErr != nil {
		hasError = true
		result.ErrProcessScale = scaleErr.Error()
	}

	if hasError {
		if replicas > 0 {
			e.notifyStartFailed(ctx, startFailures(webhookErr, scaleErr))
		}

		resultText, err := json.Marshal(result)
		if err != nil {
			log.WithError(err).Error("error while marshaling result")
		}

		return errors.New(string(resultText))
	}

	return nil
}

// startFailures returns errors that mean that environment was not started correctly.
// Errors of webhooks that only notify users (slack) are not start failures.
func startFailures(webhookErr error, scaleErr error) []error {
	failures := make([]error, 0)

	if scaleErr != nil {
		failures = append(failures, scaleErr)
	}

	var eventErr *webhook.EventError

	switch {
	case webhookErr == nil:
	case errors.As(webhookErr, &eventErr):
		for _, providerErr := range eventErr.Errors {
			if !providerErr.IsNotification() {
				failures = append(failures, providerErr)
			}
		}
	default:
		failures = append(failures, webhookErr)
	}

	return failures
}

// NotifyStartInterrupted sends start-failed event when the start was not finished before the shutdown.
func (e *Environment) NotifyStartInterrupted(ctx context.Context, timeout time.Duration) {
	e.notifyStartFailedWithTimeout(ctx, []error{errStartInterrupted}, timeout)
}

// notifyStartFailed sends webhook event to notify users (for example in slack) that environment was not started correctly,
// start is running in background and user does not see the error.
func (e *Environment) notifyStartFailed(ctx context.Context, failures []error) {
	e.notifyStartFailedWithTimeout(ctx, failures, startFailedNotifyTimeout)
}

func (e *Environment) notifyStartFailedWithTimeout(ctx context.Context, failures []error, timeout time.Duration) {
	if len(failures) == 0 {
		return
	}

	// ctx is usually already expired when start was failed by timeout
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()

	eventMessage := e.NewWebhookMessage(types.EventStartFailed)
	eventMessage.Reason = startFailedReason(failures)
	eventMessage.Properties["slackEmoji"] = ":x:"

	err := webhook.NewEvent(ctx, eventMessage)
	if err != nil {
		log.WithError(err).Error("error while sending start-failed event")
	}
}

var urlRegexp = regexp.MustCompile(`https?://[^\s"']+`)

var (
	// the match must end with a word character, so ":" and "." after the arn in the error text are not removed.
	arnRegexp       = regexp.MustCompile(`arn:aws[\w-]*:[^\s"',;]*[\w/*-]`)
	accountIDRegexp = regexp.MustCompile(`\b\d{12}\b`)
)

// redactAWSIdentifiers replaces arn with the name of the resource and hides account ids,
// reason is sent to external services (slack).
func redactAWSIdentifiers(text string) string {
	text = arnRegexp.ReplaceAllStringFunc(text, func(arn string) string {
		if i := strings.LastIndexAny(arn, ":/"); i >= 0 && i < len(arn)-1 {
			return arn[i+1:]
		}

		return "<arn>"
	})

	return accountIDRegexp.ReplaceAllString(text, "<id>")
}

// reasonSanitizer makes text safe to use inside json string in webhook templates.
var reasonSanitizer = strings.NewReplacer("\r\n", "; ", "\n", "; ", "\r", " ", "\t", " ", `"`, "'", `\`, "/")

// startFailedReason returns short single line text with errors,
// urls are removed because they can contain secrets, quotes and control characters are removed
// to reduce the risk of invalid json for webhooks that use Reason without escaping (toJson is still recommended).
func startFailedReason(failures []error) string {
	messages := make([]string, 0, len(failures))

	for _, err := range failures {
		messages = append(messages, err.Error())
	}

	reason := urlRegexp.ReplaceAllString("Start failed: "+strings.Join(messages, "; "), "<url>")
	reason = reasonSanitizer.Replace(redactAWSIdentifiers(reason))
	reason = strings.Map(replaceControlRune, reason)

	// do not send too long messages to webhooks
	if runes := []rune(reason); len(runes) > startFailedReasonMaxLength {
		reason = string(runes[:startFailedReasonMaxLength]) + "..."
	}

	return reason
}

// replaceControlRune replaces control characters and unicode line separators with space.
func replaceControlRune(r rune) rune {
	if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
		return ' '
	}

	return r
}
