package data

import (
	"context"
	idv1 "vw_user/api/v1/identity"
	"vw_video/internal/pkg/ecode/errdef"
)

// CheckUserActive 媒体写入前确认账号正常，不直接读取用户域表。
func (v *videoInfoRepo) CheckUserActive(ctx context.Context, userID int64) error {
	_, err := v.data.identityClient.CheckUserActive(ctx, &idv1.CheckUserActiveReq{UserId: userID})
	return err
}

// GetOwnedVideoIDs 查询全部本人视频，包含软删除、上传未完成记录，不读取评论或用户表。
func (i *interactRepo) GetOwnedVideoIDs(ctx context.Context, userID int64) ([]int64, error) {
	result := make([]int64, 0)
	q := getQuery(ctx).Video
	err := q.WithContext(ctx).Unscoped().Where(q.PublisherID.Eq(userID)).Order(q.VideoID).Pluck(q.VideoID, &result)
	return result, err
}

// DeleteVideoFavorites 按目标视频 ID 用一条 SQL 硬删除收藏关系，空集合不执行 SQL。
// 事务由 biz 管理；不回扣仍保留内容的统计。
func (i *interactRepo) DeleteVideoFavorites(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	q := getQuery(ctx).FavoriteVideo
	_, err := q.WithContext(ctx).Unscoped().Where(q.VideoID.In(ids...)).Delete()
	return err
}

// DeleteVideoStatuses 按目标视频 ID 用一条 SQL 硬删除个人状态，空集合不执行 SQL。
// 事务由 biz 管理；不回扣仍保留内容的统计。
func (i *interactRepo) DeleteVideoStatuses(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	q := getQuery(ctx).UserVideoStatus
	_, err := q.WithContext(ctx).Unscoped().Where(q.VideoID.In(ids...)).Delete()
	return err
}

// DeleteVideoCommentLikes 按目标视频 ID 用一条 SQL 硬删除评论点赞关系，空集合不执行 SQL。
// 事务由 biz 管理；不回扣仍保留内容的统计。
func (i *interactRepo) DeleteVideoCommentLikes(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	q := getQuery(ctx).UserCommentLike
	_, err := q.WithContext(ctx).Unscoped().Where(q.VideoID.In(ids...)).Delete()
	return err
}

// DeleteVideoBarrageLikes 按目标视频 ID 用一条 SQL 硬删除弹幕点赞关系，空集合不执行 SQL。
// 事务由 biz 管理；不回扣仍保留内容的统计。
func (i *interactRepo) DeleteVideoBarrageLikes(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	q := getQuery(ctx).UserBarrageLike
	_, err := q.WithContext(ctx).Unscoped().Where(q.VideoID.In(ids...)).Delete()
	return err
}

// DeleteVideoBarrages 按目标视频 ID 用一条 SQL 硬删除弹幕，空集合不执行 SQL。
// 事务由 biz 管理；不回扣仍保留内容的统计。
func (i *interactRepo) DeleteVideoBarrages(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	q := getQuery(ctx).Barrage
	_, err := q.WithContext(ctx).Unscoped().Where(q.VideoID.In(ids...)).Delete()
	return err
}

// DeleteVideoUploadStatuses 按目标视频 ID 用一条 SQL 硬删除上传状态，空集合不执行 SQL。
// 事务由 biz 管理；不回扣仍保留内容的统计。
func (i *interactRepo) DeleteVideoUploadStatuses(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	q := getQuery(ctx).VideoUploadStatus
	_, err := q.WithContext(ctx).Unscoped().Where(q.VideoID.In(ids...)).Delete()
	return err
}

// DeleteOwnedVideos 同时按发布者及本次视频 ID 硬删除，数量不符时由 biz 回滚。
func (i *interactRepo) DeleteOwnedVideos(ctx context.Context, userID int64, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	q := getQuery(ctx).Video
	result, err := q.WithContext(ctx).Unscoped().Where(q.PublisherID.Eq(userID), q.VideoID.In(ids...)).Delete()
	if err != nil {
		return err
	}
	if result.RowsAffected != int64(len(ids)) {
		return errdef.ErrVideoChanged
	}
	return nil
}

// DeleteVideoComments 用一条 SQL 硬删除目标视频下的全部主评论及回复，包含历史软删除记录。
// 仅按本次删除的视频 ID 筛选，不按评论发布者删除，保留注销用户在其他视频下的评论。
func (i *interactRepo) DeleteVideoComments(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	q := getQuery(ctx).Comment
	_, err := q.WithContext(ctx).Unscoped().Where(q.VideoID.In(ids...)).Delete()
	return err
}
