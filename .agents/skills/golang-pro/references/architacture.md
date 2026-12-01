# Go DDD, Clean Architecture, and Hexagonal Architecture

Use this reference when building or reviewing Go services with DDD, Clean
Architecture, hexagonal architecture, CQRS-style handlers, transport ports, and
persistence/provider adapters.

Clean Architecture is a tool for preserving delivery speed as business logic
grows. Apply stronger boundaries where the domain is complex, risky, or
frequently changed. Keep simple CRUD and configuration paths simple.

## Dependency Rule

Keep dependencies pointing inward:

```text
cmd/* and service wiring -> ports/adapters
ports -> application/use cases -> domain
adapters -> application/domain interfaces and DTOs
domain -> standard library only, whenever practical
```

- `domain/<aggregate>` owns entities, value objects, domain errors, factories,
  constructors, and stable business rules.
- `application`, `app`, `usecase`, `command`, and `query` packages orchestrate
  use cases through domain behavior and narrow ports.
- `ports` translate HTTP, gRPC, Pub/Sub, CLI, OpenAPI, protobuf, auth, and
  transport concerns into commands and queries.
- `adapters` implement application/domain ports using databases, queues,
  provider SDKs, filesystems, caches, memory, or external services.
- `service`, `bootstrap`, or `cmd` wiring chooses concrete adapters, loggers,
  metrics, config, decorators, and runtime mode.

Do not import ports, adapters, generated API types, SQL rows, provider SDK
types, protobuf types, or persistence DTOs into domain packages. Avoid them in
application packages unless they are deliberately isolated at an edge.

## Package Shape

A bounded context or service can use this shape:

```text
internal/<context>/
+-- domain/<aggregate>/       # aggregate, value objects, domain errors, factory
+-- app/
|   +-- app.go                # Application container with Commands and Queries
|   +-- command/              # write-side use cases
|   +-- query/                # read-side use cases/read models
+-- adapters/                 # repositories, provider clients, DTO mapping
+-- ports/                    # HTTP/gRPC/PubSub/CLI handlers and generated types
+-- service/                  # dependency wiring
+-- main.go or cmd/<name>/    # runtime entry point
```

Flat or legacy layouts are acceptable when the boundary is still clear. Prefer
small, incremental movement toward these responsibilities over broad folder
reshuffles.

## Domain Layer

Model business state and transitions in domain types:

- Prefer behavior methods over scattered conditionals in handlers.
- Keep fields private when invariants matter; expose methods that preserve
  valid state.
- Use typed values and constructors/normalizers for constrained concepts so
  invalid states are hard to create.
- Keep domain errors close to the rule that produces them.
- Use factories or constructors for creation rules that need validation.
- Reserve hydrate/unmarshal constructors for adapters rebuilding persisted
  state; do not use them as normal constructors if they can bypass invariants.
- Keep time, money, status, precision, and lifecycle rules in one clear owner.

Put repository contracts beside the aggregate only when the repository is part
of a rich aggregate boundary used by multiple use cases. Otherwise define ports
where they are consumed in the application layer.

## Interface Placement

Define interfaces where they are consumed:

- A single command can define its own `Repository`, `EventPublisher`,
  `PaymentProvider`, `ContractDeployer`, `EmailSender`, or similar port.
- Keep interfaces narrow and behavior-shaped. Avoid generic repositories with
  every possible method.
- Accept interfaces in constructors and return concrete structs from package
  constructors unless a public abstraction is required.
- Use compile-time checks in adapters and mocks:

```go
var _ PaymentProvider = (*StripePaymentProvider)(nil)
```

Never leak `*sql.DB`, `pgx.Rows`, ORM models, OpenAPI/protobuf types, generated
database models, or provider request/response DTOs through domain/application
contracts. Map at the adapter boundary.

## Application Layer

Use commands for writes and queries for reads:

- Commands mutate state, invoke domain behavior, call external ports, and
  publish events.
- Queries return read models and can use optimized projection repositories.
- Command and query structs should be named in business terms.
- Handlers should read like orchestration, not transport parsing or SQL.
- Constructors should validate required dependencies.
- Decorators for logging, metrics, tracing, retries, and authorization are
  usually cleaner than baking cross-cutting concerns into handlers.

An application container can group explicit handlers:

```go
type Application struct {
    Commands Commands
    Queries  Queries
}
```

Ports call handlers through a narrow method such as `Handle(ctx, command)`,
which keeps use cases explicit and easy to test.

## Repository and Unit of Work

Repositories abstract persistence from application logic:

- Keep joins, upserts, generated model helpers, SQL errors, indexes, and schema
  mapping in adapters.
- Keep DTO-to-domain mapping in adapters.
- Return domain/application DTOs, not database rows or provider payloads.
- Prefer read-model repositories for list/reporting screens instead of forcing
  every query through write-side aggregates.

For read-modify-write invariants, prefer one of these patterns:

```go
type Repository interface {
    UpdateOrder(
        ctx context.Context,
        orderID string,
        updateFn func(*Order) (*Order, error),
    ) error
}
```

or:

```go
type UnitOfWork interface {
    InTx(ctx context.Context, fn func(context.Context, Repositories) error) error
}
```

The adapter should own locking, transaction start/commit/rollback, deadlock
retries, and rollback on closure errors. The application layer should own the
domain mutation and provider/event ordering decisions.

## Secure Repository Design

If authorization, tenancy, ownership, or actor-specific visibility is part of
the business rule, model it explicitly:

```go
GetDocument(ctx context.Context, documentID string, actor Actor) (*Document, error)
```

Do not hide required auth data in `context.Context`. Keep context for
cancellation, deadlines, tracing, and request-scoped observability.

For internal jobs, migrations, or Pub/Sub handlers that legitimately bypass
user authorization, add clearly named methods such as `GetDocumentForJob` or a
separate repository interface. Avoid boolean flags like `skipAuth` and avoid
fake users.

## Ports

Ports are edge translators:

- Decode and validate transport input.
- Normalize edge-specific data such as route params, timestamps, headers, auth
  claims, and message attributes.
- Call application commands/queries.
- Convert application/domain errors to transport status codes and response
  shapes.

Ports should not reach into repositories or provider adapters directly. They
should not duplicate domain transitions.

## Adapters

Adapters implement ports and isolate external schemas:

- Persistence adapters handle SQL/NoSQL details, transactions, retry behavior,
  schema compatibility, and mapping.
- Provider adapters handle SDK clients, HTTP requests, signatures, rate limits,
  retries, idempotency keys, and provider error translation.
- In-memory adapters should return copies or guard mutation with locks so tests
  cannot bypass repository update semantics accidentally.
- Read-model adapters may denormalize, fill missing data, sort, or page results
  for UI/API needs.

## Third-Party Boundaries

Treat third-party systems as external adapters:

- Define a small application-owned port for each use case.
- Keep provider DTOs and SDK types out of domain/application packages.
- Add deterministic mocks/fakes for local and CI tests.
- Use build tags or dependency injection to select real versus mock providers.
- Never require live API keys for the normal test path.
- Keep opt-in live/E2E tests clearly separated with tags, env guards, or
  dedicated scripts.

## Extension Workflow

1. Name the use case in business terms.
2. Put stable invariants and state transitions in domain types/functions.
3. Add or update the command/query handler that orchestrates the flow.
4. Define the narrow interfaces that handler needs.
5. Implement those interfaces in adapters with mapping and transactions.
6. Expose the flow through ports as translation only.
7. Wire the handler into the application container.
8. Test domain rules first, command orchestration with mocks/fakes next,
   adapter behavior where persistence/provider details matter, and ports for
   auth, request/response, and status-code mapping.

## Avoid

- Treating Clean Architecture as a mandatory folder ritual.
- Putting HTTP, gRPC, SQL, queue, provider SDK, or generated DTOs in domain.
- Letting ports call repositories or provider adapters directly.
- Duplicating domain transition rules in handlers or adapters.
- Creating "god repositories" shared by every use case.
- Persisting partial state after a transactional closure returns an error.
- Returning mutable in-memory aggregate pointers that bypass update semantics.
- Using naked strings for constrained domain concepts when invalid values are
  easy to create.
- Spreading timezone, precision, money, status, and lifecycle normalization
  across many layers without a clear owner.
