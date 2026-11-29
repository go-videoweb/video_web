package auth

import (
	"context"
	"errors"
	"github.com/go-kratos/kratos/v2/transport"
	"testing"
	"time"
	"vw_gateway/internal/pkg/ecode/errdef"
)

// allowActiveAccount 为已有凭证测试提供正常账号，不连接用户服务。
func allowActiveAccount(context.Context, int64) error {
	return nil
}

// TestJwtAuthAccountStatus 验证账号校验先于业务和刷新，故障不会降级成游客成功。
func TestJwtAuthAccountStatus(t *testing.T) {
	failure := errors.New("account unavailable")
	for _, tc := range []struct {
		name           string // 测试场景。
		anonymous      bool   // 接口是否允许游客。
		expired        bool   // access token 是否过期。
		missingChecker bool   // 是否缺少账号校验器。
	}{
		{name: "protected account rejected"},
		{name: "optional account rejected", anonymous: true},
		{name: "refresh account rejected", expired: true},
		{name: "missing checker", missingChecker: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const secret = "account-status-test"
			expiration := time.Hour
			if tc.expired {
				expiration = -time.Hour
			}
			access, refresh, err := (&JWTAuth{Secret: secret, AccessExpireTime: expiration, RefreshExpireTime: 24 * time.Hour}).CreateToken(7, "viewer", false)
			if err != nil {
				t.Fatal(err)
			}
			ctx := transport.NewServerContext(context.WithValue(context.Background(), "user_id", int64(99)), optionalTransport{headers: optionalHeader{
				AccessTokenHeader:  "Bearer " + access,
				RefreshTokenHeader: "Bearer " + refresh,
			}})
			cache := &optionalCache{value: access}
			checks, calls := 0, 0
			checker := func(ctx context.Context, userID int64) error {
				checks++
				if userID != 7 || ctx.Value("user_id") != int64(0) {
					t.Fatal("未使用凭证身份校验账号，或提前注入了身份")
				}
				return failure
			}
			want := failure
			if tc.missingChecker {
				checker = nil
				want = errdef.INTERNAL_ERROR
			}
			resp, err := JwtAuth(secret, time.Hour, cache, func(context.Context, string) bool { return tc.anonymous }, checker)(func(context.Context, interface{}) (interface{}, error) {
				calls++
				return nil, nil
			})(ctx, nil)
			if !errors.Is(err, want) || resp != nil || calls != 0 || cache.sets != 0 {
				t.Fatalf("账号不可用时仍执行业务或刷新: %v，业务 %d，缓存写入 %d", err, calls, cache.sets)
			}
			if !tc.missingChecker && checks != 1 {
				t.Fatalf("账号校验次数: %d", checks)
			}
		})
	}
}
