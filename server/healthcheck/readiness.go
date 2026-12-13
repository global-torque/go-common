package healthcheck

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/global-torque/go-common/server/v3/route"
	"github.com/labstack/echo/v5"
	"go.uber.org/fx"
)

const requestTimeout = 1500 * time.Millisecond

const (
	statusOK          = "ok"
	statusError       = "error"
	statusTimeout     = "timeout"
	statusDegraded    = "degraded"
	statusUnavailable = "unavailable"
)

var errCheckPanicked = errors.New("health check panicked")

// Check describes one dependency check used by the readiness endpoint.
type Check struct {
	Name     string
	Required bool
	Timeout  time.Duration
	CacheTTL time.Duration
	Check    func(context.Context) error
}

// Observer receives each dependency's sanitized readiness status.
type Observer func(name string, required bool, status string)

type routeInput struct {
	fx.In

	Checks   []Check  `group:"health_checks"`
	Observer Observer `optional:"true"`
}

type configurator struct {
	checks       []*checkRunner
	observer     Observer
	observerWork chan struct{}
}

type checkResponse struct {
	Status     string `json:"status"`
	DurationMS int64  `json:"duration_ms"`
}

type readyResponse struct {
	Status string                   `json:"status"`
	Checks map[string]checkResponse `json:"checks"`
}

type checkRunner struct {
	check Check
	work  chan struct{}

	mu         sync.Mutex
	cacheUntil time.Time
	inFlight   *cacheCall
}

type cacheCall struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	result  checkRunResult
}

type checkRunResult struct {
	response       checkResponse
	callerCanceled bool
}

type indexedCheckResponse struct {
	index  int
	result checkRunResult
}

type readinessObservation struct {
	name     string
	required bool
	status   string
}

// Provide opts consumers into the liveness and readiness routes.
//
// Provide checks to the "health_checks" Fx value group. Register individual
// checks in that group or flatten a []Check value into it.
func Provide() fx.Option { //nolint:ireturn // Fx composes modules through its Option interface.
	return fx.Module("healthcheck",
		fx.Provide(fx.Annotate(
			newConfigurator,
			fx.As(new(route.Configurator)),
			fx.ResultTags(`group:"route_configurator"`),
		)),
	)
}

func newConfigurator(in routeInput) (*configurator, error) {
	seen := make(map[string]struct{}, len(in.Checks))
	checks := make([]*checkRunner, 0, len(in.Checks))
	for _, check := range in.Checks {
		if check.Name == "" {
			return nil, errors.New("health check names must not be empty")
		}
		if _, ok := seen[check.Name]; ok {
			return nil, errors.New("health check names must be unique")
		}
		seen[check.Name] = struct{}{}
		checks = append(checks, &checkRunner{
			check: check,
			work:  make(chan struct{}, 1),
		})
	}

	return &configurator{
		checks:       checks,
		observer:     in.Observer,
		observerWork: make(chan struct{}, 1),
	}, nil
}

func (c *configurator) GetRoutes() []route.Route {
	return []route.Route{
		{Method: http.MethodGet, Path: "/health/alive", Handler: alive},
		{Method: http.MethodGet, Path: "/health/ready", Handler: c.ready},
	}
}

func alive(c *echo.Context) error {
	return c.JSON(http.StatusOK, struct {
		Status string `json:"status"`
	}{Status: statusOK})
}

func (c *configurator) ready(ctx *echo.Context) error {
	startedAt := time.Now()
	budgetEnds := startedAt.Add(requestTimeout)
	callerCtx := ctx.Request().Context()
	requestCtx, cancel := context.WithTimeout(callerCtx, requestTimeout)
	defer cancel()

	results := make([]checkRunResult, len(c.checks))
	started := make([]time.Time, len(c.checks))
	resultsCh := make(chan indexedCheckResponse, len(c.checks))

	for index, check := range c.checks {
		started[index] = time.Now()
		go func(index int, check *checkRunner) {
			resultsCh <- indexedCheckResponse{
				index:  index,
				result: check.runResult(requestCtx, callerCtx),
			}
		}(index, check)
	}

	collectResults(requestCtx, resultsCh, results)

	response := readyResponse{
		Status: statusOK,
		Checks: make(map[string]checkResponse, len(c.checks)),
	}
	observations := make([]readinessObservation, 0, len(c.checks))
	for index, check := range c.checks {
		runResult := results[index]
		result := runResult.response
		if result.Status == "" {
			result = checkResponse{
				Status:     statusTimeout,
				DurationMS: time.Since(started[index]).Milliseconds(),
			}
			runResult.callerCanceled = callerCanceled(callerCtx)
		}
		response.Checks[check.check.Name] = result
		if c.observer != nil && !runResult.callerCanceled {
			observations = append(observations, readinessObservation{
				name: check.check.Name, required: check.check.Required, status: result.Status,
			})
		}

		if result.Status == statusError || result.Status == statusTimeout {
			if check.check.Required {
				response.Status = statusUnavailable
			} else if response.Status == statusOK {
				response.Status = statusDegraded
			}
		}
	}
	c.observeWithinBudget(observations, budgetEnds)

	statusCode := http.StatusOK
	if response.Status == statusUnavailable {
		statusCode = http.StatusServiceUnavailable
	}
	return ctx.JSON(statusCode, response)
}

func collectResults(ctx context.Context, resultsCh <-chan indexedCheckResponse, results []checkRunResult) {
	received := 0
	for received < len(results) {
		select {
		case result := <-resultsCh:
			results[result.index] = result.result
			received++
		case <-ctx.Done():
		drain:
			for {
				select {
				case result := <-resultsCh:
					results[result.index] = result.result
				default:
					break drain
				}
			}
			return
		}
	}
}

func (c *configurator) observeWithinBudget(observations []readinessObservation, budgetEnds time.Time) {
	if c.observer == nil || len(observations) == 0 || !time.Now().Before(budgetEnds) {
		return
	}
	select {
	case c.observerWork <- struct{}{}:
	default:
		return
	}

	done := make(chan struct{})
	go func(observer Observer, batch []readinessObservation) {
		defer func() {
			_ = recover()
			<-c.observerWork
			close(done)
		}()
		for _, observation := range batch {
			if !time.Now().Before(budgetEnds) {
				return
			}
			observe(observer, observation.name, observation.required, observation.status)
		}
	}(c.observer, append([]readinessObservation(nil), observations...))

	timer := time.NewTimer(time.Until(budgetEnds))
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}

func (r *checkRunner) runResult(ctx, callerCtx context.Context) checkRunResult {
	if r.check.CacheTTL > 0 {
		return r.runCached(ctx, callerCtx)
	}

	return r.runCheck(ctx, callerCtx)
}

func (r *checkRunner) runCheck(ctx, callerCtx context.Context) checkRunResult {
	started := time.Now()
	checkCtx, cancel := context.WithTimeout(ctx, r.timeout())
	defer cancel()

	select {
	case r.work <- struct{}{}:
	case <-checkCtx.Done():
		return checkRunResult{response: timeoutResult(started), callerCanceled: callerCanceled(callerCtx)}
	}

	done := make(chan checkRunResult, 1)
	go func() {
		defer func() { <-r.work }()
		err := invokeCheck(checkCtx, r.check.Check)
		if checkCtx.Err() != nil {
			done <- checkRunResult{
				response:       timeoutResult(started),
				callerCanceled: callerCanceled(callerCtx),
			}
			return
		}
		done <- checkRunResult{response: resultForError(err, started)}
	}()

	select {
	case result := <-done:
		return result
	case <-checkCtx.Done():
		return checkRunResult{response: timeoutResult(started), callerCanceled: callerCanceled(callerCtx)}
	}
}

func (r *checkRunner) runCached(ctx, callerCtx context.Context) checkRunResult {
	started := time.Now()

	r.mu.Lock()
	if time.Now().Before(r.cacheUntil) {
		r.mu.Unlock()
		return checkRunResult{response: checkResponse{Status: statusOK}}
	}
	r.cacheUntil = time.Time{}

	call := r.inFlight
	if call == nil {
		checkCtx, cancel := context.WithTimeout(context.Background(), r.timeout())
		call = &cacheCall{
			done:    make(chan struct{}),
			cancel:  cancel,
			waiters: 1,
		}
		r.inFlight = call
		r.mu.Unlock()
		go r.refresh(call, checkCtx)
	} else {
		call.waiters++
		r.mu.Unlock()
	}

	select {
	case <-call.done:
		if callerCanceled(callerCtx) {
			r.releaseWaiter(call)
			return checkRunResult{response: timeoutResult(started), callerCanceled: true}
		}
		return call.result
	case <-ctx.Done():
		r.releaseWaiter(call)
		return checkRunResult{response: timeoutResult(started), callerCanceled: callerCanceled(callerCtx)}
	}
}

func (r *checkRunner) refresh(call *cacheCall, ctx context.Context) {
	result := r.runCheck(ctx, nil)

	r.mu.Lock()
	if r.inFlight == call {
		if result.response.Status == statusOK && ctx.Err() == nil && call.waiters > 0 {
			r.cacheUntil = time.Now().Add(r.check.CacheTTL)
		}
		r.inFlight = nil
	}
	call.result = result
	close(call.done)
	r.mu.Unlock()
	call.cancel()
}

func (r *checkRunner) releaseWaiter(call *cacheCall) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.inFlight != call {
		return
	}

	call.waiters--
	if call.waiters == 0 {
		r.inFlight = nil
		call.cancel()
	}
}

func callerCanceled(ctx context.Context) bool {
	return ctx != nil && ctx.Err() != nil
}

func (r *checkRunner) timeout() time.Duration {
	if r.check.Timeout > 0 {
		return r.check.Timeout
	}
	return requestTimeout
}

func invokeCheck(ctx context.Context, check func(context.Context) error) (err error) {
	defer func() {
		if recover() != nil {
			err = errCheckPanicked
		}
	}()

	if check == nil {
		return errors.New("health check is not configured")
	}
	return check(ctx)
}

func resultForError(err error, started time.Time) checkResponse {
	status := statusOK
	if errors.Is(err, context.DeadlineExceeded) {
		status = statusTimeout
	} else if err != nil {
		status = statusError
	}
	return checkResponse{Status: status, DurationMS: time.Since(started).Milliseconds()}
}

func timeoutResult(started time.Time) checkResponse {
	return checkResponse{Status: statusTimeout, DurationMS: time.Since(started).Milliseconds()}
}

func observe(observer Observer, name string, required bool, status string) {
	defer func() {
		_ = recover()
	}()
	observer(name, required, status)
}
