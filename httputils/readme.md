# httputils

Import path: `github.com/global-torque/go-common/httputils/v2`

Small HTTP helpers for integration tests, direct requests, multipart uploads,
and forwarded IP extraction.

## Use For

- Building JSON requests from a compact struct.
- Building multipart upload requests for tests.
- Sending requests and reading full response bodies.
- Extracting a client IP from common proxy headers.

## Do Not Use For

- Production HTTP clients that need retries, tracing, backoff, or custom
  transport policies unless you inject the client explicitly.
- Complex multipart streaming.

## Key APIs

- `Request`
- `CreateDefaultRequest(ctx, req)`
- `CreateRequestWithFiles(ctx, req, body, files)`
- `SendRequest(req)`
- `SendRequestWithClient(client)`
- `GetIPAddress(headers)`

## Configuration

`CreateDefaultRequest` uses `Request.Host`, `Port`, and `Scheme`. If `Host` is
empty, it falls back to `HOST`; if `Port` is also empty, it falls back to `PORT`.
The default scheme is `http`, and the default content type is
`application/json`.

## Wiring Pattern

### Outbound provider observation

`loghttp.New(base, config)` wraps an explicitly supplied `http.RoundTripper`. Use the order HTTP client → provider middleware → `loghttp` → base transport, so `Finish` runs before provider validation or redirect handling rejects a response. Each round trip gets its own observer. `Start` runs before the base transport and `Finish` runs after it, including on transport errors. Both run synchronously with the original request context. Observation is best effort: even if `Start` fails, the request is sent once and `Finish` is attempted. Callback errors do not change the transport result and the wrapper does not retry.

The caller supplies `NewObserver`, exactly one of `Redact` or `RedactReader`, and `ResponseLimit`. These shared callbacks and the optional `Diagnostic` callback must be safe for concurrent calls. A nil observer causes an `observer` diagnostic and delegates without capture. The caller owns provider-specific redaction and persistence. Authorization, Proxy-Authorization, Cookie, Set-Cookie, X-API-Key and API-Key headers are masked on cloned metadata before redaction, regardless of case. Other secrets, including URL and body data, remain the caller's responsibility. `Redact` receives independent body bytes. `RedactReader` receives a read-only reader borrowed only for the synchronous callback, with `Event.Body` nil. It must not retain the reader. A redaction error discards all fields and marks the body `redaction_failed`. Redaction cannot restore omitted body or metadata fields. Optional `Diagnostic` receives only a fixed stage name: `observer`, `start`, `finish`, `redact`, `request_body`, or `response_body`, not the underlying error.

`RequestLimit` and `MetadataLimit` are byte limits; zero disables that capture. `MetadataLimit` counts metadata string bytes plus one byte per header value. It is an omission budget, not a heap-memory bound. Request bodies are captured only through `GetBody`. `ResponseLimit` selects a byte limit by status; zero or a negative value disables response body capture. Incomplete bodies are omitted. An unknown-length body that reaches the exact capture limit without EOF is omitted. Metadata exceeding its aggregate limit is omitted.

Response capture reads synchronously before returning to the caller. Enable it only for bounded responses and disable it for streaming endpoints. Captured bytes and read errors are replayed to the caller; closing the response still closes the original body. This wrapper does not implement retries.

Known oversized responses are not read by default and are omitted as `too_large`. Set `CaptureOversizedPrefix` to read at most the positive response limit into the replay body for the caller. The prefix is never provided to the redactor or observer. A non-EOF read error takes precedence as `read_error`; otherwise the omission remains `too_large`, including an early EOF.

`Event.BodyOmission` identifies an omitted body as `absent`, `disabled`, `non_replayable`, `too_large`, `incomplete`, `read_error`, `close_error`, `upgrade`, or `redaction_failed`. An empty reason means the body was captured. `BodyOmitted` mirrors this reason. `ErrorType` identifies an observed error using its Go type, and `Timeout` and `Canceled` classify wrapped errors. A response body read error retains the HTTP status and does not set `TransportFailed` unless the base transport failed.

Use `loghttp.ReadBounded(resp.Body, limit)` inside provider middleware before `http.Client` wraps the body to transfer a captured replay prefix without another full copy. It reads at most the limit, leaves any remaining bytes available, preserves read errors, and does not close the body. The caller must close it. `CloseIdleConnections` forwards to the base transport when supported.

### Request helpers

```go
req, err := httputils.CreateDefaultRequest(ctx, httputils.Request{
	Host:   "localhost",
	Port:   "8080",
	Method: http.MethodPost,
	Path:   "/items",
	Body:   []byte(`{"name":"demo"}`),
})
if err != nil {
	return err
}

body, resp, err := httputils.SendRequest(req)
```

## Testing

Use this package through `github.com/global-torque/go-common/tests/v2` helpers for
integration tests:

- `tests.SendHTTPRequest`
- `tests.SendHTTPRequestFiles`

## Gotchas

- `GetIPAddress` checks `X-Original-Forwarded-For`, then `X-Forwarded-For`,
  then `X-Real-IP`, and defaults to `127.0.0.1`.
- `CreateRequestWithFiles` expects file paths in the `files` map and normal form
  fields in the `body` map.
