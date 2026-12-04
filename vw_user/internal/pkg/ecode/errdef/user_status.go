package errdef

import (
	kerr "github.com/go-kratos/kratos/v2/errors"
	"vw_user/internal/pkg/ecode"
)

// ErrUserAccountUnavailable 表示账号正在注销或处于不可使用的状态。
var ErrUserAccountUnavailable = kerr.New(ecode.UserAccountUnavailable, "USER_ACCOUNT_UNAVAILABLE", "账号正在注销或已不可用")
