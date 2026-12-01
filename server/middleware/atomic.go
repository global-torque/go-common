package middleware

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"time"

	"github.com/global-torque/go-common/logger/v2"
	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v5"
	echomiddleware "github.com/labstack/echo/v5/middleware"
	"github.com/rs/zerolog"
)

// TransactionStarter begins a transaction and exposes it through the returned context.
type TransactionStarter interface {
	BeginScope(ctx context.Context, options pgx.TxOptions) (context.Context, pgx.Tx, error)
}

const (
	defaultAtomicMaxResponseBytes = 1 << 20
	defaultAtomicRollbackTimeout  = 5 * time.Second
)

var (
	errAtomicConfig   = errors.New("atomic: invalid configuration")
	errAtomicScope    = errors.New("atomic: response committed or scope already exists")
	errAtomicResponse = errors.New("atomic: unsupported response")
)

// AtomicConfig controls which requests run in a database transaction.
// Zero response and cleanup limits select the documented defaults.
type AtomicConfig struct {
	Methods          []string
	Skipper          echomiddleware.Skipper
	TxOptions        pgx.TxOptions
	MaxResponseBytes int64
	RollbackTimeout  time.Duration
}

type atomicScopeKey struct{}

// NewAtomic buffers participating responses until their database transaction completes.
// Install recovery outside this middleware. Handlers must retain the request context,
// return failures, and finish all database work before returning.
func NewAtomic(database TransactionStarter, config AtomicConfig) (echo.MiddlewareFunc, error) {
	// An interface containing a nil pointer is also a missing database.
	if database == nil || nilStarter(database) {
		return nil, fmt.Errorf("%w: database is required", errAtomicConfig)
	}

	if config.MaxResponseBytes < 0 || config.RollbackTimeout < 0 {
		return nil, fmt.Errorf("%w: response and rollback limits must not be negative", errAtomicConfig)
	}

	if config.MaxResponseBytes == 0 {
		config.MaxResponseBytes = defaultAtomicMaxResponseBytes
	}

	if config.RollbackTimeout == 0 {
		config.RollbackTimeout = defaultAtomicRollbackTimeout
	}

	if len(config.Methods) == 0 {
		config.Methods = []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}
	}

	methods := make(map[string]bool, len(config.Methods))
	for _, method := range config.Methods {
		methods[method] = true
	}

	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			if !methods[c.Request().Method] || (config.Skipper != nil && config.Skipper(c)) {
				return next(c)
			}

			return runAtomic(c, next, database, config)
		}
	}, nil
}

func nilStarter(database TransactionStarter) bool {
	value := reflect.ValueOf(database)
	switch value.Kind() { //nolint:exhaustive // Only nil-capable kinds need inspection.
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

func runAtomic(c *echo.Context, next echo.HandlerFunc, database TransactionStarter, config AtomicConfig) error {
	request := c.Request()
	replayWriter := c.Response()

	replayResponse, unwrapErr := echo.UnwrapResponse(replayWriter)
	if unwrapErr != nil {
		return atomicFailure(c, fmt.Errorf("atomic unwrap response: %w", unwrapErr))
	}

	if replayResponse.Committed || request.Context().Value(atomicScopeKey{}) != nil {
		return atomicFailure(c, errAtomicScope)
	}

	ctx, tx, err := database.BeginScope(request.Context(), config.TxOptions)
	if err != nil {
		return atomicFailure(c, fmt.Errorf("atomic begin: %w", err))
	}

	buffer := newAtomicBuffer(replayWriter.Header(), config.MaxResponseBytes)
	stagedResponse := echo.NewResponse(buffer, c.Logger())
	stagingWriter := &atomicStagingWriter{response: stagedResponse, buffer: buffer}
	c.SetResponse(stagingWriter)

	c.SetRequest(request.WithContext(context.WithValue(ctx, atomicScopeKey{}, true)))

	finished := false

	defer func() {
		c.SetResponse(replayWriter)
		c.SetRequest(request)

		if !finished {
			cleanupErr := atomicRollback(request.Context(), tx, config.RollbackTimeout)
			if cleanupErr != nil {
				atomicLog(c, cleanupErr, "atomic panic cleanup failed")
			}
		}
	}()

	handlerErr := next(c)
	if c.Response() != stagingWriter {
		_ = buffer.fail(fmt.Errorf("%w: response writer replaced", errAtomicResponse))
	}

	if handlerErr == nil && !stagedResponse.Committed && buffer.err == nil {
		stagedResponse.WriteHeader(http.StatusOK)
	}

	validationErr := buffer.validate()
	cancelErr := ctx.Err()

	rollback := handlerErr != nil || validationErr != nil || cancelErr != nil || buffer.status >= http.StatusBadRequest
	if rollback {
		err = atomicRollback(request.Context(), tx, config.RollbackTimeout)
		finished = true

		if err != nil {
			return atomicFailure(c, fmt.Errorf("atomic rollback: %w", err))
		}

		if validationErr != nil || cancelErr != nil {
			return atomicFailure(c, errors.Join(validationErr, cancelErr))
		}

		if handlerErr != nil {
			return handlerErr
		}
	} else {
		err = tx.Commit(ctx)
		finished = true

		if err != nil {
			cleanupErr := atomicRollback(request.Context(), tx, config.RollbackTimeout)
			return atomicFailure(c, errors.Join(fmt.Errorf("atomic commit: %w", err), cleanupErr))
		}
	}

	// Restore and replay once through the complete outer response chain. Inner
	// hooks observed staged writes; outer hooks observe this coalesced delivery.
	c.SetResponse(replayWriter)
	c.SetRequest(request)
	copyAtomicHeaders(replayWriter.Header(), buffer.snapshot)
	replayWriter.WriteHeader(buffer.status)

	var deliveryErr error

	if buffer.body.Len() > 0 {
		var n int

		n, deliveryErr = replayWriter.Write(buffer.body.Bytes())
		if deliveryErr == nil && n != buffer.body.Len() {
			deliveryErr = io.ErrShortWrite
		}
	}

	if deliveryErr != nil {
		atomicLog(c, deliveryErr, "atomic response delivery after transaction completion failed")
	}

	return nil
}

func atomicRollback(ctx context.Context, tx pgx.Tx, timeout time.Duration) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()

	err := tx.Rollback(cleanup)
	if errors.Is(err, pgx.ErrTxClosed) {
		return nil
	}

	return err
}

func atomicFailure(c *echo.Context, err error) error {
	atomicLog(c, err, "atomic request failed")
	return echo.NewHTTPError(http.StatusInternalServerError, http.StatusText(http.StatusInternalServerError))
}

func atomicLog(c *echo.Context, err error, message string) {
	log := zerolog.Ctx(c.Request().Context())
	if log.GetLevel() == zerolog.Disabled {
		fallback := logger.NewComponentLogger(c.Request().Context(), "atomic")
		log = &fallback.Logger
	}

	log.Error().Err(err).Str("component", "atomic").Msg(message)
}
