package service

import (
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"testing"
	"time"
	"util/helper"
	api "vw_user/api/v1/userinfo"
	"vw_user/internal/biz"
	"vw_user/internal/domain"
	"vw_user/internal/pkg/ecode/errdef"

	kerr "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

// userInfoReadRPCRepo 模拟正常作者、已硬删除作者及数据库故障，验证错误经过真实 RPC 的结果。
type userInfoReadRPCRepo struct {
	biz.UserInfoRepo // 不使用的仓储操作。
}

// GetUserInfoByUserId 仅正常账号返回资料，不为已删除作者伪造占位资料。
func (r *userInfoReadRPCRepo) GetUserInfoByUserId(ctx context.Context, userID int64) (*domain.UserInfo, error) {
	switch userID {
	case 7:
		return &domain.UserInfo{UserId: 7, Username: "作者"}, nil
	case 8:
		return nil, errdef.ErrUserNotFoundByID
	default:
		return nil, errors.New("数据库不可用")
	}
}

// TestUserInfoMissingGRPC 验证正常资料及缺失、无效 ID、查询故障错误在生成客户端中保持可区分。
func TestUserInfoMissingGRPC(t *testing.T) {
	logger := log.NewStdLogger(io.Discard)
	u := biz.NewUserInfoUsecase(&userInfoReadRPCRepo{}, nil, logger)
	listener := bufconn.Listen(1024 * 1024)
	server := grpc.NewServer(grpc.UnaryInterceptor(func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		resp, err := handler(ctx, req)
		return resp, helper.WithRPCBusinessCode(err)
	}))
	api.RegisterUserinfoServer(server, NewUserInfoService(u, logger))
	go server.Serve(listener)
	t.Cleanup(func() { server.Stop(); _ = listener.Close() })
	conn, err := grpc.NewClient("passthrough:///userinfo-read",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	client := api.NewUserinfoClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, tc := range []struct {
		id   int64       // 请求的用户 ID。
		want *kerr.Error // 预期业务错误；nil 表示用户存在。
	}{
		{id: 7},
		{id: 8, want: errdef.ErrUserNotFoundByID},
		{id: 9, want: errdef.ErrGetUserInfoFailed},
		{id: 0, want: errdef.ErrInvalidUserID},
	} {
		resp, err := client.GetUserinfo(ctx, &api.UserinfoReq{UserId: tc.id})
		if tc.want == nil {
			if err != nil || resp.GetUserInfo().GetUserName() != "作者" {
				t.Fatalf("正常资料读取失败: %v %v", resp, err)
			}
			continue
		}
		actual := kerr.FromError(err)
		if err == nil || resp != nil {
			t.Fatalf("失败仍返回占位资料: %v %v", resp, err)
		}
		if actual.Metadata[helper.RPCBusinessCodeKey] != strconv.Itoa(int(tc.want.Code)) {
			t.Fatalf("业务码在 RPC 中丢失: %v", actual)
		}
		// 获取资料失败可能补充底层原因；它不能使用 USER_NOT_FOUND 的业务码或 reason。
		if tc.want != errdef.ErrGetUserInfoFailed && actual.Reason != tc.want.Reason {
			t.Fatalf("缺失或参数错误的 reason 不稳定: %v", actual)
		}
	}
}
