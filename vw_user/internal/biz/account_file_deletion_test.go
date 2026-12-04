package biz

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	api "vw_user/api/v1/userfile"
	"vw_user/internal/pkg/ecode/errdef"
)

// avatarCleanupProbeStream 在收到文件块时尝试清理，验证真实上传流程持有用户文件锁。
type avatarCleanupProbeStream struct {
	*avatarUploadStream              // 已有的内存上传流。
	files               *FileUsecase // 与上传共用资源目录的文件用例。
	cleanupErr          error        // 上传期间尝试清理的结果。
}

// Recv 在首帧元信息被处理后尝试清理，然后继续返回原有文件块。
func (s *avatarCleanupProbeStream) Recv() (*api.UpdateAvatarReq, error) {
	if s.at == 1 {
		s.cleanupErr = s.files.cleanupUserFiles(s.Context(), 7)
	}
	return s.avatarUploadStream.Recv()
}

// TestCleanupUserFilesScope 验证只删除目标目录，保留共享文件、其他用户及链接指向的内容。
func TestCleanupUserFilesScope(t *testing.T) {
	u, _, original := avatarFixture(t)
	for _, name := range []string{"7", "8", "tmp"} {
		dir := filepath.Join(u.resourceDir, name)
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "keep.txt"), original, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := u.cleanupUserFiles(context.Background(), 7); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(u.resourceDir, "7")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("本人目录未移除", err)
	}
	for _, path := range []string{"8/keep.txt", "tmp/keep.txt", "default/" + defaultAvatarName} {
		if _, err := os.Stat(filepath.Join(u.resourceDir, path)); err != nil {
			t.Fatal("误删其他内容", path, err)
		}
	}
	if err := u.cleanupUserFiles(context.Background(), 7); err != nil {
		t.Fatal("缺失目录不能重复清理", err)
	}
	if _, err := userFileDeletionPath(filepath.Join(u.resourceDir, "missing"), 7); err != nil {
		t.Fatal("缺失资源根目录未按已清理处理", err)
	}
	if err := os.Symlink(filepath.Join(u.resourceDir, "8"), filepath.Join(u.resourceDir, "7")); err != nil {
		t.Skipf("当前环境不允许创建符号链接: %v", err)
	}
	if err := u.cleanupUserFiles(context.Background(), 7); !errors.Is(err, errdef.ErrAccountFilesPathInvalid) {
		t.Fatal("未拒绝用户目录符号链接", err)
	}
	if _, err := os.Stat(filepath.Join(u.resourceDir, "8", "keep.txt")); err != nil {
		t.Fatal("链接目标被删除", err)
	}
}

// TestAccountCleanupFileFailureRetry 验证 SQL 已提交后目录异常仍保留用户，可修复目录并重试。
func TestAccountCleanupFileFailureRetry(t *testing.T) {
	files, _, _ := avatarFixture(t)
	target := filepath.Join(files.resourceDir, "7")
	if err := os.WriteFile(target, []byte("不是目录"), 0600); err != nil {
		t.Fatal(err)
	}
	r := &accountCleanupMemory{status: UserStatusDeleting, level: true, history: true}
	u := NewAccountDeletionUsecase(r, r, files)
	if err := u.CleanupUserAccountData(context.Background(), 7); !errors.Is(err, errdef.ErrAccountFilesPathInvalid) {
		t.Fatal(err)
	}
	if r.level || r.history || r.missing {
		t.Fatal("文件失败导致 SQL 恢复或用户被提前删除")
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := u.CleanupUserAccountData(context.Background(), 7); err != nil {
		t.Fatal(err)
	}
}

// TestAccountFilesBusyAndAvatarGuard 验证在途上传阻止目录清理，注销中上传拒绝后释放锁且不创建目录。
func TestAccountFilesBusyAndAvatarGuard(t *testing.T) {
	u, repo, _ := avatarFixture(t)
	lock := userFileLock(7)
	lock.RLock()
	err := u.cleanupUserFiles(context.Background(), 7)
	lock.RUnlock()
	if !errors.Is(err, errdef.ErrAccountFilesBusy) {
		t.Fatal(err)
	}
	repo.status = UserStatusDeleting
	stream := &avatarUploadStream{requests: avatarFrames(avatarPNG(t, 2))}
	if err := u.UpdateAvatar(stream); !errors.Is(err, errdef.ErrUserAccountUnavailable) {
		t.Fatal("注销中仍允许上传", err)
	}
	if repo.updates != 0 || stream.closed {
		t.Fatal("状态校验失败仍更新或返回成功")
	}
	if _, err := os.Stat(filepath.Join(u.resourceDir, "7")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("拒绝上传后仍创建了目录", err)
	}
	if err := u.cleanupUserFiles(context.Background(), 7); err != nil {
		t.Fatal("失败上传未释放文件锁", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := u.cleanupUserFiles(ctx, 7); !errors.Is(err, context.Canceled) {
		t.Fatal("忽略取消仍清理文件", err)
	}
}

// TestAvatarUploadHoldsDeletionLock 验证真实上传持锁直至文件和数据库更新结束，成功后可再次清理。
func TestAvatarUploadHoldsDeletionLock(t *testing.T) {
	u, _, _ := avatarFixture(t)
	s := &avatarCleanupProbeStream{
		avatarUploadStream: &avatarUploadStream{requests: avatarFrames(avatarPNG(t, 3))},
		files:              u,
	}
	if err := u.UpdateAvatar(s); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(s.cleanupErr, errdef.ErrAccountFilesBusy) {
		t.Fatal("上传期间未阻止目录删除", s.cleanupErr)
	}
	if err := u.cleanupUserFiles(context.Background(), 7); err != nil {
		t.Fatal("上传完成后未释放锁", err)
	}
}

// TestAvatarUploadStatusGuard 验证用例拒绝注销中、未知状态和状态读取错误，且失败后释放文件锁。
func TestAvatarUploadStatusGuard(t *testing.T) {
	failure := errors.New("状态查询失败")
	for _, tc := range []struct {
		name   string // 测试场景。
		status int64  // 身份仓储返回的账号状态。
		err    error  // 身份仓储返回的查询错误。
		want   error  // 上传应返回的错误。
	}{
		{name: "注销中", status: UserStatusDeleting, want: errdef.ErrUserAccountUnavailable},
		{name: "未知状态", status: 99, want: errdef.ErrUserAccountUnavailable},
		{name: "用户不存在", err: errdef.ErrUserNotFoundByID, want: errdef.ErrUserNotFoundByID},
		{name: "查询故障", err: failure, want: failure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u, repo, _ := avatarFixture(t)
			repo.status, repo.statusErr = tc.status, tc.err
			repo.getErr = errors.New("状态检查失败后不应继续读取头像")
			s := &avatarUploadStream{requests: avatarFrames(avatarPNG(t, 4))}
			if err := u.UpdateAvatar(s); !errors.Is(err, tc.want) {
				t.Fatalf("错误未正确返回: %v，预期 %v", err, tc.want)
			}
			if repo.updates != 0 || s.closed {
				t.Fatal("状态异常仍更新头像或返回成功")
			}
			if err := u.cleanupUserFiles(context.Background(), 7); err != nil {
				t.Fatal("状态检查失败后未释放锁", err)
			}
		})
	}
}
