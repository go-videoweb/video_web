package main

import (
	"flag"
	"github.com/go-kratos/kratos/v2/registry"
	"os"
	"util/monitor"
	"util/naming"
	"vw_video/internal/conf"

	"github.com/go-kratos/kratos/v2"
	"github.com/go-kratos/kratos/v2/config"
	"github.com/go-kratos/kratos/v2/config/file"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-kratos/kratos/v2/middleware/tracing"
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
	logger := log.With(log.NewStdLogger(os.Stdout),
		"ts", log.DefaultTimestamp,
		"caller", log.DefaultCaller,
		"service.id", id,
		"service.name", Name,
		"service.version", Version,
		"trace.id", tracing.TraceID(),
		"span.id", tracing.SpanID(),
	)
	c := config.New(
		config.WithSource(
			file.NewSource(flagconf),
		),
	)
	defer c.Close()

	if err := c.Load(); err != nil {
		panic(err)
	}

	var bc conf.Bootstrap
	if err := c.Scan(&bc); err != nil {
		panic(err)
	}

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
