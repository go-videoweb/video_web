package data

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"util/retrytask"
	idv1 "vw_user/api/v1/identity"
	"vw_user/internal/biz"
	"vw_user/internal/conf"
	"vw_user/internal/pkg/ecode/errdef"

	"google.golang.org/protobuf/types/known/durationpb"
)

// deletionMessageRecorder 捕获消息内容，测试不连接 RabbitMQ 或数据库。
type deletionMessageRecorder struct {
	body      []byte // 最近发送的 JSON 消息。
	messageID string // 最近发送的消息属性 ID。
	calls     int    // 实际发送调用数。
	err       error  // 模拟发送失败。
}

// TestAccountDeletionSenderConfiguration 验证未配置及非法配置在连接外部服务前明确返回。
func TestAccountDeletionSenderConfiguration(t *testing.T) {
	sender, cleanup, err := NewAccountDeletionRetrySender(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	err = sender.SendAccountDeletionRetry(context.Background(), &idv1.RetryAccountDeletionReq{UserId: 7, RetryCount: 1})
	if !errors.Is(err, errdef.ErrAccountDeletionRetryNotConfigured) {
		t.Fatal("未配置发送器不能报告成功")
	}
	bad := &conf.Data{Rabbit: &conf.Data_Rabbit{Host: "127.0.0.1", Port: "65536", Username: "test", Password: "test", Vhost: "video_web"}}
	if _, _, err := NewAccountDeletionRetrySender(bad, nil); err == nil {
		t.Fatal("非法端口未被拒绝")
	}
	bad.Rabbit.Port = "5672"
	bad.Rabbit.DialTimeout = &durationpb.Duration{}
	if _, _, err := NewAccountDeletionRetrySender(bad, nil); err == nil {
		t.Fatal("显式的零超时未被拒绝")
	}
}

// PublishRetry 记录发送内容，保留传入的取消语义和模拟错误。
func (r *deletionMessageRecorder) PublishRetry(ctx context.Context, body []byte, messageID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.calls++
	r.body = append([]byte(nil), body...)
	r.messageID = messageID
	return r.err
}

// TestAccountDeletionSender 验证发送器只传当前轮次及逻辑服务，不包含密码或延迟字段。
func TestAccountDeletionSender(t *testing.T) {
	if biz.MaxAccountDeletionRetries != retrytask.MaxAccountDeletionRetries {
		t.Fatal("业务与消息轮次上限不同")
	}
	recorder := &deletionMessageRecorder{}
	sender := &accountDeletionRetrySender{publisher: recorder}
	if err := sender.SendAccountDeletionRetry(context.Background(), &idv1.RetryAccountDeletionReq{UserId: 7, RetryCount: 2}); err != nil {
		t.Fatal(err)
	}
	want := `{"version":1,"service":"videoweb.user.service","method":"RetryAccountDeletion","params":{"user_id":"7","retry_count":2}}`
	if string(recorder.body) != want || recorder.messageID != "account.delete:7:2" {
		t.Fatal("发送消息不符合契约")
	}
	var message retrytask.Message
	if err := json.Unmarshal(recorder.body, &message); err != nil {
		t.Fatal(err)
	}
	for _, task := range []*idv1.RetryAccountDeletionReq{nil, {UserId: 0, RetryCount: 1}, {UserId: 7, RetryCount: 0}, {UserId: 7, RetryCount: 6}} {
		if err := sender.SendAccountDeletionRetry(context.Background(), task); err == nil {
			t.Fatal("非法参数仍发送")
		}
	}
	if recorder.calls != 1 {
		t.Fatal("非法参数触发发送")
	}
	failure := errors.New("publisher failure")
	recorder.err = failure
	if err := sender.SendAccountDeletionRetry(context.Background(), &idv1.RetryAccountDeletionReq{UserId: 7, RetryCount: 1}); !errors.Is(err, failure) {
		t.Fatal("发送错误被吞掉")
	}
}
