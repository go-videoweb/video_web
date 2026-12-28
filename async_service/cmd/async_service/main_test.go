package main

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"async_service/internal/conf"

	"github.com/go-kratos/kratos/v2/config"
	"github.com/go-kratos/kratos/v2/config/file"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-kratos/kratos/v2/registry"
)

// TestExampleConfig 验证示例能经实际 Kratos 解码，并包含所需地址和 Duration 字段。
func TestExampleConfig(t *testing.T) {
	c := config.New(config.WithSource(file.NewSource("../../configs/config-demo.yaml")))
	defer c.Close()
	if err := c.Load(); err != nil {
		t.Fatal(err)
	}
	var bootstrap conf.Bootstrap
	if err := c.Scan(&bootstrap); err != nil {
		t.Fatal(err)
	}
	if bootstrap.GetRabbit().GetPort() != "5672" {
		t.Fatal("AMQP 端口解码不正确")
	}
	if bootstrap.GetRabbit().GetDialTimeout().AsDuration() != 10*time.Second {
		t.Fatal("AMQP 超时解码不正确")
	}
	nacos := bootstrap.GetRegistry().GetNacos()
	if nacos.GetAddress() != "127.0.0.1:8848" || nacos.GetGroup() != "VIDEOWEB" || nacos.GetTimeout().AsDuration() != 5*time.Second {
		t.Fatal("Nacos 地址、分组或超时解码不正确")
	}
	if bootstrap.GetTrace().GetEndpoint() != "" {
		t.Fatal("示例不应强制依赖追踪服务")
	}
	if bootstrap.GetRetry().GetMaxConcurrency() != 500 || bootstrap.GetRetry().GetRpcTimeout().AsDuration() != 2*time.Minute {
		t.Fatal("重试并发或 RPC 超时配置解码错误")
	}
}

// TestWireAndStartupFailure 验证真实 Wire 装配、服务身份及依赖失败时 Kratos 能退出。
func TestWireAndStartupFailure(t *testing.T) {
	c := &conf.Bootstrap{
		Rabbit: &conf.Rabbit{Host: "127.0.0.1", Port: "5672", Username: "test", Password: "test", Vhost: "video_web"},
	}
	app, cleanup, err := wireApp(c, &unavailableDiscovery{}, log.NewStdLogger(io.Discard))
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if app.Name() != "videoweb.async.service" || app.ID() == "vw_user" {
		t.Fatal("仍使用用户服务身份")
	}
	done := make(chan error, 1)
	go func() { done <- app.Run() }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("依赖失败时未返回启动错误")
		}
	case <-time.After(3 * time.Second):
		_ = app.Stop()
		t.Fatal("启动失败后后台服务未退出")
	}
	if err := app.Stop(); err != nil && err != context.Canceled {
		t.Fatal(err)
	}
}

// unavailableDiscovery 模拟服务发现查询失败，避免装配测试依赖外部注册中心。
type unavailableDiscovery struct{ registry.Discovery }

// GetService 返回测试构造的注册中心错误。
func (*unavailableDiscovery) GetService(context.Context, string) ([]*registry.ServiceInstance, error) {
	return nil, errors.New("注册中心不可用")
}
