package data

import (
	"context"
	"errors"
	"gorm.io/gen/field"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"vw_user/internal/data/dal/model"
	"vw_user/internal/pkg/ecode/errdef"
)

// LockUserForFollowDeletion 锁定待清理账号，复用正常关注写入使用的用户行作为协调入口。
// 仅读取状态和关注数量，是否允许清理由 biz 判断；不存在或软删除返回用户不存在。
func (r *followRepo) LockUserForFollowDeletion(ctx context.Context, userID int64) (*model.User, error) {
	q := getQuery(ctx).User
	row, err := q.WithContext(ctx).Select(q.UserID, q.Status, q.CntFollows).
		Where(q.UserID.Eq(userID)).Clauses(clause.Locking{Strength: "UPDATE"}).First()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errdef.ErrUserNotFoundByID
	}
	return row, err
}

// GetFollowRelationsForDeletion 锁定该用户参与的本批双向关注，由 biz 区分哪些关系需要扣减计数。
// 每批从剩余数据的开头读取，删除后继续读取下一批，不使用会随删除而跳过数据的 OFFSET。
func (r *followRepo) GetFollowRelationsForDeletion(ctx context.Context, userID int64, size int) ([]*model.UserFollow, error) {
	q := getQuery(ctx).UserFollow
	return q.WithContext(ctx).Unscoped().Select(q.UserID, q.FollowUserID, q.DeletedAt).
		Where(q.UserID.Eq(userID)).Or(q.FollowUserID.Eq(userID)).Order(q.UserID, q.FollowUserID).Limit(size).
		Clauses(clause.Locking{Strength: "UPDATE"}).Find()
}

// GetExistingFollowOwners 只读取本批仍存在的有效用户 ID，不加载资料或逐个查询用户。
func (r *followRepo) GetExistingFollowOwners(ctx context.Context, ids []int64) ([]int64, error) {
	result := make([]int64, 0)
	if len(ids) == 0 {
		return result, nil
	}
	q := getQuery(ctx).User
	err := q.WithContext(ctx).Where(q.UserID.In(ids...)).Order(q.UserID).Pluck(q.UserID, &result)
	return result, err
}

// DecreaseFollowingCounts 原子扣减本批用户的关注数并递增版本，拒绝下溢或未命中全部目标。
// 本批每个用户最多有一条对注销账号的有效关注，由 user_follows 联合主键保证。
func (r *followRepo) DecreaseFollowingCounts(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	q := getQuery(ctx).User
	result, err := q.WithContext(ctx).Where(q.UserID.In(ids...), q.CntFollows.Gte(1)).UpdateSimple(
		q.CntFollows.Sub(1), field.NewInt64(q.TableName(), "version").Add(1),
	)
	if err != nil {
		return err
	}
	if result.RowsAffected != int64(len(ids)) {
		return errdef.ErrFollowWriteConflict
	}
	return nil
}

// DeleteUserFanRows 清除双向粉丝记录，不维护已移除的用户粉丝计数字段。
func (r *followRepo) DeleteUserFanRows(ctx context.Context, userID int64) error {
	q := getQuery(ctx).UserFan
	_, err := q.WithContext(ctx).Unscoped().Where(q.UserID.Eq(userID)).Or(q.FollowerID.Eq(userID)).Delete()
	return err
}
