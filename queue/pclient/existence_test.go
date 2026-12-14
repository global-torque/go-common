package pclient

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	gpubsub "cloud.google.com/go/pubsub/v2"
	"cloud.google.com/go/pubsub/v2/apiv1/pubsubpb"
	"google.golang.org/api/option"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

type metadataRPCServer struct {
	pubsubpb.UnimplementedPublisherServer
	pubsubpb.UnimplementedSubscriberServer

	failRPC   string
	failures  int32
	topicRPCs atomic.Int32
	subRPCs   atomic.Int32
}

func (s *metadataRPCServer) GetTopic(
	context.Context,
	*pubsubpb.GetTopicRequest,
) (*pubsubpb.Topic, error) {
	if s.topicRPCs.Add(1) <= s.failures && s.failRPC == "GetTopic" {
		return nil, status.Error(codes.Unavailable, "temporary metadata failure")
	}

	return nil, status.Error(codes.NotFound, "topic not found")
}

func (s *metadataRPCServer) GetSubscription(
	context.Context,
	*pubsubpb.GetSubscriptionRequest,
) (*pubsubpb.Subscription, error) {
	if s.subRPCs.Add(1) <= s.failures && s.failRPC == "GetSubscription" {
		return nil, status.Error(codes.Unavailable, "temporary metadata failure")
	}

	return nil, status.Error(codes.NotFound, "subscription not found")
}

func TestMetadataExistenceLookupsDisableRetriesWithoutChangingExistingCalls(t *testing.T) {
	tests := []struct {
		name        string
		rpc         string
		noRetryCall func(context.Context, *Client) (bool, error)
		legacyCall  func(context.Context, *Client) (bool, error)
		callCount   func(*metadataRPCServer) int32
	}{
		{
			name: "topic",
			rpc:  "GetTopic",
			noRetryCall: func(ctx context.Context, client *Client) (bool, error) {
				return client.TopicExistNoRetry(ctx, "health-topic")
			},
			legacyCall: func(ctx context.Context, client *Client) (bool, error) {
				return client.TopicExist(ctx, "existing-topic")
			},
			callCount: func(server *metadataRPCServer) int32 {
				return server.topicRPCs.Load()
			},
		},
		{
			name: "subscription",
			rpc:  "GetSubscription",
			noRetryCall: func(ctx context.Context, client *Client) (bool, error) {
				return client.SubscriptionExistNoRetry(ctx, "health-subscription")
			},
			legacyCall: func(ctx context.Context, client *Client) (bool, error) {
				return client.SubscriptionExist(ctx, "existing-subscription")
			},
			callCount: func(server *metadataRPCServer) int32 {
				return server.subRPCs.Load()
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name+"/no retry", func(t *testing.T) {
			client, server := newMetadataTestClient(t, tt.rpc, 3)

			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()

			exists, err := tt.noRetryCall(ctx, client)
			if err == nil {
				t.Fatal("metadata lookup error = nil, want Unavailable")
			}
			if exists {
				t.Fatal("metadata lookup exists = true after an RPC error")
			}
			if got := tt.callCount(server); got != 1 {
				t.Errorf("metadata RPC calls = %d, want 1", got)
			}
		})

		t.Run(tt.name+"/existing retry behavior", func(t *testing.T) {
			client, server := newMetadataTestClient(t, tt.rpc, 2)

			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()

			exists, err := tt.legacyCall(ctx, client)
			if err != nil {
				t.Fatalf("existing metadata lookup error = %v, want nil", err)
			}
			if exists {
				t.Fatal("metadata lookup exists = true for an absent resource")
			}
			if got := tt.callCount(server); got != 3 {
				t.Errorf("existing metadata RPC calls = %d, want 3", got)
			}
		})
	}
}

func newMetadataTestClient(t *testing.T, rpc string, failures int32) (*Client, *metadataRPCServer) {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen for Pub/Sub test client: %v", err)
	}

	rpcServer := &metadataRPCServer{failRPC: rpc, failures: failures}
	grpcServer := grpc.NewServer()
	pubsubpb.RegisterPublisherServer(grpcServer, rpcServer)
	pubsubpb.RegisterSubscriberServer(grpcServer, rpcServer)

	serveErrors := make(chan error, 1)
	go func() {
		serveErrors <- grpcServer.Serve(listener)
	}()
	t.Cleanup(func() {
		grpcServer.Stop()
		if err := <-serveErrors; err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			t.Errorf("serve Pub/Sub test client: %v", err)
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	pubsubClient, err := gpubsub.NewClient(
		ctx,
		"test-project",
		option.WithEndpoint(listener.Addr().String()),
		option.WithoutAuthentication(),
		option.WithGRPCDialOption(grpc.WithTransportCredentials(insecure.NewCredentials())),
	)
	if err != nil {
		t.Fatalf("create Pub/Sub test client: %v", err)
	}
	t.Cleanup(func() {
		if err := pubsubClient.Close(); err != nil {
			t.Errorf("close Pub/Sub test client: %v", err)
		}
	})

	return &Client{
		client: pubsubClient,
		cfg:    &Config{ProjectID: "test-project"},
	}, rpcServer
}
