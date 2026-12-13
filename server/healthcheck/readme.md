# server/healthcheck

Import path: `github.com/global-torque/go-common/server/v3/healthcheck`

Opt-in Echo liveness and dependency-readiness routes.

## Routes

- `GET /health/alive` returns `200` with `{"status":"ok"}`. It confirms the process can answer and does not run dependency checks.
- `GET /health/ready` runs the configured checks concurrently and returns sanitized statuses. Check names appear in the response, so use non-sensitive names.
- `GET /healthcheck` remains the legacy `server.NewServer` endpoint. It returns HTTP 200 with body `OK` and is enabled unless `HTTP_HEALTHCHECK=false`.

Readiness routes are opt-in. Include `healthcheck.Provide()` in the Fx application. It adds both readiness routes through the server route-configurator group; it does not replace or change `/healthcheck`.

## Checks

Provide each `Check` in the `health_checks` Fx value group. A `Check` has a unique, nonempty `Name`, a `Required` flag, an optional `Timeout`, an optional `CacheTTL`, and a `Check` callback that accepts a context and returns an error. A callback must honor its context.

The example assumes the application already provides `*sql.DB` to Fx.

```go
import (
	"context"
	"database/sql"
	"time"

	"github.com/global-torque/go-common/server/v3"
	"github.com/global-torque/go-common/server/v3/healthcheck"
	"go.uber.org/fx"
)

func provideDatabaseHealthCheck(db *sql.DB) healthcheck.Check {
	return healthcheck.Check{
		Name:     "database",
		Required: true,
		Timeout:  800 * time.Millisecond,
		CacheTTL: 2 * time.Second,
		Check: func(ctx context.Context) error {
			return db.PingContext(ctx)
		},
	}
}

func provideReadinessObserver() healthcheck.Observer {
	return func(name string, required bool, status string) {
		// Record only the check name, required flag, and sanitized status.
	}
}

func readinessModule() fx.Option {
	return fx.Options(
		server.InitAndRun(),
		healthcheck.Provide(),
		fx.Provide(fx.Annotate(
			provideDatabaseHealthCheck,
			fx.ResultTags(`group:"health_checks"`),
		)),
		fx.Provide(provideReadinessObserver),
	)
}
```

Add `readinessModule()` to the application's existing `fx.New` options alongside its provider for `*sql.DB`.

Register additional individual checks in the same Fx group. A provider returning `[]healthcheck.Check` uses `group:"health_checks,flatten"`. The optional `Observer` is a single Fx value, not a value group.

## Readiness Behavior

- Healthy checks produce top-level status `ok` and HTTP 200. A failed or timed-out required check produces `unavailable` and HTTP 503. A failed or timed-out optional check produces `degraded` and HTTP 200.
- The top-level JSON contains `status` and `checks`; each check entry contains only `status` and `duration_ms`. Callback errors, panic values, and dependency details are not returned. The observer receives only the check name, required flag, and sanitized status (`ok`, `error`, or `timeout`).
- The total readiness request budget is 1.5 seconds. Each check defaults to a 1.5-second timeout; a positive `Timeout` overrides that default but cannot extend the total request budget.
- A positive `CacheTTL` caches successful results and coalesces concurrent refreshes. Errors and timeouts are not cached. A cache hit does not rerun the callback and reports `duration_ms` as zero.
- The readiness observer is best-effort within the request budget. A blocked observer does not hold the HTTP response beyond that budget.
- Body-dump and request-logger middleware skip `/healthcheck`, `/health/alive`, `/health/ready`, and `/metrics`.

## API

- `Check`
- `Observer`
- `Provide() fx.Option`
- `Healthcheck(c *echo.Context) error` for the legacy `/healthcheck` route.
