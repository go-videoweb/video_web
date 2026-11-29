package data

import (
	"context"
	"errors"
	"gorm.io/gen/field"
	"gorm.io/gorm"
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
