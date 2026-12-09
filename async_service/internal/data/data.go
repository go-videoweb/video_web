package data

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"async_service/internal/conf"
	"util/rabbitmq"
	idv1 "vw_user/api/v1/identity"

	"github.com/go-kratos/kratos/contrib/registry/consul/v2"
	"github.com/go-kratos/kratos/v2/registry"
	"github.com/google/wire"
	consulAPI "github.com/hashicorp/consul/api"
	rmq "github.com/rabbitmq/rabbitmq-amqp-go-client/pkg/rabbitmqamqp"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/durationpb"
)

// ProviderSet 装配当前后台服务使用的基础设施连接和任务仓储实现。
var ProviderSet = wire.NewSet(NewData, NewAccountDeletionRetryRepo)

// rabbitConnection 表达连接生命周期，便于离线验证启动失败与关闭行为。
type rabbitConnection interface {
	rabbitmq.ConsumerConnection
	Management() *rmq.AmqpManagement
	Close(ctx context.Context) error
	State() rmq.ILifeCycleState
}

// rabbitDialer 表达带超时的 AMQP 建连边界，测试可替换为内存连接。
type rabbitDialer func(ctx context.Context, uri string, timeout time.Duration) (rabbitConnection, error)

// Data 管理本服务拥有的连接，旧数据库模型草稿不会在启动时建立连接。
type Data struct {
	Discovery    registry.Discovery    // 注销续办客户端使用的 Consul 服务发现。
	consul       *consulAPI.Client     // 用于启动时检查 Consul 是否可访问。
	transport    *http.Transport       // 本实例拥有的 HTTP 连接池。
	rabbitURI    string                // 含凭据的 AMQP 地址，不能输出到日志。
	timeout      time.Duration         // TCP 与 AMQP 握手总超时。
	dial         rabbitDialer          // AMQP 连接边界。
	mu           sync.Mutex            // 防止启动与停止并发修改连接。
	rabbit       rabbitConnection      // 已成功建立的 AMQP 连接。
	closed       bool                  // 关闭后不允许迟到的 Start 再建立连接。
	rpcTimeout   time.Duration         // 注销续办 RPC 的调用超时，不包含退避等待。
	dialIdentity identityDialer        // 用户 RPC 连接创建边界。
	identityConn *grpc.ClientConn      // 本实例拥有的用户 RPC 连接。
	identity     accountDeletionClient // 在全部依赖就绪后对仓储开放的复用客户端。
}

// NewData 校验配置并构造客户端，不访问外部服务或读取旧数据库配置。
func NewData(c *conf.Bootstrap) (*Data, error) {
	if c == nil {
		return nil, errors.New("异步服务配置缺失")
	}
	consulConf := c.GetRegistry().GetConsul()
	if strings.TrimSpace(consulConf.GetAddress()) == "" {
		return nil, errors.New("Consul 地址不能为空")
	}
	scheme := consulConf.GetScheme()
	if scheme == "" {
		scheme = "http"
	}
	if scheme != "http" && scheme != "https" {
		return nil, errors.New("Consul scheme 仅支持 http 或 https")
	}
	consulTimeout, err := configuredTimeout(consulConf.GetTimeout(), 5*time.Second)
	if err != nil {
		return nil, fmt.Errorf("Consul 超时配置无效: %w", err)
	}
	uri, err := rabbitURI(c.GetRabbit())
	if err != nil {
		return nil, err
	}
	dialTimeout, err := configuredTimeout(c.GetRabbit().GetDialTimeout(), 10*time.Second)
	if err != nil {
		return nil, fmt.Errorf("RabbitMQ 超时配置无效: %w", err)
	}
	rpcTimeout, err := configuredTimeout(c.GetRetry().GetRpcTimeout(), 2*time.Minute)
	if err != nil {
		return nil, fmt.Errorf("注销续办 RPC 超时配置无效: %w", err)
	}
	// 独立连接池避免关闭本实例时影响其他模块的默认 HTTP 客户端。
	transport := http.DefaultTransport.(*http.Transport).Clone()
	config := consulAPI.DefaultConfig()
	config.Address = consulConf.GetAddress()
	config.Scheme = scheme
	config.HttpClient = &http.Client{Transport: transport, Timeout: consulTimeout}
	client, err := consulAPI.NewClient(config)
	if err != nil {
		transport.CloseIdleConnections()
		return nil, errors.New("创建 Consul 客户端失败，请检查配置")
	}
	return &Data{
		Discovery:    consul.New(client, consul.WithHealthCheck(false)),
		consul:       client,
		transport:    transport,
		rabbitURI:    uri,
		timeout:      dialTimeout,
		dial:         dialRabbit,
		rpcTimeout:   rpcTimeout,
		dialIdentity: dialIdentityClient,
	}, nil
}

// Start 检查 Consul，建立 AMQP 连接和复用的用户 RPC 客户端，失败时释放部分连接。
func (d *Data) Start(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errors.New("异步服务连接已关闭")
	}
	if d.rabbit != nil {
		if _, open := d.rabbit.State().(*rmq.StateOpen); !open {
			return errors.New("RabbitMQ 连接已断开")
		}
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	leader, err := d.consul.Status().LeaderWithQueryOptions((&consulAPI.QueryOptions{}).WithContext(ctx))
	if err != nil {
		return errors.New("Consul 启动检查失败，请检查服务地址及可用性")
	}
	if leader == "" {
		return errors.New("Consul 尚无可用 leader")
	}
	connection, err := d.dial(ctx, d.rabbitURI, d.timeout)
	if err != nil {
		// 不拼接原始 URI 或服务端文本，避免错误中携带认证信息。
		return errors.New("连接 RabbitMQ 失败，请检查地址、凭据、vhost 及超时配置")
	}
	identityConn, err := d.dialIdentity(ctx, d.Discovery, d.rpcTimeout)
	if err != nil {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = connection.Close(closeCtx)
		return errors.New("创建用户服务 RPC 客户端失败")
	}
	if err := ctx.Err(); err != nil {
		_ = identityConn.Close()
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = connection.Close(closeCtx)
		return err
	}
	d.rabbit = connection
	d.identityConn = identityConn
	d.identity = idv1.NewIdentityClient(identityConn)
	return nil
}

// Close 释放用户 RPC、AMQP 和空闲 HTTP 连接，可在未启动、启动失败或重复停止时调用。
func (d *Data) Close(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	d.transport.CloseIdleConnections()
	var identityErr, rabbitErr error
	if d.identityConn != nil {
		identityErr = d.identityConn.Close()
		d.identityConn = nil
	}
	d.identity = nil
	if d.rabbit != nil {
		connection := d.rabbit
		d.rabbit = nil
		closeContext, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		rabbitErr = connection.Close(closeContext)
	}
	return errors.Join(identityErr, rabbitErr)
}

// configuredTimeout 读取可选时长，显式配置必须合法且大于零。
func configuredTimeout(value *durationpb.Duration, fallback time.Duration) (time.Duration, error) {
	if value == nil {
		return fallback, nil
	}
	if err := value.CheckValid(); err != nil {
		return 0, err
	}
	if value.AsDuration() <= 0 {
		return 0, errors.New("超时必须大于零")
	}
	return value.AsDuration(), nil
}

// rabbitURI 映射本服务配置，复用公共 URI 校验和特殊字符编码。
func rabbitURI(c *conf.Rabbit) (string, error) {
	if c == nil {
		return "", errors.New("RabbitMQ 配置缺失")
	}
	return (rabbitmq.Config{
		Host:     c.GetHost(),
		Port:     c.GetPort(),
		Username: c.GetUsername(),
		Password: c.GetPassword(),
		Vhost:    c.GetVhost(),
	}).URI()
}
