package userdata_test

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/go-kratos/kratos/v2/config"
	"github.com/go-kratos/kratos/v2/config/file"
	"github.com/go-kratos/kratos/v2/registry"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"vw_gateway/internal/conf"
	"vw_gateway/internal/data/userdata"
	captv1 "vw_user/api/v1/captcha"
)

// TestClient 验证网关通过 Kratos 发现接口连接用户服务，无需启动外部注册中心。
func TestClient(t *testing.T) {
	endpoint, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv := grpc.NewServer()
	t.Cleanup(srv.Stop)
	captv1.RegisterCaptchaServer(srv, userCaptchaStub{})
	go func() { _ = srv.Serve(endpoint) }()

	discovery := testDiscovery{instance: &registry.ServiceInstance{
		Name: "videoweb.user.service", Endpoints: []string{"grpc://" + endpoint.Addr().String()},
	}}
	client := userdata.NewCaptchaClient(discovery, &conf.Service{User: &conf.Service_User{
		Endpoint: "discovery:///videoweb.user.service",
	}})
	_, err = client.DeleteCodeFromCache(context.Background(), &captv1.DeleteCodeFromCacheReq{
		Email: "captcha@example.test",
	})
	require.NoError(t, err)
}

type userCaptchaStub struct {
	captv1.UnimplementedCaptchaServer
}

func (userCaptchaStub) DeleteCodeFromCache(context.Context, *captv1.DeleteCodeFromCacheReq) (*captv1.DeleteCodeFromCacheResp, error) {
	return &captv1.DeleteCodeFromCacheResp{}, nil
}

type testDiscovery struct {
	instance *registry.ServiceInstance
}

func (d testDiscovery) GetService(context.Context, string) ([]*registry.ServiceInstance, error) {
	return []*registry.ServiceInstance{d.instance}, nil
}

func (d testDiscovery) Watch(ctx context.Context, _ string) (registry.Watcher, error) {
	w := testDiscoveryWatcher{ctx: ctx, next: make(chan *registry.ServiceInstance, 1)}
	w.next <- d.instance
	return w, nil
}

type testDiscoveryWatcher struct {
	ctx  context.Context
	next chan *registry.ServiceInstance
}

func (w testDiscoveryWatcher) Next() ([]*registry.ServiceInstance, error) {
	select {
	case instance := <-w.next:
		return []*registry.ServiceInstance{instance}, nil
	case <-w.ctx.Done():
		return nil, w.ctx.Err()
	}
}

func (w testDiscoveryWatcher) Stop() error { return nil }

func TestNewRedisCluster(t *testing.T) {
	c := config.New(
		config.WithSource(
			file.NewSource("../../configs/config.yaml"),
		),
	)
	defer c.Close()

	if err := c.Load(); err != nil {
		require.NoError(t, err)
	}

	var bc conf.Bootstrap
	if err := c.Scan(&bc); err != nil {
		require.NoError(t, err)
	}

	var address []string
	ipAddress := bc.Data.RedisCluster.Host
	for _, port := range bc.Data.RedisCluster.Port {
		address = append(address, fmt.Sprintf("%s:%s", ipAddress, port))
	}

	redisCluster := redis.NewClusterClient(&redis.ClusterOptions{
		Addrs:        address,
		Password:     bc.Data.RedisCluster.Password,
		PoolSize:     int(bc.Data.RedisCluster.PoolSize),
		MinIdleConns: int(bc.Data.RedisCluster.MinIdleConns),
		MaxRetries:   int(bc.Data.RedisCluster.MaxRetries),
		DialTimeout:  bc.Data.RedisCluster.DialTimeout.AsDuration(),
		ReadTimeout:  bc.Data.RedisCluster.ReadTimeout.AsDuration(),
		WriteTimeout: bc.Data.RedisCluster.WriteTimeout.AsDuration(),
		PoolTimeout:  bc.Data.RedisCluster.PoolTimeout.AsDuration(),
	})
	err := redisCluster.ForEachShard(context.Background(), func(ctx context.Context, shard *redis.Client) error {
		return shard.Ping(ctx).Err()
	})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	fmt.Println("redis cluster test...")
	fmt.Println("redis cluster Set key-values")
	redisCluster.Set(ctx, "111", "12121", 30*time.Minute)
	redisCluster.Set(ctx, "hello", "world", 30*time.Minute)

	fmt.Println("redis cluster get key-values")
	res1, err := redisCluster.Get(ctx, "111").Result()
	require.NoError(t, err)
	fmt.Println("value of key `111` is: ", res1)

	res2, err := redisCluster.Get(ctx, "hello").Result()
	fmt.Println("value of key `hello` is: ", res2)

	require.NoError(t, err)

}
