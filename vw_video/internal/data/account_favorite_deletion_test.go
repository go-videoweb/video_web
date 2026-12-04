package data

import (
	"context"
	"errors"
	"reflect"
	"testing"
	idv1 "vw_user/api/v1/identity"
	"vw_video/internal/data/dal/query"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/emptypb"
)

// deletionIdentityClient 记录视频服务的注销状态 RPC，不连接用户服务。
type deletionIdentityClient struct {
	idv1.IdentityClient                 // 未使用的身份 RPC。
	ctx                 context.Context // 期望保留的请求上下文。
	fault               error           // 模拟用户服务拒绝或不可用。
	calls               int             // 已执行的状态 RPC 数量。
}

// CheckUserDeleting 校验上下文和用户 ID，返回用户服务原错误。
func (c *deletionIdentityClient) CheckUserDeleting(ctx context.Context, req *idv1.CheckUserDeletingReq, _ ...grpc.CallOption) (*emptypb.Empty, error) {
	c.calls++
	if ctx != c.ctx || req.UserId != 7 {
		return nil, errors.New("身份 RPC 参数错误")
	}
	return &emptypb.Empty{}, c.fault
}

// TestFavoriteDeletionStateRPC 验证视频仓储使用身份 RPC，保留原上下文及错误。
func TestFavoriteDeletionStateRPC(t *testing.T) {
	ctx := context.Background()
	fault := errors.New("account not deleting")
	for _, failure := range []error{nil, fault} {
		client := &deletionIdentityClient{ctx: ctx, fault: failure}
		err := (&interactRepo{data: &Data{identityClient: client}}).CheckUserDeleting(ctx, 7)
		if !errors.Is(err, failure) || client.calls != 1 {
			t.Fatalf("注销状态错误丢失: %v", err)
		}
	}
}

// TestFavoriteDeletionSQL 验证清理只执行一条本人关系删除，不读取或更新视频及个人状态表。
func TestFavoriteDeletionSQL(t *testing.T) {
	globalDB, global := offlineExplicitQueryDB(t)
	saved := *query.Q
	query.SetDefault(globalDB)
	defer func() { *query.Q = saved }()
	db, state := offlineExplicitQueryDB(t)
	d := &Data{mysql: db}
	repo := &interactRepo{data: d}
	ctx := context.WithValue(context.Background(), transactionContextKey{}, "request")
	err := d.WithTx(ctx, func(ctx context.Context) error {
		return repo.DeleteUserFavoriteRelations(ctx, 7)
	})
	if err != nil || state.commits != 1 {
		t.Fatalf("事务未提交: %v", err)
	}
	if global.queries != 0 || global.writes != 0 {
		t.Fatal("清理逃逸到默认连接")
	}
	if state.queries != 0 || state.writes != 1 {
		t.Fatal("清理执行了多余查询或写入")
	}
	want := "DELETE FROM `favorite_video` WHERE `favorite_video`.`user_id` = ?"
	if state.writeTables[0] != want || !reflect.DeepEqual(namedValues(state.writeArgs[0]), []any{int64(7)}) {
		t.Fatalf("未统一清理本人有效及软删除关系: %v", state.writeTables)
	}
}

// TestFavoriteDeletionWriteFailure 验证无关系时重复清理成功，关系删除失败都由调用方事务回滚。
func TestFavoriteDeletionWriteFailure(t *testing.T) {
	db, state := offlineExplicitQueryDB(t)
	ctx := context.WithValue(context.Background(), transactionContextKey{}, "request")
	d := &Data{mysql: db}
	repo := &interactRepo{data: d}
	zero := int64(0)
	state.affected = &zero
	err := d.WithTx(ctx, func(ctx context.Context) error { return repo.DeleteUserFavoriteRelations(ctx, 7) })
	if err != nil || state.commits != 1 {
		t.Fatalf("零行清理被拒绝: %v", err)
	}
	fault := errors.New("write failed")
	state.failWrite = fault
	err = d.WithTx(ctx, func(ctx context.Context) error { return repo.DeleteUserFavoriteRelations(ctx, 7) })
	if !errors.Is(err, fault) {
		t.Fatalf("数据库错误丢失: %v", err)
	}
	if state.rollbacks != 1 || state.commits != 1 || state.queries != 0 {
		t.Fatal("事务生命周期或 SQL 数量错误")
	}
}
