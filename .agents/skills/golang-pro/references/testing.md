# Testing and Benchmarking

## Testing Flow

Prefer the repository's canonical test wrapper as the source of truth. When a
repo provides `./make.sh test`, use it instead of raw `go test`. Test wrappers
often set build tags, environment files, dependency startup, package
parallelism, migrations, emulators, or containerized services.

Use this flow:

1. Run a focused wrapper target while iterating.
2. Run the nearest suite that exercises the changed layer.
3. Run `./make.sh test` before calling the change done, when the environment
   supports it.

For this repository, the root wrapper traverses all modules; it forwards test
flags to each module:

```sh
./make.sh test -run TestRuleName
./make.sh test -race
```

Use named suite arguments only with wrappers that explicitly support them.

Use raw `go test` only when the repository has no wrapper, the wrapper cannot
express the diagnostic you need, or the wrapper itself is being investigated. If
you do use raw `go test`, mirror the wrapper's build tags, env, package
parallelism, and dependency setup.

Honor repository defaults:

- Preserve required build tags for mocks, integration modes, or provider
  selection.
- Preserve environment-file loading conventions.
- Preserve package parallelism settings when tests share databases, ports,
  queues, fixtures, or emulators.
- Prefer `-count=1` when debugging stateful or cached failures.
- Report the exact command run and any environment blocker when the full suite
  cannot run.

## Layered Test Strategy

Match tests to architectural risk:

- Domain tests should be fast unit tests with no database, transport, provider,
  or server startup. Exercise invariants, value objects, factories, and state
  transitions.
- Application/use-case tests should use mocks or fakes for repositories,
  publishers, and third-party ports. Assert orchestration, transaction behavior,
  event publication, and error mapping.
- Adapter tests should cover persistence/provider mapping, transactions,
  retries, idempotency, and external error translation. Use local emulators,
  test containers, httptest servers, or build-tagged integration tests.
- Port tests should cover decoding, validation, auth, status codes, response
  shape, and conversion into commands/queries.
- End-to-end tests should be few, explicit, and isolated. Use them for critical
  wiring and external contract confidence, not every branch.

For DDD/Clean Architecture code, add tests in this order: domain rule,
application command/query, adapter contract or integration test when the
external boundary matters, then port/component test for edge behavior.

## Table-Driven Tests

```go
package math

import "testing"

func Add(a, b int) int {
    return a + b
}

func TestAdd(t *testing.T) {
    tests := []struct {
        name     string
        a, b     int
        expected int
    }{
        {"positive numbers", 2, 3, 5},
        {"negative numbers", -2, -3, -5},
        {"mixed signs", -2, 3, 1},
        {"zeros", 0, 0, 0},
        {"large numbers", 1000000, 2000000, 3000000},
    }

    for _, tt := range tests {
        t.Run(tt.name, func(t *testing.T) {
            result := Add(tt.a, tt.b)
            if result != tt.expected {
                t.Errorf("Add(%d, %d) = %d; want %d", tt.a, tt.b, result, tt.expected)
            }
        })
    }
}
```

## Subtests and Parallel Execution

```go
func TestParallel(t *testing.T) {
    tests := []struct {
        name  string
        input string
        want  string
    }{
        {"lowercase", "hello", "HELLO"},
        {"uppercase", "WORLD", "WORLD"},
        {"mixed", "HeLLo", "HELLO"},
    }

    for _, tt := range tests {
        tt := tt // Capture range variable for parallel tests
        t.Run(tt.name, func(t *testing.T) {
            t.Parallel() // Run subtests in parallel

            result := strings.ToUpper(tt.input)
            if result != tt.want {
                t.Errorf("got %q, want %q", result, tt.want)
            }
        })
    }
}
```

## Test Helpers and Setup/Teardown

```go
func TestWithSetup(t *testing.T) {
    // Setup
    db := setupTestDB(t)
    defer cleanupTestDB(t, db)

    tests := []struct {
        name string
        user User
    }{
        {"valid user", User{Name: "John", Email: "john@example.com"}},
        {"empty name", User{Name: "", Email: "test@example.com"}},
    }

    for _, tt := range tests {
        t.Run(tt.name, func(t *testing.T) {
            err := db.SaveUser(tt.user)
            if err != nil {
                t.Fatalf("SaveUser failed: %v", err)
            }
        })
    }
}

// Helper function (doesn't show in stack trace)
func setupTestDB(t *testing.T) *DB {
    t.Helper()

    db, err := NewDB(":memory:")
    if err != nil {
        t.Fatalf("failed to create test DB: %v", err)
    }
    return db
}

func cleanupTestDB(t *testing.T, db *DB) {
    t.Helper()

    if err := db.Close(); err != nil {
        t.Errorf("failed to close DB: %v", err)
    }
}
```

## Mocking And Test Doubles

- Do not add runtime dev/test flags or test-only branches in production
  business code. Select behavior through interfaces, dependency injection, or
  build tags.
- Mock at the port boundary. Create or narrow an interface for the caller, then
  provide a mock implementation that satisfies that interface.
- Prefer deterministic fakes for domain/application tests and `httptest.Server`
  or local emulators for HTTP/provider adapters.
- Prefer partial mocks that compose the real interface with a `Base` field and
  override selected behavior with `FooFunc` callbacks when a large interface is
  unavoidable.
- Do not copy production adapter logic into mocks. For each method, call
  `FooFunc` when set, delegate to `Base` when available, then return a safe
  zero value or an explicit "not implemented" error.
- Keep compile-time checks such as `var _ EmailSender = (*MockEmailSender)(nil)`.
- Make mocks deterministic: stable IDs, timestamps controlled by injected
  clocks, fixed hashes/addresses/tokens, and predictable errors.
- Avoid mocks that silently accept invalid inputs if the real provider would
  reject them; lightweight validation catches integration drift.
- Do not add runtime dev/test flags or test-only branches in production code. Select behavior through interfaces and dependency injection.
- Mock at the port boundary. Create or narrow an interface for the caller, then provide a mock implementation that satisfies that interface.
- Prefer partial mocks that compose the real interface with a `Base` field and override selected behavior with `FooFunc` callbacks.
- Do not copy production adapter logic into mocks. For each method, call `FooFunc` when set, delegate to `Base` when available, then return a safe zero value.
- Keep compile-time checks such as `var _ webhooks.Alchemy = (*Alchemy)(nil)`.
- Follow `internal/adapters/webhooks/mocks/alchemy.go`: it satisfies `webhooks.Alchemy`, delegates unset methods to `Base`, and only replaces the external Alchemy behavior a test needs.

```go
// Interface to mock
type EmailSender interface {
    Send(to, subject, body string) error
    ValidateAddress(address string) error
}

// Partial mock implementation
type MockEmailSender struct {
    Base                EmailSender
    SendFunc            func(to, subject, body string) error
    ValidateAddressFunc func(address string) error
}

var _ EmailSender = (*MockEmailSender)(nil)

func (m *MockEmailSender) Send(to, subject, body string) error {
    if m.SendFunc != nil {
        return m.SendFunc(to, subject, body)
    }
    if m.Base != nil {
        return m.Base.Send(to, subject, body)
    }
    return nil
}

func (m *MockEmailSender) ValidateAddress(address string) error {
    if m.ValidateAddressFunc != nil {
        return m.ValidateAddressFunc(address)
    }
    if m.Base != nil {
        return m.Base.ValidateAddress(address)
    }
    return nil
}

// Test overrides only the behavior it needs.
func TestUserService_Register(t *testing.T) {
    sentTo := ""
    mockSender := &MockEmailSender{
        SendFunc: func(to, subject, body string) error {
            sentTo = to
            return nil
        },
    }
    service := NewUserService(mockSender)

    err := service.Register("user@example.com")
    if err != nil {
        t.Fatalf("Register failed: %v", err)
    }

    if sentTo != "user@example.com" {
        t.Errorf("expected email to user@example.com, got %s", sentTo)
    }
}
```

## Third-Party Mocks

Normal local and CI tests should not require live third-party credentials,
provider availability, or real network calls.

Guidelines:

- Hide each third-party system behind an application-owned interface.
- Keep SDK types and provider payloads in adapters.
- Use dependency injection or build tags to switch between real and mock
  providers.
- Use dummy env values only for startup validation; mocks should not contact
  the real provider with those values.
- Emulate business-relevant provider behavior, not every provider detail.
- Return deterministic provider IDs, transaction hashes, addresses, URLs, and
  status transitions.
- Include failure paths: invalid input, declined operation, retryable error,
  permanent error, timeout/cancellation, and missing configuration.
- Keep opt-in live/E2E tests separate with explicit tags, scripts, env guards,
  and documentation.

Example build-tag provider split:

```go
//go:build mockprovider

package paymentprovider

func New() PaymentProvider {
    return NewMock()
}
```

```go
//go:build !mockprovider

package paymentprovider

func New() PaymentProvider {
    return NewReal()
}
```

Run through the repo wrapper when it supports tag overrides:

```sh
TEST_GO_TAGS=mockprovider ./make.sh test
```

## Fixtures And Env Files

Use fixtures and env files to make integration tests reproducible:

- Keep test env files minimal and scoped to the suite that uses them.
- Do not commit real secrets; use local dummy values for mocked providers.
- Keep fixture IDs deterministic and stable when assertions depend on them.
- Load foreign-key parents before children.
- Use empty fixtures or cleanup SQL for tables that must be reset.
- Prefer per-test setup/cleanup over relying on leftover state.
- Avoid parallel integration tests against a shared database, queue, port, or
  emulator unless every resource is namespaced per test.
- Keep golden files and fixtures under `testdata/`, `tests/fixtures/`, or the
  repository's established fixture location.

## Benchmarking

```go
func BenchmarkAdd(b *testing.B) {
    for i := 0; i < b.N; i++ {
        Add(100, 200)
    }
}

// Benchmark with subtests
func BenchmarkStringOperations(b *testing.B) {
    benchmarks := []struct {
        name  string
        input string
    }{
        {"short", "hello"},
        {"medium", strings.Repeat("hello", 10)},
        {"long", strings.Repeat("hello", 100)},
    }

    for _, bm := range benchmarks {
        b.Run(bm.name, func(b *testing.B) {
            for i := 0; i < b.N; i++ {
                _ = strings.ToUpper(bm.input)
            }
        })
    }
}

// Benchmark with setup
func BenchmarkMapOperations(b *testing.B) {
    m := make(map[string]int)
    for i := 0; i < 1000; i++ {
        m[fmt.Sprintf("key%d", i)] = i
    }

    b.ResetTimer() // Don't count setup time

    for i := 0; i < b.N; i++ {
        _ = m["key500"]
    }
}

// Parallel benchmark
func BenchmarkConcurrentAccess(b *testing.B) {
    var counter int64

    b.RunParallel(func(pb *testing.PB) {
        for pb.Next() {
            atomic.AddInt64(&counter, 1)
        }
    })
}

// Memory allocation benchmark
func BenchmarkAllocation(b *testing.B) {
    b.ReportAllocs() // Report allocations

    for i := 0; i < b.N; i++ {
        s := make([]int, 1000)
        _ = s
    }
}
```

## Fuzzing (Go 1.18+)

```go
func FuzzReverse(f *testing.F) {
    // Seed corpus
    testcases := []string{"hello", "world", "123", ""}
    for _, tc := range testcases {
        f.Add(tc)
    }

    f.Fuzz(func(t *testing.T, input string) {
        reversed := Reverse(input)
        doubleReversed := Reverse(reversed)

        if input != doubleReversed {
            t.Errorf("Reverse(Reverse(%q)) = %q, want %q", input, doubleReversed, input)
        }
    })
}

// Fuzz with multiple parameters
func FuzzAdd(f *testing.F) {
    f.Add(1, 2)
    f.Add(0, 0)
    f.Add(-1, 1)

    f.Fuzz(func(t *testing.T, a, b int) {
        result := Add(a, b)

        // Properties that should always hold
        if result < a && b >= 0 {
            t.Errorf("Add(%d, %d) = %d; result should be >= a when b >= 0", a, b, result)
        }
    })
}
```

## Test Coverage

```go
// Run tests with coverage:
// go test -cover
// go test -coverprofile=coverage.out
// go tool cover -html=coverage.out

func TestCalculate(t *testing.T) {
    tests := []struct {
        name     string
        input    int
        expected int
    }{
        {"zero", 0, 0},
        {"positive", 5, 25},
        {"negative", -3, 9},
    }

    for _, tt := range tests {
        t.Run(tt.name, func(t *testing.T) {
            result := Calculate(tt.input)
            if result != tt.expected {
                t.Errorf("Calculate(%d) = %d; want %d", tt.input, result, tt.expected)
            }
        })
    }
}
```

## Race Detector

```go
// Prefer the repo wrapper when available:
// ./make.sh test -race
//
// Fallback only when no wrapper exists:
// go test -race

func TestConcurrentAccess(t *testing.T) {
    var counter int
    var wg sync.WaitGroup

    // This will fail with -race if not synchronized
    for i := 0; i < 10; i++ {
        wg.Add(1)
        go func() {
            defer wg.Done()
            counter++ // Data race!
        }()
    }

    wg.Wait()
}

// Fixed version with mutex
func TestConcurrentAccessSafe(t *testing.T) {
    var counter int
    var mu sync.Mutex
    var wg sync.WaitGroup

    for i := 0; i < 10; i++ {
        wg.Add(1)
        go func() {
            defer wg.Done()
            mu.Lock()
            counter++
            mu.Unlock()
        }()
    }

    wg.Wait()

    if counter != 10 {
        t.Errorf("expected 10, got %d", counter)
    }
}
```

## Golden Files

```go
import (
    "os"
    "path/filepath"
    "testing"
)

func TestRenderHTML(t *testing.T) {
    data := Data{Title: "Test", Content: "Hello"}
    result := RenderHTML(data)

    goldenFile := filepath.Join("testdata", "expected.html")

    if *update {
        // Update golden file: go test -update
        os.WriteFile(goldenFile, []byte(result), 0644)
    }

    expected, err := os.ReadFile(goldenFile)
    if err != nil {
        t.Fatalf("failed to read golden file: %v", err)
    }

    if result != string(expected) {
        t.Errorf("output doesn't match golden file\ngot:\n%s\nwant:\n%s", result, expected)
    }
}

var update = flag.Bool("update", false, "update golden files")
```

## Integration Tests

```go
// integration_test.go
//go:build integration

package myapp

import (
    "testing"
    "time"
)

func TestIntegration(t *testing.T) {
    if testing.Short() {
        t.Skip("skipping integration test in short mode")
    }

    // Long-running integration test
    server := startTestServer(t)
    defer server.Stop()

    time.Sleep(100 * time.Millisecond) // Wait for server

    client := NewClient(server.URL)
    resp, err := client.Get("/health")
    if err != nil {
        t.Fatalf("health check failed: %v", err)
    }

    if resp.Status != "ok" {
        t.Errorf("expected status ok, got %s", resp.Status)
    }
}

// Run: go test -tags=integration
// Run short tests only: go test -short
```

## Testable Examples

```go
// Example tests that appear in godoc
func ExampleAdd() {
    result := Add(2, 3)
    fmt.Println(result)
    // Output: 5
}

func ExampleAdd_negative() {
    result := Add(-2, -3)
    fmt.Println(result)
    // Output: -5
}

// Unordered output
func ExampleKeys() {
    m := map[string]int{"a": 1, "b": 2, "c": 3}
    keys := Keys(m)
    for _, k := range keys {
        fmt.Println(k)
    }
    // Unordered output:
    // a
    // b
    // c
}
```

## Quick Reference

| Command | Description |
|---------|-------------|
| `./make.sh test` | Preferred full test flow when available |
| `./make.sh test -run TestName` | Run a specific test across all modules in this repository |
| `./make.sh test -race` | Run the race detector across all modules in this repository |
| `go test` | Fallback only when no repo wrapper exists or wrapper diagnosis requires it |
| `go test -run TestName` | Fallback focused raw test |
| `go test -bench .` | Run benchmarks |
| `go test -cover` | Show coverage |
| `go test -race` | Fallback race detector command |
| `go test -short` | Skip long tests |
| `go test -fuzz FuzzName` | Run fuzzing |
| `go test -cpuprofile cpu.prof` | CPU profiling |
| `go test -memprofile mem.prof` | Memory profiling |
