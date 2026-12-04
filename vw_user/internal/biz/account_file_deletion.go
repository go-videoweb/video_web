package biz

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"vw_user/internal/pkg/ecode/errdef"
)

// userFileLocks 仅协调本实例的头像写入与注销清理，不提供跨服务或跨实例互斥。
var userFileLocks sync.Map

// userFileLock 返回用户共用的文件锁；不能删除条目，否则在途调用可能持有不同的锁。
func userFileLock(userID int64) *sync.RWMutex {
	lock, _ := userFileLocks.LoadOrStore(userID, &sync.RWMutex{})
	return lock.(*sync.RWMutex)
}

// cleanupUserFiles 由已校验注销状态的业务用例调用，删除本实例 resources/{user_id} 全目录。
// 有在途头像上传时立即返回，目录不存在则幂等成功；共享默认头像、tmp 及其他用户目录保留。
func (u *FileUsecase) cleanupUserFiles(ctx context.Context, userID int64) error {
	if userID <= 0 {
		return errdef.ErrInvalidUserID
	}
	lock := userFileLock(userID)
	if !lock.TryLock() {
		return errdef.ErrAccountFilesBusy
	}
	defer lock.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := userFileDeletionPath(u.resourceDir, userID)
	if err != nil {
		return err
	}
	if target == "" {
		return nil
	}
	if err := os.RemoveAll(target); err != nil {
		return errdef.ErrAccountFilesDeleteFailed.WithCause(err)
	}
	return nil
}

// userFileDeletionPath 验证服务端资源根目录下以正用户 ID 命名的直接子目录。
// 不接受数据库路径；根或目录不存在返回空路径，拒绝普通文件及用户目录符号链接。
func userFileDeletionPath(root string, userID int64) (string, error) {
	if root == "" || userID <= 0 {
		return "", errdef.ErrAccountFilesPathInvalid
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", errdef.ErrAccountFilesPathInvalid.WithCause(err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(abs)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", errdef.ErrAccountFilesPathInvalid.WithCause(err)
	}
	target := filepath.Join(resolvedRoot, strconv.FormatInt(userID, 10))
	if filepath.Dir(target) != resolvedRoot {
		return "", errdef.ErrAccountFilesPathInvalid
	}
	info, err := os.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", errdef.ErrAccountFilesPathInvalid.WithCause(err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errdef.ErrAccountFilesPathInvalid
	}
	actual, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", errdef.ErrAccountFilesPathInvalid.WithCause(err)
	}
	if actual != target {
		return "", errdef.ErrAccountFilesPathInvalid
	}
	return target, nil
}
