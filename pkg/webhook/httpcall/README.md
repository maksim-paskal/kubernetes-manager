# Send http request

Can be used to send http requests to a webhook. For example slack notifications.

```yaml
webhooks: 
- provider: httpcall
  ids:
  - cluster:namespace
  config:
    url: https://hooks.slack.com/services/xxx/xxx/xxx
    headers:
      Content-Type: application/json
    body: |
      {
        "blocks": [
          {
            "type": "section",
            "text": {
              "type": "mrkdwn",
              "text": ":ghost: {{ .Message.Namespace }} <https://kubernetes-manager.com/{{ .Message.Cluster }}:{{ .Message.Namespace }}/settings|{{ .Message.Reason }}>"
            }
          }
        ]
      }
```

## Notify about failed start

When environment start fails (for example AWS has no capacity to start a database), event `start-failed` is sent, `{{ .Message.Reason }}` contains the error.
Webhook without `events` receives all events, to receive only failed starts set `events`. `Reason` of this event is
single line text without quotes, backslashes and urls, but it is still recommended to use `toJson` to keep the request body valid:

```yaml
webhooks: 
- provider: httpcall
  ids:
  - cluster:namespace
  events:
  - start-failed
  config:
    url: https://hooks.slack.com/services/xxx/xxx/xxx
    headers:
      Content-Type: application/json
    body: |
      {
        "text": {{ printf ":x: %s: %s" .Message.Namespace .Message.Reason | toJson }}
      }
```

By default a failed `httpcall` webhook (for example slack is down) only notifies and does not mean that the environment
was not started, so it does not produce `start-failed`. If the start of environment depends on the called service,
set `startRequired: true` on the webhook (next to `provider`, `ids` and `events`).

All webhooks of one event are called in parallel, failed or long running webhook (for example AWS waiting for database capacity)
does not delay or skip the others.

## Upgrade notes

- Webhooks of one event are called in parallel, **in no particular order**. Do not rely on a notification
  (for example slack "Starting ...") being sent before `aws` or `azure` webhook starts.
- Webhook without `events` receives **all** events, including `start-failed`. If the body is a fixed text written for start/stop
  (for example "environment started"), add `events` to the webhook or use `{{ .Message.Reason }}` in the body,
  otherwise users will get a misleading message when the start fails.

