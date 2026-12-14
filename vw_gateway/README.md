# Kratos Project Template

## 当前登录账号与用户资料查询的错误码

网关业务错误以 HTTP 200 返回，客户端读取响应体的 `code`。

| 业务码 | 含义 | 客户端处理 |
| --- | --- | --- |
| `3136 / SESSION_USER_NOT_FOUND` | 网关校验会话时确认当前账号已不存在 | 清理当前会话 |
| `4148 / USER_NOT_FOUND` | 用户资料查询的目标不存在或不可对外查看 | 展示用户不可用，保留浏览者会话 |
| `4149 / USER_ACCOUNT_UNAVAILABLE` | 当前账号正在注销或已不可用 | 清理当前会话并提示账号不可用 |

`3136` 也适用于允许匿名访问的视频详情，但仅在凭证通过校验后检查当前账号时返回。凭证本身无效时沿用游客访问规则，数据库或 RPC 故障沿用原错误处理。

## Install Kratos
```
go install github.com/go-kratos/kratos/cmd/kratos/v2@latest
```
## Create a service
```
# Create a template project
kratos new server

cd server
# Add a proto template
kratos proto add api/server/server.proto
# Generate the proto code
kratos proto client api/server/server.proto
# Generate the source code of service by proto file
kratos proto server api/server/server.proto -t internal/service

go generate ./...
go build -o ./bin/ ./...
./bin/server -conf ./configs
```
## Generate other auxiliary files by Makefile
```
# Download and update dependencies
make init
# Generate API files (include: pb.go, http, grpc, validate, swagger) by proto file
make api
# Generate all files
make all
```
## Automated Initialization (wire)
```
# install wire
go get github.com/google/wire/cmd/wire

# generate wire
cd cmd/server
wire
```

## Docker
```bash
# build
cd .. # 从仓库根目录执行
docker build -f vw_gateway/Dockerfile -t <your-docker-image-name> .

# run
docker run --rm -p 8000:8000 -p 9000:9000 -v </path/to/your/configs>:/data/conf <your-docker-image-name>
```

