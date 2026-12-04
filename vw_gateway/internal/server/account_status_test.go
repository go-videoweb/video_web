package server

import (
	"context"
	"encoding/json"
	"errors"
	kerr "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/redis/go-redis/v9"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
	"util/helper"
	"vw_gateway/internal/biz/userbiz"
	"vw_gateway/internal/biz/videobiz"
	"vw_gateway/internal/conf"
	"vw_gateway/internal/pkg/middlewares/auth"
	user "vw_gateway/internal/service/user_service"
	video "vw_gateway/internal/service/video_service"
)

// accountStatusRepo 模拟用户服务的状态校验，其他身份操作不会被调用。
type accountStatusRepo struct {
	userbiz.UserIdentityRepo       // 未使用的身份操作。
	err                      error // 状态校验结果。
	userID                   int64 // 实际校验的用户 ID。
	calls                    int   // 校验次数。
}

// CheckUserActive 记录校验对象并返回配置的账号或基础设施错误。
func (r *accountStatusRepo) CheckUserActive(_ context.Context, userID int64) error {
	r.userID = userID
	r.calls++
	return r.err
}

// newActiveIdentityService 为既有 HTTP 路由测试提供正常账号校验，不访问外部服务。
func newActiveIdentityService() *user.IdentityService {
	logger := log.NewStdLogger(io.Discard)
	return user.NewUserIdentityService(userbiz.NewUserIdentityUsecase(&accountStatusRepo{}, nil, logger), logger)
}

// TestAccountStatusHTTPRouting 验证真实 HTTP 中间件调用账号校验，错误按 HTTP 200 返回且不进入详情业务。
func TestAccountStatusHTTPRouting(t *testing.T) {
	const secret = "http-account-status-test"
	access, refresh, err := (&auth.JWTAuth{Secret: secret, AccessExpireTime: time.Hour, RefreshExpireTime: 24 * time.Hour}).CreateToken(7, "viewer", false)
	if err != nil {
		t.Fatal(err)
	}
	// 使用用户服务的业务码模拟真实 gRPC 错误，验证网关恢复原始 code。
	accountError := kerr.New(4149, "USER_ACCOUNT_UNAVAILABLE", "账号正在注销或已不可用")
	rpcError := kerr.FromError(helper.WithRPCBusinessCode(accountError)).GRPCStatus().Err()
	for _, tc := range []struct {
		name     string // 测试场景。
		err      error  // 用户服务返回的错误。
		wantCode int32  // HTTP 响应体中的业务码。
	}{
		{name: "active"},
		{name: "account deleting", err: rpcError, wantCode: accountError.Code},
		{name: "RPC failure", err: errors.New("user service unavailable"), wantCode: 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &sessionStoreHook{value: access}
			cache := redis.NewClusterClient(&redis.ClusterOptions{Addrs: []string{"127.0.0.1:1"}, MaxRetries: -1})
			cache.AddHook(store)
			t.Cleanup(func() { _ = cache.Close() })
			logger := log.NewStdLogger(io.Discard)
			accounts := &accountStatusRepo{err: tc.err}
			identity := user.NewUserIdentityService(userbiz.NewUserIdentityUsecase(accounts, nil, logger), logger)
			details := &optionalDetailRepo{}
			service := video.NewVideoInfoService(videobiz.NewVideoInfoUsecase(details, logger), logger)
			server := NewHTTPServer(&conf.Server{Http: &conf.Server_HTTP{}}, &conf.JWT{Secret: secret}, nil, nil, identity, nil, cache, nil, nil, service, nil, nil, logger)
			req := httptest.NewRequest(http.MethodGet, "/api/v1/video/42/info?user_id=99", nil)
			req.Header.Set("Authorization", "Bearer "+access)
			req.Header.Set("Refresh-Token", "Bearer "+refresh)
			recorder := httptest.NewRecorder()
			server.ServeHTTP(recorder, req)
			if accounts.calls != 1 || accounts.userID != 7 || recorder.Code != http.StatusOK {
				t.Fatalf("账号校验未接通或响应状态错误: %d %s", recorder.Code, recorder.Body.String())
			}
			var body struct {
				Code int32 `json:"code"` // 响应业务码。
			}
			if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil || body.Code != tc.wantCode {
				t.Fatalf("错误未正确编码: %s", recorder.Body.String())
			}
			if tc.err != nil && details.calls != 0 {
				t.Fatal("账号校验失败后仍执行详情业务")
			}
			if tc.err == nil && (details.calls != 1 || details.userID != 7) {
				t.Fatal("正常账号身份未传递至详情业务")
			}
		})
	}
}
