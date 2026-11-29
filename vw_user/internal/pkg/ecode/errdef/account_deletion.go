package errdef

import (
	kerr "github.com/go-kratos/kratos/v2/errors"
	"vw_user/internal/pkg/ecode"
)

// ErrAccountDeletionConflict 表示确认密码后账号状态或版本发生变化，本次未更新注销状态。
var ErrAccountDeletionConflict = kerr.New(ecode.AccountDeletionConflict, "ACCOUNT_DELETION_CONFLICT", "账号信息已变化，请重新确认后重试注销")

// ErrAccountDeletionSessionInvalidationFailed 表示账号已进入注销中，但登录态缓存未能清理。
var ErrAccountDeletionSessionInvalidationFailed = kerr.New(ecode.AccountDeletionSessionInvalidationFailed, "ACCOUNT_DELETION_SESSION_INVALIDATION_FAILED", "账号已进入注销中，但登录态清理失败，请重试处理")

// ErrAccountDeletionNotReady 表示账号尚未进入注销中，不允许清理关联数据。
var ErrAccountDeletionNotReady = kerr.New(ecode.AccountDeletionNotReady, "ACCOUNT_DELETION_NOT_READY", "账号尚未进入注销状态，不能清理关联数据")
