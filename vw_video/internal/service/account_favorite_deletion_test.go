package service_test

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"
	"util/helper"
	interactv1 "vw_video/api/v1/interact"
	"vw_video/internal/biz"
	"vw_video/internal/pkg/ecode/errdef"
	"vw_video/internal/service"

	kerr "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

// favoriteCleanupRPCRepo 验证新清理 RPC 确实到达用例且在事务提交后返回。
type favoriteCleanupRPCRepo struct {
	biz.InteractRepo       // 本测试不使用普通互动方法。
	userID           int64 // 实际请求清理的账号。
	failure          error // 模拟注销状态拒绝或用户服务故障。
	commits          int   // 成功完成的清理事务数量。
}

// CheckUserDeleting 记录可信清理目标，并返回模拟账号状态错误。
func (r *favoriteCleanupRPCRepo) CheckUserDeleting(_ context.Context, userID int64) error {
	r.userID = userID
	return r.failure
}

// WithTx 模拟本地事务成功提交，仓储错误时不记录提交。
func (r *favoriteCleanupRPCRepo) WithTx(ctx context.Context, fn func(context.Context) error) error {
	if err := fn(ctx); err != nil {
		return err
	}
	r.commits++
	return nil
}

// DeleteUserFavoriteRelations 模拟统一删除本人全部关系，重复清理允许无记录。
func (r *favoriteCleanupRPCRepo) DeleteUserFavoriteRelations(context.Context, int64) error {
	return nil
}

// TestCleanupUserFavoritesGRPC 使用生成的客户端及服务注册，验证成功、拒绝和错误码传递。
func TestCleanupUserFavoritesGRPC(t *testing.T) {
	logger := log.NewStdLogger(io.Discard)
	repo := &favoriteCleanupRPCRepo{}
	svc := service.NewInteractService(biz.NewInteractUseCase(repo, nil, repo, logger), logger)
	listener := bufconn.Listen(1024 * 1024)
	server := grpc.NewServer(grpc.UnaryInterceptor(func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		resp, err := handler(ctx, req)
		return resp, helper.WithRPCBusinessCode(err)
	}))
	interactv1.RegisterVideoInteractServer(server, svc)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { server.Stop(); _ = listener.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := grpc.DialContext(ctx, "passthrough:///favorite-cleanup", grpc.WithBlock(), grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := interactv1.NewVideoInteractClient(conn)
	repo.failure = errors.New("account status unavailable")
	if response, err := client.CleanupUserVideos(ctx, &interactv1.CleanupUserVideosReq{UserId: 7}); err == nil || response != nil || repo.userID != 7 {
		t.Fatalf("视频清理未先验证账号状态: %v", err)
	}
	repo.failure = nil
	resp, err := client.CleanupUserFavorites(ctx, &interactv1.CleanupUserFavoritesReq{UserId: 9007199254740993})
	if err != nil || resp == nil {
		t.Fatalf("清理 RPC 未正确执行: %v", err)
	}
	if repo.userID != 9007199254740993 || repo.commits != 1 {
		t.Fatal("清理 RPC 的用户 ID 或事务次数错误")
	}
	repo.failure = errdef.ErrFavoriteServiceUnavailable
	_, err = client.CleanupUserFavorites(ctx, &interactv1.CleanupUserFavoritesReq{UserId: 7})
	if err == nil || kerr.FromError(err).Reason != errdef.ErrFavoriteServiceUnavailable.Reason || repo.commits != 1 {
		t.Fatalf("校验失败后执行了清理: %v", err)
	}
	_, err = svc.CleanupUserFavorites(context.Background(), &interactv1.CleanupUserFavoritesReq{})
	if !errors.Is(err, biz.ErrInvalidInteractionIdentity) {
		t.Fatalf("非法用户未拒绝: %v", err)
	}
}
