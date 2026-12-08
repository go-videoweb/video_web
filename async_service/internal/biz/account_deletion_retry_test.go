package biz

import (
	"context"
	"errors"
	"testing"
	"time"
)

// retryRepoFunc 使用测试函数实现外部调用，不建立真实客户端。
type retryRepoFunc func(ctx context.Context, userID int64, retryCount uint32) error

// RetryAccountDeletion 将参数原样交给测试函数。
func (f retryRepoFunc) RetryAccountDeletion(ctx context.Context, userID int64, retryCount uint32) error {
	return f(ctx, userID, retryCount)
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
		}))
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
	}))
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
	}))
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
	}))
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
