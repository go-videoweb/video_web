# 使用 Docker Desktop/BuildKit 内置解析器，避免额外下载 docker/dockerfile 前端镜像。
# 从 video_web_backend 根目录构建，复制兄弟模块以满足 go.mod 的本地 replace。
FROM --platform=$BUILDPLATFORM golang:1.25-bookworm AS builder
ARG TARGETOS=linux
ARG TARGETARCH=amd64
# Go 依赖下载默认使用国内代理，可通过构建参数覆盖。
ARG GO_PROXY=https://goproxy.cn,https://proxy.golang.org,direct
ARG GO_BUILD_VERBOSE=false
WORKDIR /workspace
COPY util ./util
COPY vw_user ./vw_user
COPY vw_video ./vw_video
COPY async_service ./async_service
WORKDIR /workspace/async_service
# 只构建正式消费者入口，不运行代码生成、测试或连接基础设施。
RUN if [ "$GO_BUILD_VERBOSE" = true ]; then set -- -v -x; fi; \
    GOPROXY="$GO_PROXY" CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" \
    go build "$@" -mod=readonly -o /out/async_service ./cmd/async_service

FROM debian:bookworm-slim
# 先用构建镜像已有的 CA 证书验证 HTTPS，再安装运行阶段的证书包。
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
RUN sed -i 's|http://deb.debian.org/|https://deb.debian.org/|g' /etc/apt/sources.list.d/debian.sources \
    && apt-get -o Acquire::Retries=2 -o APT::Update::Error-Mode=any update \
    && apt-get install -y --no-install-recommends ca-certificates netbase \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --gid 1000 videoweb \
    && useradd --uid 1000 --gid 1000 --no-create-home videoweb
COPY --from=builder /out/async_service /app/async_service
WORKDIR /app
USER 1000:1000
# 异步服务不监听 HTTP/gRPC，因此不声明 EXPOSE；配置通过只读挂载提供。
ENTRYPOINT ["/app/async_service"]
CMD ["-conf", "/etc/videoweb/config.yaml"]
