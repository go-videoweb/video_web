// Package retrytask 定义跨服务重试消息，不依赖具体业务服务的 proto 或 RabbitMQ 客户端。
package retrytask

import (
	"encoding/json"
	"errors"
	"fmt"
)

const (
	Version                   uint32 = 1                       // 当前消息格式版本。
	UserService                      = "videoweb.user.service" // 通过 Consul 发现的逻辑服务名。
	AccountDeletionMethod            = "RetryAccountDeletion"  // 已登记的注销续办 RPC。
	MaxAccountDeletionRetries uint32 = 5                       // 首次同步执行之后最多五轮自动重试。
)

// Message 是重试任务的统一外壳，方法和参数由消费者按登记的处理器解释。
type Message struct {
	Version uint32          `json:"version"` // 消息格式版本。
	Service string          `json:"service"` // 目标逻辑服务，不携带实例 IP 列表。
	Method  string          `json:"method"`  // 已登记的 RPC 方法名。
	Params  json.RawMessage `json:"params"`  // 对应 RPC 的 JSON 参数对象。
}

// AccountDeletionParams 只包含可信后台续办需要的参数，不包含密码或登录 token。
type AccountDeletionParams struct {
	UserID     int64  `json:"user_id,string"` // 已进入注销中的用户 ID，以字符串编码避免精度损失。
	RetryCount uint32 `json:"retry_count"`    // 即将执行的自动重试轮次，取值 1 至 5。
}

// NewAccountDeletion 校验注销参数并创建外壳，不计算延迟或选择服务实例。
func NewAccountDeletion(userID int64, retryCount uint32) (Message, error) {
	if userID <= 0 {
		return Message{}, errors.New("待注销用户 ID 必须大于零")
	}
	if retryCount == 0 || retryCount > MaxAccountDeletionRetries {
		return Message{}, errors.New("注销重试轮次必须为 1 至 5")
	}
	params, err := json.Marshal(AccountDeletionParams{UserID: userID, RetryCount: retryCount})
	if err != nil {
		return Message{}, err
	}
	return Message{
		Version: Version,
		Service: UserService,
		Method:  AccountDeletionMethod,
		Params:  params,
	}, nil
}

// AccountDeletionMessageID 标识某个用户的一轮任务，供追踪使用，不代表自动去重。
func AccountDeletionMessageID(userID int64, retryCount uint32) string {
	return fmt.Sprintf("account.delete:%d:%d", userID, retryCount)
}

// DecodeAccountDeletion 校验消息版本、已登记的服务与方法，以及注销参数。
// 不接受数值形式的 user_id；沿用生产者的字符串 int64 契约，不动态调用任意 RPC。
func DecodeAccountDeletion(body []byte) (AccountDeletionParams, error) {
	var message Message
	if err := json.Unmarshal(body, &message); err != nil {
		return AccountDeletionParams{}, errors.New("重试消息不是有效的 JSON 对象")
	}
	if message.Version != Version {
		return AccountDeletionParams{}, errors.New("不支持的重试消息版本")
	}
	if message.Service != UserService {
		return AccountDeletionParams{}, errors.New("未登记的重试目标服务")
	}
	if message.Method != AccountDeletionMethod {
		return AccountDeletionParams{}, errors.New("未登记的重试方法")
	}
	var params AccountDeletionParams
	if err := json.Unmarshal(message.Params, &params); err != nil {
		return AccountDeletionParams{}, errors.New("注销重试参数格式无效")
	}
	if params.UserID <= 0 {
		return AccountDeletionParams{}, errors.New("待注销用户 ID 必须大于零")
	}
	if params.RetryCount == 0 || params.RetryCount > MaxAccountDeletionRetries {
		return AccountDeletionParams{}, errors.New("注销重试轮次必须为 1 至 5")
	}
	return params, nil
}
