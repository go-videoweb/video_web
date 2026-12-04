package data

import (
	"context"
	"errors"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"strings"
	"testing"
	"vw_user/internal/data/dal/model"
	"vw_user/internal/data/dal/query"
	"vw_user/internal/pkg/ecode/errdef"
)

// TestGetUserStatusSQL 验证状态查询复用上下文连接，只读取目标有效用户的状态并保留错误。
// 本测试按文件执行并排除 test_helper.go，不初始化真实数据库。
func TestGetUserStatusSQL(t *testing.T) {
	failure := errors.New("database unavailable")
	for _, tc := range []struct {
		name   string // 测试场景。
		status int64  // 模拟数据库返回值。
		err    error  // 模拟查询错误。
		want   error  // 预期仓储错误。
	}{
		{name: "active"},
		{name: "deleting", status: 1},
		{name: "missing", err: gorm.ErrRecordNotFound, want: errdef.ErrUserNotFoundByID},
		{name: "database failure", err: failure, want: failure},
	} {
		t.Run(tc.name, func(t *testing.T) {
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
			var statement string
			var arguments []any
			original := db.Callback().Query().Get("gorm:query")
			if err := db.Callback().Query().Replace("gorm:query", func(tx *gorm.DB) {
				original(tx)
				statement = tx.Statement.SQL.String()
				arguments = append([]any{}, tx.Statement.Vars...)
				if tc.err != nil {
					tx.AddError(tc.err)
					return
				}
				row := tx.Statement.Dest.(*model.User)
				row.Status = tc.status
				tx.RowsAffected = 1
			}); err != nil {
				t.Fatal(err)
			}
			ctx := context.WithValue(context.Background(), transactionKey{}, &query.QueryTx{Query: query.Use(db)})
			status, err := (&userIdentityRepo{}).GetUserStatus(ctx, 7)
			if !errors.Is(err, tc.want) {
				t.Fatalf("查询错误: %v，预期 %v", err, tc.want)
			}
			if err == nil && status != tc.status {
				t.Fatalf("状态错误: %d", status)
			}
			if !strings.HasPrefix(statement, "SELECT `user`.`status` FROM `user` WHERE `user`.`user_id` = ? AND `user`.`deleted_at` IS NULL") {
				t.Fatalf("状态查询目标、投影或软删除条件错误: %s", statement)
			}
			if len(arguments) == 0 || arguments[0] != int64(7) {
				t.Fatalf("查询用户 ID 错误: %v", arguments)
			}
		})
	}
}
