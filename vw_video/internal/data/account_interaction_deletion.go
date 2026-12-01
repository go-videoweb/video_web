package data

import "context"

// DeleteUserCommentLikes 用一条 SQL 硬删除本人全部评论点赞关系，不读取或修改评论及其点赞数。
// 沿用上下文事务；零行删除视为成功，数据库错误原样返回。
func (i *interactRepo) DeleteUserCommentLikes(ctx context.Context, userID int64) error {
	q := getQuery(ctx).UserCommentLike
	_, err := q.WithContext(ctx).Unscoped().Where(q.UserID.Eq(userID)).Delete()
	return err
}

// DeleteUserBarrageLikes 用一条 SQL 硬删除本人全部弹幕点赞关系，不读取或修改弹幕及其点赞数。
// 沿用上下文事务；零行删除视为成功，数据库错误原样返回。
func (i *interactRepo) DeleteUserBarrageLikes(ctx context.Context, userID int64) error {
	q := getQuery(ctx).UserBarrageLike
	_, err := q.WithContext(ctx).Unscoped().Where(q.UserID.Eq(userID)).Delete()
	return err
}

// DeleteUserVideoStatuses 硬删除本人全部视频状态，包含软删除记录和最近观看时间。
// 不回扣视频点赞数、收藏数或其他历史统计；事务由 biz 管理，零行删除也成功。
func (i *interactRepo) DeleteUserVideoStatuses(ctx context.Context, userID int64) error {
	q := getQuery(ctx).UserVideoStatus
	_, err := q.WithContext(ctx).Unscoped().Where(q.UserID.Eq(userID)).Delete()
	return err
}
