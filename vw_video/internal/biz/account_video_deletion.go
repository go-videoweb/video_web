package biz

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"vw_video/internal/pkg/ecode/errdef"
)

// userMediaLocks 在当前单实例视频服务内协调上传、转码及注销目录清理，不提供分布式锁。
var userMediaLocks sync.Map

// userMediaLock 返回同一用户共用的媒体锁，不能删除锁条目导致并发调用使用不同锁。
func userMediaLock(userID int64) *sync.RWMutex {
	lock, _ := userMediaLocks.LoadOrStore(userID, &sync.RWMutex{})
	return lock.(*sync.RWMutex)
}

// beginUserMediaWrite 持有共享媒体锁并校验账号正常，调用方必须在全部写入结束后释放。
// 新上传等待注销清理释放独占锁后，仍需通过用户服务状态检查，不能重新创建注销目录。
func (uc *VideoInfoUsecase) beginUserMediaWrite(ctx context.Context, userID int64) (func(), error) {
	if userID <= 0 {
		return nil, errdef.ErrInvalidVideoUploadIDs
	}
	lock := userMediaLock(userID)
	lock.RLock()
	if err := uc.repo.CheckUserActive(ctx, userID); err != nil {
		lock.RUnlock()
		return nil, err
	}
	return lock.RUnlock, nil
}

// CleanupUserVideos 删除注销用户的视频及关联记录，再统一删除本实例的 resources/{user_id}。
// 用户状态 RPC、文件操作均不放入数据库事务。数据库提交后文件失败可重试，空目录也成功。
// 在途媒体任务未结束时不开始删除；仅保留用户对其他视频的评论；本人视频下评论及回复一并删除。
func (u *InteractUsecase) CleanupUserVideos(ctx context.Context, userID int64) error {
	if userID <= 0 {
		return ErrInvalidInteractionIdentity
	}
	if err := u.repo.CheckUserDeleting(ctx, userID); err != nil {
		return err
	}
	lock := userMediaLock(userID)
	if !lock.TryLock() {
		return errdef.ErrAccountMediaBusy
	}
	defer lock.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	// 先验证目录，避免数据库已删后才发现目标不在受控媒体根目录内。
	target, err := userMediaDeletionPath(u.mediaRoot, userID)
	if err != nil {
		return err
	}
	err = u.tx.WithTx(ctx, func(ctx context.Context) error {
		ids, err := u.repo.GetOwnedVideoIDs(ctx, userID)
		if err != nil {
			return err
		}
		if err := u.repo.DeleteVideoFavorites(ctx, ids); err != nil {
			return err
		}
		if err := u.repo.DeleteVideoStatuses(ctx, ids); err != nil {
			return err
		}
		if err := u.repo.DeleteVideoCommentLikes(ctx, ids); err != nil {
			return err
		}
		if err := u.repo.DeleteVideoComments(ctx, ids); err != nil {
			return err
		}
		if err := u.repo.DeleteVideoBarrageLikes(ctx, ids); err != nil {
			return err
		}
		if err := u.repo.DeleteVideoBarrages(ctx, ids); err != nil {
			return err
		}
		if err := u.repo.DeleteVideoUploadStatuses(ctx, ids); err != nil {
			return err
		}
		return u.repo.DeleteOwnedVideos(ctx, userID, ids)
	})
	if err != nil {
		return err
	}
	if target == "" {
		return nil
	}
	// 数据库已提交，媒体路由无法再读取这些视频；文件失败由调用方重试，不能恢复已删记录。
	if err := os.RemoveAll(target); err != nil {
		return errdef.ErrAccountMediaDeleteFailed.WithCause(err)
	}
	return nil
}

// userMediaDeletionPath 只接受媒体根目录下以正用户 ID 命名的真实目录，拒绝用户目录符号链接。
// 根或用户目录不存在返回空路径；不接受数据库存储的路径，不触及共用 default、tmp 目录。
func userMediaDeletionPath(root string, userID int64) (string, error) {
	if root == "" || userID <= 0 {
		return "", errdef.ErrAccountMediaPathInvalid
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", errdef.ErrAccountMediaPathInvalid.WithCause(err)
	}
	realPath, err := filepath.EvalSymlinks(abs)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", errdef.ErrAccountMediaPathInvalid.WithCause(err)
	}
	target := filepath.Join(realPath, strconv.FormatInt(userID, 10))
	if filepath.Dir(target) != realPath {
		return "", errdef.ErrAccountMediaPathInvalid
	}
	info, err := os.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", errdef.ErrAccountMediaPathInvalid.WithCause(err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errdef.ErrAccountMediaPathInvalid
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", errdef.ErrAccountMediaPathInvalid.WithCause(err)
	}
	if resolved != target {
		return "", errdef.ErrAccountMediaPathInvalid
	}
	return target, nil
}
