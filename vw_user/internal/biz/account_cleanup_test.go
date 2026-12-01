package biz

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"vw_user/internal/pkg/ecode/errdef"
)

// accountCleanupTxKey 标记业务事务，验证 SQL 方法使用回调提供的 ctx。
type accountCleanupTxKey struct{}

// accountCleanupMemory 模拟等级、历史和用户行，事务失败时恢复尚未提交的清理结果。
type accountCleanupMemory struct {
	UserIdentityRepo          // 不使用的身份方法。
	status           int64    // 当前账号状态。
	missing          bool     // 用户是否已被硬删除。
	level, history   bool     // 剩余用户域记录。
	fail             string   // 注入失败的步骤。
	calls            []string // 最终删除的步骤顺序。
	zeroDelete       bool     // 模拟零行且用户仍存在。
}

// GetUserStatus 校验本批只访问目标用户，支持用户已不存在的幂等场景。
func (r *accountCleanupMemory) GetUserStatus(ctx context.Context, userID int64) (int64, error) {
	if userID != 7 {
		return 0, errdef.ErrInvalidUserID
	}
	if r.missing {
		return 0, errdef.ErrUserNotFoundByID
	}
	return r.status, nil
}

// WithTx 模拟回滚和提交失败，不将文件操作纳入事务。
func (r *accountCleanupMemory) WithTx(ctx context.Context, fn func(context.Context) error) error {
	level, history := r.level, r.history
	err := fn(context.WithValue(ctx, accountCleanupTxKey{}, r))
	if err == nil && r.fail == "commit" {
		err = errors.New("commit failed")
	}
	if err != nil {
		r.level, r.history = level, history
	}
	return err
}

// DeleteUserLevel 只接受业务事务上下文，支持首条 SQL 失败。
func (r *accountCleanupMemory) DeleteUserLevel(ctx context.Context, userID int64) error {
	if ctx.Value(accountCleanupTxKey{}) != r || userID != 7 {
		return errors.New("等级清理未使用目标用户的事务")
	}
	if r.fail == "level" {
		return errors.New("level failed")
	}
	r.level = false
	return nil
}

// DeleteUserSearchHistory 只接受业务事务上下文，支持第二条 SQL 失败。
func (r *accountCleanupMemory) DeleteUserSearchHistory(ctx context.Context, userID int64) error {
	if ctx.Value(accountCleanupTxKey{}) != r || userID != 7 {
		return errors.New("历史清理未使用目标用户的事务")
	}
	if r.fail == "history" {
		return errors.New("history failed")
	}
	r.history = false
	return nil
}

// DeleteCachedAccessToken 记录清理顺序并验证真实会话键格式。
func (r *accountCleanupMemory) DeleteCachedAccessToken(ctx context.Context, userID string) error {
	r.calls = append(r.calls, "session")
	if userID != "7" || r.fail == "session" {
		return errors.New("session failed")
	}
	return nil
}

// DeleteLoginRewardCache 模拟登录经验缓存失败，失败时不能硬删除用户。
func (r *accountCleanupMemory) DeleteLoginRewardCache(ctx context.Context, userID int64) error {
	r.calls = append(r.calls, "reward")
	if userID != 7 || r.fail == "reward" {
		return errors.New("reward failed")
	}
	return nil
}

// DeleteDeletingUser 模拟带注销状态条件的最终删除及 SQL 失败。
func (r *accountCleanupMemory) DeleteDeletingUser(ctx context.Context, userID int64) (bool, error) {
	r.calls = append(r.calls, "delete")
	if userID != 7 || r.fail == "delete" {
		return false, errors.New("delete failed")
	}
	if r.zeroDelete {
		return false, nil
	}
	r.missing = true
	return true, nil
}

// TestCleanupUserAccountData 验证事务回滚、文件保留及清理重试，成功后仍保留注销中用户。
func TestCleanupUserAccountData(t *testing.T) {
	for _, fail := range []string{"", "level", "history", "commit"} {
		t.Run("failure="+fail, func(t *testing.T) {
			files, _, _ := avatarFixture(t)
			target := filepath.Join(files.resourceDir, "7")
			if err := os.Mkdir(target, 0755); err != nil {
				t.Fatal(err)
			}
			r := &accountCleanupMemory{status: UserStatusDeleting, level: true, history: true, fail: fail}
			u := NewAccountDeletionUsecase(r, r, files)
			err := u.CleanupUserAccountData(context.Background(), 7)
			if fail != "" {
				if err == nil || !r.level || !r.history {
					t.Fatalf("清理失败未回滚: %v, %+v", err, r)
				}
				if _, err := os.Stat(target); err != nil {
					t.Fatal("数据库失败后仍删除文件", err)
				}
			}
			r.fail = ""
			for i := 0; i < 2; i++ {
				if err := u.CleanupUserAccountData(context.Background(), 7); err != nil {
					t.Fatal(err)
				}
			}
			if r.level || r.history || r.missing || r.status != UserStatusDeleting {
				t.Fatalf("未清理干净或提前删除用户: %+v", r)
			}
			if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("用户目录仍存在: %v", err)
			}
		})
	}
}

// TestAccountCleanupStatusGuard 验证无效身份、正常账号及未知状态不能启动清理或最终删除。
func TestAccountCleanupStatusGuard(t *testing.T) {
	for _, status := range []int64{UserStatusActive, 99} {
		r := &accountCleanupMemory{status: status, level: true, history: true}
		u := NewAccountDeletionUsecase(r, r, nil)
		if err := u.CleanupUserAccountData(context.Background(), 7); !errors.Is(err, errdef.ErrAccountDeletionNotReady) {
			t.Fatal(err)
		}
		if err := u.FinalizeAccountDeletion(context.Background(), 7); !errors.Is(err, errdef.ErrAccountDeletionNotReady) {
			t.Fatal(err)
		}
		if len(r.calls) != 0 || !r.level || !r.history {
			t.Fatal("状态不允许时仍发生清理")
		}
	}
	u := &AccountDeletionUsecase{}
	if err := u.CleanupUserAccountData(context.Background(), 0); !errors.Is(err, errdef.ErrInvalidUserID) {
		t.Fatal(err)
	}
	if err := u.FinalizeAccountDeletion(context.Background(), -1); !errors.Is(err, errdef.ErrInvalidUserID) {
		t.Fatal(err)
	}
}

// TestFinalizeAccountDeletion 验证缓存先于用户硬删除，失败保留用户，已删除可重复调用。
func TestFinalizeAccountDeletion(t *testing.T) {
	for _, fail := range []string{"", "session", "reward", "delete"} {
		t.Run("failure="+fail, func(t *testing.T) {
			r := &accountCleanupMemory{status: UserStatusDeleting, fail: fail}
			u := NewAccountDeletionUsecase(r, r, nil)
			err := u.FinalizeAccountDeletion(context.Background(), 7)
			if fail != "" {
				if err == nil || r.missing {
					t.Fatal("失败仍删除用户", err)
				}
			} else if err != nil || !reflect.DeepEqual(r.calls, []string{"session", "reward", "delete"}) {
				t.Fatalf("最终删除顺序错误: %v %v", r.calls, err)
			}
			r.fail, r.calls = "", nil
			if err := u.FinalizeAccountDeletion(context.Background(), 7); err != nil {
				t.Fatal(err)
			}
			r.calls = nil
			if err := u.FinalizeAccountDeletion(context.Background(), 7); err != nil || len(r.calls) != 0 {
				t.Fatal("已删除仍操作缓存或数据库", err)
			}
		})
	}
	r := &accountCleanupMemory{status: UserStatusDeleting, zeroDelete: true}
	if err := NewAccountDeletionUsecase(r, r, nil).FinalizeAccountDeletion(context.Background(), 7); !errors.Is(err, errdef.ErrAccountDeletionConflict) {
		t.Fatal("零行但用户仍存在，未报告冲突", err)
	}
}
