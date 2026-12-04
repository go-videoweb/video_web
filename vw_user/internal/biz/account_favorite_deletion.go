package biz

import (
	"context"
	"vw_user/internal/pkg/ecode/errdef"
)

// VideoAccountDeletionRepo 是用户服务请求视频侧注销清理的边界，不直接访问视频域表。
type VideoAccountDeletionRepo interface {
	// CleanupUserFavorites 清理指定注销账号的收藏关系，个人视频状态留待后续统一删除。
	CleanupUserFavorites(ctx context.Context, userID int64) error
	// CleanupUserInteractions 删除个人互动记录，保留内容的历史统计。
	CleanupUserInteractions(ctx context.Context, userID int64) error
	// CleanupUserVideos 删除本人视频及其关联记录、本地媒体文件。
	CleanupUserVideos(ctx context.Context, userID int64) error
}

// CleanupUserFavoriteData 先请求视频服务清理收藏，再以本地事务删除用户收藏夹元信息。
// 输入：userID 必须为正数且已进入注销中；该状态由前置注销用例独立提交。
// 输出：视频 RPC 失败时保留收藏夹；本地事务失败时可重新执行，视频侧清理不修改历史统计。
// RPC 不放入 MySQL 事务，不承诺两个服务一起回滚；此方法不删除用户记录或其他关联数据。
func (uc *FavoritesUsecase) CleanupUserFavoriteData(ctx context.Context, userID int64) error {
	if userID <= 0 {
		return errdef.ErrInvalidUserID
	}
	status, err := uc.identityRepo.GetUserStatus(ctx, userID)
	if err != nil {
		return err
	}
	if status != UserStatusDeleting {
		return errdef.ErrAccountDeletionNotReady
	}
	if err := uc.videoRepo.CleanupUserFavorites(ctx, userID); err != nil {
		return err
	}
	return uc.tx.WithTx(ctx, func(ctx context.Context) error {
		return uc.repo.DeleteUserFavorites(ctx, userID)
	})
}
