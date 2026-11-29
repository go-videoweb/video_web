package biz

import (
	"context"
	"vw_user/internal/pkg/ecode/errdef"
)

const (
	// UserStatusActive 表示账号正常，可以登录和使用受保护接口。
	UserStatusActive int64 = 0
	// UserStatusDeleting 表示账号正在注销，清理完成后将硬删除用户记录。
	UserStatusDeleting int64 = 1
)

// CheckUserActive 校验用户存在且处于正常状态，数据库故障原样返回。
// 输入：userID 必须为正数；本方法不修改账号或登录态。
// 输出：注销中及未知状态均拒绝，不将查询失败当作正常账号。
func (uc *UserIdentityUsecase) CheckUserActive(ctx context.Context, userID int64) error {
	if userID <= 0 {
		return errdef.ErrInvalidUserID
	}
	status, err := uc.identityRepo.GetUserStatus(ctx, userID)
	if err != nil {
		return err
	}
	if status != UserStatusActive {
		return errdef.ErrUserAccountUnavailable
	}
	return nil
}
