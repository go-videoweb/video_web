package biz

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"testing"

	kerr "github.com/go-kratos/kratos/v2/errors"
	"golang.org/x/crypto/bcrypt"
	"vw_user/internal/data/dal/model"
	"vw_user/internal/pkg/ecode/errdef"
)

// deletionIdentityRepo 模拟独立提交的用户状态和 Redis 登录态，校验失败顺序及重试行为。
type deletionIdentityRepo struct {
	UserIdentityRepo            // 本测试不调用的身份操作。
	user             model.User // 已提交的用户数据。
	readErr          error      // 用户读取故障。
	markErr          error      // 更新状态故障。
	cacheErr         error      // 清理会话故障。
	changeVersion    bool       // 模拟密码校验期间账号被更新。
	calls            []string   // 各阶段的调用顺序。
}

// GetUserForDeletion 返回独立快照，防止后续并发更新改变已经读取的版本。
func (r *deletionIdentityRepo) GetUserForDeletion(_ context.Context, userID int64) (*model.User, error) {
	r.calls = append(r.calls, "read")
	if userID != r.user.UserID {
		return nil, errdef.ErrUserNotFoundByID
	}
	row := r.user
	return &row, r.readErr
}

// CheckPassword 使用实际 bcrypt 校验，成功后可模拟另一个请求修改账号版本。
func (r *deletionIdentityRepo) CheckPassword(_ context.Context, password, hashedPassword string) error {
	r.calls = append(r.calls, "password")
	if err := bcrypt.CompareHashAndPassword([]byte(hashedPassword), []byte(password)); err != nil {
		return errdef.ErrUserPasswordError
	}
	if r.changeVersion {
		r.user.Version.Int64++
	}
	return nil
}

// MarkUserDeleting 模拟带身份、状态和版本条件的单次原子更新。
func (r *deletionIdentityRepo) MarkUserDeleting(_ context.Context, userID, version int64) error {
	r.calls = append(r.calls, "mark")
	if r.markErr != nil {
		return r.markErr
	}
	if userID != r.user.UserID || version != r.user.Version.Int64 {
		return errdef.ErrAccountDeletionConflict
	}
	if r.user.Status != UserStatusActive {
		return errdef.ErrAccountDeletionConflict
	}
	r.user.Status = UserStatusDeleting
	r.user.Version.Int64++
	return nil
}

// DeleteCachedAccessToken 确认状态已提交且会话键属于同一个用户。
func (r *deletionIdentityRepo) DeleteCachedAccessToken(_ context.Context, userID string) error {
	r.calls = append(r.calls, "cache")
	if r.user.Status != UserStatusDeleting || userID != strconv.FormatInt(r.user.UserID, 10) {
		return errors.New("状态提交前或使用错误身份清理会话")
	}
	return r.cacheErr
}

// TestPrepareAccountDeletion 验证密码确认、版本冲突、未知状态及部分失败不越过必要阶段。
func TestPrepareAccountDeletion(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("current-password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	failure := errors.New("dependency unavailable")
	for _, tc := range []struct {
		name          string   // 测试场景。
		status        int64    // 已提交的初始状态。
		wrongPassword bool     // 是否输入错误密码。
		readErr       error    // 用户读取错误。
		markErr       error    // 状态写入错误。
		cacheErr      error    // 会话清理错误。
		changeVersion bool     // 是否模拟校验期间账号变化。
		want          error    // 预期业务错误。
		wantStatus    int64    // 调用结束后应保留的数据库状态。
		wantCalls     []string // 应当执行的阶段顺序。
	}{
		{name: "active", wantStatus: UserStatusDeleting, wantCalls: []string{"read", "password", "mark", "cache"}},
		{name: "already deleting", status: UserStatusDeleting, wantStatus: UserStatusDeleting, wantCalls: []string{"read", "password", "cache"}},
		{name: "failed requires manual intervention", status: UserStatusDeletionFailed, want: errdef.ErrAccountDeletionFailed, wantStatus: UserStatusDeletionFailed, wantCalls: []string{"read", "password"}},
		{name: "wrong password", wrongPassword: true, want: errdef.ErrUserPasswordError, wantCalls: []string{"read", "password"}},
		{name: "deleting still requires password", status: UserStatusDeleting, wrongPassword: true, want: errdef.ErrUserPasswordError, wantStatus: UserStatusDeleting, wantCalls: []string{"read", "password"}},
		{name: "missing user", readErr: errdef.ErrUserNotFoundByID, want: errdef.ErrUserNotFoundByID, wantCalls: []string{"read"}},
		{name: "read failure", readErr: failure, want: failure, wantCalls: []string{"read"}},
		{name: "unknown status", status: 9, want: errdef.ErrUserAccountUnavailable, wantStatus: 9, wantCalls: []string{"read", "password"}},
		{name: "update failure", markErr: failure, want: failure, wantCalls: []string{"read", "password", "mark"}},
		{name: "update conflict", markErr: errdef.ErrAccountDeletionConflict, want: errdef.ErrAccountDeletionConflict, wantCalls: []string{"read", "password", "mark"}},
		{name: "account changed during password check", changeVersion: true, want: errdef.ErrAccountDeletionConflict, wantCalls: []string{"read", "password", "mark"}},
		{name: "cache failure preserves deleting", cacheErr: failure, want: errdef.ErrAccountDeletionSessionInvalidationFailed, wantStatus: UserStatusDeleting, wantCalls: []string{"read", "password", "mark", "cache"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &deletionIdentityRepo{
				user:    model.User{UserID: 7, Password: string(hash), Status: tc.status},
				readErr: tc.readErr, markErr: tc.markErr, cacheErr: tc.cacheErr, changeVersion: tc.changeVersion,
			}
			repo.user.Version.Int64, repo.user.Version.Valid = 3, true
			password := "current-password"
			if tc.wrongPassword {
				password = "wrong-password"
			}
			err := (&UserIdentityUsecase{identityRepo: repo}).PrepareAccountDeletion(context.Background(), 7, password)
			if !errors.Is(err, tc.want) {
				t.Fatalf("注销准备错误: %v，预期 %v", err, tc.want)
			}
			if repo.user.Status != tc.wantStatus || !reflect.DeepEqual(repo.calls, tc.wantCalls) {
				t.Fatalf("状态或调用顺序错误: %d %v", repo.user.Status, repo.calls)
			}
			if tc.cacheErr != nil && kerr.FromError(err).Metadata["account_deleting"] != "true" {
				t.Fatal("未向调用方说明账号已进入注销中")
			}
		})
	}
}

// TestPrepareAccountDeletionRetry 验证 Redis 故障后重试只清理会话，不重复更新状态和版本。
func TestPrepareAccountDeletionRetry(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("current-password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	repo := &deletionIdentityRepo{user: model.User{UserID: 7, Password: string(hash)}, cacheErr: errors.New("redis unavailable")}
	repo.user.Version.Int64, repo.user.Version.Valid = 3, true
	uc := &UserIdentityUsecase{identityRepo: repo}
	if err := uc.PrepareAccountDeletion(context.Background(), 7, "current-password"); !errors.Is(err, errdef.ErrAccountDeletionSessionInvalidationFailed) {
		t.Fatalf("未返回会话清理失败: %v", err)
	}
	repo.cacheErr = nil
	repo.calls = nil
	if err := uc.PrepareAccountDeletion(context.Background(), 7, "current-password"); err != nil {
		t.Fatal(err)
	}
	if repo.user.Version.Int64 != 4 || !reflect.DeepEqual(repo.calls, []string{"read", "password", "cache"}) {
		t.Fatalf("重试重复修改状态或版本: %d %v", repo.user.Version.Int64, repo.calls)
	}
}

// TestPrepareAccountDeletionInput 验证无效身份和空密码在读取数据库之前被拒绝。
func TestPrepareAccountDeletionInput(t *testing.T) {
	for _, tc := range []struct {
		id       int64  // 输入的用户 ID。
		password string // 输入的当前密码。
		want     error  // 预期校验错误。
	}{
		{id: 0, password: "password", want: errdef.ErrInvalidUserID},
		{id: -1, password: "password", want: errdef.ErrInvalidUserID},
		{id: 7, want: errdef.ErrUserPasswordEmpty},
	} {
		repo := &deletionIdentityRepo{}
		err := (&UserIdentityUsecase{identityRepo: repo}).PrepareAccountDeletion(context.Background(), tc.id, tc.password)
		if !errors.Is(err, tc.want) || len(repo.calls) != 0 {
			t.Fatalf("输入未提前拒绝: %v %v", err, repo.calls)
		}
	}
}
