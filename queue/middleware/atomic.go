// Package middleware provides opt-in wrappers for queue handlers.
package middleware

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/jackc/pgx/v5"
)

// TransactionStarter begins a transaction bound to the returned context.
type TransactionStarter interface {
	BeginScope(context.Context, pgx.TxOptions) (context.Context, pgx.Tx, error)
}

// Atomic wraps a callback in a transaction.
type Atomic func(func(context.Context) error) func(context.Context) error

// Run invokes fn through the Atomic wrapper.
func (atomic Atomic) Run(ctx context.Context, fn func(context.Context) error) error {
	return atomic(fn)(ctx)
}

// NewAtomic creates an opt-in transaction wrapper for sequential database work.
func NewAtomic(database TransactionStarter) (Atomic, error) {
	if database == nil {
		return nil, errors.New("atomic: database is required")
	}
	value := reflect.ValueOf(database)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		if value.IsNil() {
			return nil, errors.New("atomic: database is required")
		}
	}

	return func(fn func(context.Context) error) func(context.Context) error {
		return func(ctx context.Context) (result error) {
			scoped, tx, err := database.BeginScope(ctx, pgx.TxOptions{})
			if err != nil {
				return fmt.Errorf("atomic begin: %w", err)
			}

			commitAttempted := false
			defer func() {
				if commitAttempted {
					return
				}
				cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				defer cancel()
				if err := tx.Rollback(cleanup); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
					result = errors.Join(result, fmt.Errorf("atomic rollback: %w", err))
				}
			}()

			workErr := fn(scoped)
			if err := errors.Join(workErr, ctx.Err()); err != nil {
				return err
			}

			commitAttempted = true
			if err := tx.Commit(scoped); err != nil {
				return errors.Join(fmt.Errorf("atomic commit: %w", err), ctx.Err())
			}
			return nil
		}
	}, nil
}
