package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"async_service/internal/biz"
	"util/retrytask"
)

// retryRepoRecorder 记录真实 service 和 biz 最终传入的参数，不连接真实用户服务。
type retryRepoRecorder struct {
	calls  int    // 外部调用次数。
	userID int64  // 最近一次用户 ID。
	round  uint32 // 最近一次轮次。
	err    error  // 模拟外部调用错误。
}

// RetryAccountDeletion 记录调用并返回指定结果。
func (r *retryRepoRecorder) RetryAccountDeletion(ctx context.Context, userID int64, retryCount uint32) error {
	r.calls++
	r.userID = userID
	r.round = retryCount
	return r.err
}

// TestRetryServiceValidation 验证无效消息不会穿过 service 和 biz 调用外部仓储。
func TestRetryServiceValidation(t *testing.T) {
	r := &retryRepoRecorder{}
	s := NewRetryService(biz.NewAccountDeletionRetryUsecase(r, nil))
	invalid := []string{
		`null`, `[]`, `{`,
		`{"version":2,"service":"videoweb.user.service","method":"RetryAccountDeletion"}`,
		`{"version":1,"service":"other","method":"RetryAccountDeletion"}`,
		`{"version":1,"service":"videoweb.user.service","method":"other"}`,
		`{"version":1,"service":"videoweb.user.service","method":"RetryAccountDeletion","params":null}`,
		`{"version":1,"service":"videoweb.user.service","method":"RetryAccountDeletion","params":{"user_id":7,"retry_count":1}}`,
		`{"version":1,"service":"videoweb.user.service","method":"RetryAccountDeletion","params":{"user_id":"0","retry_count":1}}`,
		`{"version":1,"service":"videoweb.user.service","method":"RetryAccountDeletion","params":{"user_id":"9223372036854775808","retry_count":1}}`,
		`{"version":1,"service":"videoweb.user.service","method":"RetryAccountDeletion","params":{"user_id":"7","retry_count":0}}`,
		`{"version":1,"service":"videoweb.user.service","method":"RetryAccountDeletion","params":{"user_id":"7","retry_count":6}}`,
	}
	for _, body := range invalid {
		if err := s.HandleRetry(context.Background(), []byte(body), time.Now().Add(-time.Hour)); err == nil {
			t.Fatalf("非法消息被接受: %s", body)
		}
	}
	if r.calls != 0 {
		t.Fatal("无效消息触发了外部调用")
	}
	// 数值有效但超过业务上限的轮次由 biz 拒绝，service 只负责解析和初步校验。
	body := []byte(`{"version":1,"service":"videoweb.user.service","method":"RetryAccountDeletion","params":{"user_id":"7","retry_count":6}}`)
	if _, err := decodeAccountDeletion(body); err != nil {
		t.Fatal("service 提前执行了业务轮次上限检查", err)
	}
}

// TestRetryServiceDispatch 验证大整数、原轮次和仓储错误在 service/biz 调用链中保留。
func TestRetryServiceDispatch(t *testing.T) {
	sentinel := errors.New("rpc not completed")
	r := &retryRepoRecorder{err: sentinel}
	s := NewRetryService(biz.NewAccountDeletionRetryUsecase(r, nil))
	message, err := retrytask.NewAccountDeletion(9223372036854775807, 5)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	err = s.HandleRetry(context.Background(), body, time.Now().Add(-time.Hour))
	if !errors.Is(err, sentinel) {
		t.Fatal("仓储错误未传回 service", err)
	}
	if r.calls != 1 || r.userID != 9223372036854775807 || r.round != 5 {
		t.Fatal("调用参数被改变", r)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.HandleRetry(ctx, body, time.Now()); !errors.Is(err, context.Canceled) || r.calls != 1 {
		t.Fatal("取消后仍处理了消息", err)
	}
}
