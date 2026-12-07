package data

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	idv1 "vw_user/api/v1/identity"
	"vw_user/internal/biz"
	"vw_user/internal/pkg/ecode/errdef"

	"gorm.io/gorm"
)

// TestAccountDeletionFailureStateSQL 验证状态条件、版本递增、事务入口及零行、异常行数和 SQL 故障。
// 复用 follow_test.go 的离线连接，按文件运行时排除 test_helper.go。
func TestAccountDeletionFailureStateSQL(t *testing.T) {
	failure := errors.New("SQL failure")
	for _, tc := range []struct {
		name string // 场景名称。
		rows int64  // 模拟更新行数。
		err  error  // 数据库返回错误。
	}{
		{name: "正常标记", rows: 1},
		{name: "已标记或已删除"},
		{name: "异常行数", rows: 2},
		{name: "写入失败", err: failure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, ctx := offlineFollowDB(t)
			var text string
			var args []any
			original := db.Callback().Update().Get("gorm:update")
			if err := db.Callback().Update().Replace("gorm:update", func(tx *gorm.DB) {
				original(tx)
				text, args = tx.Statement.SQL.String(), append([]any{}, tx.Statement.Vars...)
				tx.RowsAffected = tc.rows
				if tc.err != nil {
					tx.AddError(tc.err)
				}
			}); err != nil {
				t.Fatal(err)
			}
			changed, err := (&userIdentityRepo{}).MarkAccountDeletionFailed(ctx, 7)
			if tc.err != nil {
				if !errors.Is(err, tc.err) || changed {
					t.Fatal("写入故障未保留", err)
				}
			} else if tc.rows > 1 {
				if !errors.Is(err, errdef.ErrAccountDeletionConflict) || changed {
					t.Fatal("异常行数仍报告成功", err)
				}
			} else if err != nil || changed != (tc.rows == 1) {
				t.Fatal("更新结果错误", changed, err)
			}
			if !strings.Contains(text, "WHERE `user`.`user_id` = ? AND `user`.`status` = ? AND `user`.`deleted_at` IS NULL") {
				t.Fatal("缺少用户或原注销状态条件", text)
			}
			if !strings.Contains(text, "`status`=?") || !strings.Contains(text, "`version`=`user`.`version`+?") {
				t.Fatal("状态或版本更新不正确", text)
			}
			if args[0] != biz.UserStatusDeletionFailed || !reflect.DeepEqual(args[len(args)-2:], []any{int64(7), biz.UserStatusDeleting}) {
				t.Fatal("状态转换参数错误", args)
			}
		})
	}
}

// TestAccountDeletionSenderNotConfigured 验证未配置 RabbitMQ 时明确拒绝发送。
func TestAccountDeletionSenderNotConfigured(t *testing.T) {
	sender, cleanup, err := NewAccountDeletionRetrySender(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	err = sender.SendAccountDeletionRetry(context.Background(), &idv1.RetryAccountDeletionReq{UserId: 7, RetryCount: 1})
	if !errors.Is(err, errdef.ErrAccountDeletionRetryNotConfigured) {
		t.Fatal(err)
	}
}
