package biz

import (
	"context"
	"errors"
	"fmt"
	"time"

	"util/retrytask"
)

// ErrAccountDeletionRetryNotConfigured 表示注销续办 RPC 尚未接入，不能确认任务成功。
var ErrAccountDeletionRetryNotConfigured = errors.New("注销续办 RPC 尚未接入")

// AccountDeletionRetryRepo 提供一轮注销续办的外部调用，不接触 AMQP 消息对象。
type AccountDeletionRetryRepo interface {
	RetryAccountDeletion(ctx context.Context, userID int64, retryCount uint32) error
}

// AccountDeletionRetryTask 是已从消息转换的业务输入，保留原轮次和本次接收时刻。
type AccountDeletionRetryTask struct {
	UserID     int64     // 待注销用户 ID。
	RetryCount uint32    // 本次自动重试轮次，不能由消费者自行递增。
	ReceivedAt time.Time // 本次消费者收到消息的时刻，不是消息入队或创建时间。
}

// AccountDeletionRetryUsecase 负责重试业务约束、退避等待和一轮续办。
type AccountDeletionRetryUsecase struct {
	repo AccountDeletionRetryRepo                       // data 层实现的注销续办调用。
	wait func(ctx context.Context, due time.Time) error // 可取消的退避等待，测试可替换为受控等待。
}

// NewAccountDeletionRetryUsecase 创建业务用例，不连接外部服务或启动后台任务。
func NewAccountDeletionRetryUsecase(repo AccountDeletionRetryRepo) *AccountDeletionRetryUsecase {
	return &AccountDeletionRetryUsecase{
		repo: repo,
		wait: waitUntil,
	}
}

// RetryAccountDeletion 执行当前轮次；返回 nil 才表示本轮已经完成或明确交接。
// service 校验消息有效性；本方法维护业务上限和等待策略，不增加轮次或发送下一轮。
func (u *AccountDeletionRetryUsecase) RetryAccountDeletion(ctx context.Context, task AccountDeletionRetryTask) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if task.UserID <= 0 {
		return errors.New("待注销用户 ID 必须大于零")
	}
	if task.RetryCount == 0 || task.RetryCount > retrytask.MaxAccountDeletionRetries {
		return errors.New("注销重试轮次必须为 1 至 5")
	}
	if task.ReceivedAt.IsZero() {
		return errors.New("重试任务缺少接收时刻")
	}
	if u.repo == nil {
		return ErrAccountDeletionRetryNotConfigured
	}
	// 轮次已限制为 1 至 5；左移等价于 2^(retry_count+5)，结果单位为秒。
	delay := time.Duration(uint64(1)<<(task.RetryCount+5)) * time.Second
	if err := u.wait(ctx, task.ReceivedAt.Add(delay)); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := u.repo.RetryAccountDeletion(ctx, task.UserID, task.RetryCount); err != nil {
		return fmt.Errorf("注销续办未完成 user_id=%d retry_count=%d: %w", task.UserID, task.RetryCount, err)
	}
	return nil
}

// waitUntil 等待到接收时刻推导的截止时间，取消时释放定时器。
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
