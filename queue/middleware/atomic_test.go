package middleware_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/global-torque/go-common/queue/v3/middleware"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

type probeTx struct {
	pgx.Tx
	commits, rollbacks     int
	commitErr, rollbackErr error
	cleanupErr             error
	cleanupRemaining       time.Duration
}

func (tx *probeTx) Commit(context.Context) error {
	tx.commits++
	return tx.commitErr
}

func (tx *probeTx) Rollback(ctx context.Context) error {
	tx.rollbacks++
	tx.cleanupErr = ctx.Err()
	if deadline, ok := ctx.Deadline(); ok {
		tx.cleanupRemaining = time.Until(deadline)
	}
	return tx.rollbackErr
}

type probeStarter struct {
	tx      *probeTx
	err     error
	begins  int
	options pgx.TxOptions
}

func (s *probeStarter) BeginScope(ctx context.Context, opts pgx.TxOptions) (context.Context, pgx.Tx, error) {
	s.begins++
	s.options = opts
	return ctx, s.tx, s.err
}

func TestAtomicSetupAndLifecycle(t *testing.T) {
	var missing *probeStarter
	_, err := middleware.NewAtomic(nil)
	require.Error(t, err)
	_, err = middleware.NewAtomic(missing)
	require.Error(t, err)

	beginErr := errors.New("begin")
	starter := &probeStarter{err: beginErr}
	atomic, err := middleware.NewAtomic(starter)
	require.NoError(t, err)
	calls := 0
	err = atomic(func(context.Context) error { calls++; return nil })(context.Background())
	require.ErrorIs(t, err, beginErr)
	require.Zero(t, calls)
	require.Equal(t, 1, starter.begins)
	require.Equal(t, pgx.TxOptions{}, starter.options)

	tx := &probeTx{}
	starter = &probeStarter{tx: tx}
	atomic, err = middleware.NewAtomic(starter)
	require.NoError(t, err)
	require.NoError(t, atomic(func(context.Context) error { calls++; return nil })(context.Background()))
	require.Equal(t, 1, calls)
	require.Equal(t, 1, starter.begins)
	require.Equal(t, 1, tx.commits)
	require.Zero(t, tx.rollbacks)

	// Run must invoke the callable value, rather than a separate implementation.
	called := 0
	custom := middleware.Atomic(func(fn func(context.Context) error) func(context.Context) error {
		return func(ctx context.Context) error { called++; return fn(ctx) }
	})
	require.NoError(t, custom.Run(context.Background(), func(context.Context) error { return nil }))
	require.Equal(t, 1, called)
}

func TestAtomicFailureLifecycle(t *testing.T) {
	for _, stage := range []string{"work serialization", "commit serialization", "uncertain commit", "cleanup", "panic"} {
		t.Run(stage, func(t *testing.T) {
			tx := &probeTx{}
			starter := &probeStarter{tx: tx}
			atomic, err := middleware.NewAtomic(starter)
			require.NoError(t, err)
			workErr := errors.New("work failed")
			rollbackErr := errors.New("rollback failed")
			commitErr := errors.New("commit response lost")
			serialization := &pgconn.PgError{Code: "40001", Message: "serialization"}
			if stage == "commit serialization" {
				tx.commitErr = serialization
			}
			if stage == "uncertain commit" {
				tx.commitErr = commitErr
			}
			if stage == "cleanup" {
				tx.rollbackErr = rollbackErr
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			calls := 0
			handler := atomic(func(context.Context) error {
				calls++
				switch stage {
				case "work serialization":
					return serialization
				case "cleanup":
					cancel()
					return workErr
				case "panic":
					panic(workErr)
				}
				return nil
			})
			if stage == "panic" {
				require.PanicsWithValue(t, workErr, func() { _ = handler(ctx) })
			} else {
				err = handler(ctx)
				switch stage {
				case "work serialization", "commit serialization":
					var got *pgconn.PgError
					require.ErrorAs(t, err, &got)
					require.Same(t, serialization, got)
				case "uncertain commit":
					require.ErrorIs(t, err, commitErr)
				case "cleanup":
					require.ErrorIs(t, err, workErr)
					require.ErrorIs(t, err, context.Canceled)
					require.ErrorIs(t, err, rollbackErr)
				}
			}
			require.Equal(t, 1, starter.begins)
			require.Equal(t, 1, calls)
			if stage == "commit serialization" || stage == "uncertain commit" {
				require.Equal(t, 1, tx.commits)
				require.Zero(t, tx.rollbacks)
			} else {
				require.Zero(t, tx.commits)
				require.Equal(t, 1, tx.rollbacks)
				require.NoError(t, tx.cleanupErr)
				require.Positive(t, tx.cleanupRemaining)
				require.LessOrEqual(t, tx.cleanupRemaining, 5*time.Second)
			}
		})
	}
}
