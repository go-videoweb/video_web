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
	idv1 "vw_user/api/v1/identity"
	"vw_user/internal/biz"
	"vw_user/internal/data/dal/model"
	"vw_user/internal/pkg/ecode/errdef"

	kerr "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

// deletionRPCRepo 在身份仓储边界提供缺失用户、会话故障和失败状态，实际执行身份及编排用例。
type deletionRPCRepo struct {
	biz.UserIdentityRepo        // 本测试不调用的身份操作。
	userID               int64  // RPC 传入的目标账号。
	password             string // 实际用于密码校验的输入。
	status               int64  // 账号当前状态。
	missing              bool   // 用户是否已经硬删除。
}

// GetUserForDeletion 返回状态快照或用户缺失错误，不访问真实数据库。
func (r *deletionRPCRepo) GetUserForDeletion(ctx context.Context, userID int64) (*model.User, error) {
	r.userID = userID
	if r.missing {
		return nil, errdef.ErrUserNotFoundByID
	}
	return &model.User{UserID: userID, Status: r.status, Password: "stored-hash"}, nil
}

// GetUserStatus 为真实内部续办用例提供当前状态。
func (r *deletionRPCRepo) GetUserStatus(ctx context.Context, userID int64) (int64, error) {
	r.userID = userID
	if r.missing {
		return 0, errdef.ErrUserNotFoundByID
	}
	return r.status, nil
}

// CheckPassword 验证 RPC 将原密码准确传至身份用例，不在日志中记录输入。
func (r *deletionRPCRepo) CheckPassword(ctx context.Context, password, hashedPassword string) error {
	r.password = password
	if password != "current-password" || hashedPassword != "stored-hash" {
		return errdef.ErrUserPasswordError
	}
	return nil
}

// DeleteCachedAccessToken 注入会话清理故障，使真实流程在执行其他清理步骤前进入重试分支。
func (r *deletionRPCRepo) DeleteCachedAccessToken(ctx context.Context, userID string) error {
	return errors.New("session cleanup failed")
}

// deletionRPCSender 模拟真实发送边界，记录续办轮次而非替换编排用例。
type deletionRPCSender struct {
	retryCount uint32 // 最近一次尝试发送的轮次。
	err        error  // 发送接口返回的故障。
}

// SendAccountDeletionRetry 记录新任务，用于验证 RPC 的轮次进入真实业务计算。
func (s *deletionRPCSender) SendAccountDeletionRetry(ctx context.Context, task *idv1.RetryAccountDeletionReq) error {
	s.retryCount = task.RetryCount
	return s.err
}

// TestAccountDeletionGRPC 验证生成客户端、实际服务注册及各种业务结果的跨 RPC 错误码、metadata。
func TestAccountDeletionGRPC(t *testing.T) {
	logger := log.NewStdLogger(io.Discard)
	r := &deletionRPCRepo{}
	sender := &deletionRPCSender{}
	identity := biz.NewUserIdentityUsecase(r, nil, nil, logger)
	// 这些 RPC 场景均在账号状态或会话故障处结束；完整清理由 biz 的真实用例组装测试覆盖。
	w := biz.NewAccountDeletionWorkflow(r, identity, nil, nil, nil, nil, sender, logger)
	listener := bufconn.Listen(1024 * 1024)
	server := grpc.NewServer(grpc.UnaryInterceptor(func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		resp, err := handler(ctx, req)
		return resp, helper.WithRPCBusinessCode(err)
	}))
	idv1.RegisterIdentityServer(server, NewUserIdentityService(identity, w, logger))
	go server.Serve(listener)
	t.Cleanup(func() { server.Stop(); _ = listener.Close() })
	conn, err := grpc.NewClient("passthrough:///account-deletion", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	client := idv1.NewIdentityClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, want := range []*kerr.Error{nil, errdef.ErrAccountDeletionRetryScheduled, errdef.ErrAccountDeletionRetryPublishFailed, errdef.ErrAccountDeletionFailed} {
		r.missing, r.status, r.password = want == nil, biz.UserStatusDeleting, ""
		sender.err, sender.retryCount = nil, 0
		if want == errdef.ErrAccountDeletionFailed {
			r.status = biz.UserStatusDeletionFailed
		}
		if want == errdef.ErrAccountDeletionRetryPublishFailed {
			sender.err = errdef.ErrAccountDeletionRetryNotConfigured
		}
		_, firstErr := client.DeleteAccount(ctx, &idv1.DeleteAccountReq{UserId: 7, Password: "current-password"})
		_, retryErr := client.RetryAccountDeletion(ctx, &idv1.RetryAccountDeletionReq{UserId: 7, RetryCount: 1})
		if r.userID != 7 {
			t.Fatal("目标身份没有准确转发", r.userID)
		}
		if !r.missing && r.password != "current-password" {
			t.Fatal("当前密码没有用于真实身份校验")
		}
		if want == errdef.ErrAccountDeletionRetryScheduled || want == errdef.ErrAccountDeletionRetryPublishFailed {
			if sender.retryCount != 2 {
				t.Fatal("续办轮次未进入下一轮计算", sender.retryCount)
			}
		}
		for _, got := range []error{firstErr, retryErr} {
			if want == nil {
				if got != nil {
					t.Fatal(got)
				}
				continue
			}
			if got == nil {
				t.Fatal("清理尚未完成仍报告成功")
			}
			actual := kerr.FromError(got)
			if actual.Reason != want.Reason || actual.Metadata[helper.RPCBusinessCodeKey] != strconv.Itoa(int(want.Code)) {
				t.Fatal("业务错误在 RPC 中丢失", actual)
			}
		}
	}
	fields := (&idv1.RetryAccountDeletionReq{}).ProtoReflect().Descriptor().Fields()
	if fields.Len() != 2 || fields.ByName("user_id") == nil || fields.ByName("retry_count") == nil {
		t.Fatal("续办任务契约不应携带密码或登录凭证")
	}
}
