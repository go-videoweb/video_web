package biz

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	kerr "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"util/helper"
)

// retryRepoFunc 使用测试函数实现外部调用，不建立真实客户端。
type retryRepoFunc func(ctx context.Context, userID int64, retryCount uint32) error

// RetryAccountDeletion 将参数原样交给测试函数。
func (f retryRepoFunc) RetryAccountDeletion(ctx context.Context, userID int64, retryCount uint32) error {
	return f(ctx, userID, retryCount)
}

// TestAccountDeletionRetryResults 验证跨 gRPC 后按主 reason 和交接元数据分类，不误确认失败。
func TestAccountDeletionRetryResults(t *testing.T) {
	scheduled := kerr.New(4999, "ACCOUNT_DELETION_RETRY_SCHEDULED", "changed message").WithMetadata(map[string]string{
		"retry_scheduled": "true",
		"retry_count":     "2",
	})
	failed := kerr.New(4999, "ACCOUNT_DELETION_FAILED", "changed message")
	writeFailed := kerr.New(4999, "ACCOUNT_DELETION_FAILURE_STATE_WRITE_FAILED", "not saved").WithCause(failed)
	cases := []struct {
		name      string // 测试结果分支。
		round     uint32 // 当前自动重试轮次。
		err       error  // 用户服务返回的原始错误。
		completed bool   // 是否允许确认当前消息。
	}{
		{name: "deleted_or_missing", round: 1, completed: true},
		{name: "next_round_published", round: 1, err: scheduled, completed: true},
		{name: "terminal_state_saved", round: 5, err: failed, completed: true},
		{name: "already_terminal", round: 1, err: failed, completed: true},
		{name: "terminal_write_failed", round: 5, err: writeFailed},
		{name: "publish_failed", round: 1, err: kerr.New(4999, "ACCOUNT_DELETION_RETRY_PUBLISH_FAILED", "failed")},
		{name: "flag_missing", round: 1, err: kerr.New(4999, "ACCOUNT_DELETION_RETRY_SCHEDULED", "not confirmed")},
		{name: "round_mismatch", round: 2, err: scheduled},
		{name: "no_sixth_round", round: 5, err: scheduled.WithMetadata(map[string]string{"retry_scheduled": "true", "retry_count": "6"})},
		{name: "not_deleting", round: 1, err: kerr.New(4999, "ACCOUNT_DELETION_NOT_READY", "not ready")},
		{name: "message_is_not_reason", round: 1, err: errors.New("ACCOUNT_DELETION_FAILED")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			rpcErr := tc.err
			if rpcErr != nil {
				// 模拟用户服务的错误中间件和真实 gRPC ErrorInfo 序列化。
				rpcErr = kerr.FromError(helper.WithRPCBusinessCode(rpcErr)).GRPCStatus().Err()
			}
			u := NewAccountDeletionRetryUsecase(retryRepoFunc(func(ctx context.Context, userID int64, retryCount uint32) error {
				calls++
				if userID != 7 || retryCount != tc.round {
					t.Fatal("消费者改变了用户或轮次")
				}
				return rpcErr
			}), log.NewStdLogger(io.Discard))
			err := u.RetryAccountDeletion(context.Background(), AccountDeletionRetryTask{
				UserID:     7,
				RetryCount: tc.round,
				ReceivedAt: time.Now().Add(-time.Hour),
			})
			if (err == nil) != tc.completed || calls != 1 {
				t.Fatal("本轮结果分类错误或重复调用 RPC", err, calls)
			}
		})
	}
}

// TestAccountDeletionRetryDelay 验证五轮等待都从接收时刻计算，且先等待再调用仓储。
func TestAccountDeletionRetryDelay(t *testing.T) {
	receivedAt := time.Now()
	delays := []time.Duration{64 * time.Second, 128 * time.Second, 256 * time.Second, 512 * time.Second, 1024 * time.Second}
	for i, delay := range delays {
		round := uint32(i + 1)
		waited := false
		called := false
		u := NewAccountDeletionRetryUsecase(retryRepoFunc(func(ctx context.Context, userID int64, retryCount uint32) error {
			if !waited || userID != 7 || retryCount != round {
				t.Fatal("等待顺序、用户 ID 或业务轮次错误")
			}
			called = true
			return nil
		}), nil)
		u.wait = func(ctx context.Context, due time.Time) error {
			if due != receivedAt.Add(delay) {
				t.Fatal("退避截止时刻错误", due)
			}
			waited = true
			return nil
		}
		err := u.RetryAccountDeletion(context.Background(), AccountDeletionRetryTask{
			UserID:     7,
			RetryCount: round,
			ReceivedAt: receivedAt,
		})
		if err != nil || !called {
			t.Fatal("本轮未完成", err)
		}
	}
}

// TestAccountDeletionRetryBusinessValidation 验证业务约束在等待和外部调用之前生效。
func TestAccountDeletionRetryBusinessValidation(t *testing.T) {
	u := NewAccountDeletionRetryUsecase(retryRepoFunc(func(ctx context.Context, userID int64, retryCount uint32) error {
		t.Fatal("无效任务调用了仓储")
		return nil
	}), nil)
	u.wait = func(ctx context.Context, due time.Time) error {
		t.Fatal("无效任务进入了等待")
		return nil
	}
	for _, task := range []AccountDeletionRetryTask{
		{UserID: 0, RetryCount: 1, ReceivedAt: time.Now()},
		{UserID: 7, RetryCount: 0, ReceivedAt: time.Now()},
		{UserID: 7, RetryCount: 6, ReceivedAt: time.Now()},
		{UserID: 7, RetryCount: 4294967295, ReceivedAt: time.Now()},
		{UserID: 7, RetryCount: 1},
	} {
		if err := u.RetryAccountDeletion(context.Background(), task); err == nil {
			t.Fatal("无效业务输入未被拒绝", task)
		}
	}
}

// TestAccountDeletionRetryCancellation 验证等待取消后不调用仓储。
func TestAccountDeletionRetryCancellation(t *testing.T) {
	u := NewAccountDeletionRetryUsecase(retryRepoFunc(func(ctx context.Context, userID int64, retryCount uint32) error {
		t.Error("取消后仍调用了仓储")
		return nil
	}), nil)
	started := make(chan struct{})
	u.wait = func(ctx context.Context, due time.Time) error {
		close(started)
		return waitUntil(ctx, due)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- u.RetryAccountDeletion(ctx, AccountDeletionRetryTask{
			UserID:     7,
			RetryCount: 1,
			ReceivedAt: time.Now(),
		})
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("没有进入退避等待")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("等待未响应取消")
	}
}

// TestAccountDeletionRetryRepoFailure 验证仓储错误向上传递，不伪报本轮成功。
func TestAccountDeletionRetryRepoFailure(t *testing.T) {
	sentinel := errors.New("repo failed")
	u := NewAccountDeletionRetryUsecase(retryRepoFunc(func(ctx context.Context, userID int64, retryCount uint32) error {
		return sentinel
	}), nil)
	err := u.RetryAccountDeletion(context.Background(), AccountDeletionRetryTask{
		UserID:     7,
		RetryCount: 1,
		ReceivedAt: time.Now().Add(-time.Hour),
	})
	if !errors.Is(err, sentinel) {
		t.Fatal("仓储错误丢失", err)
	}
}

// TestWaitUntil 验证过期截止时间无需重新等待，取消 context 不会被当作成功。
func TestWaitUntil(t *testing.T) {
	if err := waitUntil(context.Background(), time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := waitUntil(ctx, time.Now().Add(time.Hour)); !errors.Is(err, context.Canceled) {
		t.Fatal("取消状态未保留", err)
	}
}
