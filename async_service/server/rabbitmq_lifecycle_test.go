package server

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"util/rabbitmq"

	"github.com/go-kratos/kratos/v2"
	"github.com/go-kratos/kratos/v2/log"
	rmq "github.com/rabbitmq/rabbitmq-amqp-go-client/pkg/rabbitmqamqp"
)

// workerDataRecorder 在内存中验证依赖启动、单订阅及关闭顺序。
type workerDataRecorder struct {
	source  *testConsumer // 被接管的订阅。
	opened  chan struct{} // 订阅已经建立的通知。
	starts  atomic.Int32  // 依赖启动次数。
	opens   atomic.Int32  // 订阅创建次数。
	closes  atomic.Int32  // 连接关闭次数。
	credits atomic.Int32  // 传入订阅的接收额度。
	openErr error         // 模拟订阅建立失败。
}

// Start 模拟连接就绪，不连接真实中间件。
func (d *workerDataRecorder) Start(ctx context.Context) error {
	d.starts.Add(1)
	return ctx.Err()
}

// OpenRetryConsumer 记录上限并返回单个内存订阅。
func (d *workerDataRecorder) OpenRetryConsumer(ctx context.Context, concurrency int32) (rabbitmq.Consumer, error) {
	d.credits.Store(concurrency)
	if d.opens.Add(1) == 1 {
		close(d.opened)
	}
	if d.openErr != nil {
		return nil, d.openErr
	}
	return d.source, nil
}

// Close 确认订阅退出后才释放连接；重复关闭安全。
func (d *workerDataRecorder) Close(ctx context.Context) error {
	d.closes.Add(1)
	if d.opens.Load() != 0 && d.openErr == nil && d.source.closes.Load() == 0 {
		return errors.New("消费订阅退出前关闭了连接")
	}
	return nil
}

// newLifecycleWorker 构造完整生命周期，接收端和消息处理端均使用内存实现。
func newLifecycleWorker(t *testing.T, handler MessageHandler) (*RabbitMQServer, *workerDataRecorder) {
	t.Helper()
	d := &workerDataRecorder{
		source: &testConsumer{deliveries: make(chan rmq.IDeliveryContext, 1)},
		opened: make(chan struct{}),
	}
	w := &RabbitMQServer{
		data:     d,
		consumer: newTestRetryConsumer(t, 2, handler),
		log:      log.NewHelper(log.NewStdLogger(io.Discard)),
	}
	return w, d
}

// TestWorkerStopCancelsTasks 验证启动后 context 持续有效，停止时取消任务且不确认消息。
func TestWorkerStopCancelsTasks(t *testing.T) {
	entered := make(chan struct{})
	w, d := newLifecycleWorker(t, func(ctx context.Context, body []byte, receivedAt time.Time) error {
		close(entered)
		<-ctx.Done()
		return ctx.Err()
	})
	delivery := newTestDelivery(t, 1)
	d.source.deliveries <- delivery
	done := make(chan error, 1)
	go func() { done <- w.Start(context.Background()) }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("启动后没有执行消息")
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := w.Stop(stopCtx); err != nil {
		t.Fatal(err)
	}
	if err := awaitConsumerExit(t, done); !errors.Is(err, context.Canceled) {
		t.Fatal("正常取消结果未保留", err)
	}
	if d.opens.Load() != 1 || d.credits.Load() != 2 || delivery.attempts.Load() != 0 {
		t.Fatal("订阅额度、单订阅或未确认语义错误")
	}
	if err := w.Stop(stopCtx); err != nil {
		t.Fatal("重复停止不安全", err)
	}
	if d.source.closes.Load() != 1 {
		t.Fatal("重复关闭了订阅")
	}
	if err := w.Start(context.Background()); err == nil {
		t.Fatal("停止后仍允许重新启动")
	}
}

// TestWorkerFailureStopsApp 验证运行和订阅初始化错误能使 Kratos 退出并释放连接。
func TestWorkerFailureStopsApp(t *testing.T) {
	for _, phase := range []string{"receive", "open", "shutdown_close"} {
		t.Run(phase, func(t *testing.T) {
			w, d := newLifecycleWorker(t, func(ctx context.Context, body []byte, receivedAt time.Time) error { return nil })
			sentinel := io.EOF
			switch phase {
			case "receive":
				close(d.source.deliveries)
			case "open":
				sentinel = errors.New("open failed")
				d.openErr = sentinel
			case "shutdown_close":
				sentinel = errors.New("close failed")
				d.source.closeErr = sentinel
			}
			app := kratos.New(kratos.Server(w), kratos.StopTimeout(time.Second))
			done := make(chan error, 1)
			go func() { done <- app.Run() }()
			if phase == "shutdown_close" {
				select {
				case <-d.opened:
				case <-time.After(3 * time.Second):
					t.Fatal("未建立消费订阅")
				}
				if err := app.Stop(); err != nil {
					t.Fatal(err)
				}
			}
			if err := awaitConsumerExit(t, done); !errors.Is(err, sentinel) {
				t.Fatal("应用未传出消费或关闭错误", err)
			}
			if d.closes.Load() == 0 {
				t.Fatal("应用退出未释放连接")
			}
		})
	}
}

// TestWorkerStopBeforeStart 验证停止与迟到的启动不会建立新连接。
func TestWorkerStopBeforeStart(t *testing.T) {
	w, d := newLifecycleWorker(t, func(ctx context.Context, body []byte, receivedAt time.Time) error { return nil })
	if err := w.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := w.Start(context.Background()); err == nil || d.starts.Load() != 0 {
		t.Fatal("停止后仍建立依赖")
	}
}
