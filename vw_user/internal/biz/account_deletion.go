package biz

import (
	"context"
	"strconv"
	"vw_user/internal/pkg/ecode/errdef"
)

// PrepareAccountDeletion 确认当前密码，将账号标记为注销中并清理登录态。
// 输入：userID 由后续注销入口的鉴权身份提供，password 为用户本次输入的当前密码。
// 应在关联数据清理事务之前调用，使注销状态先独立提交；本方法不删除业务数据或用户记录。
// 输出：已注销中的账号仍校验密码，再重试清理会话；Redis 失败时保留注销中状态，禁止恢复登录。
func (uc *UserIdentityUsecase) PrepareAccountDeletion(ctx context.Context, userID int64, password string) error {
	if userID <= 0 {
		return errdef.ErrInvalidUserID
	}
	if password == "" {
		return errdef.ErrUserPasswordEmpty
	}
	user, err := uc.identityRepo.GetUserForDeletion(ctx, userID)
	if err != nil {
		return err
	}
	if err := uc.identityRepo.CheckPassword(ctx, password, user.Password); err != nil {
		return err
	}

	switch user.Status {
	case UserStatusActive:
		// 密码校验发生在 SQL 更新之前；版本条件防止期间的改密或其他账号更新被忽略。
		if err := uc.identityRepo.MarkUserDeleting(ctx, userID, user.Version.Int64); err != nil {
			return err
		}
	case UserStatusDeleting:
		// 前次可能在 Redis 清理时失败，保留状态并允许可信调用方再次清理会话。
	case UserStatusDeletionFailed:
		return errdef.ErrAccountDeletionFailed
	default:
		return errdef.ErrUserAccountUnavailable
	}

	if err := uc.identityRepo.DeleteCachedAccessToken(ctx, strconv.FormatInt(userID, 10)); err != nil {
		// MySQL 已提交注销状态。第一步的账号校验仍会拒绝残留 token，不回滚成正常账号。
		return errdef.ErrAccountDeletionSessionInvalidationFailed.WithMetadata(map[string]string{"account_deleting": "true"})
	}
	return nil
}
