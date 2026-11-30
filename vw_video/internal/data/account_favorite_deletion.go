package data

import (
	"context"
	idv1 "vw_user/api/v1/identity"
)

// CheckUserDeleting 使用用户 RPC 校验注销状态，不持有本地事务或查询用户域表。
func (i *interactRepo) CheckUserDeleting(ctx context.Context, userID int64) error {
	_, err := i.data.identityClient.CheckUserDeleting(ctx, &idv1.CheckUserDeletingReq{UserId: userID})
	return err
}

// DeleteUserFavoriteRelations 用一条 SQL 硬删除本人的全部收藏关系，包含历史软删除记录。
// 不读取视频或修改其历史统计；零行删除也是成功，允许注销清理失败后重复执行。
// 事务由 biz 管理，删除失败时返回原数据库错误。
func (i *interactRepo) DeleteUserFavoriteRelations(ctx context.Context, userID int64) error {
	q := getQuery(ctx).FavoriteVideo
	_, err := q.WithContext(ctx).Unscoped().Where(q.UserID.Eq(userID)).Delete()
	return err
}
