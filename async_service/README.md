# 异步服务

当前通过 Kratos 管理 RabbitMQ 消费生命周期，启动后订阅 `retry_queue1`，经 service/biz/data 处理消息，并通过 Nacos 发现用户服务、调用注销续办 RPC。后台消费者没有可注册的 HTTP/gRPC 监听端口。

## 启动

从本模块目录复制 `configs/config-demo.yaml` 为本机配置，设置 Nacos 与 RabbitMQ 的实际地址和凭据。默认从本地文件读取配置。设置 `VIDEOWEB_CONFIG_MODE=nacos` 后，启动时按 `NACOS_CONFIG_*` 和 `NACOS_USERNAME`、`NACOS_PASSWORD` 读取 `async_service.yaml` 的完整远程配置，只有明确缺失或暂时不可用时才回退本地文件。远程更新会校验完整配置和 `revision`，同版本允许更新字段，低版本保留当前有效快照。需要重启的字段会记录为待重启项，进程不会重建 RabbitMQ 或用户 RPC 连接。Nacos 的 namespace ID 和 group 应与用户服务一致。建议将实际运行配置放在被忽略的 `configs/config.yaml`，用明确文件路径启动，避免同时加载示例和本机配置：

```sh
go run ./cmd/async_service -conf ./configs/config.yaml
```

集群内 Nacos 使用部署环境的 Service 地址，RabbitMQ 主机为 `rabbitmq.videoweb.svc.cluster.local`、端口 5672、vhost `video_web`，用户名和密码须与部署的 Secret 对应。当前使用官方 `rabbitmq-amqp-go-client v1.4.0`，通过 AMQP 1.0 明文连接 RabbitMQ 4.x，显式采用用户名/密码认证；仍使用既有 5672 端口，不需要增加 HTTP 管理端口依赖。客户端要求 Go 1.25 或更高版本，共享 util 的服务模块同步提高最低 Go 版本。

启动时通过 Nacos 查询 `videoweb.user.service` 的可用实例，再建立 RabbitMQ 和复用的用户 RPC 客户端，最后声明路由并启动一个订阅。发现检查默认超时为 5 秒，RabbitMQ TCP 与 AMQP 握手总超时为 10 秒。发现失败或实例列表为空时退出，日志省略凭据和完整 URI。通过查询说明服务已注册，RPC 可用性由实际调用确认。

追踪地址为空时不初始化追踪；需要时配置 `trace.endpoint`，复用本仓库 `util/monitor`。本服务不再依赖发布版 `vw_sharelib`。旧 DAL、缓存和索引占位文件本批保留，不会初始化 MySQL、Redis、MongoDB 或 Elasticsearch。

正常关闭时先取消接收、退避等待和执行中的任务，待消费循环退出、订阅关闭后，再释放用户 RPC、AMQP 和 Nacos 客户端。向 AMQP 关闭操作传入最长 5 秒的 context；SDK 底层 TCP 关闭仍有独立等待机制，此值不是完整关闭耗时的硬上限。重复停止安全。显式关闭 SDK 的自动重连和拓扑恢复，不增加失败任务补投。

## 容器镜像

四个服务的 Dockerfile 均使用 `golang:1.25-bookworm` 构建，与各模块已有的 `go 1.25.0` 声明一致。异步服务的独立 Dockerfile 只编译正式入口，并以非 root 用户运行；不安装 ffmpeg，也不声明 HTTP/gRPC 端口。

以下命令从后端仓库根目录 `video_web_backend/` 执行，不能以 `async_service/` 为构建上下文，因为依赖通过本地 `replace` 引用兄弟模块：

```sh
docker build --platform linux/amd64 -f async_service/Dockerfile -t "videoweb/async_service:<tag>" .
docker run --rm --mount type=bind,src="$(pwd)/async_service/configs/config.yaml",dst=/etc/videoweb/config.yaml,readonly "videoweb/async_service:<tag>"
```

`<tag>` 是版本占位符，执行前替换为实际标签，构建和运行使用同一标签。部署到 k3s 时同步调整 Deployment 的 image，或使用其当前约定的标签。

`Dockerfile.dockerignore` 排除本机配置、部署凭据、媒体和测试文件；运行配置不写入镜像，挂载文件须允许容器 UID/GID 1000 读取。运行时配置中的 Nacos、RabbitMQ 和用户服务地址须能从容器网络访问。

k3s 部署也使用 `async_service/Dockerfile` 构建的独立镜像，不需要 `SERVICE` 参数，配置路径保持 `/etc/videoweb/config.yaml`。

### Dockerfile 解析器下载失败

若报错包含 `docker.io/docker/dockerfile:1` 和 `failed size validation`，失败发生在 BuildKit 下载外部 Dockerfile 解析器时，尚未执行 Go 编译。大小不匹配说明收到的内容与描述符不一致，可能与构建缓存、registry mirror 或代理链路有关，仅凭此错误无法确定根因。

各服务 Dockerfile 使用内置解析器，不再声明 `# syntax=docker/dockerfile:1`，当前指令不需要额外前端。先确认构建使用的是更新后的文件，再重试。基础镜像仍需正常拉取；如果类似错误转而出现在基础镜像上，应单独拉取对应镜像、检查 Docker Desktop 的代理和镜像加速配置，并根据实际构建器排查缓存。

## 生成与验证

配置结构应从 `internal/conf/conf.proto` 生成，Wire 从 `cmd/async_service/wire.go` 生成，不手改生成文件。本机 protoc 无法运行时，可使用 Buf 配合现有 protoc-gen-go 定向生成配置，再单独执行 Wire，避免运行其他服务的 GORM 生成流程。

```sh
go test -mod=readonly ./...
go build -mod=readonly ./...
```

构建和生成命令均从 `video_web_backend/async_service` 模块目录执行。单独生成 Wire 可运行：

```sh
wire ./cmd/async_service
```

`make wire` 也指向该目录，也可直接使用上述 Go/Wire 命令完成构建和生成。

新增测试使用本地 HTTP/TCP 测试服务及内存连接桩，验证配置、服务发现、连接关闭和握手超时；不连接业务数据库或真实 RabbitMQ。真实环境启动、认证及退出仍需后续联调确认。

本批全模块测试及构建通过，另外覆盖了启动检查失败退出和服务关闭打断未完成握手。为使保留的 DAL 草稿可以编译，GORM 已对齐用户、视频服务的 v1.25.12，与既有 dbresolver v1.5.3 配套；没有生成 DAL 或访问数据库。

## 第二步：共享契约与用户服务生产者

以下第二、三步和分层部分保留分批实现记录；当前已启用的消费流程见第四步。

消息外壳定义在 `util/retrytask`，只包含 `version`、逻辑 `service`、`method` 和 `params`。注销参数为字符串形式的 `user_id` 及当前 `retry_count`（1 至 5）；不携带密码、token、IP 列表或延迟时间。

用户服务的 `SendAccountDeletionRetry` 已接通生产者，在配置 `data.rabbit` 后，于用户服务启动时声明持久的 Direct 交换机 `retry_exchange`、工作队列 `retry_queue1`，并以 `retry_queue` 绑定。发送消息使用相同 routing key，内容为持久 JSON，追踪 ID 形如 `account.delete:7:1`。AMQP 建连、URI 编码和路由声明放在 `util/rabbitmq`，异步服务复用其连接流程。

本批依然没有启动异步消费者，不计算或等待指数退避，不调用注销续办 RPC。当前只有消息进入队列；要自动执行注销仍需完成第三、四步。AMQP 1.0 发布会等待服务端接收结果，仅 `Accepted` 视为成功；`Rejected`、`Released`、其他结果和发送错误均返回业务层，等待确认期间支持请求 context 取消。不增加失败状态、重连或定时补投。`message_id` 仅用于追踪，不自动去重。

用户服务未配置 `data.rabbit` 时保留明确的未配置发送器；配置后必须准备真实地址、账号、vhost 和 RabbitMQ，否则启动失败。参考 `vw_user/configs/config-demo.yaml` 同步自己的本机配置，本批不修改被忽略的配置文件。连接通过 Wire 清理，在启动失败或正常退出时释放。

第二步已通过公共消息与路由测试、用户发送器及注销状态 SQL 的定向离线测试、用户 biz/service 回归，以及用户和异步服务全模块构建。异步服务全模块测试通过。没有连接真实 RabbitMQ、发送真实消息或连接业务数据库；用户 data 验证排除了含真实数据库初始化的 `test_helper.go`。

AMQP 1.0 调整后重新通过上述验证，另通过视频服务全模块构建和网关 api/cmd/internal 业务目录构建。测试覆盖持久 JSON 属性、非 Accepted 结果处理、确认等待取消、关闭错误及重复关闭；握手超时和取消仍使用本地测试 TCP 服务验证。网关原有 tmp 草稿不属于此次验证范围。

## 第三步：消费者与并发调度

本批提供消费订阅和调度能力。按分步审核的约定，正式启动入口仍只连接基础设施，**尚未订阅业务队列**；第四步接入真实注销 RPC 和业务结果分类后再启用。没有使用空处理函数或仅打印日志的处理函数确认任务。

- `Data.OpenRetryConsumer(ctx, concurrency)` 复用已启动的连接声明既有重试路由，并在 `retry_queue1` 上建立一个消费者。`InitialCredits` 和显式确认方式限制该订阅持有的未确认消息。
- `server.NewRetryConsumer(concurrency, handler, logger)` 构造处理循环；handler 接收原始消息和接收时刻，实际装配为 service 的消息处理方法。零值上限为 500，也可以通过构造参数调整。订阅与处理循环必须传入相同上限。所有异步实例共同订阅同一队列，不按实例新增队列。
- `RetryConsumer.Run(ctx, consumer)` 接管一个订阅。接收前先取得名额，每条消息交给一个 goroutine；等待和执行合计不超过上限。接收时间由 `Receive` 返回时记录，按第 1 至第 5 轮分别等待 64、128、256、512、1024 秒；队列排队时间不扣除，校验和调度耗时则计入等待。
- 消息须符合版本、目标服务、方法、正数用户 ID 和 1 至 5 轮参数约束。处理函数收到原始轮次，不增加轮次或发送下一轮；只有它返回成功后才调用当前消息的 `Accept`。各任务允许乱序完成，不批量确认其他任务。
- 取消时停止等待和接收，处理函数也必须响应 context。循环等待任务退出后关闭订阅，未确认消息可以重新交付，并按原轮次重新等待完整时间。

非法消息、未分类的处理错误、接收错误或确认失败会停止本次消费循环并返回错误，取消其他任务并关闭链路。当前不主动丢弃消息、不立即重新入队空转、不自动重连；下一步启动入口必须处理循环返回的错误。处理错误不能直接视为“本轮完成”，RPC 的已安排下一轮、已确认状态 2 等业务结果分类留在第四步实现。

本轮只使用内存消息桩验证消费逻辑，不连接真实 RabbitMQ 或调用注销 RPC。订阅创建测试检查队列名、默认/自定义接收额度及手动确认；调度测试覆盖实际 500 个等待任务、五轮退避、乱序单条确认、执行和等待取消、非法消息以及错误退出。

## 消息处理分层

消息处理采用以下调用链，Wire 已装配各层，正式启动已启用队列订阅：

```text
server.RetryConsumer.process
  -> service.RetryService.HandleRetry
  -> biz.AccountDeletionRetryUsecase.RetryAccountDeletion
  -> biz.AccountDeletionRetryRepo（data 层实现）
```

| 层 | 当前职责 |
| --- | --- |
| server | 接收消息、记录接收时刻、控制并发、管理取消和单条确认，不解析业务参数或决定退避策略。 |
| service | 解析 JSON，检查版本、已登记服务和方法、参数类型与必填值、正数用户 ID 和轮次，转换为业务输入。 |
| biz | 维护最多五轮的业务约束，从接收时刻计算退避，等待后调用仓储并返回本轮结果。 |
| data | 实现 biz 定义的外部调用接口，复用经 Nacos 发现的用户服务 gRPC 客户端。 |

共享 `util/retrytask` 保留消息类型、生产者消息构造和追踪 ID；消费者的消息解析与初步校验已移入 service，业务重试上限由 biz 决定。AMQP delivery 和 Accept 不进入 service/biz。

连接建立、停止和资源释放继续作为 server 的基础设施生命周期管理，直接使用 Data；不为这些初始化操作增加逐层转发方法。`RabbitMQServer` 构造已连接 service 的调度器，启动时调用 OpenRetryConsumer 和 Run；实际 RPC 和业务结果分类见第四步。

分层重构后，异步服务全模块测试与构建、公共消息和 RabbitMQ 定向测试通过。完整调用链测试覆盖成功确认、service 校验失败、biz 业务约束失败及真实 data 未接入实现返回错误；没有连接真实 RabbitMQ、业务数据库或调用用户服务 RPC。

## 第四步：注销续办与正式消费

正式入口已装配并启动 `server → service → biz → data → 用户服务 RPC`。`Start` 持续运行消费循环，消费、订阅初始化或关闭失败会返回 Kratos，使进程报告错误退出；不会在消息循环已经结束后仍伪报正常运行。用户服务已负责清理幂等、推进轮次、发送下一轮和写入状态 2，异步服务不再重复实现这些业务。

- data 在运行期创建并复用一个用户服务 gRPC 连接，固定发现 `videoweb.user.service`，调用公开 proto 的 `RetryAccountDeletion`。每条消息只调用一次原始用户 ID 和轮次，不从消息构造任意 RPC 地址。
- biz 保留原有五轮退避，按用户服务的主 reason 和元数据分类，处理完成才由 server 单条 `Accept`。
- 取消期间保持消息未确认。进程重新启动后，重新交付的任务按原轮次重新计时；当前没有自动重连、Outbox 或补投扫描。

| 用户服务返回结果 | 当前消息 |
| --- | --- |
| RPC 成功，包含用户已经不存在的幂等成功 | 确认。 |
| `ACCOUNT_DELETION_RETRY_SCHEDULED`，且 `retry_scheduled=true`、`retry_count` 等于当前轮次加一 | 确认，下一轮由用户服务负责发布；第 5 轮不接受第 6 轮交接。 |
| `ACCOUNT_DELETION_FAILED`，表示状态 2 已确认 | 确认，记录需要人工处理的日志。 |
| 发布失败、失败状态写入失败、无效消息、无法识别的业务错误、调用或确认失败 | 保持未确认，停止本轮消费并报告错误。 |

可配置 `retry.max_concurrency`（零值默认 500）和 `retry.rpc_timeout`（默认 120 秒）。接收额度与处理并发使用同一值；RPC 超时从实际调用起计算，不包含最长 1024 秒的退避等待。请求 context、客户端超时和用户服务的 `server.grpc.timeout` 中较短者会生效；用户服务示例目前为 10 秒，部署时应结合注销规模设置两端超时。

运行前需准备用户服务可发现的 gRPC 实例，并为用户服务配置 `data.rabbit`，使其可以发布下一轮任务。仓库中异步服务只依赖用户服务的公开 API，通过本地 replace 引用，不直接访问用户业务表。运行配置仍由操作者自行设置，未修改被忽略的本机配置或其他分支的部署清单。

本批通过异步服务全模块测试与构建，以及用户服务 biz/service 回归。新增测试使用本机临时 gRPC 服务、内存发现记录和消息桩，覆盖跨 RPC 参数与错误元数据、超时取消、下一轮交接、状态 2、状态写入及发布失败、运行错误退出和正常关闭顺序；未连接真实 RabbitMQ、Consul 或业务数据库执行端到端注销。用户文件相关回归首次在默认临时目录下失败，改用 D 盘隔离 TEMP/TMP/GOTMPDIR 后通过，未修改用户服务实现。
