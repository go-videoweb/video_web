package userdata

import (
	"context"
	"errors"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/emptypb"
	"testing"
	idv1 "vw_user/api/v1/identity"
)

// accountStatusClient 记录内部状态 RPC，不连接真实用户服务。
type accountStatusClient struct {
	idv1.IdentityClient       // 未使用的身份 RPC。
	userID              int64 // 实际发送的用户 ID。
	err                 error // 下游返回的错误。
}

// CheckUserActive 记录请求并保留配置的下游结果。
func (c *accountStatusClient) CheckUserActive(_ context.Context, req *idv1.CheckUserActiveReq, _ ...grpc.CallOption) (*emptypb.Empty, error) {
	c.userID = req.UserId
	return &emptypb.Empty{}, c.err
}

// TestCheckUserActiveForwarding 验证大用户 ID 不截断，RPC 错误不被包装成成功。
func TestCheckUserActiveForwarding(t *testing.T) {
	failure := errors.New("user service unavailable")
	for _, want := range []error{nil, failure} {
		client := &accountStatusClient{err: want}
		repo := &userIdentityRepo{data: &Data{userIdentityClient: client}}
		err := repo.CheckUserActive(context.Background(), 9007199254740993)
		if !errors.Is(err, want) || client.userID != 9007199254740993 {
			t.Fatalf("账号状态 RPC 转发错误: %v，用户 %d", err, client.userID)
		}
	}
}
