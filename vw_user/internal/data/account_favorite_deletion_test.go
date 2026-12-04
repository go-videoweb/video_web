package data

import (
	"context"
	"errors"
	"reflect"
	"testing"
	interactv1 "vw_video/api/v1/interact"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/emptypb"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"vw_user/internal/data/dal/query"
)

// favoriteDeletionVideoClient 模拟视频清理 RPC，验证用户侧不吞掉依赖错误。
type favoriteDeletionVideoClient struct {
	interactv1.VideoInteractClient                 // 本测试未使用的普通互动 RPC。
	ctx                            context.Context // 原始请求上下文。
	fault                          error           // 视频侧业务错误或通信故障。
	calls                          int             // 已请求的清理次数。
}

// CleanupUserFavorites 只接受同一请求上下文和目标用户 ID。
func (c *favoriteDeletionVideoClient) CleanupUserFavorites(ctx context.Context, req *interactv1.CleanupUserFavoritesReq, _ ...grpc.CallOption) (*emptypb.Empty, error) {
	c.calls++
	if ctx != c.ctx || req.UserId != 7 {
		return nil, errors.New("视频 RPC 身份或上下文错误")
	}
	return &emptypb.Empty{}, c.fault
}

// CleanupUserInteractions 验证个人互动清理仍使用相同的用户及上下文。
func (c *favoriteDeletionVideoClient) CleanupUserInteractions(ctx context.Context, req *interactv1.CleanupUserInteractionsReq, _ ...grpc.CallOption) (*emptypb.Empty, error) {
	c.calls++
	if ctx != c.ctx || req.UserId != 7 {
		return nil, errors.New("个人互动 RPC 身份或上下文错误")
	}
	return &emptypb.Empty{}, c.fault
}

// CleanupUserVideos 验证视频与文件清理保留用户身份及原始调用错误。
func (c *favoriteDeletionVideoClient) CleanupUserVideos(ctx context.Context, req *interactv1.CleanupUserVideosReq, _ ...grpc.CallOption) (*emptypb.Empty, error) {
	c.calls++
	if ctx != c.ctx || req.UserId != 7 {
		return nil, errors.New("视频清理 RPC 身份或上下文错误")
	}
	return &emptypb.Empty{}, c.fault
}

// TestVideoAccountDeletionRPC 验证新增的两个清理代理不会吞错、切换上下文或重复调用。
func TestVideoAccountDeletionRPC(t *testing.T) {
	ctx := context.Background()
	failure := errors.New("video cleanup unavailable")
	for _, fault := range []error{nil, failure} {
		client := &favoriteDeletionVideoClient{ctx: ctx, fault: fault}
		r := &videoAccountDeletionRepo{client: client}
		for _, cleanup := range []func(context.Context, int64) error{r.CleanupUserInteractions, r.CleanupUserVideos} {
			if err := cleanup(ctx, 7); !errors.Is(err, fault) {
				t.Fatal("原始 RPC 错误丢失", err)
			}
		}
		if client.calls != 2 {
			t.Fatal("下游调用次数异常", client.calls)
		}
	}
}

// TestVideoFavoriteDeletionRPC 验证视频清理的成功与原始错误向用户用例传递。
func TestVideoFavoriteDeletionRPC(t *testing.T) {
	ctx := context.Background()
	fault := errors.New("video cleanup unavailable")
	for _, failure := range []error{nil, fault} {
		client := &favoriteDeletionVideoClient{ctx: ctx, fault: failure}
		err := (&videoAccountDeletionRepo{client: client}).CleanupUserFavorites(ctx, 7)
		if !errors.Is(err, failure) || client.calls != 1 {
			t.Fatalf("RPC 故障丢失: %v", err)
		}
	}
}

// TestDeleteUserFavoritesSQL 验证删除仅执行一条按用户隔离的硬删除 SQL，不预读列表，零行也成功。
// 通过 ctx 绑定隔离查询器，排除会连接真实数据库的 test_helper.go 后按文件运行。
func TestDeleteUserFavoritesSQL(t *testing.T) {
	fault := errors.New("delete favorites failed")
	for _, tc := range []struct {
		name    string // 测试场景。
		rows    int64  // 模拟删除行数，不要求固定数量。
		failure error  // 模拟数据库故障。
	}{
		{name: "无记录", rows: 0},
		{name: "多个收藏夹", rows: 3},
		{name: "数据库错误", failure: fault},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := gorm.Open(mysql.New(mysql.Config{
				DSN: "offline:offline@tcp(127.0.0.1:1)/offline", SkipInitializeWithVersion: true,
			}), &gorm.Config{DryRun: true, DisableAutomaticPing: true, SkipDefaultTransaction: true, Logger: logger.Default.LogMode(logger.Silent)})
			if err != nil {
				t.Fatal(err)
			}
			pool, err := db.DB()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = pool.Close() })
			deletes, reads := 0, 0
			var sqlText string
			var args []any
			if err := db.Callback().Query().After("gorm:query").Register("favorite-deletion:read", func(*gorm.DB) { reads++ }); err != nil {
				t.Fatal(err)
			}
			if err := db.Callback().Delete().After("gorm:delete").Register("favorite-deletion:delete", func(tx *gorm.DB) {
				deletes++
				sqlText = tx.Statement.SQL.String()
				args = append([]any{}, tx.Statement.Vars...)
				tx.RowsAffected = tc.rows
				if tc.failure != nil {
					tx.AddError(tc.failure)
				}
			}); err != nil {
				t.Fatal(err)
			}
			ctx := context.WithValue(context.Background(), transactionKey{}, &query.QueryTx{Query: query.Use(db)})
			err = (&favoritesRepo{}).DeleteUserFavorites(ctx, 7)
			if !errors.Is(err, tc.failure) {
				t.Fatalf("数据库错误丢失或零行删除被拒绝: %v", err)
			}
			if reads != 0 || deletes != 1 {
				t.Fatalf("执行了多余 SQL: reads=%d deletes=%d", reads, deletes)
			}
			if sqlText != "DELETE FROM `favorites` WHERE `favorites`.`user_id` = ?" || !reflect.DeepEqual(args, []any{int64(7)}) {
				t.Fatalf("删除未按用户隔离: %s %v", sqlText, args)
			}
		})
	}
}
