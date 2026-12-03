package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"util/helper"
	idv1 "vw_gateway/api/v1/user/identity"
	"vw_gateway/internal/biz/userbiz"
	"vw_gateway/internal/conf"
	"vw_gateway/internal/pkg/middlewares/auth"
	user "vw_gateway/internal/service/user_service"

	kerr "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/redis/go-redis/v9"
)

// accountDeletionHTTPRepo 模拟网关的单次注销转发和正常账号状态校验。
type accountDeletionHTTPRepo struct {
	userbiz.UserIdentityRepo        // 本测试不调用的身份操作。
	userID                   int64  // 实际注销目标。
	password                 string // 实际转发的当前密码。
	calls                    int    // 下游调用次数。
	err                      error  // 下游原始业务错误。
}

// CheckUserActive 允许有效登录用户通过状态校验，不使用真实用户服务。
func (r *accountDeletionHTTPRepo) CheckUserActive(ctx context.Context, userID int64) error {
	return nil
}

// DeleteAccount 记录网关从鉴权上下文获取的身份，模拟下游成功或失败。
func (r *accountDeletionHTTPRepo) DeleteAccount(ctx context.Context, userID int64, password string) error {
	r.userID, r.password = userID, password
	r.calls++
	return r.err
}

// TestAccountDeletionHTTP 验证首次注销强制鉴权、伪造身份无效、HTTP 200 错误编码及续办不对外暴露。
func TestAccountDeletionHTTP(t *testing.T) {
	const secret = "account-deletion-test"
	access, refresh, err := (&auth.JWTAuth{Secret: secret, AccessExpireTime: time.Hour, RefreshExpireTime: 24 * time.Hour}).CreateToken(7, "viewer", false)
	if err != nil {
		t.Fatal(err)
	}
	cache := redis.NewClusterClient(&redis.ClusterOptions{Addrs: []string{"127.0.0.1:1"}, MaxRetries: -1})
	cache.AddHook(&sessionStoreHook{value: access})
	t.Cleanup(func() { _ = cache.Close() })
	logger := log.NewStdLogger(io.Discard)
	r := &accountDeletionHTTPRepo{}
	identity := user.NewUserIdentityService(userbiz.NewUserIdentityUsecase(r, nil, logger), logger)
	server := NewHTTPServer(&conf.Server{Http: &conf.Server_HTTP{}}, &conf.JWT{Secret: secret, AccessTokenExpiration: 1},
		nil, nil, identity, nil, cache, nil, nil, nil, nil, nil, logger)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/user/account/delete", strings.NewReader(`{"password":"current-password"}`))
	request.Header.Set("Content-Type", "application/json")
	writer := httptest.NewRecorder()
	server.ServeHTTP(writer, request)
	assertMissingToken(t, writer)
	if r.calls != 0 {
		t.Fatal("未登录仍触发注销")
	}
	for _, fail := range []bool{false, true} {
		if fail {
			// 模拟下游 gRPC 的业务码详情，网关应恢复原业务码和调度结果。
			r.err = helper.WithRPCBusinessCode(kerr.New(4157, "ACCOUNT_DELETION_RETRY_PUBLISH_FAILED", "重试消息发送失败").
				WithMetadata(map[string]string{"account_deleting": "true", "retry_scheduled": "false"})).(*kerr.Error).GRPCStatus().Err()
		}
		request := httptest.NewRequest(http.MethodPost, "/api/v1/user/account/delete?user_id=999", strings.NewReader(`{"password":"current-password","userId":"888"}`))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+access)
		request.Header.Set("Refresh-Token", "Bearer "+refresh)
		writer := httptest.NewRecorder()
		server.ServeHTTP(writer, request)
		if writer.Code != http.StatusOK || r.userID != 7 || r.password != "current-password" {
			t.Fatal("HTTP 结果或目标身份错误", writer.Code, writer.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(writer.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if fail {
			if body["code"] != float64(4157) || body["reason"] != "ACCOUNT_DELETION_RETRY_PUBLISH_FAILED" {
				t.Fatal("下游业务错误未保留", body)
			}
		} else if body["statusCode"] != float64(200) {
			t.Fatal("注销成功响应不正确", body)
		}
	}
	if r.calls != 2 {
		t.Fatal("网关重复调用或组合业务", r.calls)
	}
	if !NewWhitelistMatcher()(context.Background(), idv1.OperationIdentityDeleteAccount) {
		t.Fatal("注销被加入匿名白名单")
	}
	writer = httptest.NewRecorder()
	server.ServeHTTP(writer, httptest.NewRequest(http.MethodPost, "/api/v1/user/account/retry", nil))
	if writer.Code != http.StatusNotFound && writer.Code != http.StatusMethodNotAllowed {
		t.Fatal("内部续办被暴露为 HTTP 路由", writer.Code)
	}
}
