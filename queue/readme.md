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

## Transactions

The consumer service manages transaction boundaries for both pull callbacks and push handlers. These examples require `db/v2` v2.1.0 and `queue/v3/middleware` with `NewAtomic` and `Atomic.Run`; those middleware APIs are absent from queue v3.1.0.

Import `github.com/global-torque/go-common/queue/v3/middleware`. Create the named callable `middleware.Atomic` value once during startup and inject or store it for handlers:

```go
atomic, err := middleware.NewAtomic(database)
if err != nil {
	return err
}
```

Construction does not start a scope. Each wrapped handler invocation or `Run` call starts one root [database transaction scope](../db/readme.md#transaction-scopes) from the original delivery context through `database.BeginScope(ctx, pgx.TxOptions{})`. The wrapper owns that scope through completion. Do not overlap it with HTTP Atomic or another root scope. Return errors from the handler; the wrapper rolls back on error, cancellation, or panic before commit, using bounded cleanup detached from cancellation. It commits on success and propagates failures and panics. A failed commit closes the scope and is returned without another rollback. Pass the scoped context sequentially to repositories using the same pool's `DB` adapter, and close rows and batches before completion. The adapter selects the transaction transparently; callers do not manage context keys. Do not use the raw pool for scoped work. Start a new root scope from the original context, not a completed scoped context. Nested transactions are savepoints, not independent commits.

The following examples use service-owned names such as `events`, `requests`, `provider`, `serviceName`, and `event`. Their claim, fencing, request storage, and provider policies belong to the service, not the queue module.

### Database-only work

Claim a domain event by service and event UUID, which is separate from the Pub/Sub delivery message ID. Record the delivery, apply the mutation, and complete the claim in one transaction:

```go
return atomic(func(scoped context.Context) error {
	claim, err := events.Claim(scoped, serviceName, event.UUID)
	if err != nil {
		return err
	}
	if claim.Completed {
		return nil // Persisted state proves the duplicate is complete.
	}
	if !claim.Owned {
		return errUnresolved
	}
	if err := events.RecordDelivery(scoped, claim, deliveryID); err != nil {
		return err
	}
	tag, err := database.Exec(scoped, "UPDATE accounts SET balance = balance + $1 WHERE id = $2", amount, accountID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errAccountNotFound
	}
	return events.Complete(scoped, claim) // Fenced by the claim's ownership token.
})(ctx)
```

The service's fenced completion must fail if ownership was lost. Return `nil` to acknowledge only after the wrapper confirms commit, or after persisted state proves completion.

Return retryable errors, including PostgreSQL `40001` during work or commit, for redelivery. Do not retry locally. If commit's outcome is unknown, check persisted state on redelivery before deciding whether to process again. `NewWithDeduper` runs its webhook claim and finalization outside the callback, so it does not put those steps in this transaction. For the same transport message ID, an in-flight claim can return false and cause nil/ACK without invoking the callback, even before the original delivery commits. For completion-only ACK, use a route without that outer deduper.

### External mutations

For a third-party object or Ethereum transaction, use two separate durable database transactions. Do not hold a transaction open while calling the provider.

Use two `atomic.Run` calls from the original `ctx`, without an outer scope. This example treats submission as the service's completion goal:

```go
var claim Claim
err := atomic.Run(ctx, func(scoped context.Context) error {
	var err error
	claim, err = events.Claim(scoped, serviceName, event.UUID)
	if err != nil {
		return err
	}
	if claim.Completed {
		return nil
	}
	if !claim.NewOwner {
		return errUnresolved
	}
	if err := events.RecordDelivery(scoped, claim, deliveryID); err != nil {
		return err
	}
	return requests.InsertIntent(scoped, claim, sanitizedRequest, idempotencyKey)
})
if err != nil {
	return err // Includes an unknown commit outcome: do not send.
}
if claim.Completed {
	return nil
}

result, err := provider.Send(ctx, request, idempotencyKey)
if err != nil {
	// Record failed or unknown status when possible, outside the provider call.
	return err
}

err = atomic.Run(ctx, func(scoped context.Context) error {
	if err := requests.MarkSubmitted(scoped, claim, result.ID); err != nil {
		return err
	}
	return events.Complete(scoped, claim) // Fenced completion marks the event reacted.
})
if err != nil {
	diagnostics.RecordSubmission(event.UUID, result.ID)
}
return err
```

`InsertIntent` stores the pending intent, sanitized request audit copy, and idempotency key in a separate request table. The provider receives the actual `request`, not the sanitized copy. Use the same idempotency key for every attempt of the same logical operation, even when the event is republished with a new transport ID. `NewOwner` means this invocation obtained the exclusive new claim; existing pending, failed, or unknown operations are never fresh claims, even after a lease expires. Only that owner, after a confirmed first commit, calls the provider once. The second transaction persists the provider ID and submitted status and marks the event reacted. A successful return confirms the second commit before acknowledgment.

The service-owned diagnostic records only the operation identity and accepted provider ID or hash independently for manual investigation. It records no request data, does not overwrite a potentially committed result, and does not authorize resend.

Handle failures without repeating the provider call:

- For a known rejection, record failed status if possible.
- For a timeout, crash, or uncertain provider result, record unknown status if possible, or leave it pending. Do not mark it definitively failed.
- If provider success is confirmed but persistence fails, preserve the available external ID or hash for manual investigation. Do not overwrite a possibly committed result or resend.
- If the process crashes after the first commit but before sending, the pending operation remains unresolved. Do not send on redelivery.
- If acknowledgment is lost after the second commit, redelivery finds proven completion and skips the provider call.

On redelivery, inspect persisted state. Return failure for unresolved pending, failed, or unknown operations, and acknowledge only proven completion. Investigate failures manually. Do not automatically reconcile or resend, even with the same idempotency key or after a claim lease expires. Broker redelivery does not authorize another external execution.

For Ethereum, persist a stable prebroadcast identity such as the signed transaction hash, network, and nonce before broadcasting. Persist the hash and submitted status afterward. Submitted does not mean confirmed on-chain. Confirmation and provider-specific policy remain service-owned.

## Retries and redelivery

Handle each delivery with one processing attempt. Make the operation idempotent because Pub/Sub can redeliver messages.

Commit completed database work before acknowledging. If persisted state confirms the event is complete, acknowledge and skip it. A committed pending external operation is not completed work.

For transient processing failures, return failure so Pub/Sub can redeliver the message. This includes PostgreSQL serialization errors (`SQLSTATE 40001`) during work or commit. Atomicity does not guarantee broker redelivery. On redelivery, check persisted state before processing; do not repeat an external mutation as described above.

Start a fresh callback invocation and database transaction for each redelivery. Do not retry locally, sleep, or republish. Pub/Sub does not perform transaction retries inside a delivery, so there is no guaranteed in-request transaction retry count.

- For pull listeners, a callback returning `nil` ACKs the message; an error NACKs it.
- For push handlers, return HTTP `204` only after committing completed work or recognizing proven completion, not merely because a pending operation was committed. Return `503` on failure. Pub/Sub treats `503` and all `4xx` responses as NACKs. An expired acknowledgment deadline can also trigger redelivery.
- Pub/Sub defaults to immediate redelivery and supports an optional exponential subscription retry policy. `pclient.CreateSubscription` sets a 5-minute minimum and 10-minute maximum backoff for subscriptions it creates. Pub/Sub may also apply separate [push backoff](https://docs.cloud.google.com/pubsub/docs/push) after negative acknowledgments or expired deadlines. The queue listener's reconnect loop handles connectivity, not message processing retries. See Google's [subscription retry policy](https://docs.cloud.google.com/pubsub/docs/subscription-retry-policy).
- The pull listener ACKs and skips only when `DeliveryAttempt` is present and greater than 10. `pubsubpush.MaxAttempts(n)` does the same when the attempt is present and greater than `n`. These are discard guards, not retry schedulers.

## Testing

Use `github.com/global-torque/go-common/queue/v3/qtests` with a Pub/Sub emulator.

## Gotchas

- Invalid route names fail at `Start`.
- Listener reconnect failures eventually panic so a process supervisor can
  restart the worker.
- `Must...` constructors log fatal on setup errors; use `New...` in libraries.
