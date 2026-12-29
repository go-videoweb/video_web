package main

import (
	"flag"
	"fmt"
	"os"
	"util/monitor"
	"util/naming"
	"util/remoteconfig"
	"vw_video/internal/biz"
	"vw_video/internal/conf"

	"github.com/go-kratos/kratos/v2"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-kratos/kratos/v2/middleware/tracing"
	"github.com/go-kratos/kratos/v2/registry"
	"github.com/go-kratos/kratos/v2/transport/grpc"
	_ "go.uber.org/automaxprocs"
)

// go build -ldflags "-X main.Version=x.y.z"
var (
	// Name is the name of the compiled software.
	Name string = "videoweb.video.service"
	// Version is the version of the compiled software.
	Version string = "videoweb.video.service.v1"
	// flagconf is the config flag.
	flagconf string

	id = "vw_video"
)

func init() {
	flag.StringVar(&flagconf, "conf", "../../configs/config.yaml", "config path, eg: -conf config.yaml")
}

func newApp(logger log.Logger, gs *grpc.Server, registrar registry.Registrar) *kratos.App {
	return kratos.New(
		kratos.ID(id),
		kratos.Name(Name),
		kratos.Version(Version),
		kratos.Metadata(map[string]string{}),
		kratos.Logger(logger),
		kratos.Server(
			gs,
		),
		kratos.Registrar(registrar),
	)
}

func main() {
	flag.Parse()
	if err := biz.InitResourcePath(os.Getenv("VIDEOWEB_RESOURCE_PATH")); err != nil {
		panic(fmt.Errorf("resolve vw_video resource path: %w", err))
	}
	logger := log.With(log.NewStdLogger(os.Stdout),
		"ts", log.DefaultTimestamp,
		"caller", log.DefaultCaller,
		"service.id", id,
		"service.name", Name,
		"service.version", Version,
		"trace.id", tracing.TraceID(),
		"span.id", tracing.SpanID(),
	)
	// 完整配置先于依赖装配，运行期刷新只发布新快照。
	var bc conf.Bootstrap
	configs, err := remoteconfig.Open("vw_video", flagconf, logger, &bc, conf.Validate)
	if err != nil {
		panic(err)
	}
	defer configs.Close()

	if err := monitor.SetTracerProvider(bc.Trace.Endpoint, Name); err != nil {
		panic(err)
	}

	nacos := bc.GetRegistry().GetNacos()
	namingRegistry, closeNaming, err := naming.New(naming.Config{
		Address: nacos.GetAddress(), NamespaceID: nacos.GetNamespaceId(),
		Group: nacos.GetGroup(), Timeout: nacos.GetTimeout().AsDuration(),
		Username: nacos.GetUsername(), Password: nacos.GetPassword(),
	})
	if err != nil {
		panic(err)
	}
	defer closeNaming()

	app, cleanup, err := wireApp(bc.Server, bc.Data, namingRegistry, bc.Service, logger)
	if err != nil {
		panic(err)
	}
	defer cleanup()

	// start and wait for stop signal
	if err := app.Run(); err != nil {
		panic(err)
	}
}
