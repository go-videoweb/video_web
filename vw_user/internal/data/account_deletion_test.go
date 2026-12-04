package data

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"vw_user/internal/biz"
	"vw_user/internal/data/dal/model"
	"vw_user/internal/data/dal/query"
	"vw_user/internal/pkg/ecode/errdef"
)

// TestAccountDeletionSQL 验证读取字段、有效用户范围、版本条件和影响行数，SQL 均来自上下文连接。
// 按文件运行并排除 test_helper.go，不连接真实数据库。
func TestAccountDeletionSQL(t *testing.T) {
	failure := errors.New("database unavailable")
	for _, scenario := range []string{"success", "missing", "read failure", "write failure", "zero rows", "multiple rows"} {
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
			var readSQL, updateSQL string
			var readArgs, updateArgs []any
			originalRead := db.Callback().Query().Get("gorm:query")
			if err := db.Callback().Query().Replace("gorm:query", func(tx *gorm.DB) {
				originalRead(tx)
				readSQL, readArgs = tx.Statement.SQL.String(), append([]any{}, tx.Statement.Vars...)
				switch scenario {
				case "missing":
					tx.AddError(gorm.ErrRecordNotFound)
				case "read failure":
					tx.AddError(failure)
				default:
					row := tx.Statement.Dest.(*model.User)
					row.UserID, row.Password, row.Status = 7, "stored-hash", biz.UserStatusActive
					row.Version.Int64, row.Version.Valid = 3, true
					tx.RowsAffected = 1
				}
			}); err != nil {
				t.Fatal(err)
			}
			originalUpdate := db.Callback().Update().Get("gorm:update")
			if err := db.Callback().Update().Replace("gorm:update", func(tx *gorm.DB) {
				originalUpdate(tx)
				updateSQL, updateArgs = tx.Statement.SQL.String(), append([]any{}, tx.Statement.Vars...)
				switch scenario {
				case "write failure":
					tx.AddError(failure)
				case "zero rows":
					tx.RowsAffected = 0
				case "multiple rows":
					tx.RowsAffected = 2
				default:
					tx.RowsAffected = 1
				}
			}); err != nil {
				t.Fatal(err)
			}
			ctx := context.WithValue(context.Background(), transactionKey{}, &query.QueryTx{Query: query.Use(db)})
			repo := &userIdentityRepo{}
			row, err := repo.GetUserForDeletion(ctx, 7)
			if !strings.HasPrefix(readSQL, "SELECT `user`.`user_id`,`user`.`password`,`user`.`status`,`user`.`version` FROM `user` WHERE `user`.`user_id` = ? AND `user`.`deleted_at` IS NULL") {
				t.Fatalf("注销确认读取字段或范围错误: %s", readSQL)
			}
			if len(readArgs) == 0 || readArgs[0] != int64(7) {
				t.Fatalf("读取的用户 ID 错误: %v", readArgs)
			}
			switch scenario {
			case "missing":
				if !errors.Is(err, errdef.ErrUserNotFoundByID) || row != nil {
					t.Fatalf("不存在的账号仍返回数据: %v", err)
				}
			case "read failure":
				if !errors.Is(err, failure) {
					t.Fatalf("读取故障未透传: %v", err)
				}
			default:
				if err != nil || row.UserID != 7 || row.Version.Int64 != 3 {
					t.Fatalf("账号确认数据错误: %v", err)
				}
			}
			err = repo.MarkUserDeleting(ctx, 7, 3)
			if !strings.Contains(updateSQL, "WHERE `user`.`user_id` = ? AND `user`.`status` = ? AND `user`.`version` = ? AND `user`.`deleted_at` IS NULL") {
				t.Fatalf("注销更新缺少身份、状态或版本条件: %s", updateSQL)
			}
			if !strings.Contains(updateSQL, "`status`=?") || !strings.Contains(updateSQL, "`version`=`user`.`version`+?") {
				t.Fatalf("状态与版本未一起更新: %s", updateSQL)
			}
			if len(updateArgs) < 3 || !reflect.DeepEqual(updateArgs[len(updateArgs)-3:], []any{int64(7), biz.UserStatusActive, int64(3)}) {
				t.Fatalf("更新目标参数错误: %v", updateArgs)
			}
			switch scenario {
			case "write failure":
				if !errors.Is(err, failure) {
					t.Fatalf("更新故障未透传: %v", err)
				}
			case "zero rows", "multiple rows":
				if !errors.Is(err, errdef.ErrAccountDeletionConflict) {
					t.Fatalf("异常影响行数未拒绝: %v", err)
				}
			default:
				if err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
