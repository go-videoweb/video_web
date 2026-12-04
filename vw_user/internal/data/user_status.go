package data

import (
	"context"
	"errors"
	"gorm.io/gorm"
	"vw_user/internal/pkg/ecode/errdef"
)

// GetUserStatus 通过统一查询入口读取账号状态，不加载资料或统计粉丝数量。
// 输入：ctx 可携带本地事务；userID 为待校验用户 ID。
// 输出：有效用户的状态；硬删除或软删除用户均返回用户不存在，其他 SQL 错误原样返回。
func (u *userIdentityRepo) GetUserStatus(ctx context.Context, userID int64) (int64, error) {
	user := getQuery(ctx).User
	row, err := user.WithContext(ctx).Select(user.Status).Where(user.UserID.Eq(userID)).First()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, errdef.ErrUserNotFoundByID
	}
	if err != nil {
		return 0, err
	}
	return row.Status, nil
}
