package queue

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/global-torque/go-common/logger/v2"
)

func TestRouteStatesTrackIndependentListenerLifecycle(t *testing.T) {
	t.Setenv("PUBSUB_RECONNECT_WINDOW", time.Minute.String())

	listener := &PubSubListener{
		log: logger.NewComponentLogger(context.Background(), "pubsub-test"),
	}
	if err := listener.AddRoutes([]PubSubRoute{
		{Name: "messages", Topic: "topic-a", Subscription: "subscription-a"},
		{Name: "messages", Topic: "topic-b", Subscription: "subscription-b"},
	}); err != nil {
		t.Fatalf("AddRoutes() error = %v", err)
	}

	states := listener.RouteStates()
	if len(states) != 2 {
		t.Fatalf("RouteStates() returned %d routes, want 2", len(states))
	}
	if states[0] != (RouteState{
		Topic: "topic-a", Subscription: "subscription-a", State: RouteStartup,
	}) {
		t.Errorf("first startup state = %+v", states[0])
	}
	if states[1] != (RouteState{
		Topic: "topic-b", Subscription: "subscription-b", State: RouteStartup,
	}) {
		t.Errorf("second startup state = %+v", states[1])
	}

	states[0].State = RouteStopped
	if got := listener.RouteStates()[0].State; got != RouteStartup {
		t.Fatalf("RouteStates() exposed its backing slice: first state = %q", got)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	connected := make(chan struct{})
	fail := make(chan struct{})
	done := make(chan struct{})
	go func() {
		listener.runListener(ctx, 1, "messages", "subscription-b", func(
			_ context.Context,
			onConnected func(),
		) error {
			onConnected()
			close(connected)
			<-fail
			return errors.New("temporary receive failure")
		})
		close(done)
	}()

	<-connected
	if got := listener.RouteStates()[1].State; got != RouteRunning {
		t.Fatalf("second route state after connection = %q, want %q", got, RouteRunning)
	}

	close(fail)
	waitForRouteState(t, listener, 1, RouteReconnecting)
	if got := listener.RouteStates()[0].State; got != RouteStartup {
		t.Fatalf("first route state changed with second route: %q", got)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("listener did not stop after context cancellation")
	}

	states = listener.RouteStates()
	if states[1].State != RouteStopped {
		t.Errorf("second route state after termination = %q, want %q", states[1].State, RouteStopped)
	}
	if states[0].State != RouteStartup {
		t.Errorf("first route state after second route termination = %q, want %q", states[0].State, RouteStartup)
	}
}

func waitForRouteState(t *testing.T, listener *PubSubListener, routeIndex int, want ListenerState) {
	t.Helper()

	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()

	timer := time.NewTimer(time.Second)
	defer timer.Stop()

	for {
		states := listener.RouteStates()
		if routeIndex < len(states) && states[routeIndex].State == want {
			return
		}

		select {
		case <-timer.C:
			t.Fatalf("route %d did not reach state %q", routeIndex, want)
		case <-ticker.C:
		}
	}
}
