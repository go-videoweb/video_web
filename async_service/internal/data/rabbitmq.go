package data

import (
	"context"
	"errors"
	"time"

	"util/rabbitmq"

	rmq "github.com/rabbitmq/rabbitmq-amqp-go-client/pkg/rabbitmqamqp"
)

// dialRabbit 复用公共 AMQP 建连流程，保持本服务连接生命周期的接口边界。
func dialRabbit(ctx context.Context, uri string, timeout time.Duration) (rabbitConnection, error) {
	return rabbitmq.Dial(ctx, uri, timeout)
}

// OpenRetryConsumer 在已启动的连接上建立一个手动确认消费者，不启动接收循环。
// 并发上限应与处理循环使用相同值，零值均采用默认 500；调用方负责关闭消费链路。
func (d *Data) OpenRetryConsumer(ctx context.Context, concurrency int32) (rabbitmq.Consumer, error) {
	if concurrency < 0 {
		return nil, errors.New("重试消费并发上限必须大于零")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, errors.New("异步服务连接已关闭")
	}
	if d.rabbit == nil {
		return nil, errors.New("RabbitMQ 连接尚未启动")
	}
	if _, open := d.rabbit.State().(*rmq.StateOpen); !open {
		return nil, errors.New("RabbitMQ 连接已断开")
	}
	ctx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()
	if err := rabbitmq.DeclareRetryTopology(ctx, d.rabbit.Management()); err != nil {
		return nil, err
	}
	return rabbitmq.NewRetryConsumer(ctx, d.rabbit, concurrency)
}
