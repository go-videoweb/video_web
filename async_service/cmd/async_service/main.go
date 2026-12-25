package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"async_service/internal/conf"
	"async_service/server"
	"util/monitor"
	"util/naming"

	"github.com/go-kratos/kratos/v2"
	"github.com/go-kratos/kratos/v2/config"
	"github.com/go-kratos/kratos/v2/config/file"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-kratos/kratos/v2/middleware/tracing"
	"go.opentelemetry.io/otel"
	tracesdk "go.opentelemetry.io/otel/sdk/trace"
	_ "go.uber.org/automaxprocs"
)

var (
	Name     = "videoweb.async.service" // 后台服务名，不沿用用户服务身份。
	Version  = "v1"                     // 构建时可通过 -ldflags 注入版本。
	flagconf string                     // 配置文件或配置目录路径。
)

// init 注册启动参数，默认从模块目录下的 configs 读取配置。
func init() { flag.StringVar(&flagconf, "conf", "./configs", "配置文件或配置目录") }

// newApp 使用 Kratos 管理后台消费及连接，不开放空 RPC 端口或注册空服务实例。
func newApp(logger log.Logger, worker *server.RabbitMQServer) *kratos.App {
	return kratos.New(
		kratos.Name(Name),
		kratos.Version(Version),
		kratos.Logger(logger),
		kratos.StopTimeout(30*time.Second),
		kratos.Server(worker),
	)
}

// main 启动后台服务，配置或连接错误使进程以失败状态退出。
func main() {
	flag.Parse()
	logger := log.With(log.NewStdLogger(os.Stdout),
		"ts", log.DefaultTimestamp, "caller", log.DefaultCaller,
		"service.name", Name, "service.version", Version,
		"trace.id", tracing.TraceID(), "span.id", tracing.SpanID(),
	)
	if err := run(logger); err != nil {
		log.NewHelper(logger).Error(err)
		os.Exit(1)
	}
}

// run 读取配置并装配应用，正常退出和启动失败均释放配置源及追踪资源。
func run(logger log.Logger) error {
	c := config.New(config.WithSource(file.NewSource(flagconf)))
	defer c.Close()
	if err := c.Load(); err != nil {
		return fmt.Errorf("加载异步服务配置失败: %w", err)
	}
	var bc conf.Bootstrap
	if err := c.Scan(&bc); err != nil {
		return fmt.Errorf("解析异步服务配置失败: %w", err)
	}
	if endpoint := bc.GetTrace().GetEndpoint(); endpoint != "" {
		if err := monitor.SetTracerProvider(endpoint, Name); err != nil {
			return fmt.Errorf("初始化追踪失败: %w", err)
		}
		defer shutdownTracing(logger)
	}
	nacos := bc.GetRegistry().GetNacos()
	namingRegistry, closeNaming, err := naming.New(naming.Config{
		Address: nacos.GetAddress(), NamespaceID: nacos.GetNamespaceId(),
		Group: nacos.GetGroup(), Timeout: nacos.GetTimeout().AsDuration(),
		Username: nacos.GetUsername(), Password: nacos.GetPassword(),
	})
	if err != nil {
		return err
	}
	defer closeNaming()

	app, cleanup, err := wireApp(&bc, namingRegistry, logger)
	if err != nil {
		return err
	}
	defer cleanup()
	return app.Run()
}

// shutdownTracing 在有限时间内释放本进程创建的追踪导出器。
func shutdownTracing(logger log.Logger) {
	provider, ok := otel.GetTracerProvider().(*tracesdk.TracerProvider)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := provider.Shutdown(ctx); err != nil {
		log.NewHelper(logger).Error("关闭追踪导出器失败")
	}
}
