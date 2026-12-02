package biz

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"vw_user/internal/domain"
	"vw_user/internal/pkg/ecode/errdef"

	kerr "github.com/go-kratos/kratos/v2/errors"
)

// userInfoReadRepo 模拟资料读取，区分已硬删除作者和真实查询故障。
type userInfoReadRepo struct {
	UserInfoRepo                  // 本测试不使用的仓储操作。
	user         *domain.UserInfo // 仍存在的用户资料。
	err          error            // 查询返回的错误。
	userID       int64            // 实际查询的用户 ID。
}

// GetUserInfoByUserId 记录查询身份，不读取真实数据库。
func (r *userInfoReadRepo) GetUserInfoByUserId(ctx context.Context, userID int64) (*domain.UserInfo, error) {
	r.userID = userID
	return r.user, r.err
}

// TestGetUserinfoReadErrors 验证作者缺失错误保留，查询故障不冒充注销，无效 ID 不访问仓储。
func TestGetUserinfoReadErrors(t *testing.T) {
	for _, tc := range []struct {
		name string      // 测试场景。
		id   int64       // 目标用户 ID。
		err  error       // 仓储返回的错误。
		want *kerr.Error // 预期业务错误，nil 表示成功。
	}{
		{name: "正常用户", id: 7},
		{name: "作者已删除", id: 7, err: errdef.ErrUserNotFoundByID, want: errdef.ErrUserNotFoundByID},
		{name: "包装后的缺失错误", id: 7, err: fmt.Errorf("read: %w", errdef.ErrUserNotFoundByID), want: errdef.ErrUserNotFoundByID},
		{name: "查询故障", id: 7, err: errors.New("数据库不可用"), want: errdef.ErrGetUserInfoFailed},
		{name: "零ID", id: 0, want: errdef.ErrInvalidUserID},
		{name: "负数ID", id: -1, want: errdef.ErrInvalidUserID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &userInfoReadRepo{user: &domain.UserInfo{UserId: 7, Username: "作者"}, err: tc.err}
			u := NewUserInfoUsecase(r, nil, nil)
			got, err := u.GetUserinfo(context.Background(), tc.id)
			if tc.want == nil {
				if err != nil || got != r.user {
					t.Fatalf("正常资料被改变: %v %v", got, err)
				}
			} else {
				if kerr.Code(err) != int(tc.want.Code) || got != nil {
					t.Fatalf("错误分类不正确: %v，预期 %v", err, tc.want)
				}
				if tc.want != errdef.ErrGetUserInfoFailed && !errors.Is(err, tc.want) {
					t.Fatalf("缺失或参数错误被重新包装: %v", err)
				}
			}
			if tc.id <= 0 && r.userID != 0 {
				t.Fatal("无效 ID 仍访问仓储")
			}
			if tc.id > 0 && r.userID != tc.id {
				t.Fatal("查询身份丢失")
			}
		})
	}
}
