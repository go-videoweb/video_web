package biz

import "context"

// CleanupUserFavorites 清理注销账号的全部收藏关系，保留视频历史统计。
// 输入：userID 必须为正数，事务外通过用户 RPC 确认账号已进入注销中。
// 输出：本地事务提交后才成功；重复执行允许无记录，不修改视频收藏数、热度或版本。
// 收藏夹元信息由用户服务在本方法成功后清理；个人视频状态留待后续注销步骤统一硬删除。
func (u *InteractUsecase) CleanupUserFavorites(ctx context.Context, userID int64) error {
	if userID <= 0 {
		return ErrInvalidInteractionIdentity
	}
	if err := u.repo.CheckUserDeleting(ctx, userID); err != nil {
		return err
	}
	return u.tx.WithTx(ctx, func(ctx context.Context) error {
		return u.repo.DeleteUserFavoriteRelations(ctx, userID)
	})
}
