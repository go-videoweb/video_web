package biz

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"testing"
	"time"
	"vw_video/internal/data/dal/model"

	"gorm.io/gorm"
)

// favoriteDeletionKey 标记本次清理事务，验证本地仓储不使用事务外的上下文。
type favoriteDeletionKey struct{}

// favoriteDeletionMemory 保存关系、视频和个人状态，用独立快照验证回滚及重复执行。
type favoriteDeletionMemory struct {
	InteractRepo                                    // 未使用的普通互动操作。
	rows         map[int64]model.FavoriteVideo      // 按关系 ID 保存的收藏。
	videos       map[int64]model.Video              // 有效视频的计数及热度，缺失项模拟已删除视频。
	states       map[[2]int64]model.UserVideoStatus // 用户与视频对应的个人状态。
	fail         string                             // 注入故障的阶段。
	rpcCalls     int                                // 事务外的注销状态检查次数。
	transactions int                                // 本地事务执行次数。
}

// newFavoriteDeletionMemory 包含有效、软删除、缺失视频及其他用户的关系。
func newFavoriteDeletionMemory() *favoriteDeletionMemory {
	return &favoriteDeletionMemory{
		rows: map[int64]model.FavoriteVideo{
			1: {ID: 1, UserID: 7, FavoritesID: 10, VideoID: 20},
			2: {ID: 2, UserID: 7, FavoritesID: 11, VideoID: 21, DeletedAt: gorm.DeletedAt{Time: time.Now(), Valid: true}},
			3: {ID: 3, UserID: 7, FavoritesID: 11, VideoID: 22},
			4: {ID: 4, UserID: 8, FavoritesID: 12, VideoID: 20},
			5: {ID: 5, UserID: 7, FavoritesID: 11, VideoID: 24},
		},
		videos: map[int64]model.Video{
			20: {CntFavorited: 2, Hot: 100},
			21: {CntFavorited: 3, Hot: 20},
			24: {CntFavorited: 4, Hot: 30, DeletedAt: gorm.DeletedAt{Time: time.Now(), Valid: true}},
		},
		states: map[[2]int64]model.UserVideoStatus{
			{7, 20}: {UserID: 7, VideoID: 20, IsFavor: 1, IsLike: 1, IsShared: 1, ShellsCount: 2},
			{7, 23}: {UserID: 7, VideoID: 23, IsFavor: 1, DeletedAt: gorm.DeletedAt{Time: time.Now(), Valid: true}},
			{8, 20}: {UserID: 8, VideoID: 20, IsFavor: 1},
		},
	}
}

// step 检查操作位于清理事务内，并注入指定阶段的故障。
func (r *favoriteDeletionMemory) step(ctx context.Context, name string) error {
	if ctx.Value(favoriteDeletionKey{}) != r {
		return errors.New("仓储未使用事务上下文")
	}
	if r.fail == name {
		return errors.New(name)
	}
	return ctx.Err()
}

// CheckUserDeleting 确认注销校验始终位于本地事务之外，模拟用户服务拒绝或故障。
func (r *favoriteDeletionMemory) CheckUserDeleting(ctx context.Context, userID int64) error {
	r.rpcCalls++
	if userID != 7 || ctx.Value(favoriteDeletionKey{}) != nil {
		return errors.New("注销 RPC 参数或调用顺序错误")
	}
	if r.fail == "rpc" {
		return errors.New("rpc")
	}
	return ctx.Err()
}

// WithTx 对清理数据一起回滚，模拟提交故障但不回滚已发生的外部 RPC。
func (r *favoriteDeletionMemory) WithTx(ctx context.Context, fn func(context.Context) error) error {
	r.transactions++
	rows, videos, states := maps.Clone(r.rows), maps.Clone(r.videos), maps.Clone(r.states)
	err := fn(context.WithValue(ctx, favoriteDeletionKey{}, r))
	if err == nil && r.fail == "commit" {
		err = errors.New("commit")
	}
	if err != nil {
		r.rows, r.videos, r.states = rows, videos, states
	}
	return err
}

// DeleteUserFavoriteRelations 一次清理本人全部关系，包含软删除记录，不读取或更新视频。
func (r *favoriteDeletionMemory) DeleteUserFavoriteRelations(ctx context.Context, userID int64) error {
	if err := r.step(ctx, "delete"); err != nil {
		return err
	}
	for id, row := range r.rows {
		if row.UserID == userID {
			delete(r.rows, id)
		}
	}
	return nil
}

// TestCleanupUserFavorites 验证全部收藏关系被清理，视频统计、全部个人状态及其他用户不变。
func TestCleanupUserFavorites(t *testing.T) {
	r := newFavoriteDeletionMemory()
	u := &InteractUsecase{repo: r, tx: r}
	before := maps.Clone(r.states)
	videos := maps.Clone(r.videos)
	if err := u.CleanupUserFavorites(context.Background(), 7); err != nil {
		t.Fatal(err)
	}
	if len(r.rows) != 1 || r.rows[4].UserID != 8 {
		t.Fatalf("清理范围错误: %+v", r.rows)
	}
	if !reflect.DeepEqual(videos, r.videos) {
		t.Fatal("注销清理修改了视频历史统计或版本")
	}
	if !reflect.DeepEqual(r.states, before) {
		t.Fatal("收藏清理修改了个人视频状态，应留待后续统一删除")
	}
	counts := maps.Clone(r.videos)
	if err := u.CleanupUserFavorites(context.Background(), 7); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(counts, r.videos) {
		t.Fatal("重复清理扣减了计数")
	}
}

// TestCleanupUserFavoritesFailures 验证中途及提交失败整体回滚，RPC 失败时不开启本地事务。
func TestCleanupUserFavoritesFailures(t *testing.T) {
	for _, stage := range []string{"rpc", "delete", "commit"} {
		t.Run(stage, func(t *testing.T) {
			r := newFavoriteDeletionMemory()
			r.fail = stage
			rows, videos, states := maps.Clone(r.rows), maps.Clone(r.videos), maps.Clone(r.states)
			err := (&InteractUsecase{repo: r, tx: r}).CleanupUserFavorites(context.Background(), 7)
			if err == nil {
				t.Fatal("故障未返回")
			}
			if !reflect.DeepEqual(rows, r.rows) || !reflect.DeepEqual(videos, r.videos) || !reflect.DeepEqual(states, r.states) {
				t.Fatalf("未整体回滚: %v", err)
			}
			if stage == "rpc" && r.transactions != 0 {
				t.Fatal("RPC 失败后开启了事务")
			}
			if stage != "rpc" && r.transactions != 1 {
				t.Fatal("事务次数错误")
			}
		})
	}
}

// TestCleanupUserFavoritesLargeAndInvalid 验证大量关系一次清理、统计不变及非法身份提前拒绝。
func TestCleanupUserFavoritesLargeAndInvalid(t *testing.T) {
	r := newFavoriteDeletionMemory()
	r.rows = make(map[int64]model.FavoriteVideo)
	for id := int64(1); id <= 405; id++ {
		r.rows[id] = model.FavoriteVideo{ID: id, UserID: 7, VideoID: id + 100}
	}
	videos := maps.Clone(r.videos)
	if err := (&InteractUsecase{repo: r, tx: r}).CleanupUserFavorites(context.Background(), 7); err != nil {
		t.Fatal(err)
	}
	if len(r.rows) != 0 || r.transactions != 1 || r.rpcCalls != 1 {
		t.Fatal("未完整清理本人收藏关系")
	}
	if !reflect.DeepEqual(videos, r.videos) {
		t.Fatal("清理关系修改了视频统计")
	}
	if err := (&InteractUsecase{}).CleanupUserFavorites(context.Background(), 0); !errors.Is(err, ErrInvalidInteractionIdentity) {
		t.Fatal("非法身份未拒绝")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r = newFavoriteDeletionMemory()
	if err := (&InteractUsecase{repo: r, tx: r}).CleanupUserFavorites(ctx, 7); !errors.Is(err, context.Canceled) || r.transactions != 0 {
		t.Fatal("已取消请求仍执行了清理")
	}
}
