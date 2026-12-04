package data

import (
	"context"
	"errors"
	"gorm.io/gen/field"
	"gorm.io/gorm"
	"strconv"
	"vw_user/internal/biz"
	"vw_user/internal/data/dal/model"
	"vw_user/internal/pkg/ecode/errdef"
)

// GetUserForDeletion 读取注销确认需要的字段，沿用上下文查询连接，不查询粉丝或其他关联数据。
// 输入：userID 为待注销账号；输出：账号确认信息，不存在或已软删除时返回用户不存在错误。
func (u *userIdentityRepo) GetUserForDeletion(ctx context.Context, userID int64) (*model.User, error) {
	user := getQuery(ctx).User
	row, err := user.WithContext(ctx).Select(user.UserID, user.Password, user.Status, user.Version).
		Where(user.UserID.Eq(userID)).First()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errdef.ErrUserNotFoundByID
	}
	return row, err
}

// MarkUserDeleting 原子更新正常账号的状态和版本，不删除记录或管理事务。
// 输入：version 为确认密码时读取的版本；只有同一有效用户的状态和版本仍匹配时才更新。
// 输出：零行或异常行数返回冲突，数据库错误原样返回，调用方不得继续清理会话。
func (u *userIdentityRepo) MarkUserDeleting(ctx context.Context, userID, version int64) error {
	user := getQuery(ctx).User
	versionField := field.NewInt64(user.TableName(), "version")
	result, err := user.WithContext(ctx).Where(
		user.UserID.Eq(userID), user.Status.Eq(biz.UserStatusActive), versionField.Eq(version),
	).UpdateSimple(user.Status.Value(biz.UserStatusDeleting), versionField.Add(1))
	if err != nil {
		return err
	}
	if result.RowsAffected != 1 {
		return errdef.ErrAccountDeletionConflict
	}
	return nil
}

// DeleteUserLevel 按用户 ID 单次硬删除等级记录，沿用调用方事务，不存在时成功。
func (u *userIdentityRepo) DeleteUserLevel(ctx context.Context, userID int64) error {
	level := getQuery(ctx).UserLevel
	_, err := level.WithContext(ctx).Unscoped().Where(level.UserID.Eq(userID)).Delete()
	return err
}

// DeleteUserSearchHistory 一条 SQL 硬删除本用户的全部搜索历史，包括软删除记录。
func (u *userIdentityRepo) DeleteUserSearchHistory(ctx context.Context, userID int64) error {
	history := getQuery(ctx).UserSearchHistory
	_, err := history.WithContext(ctx).Unscoped().Where(history.UserID.Eq(userID)).Delete()
	return err
}

// DeleteLoginRewardCache 清理登录经验发放标记，键与 AddExpForLogin 保持一致。
// 单独执行 DEL，避免与会话键合并后触发 Redis Cluster 跨槽错误；不存在时成功。
func (u *userIdentityRepo) DeleteLoginRewardCache(ctx context.Context, userID int64) error {
	return u.data.redis.Del(ctx, strconv.FormatInt(userID, 10)+login).Err()
}

// DeleteDeletingUser 按用户 ID 和注销状态单次硬删除用户，不清理关联数据或开启事务。
// 返回 false 表示零行，交由业务层区分已删除与状态冲突；异常行数不得报告成功。
func (u *userIdentityRepo) DeleteDeletingUser(ctx context.Context, userID int64) (bool, error) {
	user := getQuery(ctx).User
	result, err := user.WithContext(ctx).Unscoped().Where(
		user.UserID.Eq(userID), user.Status.Eq(biz.UserStatusDeleting),
	).Delete()
	if err != nil {
		return false, err
	}
	if result.RowsAffected > 1 {
		return false, errdef.ErrAccountDeletionConflict
	}
	return result.RowsAffected == 1, nil
}

// MarkAccountDeletionFailed 按用户 ID 和注销中状态更新失败状态及版本，不覆盖正常或已失败账号。
// 零行由 biz 区分已删除、重复标记及状态冲突；不在仓储内开启事务。
func (u *userIdentityRepo) MarkAccountDeletionFailed(ctx context.Context, userID int64) (bool, error) {
	user := getQuery(ctx).User
	result, err := user.WithContext(ctx).Where(
		user.UserID.Eq(userID), user.Status.Eq(biz.UserStatusDeleting),
	).UpdateSimple(user.Status.Value(biz.UserStatusDeletionFailed), field.NewInt64(user.TableName(), "version").Add(1))
	if err != nil {
		return false, err
	}
	if result.RowsAffected > 1 {
		return false, errdef.ErrAccountDeletionConflict
	}
	return result.RowsAffected == 1, nil
}
