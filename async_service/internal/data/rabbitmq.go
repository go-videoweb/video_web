package data

import (
	"context"
	"time"

	"util/rabbitmq"
)

// dialRabbit 复用公共 AMQP 建连流程，保持本服务连接生命周期的接口边界。
func dialRabbit(ctx context.Context, uri string, timeout time.Duration) (rabbitConnection, error) {
	return rabbitmq.Dial(ctx, uri, timeout)
}
