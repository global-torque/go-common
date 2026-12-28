package loghttp_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/global-torque/go-common/httputils/v2/loghttp"
)

func TestSensitiveHeadersMaskedBeforePolicy(t *testing.T) {
	headers := http.Header{"aUtHoRiZaTiOn": {"secret"}, "proxy-authorization": {"secret"}, "COOKIE": {"secret"}, "set-cookie": {"secret"}, "x-api-key": {"secret"}, "API-key": {"secret"}, "X-Public": {"visible"}}
	r := request(t, "abc")
	r.Header = headers.Clone()
	var seen int
	cfg := config(func() loghttp.Observer { return &observer{} })
	cfg.Redact = func(e loghttp.Event) (loghttp.Fields, error) {
		seen++
		for k, values := range e.Header {
			if k != "X-Public" {
				for _, v := range values {
					if strings.Contains(v, "secret") {
						t.Errorf("policy received %s=%q", k, v)
					}
				}
			}
		}
		if e.Header.Get("X-Public") != "visible" {
			t.Error("public header lost")
		}
		return e.Fields, nil
	}
	base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		for k, v := range headers {
			if strings.Join(r.Header[k], ",") != strings.Join(v, ",") {
				t.Errorf("request changed %s", k)
			}
		}
		return &http.Response{StatusCode: 200, Header: headers.Clone(), Body: http.NoBody}, nil
	})
	resp, err := transport(t, base, cfg).RoundTrip(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	for k, v := range headers {
		if strings.Join(resp.Header[k], ",") != strings.Join(v, ",") {
			t.Errorf("response changed %s", k)
		}
	}
	if seen != 2 {
		t.Fatalf("policy calls %d", seen)
	}
}

func TestNilObserverDelegatesWithoutCapture(t *testing.T) {
	r := request(t, "abc")
	calls := 0
	r.GetBody = func() (io.ReadCloser, error) { calls++; return io.NopCloser(strings.NewReader("abc")), nil }
	var diagnostics []string
	cfg := config(func() loghttp.Observer { return nil })
	cfg.Diagnostic = func(s string) { diagnostics = append(diagnostics, s) }
	cfg.Redact = func(e loghttp.Event) (loghttp.Fields, error) { t.Error("unexpected redaction"); return e.Fields, nil }
	body := &resultReader{data: []byte("response")}
	expected := &http.Response{StatusCode: 200, Body: body, ContentLength: 8}
	var baseCalls int
	base := roundTripFunc(func(got *http.Request) (*http.Response, error) {
		baseCalls++
		if got != r {
			t.Error("base received a different request")
		}
		return expected, nil
	})
	resp, err := transport(t, base, cfg).RoundTrip(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if baseCalls != 1 || resp != expected || resp.Body != body {
		t.Errorf("base calls=%d response identity=%v body identity=%v", baseCalls, resp == expected, resp.Body == body)
	}
	if calls != 0 || body.reads != 0 || len(diagnostics) != 1 || diagnostics[0] != "observer" {
		t.Errorf("capture calls=%d reads=%d diagnostic=%v", calls, body.reads, diagnostics)
	}
}

func TestTransportContextCauseClassification(t *testing.T) {
	for _, tc := range []struct {
		name              string
		timeout, canceled bool
	}{
		{"cancel cause", false, true},
		{"timeout cause", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entered := make(chan struct{})
			release := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(entered)
				<-release
			}))
			defer server.Close()
			defer close(release)
			cause := errors.New("unique " + tc.name)
			var ctx context.Context
			var cancel func()
			if tc.timeout {
				ctx, cancel = context.WithTimeoutCause(context.Background(), 3*time.Second, cause)
			} else {
				var cancelCause context.CancelCauseFunc
				ctx, cancelCause = context.WithCancelCause(context.Background())
				cancel = func() { cancelCause(cause) }
			}
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			var final loghttp.Event
			var finishes int
			cfg := config(func() loghttp.Observer {
				return &observer{finish: func(_ context.Context, e loghttp.Event) error {
					final = e
					finishes++
					return nil
				}}
			})
			var underlyingErr error
			standard := http.DefaultTransport.(*http.Transport).Clone()
			defer standard.CloseIdleConnections()
			base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				resp, err := standard.RoundTrip(r)
				underlyingErr = err
				return resp, err
			})
			tr := transport(t, base, cfg)
			done := make(chan error, 1)
			go func() {
				_, err := tr.RoundTrip(req)
				done <- err
			}()
			select {
			case <-entered:
			case err := <-done:
				t.Fatalf("request ended before reaching endpoint: %v", err)
			}
			if !tc.timeout {
				cancel()
			}
			err = <-done
			if err != cause || err != underlyingErr || context.Cause(ctx) != cause {
				t.Errorf("err=%v underlying=%v cause=%v", err, underlyingErr, context.Cause(ctx))
			}
			if finishes != 1 || !final.TransportFailed || final.Timeout != tc.timeout || final.Canceled != tc.canceled {
				t.Errorf("finishes=%d event=%+v", finishes, final)
			}
		})
	}
	t.Run("unrelated error with canceled context", func(t *testing.T) {
		cause := errors.New("cancellation cause")
		other := errors.New("unrelated transport error")
		ctx, cancel := context.WithCancelCause(context.Background())
		cancel(cause)
		var final loghttp.Event
		var finishes int
		cfg := config(func() loghttp.Observer {
			return &observer{finish: func(_ context.Context, e loghttp.Event) error {
				final = e
				finishes++
				return nil
			}}
		})
		base := roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, other })
		_, err := transport(t, base, cfg).RoundTrip(request(t, "").WithContext(ctx))
		if err != other || context.Cause(ctx) != cause || finishes != 1 || !final.TransportFailed || final.Timeout || final.Canceled {
			t.Errorf("err=%v cause=%v finishes=%d event=%+v", err, context.Cause(ctx), finishes, final)
		}
	})
}

func TestErrorClassification(t *testing.T) {
	for _, tc := range []struct {
		name              string
		err               error
		timeout, canceled bool
	}{
		{"deadline", fmt.Errorf("wrapped: %w", context.DeadlineExceeded), true, false},
		{"canceled", fmt.Errorf("wrapped: %w", context.Canceled), false, true},
		{"network timeout", &net.DNSError{IsTimeout: true}, true, false},
		{"other", errors.New("failure"), false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var final loghttp.Event
			cfg := config(func() loghttp.Observer {
				return &observer{finish: func(_ context.Context, e loghttp.Event) error { final = e; return nil }}
			})
			base := roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, tc.err })
			_, err := transport(t, base, cfg).RoundTrip(request(t, "abc"))
			if !errors.Is(err, tc.err) || !final.TransportFailed || final.ErrorType != fmt.Sprintf("%T", tc.err) || final.Timeout != tc.timeout || final.Canceled != tc.canceled {
				t.Errorf("err=%v event=%+v", err, final)
			}
		})
	}
	t.Run("body read error retains status", func(t *testing.T) {
		sentinel := fmt.Errorf("body: %w", context.DeadlineExceeded)
		body := &resultReader{data: []byte("abc"), err: sentinel}
		var final loghttp.Event
		cfg := config(func() loghttp.Observer {
			return &observer{finish: func(_ context.Context, e loghttp.Event) error { final = e; return nil }}
		})
		base := roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 502, Body: body, ContentLength: 3}, nil
		})
		resp, err := transport(t, base, cfg).RoundTrip(request(t, "abc"))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, readErr := io.ReadAll(resp.Body)
		if string(b) != "abc" || !errors.Is(readErr, sentinel) || final.StatusCode == nil || *final.StatusCode != 502 || final.TransportFailed || final.ErrorType != fmt.Sprintf("%T", sentinel) || !final.Timeout || string(final.BodyOmission) != "read_error" {
			t.Errorf("body=%q err=%v event=%+v", b, readErr, final)
		}
	})
}

func TestRequestOmissionReasons(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		edit         func(*http.Request, *loghttp.Config)
	}{
		{"complete", "", func(*http.Request, *loghttp.Config) {}},
		{"absent", "absent", func(r *http.Request, _ *loghttp.Config) { r.Body = http.NoBody }},
		{"disabled", "disabled", func(_ *http.Request, c *loghttp.Config) { c.RequestLimit = 0 }},
		{"non replayable", "non_replayable", func(r *http.Request, _ *loghttp.Config) { r.GetBody = nil }},
		{"too large", "too_large", func(_ *http.Request, c *loghttp.Config) { c.RequestLimit = 2 }},
		{"unknown exact cap", "incomplete", func(r *http.Request, c *loghttp.Config) { r.ContentLength = -1; c.RequestLimit = 3 }},
		{"read error", "read_error", func(r *http.Request, _ *loghttp.Config) {
			r.GetBody = func() (io.ReadCloser, error) { return &resultReader{data: []byte("abc"), err: errors.New("read")}, nil }
		}},
		{"close error", "close_error", func(r *http.Request, _ *loghttp.Config) {
			r.GetBody = func() (io.ReadCloser, error) {
				return &resultReader{data: []byte("abc"), closeErr: errors.New("close")}, nil
			}
		}},
		{"upgrade", "upgrade", func(r *http.Request, _ *loghttp.Config) { r.Header.Set("Upgrade", "websocket") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var start loghttp.Event
			cfg := config(func() loghttp.Observer {
				return &observer{start: func(_ context.Context, e loghttp.Event) error { start = e; return nil }}
			})
			r := request(t, "abc")
			tc.edit(r, &cfg)
			base := roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 204, Body: http.NoBody}, nil
			})
			resp, err := transport(t, base, cfg).RoundTrip(r)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if string(start.BodyOmission) != tc.reason || start.BodyOmitted != (tc.reason != "") {
				t.Errorf("event=%+v want reason %q", start, tc.reason)
			}
		})
	}
}

func TestReaderRedaction(t *testing.T) {
	var events []loghttp.Event
	var bodies []string
	cfg := config(func() loghttp.Observer {
		return &observer{start: func(_ context.Context, e loghttp.Event) error { events = append(events, e); return nil }, finish: func(_ context.Context, e loghttp.Event) error { events = append(events, e); return nil }}
	})
	cfg.Redact = nil
	cfg.RedactReader = func(e loghttp.Event, r io.Reader) (loghttp.Fields, error) {
		if e.Body != nil {
			t.Errorf("reader redactor received event body: %q", e.Body)
		}
		if r != nil {
			b, err := io.ReadAll(r)
			if err != nil {
				t.Fatal(err)
			}
			bodies = append(bodies, string(b))
		}
		return loghttp.Fields{Body: []byte("masked")}, nil
	}
	base := roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("reply")), ContentLength: 5}, nil
	})
	resp, err := transport(t, base, cfg).RoundTrip(request(t, "secret"))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if strings.Join(bodies, ",") != "secret,reply" || len(events) != 2 || string(events[0].Body) != "masked" || string(events[1].Body) != "masked" {
		t.Errorf("bodies=%v events=%+v", bodies, events)
	}
	cfg.Redact = func(e loghttp.Event) (loghttp.Fields, error) { return e.Fields, nil }
	if _, err := loghttp.New(base, cfg); err == nil {
		t.Error("both redactors accepted")
	}
}

func TestReadBoundedReplay(t *testing.T) {
	for _, tc := range []struct {
		name         string
		limit        int64
		partial      bool
		readErr      error
		want         string
		wantErr      error
		tail         string
		captureLimit int64
	}{
		{"tail", 2, false, nil, "ab", nil, "cdef", 3},
		{"larger", 10, false, nil, "abcdef", nil, "", 3},
		{"partial", 2, true, nil, "bc", nil, "def", 3},
		{"zero", 0, false, nil, "", nil, "abcdef", 3},
		{"simultaneous tail error", 6, false, io.ErrUnexpectedEOF, "abcdef", io.ErrUnexpectedEOF, "", 3},
		{"simultaneous captured prefix error", 6, false, io.ErrUnexpectedEOF, "abcdef", io.ErrUnexpectedEOF, "", 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := &resultReader{data: []byte("abcdef"), err: tc.readErr}
			cfg := config(func() loghttp.Observer { return &observer{} })
			cfg.ResponseLimit = func(int) int64 { return tc.captureLimit }
			base := roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: body, ContentLength: -1}, nil
			})
			resp, err := transport(t, base, cfg).RoundTrip(request(t, ""))
			if err != nil {
				t.Fatal(err)
			}
			if tc.partial {
				p := make([]byte, 1)
				if _, err := resp.Body.Read(p); err != nil || string(p) != "a" {
					t.Fatalf("partial %q %v", p, err)
				}
			}
			got, err := loghttp.ReadBounded(resp.Body, tc.limit)
			if string(got) != tc.want || !errors.Is(err, tc.wantErr) {
				t.Errorf("got=%q err=%v", got, err)
			}
			if tc.name == "simultaneous captured prefix error" && err != tc.wantErr {
				t.Errorf("captured prefix error = %v, want exact sentinel %v", err, tc.wantErr)
			}
			if body.closed {
				t.Error("ReadBounded closed caller body")
			}
			tail, _ := io.ReadAll(resp.Body)
			if string(tail) != tc.tail {
				t.Errorf("tail=%q", tail)
			}
			if err := resp.Body.Close(); err != nil || !body.closed {
				t.Errorf("close=%v closed=%v", err, body.closed)
			}
		})
	}
}

func TestOversizedResponsePrefixOptIn(t *testing.T) {
	timeout := fmt.Errorf("body: %w", context.DeadlineExceeded)
	for _, tc := range []struct {
		name, data, reason, prefix, tail string
		readErr                          error
		reads                            int
	}{
		{"bounded prefix", "abcdef", "too_large", "abc", "def", nil, 1},
		{"early EOF", "ab", "too_large", "ab", "", nil, 2},
		{"simultaneous timeout", "abc", "read_error", "abc", "", timeout, 1},
	} {
		for _, readerPolicy := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/reader=%t", tc.name, readerPolicy), func(t *testing.T) {
				body := &resultReader{data: []byte(tc.data), err: tc.readErr}
				var final loghttp.Event
				var redactions int
				cfg := config(func() loghttp.Observer {
					return &observer{finish: func(_ context.Context, e loghttp.Event) error {
						final = e
						return nil
					}}
				})
				cfg.CaptureOversizedPrefix = true
				cfg.ResponseLimit = func(int) int64 { return 3 }
				if readerPolicy {
					cfg.Redact = nil
					cfg.RedactReader = func(e loghttp.Event, r io.Reader) (loghttp.Fields, error) {
						if e.StatusCode != nil {
							redactions++
							if e.Body != nil || r != nil {
								t.Error("omitted response exposed to reader redactor")
							}
						}
						return e.Fields, nil
					}
				} else {
					cfg.Redact = func(e loghttp.Event) (loghttp.Fields, error) {
						if e.StatusCode != nil {
							redactions++
							if len(e.Body) != 0 {
								t.Errorf("omitted response exposed to redactor: %q", e.Body)
							}
						}
						return e.Fields, nil
					}
				}
				base := roundTripFunc(func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: 502, Body: body, ContentLength: 6}, nil
				})
				resp, err := transport(t, base, cfg).RoundTrip(request(t, ""))
				if err != nil {
					t.Fatal(err)
				}
				if string(body.data) != tc.tail {
					t.Errorf("unread tail after RoundTrip=%q want=%q", body.data, tc.tail)
				}
				if body.reads != tc.reads || body.closed || resp.ContentLength != 6 {
					t.Errorf("reads=%d closed=%v length=%d", body.reads, body.closed, resp.ContentLength)
				}
				if redactions != 1 || final.StatusCode == nil || *final.StatusCode != 502 || final.TransportFailed ||
					!final.BodyOmitted || string(final.BodyOmission) != tc.reason || len(final.Body) != 0 ||
					final.Timeout != (tc.readErr != nil) {
					t.Errorf("redactions=%d event=%+v", redactions, final)
				}
				if tc.readErr != nil && final.ErrorType != fmt.Sprintf("%T", tc.readErr) {
					t.Errorf("error type=%q", final.ErrorType)
				}
				got, readErr := loghttp.ReadBounded(resp.Body, 3)
				if string(got) != tc.prefix || readErr != tc.readErr {
					t.Errorf("prefix=%q err=%v", got, readErr)
				}
				if body.closed {
					t.Error("ReadBounded closed caller body")
				}
				tail, err := io.ReadAll(resp.Body)
				if err != nil || string(tail) != tc.tail {
					t.Errorf("tail=%q err=%v", tail, err)
				}
				if err := resp.Body.Close(); err != nil || !body.closed {
					t.Errorf("close=%v closed=%v", err, body.closed)
				}
			})
		}
	}
}

type idleTransport struct{ closed bool }

func (i *idleTransport) RoundTrip(*http.Request) (*http.Response, error) { return nil, nil }
func (i *idleTransport) CloseIdleConnections()                           { i.closed = true }
func TestCloseIdleConnections(t *testing.T) {
	base := &idleTransport{}
	tr := transport(t, base, config(func() loghttp.Observer { return &observer{} }))
	tr.CloseIdleConnections()
	if !base.closed {
		t.Fatal("not forwarded")
	}
	transport(t, roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, nil }), config(func() loghttp.Observer { return &observer{} })).CloseIdleConnections()
}

func BenchmarkReadBounded(b *testing.B) {
	for _, size := range []int{128, 1024*1024 - 1} {
		b.Run(fmt.Sprintf("bytes_%d", size), func(b *testing.B) {
			payload := strings.Repeat("x", size)
			cfg := config(func() loghttp.Observer { return &observer{} })
			cfg.Redact = nil
			cfg.ResponseLimit = func(int) int64 { return 1024 * 1024 }
			cfg.RedactReader = func(e loghttp.Event, r io.Reader) (loghttp.Fields, error) {
				if e.Body != nil {
					b.Fatal("reader redactor received event body")
				}
				var n int64
				if r != nil {
					var err error
					n, err = io.Copy(io.Discard, r)
					if err != nil {
						return loghttp.Fields{}, err
					}
				}
				if e.StatusCode != nil && n != int64(size) {
					b.Fatalf("captured %d bytes, want %d", n, size)
				}
				return e.Fields, nil
			}
			base := roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload)), ContentLength: int64(size)}, nil
			})
			tr, err := loghttp.New(base, cfg)
			if err != nil {
				b.Fatal(err)
			}
			req, err := http.NewRequest(http.MethodGet, "https://example.test/", nil)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.SetBytes(int64(size))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				resp, err := tr.RoundTrip(req)
				if err != nil {
					b.Fatal(err)
				}
				got, err := loghttp.ReadBounded(resp.Body, int64(size))
				if err != nil || len(got) != size {
					b.Fatal(err)
				}
				if err := resp.Body.Close(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestResponseOmissionReasons(t *testing.T) {
	for _, tc := range []struct {
		name, reason  string
		body          io.ReadCloser
		length, limit int64
		upgrade       bool
	}{
		{"absent", "absent", http.NoBody, 0, 3, false},
		{"disabled", "disabled", io.NopCloser(strings.NewReader("abc")), 3, 0, false},
		{"too large", "too_large", io.NopCloser(strings.NewReader("abcd")), 4, 3, false},
		{"incomplete", "incomplete", io.NopCloser(strings.NewReader("abc")), -1, 3, false},
		{"upgrade", "upgrade", io.NopCloser(strings.NewReader("abc")), 3, 3, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var final loghttp.Event
			cfg := config(func() loghttp.Observer {
				return &observer{finish: func(_ context.Context, e loghttp.Event) error { final = e; return nil }}
			})
			cfg.ResponseLimit = func(int) int64 { return tc.limit }
			r := request(t, "abc")
			if tc.upgrade {
				r.Header.Set("Upgrade", "websocket")
			}
			base := roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: tc.body, ContentLength: tc.length}, nil
			})
			resp, err := transport(t, base, cfg).RoundTrip(r)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if string(final.BodyOmission) != tc.reason || !final.BodyOmitted || len(final.Body) != 0 {
				t.Errorf("event=%+v want=%q", final, tc.reason)
			}
		})
	}
}

func TestReaderRedactionFailureAndOmittedBody(t *testing.T) {
	var events []loghttp.Event
	cfg := config(func() loghttp.Observer {
		return &observer{start: func(_ context.Context, e loghttp.Event) error { events = append(events, e); return nil }, finish: func(_ context.Context, e loghttp.Event) error { events = append(events, e); return nil }}
	})
	cfg.Redact = nil
	cfg.RequestLimit = 0
	cfg.RedactReader = func(e loghttp.Event, r io.Reader) (loghttp.Fields, error) {
		if e.Body != nil {
			t.Errorf("reader redactor received event body: %q", e.Body)
		}
		if e.StatusCode == nil && r != nil {
			b, _ := io.ReadAll(r)
			if len(b) != 0 {
				t.Errorf("omitted body exposed: %q", b)
			}
		}
		return loghttp.Fields{Body: []byte("secret"), URL: "secret"}, errors.New("redaction failure")
	}
	base := roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("reply")), ContentLength: 5}, nil
	})
	resp, err := transport(t, base, cfg).RoundTrip(request(t, "secret"))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if len(events) != 2 {
		t.Fatalf("events=%v", events)
	}
	for _, e := range events {
		if len(e.Body) != 0 || e.URL != "" || !e.BodyOmitted || string(e.BodyOmission) != "redaction_failed" {
			t.Errorf("event=%+v", e)
		}
	}
}
