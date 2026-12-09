package data

import (
	"context"
	"errors"

	"async_service/internal/biz"
	idv1 "vw_user/api/v1/identity"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/emptypb"
)

// accountDeletionClient 表达实际使用的用户服务 RPC，客户端在实例内复用。
type accountDeletionClient interface {
	RetryAccountDeletion(ctx context.Context, req *idv1.RetryAccountDeletionReq, opts ...grpc.CallOption) (*emptypb.Empty, error)
}

// accountDeletionRetryRepo 调用用户服务续办接口，不决定业务轮次或消息确认结果。
type accountDeletionRetryRepo struct {
	data *Data // 持有运行期建立的客户端，关闭时由 Data 统一释放。
}

// NewAccountDeletionRetryRepo 复用本实例的连接，不在构造阶段访问用户服务。
func NewAccountDeletionRetryRepo(d *Data) biz.AccountDeletionRetryRepo {
	return &accountDeletionRetryRepo{data: d}
}

// RetryAccountDeletion 原样传递用户 ID 和轮次，只调用一次，不自行重试或发布消息。
// Kratos 客户端按配置约束 RPC 超时，服务端返回的业务错误保留给 biz 分类。
func (r *accountDeletionRetryRepo) RetryAccountDeletion(ctx context.Context, userID int64, retryCount uint32) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.data.mu.Lock()
	client := r.data.identity
	r.data.mu.Unlock()
	if client == nil {
		return errors.New("用户服务 RPC 客户端尚未启动")
	}
	_, err := client.RetryAccountDeletion(ctx, &idv1.RetryAccountDeletionReq{
		UserId:     userID,
		RetryCount: retryCount,
	})
	return err
}
