package qtests_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/global-torque/go-common/queue/v3/pclient"
	"github.com/global-torque/go-common/queue/v3/pubsubpush"
	"github.com/global-torque/go-common/queue/v3/qtests"
	"github.com/stretchr/testify/require"
)

func TestNewPushRequest(t *testing.T) {
	t.Parallel()

	const subscription = "projects/test/subscriptions/events"

	attempt := 2
	msg := pclient.Message{
		ID:          "republished-42",
		Data:        []byte(`{"id": 42}`),
		Attributes:  map[string]string{"type": "item.created.v1"},
		OrderingKey: "item:42",
		PublishTime: time.Date(2026, 1, 2, 3, 4, 5, 6789, time.UTC),
		Attempt:     &attempt,
	}

	body, err := json.Marshal(qtests.NewPushRequest(subscription, msg))
	require.NoError(t, err)

	var got pubsubpush.PushRequest
	require.NoError(t, json.Unmarshal(body, &got))
	require.Equal(t, subscription, got.Subscription)
	require.Equal(t, msg.Attempt, got.DeliveryAttempt)
	require.Equal(t, msg.ID, got.Message.MessageID)
	require.Equal(t, msg.Data, got.Message.Data)
	require.Equal(t, msg.Attributes, got.Message.Attributes)
	require.Equal(t, msg.OrderingKey, got.Message.OrderingKey)
	require.Equal(t, msg.PublishTime, got.Message.PublishTime)

	msg.Attempt = nil
	body, err = json.Marshal(qtests.NewPushRequest(subscription, msg))
	require.NoError(t, err)
	require.NotContains(t, string(body), `"deliveryAttempt"`)
}
