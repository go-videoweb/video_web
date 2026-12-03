package biz

import (
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	idv1 "vw_user/api/v1/identity"
	"vw_user/internal/data/dal/model"
	"vw_user/internal/pkg/ecode/errdef"

	kerr "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
)

// deletionWorkflowTxKey 标识真实用例传给内存仓储的事务上下文。
type deletionWorkflowTxKey struct{}

// deletionWorkflowMemory 在仓储边界模拟独立提交，用真实用例执行全部清理步骤。
type deletionWorkflowMemory struct {
	UserIdentityRepo                // 不调用的身份仓储方法。
	FollowRepo                      // 不调用的普通关注操作。
	FavoritesRepo                   // 不调用的普通收藏夹操作。
	resourceDir      string         // 仅供本测试使用的资源根目录。
	status           int64          // 当前账号状态。
	missing          bool           // 用户是否已硬删除。
	effects          map[string]int // 各阶段已提交的业务效果次数。
	calls            []string       // 实际调用顺序。
	fail             string         // 注入故障的阶段。
	prepareErr       error          // 前置校验故障。
	sendErr          error          // 消息发送故障。
	markErr          error          // 写入状态 2 的故障。
	markMissing      bool           // 模拟另一轮已完成用户删除。
	messages         [][2]int64     // 已确认接收的用户 ID 与重试轮次。
}

// workflowFixture 按生产构造函数组装真实用例；仓储在内存中，文件仅位于测试临时目录。
func workflowFixture(t *testing.T) (*AccountDeletionWorkflow, *deletionWorkflowMemory) {
	t.Helper()
	r := &deletionWorkflowMemory{effects: make(map[string]int), resourceDir: t.TempDir()}
	if err := os.Mkdir(filepath.Join(r.resourceDir, "7"), 0755); err != nil {
		t.Fatal(err)
	}
	logger := log.NewStdLogger(io.Discard)
	identity := NewUserIdentityUsecase(r, nil, nil, logger)
	follows := NewFollowUseCase(r, nil, r, logger)
	favorites := NewFavoritesUsecase(r, r, r, r, logger)
	files := NewFileUsecase(logger, nil, r)
	files.resourceDir = r.resourceDir
	account := NewAccountDeletionUsecase(r, r, files)
	u := NewAccountDeletionWorkflow(r, identity, follows, favorites, r, account, r, logger)
	return u, r
}

// GetUserForDeletion 提供当前用户快照，由真实身份用例确认密码及决定是否提交注销状态。
func (r *deletionWorkflowMemory) GetUserForDeletion(ctx context.Context, userID int64) (*model.User, error) {
	r.calls = append(r.calls, "prepare")
	if r.missing {
		return nil, errdef.ErrUserNotFoundByID
	}
	return &model.User{UserID: userID, Password: "stored-hash", Status: r.status}, nil
}

// CheckPassword 只验证测试密码或注入密码错误，不在测试中生成真实密码哈希。
func (r *deletionWorkflowMemory) CheckPassword(ctx context.Context, password, hashedPassword string) error {
	if r.prepareErr != nil && !errors.Is(r.prepareErr, errdef.ErrAccountDeletionSessionInvalidationFailed) {
		return r.prepareErr
	}
	if password != "password" || hashedPassword != "stored-hash" {
		return errdef.ErrUserPasswordError
	}
	return nil
}

// MarkUserDeleting 模拟前置状态独立提交，不参与后续清理事务的回滚。
func (r *deletionWorkflowMemory) MarkUserDeleting(ctx context.Context, userID, version int64) error {
	r.status = UserStatusDeleting
	return nil
}

// WithTx 仅回滚本次事务中的仓储效果，保留前置状态和已独立完成的视频 RPC 效果。
func (r *deletionWorkflowMemory) WithTx(ctx context.Context, fn func(context.Context) error) error {
	before := maps.Clone(r.effects)
	err := fn(context.WithValue(ctx, deletionWorkflowTxKey{}, r))
	if err != nil {
		r.effects = before
	}
	return err
}

// GetUserStatus 模拟正常读取、用户缺失、查询失败或请求已取消。
func (r *deletionWorkflowMemory) GetUserStatus(ctx context.Context, userID int64) (int64, error) {
	r.calls = append(r.calls, "status")
	if r.missing {
		return 0, errdef.ErrUserNotFoundByID
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if r.fail == "status" {
		return 0, errors.New("status failed")
	}
	return r.status, nil
}

// clean 校验身份并模拟一个幂等阶段，保留前面阶段已独立提交的结果。
func (r *deletionWorkflowMemory) clean(ctx context.Context, userID int64, stage string) error {
	r.calls = append(r.calls, stage)
	if userID != 7 {
		return errors.New("清理身份错误")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.fail == stage {
		return errors.New(stage + " failed")
	}
	if r.effects[stage] == 0 {
		r.effects[stage]++
	}
	return nil
}

// DeleteCachedAccessToken 验证会话键格式并模拟重复清理。
func (r *deletionWorkflowMemory) DeleteCachedAccessToken(ctx context.Context, userID string) error {
	if userID != "7" {
		return errors.New("错误的会话键")
	}
	if errors.Is(r.prepareErr, errdef.ErrAccountDeletionSessionInvalidationFailed) {
		return r.prepareErr
	}
	return r.clean(ctx, 7, "session")
}

// LockUserForFollowDeletion 读取当前状态，普通关注操作及复杂关系样例由关注模块单独覆盖。
func (r *deletionWorkflowMemory) LockUserForFollowDeletion(ctx context.Context, userID int64) (*model.User, error) {
	return &model.User{UserID: userID, Status: r.status}, nil
}

// GetFollowRelationsForDeletion 使用已无关注关系的最小样例，重复清理同样返回空结果。
func (r *deletionWorkflowMemory) GetFollowRelationsForDeletion(ctx context.Context, userID int64, size int) ([]*model.UserFollow, error) {
	return nil, nil
}

// GetFollowLists 返回空列表，不为已清理的数据重新创建默认列表。
func (r *deletionWorkflowMemory) GetFollowLists(ctx context.Context, userID int64) ([]*model.FollowList, error) {
	return nil, nil
}

// DeleteUserFanRows 在真实关注用例的事务内执行最后的粉丝清理。
func (r *deletionWorkflowMemory) DeleteUserFanRows(ctx context.Context, userID int64) error {
	if ctx.Value(deletionWorkflowTxKey{}) != r {
		return errors.New("关注清理未使用事务")
	}
	return r.clean(ctx, userID, "follows")
}

// CleanupUserFavorites 模拟真实收藏用例请求视频服务清理关系，独立于用户侧事务提交。
func (r *deletionWorkflowMemory) CleanupUserFavorites(ctx context.Context, userID int64) error {
	return r.clean(ctx, userID, "favorite-relations")
}

// DeleteUserFavorites 只有视频关系已清理且处于本地事务中，才允许删除收藏夹元信息。
func (r *deletionWorkflowMemory) DeleteUserFavorites(ctx context.Context, userID int64) error {
	if ctx.Value(deletionWorkflowTxKey{}) != r || r.effects["favorite-relations"] != 1 {
		return errors.New("收藏夹删除缺少事务或早于视频关系清理")
	}
	return r.clean(ctx, userID, "favorites")
}

// CleanupUserInteractions 模拟视频侧个人互动清理。
func (r *deletionWorkflowMemory) CleanupUserInteractions(ctx context.Context, userID int64) error {
	return r.clean(ctx, userID, "interactions")
}

// CleanupUserVideos 模拟本人视频及文件清理。
func (r *deletionWorkflowMemory) CleanupUserVideos(ctx context.Context, userID int64) error {
	return r.clean(ctx, userID, "videos")
}

// DeleteUserLevel 在真实个人数据清理用例的事务内删除等级记录。
func (r *deletionWorkflowMemory) DeleteUserLevel(ctx context.Context, userID int64) error {
	if ctx.Value(deletionWorkflowTxKey{}) != r {
		return errors.New("个人数据清理未使用事务")
	}
	return r.clean(ctx, userID, "account")
}

// DeleteUserSearchHistory 与等级记录共用同一本地事务。
func (r *deletionWorkflowMemory) DeleteUserSearchHistory(ctx context.Context, userID int64) error {
	if ctx.Value(deletionWorkflowTxKey{}) != r {
		return errors.New("搜索历史清理未使用事务")
	}
	return r.clean(ctx, userID, "history")
}

// DeleteLoginRewardCache 模拟最终删除前的经验缓存清理。
func (r *deletionWorkflowMemory) DeleteLoginRewardCache(ctx context.Context, userID int64) error {
	return r.clean(ctx, userID, "reward-cache")
}

// DeleteDeletingUser 要求真实清理用例已经完成关联数据及临时用户目录删除，防止提前释放邮箱。
func (r *deletionWorkflowMemory) DeleteDeletingUser(ctx context.Context, userID int64) (bool, error) {
	for _, stage := range []string{"session", "follows", "favorites", "interactions", "videos", "account", "history", "reward-cache"} {
		if r.effects[stage] != 1 {
			return false, errors.New("提前删除用户: " + stage)
		}
	}
	if _, err := os.Stat(filepath.Join(r.resourceDir, "7")); !errors.Is(err, os.ErrNotExist) {
		return false, errors.New("用户目录尚未删除")
	}
	if err := r.clean(ctx, userID, "final"); err != nil {
		return false, err
	}
	r.missing = true
	return true, nil
}

// workflowCleanupCalls 提取影响清理顺序的仓储调用，忽略各用例内部重复的状态和缓存校验。
func workflowCleanupCalls(calls []string) []string {
	var stages []string
	for _, call := range calls {
		switch call {
		case "follows", "favorite-relations", "favorites", "interactions", "videos", "account", "history", "final":
			stages = append(stages, call)
		}
	}
	return stages
}

// SendAccountDeletionRetry 仅在有效且有超时的 ctx 下确认接收任务，失败不记录为已发送。
func (r *deletionWorkflowMemory) SendAccountDeletionRetry(ctx context.Context, task *idv1.RetryAccountDeletionReq) error {
	r.calls = append(r.calls, "send")
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, ok := ctx.Deadline(); !ok {
		return errors.New("发送任务缺少超时")
	}
	if r.sendErr != nil {
		return r.sendErr
	}
	r.messages = append(r.messages, [2]int64{task.UserId, int64(task.RetryCount)})
	return nil
}

// MarkAccountDeletionFailed 模拟只允许状态 1 到 2 的条件更新。
func (r *deletionWorkflowMemory) MarkAccountDeletionFailed(ctx context.Context, userID int64) (bool, error) {
	r.calls = append(r.calls, "mark-failed")
	if r.markErr != nil {
		return false, r.markErr
	}
	if r.markMissing {
		r.missing = true
		return false, nil
	}
	if r.status != UserStatusDeleting {
		return false, nil
	}
	r.status = UserStatusDeletionFailed
	return true, nil
}

// TestAccountDeletionWorkflowRetry 验证每个阶段失败均停止后续操作，重试从头执行且最终删除始终在最后。
func TestAccountDeletionWorkflowRetry(t *testing.T) {
	order := []string{"session", "follows", "favorites", "interactions", "videos", "account", "final"}
	for i, stage := range order {
		t.Run(stage, func(t *testing.T) {
			u, r := workflowFixture(t)
			r.fail = stage
			err := u.DeleteAccount(context.Background(), 7, "password")
			if !errors.Is(err, errdef.ErrAccountDeletionRetryScheduled) || r.missing || r.status != UserStatusDeleting {
				t.Fatal("中间失败仍报告已完成", err)
			}
			for _, later := range order[i:] {
				if r.effects[later] != 0 {
					t.Fatal("失败后仍执行后续清理", later, r.effects)
				}
			}
			if !reflect.DeepEqual(r.messages, [][2]int64{{7, 1}}) {
				t.Fatal("发送身份或轮次错误", r.messages)
			}
			r.fail, r.calls = "", nil
			if err := u.RetryAccountDeletion(context.Background(), 7, 1); err != nil || !r.missing {
				t.Fatal("重试未完成清理", err)
			}
			want := []string{"follows", "favorite-relations", "favorites", "interactions", "videos", "account", "history", "final"}
			if !reflect.DeepEqual(workflowCleanupCalls(r.calls), want) {
				t.Fatal("没有从头重放清理", r.calls)
			}
			for step, count := range r.effects {
				if count != 1 {
					t.Fatal("重复执行产生额外副作用", step, count)
				}
			}
			r.calls = nil
			if err := u.RetryAccountDeletion(context.Background(), 7, 1); err != nil || !reflect.DeepEqual(r.calls, []string{"status"}) {
				t.Fatal("完成后重复消息不幂等", err, r.calls)
			}
			if err := u.DeleteAccount(context.Background(), 7, "password"); err != nil {
				t.Fatal("完成后重复首次请求不幂等", err)
			}
		})
	}
}

// TestAccountDeletionRetryBudget 验证首次失败后最多发出五轮任务，第五轮失败进入状态 2 并停止。
func TestAccountDeletionRetryBudget(t *testing.T) {
	u, r := workflowFixture(t)
	r.fail = "videos"
	if err := u.DeleteAccount(context.Background(), 7, "password"); !errors.Is(err, errdef.ErrAccountDeletionRetryScheduled) {
		t.Fatal(err)
	}
	for count := uint32(1); count < MaxAccountDeletionRetries; count++ {
		if err := u.RetryAccountDeletion(context.Background(), 7, count); !errors.Is(err, errdef.ErrAccountDeletionRetryScheduled) {
			t.Fatal(err)
		}
	}
	if err := u.RetryAccountDeletion(context.Background(), 7, MaxAccountDeletionRetries); !errors.Is(err, errdef.ErrAccountDeletionFailed) {
		t.Fatal(err)
	}
	if r.status != UserStatusDeletionFailed || len(r.messages) != 5 || r.missing {
		t.Fatal("重试上限或失败状态不正确", r.messages, r.status)
	}
	for i, task := range r.messages {
		if task != [2]int64{7, int64(i + 1)} {
			t.Fatal("轮次没有逐轮前进", r.messages)
		}
	}
	r.fail, r.calls = "", nil
	if err := u.RetryAccountDeletion(context.Background(), 7, 1); !errors.Is(err, errdef.ErrAccountDeletionFailed) {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r.calls, []string{"status"}) {
		t.Fatal("失败账号继续自动清理", r.calls)
	}
}

// TestAccountDeletionFailureHandling 验证发送失败、终态写入失败和另一轮已经完成删除的处理。
func TestAccountDeletionFailureHandling(t *testing.T) {
	u, r := workflowFixture(t)
	r.status, r.fail, r.sendErr = UserStatusDeleting, "videos", errdef.ErrAccountDeletionRetryNotConfigured
	err := u.RetryAccountDeletion(context.Background(), 7, 1)
	if !errors.Is(err, errdef.ErrAccountDeletionRetryPublishFailed) || kerr.FromError(err).Metadata["retry_scheduled"] != "false" {
		t.Fatal("发送失败仍报告已调度", err)
	}
	if r.status != UserStatusDeleting || len(r.messages) != 0 {
		t.Fatal("发送失败改变账号状态或伪造任务")
	}
	r.markErr = errors.New("数据库不可用")
	if err := u.RetryAccountDeletion(context.Background(), 7, 5); !errors.Is(err, errdef.ErrAccountDeletionFailureStateWriteFailed) {
		t.Fatal(err)
	}
	if r.status != UserStatusDeleting {
		t.Fatal("终态未写入却报告状态 2")
	}
	r.markErr, r.markMissing = nil, true
	if err := u.RetryAccountDeletion(context.Background(), 7, 5); err != nil {
		t.Fatal("另一轮已经删除用户仍返回失败", err)
	}
}

// TestAccountDeletionWorkflowGuards 验证密码失败不调度、会话清理失败可续办及状态、参数、取消处理。
func TestAccountDeletionWorkflowGuards(t *testing.T) {
	u, r := workflowFixture(t)
	r.prepareErr = errdef.ErrUserPasswordError
	if err := u.DeleteAccount(context.Background(), 7, "wrong"); !errors.Is(err, r.prepareErr) || len(r.messages) != 0 {
		t.Fatal("密码未确认就启动清理", err)
	}
	r.prepareErr = errdef.ErrAccountDeletionSessionInvalidationFailed
	if err := u.DeleteAccount(context.Background(), 7, "password"); !errors.Is(err, errdef.ErrAccountDeletionRetryScheduled) || len(r.messages) != 1 {
		t.Fatal("已提交状态的会话故障没有安排续办", err)
	}
	for _, count := range []uint32{0, 6} {
		if err := u.RetryAccountDeletion(context.Background(), 7, count); !errors.Is(err, errdef.ErrInvalidAccountDeletionRetry) {
			t.Fatal("无效轮次未拒绝", err)
		}
	}
	if err := u.RetryAccountDeletion(context.Background(), 0, 1); !errors.Is(err, errdef.ErrInvalidUserID) {
		t.Fatal(err)
	}
	r.status, r.calls = UserStatusActive, nil
	if err := u.RetryAccountDeletion(context.Background(), 7, 1); !errors.Is(err, errdef.ErrAccountDeletionNotReady) {
		t.Fatal("正常账号被直接续办", err)
	}
	if !reflect.DeepEqual(r.calls, []string{"status"}) {
		t.Fatal("正常账号触发清理或消息", r.calls)
	}
	r.status = UserStatusDeleting
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := u.RetryAccountDeletion(ctx, 7, 1); !errors.Is(err, errdef.ErrAccountDeletionRetryScheduled) {
		t.Fatal("原请求取消阻止了消息发送", err)
	}
}

// TestAccountDeletionSuccess 验证首次成功和最后一轮成功不会发送任务或误写失败状态。
func TestAccountDeletionSuccess(t *testing.T) {
	for _, count := range []uint32{0, 5} {
		u, r := workflowFixture(t)
		r.status = UserStatusDeleting
		var err error
		if count == 0 {
			err = u.DeleteAccount(context.Background(), 7, "password")
		} else {
			err = u.RetryAccountDeletion(context.Background(), 7, count)
		}
		if err != nil || !r.missing || len(r.messages) != 0 {
			t.Fatal("成功仍被视作待重试", err)
		}
	}
}

// TestAccountDeletionFailureMarkIdempotency 验证重复标记状态 2 幂等，且不会覆盖正常账号。
func TestAccountDeletionFailureMarkIdempotency(t *testing.T) {
	u, r := workflowFixture(t)
	r.status = UserStatusDeletionFailed
	if err := u.markDeletionFailed(context.Background(), 7, errors.New("cleanup failed")); !errors.Is(err, errdef.ErrAccountDeletionFailed) {
		t.Fatal("重复标记失败状态不幂等", err)
	}
	r.status = UserStatusActive
	if err := u.markDeletionFailed(context.Background(), 7, errors.New("cleanup failed")); !errors.Is(err, errdef.ErrAccountDeletionFailureStateWriteFailed) {
		t.Fatal("正常账号被标记为注销失败", err)
	}
	if r.status != UserStatusActive {
		t.Fatal("终态写入覆盖了正常账号")
	}
}
