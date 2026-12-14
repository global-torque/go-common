package healthcheck

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/global-torque/go-common/server/v3/route"
	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
)

func TestHealthRoutesReportSanitizedStatuses(t *testing.T) {
	tests := []struct {
		name        string
		checks      []Check
		path        string
		wantCode    int
		wantStatus  string
		wantChecks  map[string]string
		wantCalls   int32
		leakStrings []string
	}{
		{
			name:       "alive checks only process availability",
			checks:     []Check{{Name: "database", Required: true, Check: func(context.Context) error { return errors.New("must not run") }}},
			path:       "/health/alive",
			wantCode:   http.StatusOK,
			wantStatus: statusOK,
			wantCalls:  0,
		},
		{
			name: "healthy",
			checks: []Check{{
				Name:     "database",
				Required: true,
				Check:    func(context.Context) error { return nil },
			}},
			path:       "/health/ready",
			wantCode:   http.StatusOK,
			wantStatus: statusOK,
			wantChecks: map[string]string{"database": statusOK},
			wantCalls:  1,
		},
		{
			name: "optional failure degrades",
			checks: []Check{{
				Name:     "alchemy",
				Required: false,
				Check:    func(context.Context) error { return errors.New("https://private.example/rpc token=secret") },
			}},
			path:        "/health/ready",
			wantCode:    http.StatusOK,
			wantStatus:  statusDegraded,
			wantChecks:  map[string]string{"alchemy": statusError},
			wantCalls:   1,
			leakStrings: []string{"private.example", "secret"},
		},
		{
			name: "optional deadline error times out",
			checks: []Check{{
				Name:     "ethereum_rpc",
				Required: false,
				Check:    func(context.Context) error { return context.DeadlineExceeded },
			}},
			path:       "/health/ready",
			wantCode:   http.StatusOK,
			wantStatus: statusDegraded,
			wantChecks: map[string]string{"ethereum_rpc": statusTimeout},
			wantCalls:  1,
		},
		{
			name: "required failure is unavailable with optional failure included",
			checks: []Check{
				{
					Name:     "database",
					Required: true,
					Check:    func(context.Context) error { return errors.New("database password=secret") },
				},
				{
					Name:     "turnkey",
					Required: false,
					Check:    func(context.Context) error { panic("credential=secret") },
				},
			},
			path:       "/health/ready",
			wantCode:   http.StatusServiceUnavailable,
			wantStatus: statusUnavailable,
			wantChecks: map[string]string{"database": statusError, "turnkey": statusError},
			wantCalls:  2,
			leakStrings: []string{
				"password=secret",
				"credential=secret",
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			checks := make([]Check, len(test.checks))
			copy(checks, test.checks)
			for index := range checks {
				check := checks[index].Check
				checks[index].Check = func(ctx context.Context) error {
					calls.Add(1)
					return check(ctx)
				}
			}

			handler := newTestHandler(t, checks...)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, test.path, nil))

			require.Equal(t, test.wantCode, response.Code)
			require.Equal(t, test.wantCalls, calls.Load())
			for _, leak := range test.leakStrings {
				require.NotContains(t, response.Body.String(), leak)
			}

			if test.path == "/health/alive" {
				require.JSONEq(t, `{"status":"ok"}`, response.Body.String())
				return
			}

			var body map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
			require.Equal(t, []string{"checks", "status"}, sortedKeys(body))

			var result readyResponse
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &result))
			require.Equal(t, test.wantStatus, result.Status)
			require.Len(t, result.Checks, len(test.wantChecks))
			for name, status := range test.wantChecks {
				checkResult, ok := result.Checks[name]
				require.True(t, ok)
				require.Equal(t, status, checkResult.Status)
				require.GreaterOrEqual(t, checkResult.DurationMS, int64(0))

				var fields map[string]json.RawMessage
				require.NoError(t, json.Unmarshal(body["checks"], &fields))
				var checkFields map[string]json.RawMessage
				require.NoError(t, json.Unmarshal(fields[name], &checkFields))
				require.Equal(t, []string{"duration_ms", "status"}, sortedKeys(checkFields))
			}
		})
	}
}

func TestProvideWiresIndividualAndFlattenedChecks(t *testing.T) {
	var configurators []route.Configurator
	app := fx.New(
		Provide(),
		fx.Provide(fx.Annotate(
			func() Check {
				return Check{Name: "database", Required: true, Check: func(context.Context) error { return nil }}
			},
			fx.ResultTags(`group:"health_checks"`),
		)),
		fx.Provide(fx.Annotate(
			func() []Check {
				return []Check{
					{Name: "alchemy", Check: func(context.Context) error { return nil }},
					{Name: "turnkey", Check: func(context.Context) error { return nil }},
				}
			},
			fx.ResultTags(`group:"health_checks,flatten"`),
		)),
		fx.Invoke(func(in route.ConfiguratorIn) {
			configurators = in.Configurators
		}),
		fx.NopLogger,
	)
	require.NoError(t, app.Err())
	require.Len(t, configurators, 1)

	handler := echo.New()
	for _, configuredRoute := range configurators[0].GetRoutes() {
		handler.Add(configuredRoute.Method, configuredRoute.Path, configuredRoute.Handler, configuredRoute.Middlewares...)
	}

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := server.Client()
	client.Timeout = time.Second

	readyHTTPResponse, err := client.Get(server.URL + "/health/ready")
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, readyHTTPResponse.StatusCode)
	var body readyResponse
	require.NoError(t, json.NewDecoder(readyHTTPResponse.Body).Decode(&body))
	require.NoError(t, readyHTTPResponse.Body.Close())
	require.Equal(t, statusOK, body.Status)
	require.ElementsMatch(t, []string{"database", "alchemy", "turnkey"}, sortedKeys(body.Checks))

	aliveResponse, err := client.Get(server.URL + "/health/alive")
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, aliveResponse.StatusCode)
	var aliveBody struct {
		Status string `json:"status"`
	}
	require.NoError(t, json.NewDecoder(aliveResponse.Body).Decode(&aliveBody))
	require.NoError(t, aliveResponse.Body.Close())
	require.Equal(t, statusOK, aliveBody.Status)

	server.Close()
	requestCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	stoppedRequest, err := http.NewRequestWithContext(
		requestCtx,
		http.MethodGet,
		server.URL+"/health/alive",
		nil,
	)
	require.NoError(t, err)
	stoppedResponse, err := client.Do(stoppedRequest)
	require.Error(t, err)
	require.Nil(t, stoppedResponse)
}

func TestCheckTimeoutAndBoundedIgnoredCancellation(t *testing.T) {
	release := make(chan struct{})
	defer close(release)

	var calls atomic.Int32
	var observations atomic.Int32
	handler := newObservedTestHandler(t, func(_ string, _ bool, status string) {
		if status == statusTimeout {
			observations.Add(1)
		}
	}, Check{
		Name:     "database",
		Required: true,
		Timeout:  30 * time.Millisecond,
		Check: func(context.Context) error {
			calls.Add(1)
			<-release
			return nil
		},
	})

	first := httptest.NewRecorder()
	handler.ServeHTTP(first, httptest.NewRequest(http.MethodGet, "/health/ready", nil))
	require.Equal(t, http.StatusServiceUnavailable, first.Code)
	require.Contains(t, first.Body.String(), `"status":"timeout"`)

	second := httptest.NewRecorder()
	handler.ServeHTTP(second, httptest.NewRequest(http.MethodGet, "/health/ready", nil))
	require.Equal(t, http.StatusServiceUnavailable, second.Code)
	require.Contains(t, second.Body.String(), `"status":"timeout"`)
	require.Equal(t, int32(1), calls.Load())
	require.Equal(t, int32(2), observations.Load())
}

func TestReadinessRequestUsesTotalDeadline(t *testing.T) {
	release := make(chan struct{})
	defer close(release)

	handler := newTestHandler(t, Check{
		Name:     "database",
		Required: true,
		Timeout:  5 * time.Second,
		Check: func(context.Context) error {
			<-release
			return nil
		},
	})

	started := time.Now()
	response := httptest.NewRecorder()
	served := make(chan struct{})
	go func() {
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/health/ready", nil))
		close(served)
	}()
	select {
	case <-served:
	case <-time.After(2 * time.Second):
		t.Fatal("readiness request exceeded its total deadline")
	}
	elapsed := time.Since(started)

	require.Less(t, elapsed, 2*time.Second)
	require.Equal(t, http.StatusServiceUnavailable, response.Code)
	require.Contains(t, response.Body.String(), `"status":"timeout"`)
}

func TestUncachedCheckUsesRequestCancellation(t *testing.T) {
	checkStarted := make(chan struct{})
	checkCanceled := make(chan struct{})
	var observations atomic.Int32
	handler := newObservedTestHandler(t, func(string, bool, string) {
		observations.Add(1)
	}, Check{
		Name: "database", Required: true, Timeout: time.Second,
		Check: func(ctx context.Context) error {
			close(checkStarted)
			<-ctx.Done()
			close(checkCanceled)
			return ctx.Err()
		},
	})

	requestCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request := httptest.NewRequest(http.MethodGet, "/health/ready", nil).WithContext(requestCtx)
	response := httptest.NewRecorder()
	served := make(chan struct{})
	go func() {
		handler.ServeHTTP(response, request)
		close(served)
	}()

	<-checkStarted
	cancel()
	select {
	case <-checkCanceled:
	case <-time.After(time.Second):
		t.Fatal("check did not receive request cancellation")
	}
	select {
	case <-served:
	case <-time.After(time.Second):
		t.Fatal("readiness handler did not return after request cancellation")
	}
	require.Equal(t, http.StatusServiceUnavailable, response.Code)
	require.Contains(t, response.Body.String(), `"status":"timeout"`)
	require.Zero(t, observations.Load())
}

func TestCanceledCheckCannotPublishLateCompletion(t *testing.T) {
	for _, lateErr := range []error{nil, errors.New("sanitized cancellation error")} {
		name := "late success"
		if lateErr != nil {
			name = "late sanitized error"
		}
		t.Run(name, func(t *testing.T) {
			checkStarted := make(chan struct{})
			releaseCheck := make(chan struct{})
			checkFinished := make(chan struct{})
			var observations atomic.Int32
			handler := newObservedTestHandler(t, func(string, bool, string) {
				observations.Add(1)
			}, Check{
				Name: "database", Required: true, Timeout: time.Second,
				Check: func(ctx context.Context) error {
					close(checkStarted)
					<-ctx.Done()
					<-releaseCheck
					close(checkFinished)
					return lateErr
				},
			})

			requestCtx, cancel := context.WithCancel(context.Background())
			response := httptest.NewRecorder()
			served := make(chan struct{})
			go func() {
				handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/health/ready", nil).WithContext(requestCtx))
				close(served)
			}()
			<-checkStarted
			cancel()
			<-served
			require.Equal(t, http.StatusServiceUnavailable, response.Code)
			require.Contains(t, response.Body.String(), `"status":"timeout"`)
			require.Zero(t, observations.Load())

			close(releaseCheck)
			<-checkFinished
			require.Zero(t, observations.Load())
		})
	}
}

func TestCanceledResultCollectionDrainsPublishedFailures(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	resultsCh := make(chan indexedCheckResponse, 1)
	resultsCh <- indexedCheckResponse{
		index:  0,
		result: checkRunResult{response: checkResponse{Status: statusError}},
	}
	results := make([]checkRunResult, 2)

	collectResults(ctx, resultsCh, results)

	require.Equal(t, statusError, results[0].response.Status)
	require.Empty(t, results[1].response.Status)
	require.Empty(t, resultsCh)
}

func TestCacheExpiryAndFailuresAreNotCached(t *testing.T) {
	var calls atomic.Int32
	runner := newRunner(Check{
		Name:     "metadata",
		Timeout:  time.Second,
		CacheTTL: 40 * time.Millisecond,
		Check: func(context.Context) error {
			if calls.Add(1) == 1 {
				return nil
			}
			return errors.New("private metadata error")
		},
	})

	require.Equal(t, statusOK, runner.run(context.Background()).Status)
	require.Equal(t, statusOK, runner.run(context.Background()).Status)
	require.Equal(t, int32(1), calls.Load())

	time.Sleep(60 * time.Millisecond)
	require.Equal(t, statusError, runner.run(context.Background()).Status)
	require.Equal(t, statusError, runner.run(context.Background()).Status)
	require.Equal(t, int32(3), calls.Load())
}

func TestCachedRefreshCoalescesAndCancelsAfterLastWaiter(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	callbackCanceled := make(chan struct{})
	var calls atomic.Int32
	runner := newRunner(Check{
		Name:     "metadata",
		Timeout:  time.Second,
		CacheTTL: time.Second,
		Check: func(ctx context.Context) error {
			calls.Add(1)
			close(started)
			select {
			case <-ctx.Done():
				close(callbackCanceled)
				return ctx.Err()
			case <-release:
				return nil
			}
		},
	})

	firstCtx, cancelFirst := context.WithCancel(context.Background())
	firstResult := make(chan checkResponse, 1)
	go func() { firstResult <- runner.run(firstCtx) }()
	<-started

	secondCtx, cancelSecond := context.WithCancel(context.Background())
	defer cancelSecond()
	secondResult := make(chan checkResponse, 1)
	go func() { secondResult <- runner.run(secondCtx) }()
	waitForWaiters(t, runner, 2)

	cancelFirst()
	require.Equal(t, statusTimeout, (<-firstResult).Status)
	select {
	case <-callbackCanceled:
		t.Fatal("refresh canceled while another waiter remained")
	default:
	}

	close(release)
	require.Equal(t, statusOK, (<-secondResult).Status)
	require.Equal(t, int32(1), calls.Load())
}

func TestCanceledCachedWaiterDoesNotObserveOrCancelRemainingWaiter(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	var canceledObservations atomic.Int32
	config, err := newConfigurator(routeInput{
		Checks: []Check{{
			Name: "metadata", Required: true, CacheTTL: time.Second,
			Check: func(ctx context.Context) error {
				calls.Add(1)
				close(started)
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			},
		}},
		Observer: func(_ string, _ bool, _ string) { canceledObservations.Add(1) },
	})
	require.NoError(t, err)
	handler := echo.New()
	for _, configuredRoute := range config.GetRoutes() {
		handler.Add(configuredRoute.Method, configuredRoute.Path, configuredRoute.Handler, configuredRoute.Middlewares...)
	}

	firstCtx, cancelFirst := context.WithCancel(context.Background())
	firstResponse := httptest.NewRecorder()
	firstDone := make(chan struct{})
	go func() {
		handler.ServeHTTP(firstResponse, httptest.NewRequest(http.MethodGet, "/health/ready", nil).WithContext(firstCtx))
		close(firstDone)
	}()
	<-started
	secondResponse := httptest.NewRecorder()
	secondDone := make(chan struct{})
	go func() {
		handler.ServeHTTP(secondResponse, httptest.NewRequest(http.MethodGet, "/health/ready", nil))
		close(secondDone)
	}()
	waitForWaiters(t, config.checks[0], 2)

	cancelFirst()
	<-firstDone
	require.Zero(t, canceledObservations.Load())
	close(release)
	<-secondDone
	require.Equal(t, int32(1), calls.Load())
	require.Contains(t, secondResponse.Body.String(), `"status":"ok"`)
	require.Equal(t, int32(1), canceledObservations.Load())
}

func TestLastWaiterCancellationCannotCacheLateSuccess(t *testing.T) {
	callbackStarted := make(chan struct{})
	var calls atomic.Int32
	runner := newRunner(Check{
		Name:     "metadata",
		Timeout:  time.Second,
		CacheTTL: time.Second,
		Check: func(ctx context.Context) error {
			if calls.Add(1) == 1 {
				close(callbackStarted)
				<-ctx.Done()
				return nil
			}
			return errors.New("refresh failed")
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan checkResponse, 1)
	go func() { result <- runner.run(ctx) }()
	<-callbackStarted
	cancel()
	require.Equal(t, statusTimeout, (<-result).Status)
	waitForNoFlight(t, runner)

	require.Equal(t, statusError, runner.run(context.Background()).Status)
	require.Equal(t, int32(2), calls.Load())
}

func TestHealthcheckObserverReceivesSanitizedStatuses(t *testing.T) {
	var gotName, gotStatus string
	var gotRequired bool
	config, err := newConfigurator(routeInput{
		Checks: []Check{{
			Name:     "database",
			Required: true,
			Check:    func(context.Context) error { return errors.New("private error") },
		}},
		Observer: func(name string, required bool, status string) {
			gotName, gotRequired, gotStatus = name, required, status
		},
	})
	require.NoError(t, err)

	handler := echo.New()
	for _, configuredRoute := range config.GetRoutes() {
		handler.Add(configuredRoute.Method, configuredRoute.Path, configuredRoute.Handler, configuredRoute.Middlewares...)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/health/ready", nil))

	require.Equal(t, "database", gotName)
	require.True(t, gotRequired)
	require.Equal(t, statusError, gotStatus)
	require.NotContains(t, response.Body.String(), "private error")
}

func TestBlockedObserverDoesNotQueueAdditionalRequests(t *testing.T) {
	observerStarted := make(chan struct{})
	releaseObserver := make(chan struct{})
	var active atomic.Int32
	var maxActive atomic.Int32
	var calls atomic.Int32
	var observerStartedOnce sync.Once
	config, err := newConfigurator(routeInput{
		Checks: []Check{{Name: "database", Required: true, Check: func(context.Context) error {
			calls.Add(1)
			return errors.New("failed")
		}}},
		Observer: func(string, bool, string) {
			current := active.Add(1)
			for previous := maxActive.Load(); current > previous && !maxActive.CompareAndSwap(previous, current); previous = maxActive.Load() {
			}
			observerStartedOnce.Do(func() { close(observerStarted) })
			<-releaseObserver
			active.Add(-1)
		},
	})
	require.NoError(t, err)
	handler := echo.New()
	for _, configuredRoute := range config.GetRoutes() {
		handler.Add(configuredRoute.Method, configuredRoute.Path, configuredRoute.Handler, configuredRoute.Middlewares...)
	}

	firstDone := serveReadyAsync(handler)
	<-observerStarted
	secondDone := serveReadyAsync(handler)
	time.Sleep(20 * time.Millisecond)
	require.Equal(t, int32(2), calls.Load())
	require.Equal(t, int32(1), maxActive.Load())
	close(releaseObserver)
	first, second := <-firstDone, <-secondDone
	require.Equal(t, http.StatusServiceUnavailable, first.Code)
	require.Equal(t, http.StatusServiceUnavailable, second.Code)
	require.Equal(t, int32(1), maxActive.Load())
	require.Equal(t, int32(2), calls.Load())
}

func newTestHandler(t *testing.T, checks ...Check) *echo.Echo {
	return newObservedTestHandler(t, nil, checks...)
}

func newObservedTestHandler(t *testing.T, observer Observer, checks ...Check) *echo.Echo {
	t.Helper()
	config, err := newConfigurator(routeInput{Checks: checks, Observer: observer})
	require.NoError(t, err)

	handler := echo.New()
	for _, configuredRoute := range config.GetRoutes() {
		handler.Add(configuredRoute.Method, configuredRoute.Path, configuredRoute.Handler, configuredRoute.Middlewares...)
	}
	return handler
}

func serveReadyAsync(handler *echo.Echo) <-chan *httptest.ResponseRecorder {
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/health/ready", nil))
		done <- response
	}()
	return done
}

func newRunner(check Check) *checkRunner {
	return &checkRunner{check: check, work: make(chan struct{}, 1)}
}

func (r *checkRunner) run(ctx context.Context) checkResponse {
	return r.runResult(ctx, ctx).response
}

func waitForWaiters(t *testing.T, runner *checkRunner, count int) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		runner.mu.Lock()
		waiters := 0
		if runner.inFlight != nil {
			waiters = runner.inFlight.waiters
		}
		runner.mu.Unlock()
		if waiters == count {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("cache refresh did not reach %d waiters", count)
}

func waitForNoFlight(t *testing.T, runner *checkRunner) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		runner.mu.Lock()
		inFlight := runner.inFlight
		runner.mu.Unlock()
		if inFlight == nil {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("cache refresh remained in flight")
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
