package biz

import (
	"path/filepath"

	"github.com/google/wire"
)

const (
	kb = 1024
	mb = 1024 * 1024

	coverName = "cover"
	videoPath = "video"
	dashPath  = "dash"
	dashName  = "dash.mpd"
)

// ProviderSet is biz providers.
var ProviderSet = wire.NewSet(
	NewVideoInfoUsecase,
	NewInteractUseCase,
	NewVideoCommentUsecase,
)

var resourcePath string

// InitResourcePath 在装配业务依赖前设置媒体根目录，相对路径以进程工作目录为基准。
func InitResourcePath(path string) error {
	if path == "" {
		path = "./resources"
	}
	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	resourcePath = absolutePath
	return nil
}
