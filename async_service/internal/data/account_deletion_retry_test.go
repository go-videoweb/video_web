package data

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"async_service/internal/biz"
	taskservice "async_service/internal/service"

	"util/helper"
	"util/retrytask"
	idv1 "vw_user/api/v1/identity"

	kerr "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/registry"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

// localUserDiscovery 提供受控发现记录，验证实际客户端使用固定的逻辑服务名。
type localUserDiscovery struct {
	endpoint string // 测试 gRPC 服务地址。
}

// TestRetryServiceThroughRPC 验证真实消息、service/biz/data 和发现客户端的组合行为。
func TestRetryServiceThroughRPC(t *testing.T) {
	var calls atomic.Int32
	endpoint := startLocalUserServer(t, func(ctx context.Context, req *idv1.RetryAccountDeletionReq) error {
		calls.Add(1)
		switch req.RetryCount {
		case 1:
			return nil // 用户服务将完成删除和账号已不存在均作为成功返回。
		case 2:
			return kerr.New(4999, "ACCOUNT_DELETION_RETRY_SCHEDULED", "scheduled").WithMetadata(map[string]string{
				"retry_scheduled": "true",
				"retry_count":     "3",
			})
		case 3:
			return kerr.New(4999, "ACCOUNT_DELETION_FAILURE_STATE_WRITE_FAILED", "not saved")
		case 4:
			return kerr.New(4999, "ACCOUNT_DELETION_RETRY_PUBLISH_FAILED", "not published")
		case 5:
			return kerr.New(4999, "ACCOUNT_DELETION_FAILED", "terminal")
		}
		return errors.New("unexpected round")
	})
	conn, err := dialIdentityClient(context.Background(), &localUserDiscovery{endpoint: endpoint}, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	repo := NewAccountDeletionRetryRepo(&Data{identity: idv1.NewIdentityClient(conn)})
	tasks := taskservice.NewRetryService(biz.NewAccountDeletionRetryUsecase(repo, nil))
	for round := uint32(1); round <= 5; round++ {
		message, err := retrytask.NewAccountDeletion(7, round)
		if err != nil {
			t.Fatal(err)
		}
		body, err := json.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		err = tasks.HandleRetry(context.Background(), body, time.Now().Add(-time.Hour))
		wantComplete := round == 1 || round == 2 || round == 5
		if (err == nil) != wantComplete {
			t.Fatalf("第 %d 轮的 RPC 处理结果不能正确决定确认: %v", round, err)
		}
	}
	if calls.Load() != 5 {
		t.Fatal("同轮 RPC 被重复调用", calls.Load())
	}
}

// GetService 返回当前测试实例。
func (d *localUserDiscovery) GetService(ctx context.Context, serviceName string) ([]*registry.ServiceInstance, error) {
	if serviceName != retrytask.UserService {
		return nil, errors.New("使用了错误的用户服务名称")
	}
	return []*registry.ServiceInstance{{
		ID:        "local-user",
		Name:      serviceName,
		Endpoints: []string{d.endpoint},
	}}, nil
}

// Watch 创建可关闭的发现订阅，不连接真实 Consul。
func (d *localUserDiscovery) Watch(ctx context.Context, serviceName string) (registry.Watcher, error) {
	instances, err := d.GetService(ctx, serviceName)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	return &localUserWatcher{
		ctx:       ctx,
		cancel:    cancel,
		instances: instances,
	}, nil
}

// localUserWatcher 只发布一次地址，后续等待关闭，避免测试期间空转。
type localUserWatcher struct {
	ctx       context.Context             // 发现订阅的取消信号。
	cancel    context.CancelFunc          // 连接关闭时释放订阅。
	instances []*registry.ServiceInstance // 当前可用实例。
	sent      atomic.Bool                 // 是否已发布首次实例列表。
}

// Next 首次发布实例，之后等待取消。
func (w *localUserWatcher) Next() ([]*registry.ServiceInstance, error) {
	if w.sent.CompareAndSwap(false, true) {
		return w.instances, nil
	}
	<-w.ctx.Done()
	return nil, w.ctx.Err()
}

// Stop 释放等待中的发现订阅。
func (w *localUserWatcher) Stop() error { w.cancel(); return nil }

// localUserServer 仅实现待验证的公开 RPC，不装配真实业务仓储。
type localUserServer struct {
	idv1.UnimplementedIdentityServer                                                                    // 其他 RPC 不属于本测试。
	call                             func(ctx context.Context, req *idv1.RetryAccountDeletionReq) error // 本轮返回的业务结果。
}

// RetryAccountDeletion 执行测试分支，响应类型沿用公开 proto。
func (s *localUserServer) RetryAccountDeletion(ctx context.Context, req *idv1.RetryAccountDeletionReq) (*emptypb.Empty, error) {
	if err := s.call(ctx, req); err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, nil
}

// startLocalUserServer 在随机本机端口提供真实 gRPC 协议及业务错误详情。
func startLocalUserServer(t *testing.T, call func(ctx context.Context, req *idv1.RetryAccountDeletionReq) error) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := grpc.NewServer(grpc.UnaryInterceptor(func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		resp, err := handler(ctx, req)
		return resp, helper.WithRPCBusinessCode(err)
	}))
	idv1.RegisterIdentityServer(s, &localUserServer{call: call})
	go func() { _ = s.Serve(listener) }()
	t.Cleanup(func() { s.Stop(); _ = listener.Close() })
	return "grpc://" + listener.Addr().String()
}

// TestAccountDeletionRPCContract 验证真实发现客户端、参数精度、一次调用及跨 gRPC 错误元数据。
func TestAccountDeletionRPCContract(t *testing.T) {
	received := make(chan *idv1.RetryAccountDeletionReq, 2)
	endpoint := startLocalUserServer(t, func(ctx context.Context, req *idv1.RetryAccountDeletionReq) error {
		received <- req
		return kerr.New(4999, "ACCOUNT_DELETION_RETRY_SCHEDULED", "scheduled").WithMetadata(map[string]string{
			"retry_scheduled": "true",
			"retry_count":     "3",
		})
	})
	conn, err := dialIdentityClient(context.Background(), &localUserDiscovery{endpoint: endpoint}, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	repo := NewAccountDeletionRetryRepo(&Data{identity: idv1.NewIdentityClient(conn)})
	for i := 0; i < 2; i++ {
		err := repo.RetryAccountDeletion(context.Background(), 9223372036854775807, 2)
		businessErr := kerr.FromError(err)
		if businessErr == nil || businessErr.Reason != "ACCOUNT_DELETION_RETRY_SCHEDULED" {
			t.Fatal("业务错误未经过真实 RPC 保留", err)
		}
		if businessErr.Metadata[helper.RPCBusinessCodeKey] != "4999" || businessErr.Metadata["retry_count"] != "3" {
			t.Fatal("原始业务码或交接元数据丢失", businessErr.Metadata)
		}
		select {
		case req := <-received:
			if req.UserId != 9223372036854775807 || req.RetryCount != 2 {
				t.Fatal("用户 ID 或轮次被改变", req)
			}
		default:
			t.Fatal("没有调用用户服务")
		}
	}
	if len(received) != 0 {
		t.Fatal("重复调用了当前轮次 RPC")
	}
}

// TestAccountDeletionRPCTimeout 验证配置超时只作用于调用，取消能到达真正的服务端。
func TestAccountDeletionRPCTimeout(t *testing.T) {
	serverCanceled := make(chan struct{})
	endpoint := startLocalUserServer(t, func(ctx context.Context, req *idv1.RetryAccountDeletionReq) error {
		if req.RetryCount == 1 {
			return nil
		}
		<-ctx.Done()
		close(serverCanceled)
		return ctx.Err()
	})
	conn, err := dialIdentityClient(context.Background(), &localUserDiscovery{endpoint: endpoint}, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	repo := NewAccountDeletionRetryRepo(&Data{identity: idv1.NewIdentityClient(conn)})
	if err := repo.RetryAccountDeletion(context.Background(), 7, 1); err != nil {
		t.Fatal("本机客户端预热失败", err)
	}
	if err := repo.RetryAccountDeletion(context.Background(), 7, 2); status.Code(err) != codes.DeadlineExceeded {
		t.Fatal("调用没有按配置超时", err)
	}
	select {
	case <-serverCanceled:
	case <-time.After(time.Second):
		t.Fatal("超时取消未到达服务端")
	}
}

// TestIdentityInitializationFailure 验证 RPC 初始化失败会释放已经建立的 RabbitMQ 连接。
func TestIdentityInitializationFailure(t *testing.T) {
	consul := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`"127.0.0.1:8300"`))
	}))
	defer consul.Close()
	d, err := NewData(testConfig(strings.TrimPrefix(consul.URL, "http://")))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close(context.Background())
	connection := &testRabbitConnection{}
	d.dial = func(ctx context.Context, uri string, timeout time.Duration) (rabbitConnection, error) {
		return connection, nil
	}
	d.dialIdentity = func(ctx context.Context, discovery registry.Discovery, timeout time.Duration) (*grpc.ClientConn, error) {
		return nil, errors.New("secret=test-password")
	}
	err = d.Start(context.Background())
	if err == nil || strings.Contains(err.Error(), "test-password") {
		t.Fatal("初始化错误丢失或泄露凭据", err)
	}
	if connection.closes != 1 || d.identity != nil || d.rabbit != nil {
		t.Fatal("部分启动失败未清理连接")
	}
}
