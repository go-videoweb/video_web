package biz

import (
	"context"
	"errors"
	"strconv"
	"time"
	idv1 "vw_user/api/v1/identity"
	"vw_user/internal/pkg/ecode/errdef"

	"github.com/go-kratos/kratos/v2/log"
)

// MaxAccountDeletionRetries 限制首次同步注销失败后的自动重试轮次，首次执行不计入。
const MaxAccountDeletionRetries uint32 = 5

// accountDeletionFailureTimeout 限制原请求取消后的消息发送或失败状态写入时间。
const accountDeletionFailureTimeout = 5 * time.Second

// AccountDeletionRetrySender 提交续办任务，业务层不依赖 RabbitMQ 路由或延迟细节。
// 使用公开的续办 RPC 消息作为参数，不携带密码或 token；未配置发送器时明确返回错误。
type AccountDeletionRetrySender interface {
	SendAccountDeletionRetry(ctx context.Context, task *idv1.RetryAccountDeletionReq) error
}

// AccountDeletionWorkflow 组合各域清理步骤，失败后不回滚已经独立完成的删除。
type AccountDeletionWorkflow struct {
	repo      UserIdentityRepo           // 账号状态、会话及失败状态条件更新。
	identity  *UserIdentityUsecase       // 首次请求的密码确认及前置状态提交。
	follows   *FollowUsecase             // 双向关注和关注列表清理。
	favorites *FavoritesUsecase          // 收藏关系和收藏夹清理。
	video     VideoAccountDeletionRepo   // 视频侧个人状态、视频及媒体清理。
	account   *AccountDeletionUsecase    // 个人数据、文件及最终用户硬删除。
	retry     AccountDeletionRetrySender // 下一轮重试任务发送边界。
	logger    *log.Helper                // 故障日志，不记录密码和 token。
}

// NewAccountDeletionWorkflow 复用已有用例及视频客户端，不额外构造仓储或创建数据库连接。
func NewAccountDeletionWorkflow(repo UserIdentityRepo, identity *UserIdentityUsecase,
	follows *FollowUsecase, favorites *FavoritesUsecase, video VideoAccountDeletionRepo,
	account *AccountDeletionUsecase, retry AccountDeletionRetrySender, logger log.Logger,
) *AccountDeletionWorkflow {
	return &AccountDeletionWorkflow{
		repo:      repo,
		identity:  identity,
		follows:   follows,
		favorites: favorites,
		video:     video,
		account:   account,
		retry:     retry,
		logger:    log.NewHelper(logger),
	}
}

// DeleteAccount 用于首次注销，用户 ID 必须来自可信网关；密码确认失败不能调度清理。
// 用户已经删除时重复请求成功；只有注销状态已提交后的失败才安排下一轮。
func (u *AccountDeletionWorkflow) DeleteAccount(ctx context.Context, userID int64, password string) error {
	if userID <= 0 {
		return errdef.ErrInvalidUserID
	}
	if err := u.identity.PrepareAccountDeletion(ctx, userID, password); err != nil {
		if errors.Is(err, errdef.ErrUserNotFoundByID) {
			return nil
		}
		if errors.Is(err, errdef.ErrAccountDeletionSessionInvalidationFailed) {
			return u.handleDeletionFailure(ctx, userID, 0, err)
		}
		return err
	}
	return u.executeDeletion(ctx, userID, 0)
}

// RetryAccountDeletion 仅供可信后台续办，不依赖旧登录态或密码；每次从头执行幂等清理。
// 重复投递可能重复执行同一轮，轮次上限不是数据库中的精确调用次数统计。
func (u *AccountDeletionWorkflow) RetryAccountDeletion(ctx context.Context, userID int64, retryCount uint32) error {
	if userID <= 0 {
		return errdef.ErrInvalidUserID
	}
	if retryCount == 0 || retryCount > MaxAccountDeletionRetries {
		return errdef.ErrInvalidAccountDeletionRetry
	}
	return u.executeDeletion(ctx, userID, retryCount)
}

// executeDeletion 在入口检查状态，用户已删除直接成功，状态 2 不再清理或发送下一轮。
func (u *AccountDeletionWorkflow) executeDeletion(ctx context.Context, userID int64, retryCount uint32) error {
	status, err := u.repo.GetUserStatus(ctx, userID)
	if errors.Is(err, errdef.ErrUserNotFoundByID) {
		return nil
	}
	if err != nil {
		return u.handleDeletionFailure(ctx, userID, retryCount, err)
	}
	if status == UserStatusDeletionFailed {
		return errdef.ErrAccountDeletionFailed
	}
	if status != UserStatusDeleting {
		return errdef.ErrAccountDeletionNotReady
	}
	if err := u.cleanupAccount(ctx, userID); err != nil {
		return u.handleDeletionFailure(ctx, userID, retryCount, err)
	}
	return nil
}

// cleanupAccount 按顺序调用独立事务及文件清理，任一步失败立即停止，最终用户删除始终在最后。
func (u *AccountDeletionWorkflow) cleanupAccount(ctx context.Context, userID int64) error {
	if err := u.repo.DeleteCachedAccessToken(ctx, strconv.FormatInt(userID, 10)); err != nil {
		return errdef.ErrAccountDeletionSessionInvalidationFailed.WithCause(err)
	}
	if err := u.follows.CleanupUserFollowData(ctx, userID); err != nil {
		return err
	}
	if err := u.favorites.CleanupUserFavoriteData(ctx, userID); err != nil {
		return err
	}
	if err := u.video.CleanupUserInteractions(ctx, userID); err != nil {
		return err
	}
	if err := u.video.CleanupUserVideos(ctx, userID); err != nil {
		return err
	}
	if err := u.account.CleanupUserAccountData(ctx, userID); err != nil {
		return err
	}
	return u.account.FinalizeAccountDeletion(ctx, userID)
}

// handleDeletionFailure 脱离已取消的请求，在有限时间内发送下一轮任务或写入状态 2。
// 不启动后台 goroutine；发送失败明确返回未调度，不能丢掉清理失败或伪报成功。
func (u *AccountDeletionWorkflow) handleDeletionFailure(ctx context.Context, userID int64, retryCount uint32, cleanupErr error) error {
	u.logger.Errorf("注销清理失败 user_id=%d retry_count=%d: %v", userID, retryCount, cleanupErr)
	failureCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), accountDeletionFailureTimeout)
	defer cancel()
	if retryCount == MaxAccountDeletionRetries {
		return u.markDeletionFailed(failureCtx, userID, cleanupErr)
	}
	task := &idv1.RetryAccountDeletionReq{UserId: userID, RetryCount: retryCount + 1}
	if err := u.retry.SendAccountDeletionRetry(failureCtx, task); err != nil {
		u.logger.Errorf("注销重试任务发送失败 user_id=%d retry_count=%d: %v", userID, task.RetryCount, err)
		return errdef.ErrAccountDeletionRetryPublishFailed.WithCause(errors.Join(cleanupErr, err)).
			WithMetadata(map[string]string{"account_deleting": "true", "retry_scheduled": "false"})
	}
	return errdef.ErrAccountDeletionRetryScheduled.WithCause(cleanupErr).WithMetadata(map[string]string{
		"account_deleting": "true",
		"retry_scheduled":  "true",
		"retry_count":      strconv.FormatUint(uint64(task.RetryCount), 10),
	})
}

// markDeletionFailed 只把仍为注销中的账号改为状态 2，零行时复核是否重复标记或已完成删除。
// 写入失败不能假称进入人工处理；正常账号和其他未知状态均不覆盖。
func (u *AccountDeletionWorkflow) markDeletionFailed(ctx context.Context, userID int64, cleanupErr error) error {
	changed, err := u.repo.MarkAccountDeletionFailed(ctx, userID)
	if err != nil {
		return errdef.ErrAccountDeletionFailureStateWriteFailed.WithCause(errors.Join(cleanupErr, err))
	}
	if changed {
		return errdef.ErrAccountDeletionFailed.WithCause(cleanupErr)
	}
	status, err := u.repo.GetUserStatus(ctx, userID)
	if errors.Is(err, errdef.ErrUserNotFoundByID) {
		return nil
	}
	if err != nil {
		return errdef.ErrAccountDeletionFailureStateWriteFailed.WithCause(err)
	}
	if status == UserStatusDeletionFailed {
		return errdef.ErrAccountDeletionFailed.WithCause(cleanupErr)
	}
	return errdef.ErrAccountDeletionFailureStateWriteFailed.WithCause(errdef.ErrAccountDeletionConflict)
}
