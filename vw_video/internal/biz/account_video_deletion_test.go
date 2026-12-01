package biz

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	videov1 "vw_video/api/v1/videoinfo"
	"vw_video/internal/data/dal/model"
	"vw_video/internal/pkg/ecode/errdef"
)

// videoDeletionKey 标记本地事务上下文。
type videoDeletionKey struct{}

// videoDeletionMemory 模拟各表清理和已提交结果，不接触真实数据库。
type videoDeletionMemory struct {
	InteractRepo                         // 本测试不调用普通互动。
	ids          []int64                 // 待删除视频 ID。
	removed      map[string]bool         // 本地事务中已经清理的表。
	comments     map[int64]model.Comment // 本人视频下的评论和应保留的其他视频评论。
	fail         string                  // 注入故障的阶段。
	fault        error                   // 原始依赖错误。
	txs          int                     // 事务调用次数。
}

// newVideoDeletionMemory 构造包含历史软删除视频的清理样例。
func newVideoDeletionMemory() *videoDeletionMemory {
	return &videoDeletionMemory{ids: []int64{9, 10}, removed: map[string]bool{}, fault: errors.New("cleanup failed"), comments: map[int64]model.Comment{
		91: {CommentID: 91, VideoID: 9, PublisherID: 7, ParentID: -1, RootID: -1},
		92: {CommentID: 92, VideoID: 9, PublisherID: 8, ParentID: 91, RootID: 91},
		93: {CommentID: 93, VideoID: 9, PublisherID: 7, ParentID: 92, RootID: 91},
		94: {CommentID: 94, VideoID: 10, PublisherID: 8},
		95: {CommentID: 95, VideoID: 11, PublisherID: 7, Content: "保留的他人视频评论"},
		96: {CommentID: 96, VideoID: 12, PublisherID: 8},
	}}
}

// CheckUserDeleting 确认状态检查在事务外进行。
func (r *videoDeletionMemory) CheckUserDeleting(ctx context.Context, id int64) error {
	if id != 7 || ctx.Value(videoDeletionKey{}) != nil {
		return errors.New("状态 RPC 参数错误")
	}
	if r.fail == "rpc" {
		return r.fault
	}
	return nil
}

// WithTx 对任一操作和提交失败回滚，保持媒体文件清理在提交之后。
func (r *videoDeletionMemory) WithTx(ctx context.Context, fn func(context.Context) error) error {
	r.txs++
	before := maps.Clone(r.removed)
	comments := maps.Clone(r.comments)
	ids := append([]int64{}, r.ids...)
	err := fn(context.WithValue(ctx, videoDeletionKey{}, r))
	if err == nil && r.fail == "commit" {
		err = r.fault
	}
	if err != nil {
		r.removed = before
		r.comments = comments
		r.ids = ids
	}
	return err
}

// GetOwnedVideoIDs 模拟查询本人全部视频，包含上传未完成及历史软删除数据。
func (r *videoDeletionMemory) GetOwnedVideoIDs(ctx context.Context, id int64) ([]int64, error) {
	if ctx.Value(videoDeletionKey{}) != r || id != 7 {
		return nil, errors.New("查询事务或身份错误")
	}
	if r.fail == "read" {
		return nil, r.fault
	}
	return r.ids, nil
}

// remove 验证全部删除共用事务及本次视频 ID 集合，并模拟故障。
func (r *videoDeletionMemory) remove(ctx context.Context, ids []int64, name string) error {
	if ctx.Value(videoDeletionKey{}) != r || !reflect.DeepEqual(ids, r.ids) {
		return errors.New("删除目标或事务错误")
	}
	if r.fail == name {
		return r.fault
	}
	r.removed[name] = true
	return nil
}

// DeleteVideoFavorites 模拟单表批量清理。
func (r *videoDeletionMemory) DeleteVideoFavorites(ctx context.Context, ids []int64) error {
	return r.remove(ctx, ids, "favorites")
}

// DeleteVideoStatuses 模拟单表批量清理。
func (r *videoDeletionMemory) DeleteVideoStatuses(ctx context.Context, ids []int64) error {
	return r.remove(ctx, ids, "states")
}

// DeleteVideoCommentLikes 模拟单表批量清理。
func (r *videoDeletionMemory) DeleteVideoCommentLikes(ctx context.Context, ids []int64) error {
	return r.remove(ctx, ids, "commentlikes")
}

// DeleteVideoComments 模拟批量删除本人视频下全部主评论及回复。
func (r *videoDeletionMemory) DeleteVideoComments(ctx context.Context, ids []int64) error {
	if err := r.remove(ctx, ids, "comments"); err != nil {
		return err
	}
	for id, row := range r.comments {
		for _, videoID := range ids {
			if row.VideoID == videoID {
				delete(r.comments, id)
				break
			}
		}
	}
	return nil
}

// DeleteVideoBarrageLikes 模拟单表批量清理。
func (r *videoDeletionMemory) DeleteVideoBarrageLikes(ctx context.Context, ids []int64) error {
	return r.remove(ctx, ids, "barragelikes")
}

// DeleteVideoBarrages 模拟单表批量清理。
func (r *videoDeletionMemory) DeleteVideoBarrages(ctx context.Context, ids []int64) error {
	return r.remove(ctx, ids, "barrages")
}

// DeleteVideoUploadStatuses 模拟单表批量清理。
func (r *videoDeletionMemory) DeleteVideoUploadStatuses(ctx context.Context, ids []int64) error {
	return r.remove(ctx, ids, "uploads")
}

// DeleteOwnedVideos 最后删除视频元信息，重复查询不再返回已经删除的 ID。
func (r *videoDeletionMemory) DeleteOwnedVideos(ctx context.Context, id int64, ids []int64) error {
	if id != 7 {
		return errors.New("删除身份错误")
	}
	if err := r.remove(ctx, ids, "videos"); err != nil {
		return err
	}
	r.ids = nil
	return nil
}

// TestCleanupUserVideos 验证媒体目录整体删除、共用和他人目录保留以及幂等重试。
func TestCleanupUserVideos(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"7/video/9/dash/a.m4s", "7/avatar.png", "8/keep", "default/avatar.jpg", "tmp/download"} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	r := newVideoDeletionMemory()
	u := &InteractUsecase{repo: r, tx: r, mediaRoot: root}
	if err := u.CleanupUserVideos(context.Background(), 7); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "7")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("本人目录未删除")
	}
	for _, name := range []string{"8/keep", "default/avatar.jpg", "tmp/download"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(name))); err != nil {
			t.Fatal("删除了他人或共用文件")
		}
	}
	if len(r.comments) != 2 || r.comments[95].Content != "保留的他人视频评论" || r.comments[96].PublisherID != 8 {
		t.Fatal("本人视频的评论未删除，或误删了其他视频下评论")
	}
	if len(r.removed) != 8 || r.ids != nil {
		t.Fatal("关联表未完整清理")
	}
	if err := u.CleanupUserVideos(context.Background(), 7); err != nil {
		t.Fatalf("重复清理失败: %v", err)
	}
}

// TestCleanupUserVideosFailures 验证各阶段失败都不删除文件，且事务回滚后能重试。
func TestCleanupUserVideosFailures(t *testing.T) {
	for _, stage := range []string{"rpc", "read", "favorites", "states", "commentlikes", "comments", "barragelikes", "barrages", "uploads", "videos", "commit"} {
		t.Run(stage, func(t *testing.T) {
			root := t.TempDir()
			target := filepath.Join(root, "7")
			if err := os.Mkdir(target, 0700); err != nil {
				t.Fatal(err)
			}
			r := newVideoDeletionMemory()
			r.fail = stage
			u := &InteractUsecase{repo: r, tx: r, mediaRoot: root}
			if err := u.CleanupUserVideos(context.Background(), 7); !errors.Is(err, r.fault) {
				t.Fatalf("错误丢失: %v", err)
			}
			if len(r.removed) != 0 || len(r.ids) != 2 || len(r.comments) != 6 {
				t.Fatal("失败后未回滚")
			}
			if _, err := os.Stat(target); err != nil {
				t.Fatal("提交前删除了文件")
			}
			r.fail = ""
			if err := u.CleanupUserVideos(context.Background(), 7); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestUserMediaDeletionGuards 验证活动任务阻止清理、目录归属校验以及错误身份。
func TestUserMediaDeletionGuards(t *testing.T) {
	r := newVideoDeletionMemory()
	u := &InteractUsecase{repo: r, tx: r, mediaRoot: t.TempDir()}
	lock := userMediaLock(7)
	lock.RLock()
	err := u.CleanupUserVideos(context.Background(), 7)
	lock.RUnlock()
	if !errors.Is(err, errdef.ErrAccountMediaBusy) || r.txs != 0 {
		t.Fatal("在途任务期间执行了清理")
	}
	if err := (&InteractUsecase{}).CleanupUserVideos(context.Background(), 0); !errors.Is(err, ErrInvalidInteractionIdentity) {
		t.Fatal("非法身份未拒绝")
	}
	if _, err := userMediaDeletionPath(u.mediaRoot, -1); !errors.Is(err, errdef.ErrAccountMediaPathInvalid) {
		t.Fatal("非法目录未拒绝")
	}
	if err := os.WriteFile(filepath.Join(u.mediaRoot, "7"), []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := u.CleanupUserVideos(context.Background(), 7); !errors.Is(err, errdef.ErrAccountMediaPathInvalid) || r.txs != 0 {
		t.Fatal("非目录目标通过了校验")
	}
}

// TestUserMediaSymlinkGuard 验证用户目录符号链接不能指向外部目录。
func TestUserMediaSymlinkGuard(t *testing.T) {
	root, external := t.TempDir(), t.TempDir()
	if err := os.Symlink(external, filepath.Join(root, "7")); err != nil {
		t.Skipf("当前环境无法创建符号链接: %v", err)
	}
	if _, err := userMediaDeletionPath(root, 7); !errors.Is(err, errdef.ErrAccountMediaPathInvalid) {
		t.Fatal("用户目录链接未拒绝")
	}
	if _, err := os.Stat(external); err != nil {
		t.Fatal("外部目录被删除")
	}
}

// inactiveMediaRepo 模拟注销中的上传账号，其他操作都不应执行。
type inactiveMediaRepo struct{ VideoInfoRepo }

// CheckUserActive 模拟用户服务拒绝注销账号重新上传。
func (*inactiveMediaRepo) CheckUserActive(context.Context, int64) error {
	return errdef.ErrVideoUploadForbidden
}

// TestMediaWriteRejectedForDeletingUser 验证状态拒绝释放共享锁，且元信息不能再创建。
func TestMediaWriteRejectedForDeletingUser(t *testing.T) {
	uc := &VideoInfoUsecase{repo: &inactiveMediaRepo{}}
	if _, err := uc.beginUserMediaWrite(context.Background(), 7); !errors.Is(err, errdef.ErrVideoUploadForbidden) {
		t.Fatal("注销用户仍可写媒体")
	}
	if _, err := uc.UploadVideoInfo(context.Background(), &videov1.VideoMetaInfo{PublisherId: 7, Title: "denied"}); !errors.Is(err, errdef.ErrVideoUploadForbidden) {
		t.Fatal("注销账号仍可创建投稿")
	}
	lock := userMediaLock(7)
	if !lock.TryLock() {
		t.Fatal("状态拒绝后泄漏了媒体锁")
	}
	lock.Unlock()
}

// TestCleanupUserVideosAfterDatabaseCommitted 验证上次数据库已提交但文件未删时仍可完整重试。
func TestCleanupUserVideosAfterDatabaseCommitted(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "7")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	r := newVideoDeletionMemory()
	r.ids = nil
	if err := (&InteractUsecase{repo: r, tx: r, mediaRoot: root}).CleanupUserVideos(context.Background(), 7); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("未清理已无视频元信息的用户目录")
	}
}
