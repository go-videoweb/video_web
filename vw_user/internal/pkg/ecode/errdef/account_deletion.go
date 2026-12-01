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

// ErrAccountFilesBusy 表示本实例仍有该用户的头像写入，清理方应等待任务结束后重试。
var ErrAccountFilesBusy = kerr.New(ecode.AccountFilesBusy, "ACCOUNT_FILES_BUSY", "用户文件仍在上传，请稍后重试注销清理")

// ErrAccountFilesPathInvalid 表示待删除目标不是资源根目录下受控的用户目录。
var ErrAccountFilesPathInvalid = kerr.New(ecode.AccountFilesPathInvalid, "ACCOUNT_FILES_PATH_INVALID", "用户文件目录不符合清理范围")

// ErrAccountFilesDeleteFailed 表示数据库清理已提交，本实例文件删除失败，需要重试。
var ErrAccountFilesDeleteFailed = kerr.New(ecode.AccountFilesDeleteFailed, "ACCOUNT_FILES_DELETE_FAILED", "用户文件清理失败，请重试处理")
