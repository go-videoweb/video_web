package service_test

import (
	"context"
	"errors"
	"io"
	"net"
	"strconv"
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

// interactionCleanupRPCRepo 记录清理 RPC 的身份、三类删除调用及提交次数。
type interactionCleanupRPCRepo struct {
	biz.InteractRepo        // 未使用的普通互动操作。
	userID           int64  // 注销校验实际收到的身份。
	fault            error  // 模拟用户状态拒绝或 RPC 故障。
	deletes          [3]int // 评论点赞、弹幕点赞、视频状态删除的调用次数。
	commits          int    // 成功提交次数。
}

// CheckUserDeleting 记录目标身份，状态拒绝时阻止事务开始。
func (r *interactionCleanupRPCRepo) CheckUserDeleting(_ context.Context, userID int64) error {
	r.userID = userID
	return r.fault
}

// WithTx 模拟成功提交，仅在三个清理操作成功后增加提交次数。
func (r *interactionCleanupRPCRepo) WithTx(ctx context.Context, fn func(context.Context) error) error {
	if err := fn(ctx); err != nil {
		return err
	}
	r.commits++
	return nil
}

// DeleteUserCommentLikes 记录评论点赞清理调用，不修改评论内容或统计。
func (r *interactionCleanupRPCRepo) DeleteUserCommentLikes(context.Context, int64) error {
	r.deletes[0]++
	return nil
}

// DeleteUserBarrageLikes 记录弹幕点赞清理调用，不修改弹幕内容或统计。
func (r *interactionCleanupRPCRepo) DeleteUserBarrageLikes(context.Context, int64) error {
	r.deletes[1]++
	return nil
}

// DeleteUserVideoStatuses 记录整条个人视频状态的硬删除调用。
func (r *interactionCleanupRPCRepo) DeleteUserVideoStatuses(context.Context, int64) error {
	r.deletes[2]++
	return nil
}

// TestCleanupUserInteractionsGRPC 验证生成客户端、服务注册、大用户 ID 和失败时不返回成功。
func TestCleanupUserInteractionsGRPC(t *testing.T) {
	logger := log.NewStdLogger(io.Discard)
	repo := &interactionCleanupRPCRepo{}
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
	conn, err := grpc.DialContext(ctx, "passthrough:///interaction-cleanup", grpc.WithBlock(), grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := interactv1.NewVideoInteractClient(conn)
	resp, err := client.CleanupUserInteractions(ctx, &interactv1.CleanupUserInteractionsReq{UserId: 9007199254740993})
	if err != nil || resp == nil {
		t.Fatalf("清理 RPC 失败: %v", err)
	}
	if repo.userID != 9007199254740993 || repo.deletes != [3]int{1, 1, 1} || repo.commits != 1 {
		t.Fatalf("清理身份或调用次数错误: %+v", repo)
	}
	repo.fault = errors.New("user status unavailable")
	resp, err = client.CleanupUserInteractions(ctx, &interactv1.CleanupUserInteractionsReq{UserId: 7})
	if err == nil || resp != nil || repo.commits != 1 {
		t.Fatalf("状态校验失败仍返回成功: %v", err)
	}
	if repo.deletes != [3]int{1, 1, 1} {
		t.Fatal("状态校验失败后仍删除了数据")
	}
	_, err = client.CleanupUserInteractions(ctx, &interactv1.CleanupUserInteractionsReq{})
	actual := kerr.FromError(err)
	if err == nil || actual.Reason != errdef.ErrInvalidInteractionIdentity.Reason || actual.Metadata[helper.RPCBusinessCodeKey] != strconv.Itoa(int(errdef.ErrInvalidInteractionIdentity.Code)) {
		t.Fatalf("非法身份错误未跨 RPC 保留: %v", err)
	}
}
