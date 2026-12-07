package server

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"util/rabbitmq"
	"util/retrytask"

	"github.com/go-kratos/kratos/v2/log"
	rmq "github.com/rabbitmq/rabbitmq-amqp-go-client/pkg/rabbitmqamqp"
)

// RetryHandler 执行一轮注销续办；只有本轮完成或已明确交接下一轮时才能返回 nil。
// 实现必须响应 ctx 取消；消费者不会增加轮次或自行发送下一轮消息。
type RetryHandler func(ctx context.Context, params retrytask.AccountDeletionParams) error

// RetryConsumer 将一个订阅收到的消息交给有限个 goroutine 等待和处理。
type RetryConsumer struct {
	concurrency int32                                          // 等待和执行合计上限，应与订阅的 InitialCredits 一致。
	handler     RetryHandler                                   // 下一步接入的业务 RPC 处理函数，禁止空处理函数伪报成功。
	log         *log.Helper                                    // 记录任务标识及错误，不输出消息正文。
	now         func() time.Time                               // 接收时钟，测试可替换以验证计时起点。
	wait        func(ctx context.Context, due time.Time) error // 可取消等待，测试无需实际等待几十分钟。
}

// NewRetryConsumer 构造接收调度器，不连接 RabbitMQ；零上限采用默认 500。
// handler 必须提供，正式入口在注销 RPC 接入前不创建调度器或开启订阅。
func NewRetryConsumer(concurrency int32, handler RetryHandler, logger log.Logger) (*RetryConsumer, error) {
	if concurrency == 0 {
		concurrency = rabbitmq.DefaultRetryConcurrency
	}
	if concurrency < 0 {
		return nil, errors.New("重试消费并发上限必须大于零")
	}
	if handler == nil {
		return nil, errors.New("重试任务处理函数尚未配置")
	}
	if logger == nil {
		logger = log.DefaultLogger
	}
	return &RetryConsumer{
		concurrency: concurrency,
		handler:     handler,
		log:         log.NewHelper(logger),
		now:         time.Now,
		wait:        waitUntil,
	}, nil
}

// Run 接管一个订阅的接收循环和关闭，调用方应在后台运行，并在停止时取消 ctx。
// ctx 应属于服务运行期，不能复用 Start 返回后立即取消的初始化 context。
// 收到或处理消息失败时停止本次订阅，取消其他任务并关闭链路，未确认消息留给重新交付。
// 不丢弃非法消息，也不立即重新入队形成空转；错误交由启动入口记录和处理。
func (c *RetryConsumer) Run(ctx context.Context, consumer rabbitmq.Consumer) (runErr error) {
	if consumer == nil {
		return errors.New("重试消费者尚未创建")
	}
	ctx, cancel := context.WithCancelCause(ctx)
	var workers sync.WaitGroup
	defer func() {
		cancel(nil)
		// 先停止定时器和处理函数，再关闭链路，避免任务仍操作已关闭的订阅。
		workers.Wait()
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer closeCancel()
		runErr = errors.Join(runErr, consumer.Close(closeCtx))
	}()
	slots := make(chan struct{}, c.concurrency)
	for {
		// 在 Receive 前预留名额，达到上限时连下一条消息都不取出，避免额外持有任务。
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return context.Cause(ctx)
		}
		if err := ctx.Err(); err != nil {
			<-slots
			return context.Cause(ctx)
		}
		delivery, err := consumer.Receive(ctx)
		if err != nil {
			<-slots
			if ctx.Err() != nil {
				return context.Cause(ctx)
			}
			return fmt.Errorf("接收重试消息失败: %w", err)
		}
		// 从本次收到消息起计算截止时间，校验与调度耗时也算在该轮等待时间内。
		receivedAt := c.now()
		workers.Add(1)
		go func() {
			defer workers.Done()
			defer func() { <-slots }()
			if err := c.process(ctx, delivery, receivedAt); err != nil {
				if ctx.Err() == nil {
					c.log.Errorf("重试消息处理未完成: %v", err)
				}
				cancel(err)
			}
		}()
	}
}

// process 校验消息、等待本轮退避时间，处理成功后仅确认当前消息。
func (c *RetryConsumer) process(ctx context.Context, delivery rmq.IDeliveryContext, receivedAt time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if delivery == nil || delivery.Message() == nil {
		return errors.New("收到空重试消息")
	}
	params, err := retrytask.DecodeAccountDeletion(delivery.Message().GetData())
	if err != nil {
		return err
	}
	// 轮次已限制为 1 至 5；左移等价于 2^(retry_count+5)，结果单位为秒。
	delay := time.Duration(uint64(1)<<(params.RetryCount+5)) * time.Second
	if err := c.wait(ctx, receivedAt.Add(delay)); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := c.handler(ctx, params); err != nil {
		return fmt.Errorf("注销续办未完成 user_id=%d retry_count=%d: %w", params.UserID, params.RetryCount, err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := delivery.Accept(ctx); err != nil {
		return fmt.Errorf("确认重试消息失败 user_id=%d retry_count=%d: %w", params.UserID, params.RetryCount, err)
	}
	return nil
}

// waitUntil 等待到接收时刻推导的截止时间，取消时释放定时器，不提前确认消息。
func waitUntil(ctx context.Context, due time.Time) error {
	timer := time.NewTimer(time.Until(due))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ctx.Err()
	}
}
