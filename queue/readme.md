# queue

Import path: `github.com/global-torque/go-common/queue/v3`

Route-based Google Pub/Sub pull listener for workers. It wraps
`queue/pclient` listeners and can optionally deduplicate webhook
deliveries.

## Use For

- Long-running pull-subscription workers.
- Routing Pub/Sub messages by route name to webhook or raw-message
  callbacks.
- Message-level deduplication backed by service-owned storage.

## Do Not Use For

- Pub/Sub push HTTP endpoints. Use `queue/pubsubpush` and normal server routes.
- One-off publishing. Use `queue/pclient` directly.

## Key APIs

- `PubSubListener`
- `PubSubRoute`
- `Deduper`
- `New(routes)`
- `MustNew(routes)`
- `NewWithDeduper(routes, service, deduper)`
- `MustNewWithDeduper(routes, service, deduper)`
- `(*PubSubListener).Start(ctx)`
- `(*PubSubListener).Close()`
- `(*PubSubListener).AddRoutes(routes)`
- `(*PubSubListener).RouteStates()`
- `(*PubSubListener).TopicExist(ctx, topic)`
- `(*PubSubListener).SubscriptionExist(ctx, subscription)`

## Configuration

- `PUBSUB_RECONNECT_WINDOW`: optional Go duration such as `5m`. Overrides the
  listener reconnect-or-panic window.
- Uses `queue/pclient` config for Pub/Sub connection.

## Wiring Pattern

```go
listener, err := queue.New([]queue.PubSubRoute{
	{
		Name:             "webhooks",
		Topic:            topic,
		Subscription:     subscription,
		WebhooksListener: processor.HandleWebhook,
	},
})
if err != nil {
	return err
}
defer listener.Close()

return listener.Start(ctx)
```

Valid route names are exactly:

- `webhooks`
- `messages`

## Route State and Existence Checks

`RouteStates` returns a synchronized copy in configured route order. Each entry contains its topic, subscription, and local listener-loop state. `RouteStartup` precedes the first receive attempt. `RouteRunning` means subscription lookup succeeded and the listener is about to call `Receive`; it does not confirm streaming connectivity, message receipt, or delivery. The Pub/Sub client can retry internally while the state remains `RouteRunning`. `RouteReconnecting` means the outer loop is retrying after a receive attempt returned an error. `RouteStopped` means the outer listener loop exited. Mutating the returned slice does not change listener state.

`PubSubListener.TopicExist` and `SubscriptionExist` make one metadata lookup without retrying. Not-found returns `(false, nil)`; other errors are returned. Pass a deadline in the context when the lookup needs a time bound.

The corresponding `pclient.Client.TopicExistNoRetry` and `SubscriptionExistNoRetry` methods also make one metadata lookup. Existing `pclient.Client.TopicExist` and `SubscriptionExist` methods keep their retry behavior.

`pclient.Client.ListenRawMsgsWithOnConnected` and `ListenWebhooksWithOnConnected` preserve the existing listener behavior and invoke the supplied callback after subscription lookup succeeds, immediately before calling `Subscriber.Receive`. The callback does not confirm streaming connectivity, message receipt, or delivery. Existing listener methods remain available and unchanged for callers that do not need the callback.

## Deduplication

`NewWithDeduper` wraps webhook callbacks with:

1. `Claim`
2. callback execution
3. `MarkProcessed` or `MarkFailed`

Raw message callbacks are not dedup-wrapped.

## Retries and redelivery

Handle each delivery with one processing attempt. Make the operation idempotent because Pub/Sub can redeliver messages.

Commit the database transaction before acknowledging. If idempotency checks show the work already committed, acknowledge and skip it.

For transient processing failures, return failure so Pub/Sub can redeliver the whole message. This includes PostgreSQL serialization errors (`SQLSTATE 40001`) during work or commit.

Start a fresh callback invocation and database transaction for each redelivery. Do not retry locally, sleep, or republish. Pub/Sub does not perform transaction retries inside a delivery, so there is no guaranteed in-request transaction retry count.

- For pull listeners, a callback returning `nil` ACKs the message; an error NACKs it.
- For push handlers, return HTTP `204` after commit or recognizing committed work. Return `503` on failure. Pub/Sub treats `503` and all `4xx` responses as NACKs. An expired acknowledgment deadline can also trigger redelivery.
- Pub/Sub defaults to immediate redelivery and supports an optional exponential subscription retry policy. `pclient.CreateSubscription` sets a 5-minute minimum and 10-minute maximum backoff for subscriptions it creates. Pub/Sub may also apply separate [push backoff](https://docs.cloud.google.com/pubsub/docs/push) after negative acknowledgments or expired deadlines. The queue listener's reconnect loop handles connectivity, not message processing retries. See Google's [subscription retry policy](https://docs.cloud.google.com/pubsub/docs/subscription-retry-policy).
- The pull listener ACKs and skips only when `DeliveryAttempt` is present and greater than 10. `pubsubpush.MaxAttempts(n)` does the same when the attempt is present and greater than `n`. These are discard guards, not retry schedulers.

## Testing

Use `github.com/global-torque/go-common/queue/v3/qtests` with a Pub/Sub emulator.

## Gotchas

- Invalid route names fail at `Start`.
- Listener reconnect failures eventually panic so a process supervisor can
  restart the worker.
- `Must...` constructors log fatal on setup errors; use `New...` in libraries.
