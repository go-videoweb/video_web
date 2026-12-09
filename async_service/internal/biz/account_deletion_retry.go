package biz

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	kerr "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"util/retrytask"
)

// 以下 reason 是用户服务续办 RPC 的稳定业务结果，不按中文错误消息判断。
const (
	accountDeletionRetryScheduled = "ACCOUNT_DELETION_RETRY_SCHEDULED"
	accountDeletionFailed         = "ACCOUNT_DELETION_FAILED"
)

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
	log  *log.Helper                                    // 记录下一轮交接及已经确认的最终失败，供人工处理。
}

// NewAccountDeletionRetryUsecase 创建业务用例，不连接外部服务或启动后台任务。
func NewAccountDeletionRetryUsecase(repo AccountDeletionRetryRepo, logger log.Logger) *AccountDeletionRetryUsecase {
	if logger == nil {
		logger = log.DefaultLogger
	}
	return &AccountDeletionRetryUsecase{
		repo: repo,
		wait: waitUntil,
		log:  log.NewHelper(logger),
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
		return errors.New("注销续办仓储尚未配置")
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
		rpcErr := kerr.FromError(err)
		switch rpcErr.Reason {
		case accountDeletionRetryScheduled:
			// reason 与交接元数据必须一致，最后一轮不能宣称已安排第六轮。
			if task.RetryCount >= retrytask.MaxAccountDeletionRetries {
				break
			}
			if rpcErr.Metadata["retry_scheduled"] != "true" {
				break
			}
			if rpcErr.Metadata["retry_count"] != strconv.FormatUint(uint64(task.RetryCount+1), 10) {
				break
			}
			u.log.Infof("注销续办已交接下一轮 user_id=%d retry_count=%d", task.UserID, task.RetryCount)
			return nil
		case accountDeletionFailed:
			// 用户服务仅在状态 2 已确认时返回该结果；写入失败有独立 reason，不能确认。
			u.log.Warnf("注销已进入失败状态，需人工处理 user_id=%d retry_count=%d", task.UserID, task.RetryCount)
			return nil
		}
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
