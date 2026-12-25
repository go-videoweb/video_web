package videodata

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/dtm-labs/dtm/client/dtmgrpc"
	"google.golang.org/protobuf/proto"
	"util/getid"
	"vw_gateway/internal/conf"
)

// SagaEndpoints 保存网关提交事务和 DTM 回调业务分支的稳定地址。
type SagaEndpoints struct {
	coordinator string
	user        string
	video       string
}

// NewSagaEndpoints 从 DTM 配置读取协调器和两个回调地址，并在启动时检查地址格式。
// 输入为 dtm.dtm_config，返回验证后的三个地址；缺少地址或不是 host:port 时返回错误。
// 示例：target 可以是 dtm.videoweb.svc.cluster.local:36790。
func NewSagaEndpoints(c *conf.DTM) (SagaEndpoints, error) {
	config := c.GetDtmConfig()
	endpoints := SagaEndpoints{coordinator: config.GetTarget(), user: config.GetUserEndpoint(), video: config.GetVideoEndpoint()}
	configuredEndpoints := []struct{ key, addr string }{
		{key: "target", addr: endpoints.coordinator},
		{key: "user_endpoint", addr: endpoints.user},
		{key: "video_endpoint", addr: endpoints.video},
	}
	for _, endpoint := range configuredEndpoints {
		host, port, err := net.SplitHostPort(endpoint.addr)
		if err != nil || host == "" || strings.ContainsAny(host, "/?#@ \t\r\n") {
			return SagaEndpoints{}, fmt.Errorf("dtm.dtm_config.%s 必须为 host:port", endpoint.key)
		}
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return SagaEndpoints{}, fmt.Errorf("dtm.dtm_config.%s 的端口须为 1 到 65535", endpoint.key)
		}
	}
	return endpoints, nil
}

type sagaMember struct {
	method           string
	compensateMethod string
	payload          proto.Message
}

func newSaga(ctx context.Context, dtmServerAddr string) (string, *dtmgrpc.SagaGrpc) {
	gid := getid.GetUUID()
	saga := dtmgrpc.NewSagaGrpcWithContext(ctx, dtmServerAddr, gid)
	return gid, saga
}
func wrapSagaAdd(saga *dtmgrpc.SagaGrpc, member ...*sagaMember) *dtmgrpc.SagaGrpc {
	for _, s := range member {
		saga.Add(s.method, s.compensateMethod, s.payload)
	}
	saga.WaitResult = true
	return saga
}

func wrapSaga(ctx context.Context, dtmServerAddr string, member ...*sagaMember) (string, *dtmgrpc.SagaGrpc) {
	gid, saga := newSaga(ctx, dtmServerAddr)
	wrapSagaAdd(saga, member...)
	return gid, saga
}
