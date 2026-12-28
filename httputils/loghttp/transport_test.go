package loghttp_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/global-torque/go-common/httputils/v2/loghttp"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type observer struct {
	start  func(context.Context, loghttp.Event) error
	finish func(context.Context, loghttp.Event) error
}

func (o *observer) Start(ctx context.Context, e loghttp.Event) error {
	if o.start != nil {
		return o.start(ctx, e)
	}
	return nil
}

func (o *observer) Finish(ctx context.Context, e loghttp.Event) error {
	if o.finish != nil {
		return o.finish(ctx, e)
	}
	return nil
}

func config(o func() loghttp.Observer) loghttp.Config {
	return loghttp.Config{
		NewObserver: o,
		Redact: func(e loghttp.Event) (loghttp.Fields, error) {
			return e.Fields, nil
		},
		RequestLimit: 1024, MetadataLimit: 4096,
		ResponseLimit: func(int) int64 { return 1024 },
	}
}

func request(t *testing.T, body string) *http.Request {
	t.Helper()
	r, err := http.NewRequest(http.MethodPost, "https://example.test/path?token=secret", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func transport(t *testing.T, base http.RoundTripper, cfg loghttp.Config) *loghttp.Transport {
	t.Helper()
	tr, err := loghttp.New(base, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func TestConstructorRejectsInvalidInputs(t *testing.T) {
	base := roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, nil })
	valid := config(func() loghttp.Observer { return &observer{} })
	for _, tc := range []struct {
		name string
		base http.RoundTripper
		edit func(*loghttp.Config)
	}{
		{"nil base", nil, func(*loghttp.Config) {}},
		{"nil redactor", base, func(c *loghttp.Config) { c.Redact = nil }},
		{"nil observer", base, func(c *loghttp.Config) { c.NewObserver = nil }},
		{"nil response limit", base, func(c *loghttp.Config) { c.ResponseLimit = nil }},
		{"negative request limit", base, func(c *loghttp.Config) { c.RequestLimit = -1 }},
		{"negative metadata limit", base, func(c *loghttp.Config) { c.MetadataLimit = -1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := valid
			tc.edit(&c)
			if _, err := loghttp.New(tc.base, c); err == nil {
				t.Fatal("expected invalid configuration to fail")
			}
		})
	}
}

func TestRedactionCannotMutateSignedRequestAndRunsBeforeBase(t *testing.T) {
	type key struct{}
	ctx := context.WithValue(context.Background(), key{}, "context")
	var mu sync.Mutex
	var steps []string
	count := 0
	record := func(step string) {
		mu.Lock()
		defer mu.Unlock()
		steps = append(steps, step)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		count++
		steps = append(steps, "server")
		mu.Unlock()
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != "body-secret" || r.URL.RawQuery != "token=secret" ||
			strings.Join(r.Header.Values("Authorization"), ",") != "header-secret,signature" {
			t.Errorf("wire request body=%q query=%q headers=%v err=%v", body, r.URL.RawQuery, r.Header, err)
		}
		w.Header().Set("Authorization", "response-secret")
		w.WriteHeader(http.StatusBadRequest)
		if _, err := w.Write([]byte("response-secret")); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/path?token=secret", strings.NewReader("body-secret"))
	if err != nil {
		t.Fatal(err)
	}
	r.Header["Authorization"] = []string{"header-secret", "signature"}
	var start, finish loghttp.Event
	o := &observer{
		start: func(c context.Context, e loghttp.Event) error {
			record("start")
			if c.Value(key{}) != "context" {
				t.Error("lost context")
			}
			start = e
			return nil
		},
		finish: func(c context.Context, e loghttp.Event) error {
			record("finish")
			if c.Value(key{}) != "context" {
				t.Error("lost context")
			}
			finish = e
			return nil
		},
	}
	cfg := config(func() loghttp.Observer { return o })
	cfg.Redact = func(e loghttp.Event) (loghttp.Fields, error) {
		e.Header.Set("Authorization", "redacted")
		e.URL = "redacted"
		if len(e.Body) > 0 {
			copy(e.Body, bytes.Repeat([]byte("*"), len(e.Body)))
		}
		e.Error = "redacted"
		return e.Fields, nil
	}
	serverClient := server.Client()
	base := roundTripFunc(func(got *http.Request) (*http.Response, error) {
		record("base")
		return serverClient.Transport.RoundTrip(got)
	})
	client := &http.Client{Transport: transport(t, base, cfg)}
	resp, err := client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil || string(b) != "response-secret" || resp.Header.Get("Authorization") != "response-secret" {
		t.Fatalf("caller response %q header %v: %v", b, resp.Header, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if count != 1 || strings.Join(steps, ",") != "start,base,server,finish" {
		t.Fatalf("count=%d ordering: %v", count, steps)
	}
	if start.URL != "redacted" || start.Header.Get("Authorization") != "redacted" || string(start.Body) != strings.Repeat("*", len("body-secret")) {
		t.Errorf("request not redacted: %+v", start)
	}
	if finish.StatusCode == nil || *finish.StatusCode != 400 || string(finish.Body) != strings.Repeat("*", len("response-secret")) || finish.Header.Get("Authorization") != "redacted" {
		t.Errorf("response not redacted: %+v", finish)
	}
}

func TestFailuresDoNotAlterTransportResult(t *testing.T) {
	sentinel := errors.New("network-secret")
	for _, stage := range []string{"start", "finish", "redact"} {
		t.Run(stage, func(t *testing.T) {
			var starts, finishes, calls int
			var initial, final loghttp.Event
			var diagnostics []string
			o := &observer{
				start: func(_ context.Context, e loghttp.Event) error {
					starts++
					initial = e
					if stage == "start" {
						return errors.New("secret")
					}
					return nil
				},
				finish: func(_ context.Context, e loghttp.Event) error {
					finishes++
					final = e
					if stage == "finish" {
						return errors.New("secret")
					}
					return nil
				},
			}
			cfg := config(func() loghttp.Observer { return o })
			cfg.Diagnostic = func(s string) { diagnostics = append(diagnostics, s) }
			cfg.Redact = func(e loghttp.Event) (loghttp.Fields, error) {
				if stage == "redact" {
					return loghttp.Fields{Method: "secret", URL: "secret", Header: http.Header{"Secret": {"secret"}}, Body: []byte("secret"), Error: "secret"}, errors.New("secret")
				}
				e.Error = "sanitized"
				return e.Fields, nil
			}
			base := roundTripFunc(func(*http.Request) (*http.Response, error) { calls++; return nil, sentinel })
			r := request(t, "secret")
			r.Header.Set("Authorization", "secret")
			resp, err := transport(t, base, cfg).RoundTrip(r)
			if resp != nil || !errors.Is(err, sentinel) || calls != 1 || starts != 1 || finishes != 1 {
				t.Fatalf("result resp=%v err=%v calls=%d start=%d finish=%d", resp, err, calls, starts, finishes)
			}
			if final.StatusCode != nil || !final.TransportFailed {
				t.Errorf("wrong failure event: %+v", final)
			}
			if stage == "redact" && (final.Error != "" || len(final.Body) != 0 || final.URL != "" || len(final.Header) != 0) {
				t.Errorf("redactor failure leaked fields: %+v", final)
			}
			if stage == "redact" && (initial.Method != "" || initial.URL != "" || initial.Error != "" || len(initial.Header) != 0 || len(initial.Body) != 0) {
				t.Errorf("redactor failure leaked request fields: %+v", initial)
			}
			if stage != "redact" && final.Error != "sanitized" {
				t.Errorf("error not sanitized: %+v", final)
			}
			if len(diagnostics) == 0 {
				t.Fatal("missing diagnostic")
			}
			for _, s := range diagnostics {
				if strings.Contains(s, "secret") {
					t.Errorf("unsafe diagnostic %q", s)
				}
			}
		})
	}
}

type resultReader struct {
	data     []byte
	err      error
	closeErr error
	closed   bool
	reads    int
}

func (r *resultReader) Read(p []byte) (int, error) {
	r.reads++
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	if len(r.data) == 0 && r.err != nil {
		return n, r.err
	}
	return n, nil
}
func (r *resultReader) Close() error { r.closed = true; return r.closeErr }

func TestResponseCaptureBoundaries(t *testing.T) {
	sentinel := errors.New("read failure")
	closeSentinel := errors.New("close failure")
	for _, tc := range []struct {
		name, body    string
		length, limit int64
		readErr       error
		omitted       bool
		wantReads     int
	}{
		{"complete known", "abc", 3, 3, nil, false, 1},
		{"known oversized", "abcdef", 6, 3, nil, true, 0},
		{"unknown exact cap", "abc", -1, 3, nil, true, 1},
		{"disabled", "abc", 3, 0, nil, true, 0},
		{"matching length with error", "abc", 3, 3, sentinel, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := &resultReader{data: []byte(tc.body), err: tc.readErr}
			if tc.readErr != nil {
				body.closeErr = closeSentinel
			}
			var final loghttp.Event
			var redactorSawBody bool
			cfg := config(func() loghttp.Observer {
				return &observer{finish: func(_ context.Context, e loghttp.Event) error { final = e; return nil }}
			})
			cfg.ResponseLimit = func(status int) int64 {
				if status != 200 {
					t.Errorf("status %d", status)
				}
				return tc.limit
			}
			cfg.Redact = func(e loghttp.Event) (loghttp.Fields, error) {
				if e.StatusCode != nil && len(e.Body) != 0 {
					redactorSawBody = true
				}
				return e.Fields, nil
			}
			base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: body, ContentLength: tc.length, Request: r}, nil
			})
			resp, err := transport(t, base, cfg).RoundTrip(request(t, ""))
			if err != nil {
				t.Fatal(err)
			}
			if body.reads != tc.wantReads {
				t.Errorf("reads before caller: %d want %d", body.reads, tc.wantReads)
			}
			if final.StatusCode == nil || *final.StatusCode != 200 || final.BodyOmitted != tc.omitted {
				t.Errorf("event: %+v", final)
			}
			if tc.omitted && (redactorSawBody || len(final.Body) != 0) {
				t.Errorf("incomplete body exposed: %+v", final)
			}
			if !tc.omitted && string(final.Body) != tc.body {
				t.Errorf("captured %q", final.Body)
			}
			got, readErr := io.ReadAll(resp.Body)
			if string(got) != tc.body || readErr != tc.readErr {
				t.Errorf("caller got %q, %v", got, readErr)
			}
			if err := resp.Body.Close(); err != body.closeErr {
				t.Errorf("close error = %v, want %v", err, body.closeErr)
			}
			if !body.closed {
				t.Error("close not delegated")
			}
		})
	}
}

func TestCancellationAndPerRequestObservers(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var final loghttp.Event
	cfg := config(func() loghttp.Observer {
		return &observer{finish: func(c context.Context, e loghttp.Event) error {
			if !errors.Is(c.Err(), context.Canceled) {
				t.Errorf("context: %v", c.Err())
			}
			final = e
			return nil
		}}
	})
	base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		cancel()
		return nil, r.Context().Err()
	})
	_, err := transport(t, base, cfg).RoundTrip(request(t, "").WithContext(ctx))
	if !errors.Is(err, context.Canceled) || !final.TransportFailed || final.StatusCode != nil {
		t.Fatalf("err=%v event=%+v", err, final)
	}

	var mu sync.Mutex
	seen := map[string]int{}
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	cfg = config(func() loghttp.Observer {
		var id string
		return &observer{
			start: func(_ context.Context, e loghttp.Event) error { id = e.URL; return nil },
			finish: func(_ context.Context, e loghttp.Event) error {
				mu.Lock()
				defer mu.Unlock()
				if id != e.URL {
					t.Errorf("observer shared: %q != %q", id, e.URL)
				}
				seen[id]++
				return nil
			},
		}
	})
	base = func(r *http.Request) (*http.Response, error) {
		entered <- struct{}{}
		<-release
		return &http.Response{StatusCode: 204, Header: make(http.Header), Body: http.NoBody, Request: r}, nil
	}
	client := &http.Client{Transport: transport(t, base, cfg)}
	var wg sync.WaitGroup
	for _, path := range []string{"one", "two"} {
		wg.Add(1)
		go func(path string) {
			defer wg.Done()
			resp, err := client.Get("https://example.test/" + path)
			if err != nil {
				t.Error(err)
				return
			}
			if err := resp.Body.Close(); err != nil {
				t.Error(err)
			}
		}(path)
	}
	<-entered
	<-entered
	close(release)
	wg.Wait()
	if len(seen) != 2 {
		t.Errorf("observers saw %v", seen)
	}
	for _, count := range seen {
		if count != 1 {
			t.Errorf("finish count %d", count)
		}
	}
}

func TestRequestCaptureLimits(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		requestLimit, metadataLimit  int64
		replay                       bool
		bodyOmitted, metadataOmitted bool
	}{
		{"replayable", 10, 4096, true, false, false},
		{"not replayable", 10, 4096, false, true, false},
		{"disabled", 0, 4096, true, true, false},
		{"oversized", 2, 4096, true, true, false},
		{"metadata oversized", 10, 1, true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := request(t, "abc")
			r.Header.Set("X-Secret", "secret")
			if !tc.replay {
				r.GetBody = nil
			}
			var start loghttp.Event
			cfg := config(func() loghttp.Observer {
				return &observer{start: func(_ context.Context, e loghttp.Event) error { start = e; return nil }}
			})
			cfg.RequestLimit, cfg.MetadataLimit = tc.requestLimit, tc.metadataLimit
			redactedRequests := 0
			cfg.Redact = func(e loghttp.Event) (loghttp.Fields, error) {
				if e.StatusCode != nil || e.TransportFailed {
					return e.Fields, nil
				}
				redactedRequests++
				if tc.bodyOmitted {
					if len(e.Body) != 0 {
						t.Errorf("redactor received omitted body: %q", e.Body)
					}
					e.Body = []byte("replacement")
				}
				if tc.metadataOmitted {
					if e.Method != "" || e.URL != "" || len(e.Header) != 0 {
						t.Errorf("redactor received omitted metadata: %+v", e)
					}
					e.Method = "replacement"
					e.URL = "replacement"
					e.Header = http.Header{"Replacement": {"replacement"}}
				}
				return e.Fields, nil
			}
			base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				b, err := io.ReadAll(r.Body)
				if err != nil || string(b) != "abc" {
					t.Errorf("base body %q: %v", b, err)
				}
				return &http.Response{StatusCode: 204, Header: make(http.Header), Body: http.NoBody, Request: r}, nil
			})
			resp, err := transport(t, base, cfg).RoundTrip(r)
			if err != nil {
				t.Fatal(err)
			}
			if err := resp.Body.Close(); err != nil {
				t.Fatal(err)
			}
			if redactedRequests != 1 {
				t.Errorf("request redactor calls: %d", redactedRequests)
			}
			if start.BodyOmitted != tc.bodyOmitted || start.MetadataOmitted != tc.metadataOmitted {
				t.Errorf("event: %+v", start)
			}
			if tc.bodyOmitted && len(start.Body) != 0 {
				t.Errorf("omitted body exposed: %q", start.Body)
			}
			if !tc.bodyOmitted && string(start.Body) != "abc" {
				t.Errorf("body: %q", start.Body)
			}
			if tc.metadataOmitted && (start.URL != "" || start.Method != "" || len(start.Header) != 0) {
				t.Errorf("omitted metadata exposed: %+v", start)
			}
			if !tc.metadataOmitted && (start.Method != http.MethodPost || start.URL != r.URL.String() || start.Header.Get("X-Secret") != "secret") {
				t.Errorf("allowed metadata lost: %+v", start)
			}
		})
	}
}

func TestMetadataLimitCountsEmptyHeaderValues(t *testing.T) {
	for _, tc := range []struct {
		name    string
		short   bool
		omitted bool
	}{
		{"exact budget", false, false},
		{"one byte under", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := request(t, "abc")
			r.Header["X-X"] = []string{"", ""}
			limit := int64(len(r.Method) + len(r.URL.String()) + len("X-X") + 2)
			if tc.short {
				limit--
			}
			var redacted, observed []loghttp.Event
			cfg := config(func() loghttp.Observer {
				return &observer{
					start:  func(_ context.Context, e loghttp.Event) error { observed = append(observed, e); return nil },
					finish: func(_ context.Context, e loghttp.Event) error { observed = append(observed, e); return nil },
				}
			})
			cfg.MetadataLimit = limit
			cfg.Redact = func(e loghttp.Event) (loghttp.Fields, error) {
				redacted = append(redacted, e)
				return e.Fields, nil
			}
			base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Header: http.Header{"X-X": {"", ""}}, Body: io.NopCloser(strings.NewReader("xyz")), ContentLength: 3, Request: r}, nil
			})
			resp, err := transport(t, base, cfg).RoundTrip(r)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if err := resp.Body.Close(); err != nil {
				t.Fatal(err)
			}
			checkHeader := func(h http.Header) bool {
				values, ok := h["X-X"]
				return ok && len(values) == 2 && values[0] == "" && values[1] == ""
			}
			if string(body) != "xyz" || resp.StatusCode != 200 || !checkHeader(r.Header) || !checkHeader(resp.Header) {
				t.Errorf("caller response=%q status=%d request headers=%v response headers=%v", body, resp.StatusCode, r.Header, resp.Header)
			}
			for name, events := range map[string][]loghttp.Event{"redactor": redacted, "observer": observed} {
				if len(events) != 2 {
					t.Errorf("%s received %d events", name, len(events))
					continue
				}
				for i, e := range events {
					if e.MetadataOmitted != tc.omitted {
						t.Errorf("%s event %d omission=%v", name, i, e.MetadataOmitted)
					}
					if tc.omitted {
						if e.Method != "" || e.URL != "" || len(e.Header) != 0 {
							t.Errorf("%s event %d exposed metadata: %+v", name, i, e)
						}
					} else if e.Method != r.Method || e.URL != r.URL.String() || !checkHeader(e.Header) {
						t.Errorf("%s event %d lost metadata: %+v", name, i, e)
					}
					if i == 0 && (e.StatusCode != nil || string(e.Body) != "abc") {
						t.Errorf("%s request event: %+v", name, e)
					}
					if i == 1 && (e.StatusCode == nil || *e.StatusCode != 200 || string(e.Body) != "xyz") {
						t.Errorf("%s response event: %+v", name, e)
					}
				}
			}
		})
	}
}

func TestFinishBeforeOuterValidation(t *testing.T) {
	for _, status := range []int{200, 302} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var steps []string
			cfg := config(func() loghttp.Observer {
				return &observer{finish: func(_ context.Context, e loghttp.Event) error {
					steps = append(steps, "finish")
					if e.StatusCode == nil || *e.StatusCode != status {
						t.Errorf("status: %+v", e)
					}
					return nil
				}}
			})
			base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("invalid")), ContentLength: 7, Request: r}, nil
			})
			inner := transport(t, base, cfg)
			outer := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				resp, err := inner.RoundTrip(r)
				if err != nil {
					return nil, err
				}
				steps = append(steps, "validate")
				if err := resp.Body.Close(); err != nil {
					t.Error(err)
				}
				return nil, errors.New("rejected")
			})
			_, err := outer.RoundTrip(request(t, ""))
			if err == nil || strings.Join(steps, ",") != "finish,validate" {
				t.Fatalf("err=%v steps=%v", err, steps)
			}
		})
	}
}

func TestRequestReplayCopyClosed(t *testing.T) {
	copyBody := &resultReader{data: []byte("abc")}
	r := request(t, "abc")
	r.GetBody = func() (io.ReadCloser, error) { return copyBody, nil }
	cfg := config(func() loghttp.Observer { return &observer{} })
	base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if !copyBody.closed {
			t.Error("replay body was not closed before sending")
		}
		got, err := io.ReadAll(r.Body)
		if err != nil || string(got) != "abc" {
			t.Errorf("original body %q: %v", got, err)
		}
		return &http.Response{StatusCode: 204, Header: make(http.Header), Body: http.NoBody, Request: r}, nil
	})
	resp, err := transport(t, base, cfg).RoundTrip(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestResponseUnknownLengthPreservesUnreadTail(t *testing.T) {
	body := &resultReader{data: []byte("abcdef")}
	var final loghttp.Event
	cfg := config(func() loghttp.Observer {
		return &observer{finish: func(_ context.Context, e loghttp.Event) error { final = e; return nil }}
	})
	cfg.ResponseLimit = func(status int) int64 {
		if status == http.StatusBadRequest {
			return 3
		}
		return 0
	}
	base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusBadRequest, Header: make(http.Header), Body: body, ContentLength: -1, Request: r}, nil
	})
	resp, err := transport(t, base, cfg).RoundTrip(request(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	if !final.BodyOmitted || len(final.Body) != 0 || string(body.data) != "def" {
		t.Errorf("event=%+v unread=%q", final, body.data)
	}
	got, err := io.ReadAll(resp.Body)
	if err != nil || string(got) != "abcdef" {
		t.Errorf("caller %q: %v", got, err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if !body.closed {
		t.Error("close not delegated")
	}
}
