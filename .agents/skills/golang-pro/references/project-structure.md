# Project Structure and Module Management

## Standard Project Layout

```text
myproject/
├── cmd/
│   ├── api/main.go                 # Composition root for the HTTP runtime
│   └── worker/main.go              # Composition root for a worker runtime
├── internal/
│   ├── orders/                     # One bounded context
│   │   ├── domain/
│   │   │   └── order/              # Aggregate, values, rules, domain errors
│   │   ├── app/
│   │   │   ├── command/            # Write use cases
│   │   │   └── query/              # Read use cases and read models
│   │   ├── adapters/
│   │   │   ├── postgres/           # Persistence and outbox implementations
│   │   │   └── payments/           # Third-party provider implementation
│   │   ├── ports/
│   │   │   ├── http/               # HTTP request/response translation
│   │   │   └── pubsub/             # Pub/Sub push translation
│   │   └── service/                # Context-local dependency wiring
│   └── platform/                   # Technical code shared inside this module
│       ├── config/
│       ├── observability/
│       └── postgres/
├── api/
│   ├── openapi.yaml
│   └── proto/
├── migrations/
├── testdata/
├── docs/
├── go.mod
├── go.sum
├── make.sh
└── README.md
```

This is a responsibility map, not a mandatory folder ritual. A small CRUD
service can remain flatter. Introduce a bounded context and stronger
domain/application boundaries when business rules, integrations, or change
frequency justify them.

Keep dependencies pointing inward:

```text
cmd/service wiring -> ports and adapters -> application -> domain
```

- Domain packages should normally depend only on the standard library.
- Application packages own use cases and the narrow interfaces they consume.
- Ports decode a transport and map it to a command or query.
- Adapters implement application-owned interfaces and map external data.
- `cmd` and `service` packages choose concrete implementations.
- Use `pkg/` only for a deliberately public, reusable library. Do not put
  internal DTOs in `pkg/models` merely to make imports convenient.

## go.mod Basics

```go
// Initialize module
// go mod init github.com/user/project

module github.com/user/myproject

go 1.21

require (
    github.com/gin-gonic/gin v1.9.1
    github.com/lib/pq v1.10.9
    go.uber.org/zap v1.26.0
)

require (
    // Indirect dependencies (automatically managed)
    github.com/bytedance/sonic v1.9.1 // indirect
    github.com/chenzhuoyu/base64x v0.0.0-20221115062448-fe3a3abad311 // indirect
)

// Replace directive for local development
replace github.com/user/mylib => ../mylib

// Retract directive to mark bad versions
retract v1.0.1 // Contains critical bug
```

## Module Commands

```bash
# Initialize module
go mod init github.com/user/project

# Add missing dependencies
go mod tidy

# Download dependencies
go mod download

# Verify dependencies
go mod verify

# Show module graph
go mod graph

# Show why package is needed
go mod why github.com/user/package

# Vendor dependencies (copy to vendor/)
go mod vendor

# Update dependency
go get -u github.com/user/package

# Update to specific version
go get github.com/user/package@v1.2.3

# Update all dependencies
go get -u ./...

# Remove unused dependencies
go mod tidy
```

## Internal Packages

```go
// internal/ packages can only be imported by code in the parent tree

myproject/
├── internal/
│   ├── auth/           # Can only be imported by myproject
│   │   └── jwt.go
│   └── database/
│       └── postgres.go
└── pkg/
    └── models/         # Can be imported by anyone
        └── user.go

// This works (same project):
import "github.com/user/myproject/internal/auth"

// This fails (different project):
import "github.com/other/project/internal/auth" // Error!

// Internal subdirectories
myproject/
└── api/
    └── internal/       # Can only be imported by code in api/
        └── helpers.go
```

## DDD Examples

### Aggregate, value object, and invariant

The aggregate owns valid state transitions. Transport and persistence details
stay outside this package.

```go
// internal/orders/domain/order/order.go
package order

import (
    "errors"
    "fmt"
    "strings"
    "time"
)

var (
    // ErrInvalidID indicates that an order ID is empty.
    ErrInvalidID = errors.New("invalid order ID")
    // ErrAlreadyConfirmed indicates an invalid repeated confirmation.
    ErrAlreadyConfirmed = errors.New("order is already confirmed")
)

// ID is a validated order identifier.
type ID string

// ParseID creates an order ID from transport or persistence input.
func ParseID(raw string) (ID, error) {
    value := strings.TrimSpace(raw)
    if value == "" {
        return "", ErrInvalidID
    }

    return ID(value), nil
}

// Status is the lifecycle state of an order.
type Status string

const (
    StatusPending   Status = "pending"
    StatusConfirmed Status = "confirmed"
)

// Confirmed is emitted when the aggregate accepts the transition.
type Confirmed struct {
    OrderID    ID
    OccurredAt time.Time
}

// Order is the consistency boundary for order state transitions.
type Order struct {
    id     ID
    status Status
}

// New creates a pending order.
func New(id ID) *Order {
    return &Order{id: id, status: StatusPending}
}

// Hydrate rebuilds an order previously validated and stored by an adapter.
func Hydrate(id ID, status Status) (*Order, error) {
    switch status {
    case StatusPending, StatusConfirmed:
    default:
        return nil, fmt.Errorf("hydrate order: invalid status %q", status)
    }

    return &Order{id: id, status: status}, nil
}

// Confirm changes a pending order to confirmed.
func (o *Order) Confirm(now time.Time) (Confirmed, error) {
    if o.status == StatusConfirmed {
        return Confirmed{}, ErrAlreadyConfirmed
    }

    o.status = StatusConfirmed

    return Confirmed{OrderID: o.id, OccurredAt: now.UTC()}, nil
}

// ID returns the order identifier.
func (o *Order) ID() ID {
    return o.id
}

// Status returns the current order status.
func (o *Order) Status() Status {
    return o.status
}
```

Pass time, IDs, and provider behavior into the use case instead of calling
`time.Now`, UUID generators, or SDKs from the domain. Use a separate hydrate
constructor only for trusted persistence reconstruction.

### Command handler and transaction boundary

Define interfaces where the command consumes them. The transaction adapter
must persist the aggregate and its outbox event atomically.

```go
// internal/orders/app/command/confirmorder/handler.go
package confirmorder

import (
    "context"
    "errors"
    "fmt"
    "time"

    "example.com/myproject/internal/orders/domain/order"
)

// Command requests confirmation of one order.
type Command struct {
    OrderID string
}

// Transaction exposes only operations needed by this use case.
type Transaction interface {
    OrderForUpdate(context.Context, order.ID) (*order.Order, error)
    SaveOrder(context.Context, *order.Order) error
    AppendOrderConfirmed(context.Context, order.Confirmed) error
}

// UnitOfWork executes a closure in one database transaction.
type UnitOfWork interface {
    WithinTx(context.Context, func(context.Context, Transaction) error) error
}

// Handler confirms orders.
type Handler struct {
    unitOfWork UnitOfWork
    now        func() time.Time
}

// NewHandler constructs a confirmation handler.
func NewHandler(unitOfWork UnitOfWork, now func() time.Time) (*Handler, error) {
    if unitOfWork == nil {
        return nil, errors.New("confirm order: unit of work is required")
    }
    if now == nil {
        return nil, errors.New("confirm order: clock is required")
    }

    return &Handler{unitOfWork: unitOfWork, now: now}, nil
}

// Handle confirms an order and records its integration event atomically.
func (h *Handler) Handle(ctx context.Context, command Command) error {
    orderID, err := order.ParseID(command.OrderID)
    if err != nil {
        return fmt.Errorf("confirm order: %w", err)
    }

    return h.unitOfWork.WithinTx(ctx, func(ctx context.Context, tx Transaction) error {
        aggregate, err := tx.OrderForUpdate(ctx, orderID)
        if err != nil {
            return fmt.Errorf("load order %q: %w", orderID, err)
        }

        event, err := aggregate.Confirm(h.now())
        if err != nil {
            return fmt.Errorf("confirm order %q: %w", orderID, err)
        }

        if err := tx.SaveOrder(ctx, aggregate); err != nil {
            return fmt.Errorf("save order %q: %w", orderID, err)
        }
        if err := tx.AppendOrderConfirmed(ctx, event); err != nil {
            return fmt.Errorf("append order confirmation %q: %w", orderID, err)
        }

        return nil
    })
}
```

The PostgreSQL adapter owns transaction start, rollback, commit, locking, row
mapping, and conversion from `order.Confirmed` to the outbox contract. A
closure error must roll back both the state change and outbox insert.

### Persistence adapter mapping

Database rows are adapter types, not domain entities.

```go
// internal/orders/adapters/postgres/order_mapper.go
package postgres

import (
    "fmt"

    "example.com/myproject/internal/orders/domain/order"
)

type orderRow struct {
    ID     string
    Status string
}

func toDomain(row orderRow) (*order.Order, error) {
    id, err := order.ParseID(row.ID)
    if err != nil {
        return nil, fmt.Errorf("map order ID: %w", err)
    }

    aggregate, err := order.Hydrate(id, order.Status(row.Status))
    if err != nil {
        return nil, fmt.Errorf("map order %q: %w", row.ID, err)
    }

    return aggregate, nil
}
```

Generated SQL models, `pgx.Row`, ORM types, and schema-specific null wrappers
must stop at this boundary.

### Query handler and read model

Queries do not need to hydrate a write-side aggregate when no invariant is
being enforced.

```go
// internal/orders/app/query/orderdetails/handler.go
package orderdetails

import (
    "context"
    "errors"
    "fmt"
)

// Details is a transport-neutral order read model.
type Details struct {
    ID           string
    Status       string
    DisplayTotal string
}

// Reader provides the projection consumed by this query.
type Reader interface {
    DetailsByID(context.Context, string) (Details, error)
}

// Handler retrieves order details.
type Handler struct {
    reader Reader
}

// NewHandler constructs an order-details handler.
func NewHandler(reader Reader) (*Handler, error) {
    if reader == nil {
        return nil, errors.New("order details: reader is required")
    }

    return &Handler{reader: reader}, nil
}

// Handle returns one order projection.
func (h *Handler) Handle(ctx context.Context, orderID string) (Details, error) {
    details, err := h.reader.DetailsByID(ctx, orderID)
    if err != nil {
        return Details{}, fmt.Errorf("get order details %q: %w", orderID, err)
    }

    return details, nil
}
```

### Port and composition root

- An HTTP port validates a request, creates `confirmorder.Command`, calls the
  handler, and maps domain/application errors to status codes.
- A Pub/Sub port validates an envelope and maps an integration event to a
  command. It does not call PostgreSQL or provider adapters directly.
- `cmd/api/main.go` creates the database pool, adapters, application handlers,
  port handlers, router, and server. Domain and application packages never
  import the composition root.

Prefer a feature-local shape such as `orders/app/command/confirmorder` over one
global `services` package containing unrelated business operations. Share code
across bounded contexts only after its ownership and stable contract are clear.

## Standard `/pubsub/domain-events` Event Flow

The domain-event endpoint consumes the transactional-outbox stream. It is
separate from provider webhooks and has its own subscription.

```mermaid
flowchart LR
    A[Owning API use case] -->|one DB transaction| B[(Business row)]
    A -->|same transaction| C[(outbox_events)]
    C --> D[Debezium outbox connector]
    D --> E["<env>-domain-events topic"]
    E --> F[Per-service authenticated push subscription]
    F --> G["POST /pubsub/domain-events"]
    G --> H[Strict envelope, subscription, and DomainEventV1 validation]
    H --> I[Delivery audit and event-ID processing claim]
    I --> J[Application command and current-state reconciliation]
    J --> K[Idempotent business effect]
```

The standard processing sequence is:

1. Persist the business mutation and outbox row in the same PostgreSQL
   transaction.
2. Let the outbox connector publish `DomainEventV1`; application code should
   not dual-write directly to Pub/Sub.
3. Deliver through a service-specific, OIDC-authenticated push subscription to
   `POST /pubsub/domain-events`.
4. Validate the exact full subscription resource, Pub/Sub metadata, ordering
   key, and event payload with the shared strict decoder.
5. Audit both the Pub/Sub message ID and domain event ID.
6. Deduplicate or claim processing by domain event ID. A republish can have a
   new Pub/Sub message ID.
7. Map a known event to an application command and reconcile against current
   database state before applying a side effect.
8. Make the side effect idempotent. Acknowledge valid irrelevant event types
   without doing work.
9. Return `204` for success, `400` for a permanent malformed contract, `403`
   for an unexpected subscription, and `500` for a transient processing or
   audit failure. Pub/Sub retry and DLQ policy handles non-success responses.

### Package placement

```text
internal/<context>/
├── app/
│   ├── command/<business-action>/  # Use case invoked for a known event
│   └── domainevent/dispatcher.go   # Event-to-command mapping and claim flow
├── adapters/postgres/
│   ├── delivery_audit.go
│   └── processing_claim.go
├── ports/http/pubsubpush/
│   ├── domain_events.go            # Envelope decoding and HTTP status mapping
│   └── routes.go                    # POST /pubsub/domain-events
└── service/wire.go
```

`DomainEventV1` is an integration contract at the port/application boundary;
it is not the aggregate itself. Map it to typed commands or domain values
before enforcing business rules.

### Environment variables

Use a distinct subscription for each transport surface:

```dotenv
PUBSUB_SUBSCRIPTION_WEBHOOK="test_webhooks_sub"
PUBSUB_SUBSCRIPTION_DOMAIN_EVENTS="test_event_sub"
```

| Variable | Endpoint | Purpose |
|---|---|---|
| `PUBSUB_SUBSCRIPTION_WEBHOOK` | `/pubsub/webhooks` | Provider or application webhook messages |
| `PUBSUB_SUBSCRIPTION_DOMAIN_EVENTS` | `/pubsub/domain-events` | Transactional-outbox `DomainEventV1` events |

In deployed environments the domain-event subscription normally follows
`<env>-domain-events-<worker>`. Configuration stores the short subscription ID,
while the push envelope contains the full resource:
`projects/<project>/subscriptions/<subscription>`.

### Strict push handler

Use the shared queue v3 decoder so every service applies the same envelope,
subscription, and `DomainEventV1` rules:

```go
package pubsubpush

import (
    "context"
    "errors"
    "net/http"

    domainevents "github.com/global-torque/go-common/queue/v3/domainevents"
    commonpush "github.com/global-torque/go-common/queue/v3/pubsubpush"
)

// Processor records and processes validated domain-event deliveries.
type Processor interface {
    RecordDelivery(
        ctx context.Context,
        eventID string,
        messageID string,
        attempt int,
    ) error
    RecordRejected(
        ctx context.Context,
        messageID string,
        attempt int,
        validationErr error,
    ) error
    Process(
        ctx context.Context,
        event domainevents.DomainEventV1,
        attempt int,
    ) error
}

// Handler receives authenticated Pub/Sub push requests.
type Handler struct {
    expectedSubscription string
    processor            Processor
}

// ServeHTTP validates, audits, and dispatches one domain event.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
    ctx := r.Context()
    delivery, transport, err := commonpush.DecodeDomainEventPushWithTransport(
        r.Body,
        h.expectedSubscription,
    )
    if err != nil {
        if transport.MessageID != "" {
            if recordErr := h.processor.RecordRejected(
                ctx,
                transport.MessageID,
                transport.Attempt,
                err,
            ); recordErr != nil {
                http.Error(w, "record rejected delivery", http.StatusInternalServerError)
                return
            }
        }

        if errors.Is(err, commonpush.ErrUnexpectedSubscription) {
            http.Error(w, "unexpected subscription", http.StatusForbidden)
            return
        }

        http.Error(w, "invalid domain event", http.StatusBadRequest)
        return
    }

    if err := h.processor.RecordDelivery(
        ctx,
        delivery.Event.ID,
        delivery.MessageID,
        delivery.Attempt,
    ); err != nil {
        http.Error(w, "record delivery", http.StatusInternalServerError)
        return
    }

    if err := h.processor.Process(ctx, delivery.Event, delivery.Attempt); err != nil {
        if errors.Is(err, domainevents.ErrMalformedEvent) ||
            errors.Is(err, domainevents.ErrUnsupportedVersion) {
            http.Error(w, "invalid domain event", http.StatusBadRequest)
            return
        }

        http.Error(w, "process domain event", http.StatusInternalServerError)
        return
    }

    w.WriteHeader(http.StatusNoContent)
}
```

Parse the shared project configuration and service-owned subscription once during wiring:

```go
type subscriptionConfig struct {
    DomainEvents configurator.RequiredString `envconfig:"SUBSCRIPTION_DOMAIN_EVENTS"`
}

pubsubConfig, err := configurator.Parse[pclient.Config]("PUBSUB")
if err != nil {
    return fmt.Errorf("pubsub configuration: %w", err)
}
subscriptions, err := configurator.Parse[subscriptionConfig]("PUBSUB")
if err != nil {
    return fmt.Errorf("subscription configuration: %w", err)
}
subscription, err := commonpush.SubscriptionResource(
    pubsubConfig.ProjectID,
    subscriptions.DomainEvents.String(),
)
if err != nil {
    return fmt.Errorf("domain-event subscription: %w", err)
}
```

The subscription field maps to `PUBSUB_SUBSCRIPTION_DOMAIN_EVENTS`. See the
[configurator guide](../../../../configurator/readme.md) for parsing details.

Authentication belongs in the trusted ingress or middleware boundary as well
as the Pub/Sub subscription configuration. Exact subscription validation is
an additional check, not a replacement for authenticated invocation.

### Event dispatcher

Keep transport decoding out of the dispatcher. Claim by event ID, map only
known event types, and acknowledge valid irrelevant types:

```go
package domainevent

import (
    "context"
    "fmt"

    domainevents "github.com/global-torque/go-common/queue/v3/domainevents"
    "example.com/myproject/internal/offers/app/command/reconcileoffer"
)

// Claims fences repeated event processing.
type Claims interface {
    Once(
        context.Context,
        string,
        int,
        func(context.Context) error,
    ) error
}

// Dispatcher maps integration events to application commands.
type Dispatcher struct {
    claims         Claims
    reconcileOffer *reconcileoffer.Handler
}

// Process handles one validated event.
func (d *Dispatcher) Process(
    ctx context.Context,
    event domainevents.DomainEventV1,
    attempt int,
) error {
    return d.claims.Once(ctx, event.ID, attempt, func(ctx context.Context) error {
        switch event.Type {
        case "offer.status.changed.v1":
            status, present, err := event.StringValue()
            if err != nil {
                return fmt.Errorf("read offer status: %w", err)
            }
            if !present {
                return fmt.Errorf(
                    "offer status: %w",
                    domainevents.ErrMalformedEvent,
                )
            }

            return d.reconcileOffer.Handle(ctx, reconcileoffer.Command{
                OfferID:        event.ObjectID,
                ObservedStatus: status,
                EventID:        event.ID,
            })
        default:
            return nil
        }
    })
}
```

The command should reload the offer and verify that its current state still
matches the action. This prevents a delayed event from applying an obsolete
side effect.

### Test layers

- Domain tests cover transitions and invalid states without a database or
  Pub/Sub emulator.
- Command tests use deterministic clocks and narrow transaction fakes.
- Adapter tests verify row mapping, locking, rollback, outbox atomicity,
  delivery audit, and processing claims.
- Port tests cover valid delivery (`204`), wrong subscription (`403`),
  malformed payload (`400`), transient processing failure (`500`), ignored
  valid event (`204`), and duplicate event IDs producing one effect.
- End-to-end outbox acceptance starts with the real source mutation and
  observes topic delivery. A direct POST to `/pubsub/domain-events` tests only
  the transport path.

## Multi-Module Repository (Monorepo)

```
monorepo/
├── go.work              # Workspace file
├── services/
│   ├── api/
│   │   ├── go.mod
│   │   └── main.go
│   └── worker/
│       ├── go.mod
│       └── main.go
└── shared/
    └── models/
        ├── go.mod
        └── user.go

// go.work
go 1.21

use (
    ./services/api
    ./services/worker
    ./shared/models
)

// Commands:
// go work init ./services/api ./services/worker
// go work use ./shared/models
// go work sync
```

## Build Tags and Constraints

```go
// +build integration
// integration_test.go

package myapp

import "testing"

func TestIntegration(t *testing.T) {
    // Integration test code
}

// Build: go test -tags=integration

// File-level build constraints (Go 1.17+)
//go:build linux && amd64

package myapp

// Multiple constraints
//go:build linux || darwin
//go:build amd64

// Negation
//go:build !windows

// Common tags:
// linux, darwin, windows, freebsd
// amd64, arm64, 386, arm
// cgo, !cgo
```

## Makefile Example

```makefile
# Makefile
.PHONY: build test lint clean run

# Variables
BINARY_NAME=myapp
BUILD_DIR=bin
GO=go
GOFLAGS=-v

# Build the application
build:
	$(GO) build $(GOFLAGS) -o $(BUILD_DIR)/$(BINARY_NAME) ./cmd/server

# Run tests
test:
	$(GO) test -v -race -coverprofile=coverage.out ./...

# Run tests with coverage report
test-coverage: test
	$(GO) tool cover -html=coverage.out

# Run linters
lint:
	golangci-lint run ./...

# Format code
fmt:
	$(GO) fmt ./...
	goimports -w .

# Run the application
run:
	$(GO) run ./cmd/server

# Clean build artifacts
clean:
	rm -rf $(BUILD_DIR)
	rm -f coverage.out

# Install dependencies
deps:
	$(GO) mod download
	$(GO) mod tidy

# Build for multiple platforms
build-all:
	GOOS=linux GOARCH=amd64 $(GO) build -o $(BUILD_DIR)/$(BINARY_NAME)-linux-amd64 ./cmd/server
	GOOS=darwin GOARCH=amd64 $(GO) build -o $(BUILD_DIR)/$(BINARY_NAME)-darwin-amd64 ./cmd/server
	GOOS=windows GOARCH=amd64 $(GO) build -o $(BUILD_DIR)/$(BINARY_NAME)-windows-amd64.exe ./cmd/server

# Run with race detector
run-race:
	$(GO) run -race ./cmd/server

# Generate code
generate:
	$(GO) generate ./...

# Docker build
docker-build:
	docker build -t $(BINARY_NAME):latest .

# Help
help:
	@echo "Available targets:"
	@echo "  build         - Build the application"
	@echo "  test          - Run tests"
	@echo "  test-coverage - Run tests with coverage report"
	@echo "  lint          - Run linters"
	@echo "  fmt           - Format code"
	@echo "  run           - Run the application"
	@echo "  clean         - Clean build artifacts"
	@echo "  deps          - Install dependencies"
```

## Dockerfile Multi-Stage Build

```dockerfile
# Build stage
FROM golang:1.21-alpine AS builder

WORKDIR /app

# Copy go mod files
COPY go.mod go.sum ./
RUN go mod download

# Copy source code
COPY . .

# Build binary
RUN CGO_ENABLED=0 GOOS=linux go build -a -installsuffix cgo -o server ./cmd/server

# Final stage
FROM alpine:latest

RUN apk --no-cache add ca-certificates

WORKDIR /root/

# Copy binary from builder
COPY --from=builder /app/server .

# Copy config files if needed
COPY --from=builder /app/configs ./configs

EXPOSE 8080

CMD ["./server"]
```

## Version Information

```go
// version/version.go
package version

import "runtime"

var (
    // Set via ldflags during build
    Version   = "dev"
    GitCommit = "none"
    BuildTime = "unknown"
)

// Info returns version information
func Info() map[string]string {
    return map[string]string{
        "version":    Version,
        "git_commit": GitCommit,
        "build_time": BuildTime,
        "go_version": runtime.Version(),
        "os":         runtime.GOOS,
        "arch":       runtime.GOARCH,
    }
}

// Build with version info:
// go build -ldflags "-X github.com/user/project/version.Version=1.0.0 \
//   -X github.com/user/project/version.GitCommit=$(git rev-parse HEAD) \
//   -X github.com/user/project/version.BuildTime=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
```

## Go Generate

```go
// models/user.go
//go:generate mockgen -source=user.go -destination=../mocks/user_mock.go -package=mocks

package models

type UserRepository interface {
    GetUser(id string) (*User, error)
    SaveUser(user *User) error
}

// tools.go - Track tool dependencies
//go:build tools

package tools

import (
    _ "github.com/golang/mock/mockgen"
    _ "golang.org/x/tools/cmd/stringer"
)

// Install tools:
// go install github.com/golang/mock/mockgen@latest

// Run generate:
// go generate ./...
```

## Configuration Management

```go
// config/config.go
package config

import (
    "os"
    "time"

    "github.com/kelseyhightower/envconfig"
)

type Config struct {
    Server   ServerConfig
    Database DatabaseConfig
    Redis    RedisConfig
}

type ServerConfig struct {
    Host         string        `envconfig:"SERVER_HOST" default:"0.0.0.0"`
    Port         int           `envconfig:"SERVER_PORT" default:"8080"`
    ReadTimeout  time.Duration `envconfig:"SERVER_READ_TIMEOUT" default:"10s"`
    WriteTimeout time.Duration `envconfig:"SERVER_WRITE_TIMEOUT" default:"10s"`
}

type DatabaseConfig struct {
    URL          string `envconfig:"DATABASE_URL" required:"true"`
    MaxOpenConns int    `envconfig:"DB_MAX_OPEN_CONNS" default:"25"`
    MaxIdleConns int    `envconfig:"DB_MAX_IDLE_CONNS" default:"5"`
}

type RedisConfig struct {
    Addr     string `envconfig:"REDIS_ADDR" default:"localhost:6379"`
    Password string `envconfig:"REDIS_PASSWORD"`
    DB       int    `envconfig:"REDIS_DB" default:"0"`
}

// Load loads configuration from environment
func Load() (*Config, error) {
    var cfg Config
    if err := envconfig.Process("", &cfg); err != nil {
        return nil, err
    }
    return &cfg, nil
}
```

## Quick Reference

| Command | Description |
|---------|-------------|
| `go mod init` | Initialize module |
| `go mod tidy` | Add/remove dependencies |
| `go mod download` | Download dependencies |
| `go get package@version` | Add/update dependency |
| `go build -ldflags "-X ..."` | Set version info |
| `go generate ./...` | Run code generation |
| `GOOS=linux go build` | Cross-compile |
| `go work init` | Initialize workspace |
