//go:build wireinject
// +build wireinject

// The build tag makes sure the stub is not built in the final build.

package main

import (
	"util/naming"
	"vw_video/internal/biz"
	"vw_video/internal/conf"
	"vw_video/internal/data"
	"vw_video/internal/server"
	"vw_video/internal/service"

	"github.com/go-kratos/kratos/v2"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-kratos/kratos/v2/registry"
	"github.com/google/wire"
)

// wireApp init kratos application.
func wireApp(*conf.Server, *conf.Data, *naming.Registry, *conf.Service, log.Logger) (*kratos.App, func(), error) {
	panic(wire.Build(
		wire.Bind(new(registry.Registrar), new(*naming.Registry)),
		wire.Bind(new(registry.Discovery), new(*naming.Registry)),
		server.ProviderSet, data.ProviderSet, biz.ProviderSet, service.ProviderSet, newApp,
	))
}
