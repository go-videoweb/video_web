package server

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"async_service/internal/biz"
	"async_service/internal/conf"
	"async_service/internal/data"
	"async_service/internal/service"
	amqp "github.com/Azure/go-amqp"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-kratos/kratos/v2/registry"
	"google.golang.org/protobuf/types/known/durationpb"
)

// TestStopCancelsStartup 验证正常停止能打断较长的 AMQP 握手，不等满启动超时。
func TestStopCancelsStartup(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	host, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	d, err := data.NewData(&conf.Bootstrap{
		Rabbit: &conf.Rabbit{Host: host, Port: port, Username: "test", Password: "test", Vhost: "video_web", DialTimeout: durationpb.New(30 * time.Second)},
	}, &readyDiscovery{})
	if err != nil {
		t.Fatal(err)
	}
	tasks := service.NewRetryService(biz.NewAccountDeletionRetryUsecase(data.NewAccountDeletionRetryRepo(d), nil))
	worker, err := NewRabbitMQServer(nil, d, tasks, log.NewStdLogger(io.Discard))
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan error, 1)
	go func() { started <- worker.Start(context.Background()) }()
	_ = listener.(*net.TCPListener).SetDeadline(time.Now().Add(3 * time.Second))
	connection, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := worker.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-started:
		if err == nil {
			t.Fatal("关闭后握手仍成功")
		}
	case <-time.After(time.Second):
		t.Fatal("关闭未打断启动")
	}
}

// readyDiscovery 允许启动检查通过，使测试可以等待真实的 AMQP 握手。
type readyDiscovery struct{ registry.Discovery }

// GetService 返回一个测试用户实例；取消 AMQP 握手后不会尝试访问它。
func (*readyDiscovery) GetService(_ context.Context, name string) ([]*registry.ServiceInstance, error) {
	return []*registry.ServiceInstance{{Name: name, Endpoints: []string{"grpc://127.0.0.1:9001"}}}, nil
}

// TestConfiguredRetryConcurrency 验证正式装配使用同一并发配置，非法上限在启动前被拒绝。
func TestConfiguredRetryConcurrency(t *testing.T) {
	tasks := service.NewRetryService(biz.NewAccountDeletionRetryUsecase(layeredRetryRepo(func(ctx context.Context, userID int64, retryCount uint32) error { return nil }), nil))
	c := &conf.Bootstrap{Retry: &conf.Retry{MaxConcurrency: 3}}
	w, err := NewRabbitMQServer(c, nil, tasks, log.NewStdLogger(io.Discard))
	if err != nil || w.consumer.concurrency != 3 {
		t.Fatal("正式装配没有使用配置中的并发上限", err)
	}
	c.Retry.MaxConcurrency = -1
	if _, err := NewRabbitMQServer(c, nil, tasks, log.NewStdLogger(io.Discard)); err == nil {
		t.Fatal("非法上限没有在启动前被拒绝")
	}
}

// layeredRetryRepo 将测试结果作为业务仓储结果返回，用于验证完整分层调用链。
type layeredRetryRepo func(ctx context.Context, userID int64, retryCount uint32) error

// RetryAccountDeletion 实现 biz 定义的外部调用接口。
func (f layeredRetryRepo) RetryAccountDeletion(ctx context.Context, userID int64, retryCount uint32) error {
	return f(ctx, userID, retryCount)
}

// TestLayeredRetryProcessing 验证 server 经 service/biz 到达仓储，失败时不确认消息。
func TestLayeredRetryProcessing(t *testing.T) {
	for _, mode := range []string{"success", "invalid", "business", "rpc_not_started"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			var repo biz.AccountDeletionRetryRepo = layeredRetryRepo(func(ctx context.Context, userID int64, retryCount uint32) error {
				calls++
				if userID != 7 || retryCount != 1 {
					t.Fatal("调用参数不正确")
				}
				return nil
			})
			if mode == "rpc_not_started" {
				repo = data.NewAccountDeletionRetryRepo(&data.Data{})
			}
			tasks := service.NewRetryService(biz.NewAccountDeletionRetryUsecase(repo, nil))
			worker, err := NewRabbitMQServer(nil, nil, tasks, log.NewStdLogger(io.Discard))
			if err != nil {
				t.Fatal(err)
			}
			delivery := newTestDelivery(t, 1)
			if mode == "invalid" {
				delivery.message = amqp.NewMessage([]byte(`{"version":99}`))
			}
			if mode == "business" {
				delivery.message = amqp.NewMessage([]byte(`{"version":1,"service":"videoweb.user.service","method":"RetryAccountDeletion","params":{"user_id":"7","retry_count":6}}`))
			}
			// 使用过去的接收时刻，使真实 biz 定时器立即结束，不修改业务等待实现。
			err = worker.consumer.process(context.Background(), delivery, time.Now().Add(-time.Hour))
			if mode == "success" {
				if err != nil || calls != 1 || delivery.accepted.Load() != 1 {
					t.Fatal("成功消息未沿完整调用链处理和确认", err)
				}
				return
			}
			if err == nil || calls != 0 || delivery.attempts.Load() != 0 {
				t.Fatal("失败消息被外部执行或被确认", err)
			}
		})
	}
}
