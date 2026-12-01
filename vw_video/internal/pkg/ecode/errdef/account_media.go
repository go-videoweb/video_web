package errdef

import (
	kerr "github.com/go-kratos/kratos/v2/errors"
	"vw_video/internal/pkg/ecode"
)

// ErrAccountMediaBusy 表示在途媒体任务尚未退出，注销清理可以稍后重试。
var ErrAccountMediaBusy = kerr.New(ecode.AccountMediaBusy, "ACCOUNT_MEDIA_BUSY", "视频仍在上传或处理中，请稍后重试注销清理")

// ErrAccountMediaPathInvalid 表示用户媒体目录未通过归属与符号链接校验。
var ErrAccountMediaPathInvalid = kerr.New(ecode.AccountMediaPathInvalid, "ACCOUNT_MEDIA_PATH_INVALID", "用户媒体目录不合法")

// ErrAccountMediaDeleteFailed 表示数据库清理可能已经提交，但本地媒体文件尚未全部删除。
var ErrAccountMediaDeleteFailed = kerr.New(ecode.AccountMediaDeleteFailed, "ACCOUNT_MEDIA_DELETE_FAILED", "用户媒体文件清理失败，请重试")
