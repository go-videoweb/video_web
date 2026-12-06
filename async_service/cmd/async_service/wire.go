//go:build wireinject
// +build wireinject

package main

import (
	"async_service/internal/conf"
	"async_service/internal/data"
	"async_service/server"

	"github.com/go-kratos/kratos/v2"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/google/wire"
)

// wireApp 仅装配异步服务自身的连接管理及后台生命周期。
func wireApp(c *conf.Bootstrap, logger log.Logger) (*kratos.App, func(), error) {
	panic(wire.Build(data.ProviderSet, server.ProviderSet, newApp))
}
