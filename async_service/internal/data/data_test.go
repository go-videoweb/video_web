package data

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"async_service/internal/conf"
	"github.com/go-kratos/kratos/v2/registry"
	"util/retrytask"

	amqp "github.com/rabbitmq/rabbitmq-amqp-go-client/pkg/rabbitmqamqp"
	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/durationpb"
)

// testRabbitConnection 记录关闭次数和截止时间，不连接真实消息中间件。
type testRabbitConnection struct {
	closed   bool      // 模拟底层连接已关闭。
	closes   int       // 关闭调用次数。
	deadline time.Time // 关闭方法收到的截止时间。
}

// Close 记录关闭动作及 context 截止时间，供生命周期断言使用。
func (c *testRabbitConnection) Close(ctx context.Context) error {
	c.closed = true
	c.closes++
	c.deadline, _ = ctx.Deadline()
	return nil
}

// State 返回模拟连接的 AMQP 1.0 生命周期状态。
func (c *testRabbitConnection) State() amqp.ILifeCycleState {
	if c.closed {
		return &amqp.StateClosed{}
	}
	return &amqp.StateOpen{}
}

// Management 不用于生命周期测试，消费者路由另由公共模块的测试验证。
func (c *testRabbitConnection) Management() *amqp.AmqpManagement { return nil }

// NewConsumer 防止生命周期测试意外开启订阅。
func (c *testRabbitConnection) NewConsumer(ctx context.Context, queueName string, options amqp.IConsumerOptions) (*amqp.Consumer, error) {
	return nil, errors.New("生命周期测试不应订阅队列")
}

// TestOpenRetryConsumerLifecycle 验证未启动、连接断开及停止后均不能建立消费订阅。
func TestOpenRetryConsumerLifecycle(t *testing.T) {
	d, err := NewData(testConfig(), &localUserDiscovery{endpoint: "grpc://127.0.0.1:9001"})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close(context.Background())
	if _, err := d.OpenRetryConsumer(context.Background(), 0); err == nil {
		t.Fatal("未启动连接却允许订阅")
	}
	d.rabbit = &testRabbitConnection{closed: true}
	if _, err := d.OpenRetryConsumer(context.Background(), 0); err == nil {
		t.Fatal("连接断开后仍允许订阅")
	}
	if err := d.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := d.OpenRetryConsumer(context.Background(), 0); err == nil {
		t.Fatal("服务停止后仍允许订阅")
	}
}

// testConfig 提供独立测试配置，实际端点由测试注入到服务发现和拨号函数。
func testConfig() *conf.Bootstrap {
	return &conf.Bootstrap{
		Registry: &conf.Registry{Nacos: &conf.Registry_Nacos{Address: "127.0.0.1:8848"}},
		Rabbit:   &conf.Rabbit{Host: "127.0.0.1", Port: "5672", Username: "test", Password: "test-password", Vhost: "video_web"},
	}
}

// TestRabbitURI 验证特殊字符和 IPv6 不会破坏密码及 vhost 的编码。
func TestRabbitURI(t *testing.T) {
	c := testConfig().Rabbit
	c.Host = "::1"
	c.Username = "user@name"
	c.Password = "p:a/ss?#%"
	c.Vhost = "/video web"
	uri, err := rabbitURI(c)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := amqp.ParseURI(uri)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Username != c.Username || parsed.Password != c.Password || parsed.Vhost != c.Vhost {
		t.Fatal("认证信息或 vhost 编码后发生变化")
	}
	if parsed.Host != "::1" || parsed.Port != 5672 {
		t.Fatal("IPv6 地址或端口发生变化")
	}
}

// TestConfigValidation 验证空配置、非法端口及非法超时在联网前被拒绝。
func TestConfigValidation(t *testing.T) {
	discovery := &localUserDiscovery{endpoint: "grpc://127.0.0.1:9001"}
	if _, err := NewData(nil, discovery); err == nil {
		t.Fatal("nil 配置未被拒绝")
	}
	c := testConfig()
	if _, err := NewData(c, nil); err == nil {
		t.Fatal("缺少服务发现客户端未被拒绝")
	}
	c.Rabbit.Port = "65536"
	if _, err := NewData(c, discovery); err == nil {
		t.Fatal("非法端口未被拒绝")
	}
	c.Rabbit.Port = "5672"
	c.Rabbit.DialTimeout = durationpb.New(-time.Second)
	if _, err := NewData(c, discovery); err == nil {
		t.Fatal("负超时未被拒绝")
	}
}

// TestDataLifecycle 验证启动检查、服务发现、重复启动及按截止时间单次关闭。
func TestDataLifecycle(t *testing.T) {
	checks := 0
	discovery := &startupDiscovery{getService: func(ctx context.Context, name string) ([]*registry.ServiceInstance, error) {
		checks++
		if name != retrytask.UserService {
			t.Errorf("启动检查发现了错误的服务 %q", name)
		}
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 5*time.Second {
			t.Error("发现检查缺少配置限定的超时")
		}
		return []*registry.ServiceInstance{{ID: "test-user", Name: name, Endpoints: []string{"grpc://127.0.0.1:9001"}}}, nil
	}}
	d, err := NewData(testConfig(), discovery)
	if err != nil {
		t.Fatal(err)
	}
	connection := &testRabbitConnection{}
	var rpcConnection *grpc.ClientConn
	identityDials := 0
	d.dialIdentity = func(ctx context.Context, dialDiscovery registry.Discovery, timeout time.Duration) (*grpc.ClientConn, error) {
		identityDials++
		if dialDiscovery != discovery {
			t.Error("RPC 客户端没有复用启动检查使用的发现客户端")
		}
		if timeout != 2*time.Minute {
			t.Error("默认 RPC 超时不正确")
		}
		// NewClient 采用惰性连接，本测试不会向此地址发起网络请求。
		rpcConnection, err = grpc.NewClient("passthrough:///unused", grpc.WithTransportCredentials(insecure.NewCredentials()))
		return rpcConnection, err
	}
	dials := 0
	d.dial = func(ctx context.Context, uri string, timeout time.Duration) (rabbitConnection, error) {
		dials++
		if timeout != 10*time.Second {
			t.Error("默认握手超时不正确")
		}
		return connection, nil
	}
	if err := d.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if dials != 1 {
		t.Fatal("重复启动建立了额外连接")
	}
	if identityDials != 1 {
		t.Fatal("重复启动建立了额外 RPC 客户端")
	}
	if checks != 1 {
		t.Fatal("未执行发现检查或重复启动再次发起了检查")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := d.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(ctx); err != nil {
		t.Fatal(err)
	}
	deadline, _ := ctx.Deadline()
	if connection.closes != 1 || connection.deadline != deadline {
		t.Fatal("关闭次数或截止时间不正确")
	}
	if rpcConnection.GetState() != connectivity.Shutdown {
		t.Fatal("停止时未关闭 RPC 客户端")
	}
	if err := d.Start(context.Background()); err == nil {
		t.Fatal("关闭后仍可重新启动")
	}
}

// startupDiscovery 通过可控查询结果验证异步服务如何处理启动检查。
type startupDiscovery struct {
	registry.Discovery
	getService func(context.Context, string) ([]*registry.ServiceInstance, error)
}

// GetService 转发启动检查使用的用户服务查询。
func (d *startupDiscovery) GetService(ctx context.Context, name string) ([]*registry.ServiceInstance, error) {
	return d.getService(ctx, name)
}

// TestStartupFailure 验证发现失败或没有用户实例时不连接 RabbitMQ，认证错误不泄露密码。
func TestStartupFailure(t *testing.T) {
	var instances []*registry.ServiceInstance
	queryErr := errors.New("secret=test-password")
	discovery := &startupDiscovery{getService: func(context.Context, string) ([]*registry.ServiceInstance, error) {
		return instances, queryErr
	}}
	d, err := NewData(testConfig(), discovery)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close(context.Background())
	dials := 0
	d.dial = func(ctx context.Context, uri string, timeout time.Duration) (rabbitConnection, error) {
		dials++
		return nil, errors.New("secret=test-password")
	}
	for _, scenario := range []string{"发现查询失败", "缺少用户实例"} {
		err = d.Start(context.Background())
		if err == nil || strings.Contains(err.Error(), "test-password") {
			t.Fatalf("%s时启动错误缺失或泄露密码: %v", scenario, err)
		}
		queryErr = nil
	}
	if dials != 0 {
		t.Fatal("用户服务发现失败后仍连接 RabbitMQ")
	}
	instances = []*registry.ServiceInstance{{Endpoints: []string{"grpc://127.0.0.1:9001"}}}
	err = d.Start(context.Background())
	if dials != 1 || err == nil || strings.Contains(err.Error(), "test-password") {
		t.Fatal("连接错误缺失或泄露密码")
	}
}

// TestDiscoveryTimeout 验证发现检查使用配置期限，并拒绝截止后的结果。
func TestDiscoveryTimeout(t *testing.T) {
	config := testConfig()
	config.Registry.Nacos.Timeout = durationpb.New(20 * time.Millisecond)
	discovery := &startupDiscovery{getService: func(ctx context.Context, name string) ([]*registry.ServiceInstance, error) {
		<-ctx.Done()
		return []*registry.ServiceInstance{{Name: name}}, nil
	}}
	d, err := NewData(config, discovery)
	if err != nil {
		t.Fatal(err)
	}
	d.dial = func(context.Context, string, time.Duration) (rabbitConnection, error) {
		t.Fatal("发现查询超过期限后仍连接 RabbitMQ")
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := d.Start(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("未返回发现超时: %v", err)
	}
}

// TestHandshakeTimeout 验证 TCP 接通但 AMQP 握手无响应时仍会按配置超时并释放连接。
func TestHandshakeTimeout(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		connection, acceptErr := listener.Accept()
		if acceptErr == nil {
			accepted <- connection
		}
	}()
	started := time.Now()
	_, err = dialRabbit(context.Background(), "amqp://test:test@"+listener.Addr().String()+"/video_web", 100*time.Millisecond)
	if err == nil {
		t.Fatal("无响应的 AMQP 握手未超时")
	}
	if time.Since(started) > 2*time.Second {
		t.Fatal("握手超时未生效")
	}
	select {
	case connection := <-accepted:
		_ = connection.SetReadDeadline(time.Now().Add(time.Second))
		if _, err := io.ReadAll(connection); err != nil {
			t.Errorf("握手失败后客户端没有释放连接: %v", err)
		}
		_ = connection.Close()
	case <-time.After(time.Second):
		t.Fatal("未接收到测试连接")
	}
}

// TestHandshakeCancellation 验证握手等待期间取消请求会立即释放连接，不等待较长超时。
func TestHandshakeCancellation(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, dialErr := dialRabbit(ctx, "amqp://test:test@"+listener.Addr().String()+"/video_web", 30*time.Second)
		done <- dialErr
	}()
	connection, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("取消后握手仍成功")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("请求取消没有中断 AMQP 握手")
	}
}
