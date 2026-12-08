package data

import (
	"context"

	"async_service/internal/biz"
)

// accountDeletionRetryRepo 是待接入用户服务 RPC 的仓储实现，不伪报任务已经完成。
type accountDeletionRetryRepo struct{}

// NewAccountDeletionRetryRepo 提供明确的未接入实现，不创建 gRPC 客户端或发起 RPC。
func NewAccountDeletionRetryRepo() biz.AccountDeletionRetryRepo {
	return &accountDeletionRetryRepo{}
}

// RetryAccountDeletion 返回尚未接入，真实调用及其结果转换留在下一步实施。
func (r *accountDeletionRetryRepo) RetryAccountDeletion(ctx context.Context, userID int64, retryCount uint32) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return biz.ErrAccountDeletionRetryNotConfigured
}
