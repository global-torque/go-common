// Package loghttp provides opt-in, redacted outbound HTTP observation.
package loghttp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
)

// Fields contains the data passed through the caller's redactor.
type Fields struct {
	Method string
	URL    string
	Error  string
	Header http.Header
	Body   []byte
}

// Event describes one request or response observation.
type Event struct {
	Fields
	StatusCode      *int
	TransportFailed bool
	BodyOmitted     bool
	MetadataOmitted bool
	BodyOmission    BodyOmission
	ErrorType       string
	Timeout         bool
	Canceled        bool
}

// BodyOmission identifies why a body was not provided to the observer.
type BodyOmission string

// Body omission reasons. An empty reason denotes a captured body.
const (
	BodyAbsent          BodyOmission = "absent"
	BodyDisabled        BodyOmission = "disabled"
	BodyNonReplayable   BodyOmission = "non_replayable"
	BodyTooLarge        BodyOmission = "too_large"
	BodyIncomplete      BodyOmission = "incomplete"
	BodyReadError       BodyOmission = "read_error"
	BodyCloseError      BodyOmission = "close_error"
	BodyUpgrade         BodyOmission = "upgrade"
	BodyRedactionFailed BodyOmission = "redaction_failed"
)

// Observer receives synchronous observations for one round trip. Finish is
// attempted even if Start fails; callback failures never cause a retry.
type Observer interface {
	Start(context.Context, Event) error
	Finish(context.Context, Event) error
}

// Config defines capture limits and caller-owned redaction and observation.
// Sensitive standard credential headers are masked before the redactor runs;
// callers must redact other secrets, including URL and body data.
type Config struct {
	// Redact receives independent body bytes. Exactly one redactor is required.
	Redact func(Event) (Fields, error)
	// RedactReader receives a reader borrowed only for this synchronous call.
	// Event.Body is nil, and the reader is nil when the body was omitted.
	RedactReader func(Event, io.Reader) (Fields, error)
	// NewObserver creates an observer per round trip. A nil observer skips capture.
	NewObserver func() Observer
	// ResponseLimit selects the response capture limit in bytes. Nonpositive disables capture.
	ResponseLimit func(status int) int64
	// CaptureOversizedPrefix reads a bounded replay prefix for known oversized responses.
	// The body remains omitted from observation. The default false performs no read.
	CaptureOversizedPrefix bool
	// RequestLimit limits replayable request capture in bytes. Zero disables capture.
	RequestLimit int64
	// MetadataLimit is an aggregate metadata byte budget based on original values,
	// including one byte per header value. Zero disables metadata capture.
	MetadataLimit int64
	// Diagnostic optionally receives fixed stage names without underlying errors:
	// observer, start, finish, redact, request_body, or response_body.
	Diagnostic func(stage string)
}

// Transport wraps a caller-supplied transport.
type Transport struct {
	base http.RoundTripper
	cfg  Config
}

// New constructs a transport with explicit logging policy. Callbacks must be
// safe for concurrent calls. Redaction errors discard all fields.
func New(base http.RoundTripper, cfg Config) (*Transport, error) {
	if base == nil || (cfg.Redact == nil) == (cfg.RedactReader == nil) || cfg.NewObserver == nil || cfg.ResponseLimit == nil ||
		cfg.RequestLimit < 0 || cfg.MetadataLimit < 0 {
		return nil, errors.New("loghttp: invalid configuration")
	}
	return &Transport{base: base, cfg: cfg}, nil
}

func (t *Transport) diagnostic(stage string) {
	if t.cfg.Diagnostic != nil {
		t.cfg.Diagnostic(stage)
	}
}

func (t *Transport) redact(e Event) Event {
	// The redactor must not be able to change structural status information.
	input := e
	if e.StatusCode != nil {
		status := *e.StatusCode
		input.StatusCode = &status
	}
	var fields Fields
	var err error
	if t.cfg.RedactReader != nil {
		var reader io.Reader
		if !e.BodyOmitted {
			reader = readOnlyReader{bytes.NewReader(e.Body)}
		}
		input.Body = nil
		fields, err = t.cfg.RedactReader(input, reader)
	} else {
		input.Body = bytes.Clone(e.Body)
		fields, err = t.cfg.Redact(input)
	}
	if err != nil {
		t.diagnostic("redact")
		fields = Fields{}
		e.omit(BodyRedactionFailed)
	}
	if e.BodyOmitted {
		fields.Body = nil
	}
	if e.MetadataOmitted {
		fields = Fields{Body: fields.Body}
	}
	e.Fields = fields
	return e
}

// RoundTrip observes the request before sending and the response before returning.
// Capture and callbacks run synchronously. The caller must close the response body.
func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	observer := t.cfg.NewObserver()
	if observer == nil {
		t.diagnostic("observer")
		return t.base.RoundTrip(req)
	}
	method, url := req.Method, req.URL.String()
	start := Event{}
	start.Fields, start.MetadataOmitted = metadata(method, url, "", req.Header, t.cfg.MetadataLimit)
	var requestErr error
	start.Body, start.BodyOmission, requestErr = t.requestBody(req)
	start.BodyOmitted = start.BodyOmission != ""
	start.classify(req.Context(), requestErr)
	if err := observer.Start(req.Context(), t.redact(start)); err != nil {
		t.diagnostic("start")
	}

	resp, err := t.base.RoundTrip(req)
	finish := Event{TransportFailed: err != nil}
	finish.omit(BodyAbsent)
	finish.classify(req.Context(), err)
	var responseBody []byte
	var header http.Header
	var message string
	if err != nil {
		message = err.Error()
	}
	if resp != nil {
		status := resp.StatusCode
		finish.StatusCode = &status
		header = resp.Header
		switch {
		case status == http.StatusSwitchingProtocols || req.Header.Get("Upgrade") != "":
			finish.omit(BodyUpgrade)
		case resp.Body == nil || resp.Body == http.NoBody:
			finish.omit(BodyAbsent)
		default:
			limit := t.cfg.ResponseLimit(status)
			switch {
			case limit <= 0:
				finish.omit(BodyDisabled)
			case resp.ContentLength > limit && !t.cfg.CaptureOversizedPrefix:
				finish.omit(BodyTooLarge)
			default:
				data, readErr, complete := capture(resp.Body, limit, resp.ContentLength)
				resp.Body = &replayBody{prefix: data, body: resp.Body, err: readErr}
				if readErr != nil && readErr != io.EOF {
					t.diagnostic("response_body")
					finish.omit(BodyReadError)
					if err == nil {
						finish.classify(req.Context(), readErr)
						message = readErr.Error()
					}
				} else if resp.ContentLength > limit {
					finish.omit(BodyTooLarge)
				} else if complete {
					responseBody = data
					finish.BodyOmitted = false
					finish.BodyOmission = ""
				} else {
					finish.omit(BodyIncomplete)
				}
			}
		}
	}
	finish.Fields, finish.MetadataOmitted = metadata(method, url, message, header, t.cfg.MetadataLimit)
	finish.Body = responseBody
	if finishErr := observer.Finish(req.Context(), t.redact(finish)); finishErr != nil {
		t.diagnostic("finish")
	}
	return resp, err
}

func (e *Event) omit(reason BodyOmission) {
	e.BodyOmission = reason
	e.BodyOmitted = reason != ""
}

func (e *Event) classify(ctx context.Context, err error) {
	if err == nil {
		return
	}
	e.ErrorType = fmt.Sprintf("%T", err)
	var networkErr net.Error
	e.Timeout = errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &networkErr) && networkErr.Timeout())
	e.Canceled = errors.Is(err, context.Canceled)
	if ctxErr := ctx.Err(); ctxErr != nil && errors.Is(err, context.Cause(ctx)) {
		e.Timeout = e.Timeout || errors.Is(ctxErr, context.DeadlineExceeded)
		e.Canceled = e.Canceled || errors.Is(ctxErr, context.Canceled)
	}
}

// CloseIdleConnections forwards the request when the underlying transport supports it.
func (t *Transport) CloseIdleConnections() {
	if closer, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

func metadata(method, url, message string, header http.Header, limit int64) (Fields, bool) {
	if limit == 0 {
		return Fields{}, true
	}
	remaining := limit
	take := func(s string) bool {
		if int64(len(s)) > remaining {
			return false
		}
		remaining -= int64(len(s))
		return true
	}
	if !take(method) || !take(url) || !take(message) {
		return Fields{}, true
	}
	for k, values := range header {
		if !take(k) {
			return Fields{}, true
		}
		for _, v := range values {
			if !take(":") || !take(v) {
				return Fields{}, true
			}
		}
	}
	cloned := header.Clone()
	for k, values := range cloned {
		switch strings.ToLower(k) {
		case "authorization", "proxy-authorization", "cookie", "set-cookie", "x-api-key", "api-key":
			for i := range values {
				values[i] = "[REDACTED]"
			}
		}
	}
	return Fields{Method: method, URL: url, Error: message, Header: cloned}, false
}

func (t *Transport) requestBody(req *http.Request) ([]byte, BodyOmission, error) {
	switch {
	case req.Header.Get("Upgrade") != "":
		return nil, BodyUpgrade, nil
	case req.Body == nil || req.Body == http.NoBody:
		return nil, BodyAbsent, nil
	case t.cfg.RequestLimit == 0:
		return nil, BodyDisabled, nil
	case req.GetBody == nil:
		return nil, BodyNonReplayable, nil
	case req.ContentLength > t.cfg.RequestLimit:
		return nil, BodyTooLarge, nil
	}
	body, err := req.GetBody()
	if err != nil || body == nil {
		t.diagnostic("request_body")
		return nil, BodyReadError, err
	}
	data, readErr, complete := capture(body, t.cfg.RequestLimit, req.ContentLength)
	closeErr := body.Close()
	if readErr != nil && readErr != io.EOF {
		t.diagnostic("request_body")
		return nil, BodyReadError, readErr
	}
	if closeErr != nil {
		t.diagnostic("request_body")
		return nil, BodyCloseError, closeErr
	}
	if !complete {
		return nil, BodyIncomplete, nil
	}
	return data, "", nil
}

// Expose Read only, not bytes.Reader.WriteTo, which hands its slice to a writer.
type readOnlyReader struct{ reader *bytes.Reader }

func (r readOnlyReader) Read(p []byte) (int, error) { return r.reader.Read(p) }

// capture never reads past limit. A non-EOF error always makes the copy incomplete.
func capture(r io.Reader, limit, length int64) ([]byte, error, bool) {
	initial := min(limit, int64(4096))
	if length >= 0 && length <= limit {
		initial = min(length, int64(64*1024))
	}
	out := make([]byte, 0, int(initial))
	for int64(len(out)) < limit {
		if len(out) == cap(out) {
			grow := min(max(int64(cap(out)), 512), limit-int64(len(out)))
			out = slices.Grow(out, int(grow))
		}
		size := min(int64(cap(out)-len(out)), limit-int64(len(out)))
		n, err := r.Read(out[len(out) : len(out)+int(size)])
		out = out[:len(out)+n]
		if err != nil {
			return out, err, err == io.EOF
		}
		if n == 0 {
			return out, nil, false
		}
		if int64(len(out)) == length {
			return out, nil, true
		}
	}
	return out, nil, int64(len(out)) == length
}

type replayBody struct {
	prefix []byte
	body   io.ReadCloser
	err    error
}

func (r *replayBody) Read(p []byte) (int, error) {
	if len(r.prefix) > 0 {
		n := copy(p, r.prefix)
		r.prefix = r.prefix[n:]
		if len(r.prefix) == 0 && r.err != nil {
			err := r.err
			r.err = nil
			return n, err
		}
		return n, nil
	}
	if r.err != nil {
		err := r.err
		r.err = nil
		return 0, err
	}
	return r.body.Read(p)
}

func (r *replayBody) Close() error { return r.body.Close() }

// ReadBounded reads at most limit bytes without closing body. It consumes a
// captured replay prefix directly when one is available. The caller remains
// responsible for closing body.
func ReadBounded(body io.ReadCloser, limit int64) ([]byte, error) {
	if limit <= 0 {
		return nil, nil
	}
	r, ok := body.(*replayBody)
	if !ok {
		return io.ReadAll(io.LimitReader(body, limit))
	}
	n := int(min(int64(len(r.prefix)), limit))
	data := r.prefix[:n:n]
	r.prefix = r.prefix[n:]
	if len(r.prefix) == 0 && r.err != nil {
		err := r.err
		r.err = nil
		if err == io.EOF {
			err = nil
		}
		return data, err
	}
	if int64(n) == limit {
		return data, nil
	}
	tail, err := io.ReadAll(io.LimitReader(r.body, limit-int64(n)))
	return append(data, tail...), err
}
