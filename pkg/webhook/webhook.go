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
package webhook

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/maksim-paskal/kubernetes-manager/pkg/config"
	"github.com/maksim-paskal/kubernetes-manager/pkg/telemetry"
	"github.com/maksim-paskal/kubernetes-manager/pkg/types"
	"github.com/maksim-paskal/kubernetes-manager/pkg/webhook/aws"
	"github.com/maksim-paskal/kubernetes-manager/pkg/webhook/azure"
	"github.com/maksim-paskal/kubernetes-manager/pkg/webhook/httpcall"
	"github.com/pkg/errors"
)

// provider interface to process events.
type Provider interface {
	Init(webhook config.WebHook, webhookMessage types.WebhookMessage) error
	Process(ctx context.Context) error
}

// ProviderHTTPCall is a provider that only sends notifications (for example to slack).
const ProviderHTTPCall = "httpcall"

// ProviderError is error of one webhook.
type ProviderError struct {
	Provider string
	Err      error
	// webhook is marked as required for the start of environment
	StartRequired bool
}

func (e *ProviderError) Error() string {
	return e.Provider + ": " + e.Err.Error()
}

func (e *ProviderError) Unwrap() error {
	return e.Err
}

// IsNotification returns true if webhook only notifies users and does not manage infrastructure.
func (e *ProviderError) IsNotification() bool {
	return e.Provider == ProviderHTTPCall && !e.StartRequired
}

// EventError contains errors of all failed webhooks.
type EventError struct {
	Errors []*ProviderError
}

func (e *EventError) Error() string {
	messages := make([]string, 0, len(e.Errors))

	for _, err := range e.Errors {
		messages = append(messages, err.Error())
	}

	return "error while processing event: " + strings.Join(messages, "\n")
}

func (e *EventError) Unwrap() []error {
	errs := make([]error, 0, len(e.Errors))

	for _, err := range e.Errors {
		errs = append(errs, err)
	}

	return errs
}

// create new webbhok event,
// webhooks are processed independently (long running or failed webhook must not delay or skip the others),
// returns *EventError if some of the webhooks failed.
func NewEvent(ctx context.Context, message types.WebhookMessage) error {
	ctx, span := telemetry.Start(ctx, "webhook.NewEvent")
	defer span.End()

	id := message.Cluster + ":" + message.Namespace

	webhooks := config.Get().WebHooks
	results := make([]*ProviderError, len(webhooks))

	var wg sync.WaitGroup

	for i, condition := range webhooks {
		if !slices.Contains(condition.IDs, id) {
			continue
		}

		if len(condition.Events) != 0 && !slices.Contains(condition.Events, message.Event) {
			continue
		}

		wg.Add(1)

		go func(i int, condition config.WebHook) {
			defer wg.Done()

			// providers can change properties of the message, do not share the map between parallel webhooks
			conditionMessage := message
			conditionMessage.Properties = maps.Clone(message.Properties)

			err := processEvent(ctx, condition, conditionMessage)
			if err != nil {
				results[i] = &ProviderError{Provider: condition.Provider, Err: err, StartRequired: condition.StartRequired}
			}
		}(i, condition)
	}

	wg.Wait()

	eventError := &EventError{}

	for _, result := range results {
		if result != nil {
			eventError.Errors = append(eventError.Errors, result)
		}
	}

	if len(eventError.Errors) > 0 {
		return eventError
	}

	return nil
}

// test valid webhooks config.
func CheckConfig() error {
	for _, condition := range config.Get().WebHooks {
		provider, err := NewProvider(condition.Provider)
		if err != nil {
			return errors.Wrap(err, "find valid provider")
		}

		// init provider with null message.
		if err := provider.Init(condition, types.WebhookMessage{}); err != nil {
			if err != nil {
				return errors.Wrap(err, "find valid provider")
			}
		}
	}

	return nil
}

// process event.
func processEvent(ctx context.Context, condition config.WebHook, message types.WebhookMessage) error {
	ctx, span := telemetry.Start(ctx, "api.processEvent")
	defer span.End()

	provider, err := NewProvider(condition.Provider)
	if err != nil {
		return errors.Wrap(err, "find valid provider")
	}

	if err := provider.Init(condition, message); err != nil {
		return errors.Wrap(err, "provider init error")
	}

	return errors.Wrap(provider.Process(ctx), "provider processing error")
}

func NewProvider(provider string) (Provider, error) {
	switch provider {
	case "aws":
		return new(aws.Provider), nil
	case "azure":
		return new(azure.Provider), nil
	case "httpcall":
		return new(httpcall.Provider), nil
	default:
		return nil, errors.New("no provider was found " + provider)
	}
}
