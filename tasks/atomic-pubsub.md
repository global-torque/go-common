# Commit a Pub/Sub reaction before acknowledging delivery

**Proposal for independent review.** No implementation, release or service change is authorized. Stage 1 proposes an additive `go-common` API. Stage 2 describes a separate `evm-api` adoption that needs its own approval.

Wrap a short, sequential, database-only reaction with `atomic(handler)(ctx)`. Put the claim, delivery record, business writes and completion in one callback using the same scoped context and PostgreSQL pool. A worker that stops before commit must not leave a new lease blocking the next delivery.

If a handler calls an external provider, do not wrap the handler. Use `atomic.Run(ctx, fn)` for each short database step. The first commit deliberately preserves the pending operation across an interruption. The [examples for both modes](../queue/readme.md#transactions) describe the proposed API. `queue/v3.1.0` does not provide it.

## Why wrap the callback?

At `go-common` `cf1cefc`, [HTTP Atomic](../server/middleware/atomic.md) withholds the response until commit. For Pub/Sub, withhold the callback's successful return instead. Echo cannot cover pull. Wrapping the whole listener would include validation, unrelated commands and external calls that PostgreSQL cannot undo.

[PubSubListener.Start](../queue/pubsub.go) accepts `webhooks` and `messages`. `NewWithDeduper` wraps only pull webhooks by transport message ID. Its outer `Claim` and `MarkProcessed` or `MarkFailed` remain outside Atomic even if the callback opts in. A republished event can have a different message ID. Keep eligibility, event identity, claims and outcomes service-owned. Do not change `Deduper` or install middleware automatically.

## Stage 1: queue/v3

1. In `github.com/global-torque/go-common/queue/v3/middleware`, add `NewAtomic` returning `(Atomic, error)` with `type Atomic func(func(context.Context) error) func(context.Context) error`. At startup, call `atomic, err := middleware.NewAtomic(database)` once and handle the setup error. Capture only the narrow `BeginScope(context.Context, pgx.TxOptions) (context.Context, pgx.Tx, error)` dependency. Pass `middleware.Atomic` to the handler explicitly. Do not look up the database or runner in globals or context. Do not import Echo, `server` or `i-models` into this package.
2. Bind the validated delivery and plan in a closure for `atomic(handler)(ctx)`. Implement `func (atomic Atomic) Run(ctx context.Context, fn func(context.Context) error) error` as `return atomic(fn)(ctx)`. Both forms share one transaction implementation and the following guarantees.
3. Start one root scope per invocation with default transaction options and the original delivery context. If begin fails, return the error without running the callback. Pass the derived context to the callback once. Keep metadata, deadlines and cancellation. Use [scope-aware DB methods](../db/readme.md#transaction-scopes) sequentially on the same pool throughout. Close rows and batches before returning. No raw `.Pool`, detached work, nested root or overlapping HTTP Atomic. A nested `Begin` creates a savepoint. Releasing it cannot commit independently. Never reuse a completed scope's context.
4. Roll back only on callback failure, cancellation or panic before commit. Use a short, bounded cleanup context detached from cancellation, as in [server Atomic](../server/middleware/atomic.go). Retain any unexpected rollback error alongside the original causes. After panic cleanup, propagate the original panic.
5. Return `nil` only after successful commit. Never roll back after a commit attempt. [db/v2.1.0](../db/scope.go) closes the scope and `pgxpool.Tx.Commit` releases the connection even on error. Preserve callback, cancellation and commit causes for `errors.Is`. For SQLSTATE `40001` during work or commit, `errors.As` must recover the original `*pgconn.PgError`. Do not map errors to generic HTTP failures. A lost commit response leaves the outcome unknown. Never retry locally, sleep, republish or acknowledge inside the wrapper. On redelivery, start a fresh transaction and check persisted state.
6. Preserve pull `nil` → ACK and error → NACK. Keep the existing skip-and-ack guards for attempts above 10 on pull and above `n` where push installs `MaxAttempts(n)`. Do not change retry, dead-letter or reconnect policy. Atomicity does not guarantee broker redelivery.
7. Verify [queue transactions](../queue/readme.md#transactions), including both usage examples, against the implemented API. Check the links from [pull](../queue/pclient/readme.md) and [push](../queue/pubsubpush/readme.md), the [DB scope guide](../db/readme.md#transaction-scopes), [AGENTS.md](../AGENTS.md) and [applicable repository role guidance](../.opencode/README.md#repository-role-policy). Update stale or missing transaction guidance in authorized `go-common` documents and instructions. Report gaps in shared or external instructions without editing them.

### Service example: submit an external request

The service owns the following decisions and storage. This example does not add provider logic to `queue`, change a schema, introduce a job or migrate any service, including EVM.

1. Call `atomic.Run(ctx, claimAndRecord)` from the original, unscoped delivery context. Exclusively claim the operation by stable identity, not transport message ID. Record the delivery. In a separate request table, store the pending intent, idempotency key and a sanitized copy of the actual outbound request. For Ethereum, store the equivalent identity before broadcast, such as the network, nonce and known signed transaction hash. If the commit fails or lacks confirmation, return failure without calling the provider.
2. Only the invocation that acquired the new claim and confirmed its commit calls the provider once. Use the original `ctx` outside any transaction. Send the actual request with the stored idempotency key or equivalent identity, not the sanitized copy.
3. After success, call `atomic.Run(ctx, recordSubmission)` from the same original `ctx`. Record `submitted` and the external ID or transaction hash. If submission is the goal, mark the reaction `reacted` with the claim token in this same commit. Submission does not prove blockchain confirmation. Acknowledge only confirmed completion, never the pending intent alone. A completed duplicate skips the call and succeeds.

Rolling back the second transaction cannot undo the first commit or the external call. If possible, record a known rejection as `failed` and an uncertain result as `unknown`. A crash or timeout can leave the operation `pending`. If success was reported but saving it failed, preserve any available ID or hash for investigation. Do not overwrite a possibly committed result. On redelivery, check persisted state. Existing `pending`, `failed` or `unknown` operations require manual investigation. Return failure without automatic resend or reconciliation, even after lease expiry or a lost success response.

## Stage 2: separate EVM adoption

Baseline: `evm-api` `3833c57` plus local wallet changes and `tests/worker/domain_event_offer_wallet_test.go`. Today `internal/app/domainreaction/handler.go` commits the claim and delivery before execution. An interruption can leave `processing` for ten minutes. A completion error can leave a committed wallet and `failed` activity.

1. Keep `POST /pubsub/domain-events` → `PushDomainEvent` and raw `messages` → `ListenDomainEventMessage` converging at `HandleDomainEvent` → `worker.DomainEventProcessor.Handle`. Plan once before claiming. Only `worker.DomainEventProcessor` decides eligibility. Wrap claim through completion only for the actionable, database-only `CommandEnsureOfferManagementWallet` selected by `offer.created.v1`. Reuse that plan. Do not import `worker` or repeat command literals in `domainreaction`. Preserve transport validation, permanent planning rejection, no-action resolution, all other commands, business events and webhooks.
2. Wire the wrapper through the existing `internal/adapters/db.Postgres` embedding `*db.DB`. Expose the starter at wiring, not through every repository. Pass the same scoped context to `pubsubactivities.ClaimDomainReaction`, the selected executor and `MarkReactedLease`. Key `pubsub_activities` by `evm-api-domain-events` and event UUID. Keep the transport ID and attempt in `pubsub_domain_event_deliveries`. The claim's nested `Begin` and `Commit` now create and release a savepoint, not a durable lease.
3. On a terminal duplicate, skip execution and preserve `OutcomeDuplicate`. On a fresh claim, create or reuse the offer owner's wallet through `offerwallet.Command.Handle`, then mark `reacted` with the claim token. The bounded `MarkReactedLease` context retains the scope. Check cancellation on the original delivery before commit. Expose `OutcomeReacted` or `OutcomeDuplicate` only after commit.
4. Return every claim, execution and completion error to Atomic. The wallet command does not classify execution errors as permanent. Do not write `failed` or `rejected` as a fallback. Rollback restores prior rows, including any existing wallet or retryable activity. Keep live legacy leases fenced (`ErrInProgress`). At PostgreSQL `READ COMMITTED`, a waiting claim sees committed completion or can take over rolled-back work after release. A canceled waiter must not acknowledge. At higher isolation, return any `40001` for redelivery without local retry.
5. Keep EVM push `204` for success, duplicate or no action, `500` for retryable failure, `400` for malformed or permanently rejected input and `403` for a wrong subscription. The queue guide's generic `503` is not an EVM change. Pull returns errors for rejected and retryable deliveries.

Do not add scans, historical repair, missing-profile recovery, provider work or distributed transactions. The manager profile exists at offer creation.

### Proposed replacements for EVM criteria 3 and 4

Leave `evm-api/tasks/replace-offer-wallet-scanner.md` unchanged. Before adoption, obtain separate approval for these replacements and their scenarios below. Verify push and pull independently.

3. **Retry failed completion.** For a fresh event, failure to record `reacted` after insertion rolls back the wallet, claim and delivery. After the fault clears, the next delivery of the same UUID commits one correctly owned wallet, one delivery and one `reacted` activity. Only a previously committed wallet must retain its ID and owner. Replay after commit preserves the original delivery and skips execution.
4. **Interrupt before saving.** Stop the worker after claim while the wallet insert waits. After transaction release, no new wallet, claim or delivery remains. On restart the same UUID can complete on the next attempt without waiting ten minutes. Existing committed leases still require expiry before takeover. Separately prove that configured broker redelivery alone completes the interrupted event after restart for each transport. This remains unverified. Controlled replay proves eligibility, not automatic redelivery.

## Dependencies and verification order

- EVM pins `queue/v3` and `server/v3` at `v3.1.0`, `db/v2` at `v2.0.2` (no `BeginScope`) and `pgx/v5` at `v5.13.0`. Reuse published `db/v2` `v2.1.0` and the fenced APIs in `i-models` `v0.1.2-0.20261022095912-abe4d2f287ae` `pubsubactivities/pubsub_activities.go`. No new DB, server or model release or schema migration.
- After approval, establish acceptance tests before production edits. In `queue/`, use published `db/v2` `v2.1.0` for PostgreSQL integration tests. Set `ATOMIC_TEST_DATABASE_URL` to a disposable database. Prove savepoint rollback and deferred commit failure with real SQL. Check visibility from a separate connection. Use focused lifecycle checks for uncertain commits and cleanup failures.
- Verify that `Run` delegates to the callable value. With two calls from the original context, observe the first commit before the second starts. Prove both commits on success and preservation of the first write on second-scope rollback. Contrast this with rollback after savepoint release.
- Follow both transport links to `queue/readme.md#transactions`. Compile both examples against the actual queue API and `db/v2` `v2.1.0`, supplying the service-specific types, callbacks and isolated dependencies the examples need. Do not substitute a stand-in for `Atomic` or make live calls. Check the example's call count, operation identity, failure decisions and acknowledgment order against the scenarios below. Compare the DB guide and repository instructions with the final API and record corrections or out-of-scope gaps.
- Run `go test -count=1 -v ./middleware` first. With [CI prerequisites](../.github/workflows/ci.yaml), including PostgreSQL and the Pub/Sub emulator, run `gofmt -l .`, `go vet ./...`, `go test -count=1 ./...` and `go test -race -count=1 ./...` in `queue/`. Repeat vet and tests with `GOWORK=off`. Finish with root `./make.sh vet`, `./make.sh lint` and `./make.sh test`. Skips do not prove integration.
- Only after separate release approval, verify tag ancestry and the exact queue release commit per [publishing rules](../AGENTS.md#publishing-modules). Confirm the new queue v3 minor with `GOWORK=off go mod download -json <module>@<version>` before EVM pins it and `db/v2` `v2.1.0`. Do not rely on workspace replacements.
- For authorized EVM adoption, first revise `retry-failed-insert` and `retry-failed-completion`. Neither fresh failure retains `failed` or a delivery. Completion failure no longer retains the inserted wallet. Run both transports with isolated PostgreSQL, existing fixtures and no external calls. Use `GOWORK=off TZ=UTC go test -race -count=1 -tags 'postgresintegration mockalchemy mockcontractdeployment' -run '^TestWorker_DomainEventOfferWallet$' ./tests/worker` for the focused diagnostic. `./make.sh test` selects neither integration nor mock tags. Verify isolation before running it separately.

### EVM verification boundaries

Use the worker fixture for unpublished offer 41, owner 1. Send a `postgres-outbox` event with a fresh UUID, `time`, `type=offer.created.v1`, `version=1`, `object=offer`, `object_id="41"`, `field=created` and `data.id=41`. Match the five string attributes from `type` through `field` and set ordering key `offer:41`. Use the configured full push subscription and an ordering-enabled publisher for emulator pull. Pinned `pclient.Client.PublishToTopic` omits the key.

Check HTTP status or pull callback result and persisted rows at each transport. Both discard the outcome. Separately call `HandleDomainEvent` with distinct message IDs for one UUID. Reuse `appFunc.ensureOfferManagementWallet` from `internal/ports/pubsub/listeners_test.go` to count calls per delivery while delegating to the real command. Check returned outcomes and counts for sequential republish and concurrent duplicates. Wallet uniqueness cannot prove a skip. For overlap, confirm in `pg_stat_activity` and `pg_blocking_pids` that the second claim waits on the first transaction before releasing it or canceling the waiter.

### EVM interruption proof

Run separately with local `cmd/cloudrun` receiving real HTTP push and `cmd/worker` pulling from the emulator. Use a fresh isolated database and one consumer per run. Do not substitute direct callbacks, production hooks or new tooling.

1. In an independent transaction, hold `LOCK TABLE evm_wallets IN SHARE MODE` before delivery. Send the ordered event.
2. Follow `internal/app/general/wallet_session_revoke_postgres_integration_test.go:130–145`. Within a deadline, find the worker backend in `pg_stat_activity` for this database with `wait_event_type='Lock'` and query containing `INSERT INTO evm_wallets`. Verify `pg_blocking_pids(pid)` includes the lock holder. This insert follows the claim. Fail without positive waiter and blocker evidence.
3. While the insert waits, terminate the worker process and confirm its exit. Then release the test lock. Wait for the recorded PostgreSQL backend and transaction to disappear.
4. Before restarting any consumer or replaying, inspect `evm_wallets`, `pubsub_activities` and `pubsub_domain_event_deliveries` from another session. Verify no new rows for the offer and event. Restart and verify the next attempt using the same UUID. Record transport evidence, identities and row counts. For automatic redelivery proof, use a separate run with no manual replay or republish.

## Completion Criteria

- **Library:** The callable `middleware.Atomic` and its `Run` method share one lifecycle. Only scoped callback work commits together. Success follows one confirmed commit per invocation. Separate `Run` calls from the original context commit independently. Failures retain identifiable causes or the original panic, with bounded pre-commit cleanup only and no replay. Existing routes, outer deduplication and guards retain their behavior. Verify workspace and standalone module results.
- **Guidance:** Both transport links reach the shared guide. Both examples compile against the implemented API with service dependencies supplied. The external example demonstrates exclusive submission between independent transactions, acknowledgment only on proven completion and manual handling without automatic resend or reconciliation. The DB guide, `AGENTS.md` and applicable local role instructions agree with the implementation. Correct stale or missing local guidance and flag external gaps only.
- **Later EVM adoption only:** Both transports commit one owned wallet, delivery and fenced reaction together or preserve prior state on rollback. Verify responses, rows, rejection and interruption separately for each. Verify duplicate outcomes and execution counts at `HandleDomainEvent`. Require independent broker evidence for criterion 4. EVM adoption is not a condition for completing the library.

## Acceptance Scenarios

```gherkin
Feature: Atomic database work for an opted-in Pub/Sub delivery
  Scenario: Success waits for the root commit
    Given a delivery with a message ID and deadline
    And its callback writes a row before and another inside a released savepoint
    When the callback succeeds and the root transaction commits
    Then the callback received the original message ID and deadline
    And another connection sees neither write before commit and both on successful return

  Scenario: The transaction cannot start
    Given the delivery already has a root scope
    When the wrapper tries to start a second scope
    Then the caller receives a begin error without callback execution

  Scenario Outline: An attempt fails without local replay or loss of the cause
    Given a callback has released a savepoint containing a write
    When <failure>
    Then after one invocation the caller identifies <cause>
    And no writes from that attempt persist
    And no rollback follows a commit attempt
    Examples:
      | failure                                | cause                                             |
      | the callback returns an error          | the callback error with errors.Is                 |
      | the delivery is canceled before commit | context.Canceled with errors.Is                   |
      | PostgreSQL reports 40001 during work   | the original *pgconn.PgError 40001 with errors.As |
      | PostgreSQL reports 40001 at commit     | the original *pgconn.PgError 40001 with errors.As |
      | a deferred constraint rejects commit   | the PostgreSQL constraint error with errors.As    |

  Scenario: Cleanup fails before commit
    Given the callback returns an error on a canceled delivery
    When rollback fails within its independent time limit
    Then errors.Is matches the callback error, cancellation and unexpected rollback error

  Scenario: A panic reaches the outer handler
    Given the callback has written an uncommitted row
    When it panics
    Then the outer handler observes the original panic after bounded cleanup
    And the row does not persist

  Scenario: Commit confirmation is lost
    Given PostgreSQL receives the commit
    When the connection fails before confirmation
    Then errors.Is matches the commit error without rollback or local retry
    And the outcome remains unknown until a fresh delivery checks persisted state

  Scenario: An outer webhook claim is not part of callback rollback
    Given NewWithDeduper has claimed a webhook by message ID
    When its opted-in callback writes a scoped row and returns an error
    Then the scoped row rolls back and the outer deduper still receives MarkFailed for that claim
    And the listener returns the callback error

  Scenario: Existing consumers do not opt in
    Given existing deduplicated webhook, raw message and guarded push routes without Atomic
    When normal and over-limit deliveries arrive
    Then only the webhook uses the listener's message-ID deduper
    And pull still acknowledges nil and rejects errors
    And pull attempt 11 and guarded push attempt n+1 are acknowledged without execution

  Scenario: Consumers can use either documented form
    Given the implemented queue module, db/v2 v2.1.0 and the examples' service dependencies
    When a consumer follows the transaction links from the pull and push guides
    Then both links reach the same guide and both examples compile against the actual API
    And the DB guide and local repository instructions agree on scope ownership and completion

  Rule: Service usage example only, with an isolated provider and submission as the goal
    Scenario: Only the new owner submits between two committed scopes
      Given two deliveries compete for the same new operation
      When the owner confirms the first Run commit
      Then another connection sees the exclusive claim, pending intent, idempotency key and separate sanitized request before submission
      And only that owner calls the provider once outside any transaction with the matching idempotency key
      When the second Run commits the submitted ID or hash and reacted state
      Then the owner acknowledges only after that commit is confirmed
      And redelivery after a lost acknowledgment succeeds without another call

    Scenario: The first commit is not confirmed
      Given a fresh claim and request prepared for submission
      When the first Run returns a commit error
      Then the handler returns failure without calling the provider or acknowledging completion

    Scenario: Recording a successful submission rolls back
      Given the first Run committed a pending request and the provider accepted it once
      When the second Run rolls back before recording completion
      Then another connection still sees the pending request and no completed reaction
      And the accepted submission stands and the handler returns failure without resending

    Scenario Outline: Redelivery does not authorize another submission
      Given an existing operation remains <state> after <event>
      When the same operation arrives again even after lease expiry
      Then the handler returns failure and leaves the operation for manual investigation
      And it neither resends nor automatically reconciles the request
      Examples:
        | state   | event                                      |
        | pending | a crash after the first commit             |
        | failed  | a known rejection                          |
        | unknown | a timeout or lost success response         |
        | pending | failure to persist a successful submission |

  Rule: Future EVM adoption only, run each transport case separately for push and pull
    Scenario Outline: Duplicate delivery preserves the first committed wallet and delivery
      Given unpublished offer 41 belongs to user 1 and has no wallet or prior reaction
      When two deliveries share a creation UUID but have different message IDs at READ COMMITTED
      And <sequence>
      Then both deliveries succeed with HTTP 204 on push or nil on pull
      And one wallet for user 1 retains its ID and one reacted activity matches the UUID
      And only the first delivery's message ID and attempt are recorded
      Examples:
        | sequence                                              |
        | the first commits before the second arrives            |
        | the second claim waits on the first until it commits  |

    Scenario Outline: A fresh failure rolls back the claim and all new writes
      Given a fresh creation event for offer 41 owned by user 1 without a wallet
      When <failure>
      Then push returns 500 or pull returns an error
      And after transaction release no wallet, activity or delivery remains for this event
      When the fault clears and the same UUID arrives again before ten minutes elapse
      Then delivery succeeds with one wallet for user 1, one reacted activity and only the successful delivery
      Examples:
        | failure                                 |
        | the wallet insert fails                 |
        | recording reacted fails after insertion |

    Scenario: Interrupt the worker after claim and verify immediate eligibility
      Given a fresh creation event for offer 41 owned by user 1 without a wallet
      And PostgreSQL confirms the worker's wallet insert waits on the test session's lock
      When the worker process exits while blocked and the test session releases the lock
      Then after the worker backend disappears and before restart no wallet, activity or delivery remains
      When the consumer restarts and receives a controlled replay of the UUID without waiting for lease expiry
      Then delivery succeeds with one wallet for user 1, one reacted activity and one delivery

    Scenario: Configured broker redelivery finishes an interrupted reaction without manual replay
      Given the worker died while its fresh offer 41 wallet insert was confirmed blocked
      And after lock release and backend exit no wallet, activity or delivery remained
      When the consumer restarts without manual replay or republishing
      Then the configured subscription redelivers the original message and event UUID
      And processing succeeds with one wallet for the manager, one reacted activity and one delivery

    Scenario: Failure preserves earlier evidence
      Given a prior failed activity with a delivery and a committed wallet for the offer owner
      When the new attempt fails to mark the reaction complete
      Then the original wallet, activity and delivery remain unchanged and the attempt fails
      When the same UUID arrives after the fault clears
      Then the reaction completes with the original wallet ID and owner

    Scenario: An older worker still owns a committed lease
      Given an unexpired processing claim for the event
      When another delivery arrives
      Then push returns 500 or pull returns ErrInProgress without changing the lease, delivery or wallet
      When the abandoned lease expires and the same UUID arrives again
      Then the new claimant can complete the reaction with one correctly owned wallet

    Scenario Outline: Existing EVM transport decisions remain intact
      Given a domain delivery with <condition>
      When the worker finishes handling it
      Then push returns <status> and the corresponding pull result is <pull>
      And the observed activity is <activity>
      Examples:
        | condition                                 | status | pull           | activity                     |
        | a first valid no-action plan              | 204    | nil and ACK    | absent                       |
        | a wrong ordering key on a known message   | 400    | error and NACK | rejected by transport ID     |
        | a permanent planning rejection            | 400    | error and NACK | rejected by event UUID       |
        | a wrong push subscription                 | 403    | not applicable | absent                       |

  Rule: Future EVM adoption only, observe outcomes and real wallet command calls at HandleDomainEvent
    Scenario: Sequential republish skips the command
      Given a fresh offer creation UUID with two distinct transport message IDs
      When HandleDomainEvent finishes the first delivery successfully before receiving the second
      Then the first returns OutcomeReacted with one command call
      And the second returns OutcomeDuplicate with zero command calls

    Scenario Outline: Two claims overlap at READ COMMITTED
      Given two HandleDomainEvent calls for one fresh offer creation UUID under different message IDs
      And PostgreSQL at READ COMMITTED shows the second claim blocked by the first during wallet execution
      When <event>
      Then the first returns <first> after one command call
      And the second returns <second> with <calls> command calls
      And one owned wallet, one reacted activity and only the successful claimant's delivery persist
      Examples:
        | event                                           | first          | second           | calls |
        | the first commits                               | OutcomeReacted | OutcomeDuplicate | 0     |
        | the first fails before commit and rolls back    | an error       | OutcomeReacted   | 1     |
        | the waiter is canceled before the first commits | OutcomeReacted | an error         | 0     |

    Scenario: Higher isolation can reject a concurrent claim
      Given two HandleDomainEvent calls contend for one fresh offer creation UUID at REPEATABLE READ
      And PostgreSQL shows the second claim waiting on the first
      When the first commits and PostgreSQL rejects the waiter with SQLSTATE 40001
      Then the first returns OutcomeReacted after one command call
      And the waiter returns the identifiable 40001 for redelivery without a command call or local retry
```
