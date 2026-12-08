package service

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"async_service/internal/biz"
	"util/retrytask"
)

// RetryService 校验异步消息并分发到对应业务用例，不管理订阅或消息确认。
type RetryService struct {
	deletion *biz.AccountDeletionRetryUsecase // 当前已登记的注销重试用例。
}

// NewRetryService 装配任务入口，正式消费仍等待下一步接入真实 RPC 后启用。
func NewRetryService(deletion *biz.AccountDeletionRetryUsecase) *RetryService {
	return &RetryService{deletion: deletion}
}

// HandleRetry 校验消息并转换为业务输入，receivedAt 由 server 在接收时记录。
// 返回 nil 才允许传输层确认消息；业务检查和退避策略交给 biz。
func (s *RetryService) HandleRetry(ctx context.Context, body []byte, receivedAt time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	params, err := decodeAccountDeletion(body)
	if err != nil {
		return err
	}
	return s.deletion.RetryAccountDeletion(ctx, biz.AccountDeletionRetryTask{
		UserID:     params.UserID,
		RetryCount: params.RetryCount,
		ReceivedAt: receivedAt,
	})
}

// decodeAccountDeletion 做消息格式和参数有效性校验，不决定业务允许的最大重试轮次。
// 只接受已登记的服务与方法，以及字符串形式的正 int64 用户 ID。
func decodeAccountDeletion(body []byte) (retrytask.AccountDeletionParams, error) {
	var message retrytask.Message
	if err := json.Unmarshal(body, &message); err != nil {
		return retrytask.AccountDeletionParams{}, errors.New("重试消息不是有效的 JSON 对象")
	}
	if message.Version != retrytask.Version {
		return retrytask.AccountDeletionParams{}, errors.New("不支持的重试消息版本")
	}
	if message.Service != retrytask.UserService {
		return retrytask.AccountDeletionParams{}, errors.New("未登记的重试目标服务")
	}
	if message.Method != retrytask.AccountDeletionMethod {
		return retrytask.AccountDeletionParams{}, errors.New("未登记的重试方法")
	}
	var params retrytask.AccountDeletionParams
	if err := json.Unmarshal(message.Params, &params); err != nil {
		return retrytask.AccountDeletionParams{}, errors.New("注销重试参数格式无效")
	}
	if params.UserID <= 0 {
		return retrytask.AccountDeletionParams{}, errors.New("待注销用户 ID 必须大于零")
	}
	if params.RetryCount == 0 {
		return retrytask.AccountDeletionParams{}, errors.New("注销重试轮次必须大于零")
	}
	return params, nil
}
