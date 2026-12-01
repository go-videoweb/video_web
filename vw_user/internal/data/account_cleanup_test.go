package data

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"vw_user/internal/biz"
	"vw_user/internal/data/dal/query"
	"vw_user/internal/pkg/ecode/errdef"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// TestAccountCleanupSQL 验证硬删除完整 SQL、用户及状态条件、上下文连接和错误行数处理。
// 按文件运行并排除 test_helper.go，不连接真实 MySQL。
func TestAccountCleanupSQL(t *testing.T) {
	failure := errors.New("delete failed")
	for _, scenario := range []string{"success", "missing", "multiple rows", "sql failure"} {
		t.Run(scenario, func(t *testing.T) {
			db, err := gorm.Open(mysql.New(mysql.Config{DSN: "offline:offline@tcp(127.0.0.1:1)/offline", SkipInitializeWithVersion: true}), &gorm.Config{
				DryRun: true, DisableAutomaticPing: true, SkipDefaultTransaction: true, Logger: logger.Default.LogMode(logger.Silent),
			})
			if err != nil {
				t.Fatal(err)
			}
			pool, err := db.DB()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = pool.Close() })
			var statements []string
			var args [][]any
			original := db.Callback().Delete().Get("gorm:delete")
			if err := db.Callback().Delete().Replace("gorm:delete", func(tx *gorm.DB) {
				original(tx)
				statements = append(statements, tx.Statement.SQL.String())
				args = append(args, append([]any{}, tx.Statement.Vars...))
				switch scenario {
				case "sql failure":
					tx.AddError(failure)
				case "multiple rows":
					tx.RowsAffected = 2
				case "success":
					tx.RowsAffected = 1
				}
			}); err != nil {
				t.Fatal(err)
			}
			ctx := context.WithValue(context.Background(), transactionKey{}, &query.QueryTx{Query: query.Use(db)})
			r := &userIdentityRepo{}
			for _, remove := range []func(context.Context, int64) error{r.DeleteUserLevel, r.DeleteUserSearchHistory} {
				err := remove(ctx, 7)
				if scenario == "sql failure" {
					if !errors.Is(err, failure) {
						t.Fatal("未透传 SQL 错误", err)
					}
				} else if err != nil {
					t.Fatal(err)
				}
			}
			deleted, err := r.DeleteDeletingUser(ctx, 7)
			switch scenario {
			case "sql failure":
				if !errors.Is(err, failure) || deleted {
					t.Fatal("删除错误被报告成功", err)
				}
			case "multiple rows":
				if !errors.Is(err, errdef.ErrAccountDeletionConflict) || deleted {
					t.Fatal("异常行数未拒绝", err)
				}
			default:
				if err != nil || deleted != (scenario == "success") {
					t.Fatalf("删除结果错误: %v %v", deleted, err)
				}
			}
			wantSQL := []string{
				"DELETE FROM `user_level` WHERE `user_level`.`user_id` = ?",
				"DELETE FROM `user_search_history` WHERE `user_search_history`.`user_id` = ?",
				"DELETE FROM `user` WHERE `user`.`user_id` = ? AND `user`.`status` = ?",
			}
			wantArgs := [][]any{{int64(7)}, {int64(7)}, {int64(7), biz.UserStatusDeleting}}
			if !reflect.DeepEqual(statements, wantSQL) || !reflect.DeepEqual(args, wantArgs) {
				t.Fatalf("未按目标用户一次硬删除，或状态条件错误:\n%v\n%v", statements, args)
			}
		})
	}
}

// TestAccountDeletionCacheKeys 验证真实键名、重复删除和其他用户会话隔离，仅连接内存 Redis。
func TestAccountDeletionCacheKeys(t *testing.T) {
	captcha, server := newEmailCodeTestRepo(t)
	r := &userIdentityRepo{data: captcha.data}
	for _, key := range []string{"7", "7login", "8", "8login"} {
		if err := server.Set(key, "cached"); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		if err := r.DeleteCachedAccessToken(context.Background(), "7"); err != nil {
			t.Fatal(err)
		}
		if err := r.DeleteLoginRewardCache(context.Background(), 7); err != nil {
			t.Fatal(err)
		}
	}
	if server.Exists("7") || server.Exists("7login") || !server.Exists("8") || !server.Exists("8login") {
		t.Fatal("未正确清理本用户缓存或误删其他用户缓存")
	}
}
