package data

import (
	"context"
	"errors"
	"io"
	"reflect"
	"testing"
	"vw_video/internal/biz"
	"vw_video/internal/data/dal/query"

	"github.com/go-kratos/kratos/v2/log"
)

// TestInteractionDeletionSQL 通过真实用例核对三条硬删除 SQL，禁止预读、计数更新或默认连接逃逸。
func TestInteractionDeletionSQL(t *testing.T) {
	globalDB, global := offlineExplicitQueryDB(t)
	saved := *query.Q
	query.SetDefault(globalDB)
	defer func() { *query.Q = saved }()
	db, state := offlineExplicitQueryDB(t)
	ctx := context.WithValue(context.Background(), transactionContextKey{}, "request")
	client := &deletionIdentityClient{ctx: ctx}
	d := &Data{mysql: db, identityClient: client}
	u := biz.NewInteractUseCase(&interactRepo{data: d}, nil, d, log.NewStdLogger(io.Discard))
	want := []string{
		"DELETE FROM `user_comment_like` WHERE `user_comment_like`.`user_id` = ?",
		"DELETE FROM `user_barrage_like` WHERE `user_barrage_like`.`user_id` = ?",
		"DELETE FROM `user_video_status` WHERE `user_video_status`.`user_id` = ?",
	}
	zero := int64(0)
	state.affected = &zero // 零行删除也要成功，三个方法均支持重复清理。
	if err := u.CleanupUserInteractions(ctx, 7); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(state.writeTables, want) {
		t.Fatalf("不是三条按用户隔离的硬删除: %v", state.writeTables)
	}
	for _, args := range state.writeArgs {
		if !reflect.DeepEqual(namedValues(args), []any{int64(7)}) {
			t.Fatalf("删除身份错误: %v", args)
		}
	}
	if state.queries != 0 || state.commits != 1 || state.rollbacks != 0 {
		t.Fatalf("清理读取了内容或事务错误: %+v", state)
	}
	if global.queries != 0 || global.writes != 0 || client.calls != 1 {
		t.Fatal("未使用目标事务或状态 RPC 次数错误")
	}
}

// TestInteractionDeletionSQLFailures 验证第二、第三张表删除失败会回滚前序写入，提交故障原样返回。
func TestInteractionDeletionSQLFailures(t *testing.T) {
	fault := errors.New("database unavailable")
	for _, failAt := range []int{1, 2, 3, 0} {
		db, state := offlineExplicitQueryDB(t)
		ctx := context.WithValue(context.Background(), transactionContextKey{}, "request")
		d := &Data{mysql: db, identityClient: &deletionIdentityClient{ctx: ctx}}
		if failAt == 0 {
			state.failCommit = fault
		} else {
			state.failWrite = fault
			state.failWriteAt = failAt
		}
		u := biz.NewInteractUseCase(&interactRepo{data: d}, nil, d, log.NewStdLogger(io.Discard))
		if err := u.CleanupUserInteractions(ctx, 7); !errors.Is(err, fault) {
			t.Fatalf("数据库故障丢失: %v", err)
		}
		if failAt > 0 {
			if state.writes != failAt || state.rollbacks != 1 || state.commits != 0 {
				t.Fatalf("删除失败后没有停止并回滚: %+v", state)
			}
		} else if state.writes != 3 || state.commits != 1 {
			t.Fatal("未测试到提交阶段的错误")
		}
	}
}
