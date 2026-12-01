package biz

import (
	"context"
	"errors"
	"strconv"
	"util/dbutil/mysqlutil"
	"vw_user/internal/pkg/ecode/errdef"
)

// AccountDeletionUsecase 清理用户域剩余数据，并提供注销总流程最后使用的用户硬删除操作。
// 两个操作独立调用；关联数据及视频、文件未全部清理成功前，不得调用最终硬删除。
type AccountDeletionUsecase struct {
	repo  UserIdentityRepo      // 复用身份仓储，不在 data 层组织清理事务。
	tx    mysqlutil.Transaction // 等级和搜索历史共用的本地事务。
	files *FileUsecase          // 本实例的用户资源目录管理。
}

// NewAccountDeletionUsecase 装配剩余数据清理所需的仓储、事务和文件用例。
func NewAccountDeletionUsecase(repo UserIdentityRepo, tx mysqlutil.Transaction, files *FileUsecase) *AccountDeletionUsecase {
	return &AccountDeletionUsecase{repo: repo, tx: tx, files: files}
}

// CleanupUserAccountData 清理已进入注销状态的账号等级、搜索历史及本实例用户目录。
// SQL 在同一本地事务内提交，文件在提交后删除；文件失败保留注销中用户，可重复清理。
// 本方法不删除用户行，也不代替关注、收藏、视频和互动数据的清理。
func (u *AccountDeletionUsecase) CleanupUserAccountData(ctx context.Context, userID int64) error {
	if userID <= 0 {
		return errdef.ErrInvalidUserID
	}
	status, err := u.repo.GetUserStatus(ctx, userID)
	if err != nil {
		return err
	}
	if status != UserStatusDeleting {
		return errdef.ErrAccountDeletionNotReady
	}
	if err := u.tx.WithTx(ctx, func(ctx context.Context) error {
		if err := u.repo.DeleteUserLevel(ctx, userID); err != nil {
			return err
		}
		return u.repo.DeleteUserSearchHistory(ctx, userID)
	}); err != nil {
		return err
	}
	return u.files.cleanupUserFiles(ctx, userID)
}

// FinalizeAccountDeletion 由后续注销总流程在所有服务及本地文件清理成功后调用。
// 输入：userID 为已经完成前置确认的账号；本方法仅检查注销状态，不能判断其他清理是否完成。
// 先删除会话和登录经验缓存，再带注销状态条件硬删除用户，释放邮箱唯一键；任一失败停止处理。
// 用户已不存在表示最终删除已完成，重复调用成功；不得暴露为可跳过清理步骤的独立客户端入口。
func (u *AccountDeletionUsecase) FinalizeAccountDeletion(ctx context.Context, userID int64) error {
	if userID <= 0 {
		return errdef.ErrInvalidUserID
	}
	status, err := u.repo.GetUserStatus(ctx, userID)
	if errors.Is(err, errdef.ErrUserNotFoundByID) {
		return nil
	}
	if err != nil {
		return err
	}
	if status != UserStatusDeleting {
		return errdef.ErrAccountDeletionNotReady
	}
	if err := u.repo.DeleteCachedAccessToken(ctx, strconv.FormatInt(userID, 10)); err != nil {
		return errdef.ErrAccountDeletionSessionInvalidationFailed.WithCause(err)
	}
	if err := u.repo.DeleteLoginRewardCache(ctx, userID); err != nil {
		return err
	}
	deleted, err := u.repo.DeleteDeletingUser(ctx, userID)
	if err != nil {
		return err
	}
	if deleted {
		return nil
	}
	// 另一轮重试可能已完成删除；只有确实不存在时，才能把零行当作幂等成功。
	if _, err := u.repo.GetUserStatus(ctx, userID); errors.Is(err, errdef.ErrUserNotFoundByID) {
		return nil
	} else if err != nil {
		return err
	}
	return errdef.ErrAccountDeletionConflict
}
