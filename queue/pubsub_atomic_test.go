package queue

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/global-torque/go-common/db/v2"
	"github.com/global-torque/go-common/logger/v2"
	"github.com/global-torque/go-common/queue/v3/middleware"
	"github.com/global-torque/go-common/queue/v3/pclient"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

type atomicTestDeduper struct {
	claimService, claimTopic, claimID string
	claimAttempt                      int
	failedService, failedID, lastErr  string
	processed                         bool
}

func (d *atomicTestDeduper) Claim(_ context.Context, service, topic, id string, attempt int) (bool, error) {
	d.claimService, d.claimTopic, d.claimID, d.claimAttempt = service, topic, id, attempt
	return true, nil
}

func (d *atomicTestDeduper) MarkProcessed(_ context.Context, _, _ string) error {
	d.processed = true
	return nil
}

func (d *atomicTestDeduper) MarkFailed(_ context.Context, service, id, lastErr string) error {
	d.failedService, d.failedID, d.lastErr = service, id, lastErr
	return nil
}

func TestDedupWebhookAtomicCallbackFailure(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("ATOMIC_TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("ATOMIC_TEST_DATABASE_URL is required for PostgreSQL integration tests")
	}
	requirePubsubIntegration(t)

	ctx := t.Context()
	pool, err := pgxpool.New(ctx, url)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, pool.Ping(ctx))

	table := pgx.Identifier{"atomic_webhook_" + strings.ReplaceAll(uuid.NewString(), "-", "")}.Sanitize()
	_, err = pool.Exec(ctx, "CREATE TABLE "+table+" (id text PRIMARY KEY)")
	require.NoError(t, err)
	t.Cleanup(func() {
		_, cleanupErr := pool.Exec(context.Background(), "DROP TABLE "+table)
		require.NoError(t, cleanupErr)
	})

	database := db.NewDB(pool, logger.NewComponentLogger(ctx, "atomic-webhook-test"))
	atomic, err := middleware.NewAtomic(database)
	require.NoError(t, err)

	observer, err := pool.Acquire(ctx)
	require.NoError(t, err)
	t.Cleanup(observer.Release)

	deduper := &atomicTestDeduper{}
	listener, err := NewWithDeduper(nil, "service-a", deduper)
	require.NoError(t, err)
	t.Cleanup(listener.Close)

	attempt := 2
	callbackErr := errors.New("callback failed")
	callback := listener.dedupWebhooks("topic-a", func(ctx context.Context, msg pclient.Webhook) error {
		return atomic(func(scoped context.Context) error {
			_, insertErr := database.Exec(scoped, "INSERT INTO "+table+" (id) VALUES ($1)", msg.ID)
			if insertErr != nil {
				return insertErr
			}
			return callbackErr
		})(ctx)
	})

	err = callback(ctx, pclient.Webhook{ID: "message-a", Attempt: &attempt})
	require.ErrorIs(t, err, callbackErr)
	require.Equal(t, "service-a", deduper.claimService)
	require.Equal(t, "topic-a", deduper.claimTopic)
	require.Equal(t, "message-a", deduper.claimID)
	require.Equal(t, attempt, deduper.claimAttempt)
	require.Equal(t, "service-a", deduper.failedService)
	require.Equal(t, "message-a", deduper.failedID)
	require.Equal(t, callbackErr.Error(), deduper.lastErr)
	require.False(t, deduper.processed)

	var count int
	require.NoError(t, observer.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&count))
	require.Zero(t, count)
}
