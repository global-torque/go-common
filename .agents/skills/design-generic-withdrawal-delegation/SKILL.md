---
name: design-generic-withdrawal-delegation
description: Design, implement, or review EVM wallet withdrawal and delegation APIs, application flows, persistence, reconciliation, events, and tests while keeping them generic, simple, and robust. Use whenever work touches withdrawals, transfer authorization, delegated wallet permissions, wallet sessions, provider submission, retry/idempotency behavior, or a business workflow that wants to reuse those primitives.
---

# Design Generic Withdrawal and Delegation

## Core Rule

Treat withdrawal and delegation as generic wallet primitives.

Keep business workflows outside them. A withdrawal moves an asset from a wallet to a destination. A delegation grants a bounded wallet capability. Neither primitive should know why the caller needs it.

Prefer composing an existing generic primitive from the business-facing service or frontend over adding a business-specific mode, branch, endpoint, field, status, or operation type.

## Preserve The Boundary

Allow wallet-level concerns:

- Authenticated user and wallet ownership.
- Profile or wallet selection.
- Chain, asset, amount, and destination.
- Contract address, function selectors, allowance/value bounds, and expiry.
- Authorization session and cryptographic proof.
- Idempotency and immutable-intent matching.
- Balance, nonce, gas, policy-scope, provider, and chain validation.
- Durable submission state, transaction evidence, confirmation, failure, and reconciliation.
- Platform-wide security, compliance, and audit rules that apply to the wallet primitive regardless of its caller.

Reject business-workflow concerns:

- Investment, offer, order, subscription, settlement, funding, redemption, or payout IDs.
- Business funding/status fields.
- Business-specific operation types or authorization options.
- Flags such as `retry_failed` that encode a caller's workflow policy.
- Branches based on the initiating product or use case.
- Business eligibility, lifecycle transitions, accounting, or completion decisions.
- Business-specific notification payloads.

If a proposed field or branch would not make sense for an ordinary wallet withdrawal or delegation, keep it outside the primitive.

## Withdrawal Contract

Keep the withdrawal request limited to the generic transfer intent:

```json
{
  "chain": "ethereum-sepolia",
  "asset_address": "0x...",
  "amount": "100.00",
  "destination_address": "0x...",
  "idempotency_key": "opaque-attempt-key",
  "authorization_session_id": "confirmed-session"
}
```

Store and return the operation as `withdrawal`. Do not relabel it as the business process that initiated it.

Bind authorization to the exact chain, asset, destination, and maximum amount. Require a new authorization when those immutable fields change.

Treat the idempotency key as opaque:

- Return or resume the same operation for the same wallet, withdrawal type, key, and immutable intent.
- Reject reuse of the key with different intent.
- Treat a different key as a distinct withdrawal.
- Never parse business meaning from the key inside the wallet service.

Persist durable intent and state before provider mutation. Preserve ambiguous provider outcomes as in-progress until reconciliation proves success or definitive failure. Never create a replacement automatically because an HTTP response, WebSocket event, or provider response was lost.

## Delegation Contract

Express delegation as bounded wallet authority:

- Select the wallet and chain.
- Identify the allowed contract or asset.
- Restrict function selectors or transfer capability.
- Bound value, allowance, amount, gas, and lifetime as applicable.
- Bind the grant to the authenticated wallet and delegated credential.
- Persist enough policy and provider identity to audit, revoke, and reconcile it safely.

Keep policy construction generic. Accept contract/function permissions rather than concepts such as “investment settlement delegation” or “offer treasury delegation.”

Let the business-facing caller resolve its own contract addresses and required selectors, then request the generic bounded delegation. Validate wallet safety and policy shape without evaluating the caller's business lifecycle.

Use least privilege. Reject root or unbounded delegation when a bounded contract/function grant can perform the operation.

## Keep Business Correlation Outside

Let the initiating workflow retain its own business identity and correlate it with the returned generic operation or delegation ID.

Use a business-owned mapping, reference, or event consumer when another service must update business state. Keep any opaque correlation convention outside the wallet primitive; the wallet service must neither interpret nor branch on it.

Emit generic wallet lifecycle events and notifications. Let interested services reread authoritative wallet state, resolve their own correlation, validate the transfer against their business record, and update their own status.

Never let the browser authoritatively mark a financial business record complete.

## Robustness Without Complexity

Use the smallest state machine that preserves safety:

```text
created → submitted → confirmed
                    ↘ failed
```

Keep uncertain outcomes in `created` or `submitted`; use `failed` only for a definitive terminal failure.

Make the database operation the source of truth. Treat Pub/Sub and WebSocket messages as generic signals or invalidations, not a second state store.

Make submission and reconciliation safe across:

- Concurrent same-key requests.
- Process crashes before and after provider calls.
- Lost HTTP responses.
- Duplicate, delayed, or out-of-order webhooks.
- Missing transaction hashes at initial submission.
- Reorgs and changing confirmation evidence.
- Expired or exhausted authorization sessions.

Prefer one generic implementation path. Do not add coordinators, indexes, tables, or endpoints merely to encode one caller's workflow.

## Review Workflow

1. Inspect the existing withdrawal or delegation contract before proposing changes.
2. State the primitive's immutable wallet intent.
3. Classify every proposed field and branch as wallet-level or business-level.
4. Remove business-level fields and move their handling to the initiating workflow.
5. Reuse the generic authorization, submission, operation-read, event, and reconciliation paths.
6. Verify idempotency and ambiguous-outcome behavior before adding retry behavior.
7. Keep events generic and business correlation external.
8. Test concurrency, crash recovery, provider ambiguity, finality, and permission bounds.

## Required Review Questions

Reject or redesign a proposal when any answer is wrong:

- Can an unrelated product use this withdrawal or delegation unchanged?
- Does the wallet service avoid knowing the caller's business entity or status?
- Does the persisted operation remain `withdrawal` or the delegation remain a generic capability?
- Can the same key never create two provider mutations?
- Can an ambiguous outcome never trigger an automatic replacement?
- Can the operation recover after a process restart?
- Is every delegation bounded to the minimum required authority?
- Can business services correlate and update their own records without adding business logic to the wallet primitive?

## Essential Tests

- Accept a valid generic request without any business fields.
- Reject a same-key request whose immutable intent differs.
- Coalesce concurrent same-key requests into one provider mutation.
- Resume or return the existing operation after a lost response or restart.
- Keep an uncertain provider result nonterminal until reconciled.
- Confirm only from canonical chain evidence.
- Handle duplicate and out-of-order provider events idempotently.
- Reject delegation outside its contract, selector, amount/value, chain, wallet, or expiry bounds.
- Verify generic events and responses contain no business identity or workflow state.
- Verify business consumers perform correlation and business-state updates outside the wallet service.
