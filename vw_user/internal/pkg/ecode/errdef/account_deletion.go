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

// ErrAccountDeletionRetryNotConfigured 表示发送实现尚未接入，不得假装消息已发送。
var ErrAccountDeletionRetryNotConfigured = kerr.New(ecode.AccountDeletionRetryNotConfigured, "ACCOUNT_DELETION_RETRY_NOT_CONFIGURED", "注销重试消息发送尚未配置")

// ErrAccountDeletionRetryPublishFailed 表示注销未完成，重试任务也未能确认发送。
var ErrAccountDeletionRetryPublishFailed = kerr.New(ecode.AccountDeletionRetryPublishFailed, "ACCOUNT_DELETION_RETRY_PUBLISH_FAILED", "注销未完成且重试消息发送失败，需要继续处理")

// ErrAccountDeletionRetryScheduled 表示清理未完成，但发送接口已确认接收下一轮任务。
var ErrAccountDeletionRetryScheduled = kerr.New(ecode.AccountDeletionRetryScheduled, "ACCOUNT_DELETION_RETRY_SCHEDULED", "注销尚未完成，已安排重试")

// ErrAccountDeletionFailed 表示已进入状态 2，停止自动清理并等待人工介入。
var ErrAccountDeletionFailed = kerr.New(ecode.AccountDeletionFailed, "ACCOUNT_DELETION_FAILED", "注销重试已耗尽，请人工处理")

// ErrInvalidAccountDeletionRetry 表示内部续办请求的轮次不在约定范围内。
var ErrInvalidAccountDeletionRetry = kerr.New(ecode.InvalidAccountDeletionRetry, "INVALID_ACCOUNT_DELETION_RETRY", "注销重试轮次无效")

// ErrAccountDeletionFailureStateWriteFailed 表示重试耗尽但失败状态尚未确认写入，任务仍需续办。
var ErrAccountDeletionFailureStateWriteFailed = kerr.New(ecode.AccountDeletionFailureStateWriteFailed, "ACCOUNT_DELETION_FAILURE_STATE_WRITE_FAILED", "注销失败状态写入失败，需要重试处理")
