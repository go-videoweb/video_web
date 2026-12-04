package data

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"vw_user/internal/biz"
	"vw_user/internal/data/dal/model"
	"vw_user/internal/pkg/ecode/errdef"

	"gorm.io/gorm"
)

// TestUserInfoMissingOffline 验证注销中及不存在的用户被隐藏，用户及粉丝查询故障均保留。
// 复用 follow_test.go 的 DryRun 连接；按文件运行并排除 test_helper.go，不连接真实数据库。
func TestUserInfoMissingOffline(t *testing.T) {
	failure := errors.New("数据库查询失败")
	for _, scenario := range []string{"用户缺失", "用户注销中", "用户查询失败", "粉丝查询失败"} {
		t.Run(scenario, func(t *testing.T) {
			db, ctx := offlineFollowDB(t)
			var statements []string
			var userArgs []any
			original := db.Callback().Query().Get("gorm:query")
			if err := db.Callback().Query().Replace("gorm:query", func(tx *gorm.DB) {
				original(tx)
				statements = append(statements, tx.Statement.SQL.String())
				switch dest := tx.Statement.Dest.(type) {
				case *model.User:
					userArgs = append([]any{}, tx.Statement.Vars...)
					switch scenario {
					case "用户缺失", "用户注销中":
						// SQL 的正常状态条件使注销中账号与缺失账号都不匹配。
						tx.AddError(gorm.ErrRecordNotFound)
					case "用户查询失败":
						tx.AddError(failure)
					default:
						*dest = model.User{UserID: 7, Username: "作者"}
					}
				case *int64:
					tx.AddError(failure)
				default:
					t.Fatalf("未知查询结果: %T", dest)
				}
			}); err != nil {
				t.Fatal(err)
			}
			info, err := (&userInfoRepo{}).GetUserInfoByUserId(ctx, 7)
			want, count := error(failure), 1
			if scenario == "用户缺失" || scenario == "用户注销中" {
				want = errdef.ErrUserNotFoundByID
			}
			if scenario == "粉丝查询失败" {
				count = 2
			}
			if !errors.Is(err, want) || info != nil || len(statements) != count {
				t.Fatalf("错误或查询顺序异常: %v %v %v", info, err, statements)
			}
			if !strings.Contains(statements[0], "WHERE `user`.`user_id` = ? AND `user`.`status` = ? AND `user`.`deleted_at` IS NULL") {
				t.Fatal("缺少用户范围、正常状态或软删除过滤", statements[0])
			}
			if !reflect.DeepEqual(userArgs, []any{int64(7), biz.UserStatusActive, 1}) {
				t.Fatal("用户或状态条件绑定错误", userArgs)
			}
		})
	}
}
