# httputils

Import path: `github.com/global-torque/go-common/httputils/v2`

Small HTTP helpers for integration tests, direct requests, multipart uploads,
and forwarded IP extraction.

## Use For

- Building JSON requests from a compact struct.
- Building multipart upload requests for tests.
- Sending requests and reading full response bodies.
- [Logging outbound provider calls](#outbound-provider-logging) with bounded capture and redaction.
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

### Outbound provider logging

Import `github.com/global-torque/go-common/httputils/v2/loghttp`. Place the logger **inside provider middleware**:

HTTP client → provider middleware → `loghttp.New(base, config)` → base transport

Responses travel in reverse. `Finish` sees the response before validation or redirect handling can discard it. Reuse the existing base transport and connection pool. If the client's transport is nil, pass `http.DefaultTransport`.

**Configure `loghttp.Config`.** Shared callbacks must be safe for concurrent calls.

- `NewObserver`: create one observer per attempt. For `log_logs`, use `logs.NewHTTPObserver` from `github.com/webdevelop-pro/i-models/logs` with the business object and a positive completion timeout.
- `Redact` or `RedactReader`: choose exactly one. `Redact` receives a copy. `RedactReader` borrows a reader for the callback only, or nil for omitted bodies. The transport masks common credential headers. Sanitize remaining headers, URLs, bodies, and error text. A redactor error discards all fields.
- `RequestLimit` and `MetadataLimit`: set byte budgets. Zero disables capture. Request capture uses `GetBody` and leaves signed bytes untouched.
- `ResponseLimit`: return a byte limit by HTTP status. Capture is synchronous. Return zero for streams and redirects that middleware rejects immediately.
- `Diagnostic` (optional): log only the fixed stage name. See [transport.go](loghttp/transport.go) for stages and body omission reasons.

`Start` runs before sending. Even if it fails, the transport delegates once and calls `Finish`, including on network errors. Never retry a provider call because logging failed.

**Reuse the response bytes.** Call `loghttp.ReadBounded(resp.Body, limit)` in provider middleware before `http.Client` wraps the body for timeouts. Use the returned bytes for both validation and decoding. The helper transfers the captured prefix without another full copy, preserves read errors, and leaves the unread tail available. Close the body once and handle close errors.

By default, capture skips responses whose declared length exceeds the limit. Enable `CaptureOversizedPrefix` only when the caller already needs that bounded read. The prefix stays out of logs. If the read fails, `Finish` records `read_error` instead of `too_large` and retains the HTTP status, error type, timeout, and cancellation flags.

**Signed Turnkey example.** Turnkey enables `CaptureOversizedPrefix` with limits of 1 MiB for success, 4096 bytes for HTTP errors, and zero for redirects. For malformed JSON, its redactor emits the `redact` diagnostic and returns sanitized headers, `{"body_omission":"redaction_failed"}`, and a nil error. This preserves safe headers without logging raw or partial JSON.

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
