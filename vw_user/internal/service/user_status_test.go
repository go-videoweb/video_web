package service

import (
	"context"
	kerr "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"io"
	"net"
	"strconv"
	"testing"
	"time"
	"util/helper"
	idv1 "vw_user/api/v1/identity"
	"vw_user/internal/biz"
	"vw_user/internal/pkg/ecode/errdef"
)

// statusRPCRepo 模拟状态读取，验证新 RPC 的用户身份与错误传递。
type statusRPCRepo struct {
	biz.UserIdentityRepo       // 未使用的身份操作。
	userID               int64 // RPC 实际传入的用户 ID。
}

// GetUserStatus 为不同用户返回正常、注销中或不存在结果。
func (r *statusRPCRepo) GetUserStatus(_ context.Context, userID int64) (int64, error) {
	r.userID = userID
	switch userID {
	case 7:
		return biz.UserStatusActive, nil
	case 8:
		return biz.UserStatusDeleting, nil
	default:
		return 0, errdef.ErrUserNotFoundByID
	}
}

// TestCheckUserActiveGRPC 验证真实生成客户端与服务注册，以及自定义错误码跨 RPC 保留。
func TestCheckUserActiveGRPC(t *testing.T) {
	logger := log.NewStdLogger(io.Discard)
	repo := &statusRPCRepo{}
	service := NewUserIdentityService(biz.NewUserIdentityUsecase(repo, nil, nil, logger), nil, logger)
	listener := bufconn.Listen(1024 * 1024)
	server := grpc.NewServer(grpc.UnaryInterceptor(func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		resp, err := handler(ctx, req)
		return resp, helper.WithRPCBusinessCode(err)
	}))
	idv1.RegisterIdentityServer(server, service)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { server.Stop(); _ = listener.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := grpc.DialContext(ctx, "passthrough:///user-status", grpc.WithBlock(), grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := idv1.NewIdentityClient(conn)
	// 清理校验使用独立 RPC，正常账号不能因为已有登录态而获得清理权限。
	for _, tc := range []struct {
		id   int64       // 待清理用户 ID。
		want *kerr.Error // 预期业务错误，nil 表示已经进入注销中。
	}{
		{id: 8},
		{id: 7, want: errdef.ErrAccountDeletionNotReady},
		{id: 9, want: errdef.ErrUserNotFoundByID},
		{id: 0, want: errdef.ErrInvalidUserID},
	} {
		resp, err := client.CheckUserDeleting(ctx, &idv1.CheckUserDeletingReq{UserId: tc.id})
		if tc.want == nil {
			if err != nil || resp == nil || repo.userID != tc.id {
				t.Fatalf("注销状态 RPC 失败: %v", err)
			}
			continue
		}
		actual := kerr.FromError(err)
		if err == nil || actual.Reason != tc.want.Reason || actual.Metadata[helper.RPCBusinessCodeKey] != strconv.Itoa(int(tc.want.Code)) {
			t.Fatalf("注销状态错误未跨 RPC 保留: %v", err)
		}
	}
	for _, tc := range []struct {
		id   int64       // RPC 输入用户 ID。
		want *kerr.Error // 预期业务错误，nil 表示账号正常。
	}{
		{id: 7},
		{id: 8, want: errdef.ErrUserAccountUnavailable},
		{id: 9, want: errdef.ErrUserNotFoundByID},
		{id: 0, want: errdef.ErrInvalidUserID},
	} {
		resp, err := client.CheckUserActive(ctx, &idv1.CheckUserActiveReq{UserId: tc.id})
		if tc.want == nil {
			if err != nil || resp == nil || repo.userID != tc.id {
				t.Fatalf("正常账号 RPC 失败: %v", err)
			}
			continue
		}
		actual := kerr.FromError(err)
		if err == nil || actual.Reason != tc.want.Reason || actual.Metadata[helper.RPCBusinessCodeKey] != strconv.Itoa(int(tc.want.Code)) {
			t.Fatalf("账号错误未跨 RPC 保留: %v", err)
		}
	}
}
