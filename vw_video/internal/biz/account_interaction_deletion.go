package biz

import "context"

// CleanupUserInteractions 清理注销账号的评论点赞、弹幕点赞及全部个人视频状态。
// 输入：userID 必须为正数，事务外通过用户 RPC 确认账号已进入注销中。
// 输出：三个表的硬删除同事务提交；任一失败均返回错误，允许无记录及重复执行。
// 保留视频、评论和弹幕内容及其历史统计，收藏关系由独立的收藏清理步骤处理。
func (u *InteractUsecase) CleanupUserInteractions(ctx context.Context, userID int64) error {
	if userID <= 0 {
		return ErrInvalidInteractionIdentity
	}
	if err := u.repo.CheckUserDeleting(ctx, userID); err != nil {
		return err
	}
	return u.tx.WithTx(ctx, func(ctx context.Context) error {
		if err := u.repo.DeleteUserCommentLikes(ctx, userID); err != nil {
			return err
		}
		if err := u.repo.DeleteUserBarrageLikes(ctx, userID); err != nil {
			return err
		}
		return u.repo.DeleteUserVideoStatuses(ctx, userID)
	})
}
