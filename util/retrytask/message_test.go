package retrytask

import (
	"encoding/json"
	"testing"
)

// TestAccountDeletionContract 验证大整数、消息外壳与续办参数的跨服务 JSON 契约。
func TestAccountDeletionContract(t *testing.T) {
	message, err := NewAccountDeletion(9223372036854775807, 5)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"version":1,"service":"videoweb.user.service","method":"RetryAccountDeletion","params":{"user_id":"9223372036854775807","retry_count":5}}`
	if string(body) != want {
		t.Fatalf("消息契约不一致: %s", body)
	}
	if AccountDeletionMessageID(7, 2) != "account.delete:7:2" {
		t.Fatal("消息追踪 ID 不正确")
	}
}

// TestAccountDeletionInvalidParams 验证首次同步轮次和超出上限的轮次不能进入后台队列。
func TestAccountDeletionInvalidParams(t *testing.T) {
	for _, count := range []uint32{0, 6} {
		if _, err := NewAccountDeletion(7, count); err == nil {
			t.Fatal("非法轮次未被拒绝")
		}
	}
	if _, err := NewAccountDeletion(0, 1); err == nil {
		t.Fatal("非法用户 ID 未被拒绝")
	}
}

// TestDecodeAccountDeletion 验证登记范围、参数类型、轮次及大整数 ID。
func TestDecodeAccountDeletion(t *testing.T) {
	message, err := NewAccountDeletion(9223372036854775807, 5)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(message)
	params, err := DecodeAccountDeletion(body)
	if err != nil || params.UserID != 9223372036854775807 || params.RetryCount != 5 {
		t.Fatal("生产者消息不能被正确解析", params, err)
	}
	invalid := []string{
		`null`,
		`[]`,
		`{`,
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
		if _, err := DecodeAccountDeletion([]byte(body)); err == nil {
			t.Fatalf("非法消息被接受: %s", body)
		}
	}
}
