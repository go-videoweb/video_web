package data

import (
	"context"
	"fmt"

	"github.com/go-kratos/kratos/v2/registry"
	"github.com/google/wire"
	"github.com/redis/go-redis/v9"
	"util/naming"
	"vw_gateway/internal/conf"
	"vw_gateway/internal/data/userdata"
	"vw_gateway/internal/data/videodata"
)

// ProviderSet 装配 Nacos 注册发现、仓储及 gRPC 客户端。
var ProviderSet = wire.NewSet(
	NewNamingRegistry,
	wire.Bind(new(registry.Registrar), new(*naming.Registry)),
	wire.Bind(new(registry.Discovery), new(*naming.Registry)),
	NewRedisClusterClient,

	userdata.NewData,
	userdata.NewUserIdentityRepo,
	userdata.NewCaptchaRepo,
	userdata.NewUserFileRepo,
	userdata.NewFollowRepo,
	userdata.NewUserInfoRepo,
	userdata.NewFavoritesRepo,
	userdata.NewUserIdentityClient,
	userdata.NewUserinfoClient,
	userdata.NewCaptchaClient,
	userdata.NewFileClient,
	userdata.NewFavoritesClient,
	userdata.NewFollowClient,

	videodata.NewData,
	videodata.NewSagaEndpoints,
	videodata.NewVideoInfoRepo,
	videodata.NewInteractRepo,
	videodata.NewVideoCommentRepo,
	videodata.NewVideoInfoClient,
	videodata.NewVideoInteractClient,
	videodata.NewVideoCommentClient,
)

func NewRedisClusterClient(c *conf.Data) *redis.ClusterClient {
	var address []string
	ipAddress := c.RedisCluster.Host
	for _, port := range c.RedisCluster.Port {
		address = append(address, fmt.Sprintf("%s:%s", ipAddress, port))
	}
	redisCluster := redis.NewClusterClient(&redis.ClusterOptions{
		Addrs:        address,
		Password:     c.RedisCluster.Password,
		PoolSize:     int(c.RedisCluster.PoolSize),
		MinIdleConns: int(c.RedisCluster.MinIdleConns),
		MaxRetries:   int(c.RedisCluster.MaxRetries),
		DialTimeout:  c.RedisCluster.DialTimeout.AsDuration(),
		ReadTimeout:  c.RedisCluster.ReadTimeout.AsDuration(),
		WriteTimeout: c.RedisCluster.WriteTimeout.AsDuration(),
		PoolTimeout:  c.RedisCluster.PoolTimeout.AsDuration(),
	})
	err := redisCluster.ForEachShard(context.Background(), func(ctx context.Context, shard *redis.Client) error {
		return shard.Ping(ctx).Err()
	})
	if err != nil {
		panic(err)
	}
	return redisCluster
}

// NewNamingRegistry 根据网关的 registry.nacos 配置创建供注册、发现共用的客户端。
// 输入为本地 YAML 解析后的配置。返回实例、关闭回调和初始化错误。
// 示例：本地开发可指定 address 为 127.0.0.1:8848。
func NewNamingRegistry(c *conf.Registry) (*naming.Registry, func(), error) {
	n := c.GetNacos()
	return naming.New(naming.Config{
		Address: n.GetAddress(), NamespaceID: n.GetNamespaceId(), Group: n.GetGroup(),
		Timeout: n.GetTimeout().AsDuration(), Username: n.GetUsername(), Password: n.GetPassword(),
	})
}
