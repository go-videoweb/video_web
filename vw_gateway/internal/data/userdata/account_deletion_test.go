package userdata

import (
	"context"
	"errors"
	"testing"
	idv1 "vw_user/api/v1/identity"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/emptypb"
)

// accountDeletionClient 验证网关只发起一次首次注销请求，不组合其他业务或传递重试轮次。
type accountDeletionClient struct {
	idv1.IdentityClient                 // 本测试不调用的其他身份 RPC。
	calls               int             // 首次注销调用次数。
	ctx                 context.Context // 期望沿用的请求上下文。
	err                 error           // 下游原始错误。
}

// DeleteAccount 验证参数及上下文，模拟下游成功或原始业务故障。
func (c *accountDeletionClient) DeleteAccount(ctx context.Context, req *idv1.DeleteAccountReq, _ ...grpc.CallOption) (*emptypb.Empty, error) {
	c.calls++
	if ctx != c.ctx || req.UserId != 7 || req.Password != "current-password" {
		return nil, errors.New("首次注销转发身份或密码错误")
	}
	return &emptypb.Empty{}, c.err
}

// TestDeleteAccountForwarding 验证单次 RPC 及原始错误透传，不连接任何服务。
func TestDeleteAccountForwarding(t *testing.T) {
	failure := errors.New("user cleanup unavailable")
	for _, downstreamErr := range []error{nil, failure} {
		ctx := context.Background()
		client := &accountDeletionClient{ctx: ctx, err: downstreamErr}
		err := (&userIdentityRepo{data: &Data{userIdentityClient: client}}).DeleteAccount(ctx, 7, "current-password")
		if !errors.Is(err, downstreamErr) || client.calls != 1 {
			t.Fatal("RPC 错误被吞掉或发生额外调用", err, client.calls)
		}
	}
}
