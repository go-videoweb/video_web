package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"util/retrytask"

	amqp "github.com/Azure/go-amqp"
	"github.com/go-kratos/kratos/v2/log"
	rmq "github.com/rabbitmq/rabbitmq-amqp-go-client/pkg/rabbitmqamqp"
)

// testDelivery 仅实现本轮使用的正文读取和单条确认，意外调用其他处置方法会使测试失败。
type testDelivery struct {
	rmq.IDeliveryContext               // 未使用的 SDK 扩展方法。
	message              *amqp.Message // 本条消息正文。
	attempts             atomic.Int32  // 尝试确认次数。
	accepted             atomic.Int32  // 成功确认次数。
	acceptErr            error         // 模拟确认失败。
	confirmed            chan uint32   // 确认完成通知。
	round                uint32        // 当前消息轮次，供乱序确认测试识别。
}

// Message 返回测试消息。
func (d *testDelivery) Message() *amqp.Message { return d.message }

// Accept 只确认当前消息，并通知测试断言确认顺序。
func (d *testDelivery) Accept(ctx context.Context) error {
	d.attempts.Add(1)
	if err := ctx.Err(); err != nil {
		return err
	}
	if d.acceptErr != nil {
		return d.acceptErr
	}
	d.accepted.Add(1)
	if d.confirmed != nil {
		d.confirmed <- d.round
	}
	return nil
}

// testConsumer 用有界消息通道模拟一个长期订阅，不连接真实 RabbitMQ。
type testConsumer struct {
	deliveries chan rmq.IDeliveryContext // 尚未接收的消息。
	receives   atomic.Int32              // 调用 Receive 的次数。
	closes     atomic.Int32              // 关闭订阅次数。
	closeErr   error                     // 模拟链路关闭失败。
}

// Receive 等待一条消息或取消；通道结束用来模拟接收错误。
func (c *testConsumer) Receive(ctx context.Context) (rmq.IDeliveryContext, error) {
	c.receives.Add(1)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case message, ok := <-c.deliveries:
		if !ok {
			return nil, io.EOF
		}
		return message, nil
	}
}

// Close 记录关闭次数，供未确认任务退出时断言。
func (c *testConsumer) Close(ctx context.Context) error {
	c.closes.Add(1)
	return c.closeErr
}

// newTestDelivery 使用真实生产者契约生成待消费消息。
func newTestDelivery(t *testing.T, round uint32) *testDelivery {
	t.Helper()
	message, err := retrytask.NewAccountDeletion(7, round)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	return &testDelivery{
		message: amqp.NewMessage(body),
		round:   round,
	}
}

// newTestRetryConsumer 构造调度器，测试日志不输出到控制台。
func newTestRetryConsumer(t *testing.T, concurrency int32, handler MessageHandler) *RetryConsumer {
	t.Helper()
	c, err := NewRetryConsumer(concurrency, handler, log.NewStdLogger(io.Discard))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// awaitConsumerExit 断言取消或处理失败能停止全部任务并结束接收循环。
func awaitConsumerExit(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("消费循环或任务未及时退出")
		return nil
	}
}

// TestRetryConsumerConcurrency 验证默认 500 和自定义上限均包含等待任务，不多取一条消息。
func TestRetryConsumerConcurrency(t *testing.T) {
	for _, limit := range []int32{0, 2} {
		t.Run("limit="+strconv.Itoa(int(limit)), func(t *testing.T) {
			want := int32(500)
			if limit != 0 {
				want = limit
			}
			waiting := make(chan struct{}, want)
			c := newTestRetryConsumer(t, limit, func(ctx context.Context, body []byte, receivedAt time.Time) error {
				waiting <- struct{}{}
				<-ctx.Done()
				return ctx.Err()
			})
			source := &testConsumer{deliveries: make(chan rmq.IDeliveryContext, want+1)}
			deliveries := make([]*testDelivery, want+1)
			for i := range deliveries {
				deliveries[i] = newTestDelivery(t, 1)
				source.deliveries <- deliveries[i]
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- c.Run(ctx, source) }()
			for i := int32(0); i < want; i++ {
				select {
				case <-waiting:
				case <-time.After(3 * time.Second):
					t.Fatal("没有并发开始等待预期数量的消息")
				}
			}
			if source.receives.Load() != want || len(source.deliveries) != 1 {
				t.Fatal("超过并发上限接收了消息")
			}
			cancel()
			if err := awaitConsumerExit(t, done); !errors.Is(err, context.Canceled) {
				t.Fatal("取消结果未保留", err)
			}
			if source.closes.Load() != 1 {
				t.Fatal("取消后消费链路未关闭")
			}
			for _, delivery := range deliveries {
				if delivery.attempts.Load() != 0 {
					t.Fatal("等待中的任务被提前确认")
				}
			}
		})
	}
}

// TestRetryIndividualAck 验证原始消息和接收时刻被传给上层，并支持乱序逐条确认。
func TestRetryIndividualAck(t *testing.T) {
	receivedAt := time.Now().Add(-time.Hour)
	started := make(chan string, 5)
	confirmed := make(chan uint32, 5)
	releases := make(map[string]chan struct{})
	source := &testConsumer{deliveries: make(chan rmq.IDeliveryContext, 5)}
	deliveries := make([]*testDelivery, 5)
	for round := uint32(1); round <= 5; round++ {
		delivery := newTestDelivery(t, round)
		releases[string(delivery.message.GetData())] = make(chan struct{})
		delivery.confirmed = confirmed
		deliveries[round-1] = delivery
		source.deliveries <- delivery
	}
	c := newTestRetryConsumer(t, 5, func(ctx context.Context, body []byte, gotReceivedAt time.Time) error {
		if gotReceivedAt != receivedAt {
			return errors.New("接收时刻未传给消息处理入口")
		}
		started <- string(body)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-releases[string(body)]:
			return nil
		}
	})
	c.now = func() time.Time { return receivedAt }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx, source) }()
	seen := make(map[string]bool)
	for i := 0; i < 5; i++ {
		select {
		case body := <-started:
			if releases[body] == nil || seen[body] {
				t.Fatal("正文被改变或重复处理了同条消息")
			}
			seen[body] = true
		case <-time.After(3 * time.Second):
			t.Fatal("五轮任务没有同时进入等待")
		}
	}
	if len(confirmed) != 0 {
		t.Fatal("上层处理结束前确认了任务")
	}
	for round := uint32(5); round > 0; round-- {
		close(releases[string(deliveries[round-1].message.GetData())])
		select {
		case got := <-confirmed:
			if got != round {
				t.Fatal("确认了其他尚未完成的消息", got, round)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("处理成功后没有确认当前消息")
		}
	}
	cancel()
	_ = awaitConsumerExit(t, done)
	for _, delivery := range deliveries {
		if delivery.accepted.Load() != 1 {
			t.Fatal("任务没有恰好确认一次")
		}
	}
}

// TestRetryConsumerReusesSlot 验证消息确认后释放名额，后续消息可以继续处理。
func TestRetryConsumerReusesSlot(t *testing.T) {
	c := newTestRetryConsumer(t, 1, func(ctx context.Context, body []byte, receivedAt time.Time) error { return nil })
	confirmed := make(chan uint32, 3)
	source := &testConsumer{deliveries: make(chan rmq.IDeliveryContext, 3)}
	for round := uint32(1); round <= 3; round++ {
		delivery := newTestDelivery(t, round)
		delivery.confirmed = confirmed
		source.deliveries <- delivery
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx, source) }()
	for round := uint32(1); round <= 3; round++ {
		select {
		case got := <-confirmed:
			if got != round {
				t.Fatal("单并发下执行顺序不正确", got, round)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("确认后没有释放并发名额")
		}
	}
	cancel()
	if err := awaitConsumerExit(t, done); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// TestRetryProcessingFailure 验证上层处理失败和确认失败都会停止订阅，不伪报完成。
func TestRetryProcessingFailure(t *testing.T) {
	for _, failure := range []string{"handler", "accept"} {
		t.Run(failure, func(t *testing.T) {
			sentinel := errors.New("test failure")
			delivery := newTestDelivery(t, 1)
			if failure == "accept" {
				delivery.acceptErr = sentinel
			}
			c := newTestRetryConsumer(t, 2, func(ctx context.Context, body []byte, receivedAt time.Time) error {
				if failure == "handler" {
					return sentinel
				}
				return nil
			})
			source := &testConsumer{deliveries: make(chan rmq.IDeliveryContext, 1)}
			source.deliveries <- delivery
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- c.Run(ctx, source) }()
			err := awaitConsumerExit(t, done)
			if err == nil || source.closes.Load() != 1 || delivery.accepted.Load() != 0 {
				t.Fatal("错误被吞掉、消息被误确认或链路未关闭", err)
			}
			if !errors.Is(err, sentinel) {
				t.Fatal("原始处理或确认错误未被保留", err)
			}
		})
	}
}

// TestRetryCancellationDuringHandler 验证执行中取消以及处理函数取消后返回 nil 都不会确认。
func TestRetryCancellationDuringHandler(t *testing.T) {
	for _, returnsSuccess := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		entered := make(chan struct{})
		c := newTestRetryConsumer(t, 1, func(ctx context.Context, body []byte, receivedAt time.Time) error {
			close(entered)
			if returnsSuccess {
				cancel()
				return nil
			}
			<-ctx.Done()
			return ctx.Err()
		})
		delivery := newTestDelivery(t, 1)
		source := &testConsumer{deliveries: make(chan rmq.IDeliveryContext, 1)}
		source.deliveries <- delivery
		done := make(chan error, 1)
		go func() { done <- c.Run(ctx, source) }()
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			cancel()
			t.Fatal("没有进入处理函数")
		}
		cancel()
		if err := awaitConsumerExit(t, done); !errors.Is(err, context.Canceled) {
			t.Fatal("取消结果未保留", err)
		}
		if delivery.attempts.Load() != 0 {
			t.Fatal("执行取消后仍确认了消息")
		}
	}
}

// TestRetryReceiveAndCloseFailure 验证接收和关闭错误均可由调用方识别。
func TestRetryReceiveAndCloseFailure(t *testing.T) {
	closeErr := errors.New("close failed")
	source := &testConsumer{
		deliveries: make(chan rmq.IDeliveryContext),
		closeErr:   closeErr,
	}
	close(source.deliveries)
	c := newTestRetryConsumer(t, 1, func(ctx context.Context, body []byte, receivedAt time.Time) error { return nil })
	err := c.Run(context.Background(), source)
	if !errors.Is(err, io.EOF) || !errors.Is(err, closeErr) {
		t.Fatal("接收或关闭错误丢失", err)
	}
}

// TestRetryConsumerValidation 验证未接入处理函数时不能构造会误确认消息的调度器。
func TestRetryConsumerValidation(t *testing.T) {
	if _, err := NewRetryConsumer(0, nil, nil); err == nil {
		t.Fatal("接受了空处理函数")
	}
	handler := func(ctx context.Context, body []byte, receivedAt time.Time) error { return nil }
	if _, err := NewRetryConsumer(-1, handler, nil); err == nil {
		t.Fatal("接受了负数上限")
	}
	c := newTestRetryConsumer(t, 1, handler)
	if err := c.Run(context.Background(), nil); err == nil {
		t.Fatal("接受了空消费者")
	}
}
