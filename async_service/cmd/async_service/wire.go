//go:build wireinject
// +build wireinject

package main

import (
	"async_service/internal/biz"
	"async_service/internal/conf"
	"async_service/internal/data"
	"async_service/internal/service"
	"async_service/server"

	"github.com/go-kratos/kratos/v2"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-kratos/kratos/v2/registry"
	"github.com/google/wire"
)

// wireApp 装配后台生命周期和 server/service/biz/data 消息处理链。
func wireApp(c *conf.Bootstrap, discovery registry.Discovery, logger log.Logger) (*kratos.App, func(), error) {
	panic(wire.Build(data.ProviderSet, biz.ProviderSet, service.ProviderSet, server.ProviderSet, newApp))
}
