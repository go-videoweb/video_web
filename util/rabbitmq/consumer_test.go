package rabbitmq

import (
	"context"
	"errors"
	"testing"

	rmq "github.com/rabbitmq/rabbitmq-amqp-go-client/pkg/rabbitmqamqp"
)

// consumerConnectionRecorder 捕获订阅名称和接收额度，不建立真实连接。
type consumerConnectionRecorder struct {
	queue   string               // 被订阅的队列。
	options *rmq.ConsumerOptions // 接收额度及确认方式。
	calls   int                  // 创建订阅次数。
	err     error                // 模拟创建失败。
}

// NewConsumer 记录参数，测试不在返回的空 SDK 连接上接收消息。
func (r *consumerConnectionRecorder) NewConsumer(ctx context.Context, queueName string, options rmq.IConsumerOptions) (*rmq.Consumer, error) {
	r.queue = queueName
	r.options = options.(*rmq.ConsumerOptions)
	r.calls++
	return nil, r.err
}

// TestRetryConsumerSubscription 验证单次订阅、默认与自定义额度，以及显式逐条确认模式。
func TestRetryConsumerSubscription(t *testing.T) {
	for _, limit := range []int32{0, 3} {
		r := &consumerConnectionRecorder{}
		if _, err := NewRetryConsumer(context.Background(), r, limit); err != nil {
			t.Fatal(err)
		}
		want := limit
		if want == 0 {
			want = 500
		}
		if r.calls != 1 || r.queue != "retry_queue1" {
			t.Fatal("没有在同一工作队列上建立单个订阅")
		}
		if r.options.InitialCredits != want || r.options.SettleStrategy != rmq.ExplicitSettle {
			t.Fatal("接收额度或确认方式不正确", r.options)
		}
	}
	r := &consumerConnectionRecorder{}
	if _, err := NewRetryConsumer(context.Background(), r, -1); err == nil || r.calls != 0 {
		t.Fatal("负数额度未在创建订阅前被拒绝")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewRetryConsumer(ctx, r, 0); !errors.Is(err, context.Canceled) || r.calls != 0 {
		t.Fatal("取消后仍创建了订阅")
	}
	r.err = errors.New("create failed")
	if _, err := NewRetryConsumer(context.Background(), r, 0); err == nil {
		t.Fatal("创建失败仍报告成功")
	}
}
