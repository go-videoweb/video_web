package data

import (
	"context"
	"time"

	"util/naming"
	"util/retrytask"

	"github.com/go-kratos/kratos/v2/middleware/recovery"
	"github.com/go-kratos/kratos/v2/middleware/tracing"
	"github.com/go-kratos/kratos/v2/registry"
	kgrpc "github.com/go-kratos/kratos/v2/transport/grpc"
	"google.golang.org/grpc"
)

// identityDialer 是连接创建边界，生命周期测试可替换实现，不访问真实用户服务。
type identityDialer func(ctx context.Context, discovery registry.Discovery, timeout time.Duration) (*grpc.ClientConn, error)

// dialIdentityClient 通过进程共用的服务发现客户端建立一个 gRPC 连接。
// 覆盖 Kratos 默认的短调用超时；消息中的 service 不能用来拼接任意 RPC 地址或方法。
func dialIdentityClient(ctx context.Context, discovery registry.Discovery, timeout time.Duration) (*grpc.ClientConn, error) {
	return kgrpc.DialInsecure(ctx,
		kgrpc.WithEndpoint("discovery:///"+retrytask.UserService),
		naming.WithGRPCDiscovery(discovery),
		kgrpc.WithTimeout(timeout),
		kgrpc.WithMiddleware(recovery.Recovery(), tracing.Client()),
	)
}
