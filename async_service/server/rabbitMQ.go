package server

import (
	"context"
	"errors"
	"sync"

	"async_service/internal/conf"
	"async_service/internal/data"
	"async_service/internal/service"
	"util/rabbitmq"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-kratos/kratos/v2/transport"
	"github.com/google/wire"
)

// ProviderSet 装配后台生命周期及消息处理入口。
var ProviderSet = wire.NewSet(NewRabbitMQServer)

// workerData 表达后台服务依赖的连接与订阅生命周期，测试不需要真实 RabbitMQ。
type workerData interface {
	Start(ctx context.Context) error
	OpenRetryConsumer(ctx context.Context, concurrency int32) (rabbitmq.Consumer, error)
	Close(ctx context.Context) error
}

// RabbitMQServer 将后台依赖的启动与关闭接入 Kratos 生命周期。
type RabbitMQServer struct {
	data     workerData         // 本服务拥有的消息连接及服务发现客户端。
	consumer *RetryConsumer     // 已装配 service 的消息调度器。
	log      *log.Helper        // 记录生命周期，不输出连接密码。
	mu       sync.Mutex         // 保护启动取消函数，允许关闭过程打断尚未完成的握手。
	cancel   context.CancelFunc // 同时取消建连、接收、退避等待和执行中的任务。
	done     chan struct{}      // Start 完整退出的通知，关闭连接前等待消费任务释放。
	stopped  bool               // 停止后不允许迟到的 Start 再次建连。
}

var _ transport.Server = (*RabbitMQServer)(nil)

// NewRabbitMQServer 创建后台服务，构造阶段不访问网络。
func NewRabbitMQServer(c *conf.Bootstrap, d *data.Data, tasks *service.RetryService, logger log.Logger) (*RabbitMQServer, error) {
	if tasks == nil {
		return nil, errors.New("异步消息 service 尚未配置")
	}
	consumer, err := NewRetryConsumer(c.GetRetry().GetMaxConcurrency(), tasks.HandleRetry, logger)
	if err != nil {
		return nil, err
	}
	return &RabbitMQServer{
		data:     d,
		consumer: consumer,
		log:      log.NewHelper(logger),
	}, nil
}

// Start 建立依赖和单个订阅，并持续运行消费循环，运行错误直接返回 Kratos。
// context 在整个消费期间有效；不能在订阅建立后立即取消。
func (s *RabbitMQServer) Start(ctx context.Context) error {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return errors.New("异步服务已停止")
	}
	if s.done != nil {
		s.mu.Unlock()
		return errors.New("异步服务已经启动")
	}
	ctx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	done := make(chan struct{})
	s.done = done
	s.mu.Unlock()
	defer func() {
		cancel()
		close(done)
	}()
	if err := s.data.Start(ctx); err != nil {
		return err
	}
	consumer, err := s.data.OpenRetryConsumer(ctx, s.consumer.concurrency)
	if err != nil {
		return err
	}
	s.log.Infof("异步重试消费已启动 concurrency=%d", s.consumer.concurrency)
	return s.consumer.Run(ctx, consumer)
}

// Stop 在 Kratos 停止或启动失败时关闭本服务持有的连接。
func (s *RabbitMQServer) Stop(ctx context.Context) error {
	s.mu.Lock()
	s.stopped = true
	if s.cancel != nil {
		s.cancel()
	}
	done := s.done
	s.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return errors.Join(ctx.Err(), s.data.Close(ctx))
		}
	}
	return s.data.Close(ctx)
}
