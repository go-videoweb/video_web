package biz

import (
	"context"
	"errors"
	"io"
	"maps"
	"reflect"
	"testing"
	"vw_user/internal/data/dal/model"
	"vw_user/internal/pkg/ecode/errdef"

	"github.com/go-kratos/kratos/v2/log"
)

// favoriteMetadataDeletionKey 标记用户侧清理事务，不允许跨服务调用携带此事务。
type favoriteMetadataDeletionKey struct{}

// favoriteMetadataDeletionMemory 区分已提交的视频侧状态和可回滚的用户侧收藏夹。
type favoriteMetadataDeletionMemory struct {
	FavoritesRepo                                     // 未使用的普通收藏夹方法。
	UserIdentityRepo                                  // 未使用的账号操作。
	VideoAccountDeletionRepo                          // 不调用的其他视频清理步骤。
	status                   int64                    // 待注销账号状态。
	lists                    map[int64]model.Favorite // 收藏夹元信息。
	fail                     string                   // 注入故障的阶段。
	videoCleaned             bool                     // 视频侧已独立提交的清理结果。
	videoCalls               int                      // 视频 RPC 调用次数。
	transactions             int                      // 用户侧本地事务次数。
	deleteCalls              int                      // 按用户统一删除收藏夹的调用次数。
}

// newFavoriteMetadataDeletionMemory 构造本人两个收藏夹及他人收藏夹。
func newFavoriteMetadataDeletionMemory() *favoriteMetadataDeletionMemory {
	return &favoriteMetadataDeletionMemory{status: UserStatusDeleting, lists: map[int64]model.Favorite{
		1: {FavoritesID: 1, UserID: 7}, 2: {FavoritesID: 2, UserID: 7}, 3: {FavoritesID: 3, UserID: 8},
	}}
}

// GetUserStatus 模拟注销状态及账号读取故障。
func (r *favoriteMetadataDeletionMemory) GetUserStatus(ctx context.Context, userID int64) (int64, error) {
	if r.fail == "status" {
		return 0, errdef.ErrUserNotFoundByID
	}
	if userID != 7 || ctx.Value(favoriteMetadataDeletionKey{}) != nil {
		return 0, errors.New("身份或状态检查顺序错误")
	}
	return r.status, nil
}

// CleanupUserFavorites 模拟视频服务独立提交，不与用户事务一起回滚。
func (r *favoriteMetadataDeletionMemory) CleanupUserFavorites(ctx context.Context, userID int64) error {
	r.videoCalls++
	if ctx.Value(favoriteMetadataDeletionKey{}) != nil || userID != 7 {
		return errors.New("RPC 位于用户事务内或身份错误")
	}
	if r.fail == "rpc" {
		return errors.New("rpc")
	}
	r.videoCleaned = true
	return nil
}

// WithTx 只回滚收藏夹元信息，保留视频服务已经提交的结果。
func (r *favoriteMetadataDeletionMemory) WithTx(ctx context.Context, fn func(context.Context) error) error {
	r.transactions++
	before := maps.Clone(r.lists)
	err := fn(context.WithValue(ctx, favoriteMetadataDeletionKey{}, r))
	if err == nil && r.fail == "commit" {
		err = errors.New("commit")
	}
	if err != nil {
		r.lists = before
	}
	return err
}

// DeleteUserFavorites 模拟一次删除本人全部收藏夹，并验证视频清理先成功且使用本地事务。
func (r *favoriteMetadataDeletionMemory) DeleteUserFavorites(ctx context.Context, userID int64) error {
	if ctx.Value(favoriteMetadataDeletionKey{}) != r || !r.videoCleaned {
		return errors.New("收藏夹删除过早或未使用事务")
	}
	r.deleteCalls++
	if r.fail == "delete" {
		return errors.New("delete")
	}
	for id, row := range r.lists {
		if row.UserID == userID {
			delete(r.lists, id)
		}
	}
	return nil
}

// favoriteDeletionUsecase 构造使用独立 RPC 与本地事务语义的收藏夹用例。
func favoriteDeletionUsecase(r *favoriteMetadataDeletionMemory) *FavoritesUsecase {
	return NewFavoritesUsecase(r, r, r, r, log.NewStdLogger(io.Discard))
}

// TestCleanupUserFavoriteData 验证先视频后元信息、他人隔离和重复执行。
func TestCleanupUserFavoriteData(t *testing.T) {
	r := newFavoriteMetadataDeletionMemory()
	u := favoriteDeletionUsecase(r)
	for i := 0; i < 2; i++ {
		if err := u.CleanupUserFavoriteData(context.Background(), 7); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.lists) != 1 || r.lists[3].UserID != 8 || r.videoCalls != 2 {
		t.Fatalf("清理范围错误: %+v", r)
	}
	if r.deleteCalls != 2 {
		t.Fatalf("每次清理未使用单次统一删除: %d", r.deleteCalls)
	}
}

// TestCleanupUserFavoriteDataPartialFailures 验证两侧失败边界及视频已成功后的完整重试。
func TestCleanupUserFavoriteDataPartialFailures(t *testing.T) {
	for _, stage := range []string{"status", "rpc", "delete", "commit"} {
		t.Run(stage, func(t *testing.T) {
			r := newFavoriteMetadataDeletionMemory()
			r.fail = stage
			before := maps.Clone(r.lists)
			if err := favoriteDeletionUsecase(r).CleanupUserFavoriteData(context.Background(), 7); err == nil {
				t.Fatal("故障未返回")
			}
			if !reflect.DeepEqual(before, r.lists) {
				t.Fatal("失败时收藏夹未回滚")
			}
			if (stage == "status" || stage == "rpc") && r.transactions != 0 {
				t.Fatal("上游失败后仍执行本地清理")
			}
			if stage != "status" && stage != "rpc" && !r.videoCleaned {
				t.Fatal("错误回滚了远程结果")
			}
			r.fail = ""
			if err := favoriteDeletionUsecase(r).CleanupUserFavoriteData(context.Background(), 7); err != nil || len(r.lists) != 1 {
				t.Fatalf("重试失败: %v", err)
			}
		})
	}
}

// TestCheckUserDeleting 验证只有注销中账号允许清理，非法身份及依赖故障均提前拒绝。
func TestCheckUserDeleting(t *testing.T) {
	fault := errors.New("database unavailable")
	for _, tc := range []struct {
		name    string // 场景名称。
		userID  int64  // 请求中的待清理账号。
		status  int64  // 模拟账号状态。
		failure error  // 模拟读取错误。
		want    error  // 预期业务错误。
	}{
		{"注销中", 7, UserStatusDeleting, nil, nil},
		{"正常", 7, UserStatusActive, nil, errdef.ErrAccountDeletionNotReady},
		{"未知状态", 7, 99, nil, errdef.ErrAccountDeletionNotReady},
		{"不存在", 7, 0, errdef.ErrUserNotFoundByID, errdef.ErrUserNotFoundByID},
		{"数据库失败", 7, 0, fault, fault},
		{"非法身份", 0, 0, nil, errdef.ErrInvalidUserID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &statusIdentityRepo{status: tc.status, err: tc.failure}
			if err := (&UserIdentityUsecase{identityRepo: r}).CheckUserDeleting(context.Background(), tc.userID); !errors.Is(err, tc.want) {
				t.Fatalf("错误: %v", err)
			}
			if tc.userID == 0 && r.reads != 0 {
				t.Fatal("非法身份访问了数据库")
			}
		})
	}
	r := newFavoriteMetadataDeletionMemory()
	r.status = UserStatusActive
	if err := favoriteDeletionUsecase(r).CleanupUserFavoriteData(context.Background(), 7); !errors.Is(err, errdef.ErrAccountDeletionNotReady) || r.videoCalls != 0 {
		t.Fatal("正常账号触发清理")
	}
	if err := (&FavoritesUsecase{}).CleanupUserFavoriteData(context.Background(), 0); !errors.Is(err, errdef.ErrInvalidUserID) {
		t.Fatal("未拒绝非法身份")
	}
}
