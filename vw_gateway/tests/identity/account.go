package identity

import (
	"net/http"
	"testing"

	"vw_gateway/internal/pkg/ecode"
	"vw_gateway/tests/helpers"
)

const deleteAccountPath = "/api/v1/user/account/delete"

// createdAccount 仅拥有本轮注册夹具；不得用于清理配置中的长期登录账号。
type createdAccount struct {
	suite         Suite
	fixture       Registration
	value         session
	cleanupNeeded bool
	deleted       bool
}

// registerAccount 在请求前登记后处理，覆盖成功响应断言失败、部分成功和网络结果不确定。
// 明确的注册拒绝不触发删除；不确定结果仅尝试登录并注销夹具账号，不重放注册。
func (s Suite) registerAccount(t *testing.T, fixture Registration, operation string) (*createdAccount, *helpers.Response) {
	t.Helper()
	if fixture.Username == "" || fixture.Username == s.Username || fixture.Password == "" || fixture.Email == "" || fixture.Code == "" {
		t.Fatal("创建夹具必须使用独立的新账号，不能复用长期登录账号")
	}
	account := &createdAccount{suite: s, fixture: fixture, cleanupNeeded: true}
	t.Cleanup(func() {
		if account.cleanupNeeded && !account.deleted {
			account.delete(t, "")
		}
	})
	response := s.request(t, s.Client.WithTokens("", ""), http.MethodPost, "/api/v1/user/register",
		registerBody(fixture.Username, fixture.Email, fixture.Password, fixture.Code), operation)
	apiErr, err := response.BusinessError()
	if err == nil && apiErr != nil {
		account.cleanupNeeded = apiErr.Code == ecode.RegistrationSessionFailed && apiErr.Metadata["user_created"] == "true"
	}
	// 尽早保留可用凭证，即使后续严格协议断言失败也能进入清理。
	var envelope struct {
		Data session `json:"data"`
	}
	if response.DecodeJSON(&envelope) == nil {
		account.value = envelope.Data
	}
	return account, response
}

// CreateAccount 为其他业务模块创建临时账号，并在当前测试结束时注销。
// 返回账号 HTTP 身份视图及字符串 ID；清理会重新登录，改密测试须先恢复夹具密码。
func (s Suite) CreateAccount(t *testing.T, fixture Registration) (*helpers.APIClient, string) {
	t.Helper()
	account, response := s.registerAccount(t, fixture, "")
	account.value = readSession(t, response)
	return s.Client.WithTokens(account.value.Access, account.value.Refresh), account.value.UserID
}

// delete 只接受同步完成；异步重试或清理失败保留失败结果，不能用退出登录冒充账号删除。
func (a *createdAccount) delete(t *testing.T, operation string) {
	t.Helper()
	if operation == "" || a.value.Access == "" || a.value.Refresh == "" {
		login := a.suite
		login.Username, login.Password = a.fixture.Username, a.fixture.Password
		a.value = login.login(t, false)
	}
	response := a.suite.request(t, a.suite.Client.WithTokens(a.value.Access, a.value.Refresh), http.MethodPost,
		deleteAccountPath, map[string]string{"password": a.fixture.Password}, operation)
	helpers.AssertAPIJSONSuccess(t, response)
	var body struct {
		StatusCode int `json:"statusCode"`
	}
	if response.DecodeJSON(&body) != nil || body.StatusCode != 200 {
		t.Fatal("账号注销未同步完成，后处理失败；请核对测试账号及后台续办状态")
	}
	a.deleted = true
	a.suite.checkSession(t, a.value, ecode.IDENTITY_ErrUserLoggedOut)
	login := a.suite.request(t, a.suite.Client.WithTokens("", ""), http.MethodPost, "/api/v1/user/login",
		map[string]string{"username": a.fixture.Username, "password": a.fixture.Password}, "")
	helpers.AssertAPIError(t, login, userNotFound, "")
}

// RunDeleteAccount 验证匿名、单 Token、错误密码、空密码、真实注销及旧会话拒绝重入。
// 成功路径只使用新注册夹具；前置创建也登记注销钩子，不删除长期登录账号。
func (s Suite) RunDeleteAccount(t *testing.T) {
	t.Helper()
	anonymous := s.request(t, s.Client.WithTokens("", ""), http.MethodPost, deleteAccountPath,
		map[string]string{"password": "unused"}, "DeleteAccount")
	helpers.AssertAPIError(t, anonymous, ecode.AUTH_TokenMissing, "")
	t.Run("新账号注销", func(t *testing.T) {
		fixture := s.Registration
		if !fixture.Enabled {
			t.Skip("未启用一次性注册夹具；注销成功及密码校验未验证")
		}
		account, response := s.registerAccount(t, fixture, "")
		account.value = readSession(t, response)
		for _, tc := range []struct {
			name, access, refresh, password string
			code                            int32
		}{
			{"仅AccessToken", account.value.Access, "", fixture.Password, ecode.AUTH_TokenMissing},
			{"仅RefreshToken", "", account.value.Refresh, fixture.Password, ecode.AUTH_TokenMissing},
			{"错误密码", account.value.Access, account.value.Refresh, "wrong-" + uniqueSuffix(t), passwordError},
			{"空密码", account.value.Access, account.value.Refresh, "", 4004},
		} {
			t.Run(tc.name, func(t *testing.T) {
				resp := s.request(t, s.Client.WithTokens(tc.access, tc.refresh), http.MethodPost, deleteAccountPath,
					map[string]string{"password": tc.password}, "DeleteAccount")
				helpers.AssertAPIError(t, resp, tc.code, "")
				s.checkSession(t, account.value, 0)
			})
		}
		account.delete(t, "DeleteAccount")
		repeated := s.request(t, s.Client.WithTokens(account.value.Access, account.value.Refresh), http.MethodPost,
			deleteAccountPath, map[string]string{"password": fixture.Password}, "DeleteAccount")
		helpers.AssertAPIError(t, repeated, ecode.IDENTITY_ErrUserLoggedOut, "")
	})
}
