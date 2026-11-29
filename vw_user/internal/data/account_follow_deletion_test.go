package data

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"vw_user/internal/biz"
	"vw_user/internal/data/dal/model"
	"vw_user/internal/pkg/ecode/errdef"

	"gorm.io/gorm"
)

// followDeletionStatement 保存完整 SQL 和参数，验证条件不会脱离目标用户范围。
type followDeletionStatement struct {
	text string // GORM 实际生成的 SQL。
	args []any  // 按占位符顺序绑定的参数。
}

// followDeletionSQLState 注入查询结果、影响行数及数据库故障，不执行真实 SQL。
type followDeletionSQLState struct {
	statements []followDeletionStatement // 本场景实际产生的语句。
	rows       int64                     // 写入模拟影响的行数。
	failure    error                     // 当前操作的数据库错误。
	failTable  string                    // 非空时只在指定表操作上注入错误。
}

// followDeletionSQLDB 复用关注测试的隔离连接，所有查询必须从传入 ctx 获取。
// 按文件测试时同时包含 follow_test.go，排除会连接真实数据库的 test_helper.go。
func followDeletionSQLDB(t *testing.T) (context.Context, *followDeletionSQLState) {
	t.Helper()
	db, ctx := offlineFollowDB(t)
	state := &followDeletionSQLState{rows: 2}
	capture := func(tx *gorm.DB) {
		state.statements = append(state.statements, followDeletionStatement{tx.Statement.SQL.String(), append([]any{}, tx.Statement.Vars...)})
		if state.failure != nil && (state.failTable == "" || state.failTable == tx.Statement.Table) {
			tx.AddError(state.failure)
			return
		}
		switch dest := tx.Statement.Dest.(type) {
		case *model.User:
			*dest = model.User{UserID: 7, Status: biz.UserStatusDeleting, CntFollows: 2}
			tx.RowsAffected = 1
		case *[]int64:
			*dest = []int64{10}
			tx.RowsAffected = 1
		case *[]*model.UserFollow:
			*dest = []*model.UserFollow{{UserID: 7, FollowUserID: 20}, {UserID: 10, FollowUserID: 7}}
			tx.RowsAffected = 2
		default:
			tx.RowsAffected = state.rows
		}
	}
	if err := db.Callback().Query().After("gorm:query").Register("deletion:capture", capture); err != nil {
		t.Fatal(err)
	}
	if err := db.Callback().Update().After("gorm:update").Register("deletion:capture", capture); err != nil {
		t.Fatal(err)
	}
	if err := db.Callback().Delete().After("gorm:delete").Register("deletion:capture", capture); err != nil {
		t.Fatal(err)
	}
	return ctx, state
}

// assertFollowDeletionSQL 检查完整语句的关键约束及确定的参数后缀，更新时间参数允许变化。
func assertFollowDeletionSQL(t *testing.T, statement followDeletionStatement, fragments []string, args []any) {
	t.Helper()
	for _, part := range fragments {
		if !strings.Contains(statement.text, part) {
			t.Fatalf("SQL 缺少 %q: %s", part, statement.text)
		}
	}
	if len(statement.args) < len(args) {
		t.Fatalf("SQL 参数缺失: %v", statement.args)
	}
	if !reflect.DeepEqual(statement.args[len(statement.args)-len(args):], args) {
		t.Fatalf("SQL 参数错误: %v，预期后缀 %v", statement.args, args)
	}
}

// TestAccountFollowDeletionSQL 验证分批锁定、单用户计数保护及双向硬删除，不使用 JOIN 或 OFFSET。
func TestAccountFollowDeletionSQL(t *testing.T) {
	ctx, state := followDeletionSQLDB(t)
	repo := &followRepo{}
	owner, err := repo.LockUserForFollowDeletion(ctx, 7)
	if err != nil || owner.Status != biz.UserStatusDeleting {
		t.Fatalf("账号锁定失败: %v", err)
	}
	relations, err := repo.GetFollowRelationsForDeletion(ctx, 7, 200)
	if err != nil || len(relations) != 2 {
		t.Fatalf("双向关系读取错误: %v", err)
	}
	if relations[0].UserID != 7 || relations[1].FollowUserID != 7 {
		t.Fatal("未同时读取出向和入向关系")
	}
	ids := []int64{10}
	existing, err := repo.GetExistingFollowOwners(ctx, ids)
	if err != nil || !reflect.DeepEqual(existing, ids) {
		t.Fatalf("有效关注者读取错误: %v", err)
	}
	state.rows = 1
	if err := repo.DecreaseFollowingCounts(ctx, ids); err != nil {
		t.Fatal(err)
	}
	state.rows = 2
	if err := repo.DeleteFollowPairs(ctx, relations); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteUserFanRows(ctx, 7); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteFollowLists(ctx, 7, []int64{1, 2}); err != nil {
		t.Fatal(err)
	}
	state.rows = 1
	if err := repo.UpdateFollowCount(ctx, 7, -2); err != nil {
		t.Fatal(err)
	}
	if len(state.statements) != 9 {
		t.Fatalf("清理 SQL 数量错误: %d", len(state.statements))
	}
	checks := []struct {
		fragments []string // 当前语句必须保留的目标、有效性和锁定条件。
		args      []any    // 必须按顺序绑定的参数后缀。
	}{
		{[]string{"SELECT `user`.`user_id`,`user`.`status`,`user`.`cnt_follows`", "`user`.`user_id` = ? AND `user`.`deleted_at` IS NULL", "FOR UPDATE"}, []any{int64(7), 1}},
		{[]string{"SELECT `user_follows`.`user_id`,`user_follows`.`follow_user_id`,`user_follows`.`deleted_at` FROM `user_follows`", "WHERE `user_follows`.`user_id` = ? OR `user_follows`.`follow_user_id` = ?", "ORDER BY `user_follows`.`user_id`,`user_follows`.`follow_user_id` LIMIT ? FOR UPDATE"}, []any{int64(7), int64(7), 200}},
		{[]string{"`user`.`user_id` = ? AND `user`.`deleted_at` IS NULL"}, []any{int64(10)}},
		{[]string{"UPDATE `user`", "`cnt_follows`=`user`.`cnt_follows`-?", "`version`=`user`.`version`+?", "WHERE `user`.`user_id` = ? AND `user`.`cnt_follows` >= ? AND `user`.`deleted_at` IS NULL"}, []any{int64(10), int64(1)}},
		{[]string{"DELETE FROM `user_follows` WHERE (`user_follows`.`user_id`, `user_follows`.`follow_user_id`) IN ((?,?),(?,?))"}, []any{int64(7), int64(20), int64(10), int64(7)}},
		{[]string{"DELETE FROM `user_fans` WHERE (`user_fans`.`user_id`, `user_fans`.`follower_id`) IN ((?,?),(?,?))"}, []any{int64(20), int64(7), int64(7), int64(10)}},
		{[]string{"DELETE FROM `user_fans` WHERE `user_fans`.`user_id` = ? OR `user_fans`.`follower_id` = ?"}, []any{int64(7), int64(7)}},
		{[]string{"DELETE FROM `follow_list` WHERE user_id = ? AND list_id IN (?,?)"}, []any{int64(7), int64(1), int64(2)}},
		{[]string{"UPDATE `user`", "`cnt_follows`=cnt_follows + ?", "`version`=`version`+1", "WHERE user_id = ? AND cnt_follows >= ? AND `user`.`deleted_at` IS NULL"}, []any{int64(7), int64(2)}},
	}
	for i, check := range checks {
		assertFollowDeletionSQL(t, state.statements[i], check.fragments, check.args)
		if strings.Contains(state.statements[i].text, "OFFSET") || strings.Contains(state.statements[i].text, "JOIN") {
			t.Fatalf("清理查询不应使用 OFFSET 或 JOIN: %s", state.statements[i].text)
		}
	}
	if state.statements[8].args[0] != int64(-2) {
		t.Fatalf("关注数清零未绑定读取数量的负值: %v", state.statements[8].args)
	}
	for _, i := range []int{1, 4} {
		if strings.Contains(state.statements[i].text, "`deleted_at` IS NULL") {
			t.Fatal("入向清理遗漏软删除记录")
		}
	}
	for _, i := range []int{5, 6} {
		if strings.Contains(state.statements[i].text, "deleted_at") {
			t.Fatal("残留清理遗漏软删除记录")
		}
	}
	if strings.Contains(state.statements[7].text, "is_default") {
		t.Fatal("注销清理遗漏默认列表")
	}
	before := len(state.statements)
	if ids, err := repo.GetExistingFollowOwners(ctx, nil); err != nil || len(ids) != 0 {
		t.Fatalf("空关注者处理错误: %v", err)
	}
	if err := repo.DecreaseFollowingCounts(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteFollowPairs(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if len(state.statements) != before {
		t.Fatal("空批次仍执行 SQL")
	}
}

// TestAccountFollowDeletionSQLErrors 验证所有仓储操作传播数据库错误，不将清理失败当作成功。
func TestAccountFollowDeletionSQLErrors(t *testing.T) {
	ops := []struct {
		name string                                   // 被验证的仓储操作。
		run  func(context.Context, *followRepo) error // 调用该操作并返回错误。
	}{
		{"lock", func(ctx context.Context, r *followRepo) error {
			_, err := r.LockUserForFollowDeletion(ctx, 7)
			return err
		}},
		{"relations", func(ctx context.Context, r *followRepo) error {
			_, err := r.GetFollowRelationsForDeletion(ctx, 7, 200)
			return err
		}},
		{"owners", func(ctx context.Context, r *followRepo) error {
			_, err := r.GetExistingFollowOwners(ctx, []int64{10})
			return err
		}},
		{"counts", func(ctx context.Context, r *followRepo) error { return r.DecreaseFollowingCounts(ctx, []int64{10}) }},
		{"pairs", func(ctx context.Context, r *followRepo) error {
			return r.DeleteFollowPairs(ctx, []*model.UserFollow{{UserID: 10, FollowUserID: 7}})
		}},
		{"fans", func(ctx context.Context, r *followRepo) error { return r.DeleteUserFanRows(ctx, 7) }},
		{"lists", func(ctx context.Context, r *followRepo) error { return r.DeleteFollowLists(ctx, 7, []int64{1, 2}) }},
		{"reset", func(ctx context.Context, r *followRepo) error { return r.UpdateFollowCount(ctx, 7, -2) }},
	}
	for _, op := range ops {
		t.Run(op.name, func(t *testing.T) {
			ctx, state := followDeletionSQLDB(t)
			state.failure = errors.New("offline database failure")
			if err := op.run(ctx, &followRepo{}); !errors.Is(err, state.failure) {
				t.Fatalf("仓储错误未透传: %v", err)
			}
		})
	}
	ctx, state := followDeletionSQLDB(t)
	state.failure = gorm.ErrRecordNotFound
	if _, err := (&followRepo{}).LockUserForFollowDeletion(ctx, 7); !errors.Is(err, errdef.ErrUserNotFoundByID) {
		t.Fatalf("不存在账号错误未转换: %v", err)
	}
}

// TestAccountFollowDeletionAffectedRows 验证批量计数、关系、列表和单个用户计数均检查影响行数。
func TestAccountFollowDeletionAffectedRows(t *testing.T) {
	ctx, state := followDeletionSQLDB(t)
	repo := &followRepo{}
	for _, rows := range []int64{0, 1, 3} {
		state.rows = rows
		if err := repo.DecreaseFollowingCounts(ctx, []int64{10, 11}); !errors.Is(err, errdef.ErrFollowWriteConflict) {
			t.Fatalf("计数异常影响行数 %d 未拒绝: %v", rows, err)
		}
		if err := repo.DeleteFollowPairs(ctx, []*model.UserFollow{{UserID: 10, FollowUserID: 7}, {UserID: 11, FollowUserID: 7}}); !errors.Is(err, errdef.ErrFollowWriteConflict) {
			t.Fatalf("删除异常影响行数 %d 未拒绝: %v", rows, err)
		}
		if err := repo.DeleteFollowLists(ctx, 7, []int64{1, 2}); !errors.Is(err, errdef.ErrFollowWriteConflict) {
			t.Fatalf("列表删除异常影响行数 %d 未拒绝: %v", rows, err)
		}
	}
	for _, rows := range []int64{0, 2} {
		state.rows = rows
		if err := repo.UpdateFollowCount(ctx, 7, -2); !errors.Is(err, errdef.ErrFollowWriteConflict) {
			t.Fatalf("清零异常影响行数 %d 未拒绝: %v", rows, err)
		}
	}
}

// TestDeleteFollowPairsValidation 验证无效记录不会执行 SQL，粉丝删除失败也不会被忽略。
func TestDeleteFollowPairsValidation(t *testing.T) {
	ctx, state := followDeletionSQLDB(t)
	repo := &followRepo{}
	for _, rows := range [][]*model.UserFollow{{nil}, {{UserID: 7}}, {{UserID: -1, FollowUserID: 9}}} {
		if err := repo.DeleteFollowPairs(ctx, rows); !errors.Is(err, errdef.ErrFollowWriteConflict) {
			t.Fatalf("无效关注记录未拒绝: %v", err)
		}
	}
	if len(state.statements) != 0 {
		t.Fatal("参数校验失败后仍执行了删除")
	}
	state.rows = 1
	state.failure = errors.New("fan deletion failed")
	state.failTable = "user_fans"
	err := repo.DeleteFollowPairs(ctx, []*model.UserFollow{{UserID: 7, FollowUserID: 9}})
	if !errors.Is(err, state.failure) || len(state.statements) != 2 {
		t.Fatalf("粉丝删除故障未透传: %v", err)
	}
}

// TestFollowWriteAccountStateSQL 验证普通关注写入只允许正常账号，目标共享锁阻止跨注销状态插入关系。
func TestFollowWriteAccountStateSQL(t *testing.T) {
	ctx, state := followDeletionSQLDB(t)
	repo := &followRepo{}
	if err := repo.LockFollowOwner(ctx, 7); err != nil {
		t.Fatal(err)
	}
	if err := repo.CheckFollowTarget(ctx, 9); err != nil {
		t.Fatal(err)
	}
	assertFollowDeletionSQL(t, state.statements[0], []string{"user_id = ? AND status = ?", "FOR UPDATE"}, []any{int64(7), biz.UserStatusActive, 1})
	assertFollowDeletionSQL(t, state.statements[1], []string{"user_id = ? AND status = ?", "FOR SHARE"}, []any{int64(9), biz.UserStatusActive, 1})
	state.failure = gorm.ErrRecordNotFound
	if err := repo.LockFollowOwner(ctx, 7); !errors.Is(err, errdef.ErrUserNotFoundByID) {
		t.Fatalf("注销中的操作人仍可写入: %v", err)
	}
	if err := repo.CheckFollowTarget(ctx, 9); !errors.Is(err, errdef.ErrUserNotFoundByID) {
		t.Fatalf("注销中的目标仍可被关注: %v", err)
	}
}
