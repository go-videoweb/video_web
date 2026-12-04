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

// interactionDeletionKey 标记清理事务，仓储方法必须使用事务回调收到的上下文。
type interactionDeletionKey struct{}

// interactionDeletionMemory 保存三类个人记录，使用独立快照验证失败回滚及他人数据隔离。
type interactionDeletionMemory struct {
	InteractRepo                                    // 不使用的普通互动操作，误调用会使测试失败。
	comments     map[[2]int64]model.UserCommentLike // 用户、评论组成的点赞关系。
	barrages     map[[2]int64]model.UserBarrageLike // 用户、弹幕组成的点赞关系。
	statuses     map[[2]int64]model.UserVideoStatus // 用户、视频组成的状态，包含软删除记录。
	fail         string                             // 注入故障的阶段。
	fault        error                              // 模拟数据库、RPC 或提交错误。
	steps        []string                           // 已执行的事务内清理操作。
	rpcCalls     int                                // 事务外注销状态检查次数。
	transactions int                                // 本地事务开启尝试次数。
	commits      int                                // 本地事务成功提交次数。
	rollbacks    int                                // 本地事务回滚次数。
}

// newInteractionDeletionMemory 构造本人多条关系、软删除状态及共享同一目标的他人记录。
func newInteractionDeletionMemory() *interactionDeletionMemory {
	return &interactionDeletionMemory{
		comments: map[[2]int64]model.UserCommentLike{
			{7, 21}: {UserID: 7, CommentID: 21, VideoID: 9},
			{7, 22}: {UserID: 7, CommentID: 22, VideoID: 10},
			{8, 21}: {UserID: 8, CommentID: 21, VideoID: 9},
		},
		barrages: map[[2]int64]model.UserBarrageLike{
			{7, 31}: {UserID: 7, BarrageID: 31, VideoID: 9},
			{7, 32}: {UserID: 7, BarrageID: 32, VideoID: 10},
			{8, 31}: {UserID: 8, BarrageID: 31, VideoID: 9},
		},
		statuses: map[[2]int64]model.UserVideoStatus{
			{7, 9}:  {UserID: 7, VideoID: 9, IsLike: 1, IsFavor: 1, IsShared: 1, ShellsCount: 2},
			{7, 10}: {UserID: 7, VideoID: 10, DeletedAt: gorm.DeletedAt{Time: time.Now(), Valid: true}},
			{8, 9}:  {UserID: 8, VideoID: 9, IsLike: 1, IsFavor: 1},
		},
		fault: errors.New("cleanup unavailable"),
	}
}

// step 确认清理目标和事务上下文，记录顺序并注入阶段故障。
func (r *interactionDeletionMemory) step(ctx context.Context, userID int64, name string) error {
	if userID != 7 || ctx.Value(interactionDeletionKey{}) != r {
		return errors.New("清理目标或事务上下文错误")
	}
	r.steps = append(r.steps, name)
	if r.fail == name {
		return r.fault
	}
	return ctx.Err()
}

// CheckUserDeleting 模拟事务外状态检查；校验失败或请求取消后不允许清理。
func (r *interactionDeletionMemory) CheckUserDeleting(ctx context.Context, userID int64) error {
	r.rpcCalls++
	if userID != 7 || ctx.Value(interactionDeletionKey{}) != nil {
		return errors.New("状态 RPC 身份或调用顺序错误")
	}
	if r.fail == "rpc" {
		return r.fault
	}
	return ctx.Err()
}

// WithTx 在任一删除或提交失败时恢复全部个人记录，不回滚事务外已经提交的账号状态。
func (r *interactionDeletionMemory) WithTx(ctx context.Context, fn func(context.Context) error) error {
	r.transactions++
	if r.fail == "begin" {
		return r.fault
	}
	comments, barrages, statuses := maps.Clone(r.comments), maps.Clone(r.barrages), maps.Clone(r.statuses)
	err := fn(context.WithValue(ctx, interactionDeletionKey{}, r))
	if err == nil && r.fail == "commit" {
		err = r.fault
	}
	if err != nil {
		r.comments, r.barrages, r.statuses = comments, barrages, statuses
		r.rollbacks++
		return err
	}
	r.commits++
	return nil
}

// DeleteUserCommentLikes 模拟统一硬删除本人全部评论点赞关系。
func (r *interactionDeletionMemory) DeleteUserCommentLikes(ctx context.Context, userID int64) error {
	if err := r.step(ctx, userID, "comments"); err != nil {
		return err
	}
	for key := range r.comments {
		if key[0] == userID {
			delete(r.comments, key)
		}
	}
	return nil
}

// DeleteUserBarrageLikes 模拟统一硬删除本人全部弹幕点赞关系。
func (r *interactionDeletionMemory) DeleteUserBarrageLikes(ctx context.Context, userID int64) error {
	if err := r.step(ctx, userID, "barrages"); err != nil {
		return err
	}
	for key := range r.barrages {
		if key[0] == userID {
			delete(r.barrages, key)
		}
	}
	return nil
}

// DeleteUserVideoStatuses 模拟硬删除本人所有状态，包含已经软删除的记录。
func (r *interactionDeletionMemory) DeleteUserVideoStatuses(ctx context.Context, userID int64) error {
	if err := r.step(ctx, userID, "statuses"); err != nil {
		return err
	}
	for key := range r.statuses {
		if key[0] == userID {
			delete(r.statuses, key)
		}
	}
	return nil
}

// TestCleanupUserInteractions 验证三类数据同事务清理、本人软删除状态消失及重复清理不影响他人。
func TestCleanupUserInteractions(t *testing.T) {
	r := newInteractionDeletionMemory()
	otherComment, otherBarrage, otherStatus := r.comments[[2]int64{8, 21}], r.barrages[[2]int64{8, 31}], r.statuses[[2]int64{8, 9}]
	u := &InteractUsecase{repo: r, tx: r}
	for i := 0; i < 2; i++ {
		if err := u.CleanupUserInteractions(context.Background(), 7); err != nil {
			t.Fatal(err)
		}
		if len(r.comments) != 1 || len(r.barrages) != 1 || len(r.statuses) != 1 {
			t.Fatal("本人记录未完整清理或删除了他人记录")
		}
		if r.comments[[2]int64{8, 21}] != otherComment || r.barrages[[2]int64{8, 31}] != otherBarrage || r.statuses[[2]int64{8, 9}] != otherStatus {
			t.Fatal("他人的互动记录发生变化")
		}
	}
	if r.rpcCalls != 2 || r.commits != 2 || r.rollbacks != 0 {
		t.Fatalf("事务或状态 RPC 次数错误: %+v", r)
	}
	if !reflect.DeepEqual(r.steps, []string{"comments", "barrages", "statuses", "comments", "barrages", "statuses"}) {
		t.Fatalf("清理顺序错误: %v", r.steps)
	}
}

// TestCleanupUserInteractionsFailures 验证状态拒绝、开启失败、任一删除失败和提交失败均可安全重试。
func TestCleanupUserInteractionsFailures(t *testing.T) {
	for _, stage := range []string{"rpc", "begin", "comments", "barrages", "statuses", "commit"} {
		t.Run(stage, func(t *testing.T) {
			r := newInteractionDeletionMemory()
			r.fail = stage
			comments, barrages, statuses := maps.Clone(r.comments), maps.Clone(r.barrages), maps.Clone(r.statuses)
			u := &InteractUsecase{repo: r, tx: r}
			if err := u.CleanupUserInteractions(context.Background(), 7); !errors.Is(err, r.fault) {
				t.Fatalf("故障未返回: %v", err)
			}
			if !reflect.DeepEqual(comments, r.comments) || !reflect.DeepEqual(barrages, r.barrages) || !reflect.DeepEqual(statuses, r.statuses) {
				t.Fatal("部分删除未回滚")
			}
			if r.commits != 0 {
				t.Fatal("失败事务被提交")
			}
			if (stage == "rpc" || stage == "begin") && len(r.steps) != 0 {
				t.Fatal("前置失败后仍调用了删除方法")
			}
			r.fail = ""
			if err := u.CleanupUserInteractions(context.Background(), 7); err != nil {
				t.Fatalf("完整重试失败: %v", err)
			}
			if len(r.comments) != 1 || len(r.barrages) != 1 || len(r.statuses) != 1 {
				t.Fatal("重试没有完成清理")
			}
		})
	}
}

// TestCleanupUserInteractionsGuards 验证非法身份和已取消请求不会开启清理事务。
func TestCleanupUserInteractionsGuards(t *testing.T) {
	for _, id := range []int64{0, -1} {
		if err := (&InteractUsecase{}).CleanupUserInteractions(context.Background(), id); !errors.Is(err, ErrInvalidInteractionIdentity) {
			t.Fatalf("非法身份未拒绝: %v", err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := newInteractionDeletionMemory()
	if err := (&InteractUsecase{repo: r, tx: r}).CleanupUserInteractions(ctx, 7); !errors.Is(err, context.Canceled) || r.transactions != 0 {
		t.Fatal("取消请求仍执行清理")
	}
}
