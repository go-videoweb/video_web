//go:build api_test

package api_test

import (
	"os"
	"testing"

	"vw_gateway/tests/helpers"
	"vw_gateway/tests/identity"
)

// identitySuite 使用现有入口配置构造场景，不自动登录或注册。
func identitySuite(t *testing.T) identity.Suite {
	t.Helper()
	cfg, err := helpers.LoadConfig()
	if err != nil {
		t.Fatal("读取身份测试配置失败")
	}
	return identity.Suite{
		Client:   apiClient,
		Username: cfg.Username,
		Password: cfg.Password,
		Timeout:  cfg.Timeout,
	}
}

// TestIdentityLogin 对远程网关验证 U01 及其会话副作用，不并行共享登录账号。
func TestIdentityLogin(t *testing.T) {
	runBusinessCase(t, identitySuite(t).RunLogin)
}

// registrationSuite 按用途隔离一次性夹具，避免注册与注销测试重复消费同一验证码。
func registrationSuite(t *testing.T, prefix string) identity.Suite {
	t.Helper()
	suite := identitySuite(t)
	enabled, err := identity.ValidateRegistrationFlag(os.Getenv(prefix))
	if err != nil {
		t.Fatal(err)
	}
	suite.Registration = identity.Registration{
		Enabled:  enabled,
		Username: os.Getenv(prefix + "_USERNAME"),
		Email:    os.Getenv(prefix + "_EMAIL"),
		Password: os.Getenv(prefix + "_PASSWORD"),
		Code:     os.Getenv(prefix + "_CODE"),
	}
	return suite
}

// TestIdentityRegister 创建用户后通过注销后处理清理账号。
func TestIdentityRegister(t *testing.T) {
	runBusinessCase(t, registrationSuite(t, "API_TEST_REGISTER").RunRegister)
}

// TestIdentityDeleteAccount 使用一次性新账号验证注销，不删除长期登录账号。
func TestIdentityDeleteAccount(t *testing.T) {
	runBusinessCase(t, registrationSuite(t, "API_TEST_DELETE_ACCOUNT").RunDeleteAccount)
}

// TestIdentityLogout 对远程网关验证 U03，仅注销本测试账号的会话。
func TestIdentityLogout(t *testing.T) {
	runBusinessCase(t, identitySuite(t).RunLogout)
}
