package server

import (
	"context"
	"sync"

	"async_service/internal/data"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-kratos/kratos/v2/transport"
	"github.com/google/wire"
)

// ProviderSet 装配后台服务，不创建尚未实现的 RPC 或消息消费者。
var ProviderSet = wire.NewSet(NewRabbitMQServer)

// RabbitMQServer 将后台依赖的启动与关闭接入 Kratos 生命周期。
type RabbitMQServer struct {
	data   *data.Data         // 本服务拥有的消息连接及服务发现客户端。
	log    *log.Helper        // 记录生命周期，不输出连接密码。
	mu     sync.Mutex         // 保护启动取消函数，允许关闭过程打断尚未完成的握手。
	cancel context.CancelFunc // 仅用于取消启动，成功建连后的资源由 Data.Close 释放。
}

var _ transport.Server = (*RabbitMQServer)(nil)

// NewRabbitMQServer 创建后台服务，构造阶段不访问网络。
func NewRabbitMQServer(d *data.Data, logger log.Logger) *RabbitMQServer {
	return &RabbitMQServer{data: d, log: log.NewHelper(logger)}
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
