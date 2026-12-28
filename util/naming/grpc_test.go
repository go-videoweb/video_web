package naming

import (
	"context"
	"net"
	"testing"
	"time"

	kgrpc "github.com/go-kratos/kratos/v2/transport/grpc"
	"github.com/nacos-group/nacos-sdk-go/v2/model"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
)

// TestGRPCDiscoveryRemovesLastEndpoint 验证旧进程仍可达时，注销后 gRPC 会停止派发并能发现恢复的实例。
func TestGRPCDiscoveryRemovesLastEndpoint(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	healthpb.RegisterHealthServer(server, health.NewServer())
	go func() { _ = server.Serve(l) }()
	t.Cleanup(server.Stop)

	hosts := []model.Instance{{InstanceId: "pod", Healthy: true, Enable: true, Weight: 1,
		Metadata: map[string]string{endpointsMetadata: `["grpc://` + l.Addr().String() + `"]`}}}
	fake := &fakeNaming{hosts: hosts}
	reg := &Registry{client: fake, group: "VIDEOWEB", subscriptions: make(map[string]*subscription)}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := kgrpc.DialInsecure(ctx, kgrpc.WithEndpoint("discovery:///videoweb.user.service"),
		WithGRPCDiscovery(reg), kgrpc.WithTimeout(250*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := healthpb.NewHealthClient(conn)
	req := &healthpb.HealthCheckRequest{}
	if _, err = client.Check(ctx, req, grpc.WaitForReady(true)); err != nil {
		t.Fatalf("发现首个实例: %v", err)
	}
	fake.publish(nil)
	for {
		if ctx.Err() != nil {
			t.Fatal("实例下线后仍被选择")
		}
		if _, err = client.Check(ctx, req); status.Code(err) == codes.Unavailable {
			break
		}
		if err != nil {
			t.Fatalf("实例下线后的调用结果: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	fake.publish(hosts)
	if _, err = client.Check(ctx, req, grpc.WaitForReady(true)); err != nil {
		t.Fatalf("恢复后的调用: %v", err)
	}
}
