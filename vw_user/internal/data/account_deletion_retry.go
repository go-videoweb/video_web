package data

import (
	"context"
	idv1 "vw_user/api/v1/identity"
	"vw_user/internal/biz"
	"vw_user/internal/pkg/ecode/errdef"
)

// accountDeletionRetrySender 是消息队列尚未接入时的明确失败实现，不暂存任务或伪报发送成功。
type accountDeletionRetrySender struct{}

// NewAccountDeletionRetrySender 提供预留发送接口，后续接入 async_service 时替换实现。
func NewAccountDeletionRetrySender() biz.AccountDeletionRetrySender {
	return &accountDeletionRetrySender{}
}

// SendAccountDeletionRetry 不触碰队列，明确告知调用方当前还不能安排自动重试。
func (s *accountDeletionRetrySender) SendAccountDeletionRetry(ctx context.Context, task *idv1.RetryAccountDeletionReq) error {
	return errdef.ErrAccountDeletionRetryNotConfigured
}
