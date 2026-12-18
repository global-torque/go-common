# tests

Import path: `github.com/global-torque/go-common/tests/v2`

Integration-test helpers for table scenarios, HTTP actions, fixture managers,
and JSON body comparison.

## Use For

- End-to-end or integration tests with reusable setup and actions.
- HTTP assertions using `httputils`.
- JSON body comparison with dynamic fields.

## Do Not Use For

- Small unit tests where standard `testing` and `assert` are clearer.
- Tests that require per-action custom control flow better expressed directly.

## Key APIs

- `RunTableTest`
- `TableTest`
- `TestScenario`
- `TestContext`
- `SomeAction`
- `ExpectedResponse`
- `ExpectedResult`
- `SendHTTPRequest`
- `SendHTTPRequestFiles`
- `Sleep`
- `CompareJSONBody`
- `AllowAny`
- `AllowDictAny`
- `IsNil`

## Configuration

The test flag `-name` filters scenarios by case-insensitive substring:

```bash
go test ./... -name success
```

## HTTP and PostgreSQL scenario

For endpoint integration tests, prefer `tests/api` and send input through the consuming service's real route. Start its test server with `HOST` and `PORT` pointing to it. The service and fixture manager must use the same isolated, disposable PostgreSQL database configured with the required `DB_*` values. The example assumes an `items` table with an integer `id`, a `name` column, and an `items_id_seq` sequence.

`RunTableTest` resets and reapplies fixtures before each scenario. The HTTP request and SQL assertion then run in order, checking both the response and the persisted change.

```go
package api_test

import (
	"net/http"
	"testing"

	"github.com/global-torque/go-common/db/v2/dbtests"
	"github.com/global-torque/go-common/httputils/v2"
	"github.com/global-torque/go-common/tests/v2"
)

func TestRenameItem(t *testing.T) {
	ctx := t.Context()
	fixtures := dbtests.NewFixturesManager(
		ctx,
		dbtests.NewFixture("items", "fixtures/items.json"),
	)
	t.Cleanup(fixtures.Close)

	tests.RunTableTest(
		t,
		ctx,
		[]tests.FixturesManager{fixtures},
		tests.TableTest{
			Description: "PATCH /items/1",
			Scenarios: []tests.TestScenario{
				{
					Description: "renames the fixture item",
					TestActions: []tests.SomeAction{
						tests.SendHTTPRequest(
							httputils.Request{
								Method: http.MethodPatch,
								Path:   "/items/1",
								Body:   []byte(`{"name":"Renamed"}`),
							},
							tests.ExpectedResponse{
								Code: http.StatusOK,
								Body: []byte(`{"id":1,"name":"Renamed"}`),
							},
						),
						dbtests.SQL(
							"SELECT name FROM items WHERE id = 1",
							tests.ExpectedResult{"name": "Renamed"},
						),
					},
				},
			},
		},
	)
}
```

Initial fixture at `tests/fixtures/items.json`:

```json
[
  {"id": 1, "name": "Initial"}
]
```

For HTTP push workers, prefer `tests/workers`. Send the real push envelope to the worker route, then assert its acknowledgement and event-specific database effect in the same scenario. Use `dbtests.SQL` to check asynchronous effects instead of sleeping; after processing completes, check absence with `SELECT NOT EXISTS (...)` rather than expecting zero rows. Keep unit tests for distinct behavior, and avoid large mock-heavy tests in `apps/`.

See the [`db/dbtests` README](../db/dbtests/readme.md) for fixture and SQL assertion details.

## Testing Helpers

`CompareJSONBody` supports `%any%` in expected JSON strings for any non-zero
actual value, including nested values and arrays.

## Gotchas

- `SendHTTPRequst` is deprecated and misspelled. Use `SendHTTPRequest`.
- Fixture managers are reapplied for each scenario.
- `ExpectedResponse.Body == nil` skips body comparison.
