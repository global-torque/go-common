package middleware_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/global-torque/go-common/db/v2"
	"github.com/global-torque/go-common/queue/v3/middleware"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

type deliveryKey struct{}

func atomicDatabase(t *testing.T) (*db.DB, *pgxpool.Conn, context.Context, string) {
	t.Helper()
	url := os.Getenv("ATOMIC_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("ATOMIC_TEST_DATABASE_URL is required for PostgreSQL atomic tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	config, err := pgxpool.ParseConfig(url)
	require.NoError(t, err)
	config.MaxConns = 3
	pool, err := pgxpool.NewWithConfig(ctx, config)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, pool.Ping(ctx))
	table := pgx.Identifier{"atomic_" + strings.ReplaceAll(uuid.NewString(), "-", "")}.Sanitize()
	_, err = pool.Exec(ctx, "CREATE TABLE "+table+" (id integer UNIQUE DEFERRABLE INITIALLY DEFERRED)")
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := pool.Exec(context.Background(), "DROP TABLE "+table)
		require.NoError(t, err)
	})
	observer, err := pool.Acquire(ctx)
	require.NoError(t, err)
	t.Cleanup(observer.Release)
	return &db.DB{Pool: pool}, observer, ctx, table
}

func countRows(t *testing.T, observer *pgxpool.Conn, ctx context.Context, table string) int {
	t.Helper()
	var count int
	require.NoError(t, observer.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&count))
	return count
}

func TestAtomicPostgres(t *testing.T) {
	for _, outcome := range []string{"commit", "callback error", "canceled", "panic", "deferred constraint", "work serialization", "commit serialization"} {
		t.Run(outcome, func(t *testing.T) {
			database, observer, base, table := atomicDatabase(t)
			if outcome == "commit serialization" {
				function := pgx.Identifier{strings.Trim(table, `"`) + "_raise"}.Sanitize()
				_, err := database.Exec(base, "CREATE FUNCTION "+function+`() RETURNS trigger LANGUAGE plpgsql AS $$
					BEGIN RAISE EXCEPTION 'serialization' USING ERRCODE = '40001'; END $$`)
				require.NoError(t, err)
				t.Cleanup(func() {
					_, err := database.Exec(context.Background(), "DROP FUNCTION "+function)
					require.NoError(t, err)
				})
				_, err = database.Exec(base, "CREATE CONSTRAINT TRIGGER serialization_failure AFTER INSERT ON "+table+
					" DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION "+function+"()")
				require.NoError(t, err)
				t.Cleanup(func() {
					_, err := database.Exec(context.Background(), "DROP TRIGGER serialization_failure ON "+table)
					require.NoError(t, err)
				})
			}
			ctx, cancel := context.WithCancel(context.WithValue(base, deliveryKey{}, "message-1"))
			defer cancel()
			atomic, err := middleware.NewAtomic(database)
			require.NoError(t, err)
			workErr := errors.New("callback failure")
			var workPgErr *pgconn.PgError
			calls := 0
			handler := atomic(func(scoped context.Context) error {
				calls++
				require.Equal(t, "message-1", scoped.Value(deliveryKey{}))
				deadline, ok := ctx.Deadline()
				actual, actualOK := scoped.Deadline()
				require.True(t, ok)
				require.True(t, actualOK)
				require.Equal(t, deadline, actual)
				_, err := database.Exec(scoped, "INSERT INTO "+table+" VALUES (1)")
				require.NoError(t, err)
				savepoint, err := database.Begin(scoped)
				require.NoError(t, err)
				_, err = savepoint.Exec(scoped, "INSERT INTO "+table+" VALUES (2)")
				require.NoError(t, err)
				require.NoError(t, savepoint.Commit(scoped))
				require.Zero(t, countRows(t, observer, base, table))
				switch outcome {
				case "callback error":
					return workErr
				case "canceled":
					cancel()
				case "panic":
					panic(workErr)
				case "deferred constraint":
					_, err = database.Exec(scoped, "INSERT INTO "+table+" VALUES (1)")
					require.NoError(t, err)
				case "work serialization":
					_, err = database.Exec(scoped, `DO $$ BEGIN RAISE EXCEPTION 'serialization' USING ERRCODE = '40001'; END $$`)
					require.ErrorAs(t, err, &workPgErr)
					return err
				}
				return nil
			})
			if outcome == "panic" {
				require.PanicsWithValue(t, workErr, func() { _ = handler(ctx) })
			} else {
				err = handler(ctx)
				switch outcome {
				case "commit":
					require.NoError(t, err)
				case "callback error":
					require.ErrorIs(t, err, workErr)
				case "canceled":
					require.ErrorIs(t, err, context.Canceled)
				case "deferred constraint":
					var pgErr *pgconn.PgError
					require.ErrorAs(t, err, &pgErr)
					require.Equal(t, "23505", pgErr.Code)
				case "work serialization", "commit serialization":
					var pgErr *pgconn.PgError
					require.ErrorAs(t, err, &pgErr)
					require.Equal(t, "40001", pgErr.Code)
					if outcome == "work serialization" {
						require.Same(t, workPgErr, pgErr)
					}
				}
			}
			require.Equal(t, 1, calls)
			if outcome == "commit" {
				require.Equal(t, 2, countRows(t, observer, base, table))
			} else {
				require.Zero(t, countRows(t, observer, base, table))
			}
		})
	}
}

func TestAtomicIndependentRunsAndExistingScope(t *testing.T) {
	for _, failSecond := range []bool{false, true} {
		t.Run(fmt.Sprintf("failSecond=%t", failSecond), func(t *testing.T) {
			database, observer, ctx, table := atomicDatabase(t)
			atomic, err := middleware.NewAtomic(database)
			require.NoError(t, err)
			write := func(id int) func(context.Context) error {
				return func(scoped context.Context) error {
					_, err := database.Exec(scoped, "INSERT INTO "+table+" VALUES ($1)", id)
					return err
				}
			}
			require.NoError(t, atomic.Run(ctx, write(1)))
			require.Equal(t, 1, countRows(t, observer, ctx, table))
			workErr := errors.New("second scope failed")
			err = atomic.Run(ctx, func(scoped context.Context) error {
				require.Equal(t, 1, countRows(t, observer, ctx, table))
				require.NoError(t, write(2)(scoped))
				if failSecond {
					return workErr
				}
				return nil
			})
			if failSecond {
				require.ErrorIs(t, err, workErr)
				require.Equal(t, 1, countRows(t, observer, ctx, table))
			} else {
				require.NoError(t, err)
				require.Equal(t, 2, countRows(t, observer, ctx, table))
			}
			scoped, tx, err := database.BeginScope(ctx, pgx.TxOptions{})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, tx.Rollback(context.Background())) })
			called := false
			err = atomic.Run(scoped, func(context.Context) error { called = true; return nil })
			require.ErrorIs(t, err, db.ErrScopeExists)
			require.False(t, called)
		})
	}
}
