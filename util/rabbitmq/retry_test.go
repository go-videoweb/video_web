package rabbitmq

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	amqp "github.com/Azure/go-amqp"
	rmq "github.com/rabbitmq/rabbitmq-amqp-go-client/pkg/rabbitmqamqp"
)

// topologyRecorder 校验真实声明参数，并支持模拟某一步失败。
type topologyRecorder struct {
	t     *testing.T // 当前测试。
	steps []string   // 已发生的声明顺序。
	fail  string     // 需要返回错误的声明步骤。
}

// record 记录调用，失败时阻止后续声明。
func (r *topologyRecorder) record(ctx context.Context, step string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.steps = append(r.steps, step)
	if r.fail == step {
		return errors.New("test failure")
	}
	return nil
}

// DeclareExchange 验证使用 Direct 交换机，且不自动删除。
func (r *topologyRecorder) DeclareExchange(ctx context.Context, specification rmq.IExchangeSpecification) (*rmq.AmqpExchangeInfo, error) {
	want := &rmq.DirectExchangeSpecification{Name: "retry_exchange"}
	if !reflect.DeepEqual(specification, want) {
		r.t.Fatal("交换机属性不正确", specification)
	}
	return nil, r.record(ctx, "exchange")
}

// DeclareQueue 验证工作队列非排他、非自动删除，也不设置 TTL。
func (r *topologyRecorder) DeclareQueue(ctx context.Context, specification rmq.IQueueSpecification) (*rmq.AmqpQueueInfo, error) {
	want := &rmq.ClassicQueueSpecification{Name: "retry_queue1"}
	if !reflect.DeepEqual(specification, want) {
		r.t.Fatal("工作队列属性不正确", specification)
	}
	return nil, r.record(ctx, "queue")
}

// Bind 验证队列名与 binding key 分离，精确匹配发送使用的 key。
func (r *topologyRecorder) Bind(ctx context.Context, specification rmq.IBindingSpecification) (string, error) {
	want := &rmq.ExchangeToQueueBindingSpecification{
		SourceExchange:   "retry_exchange",
		DestinationQueue: "retry_queue1",
		BindingKey:       "retry_queue",
	}
	if !reflect.DeepEqual(specification, want) {
		r.t.Fatal("路由绑定不正确", specification)
	}
	return "binding", r.record(ctx, "bind")
}

// TestRetryTopology 验证声明顺序以及各阶段失败后不再继续操作。
func TestRetryTopology(t *testing.T) {
	for _, failure := range []string{"", "exchange", "queue", "bind"} {
		t.Run("failure="+failure, func(t *testing.T) {
			r := &topologyRecorder{
				t:    t,
				fail: failure,
			}
			err := DeclareRetryTopology(context.Background(), r)
			if (err != nil) != (failure != "") {
				t.Fatal("声明失败未被保留")
			}
			want := []string{"exchange", "queue", "bind"}
			if failure == "exchange" {
				want = want[:1]
			}
			if failure == "queue" {
				want = want[:2]
			}
			if !reflect.DeepEqual(r.steps, want) {
				t.Fatal("错误的声明顺序", r.steps)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := &topologyRecorder{t: t}
	if err := DeclareRetryTopology(ctx, r); err == nil || len(r.steps) != 0 {
		t.Fatal("声明操作没有沿用已取消的 context")
	}
}

// publishRecorder 捕获消息及接收结果，亦可模拟等待确认时取消。
type publishRecorder struct {
	messages []*amqp.Message   // 发送过的消息。
	outcome  rmq.DeliveryState // 模拟服务端接收结果。
	err      error             // 模拟客户端发送错误。
	wait     bool              // 是否等待 context 取消。
	closes   int               // 关闭链路次数。
	closeErr error             // 模拟链路关闭错误。
}

// Publish 返回指定结果，等待模式用于验证调用 context 能中断确认等待。
func (r *publishRecorder) Publish(ctx context.Context, message *amqp.Message) (*rmq.PublishResult, error) {
	r.messages = append(r.messages, message)
	if r.wait {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return &rmq.PublishResult{Outcome: r.outcome}, r.err
}

// Close 记录链路关闭，并模拟错误。
func (r *publishRecorder) Close(ctx context.Context) error {
	r.closes++
	return r.closeErr
}

// TestPublishRetry 验证持久 JSON 属性、接收结果及取消处理。
func TestPublishRetry(t *testing.T) {
	r := &publishRecorder{outcome: &rmq.StateAccepted{}}
	p := &Publisher{link: r}
	if err := p.PublishRetry(context.Background(), []byte(`{"version":1}`), "account.delete:7:1"); err != nil {
		t.Fatal(err)
	}
	msg := r.messages[0]
	if msg.Header == nil || !msg.Header.Durable {
		t.Fatal("消息未设置持久化")
	}
	if msg.Properties.ContentType == nil || *msg.Properties.ContentType != "application/json" {
		t.Fatal("消息类型错误")
	}
	if msg.Properties.MessageID != "account.delete:7:1" || string(msg.GetData()) != `{"version":1}` {
		t.Fatal("消息正文或追踪 ID 错误")
	}
	if msg.Properties.CreationTime == nil || msg.Properties.CreationTime.IsZero() {
		t.Fatal("缺少发送时间")
	}
	if msg.Header.TTL != 0 || msg.Properties.AbsoluteExpiryTime != nil {
		t.Fatal("生产者不应设置延迟或过期时间")
	}
	for _, outcome := range []rmq.DeliveryState{nil, &rmq.StateRejected{}, &rmq.StateReleased{}, &rmq.StateModified{}} {
		r.outcome = outcome
		if err := p.PublishRetry(context.Background(), nil, ""); err == nil {
			t.Fatalf("非 Accepted 结果被误报为成功: %T", outcome)
		}
	}
	r.err = errors.New("wire failed")
	if err := p.PublishRetry(context.Background(), nil, ""); err == nil {
		t.Fatal("发送失败仍报告成功")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	before := len(r.messages)
	if err := p.PublishRetry(ctx, nil, ""); !errors.Is(err, context.Canceled) {
		t.Fatal("取消状态未被保留")
	}
	if len(r.messages) != before {
		t.Fatal("取消后仍发送了消息")
	}
	r.wait = true
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := p.PublishRetry(ctx, nil, ""); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("等待确认未沿用请求 context", err)
	}
}

// closeRecorder 验证链路失败后仍关闭连接，并保留关闭错误。
type closeRecorder struct {
	closes int   // 连接关闭次数。
	err    error // 模拟关闭错误。
}

// Close 记录连接关闭次数。
func (r *closeRecorder) Close(ctx context.Context) error {
	r.closes++
	return r.err
}

// TestPublisherClose 验证重复关闭、错误保留及关闭失败后禁止继续发送。
func TestPublisherClose(t *testing.T) {
	linkErr := errors.New("link close failed")
	connectionErr := errors.New("connection close failed")
	link := &publishRecorder{closeErr: linkErr}
	connection := &closeRecorder{err: connectionErr}
	p := &Publisher{
		link:       link,
		connection: connection,
	}
	err := p.Close()
	if !errors.Is(err, linkErr) || !errors.Is(err, connectionErr) {
		t.Fatal("关闭错误未被完整保留", err)
	}
	if err := p.Close(); err != nil {
		t.Fatal("重复关闭应安全返回", err)
	}
	if link.closes != 1 || connection.closes != 1 {
		t.Fatal("资源未单次关闭")
	}
	if err := p.PublishRetry(context.Background(), nil, ""); err == nil {
		t.Fatal("关闭后仍允许发送")
	}
}
