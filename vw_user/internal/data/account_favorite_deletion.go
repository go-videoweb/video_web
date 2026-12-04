package data

import (
	"context"
	"github.com/go-kratos/kratos/contrib/registry/consul/v2"
	"github.com/go-kratos/kratos/v2/middleware/recovery"
	"github.com/go-kratos/kratos/v2/middleware/tracing"
	"github.com/go-kratos/kratos/v2/transport/grpc"
	consulAPI "github.com/hashicorp/consul/api"
	"vw_user/internal/biz"
	"vw_user/internal/conf"
	interactv1 "vw_video/api/v1/interact"
)

// videoAccountDeletionRepo 仅代理视频清理 RPC，不访问视频域数据库或管理事务。
type videoAccountDeletionRepo struct {
	client interactv1.VideoInteractClient // 通过 Consul 发现的视频服务客户端。
}

// NewVideoAccountDeletionRepo 使用用户服务已有的 Consul 地址发现视频服务，返回连接清理回调。
// 端点与视频服务注册名称一致；这里只创建客户端，不在用户服务启动时执行清理。
func NewVideoAccountDeletionRepo(c *conf.Registry) (biz.VideoAccountDeletionRepo, func(), error) {
	config := consulAPI.DefaultConfig()
	config.Address = c.Consul.Address
	config.Scheme = c.Consul.Scheme
	client, err := consulAPI.NewClient(config)
	if err != nil {
		return nil, nil, err
	}
	conn, err := grpc.DialInsecure(context.Background(),
		grpc.WithEndpoint("discovery:///videoweb.video.service"),
		grpc.WithDiscovery(consul.New(client, consul.WithHealthCheck(false))),
		grpc.WithMiddleware(recovery.Recovery(), tracing.Client()))
	if err != nil {
		return nil, nil, err
	}
	return &videoAccountDeletionRepo{client: interactv1.NewVideoInteractClient(conn)}, func() { _ = conn.Close() }, nil
}

// CleanupUserFavorites 传递原请求上下文，只在视频服务明确提交成功后返回成功。
// 超时或 RPC 故障原样返回，调用方保留收藏夹并可重试完整清理用例。
func (r *videoAccountDeletionRepo) CleanupUserFavorites(ctx context.Context, userID int64) error {
	_, err := r.client.CleanupUserFavorites(ctx, &interactv1.CleanupUserFavoritesReq{UserId: userID})
	return err
}

// CleanupUserInteractions 复用视频客户端，不在用户服务操作视频域个人状态表。
func (r *videoAccountDeletionRepo) CleanupUserInteractions(ctx context.Context, userID int64) error {
	_, err := r.client.CleanupUserInteractions(ctx, &interactv1.CleanupUserInteractionsReq{UserId: userID})
	return err
}

// CleanupUserVideos 等待视频记录和文件清理完成，沿用调用方 ctx，不包在用户本地事务中。
func (r *videoAccountDeletionRepo) CleanupUserVideos(ctx context.Context, userID int64) error {
	_, err := r.client.CleanupUserVideos(ctx, &interactv1.CleanupUserVideosReq{UserId: userID})
	return err
}
