package biz

import (
	"context"
	"errors"
	"testing"
	"time"
	"vw_user/internal/domain"
	"vw_user/internal/pkg/ecode/errdef"
)

// statusIdentityRepo 记录账号校验、密码校验、经验和缓存的实际调用。
type statusIdentityRepo struct {
	UserIdentityRepo       // 本测试未使用的身份操作。
	status           int64 // 当前数据库状态。
	err              error // 状态读取错误。
	passwordErr      error // 密码校验错误。
	userID           int64 // 实际查询状态的用户 ID。
	reads            int   // 状态查询次数。
	expCalls         int   // 登录经验写入次数。
	cacheCalls       int   // 登录态缓存写入次数。
}

// GetUserStatus 模拟从数据库读取账号状态。
func (r *statusIdentityRepo) GetUserStatus(_ context.Context, userID int64) (int64, error) {
	r.reads++
	r.userID = userID
	return r.status, r.err
}

// CheckPassword 模拟密码校验，错误时不应继续读取账号状态。
func (r *statusIdentityRepo) CheckPassword(context.Context, string, string) error {
	return r.passwordErr
}

// AddExpForLogin 记录成功登录后的经验更新。
func (r *statusIdentityRepo) AddExpForLogin(context.Context, int64) error {
	r.expCalls++
	return nil
}

// CacheAccessToken 记录校验成功后的缓存写入。
func (r *statusIdentityRepo) CacheAccessToken(context.Context, string, string, time.Duration) error {
	r.cacheCalls++
	return nil
}

// statusInfoRepo 仅提供登录需要的账号身份。
type statusInfoRepo struct {
	UserInfoRepo // 未使用的用户资料操作。
}

// GetUserInfoByUsername 返回用于登录状态校验的固定身份。
func (*statusInfoRepo) GetUserInfoByUsername(context.Context, string) (*domain.UserInfo, error) {
	return &domain.UserInfo{UserId: 7, Username: "viewer"}, nil
}

// TestCheckUserActive 验证正常、注销中、未知、缺失账号及数据库故障的处理。
func TestCheckUserActive(t *testing.T) {
	failure := errors.New("database unavailable")
	for _, tc := range []struct {
		name   string // 测试场景。
		id     int64  // 输入用户 ID。
		status int64  // 仓储返回状态。
		err    error  // 仓储读取错误。
		want   error  // 预期错误。
		reads  int    // 预期读取次数。
	}{
		{name: "active", id: 7, status: UserStatusActive, reads: 1},
		{name: "deleting", id: 7, status: UserStatusDeleting, reads: 1, want: errdef.ErrUserAccountUnavailable},
		{name: "deletion failed", id: 7, status: UserStatusDeletionFailed, reads: 1, want: errdef.ErrUserAccountUnavailable},
		{name: "unknown status", id: 7, status: 9, reads: 1, want: errdef.ErrUserAccountUnavailable},
		{name: "missing", id: 7, err: errdef.ErrUserNotFoundByID, reads: 1, want: errdef.ErrUserNotFoundByID},
		{name: "database failure", id: 7, err: failure, reads: 1, want: failure},
		{name: "zero ID", want: errdef.ErrInvalidUserID},
		{name: "negative ID", id: -1, want: errdef.ErrInvalidUserID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &statusIdentityRepo{status: tc.status, err: tc.err}
			uc := &UserIdentityUsecase{identityRepo: repo}
			if err := uc.CheckUserActive(context.Background(), tc.id); !errors.Is(err, tc.want) {
				t.Fatalf("账号校验错误: %v，预期 %v", err, tc.want)
			}
			if repo.reads != tc.reads {
				t.Fatalf("状态查询次数: %d，预期 %d", repo.reads, tc.reads)
			}
		})
	}
}

// TestLoginAccountStatus 验证注销中、缺失及查询故障不会增加经验，密码失败也不会继续查询状态。
func TestLoginAccountStatus(t *testing.T) {
	failure := errors.New("database unavailable")
	for _, tc := range []struct {
		name        string // 测试场景。
		status      int64  // 数据库状态。
		err         error  // 状态读取错误。
		passwordErr error  // 密码校验错误。
		want        error  // 预期登录错误。
		expCalls    int    // 预期经验写入次数。
	}{
		{name: "active", expCalls: 1},
		{name: "deleting", status: UserStatusDeleting, want: errdef.ErrUserAccountUnavailable},
		{name: "missing", err: errdef.ErrUserNotFoundByID, want: errdef.ErrUserNotFoundByID},
		{name: "database failure", err: failure, want: failure},
		{name: "wrong password", passwordErr: errdef.ErrUserPasswordError, want: errdef.ErrUserPasswordError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &statusIdentityRepo{status: tc.status, err: tc.err, passwordErr: tc.passwordErr}
			uc := &UserIdentityUsecase{identityRepo: repo, infoRepo: &statusInfoRepo{}}
			resp, err := uc.Login(context.Background(), "viewer", "password")
			if !errors.Is(err, tc.want) || repo.expCalls != tc.expCalls {
				t.Fatalf("登录结果错误: %v，经验写入次数 %d", err, repo.expCalls)
			}
			if tc.want != nil && resp != nil {
				t.Fatal("登录失败仍返回身份")
			}
			if tc.passwordErr != nil && repo.reads != 0 {
				t.Fatal("密码错误后仍查询状态")
			}
		})
	}
}

// TestCacheAccessTokenAccountStatus 验证建立会话前再次检查账号，失败时不写入 Redis。
func TestCacheAccessTokenAccountStatus(t *testing.T) {
	failure := errors.New("database unavailable")
	for _, tc := range []struct {
		name       string // 测试场景。
		id         string // 字符串形式用户 ID。
		status     int64  // 数据库状态。
		err        error  // 状态读取错误。
		want       error  // 预期错误。
		cacheCalls int    // 预期缓存写入次数。
	}{
		{name: "active", id: "7", cacheCalls: 1},
		{name: "deleting", id: "7", status: UserStatusDeleting, want: errdef.ErrUserAccountUnavailable},
		{name: "missing", id: "7", err: errdef.ErrUserNotFoundByID, want: errdef.ErrUserNotFoundByID},
		{name: "database failure", id: "7", err: failure, want: failure},
		{name: "invalid ID", id: "invalid", want: errdef.ErrInvalidUserID},
		{name: "zero ID", id: "0", want: errdef.ErrInvalidUserID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &statusIdentityRepo{status: tc.status, err: tc.err}
			uc := &UserIdentityUsecase{identityRepo: repo}
			err := uc.CacheAccessToken(context.Background(), tc.id, "token", time.Hour)
			if !errors.Is(err, tc.want) || repo.cacheCalls != tc.cacheCalls {
				t.Fatalf("缓存结果错误: %v，写入次数 %d", err, repo.cacheCalls)
			}
		})
	}
}
