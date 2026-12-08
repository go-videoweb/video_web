package server

import (
	"context"
	"errors"
	"sync"

	"async_service/internal/data"
	"async_service/internal/service"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-kratos/kratos/v2/transport"
	"github.com/google/wire"
)

// ProviderSet 装配后台生命周期及消息处理入口，尚不启用队列订阅。
var ProviderSet = wire.NewSet(NewRabbitMQServer)

// RabbitMQServer 将后台依赖的启动与关闭接入 Kratos 生命周期。
type RabbitMQServer struct {
	data     *data.Data         // 本服务拥有的消息连接及服务发现客户端。
	consumer *RetryConsumer     // 已装配 service 的消息调度器，当前尚未启动队列订阅。
	log      *log.Helper        // 记录生命周期，不输出连接密码。
	mu       sync.Mutex         // 保护启动取消函数，允许关闭过程打断尚未完成的握手。
	cancel   context.CancelFunc // 仅用于取消启动，成功建连后的资源由 Data.Close 释放。
}

var _ transport.Server = (*RabbitMQServer)(nil)

// NewRabbitMQServer 创建后台服务，构造阶段不访问网络。
func NewRabbitMQServer(d *data.Data, tasks *service.RetryService, logger log.Logger) (*RabbitMQServer, error) {
	if tasks == nil {
		return nil, errors.New("异步消息 service 尚未配置")
	}
	consumer, err := NewRetryConsumer(0, tasks.HandleRetry, logger)
	if err != nil {
		return nil, err
	}
	return &RabbitMQServer{
		data:     d,
		consumer: consumer,
		log:      log.NewHelper(logger),
	}, nil
}

// Start 检查 Consul 并连接 RabbitMQServer，本批不声明队列或启动消费。
func (s *RabbitMQServer) Start(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	s.cancel = cancel
	s.mu.Unlock()
	defer cancel()
	if err := s.data.Start(ctx); err != nil {
		return err
	}
	s.log.Info("异步服务依赖已就绪，暂未启动消息消费")
	return nil
}

// Stop 在 Kratos 停止或启动失败时关闭本服务持有的连接。
func (s *RabbitMQServer) Stop(ctx context.Context) error {
	s.mu.Lock()
	if s.cancel != nil {
		s.cancel()
	}
	s.mu.Unlock()
	return s.data.Close(ctx)
}
