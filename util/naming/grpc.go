package naming

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-kratos/kratos/v2/registry"
	kgrpc "github.com/go-kratos/kratos/v2/transport/grpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/attributes"
	"google.golang.org/grpc/resolver"
)

// WithGRPCDiscovery 为使用明文 gRPC 的 Kratos 客户端配置 Nacos 服务发现。
func WithGRPCDiscovery(discovery registry.Discovery) kgrpc.ClientOption {
	return kgrpc.WithOptions(grpc.WithResolvers(GRPCResolver(discovery)))
}

// GRPCResolver 接收 discovery:/// 地址，并将全部实例下线同步给 gRPC。
func GRPCResolver(discovery registry.Discovery) resolver.Builder {
	return discoveryBuilder{discovery: discovery}
}

type discoveryBuilder struct {
	discovery registry.Discovery // 用于按目标服务名创建 watcher。
}

// Scheme 返回业务 gRPC 客户端使用的 discovery 协议名。
func (b discoveryBuilder) Scheme() string { return "discovery" }

// Build 为目标服务创建 watcher，并启动向 gRPC 发布实例的后台循环。
func (b discoveryBuilder) Build(target resolver.Target, conn resolver.ClientConn, _ resolver.BuildOptions) (resolver.Resolver, error) {
	if strings.TrimSpace(target.Endpoint()) == "" {
		return nil, errors.New("服务发现目标缺少服务名")
	}
	ctx, cancel := context.WithCancel(context.Background())
	watch, err := b.discovery.Watch(ctx, target.Endpoint())
	if err != nil {
		cancel()
		return nil, err
	}
	r := &grpcResolver{cancel: cancel, watch: watch}
	go r.run(ctx, conn)
	return r, nil
}

type grpcResolver struct {
	cancel context.CancelFunc // 取消地址更新和重试等待。
	watch  registry.Watcher   // 提供目标服务的初始实例及变更。
}

// ResolveNow 接收 gRPC 的刷新请求，地址更新由订阅推送驱动。
func (r *grpcResolver) ResolveNow(resolver.ResolveNowOptions) {}

// Close 取消后台更新并释放当前 watcher。
func (r *grpcResolver) Close() {
	r.cancel()
	if err := r.watch.Stop(); err != nil {
		log.Warnf("关闭 gRPC 服务发现订阅: %v", err)
	}
}

// run 向 gRPC 发布最新地址，在发现失败时上报错误并稍后重试。
func (r *grpcResolver) run(ctx context.Context, conn resolver.ClientConn) {
	for ctx.Err() == nil {
		instances, err := r.watch.Next()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			conn.ReportError(err)
			if !waitForRetry(ctx) {
				return
			}
			continue
		}
		// Kratos 默认 resolver 会跳过空列表。gRPC 收到空列表才能移除已下线的连接。
		_ = conn.UpdateState(resolver.State{Addresses: grpcAddresses(instances)})
	}
}

// grpcAddresses 提取并去重实例的明文 gRPC 地址，同时保留负载均衡所需的元数据。
func grpcAddresses(instances []*registry.ServiceInstance) []resolver.Address {
	addresses := make([]resolver.Address, 0, len(instances))
	seen := make(map[string]struct{}, len(instances))
	for _, instance := range instances {
		for _, endpoint := range instance.Endpoints {
			parsed, err := url.Parse(endpoint)
			if err != nil || parsed.Scheme != "grpc" {
				continue
			}
			if _, _, err := splitAddress(parsed.Host); err != nil {
				continue
			}
			if _, exists := seen[parsed.Host]; exists {
				break
			}
			seen[parsed.Host] = struct{}{}
			attrs := attributes.New("rawServiceInstance", instance)
			for key, value := range instance.Metadata {
				if key != "rawServiceInstance" {
					attrs = attrs.WithValue(key, value)
				}
			}
			addresses = append(addresses, resolver.Address{Addr: parsed.Host, ServerName: instance.Name, Attributes: attrs})
			break
		}
	}
	return addresses
}

// waitForRetry 等待一秒后允许重试，收到取消信号时立即结束等待。
func waitForRetry(ctx context.Context) bool {
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
