package rabbitmq

import (
	"context"
	"errors"

	rmq "github.com/rabbitmq/rabbitmq-amqp-go-client/pkg/rabbitmqamqp"
)

// DefaultRetryConcurrency 是每个异步服务实例等待或执行中的任务上限。
const DefaultRetryConcurrency int32 = 500

// Consumer 表达单个长期订阅的接收与关闭边界，不自动确认收到的消息。
type Consumer interface {
	Receive(ctx context.Context) (rmq.IDeliveryContext, error)
	Close(ctx context.Context) error
}

// ConsumerConnection 复用已有连接建立一个消费者，不额外建立 TCP 连接。
type ConsumerConnection interface {
	NewConsumer(ctx context.Context, queueName string, options rmq.IConsumerOptions) (*rmq.Consumer, error)
}

// NewRetryConsumer 订阅已经声明的重试工作队列；零上限使用默认 500。
// AMQP 1.0 的 InitialCredits 对应未确认消息上限，ExplicitSettle 要求调用方逐条确认。
func NewRetryConsumer(ctx context.Context, connection ConsumerConnection, concurrency int32) (Consumer, error) {
	if concurrency == 0 {
		concurrency = DefaultRetryConcurrency
	}
	if concurrency < 0 {
		return nil, errors.New("重试消费并发上限必须大于零")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	consumer, err := connection.NewConsumer(ctx, RetryQueue, &rmq.ConsumerOptions{
		InitialCredits: concurrency,
		SettleStrategy: rmq.ExplicitSettle,
	})
	if err != nil {
		return nil, errors.New("创建 RabbitMQ 重试消费者失败")
	}
	return consumer, nil
}
