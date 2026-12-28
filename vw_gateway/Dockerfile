# 使用 BuildKit 内置 Dockerfile 解析器，从后端仓库根目录构建。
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
COPY vw_gateway ./vw_gateway
WORKDIR /workspace/vw_gateway
# 只编译当前服务入口；保留源码路径供 runtime.Caller 定位资源。
RUN if [ "$GO_BUILD_VERBOSE" = true ]; then set -- -v -x; fi; \
    GOPROXY="$GO_PROXY" CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" \
    go build "$@" -mod=readonly -o /out/service ./cmd/vw_gateway

FROM debian:bookworm-slim
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates netbase \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --gid 1000 videoweb \
    && useradd --uid 1000 --gid 1000 --no-create-home videoweb \
    && mkdir -p /workspace/resources/default /workspace/resources/tmp /app /seed \
    && chown -R 1000:1000 /workspace/resources /app /seed
# /app/service、/seed/avatar.jpg 与现有 Kubernetes 主容器及初始化容器保持一致。
COPY --from=builder /out/service /app/service
COPY resources/default/avatar.jpg /seed/avatar.jpg
COPY --chown=1000:1000 resources/default/avatar.jpg /workspace/resources/default/avatar.jpg
WORKDIR /app
USER 1000:1000
ENTRYPOINT ["/app/service"]
CMD ["-conf", "/etc/videoweb/config.yaml"]
