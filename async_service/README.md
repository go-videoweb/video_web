# 异步服务：第一步启动骨架

当前仅接通 Kratos 生命周期、Consul 发现客户端和 RabbitMQ 连接。没有 HTTP/gRPC 监听端口，不注册空的 Consul 服务实例，也不声明队列、发送或消费重试消息。

## 启动

从本模块目录复制 `configs/config-demo.yaml` 为本机配置，替换 RabbitMQ 密码，并设置 Consul/RabbitMQ 的真实地址。建议将实际运行配置放在被忽略的 `configs/config.yaml`，用明确文件路径启动，避免同时加载示例和本机配置：

```sh
go run ./cmd/async_service -conf ./configs/config.yaml
```

集群内 Consul 地址通常为 `consul.infrastructure.svc.cluster.local:8500`，RabbitMQ 主机为 `rabbitmq.videoweb.svc.cluster.local`、端口 5672、vhost `video_web`，用户名和密码须与部署的 Secret 对应。当前仅提供 AMQP 明文连接，与既有单节点部署一致。

启动时先请求 Consul 的 leader 状态，再连接 RabbitMQ；Consul 默认 HTTP 超时为 5 秒，RabbitMQ TCP 与 AMQP 握手总超时为 10 秒，可在示例中的对应字段调整。检查失败时启动失败并关闭资源，错误不打印消息连接的密码或完整 URI。Consul 检查只证明服务可访问，不代表已经发现了用户 RPC 实例。

追踪地址为空时不初始化追踪；需要时配置 `trace.endpoint`，复用本仓库 `util/monitor`。本服务不再依赖发布版 `vw_sharelib`。旧 DAL、缓存和索引占位文件本批保留，不会初始化 MySQL、Redis、MongoDB 或 Elasticsearch。

正常关闭时释放 AMQP 与 HTTP 空闲连接，AMQP 关闭默认最多等待 5 秒；重复停止安全。当前只做首次建连，不增加断线自动重连或失败任务补投。

## 生成与验证

配置结构应从 `internal/conf/conf.proto` 生成，Wire 从 `cmd/async_service/wire.go` 生成，不手改生成文件。本机 protoc 无法运行时，可使用 Buf 配合现有 protoc-gen-go 定向生成配置，再单独执行 Wire，避免运行其他服务的 GORM 生成流程。

```sh
go test -mod=readonly ./...
go build -mod=readonly ./...
```

新增测试使用本地 HTTP/TCP 测试服务及内存连接桩，验证配置、服务发现、连接关闭和握手超时；不连接业务数据库或真实 RabbitMQ。真实环境启动、认证及退出仍需后续联调确认。

本批全模块测试及构建通过，另外覆盖了启动检查失败退出和服务关闭打断未完成握手。为使保留的 DAL 草稿可以编译，GORM 已对齐用户、视频服务的 v1.25.12，与既有 dbresolver v1.5.3 配套；没有生成 DAL 或访问数据库。
