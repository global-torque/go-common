# go-common Agent Guide

Before choosing or invoking an agent, read the [repository role policy](.opencode/README.md#repository-role-policy).

## Purpose

This repository contains independently versioned Go modules for shared Global Torque service infrastructure. It is a technical platform, not a business application. Keep wallet, investment, offer, provider, and other service policy in the consuming service.

Use these modules before creating service-local configuration, logging, HTTP server, validation, PostgreSQL, Pub/Sub, response, test, or lightweight ORM infrastructure.

General Go design and testing rules live in the `golang-pro` skill. This guide defines module ownership, public contracts, checks, and release controls.

For technical decisions or edits, every role, including architecture and technical reviewers, must follow the shared framework documentation and skill evidence rule in its own session. Read the `golang-pro` skill's `references/go-common-v2.md` reference, the affected component's local README, and the exact module source. Treat each component as independently versioned. When making compatibility claims for a consumer, inspect that consumer's `go.mod` and the API source selected by its pinned version; workspace replacements are not proof of the published contract.

The root `go.work` is the workspace entry point, but there is no root Go module. Run package commands from the affected module directory.

## Non-Negotiable Rules

- Do not add service-specific business policy to a shared module.
- Treat exported APIs, error behavior, configuration, context keys, middleware order, SQL behavior, queue acknowledgements, and test helpers as consumer contracts.
- Do not change sibling repositories, publish module tags, push commits, build images, or deploy without explicit authorization.
- Do not claim a check passed when its database, emulator, credentials, tools, or consumer repository were unavailable. Report it as `BLOCKED` or `NOT RUN`.

Before planning, implementing, testing, or reviewing Go changes, every agent must load and apply the `golang-pro` skill in its own session. For module changes, read the affected module's documentation and source.

For technical decisions or edits, every role, including architecture and technical reviewers, must follow the shared framework documentation and skill evidence rule in its own session. Read the `golang-pro` skill's `references/go-common-v2.md` reference, the affected component's local README, and the exact module source. Treat each component as independently versioned. When making compatibility claims for a consumer, inspect that consumer's `go.mod` and the API source selected by its pinned version; workspace replacements are not proof of the published contract.

## Repository Model

- There is no root Go module. Each component directory has its own `go.mod`.
- `go.work` includes local modules and replacements for cross-module work.
- Import modules by their full paths, such as `github.com/global-torque/go-common/db/v2`.
- Many `go.mod` files require published sibling versions. Check `go.work`, direct requirements, and replacements before reasoning about dependency behavior.
- Run Go commands from the affected module directory. Root `./make.sh test` and `./make.sh vet` iterate through all modules.
- Root `./make.sh lint` runs read-only `golangci-lint` in every module. Only explicit `./make.sh lint --fix` may mutate files.

Discover modules with:

```sh
find . -name go.mod -not -path './.git/*' | sort
```

## Module Map

| Group | Modules | Ownership |
| --- | --- | --- |
| Foundations | `configurator`, `context`, `response`, `verser`, `misc` | Configuration, typed request metadata, shared errors, build metadata, and small generic utilities |
| Infrastructure | `logger`, `db`, `orm`, `httputils`, `validator` | Logging, PostgreSQL, lightweight persistence helpers, HTTP clients, and DTO validation |
| Runtime transports | `server`, `queue` | Echo/Fx HTTP runtime and Google Pub/Sub pull/push infrastructure |
| Test infrastructure | `tests`, `db/dbtests`, `queue/qtests` | Table scenarios, fixtures, SQL assertions, and HTTP/Pub/Sub test actions |
| Build support | `docker` | Shared development builder image and dependency cache, not an application library |

### Foundation Contracts

- `configurator/v2` loads environment-backed structs and optional dotenv files. Use `Parse`, `NewConfiguration`, `RequiredString`, or the shared configurator. Keep `Must...` calls in process startup. Tests must control `ENV_FILE`.
- `context/v2/keys` owns metadata shared by logger, server, queue, and HTTP helpers. Keep unrelated package-private keys local.
- `response/v2` owns client-visible application errors. Most helpers return `*response.Error`, while `New` returns a value. Keep unexpected internal errors wrapped until a boundary maps them.
- `verser/v2` stores process-wide service, version, repository, and revision metadata. Use `SetServiceVersionRepositoryRevision`; the old abbreviated setter is deprecated.
- `misc/v2/round` performs largest-remainder rounding. Do not use float-based helpers for currency or precision-sensitive decimal arithmetic.

### Infrastructure Contracts

- `validator/v2` wraps `go-playground/validator` and returns field-keyed `*response.Error` values. Field names come from `json`, then `param`, then `form` tags. `Validate` uses HTTP 400; use `Verify` for another status.
- `logger/v2` wraps zerolog. Use component loggers and shared context metadata. Caller fields appear only at debug or trace. The Google Cloud variant adds Error Reporting fields outside console output. `fxzerolog` is only the Fx event adapter.
- `httputils/v2` supplies small HTTP and multipart request helpers plus forwarded IP normalization. Production clients that require retries, tracing, or custom policies must inject an appropriate `http.Client`.
- `db/v2` owns pgx connection and pool setup, UTC sessions, query logging, retries, and PostgreSQL `LISTEN`. It supports PostgreSQL only. Use `db/dbtests` for real-database fixtures and assertions.
- `orm/v2` supplies explicit Squirrel/pgx CRUD and transaction helpers. Keep domain callbacks and side effects out. Update and delete reject empty or tautological predicates. Generated IDs currently scan into `int`.
- `orm/v2/pgtype` provides pgx v5-compatible legacy nullable wrappers. Prefer native pointers, pgx v5 types, or clear value objects for new models.

### Runtime Transport Contracts

- `server/v3` owns Echo v5 startup, Fx lifecycle, default middleware, validation, health, metrics, route registration, graceful shutdown, and shared error responses.
- `server/v3/route` defines route groups. The route field is `Handler`, not the older `Handle` spelling.
- `server/v3/middleware` owns shared request metadata, logging, auth parsing, body dump, and recovery mechanisms. Service authorization policy stays in the consuming service.
- The default health endpoint only returns `200 OK` with `OK`; it is not a dependency readiness check.
- `queue/v3` owns pull listeners and route dispatch. Route names are exactly `webhooks` or `messages`. Deduplication stays service-owned behind `queue.Deduper`.
- `queue/v3/middleware` owns opted-in Pub/Sub callback transactions. Follow the [transaction guide](queue/readme.md#transactions) and verify the consumer's pinned version.
- `queue/v3/pclient` owns direct Pub/Sub topic, subscription, publish, and pull operations. Listener callbacks return `nil` to acknowledge and an error to retry.
- `queue/v3/pubsubpush` owns push-envelope DTOs and max-attempt middleware. `DeliveryAttempt` is on `PushRequest`, not `PushMessage`. The middleware rewinds the body before passing the request onward.
- `queue/v3/qtests` is emulator-only test infrastructure. It is not production Pub/Sub code.

### Test And Build Contracts

- `tests/v2` provides table scenarios, HTTP actions, JSON comparison, and fixture composition. Prefer standard `testing` for small unit tests.
- Use `SendHTTPRequest`; `SendHTTPRequst` is deprecated and misspelled.
- `db/dbtests` requires a real PostgreSQL database. Fixture cleanup assumes a `<table>_id_seq` sequence.
- `queue/qtests` requires a Pub/Sub emulator. Use unique topic and subscription names when tests can overlap.
- `docker` builds `cr.webdevelop.pro/global-torque/go-common`. Do not import its module as an application library.
- Logger examples and logger test packages are examples or internal tests, not stable helper contracts for consumers.

## Change Placement And Compatibility

- Add a shared mechanism only when more than one service owns the same technical problem or when an existing go-common contract clearly owns it.
- Keep consumer business decisions out of server, queue, DB, ORM, and test helpers.
- Prefer small exported interfaces and constructors that return errors. Reserve `Must...` constructors for process startup.
- Keep module dependencies minimal. Do not create cycles or pull runtime transport dependencies into foundations.
- Preserve compatibility within a major module version. If an exported change breaks source behavior, configuration, wire data, or runtime semantics, classify it as a major-version design and consumer migration task.
- The legacy `github.com/webdevelop-pro/go-common/*` paths and current `github.com/global-torque/go-common/*/v2` or `/v3` paths are distinct Go types and package state. Do not mix them in one new flow.
- When changing shared context, response, logger, server, validator, DB, or test contracts, inspect direct sibling-module callers and identify downstream consumer impact. Do not edit consumers without authorization.
- Task documents under `tasks/` are plans and historical context. Source, tests, and package documentation define current behavior.

## Verification

Start with the smallest affected module check. Expand only after focused proof. The assigned source check role is `golang-check`.

From an affected module directory:

```sh
gofmt -l .
go vet ./...
go test -count=1 ./...
go test -race -count=1 ./...
```

Repository-wide commands are:

```sh
./make.sh vet
./make.sh test
```

`./make.sh test` runs every module with `TZ=UTC`, `-count=1`, and package parallelism `-p 1`. DB and queue integration tests need PostgreSQL and the Pub/Sub emulator configuration used by `.github/workflows/ci.yaml`.

`./make.sh lint` is read-only. Use `./make.sh lint --fix` only when the task explicitly authorizes automated edits.

Report every command as `PASS`, `FAIL`, `BLOCKED`, or `NOT RUN`. A unit pass does not prove integration behavior. A root pass does not replace required consumer compatibility checks for a changed public contract.

## Publishing Modules

Publishing is a separate, explicitly authorized stage.

- Release only modules whose directory trees changed since their latest tags.
- Tags use `<module>/v<major>.<minor>.<patch>`, such as `queue/v2.0.10`.
- Inspect tag ancestry first. A module tag can exist on a focused branch that is not yet merged into `master`.
- Never create a numerically newer tag on a commit that drops behavior from the previous release.
- Validate the exact release commit from the module directory with `go vet`, focused read-only lint against the previous tag, normal tests, and race tests.
- Create an annotated tag and push that exact ref only after authorization.
- Confirm publication with:

```sh
GOWORK=off go mod download -json <module>@<version>
```

- Update consumers only after the published module resolves to the intended commit. Local `go.work` or `replace` success does not prove publication.
- Treat the Docker builder image as a separate release artifact. Verify CI, image tags, platforms, and dependency-cache changes through `devops-check`.

## Agent responsibilities

Resolve agents and skills by ID through OpenCode discovery. Read references relative to the loaded skill's base directory.

| Step or responsibility | Agent source |
| --- | --- |
| Primary-owned steps and decisions | `primary`: [AGENTS.md](./AGENTS.md) |
| Research report required before complexity assessment | `scout` |
| Approved review remediation | `fixer` |
| Specialist review (optional) | `review` |
| Independent report synthesis | `review-consensus` |
| Repository verifications | `golang-check` for Go, `devops-check` for delivery |
| Execute required checks | `golang-check` for Go, `devops-check` for delivery |
| Review-fix verification only | `verify` |
| Test-value review | `test-value-review` |
