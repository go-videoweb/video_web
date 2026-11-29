package biz

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"sort"
	"testing"
	"time"
	"vw_user/internal/data/dal/model"
	"vw_user/internal/pkg/ecode/errdef"

	"gorm.io/gorm"
)

// followDeletionKey 标识清理用例收到的事务上下文。
type followDeletionKey struct{}

// followDeletionMemory 保存实际关系和计数，用独立快照验证失败回滚与重复清理。
type followDeletionMemory struct {
	FollowRepo                               // 未使用的普通关注操作。
	users      map[int64]model.User          // 有效用户及关注数量。
	follows    map[[2]int64]model.UserFollow // 发起者、目标组成的关注关系。
	fans       map[[2]int64]model.UserFan    // 被关注者、关注者组成的反向记录。
	lists      map[int64]model.FollowList    // 默认及普通列表。
	fail       string                        // 注入故障的阶段。
	batches    []int                         // 每次读取到的关注记录数量。
	commits    int                           // 已提交的清理事务数量。
	rollbacks  int                           // 已回滚的清理事务数量。
}

// newFollowDeletionMemory 构造双向、软删除、孤立及无关关系，验证只清理目标账号的数据。
func newFollowDeletionMemory() *followDeletionMemory {
	r := &followDeletionMemory{
		users: map[int64]model.User{
			7:  {UserID: 7, Status: UserStatusDeleting, CntFollows: 2},
			10: {UserID: 10, CntFollows: 3},
			11: {UserID: 11, CntFollows: 1},
			12: {UserID: 12, CntFollows: 1},
		},
		follows: make(map[[2]int64]model.UserFollow),
		fans:    make(map[[2]int64]model.UserFan),
		lists: map[int64]model.FollowList{
			1: {ListID: 1, UserID: 7, IsDefault: true},
			2: {ListID: 2, UserID: 7},
			3: {ListID: 3, UserID: 10, IsDefault: true},
		},
	}
	for _, pair := range [][2]int64{{10, 7}, {11, 7}, {12, 7}, {13, 7}, {7, 20}, {7, 21}, {7, 22}, {10, 50}, {10, 60}, {12, 60}} {
		deleted := gorm.DeletedAt{Time: time.Now(), Valid: pair == [2]int64{12, 7} || pair == [2]int64{7, 22}}
		r.follows[pair] = model.UserFollow{UserID: pair[0], FollowUserID: pair[1], DeletedAt: deleted}
		r.fans[[2]int64{pair[1], pair[0]}] = model.UserFan{UserID: pair[1], FollowerID: pair[0], DeletedAt: deleted}
	}
	// 旧数据缺少反向粉丝记录仍应能解除有效关注。
	delete(r.fans, [2]int64{7, 11})
	// 粉丝表可能存在缺少关注关系的残留，由最终的整户粉丝清理移除。
	r.fans[[2]int64{7, 99}] = model.UserFan{UserID: 7, FollowerID: 99}
	return r
}

// WithTx 在业务或提交故障时恢复所有关系和计数，不回滚前置用例已提交的注销状态。
func (r *followDeletionMemory) WithTx(ctx context.Context, fn func(context.Context) error) error {
	users, follows, fans, lists := maps.Clone(r.users), maps.Clone(r.follows), maps.Clone(r.fans), maps.Clone(r.lists)
	err := fn(context.WithValue(ctx, followDeletionKey{}, r))
	if err == nil && r.fail == "commit" {
		err = errors.New("commit")
	}
	if err != nil {
		r.users, r.follows, r.fans, r.lists = users, follows, fans, lists
		r.rollbacks++
		return err
	}
	r.commits++
	return nil
}

// stage 检查仓储操作均使用回调 ctx，并为指定阶段注入错误。
func (r *followDeletionMemory) stage(ctx context.Context, name string) error {
	if ctx.Value(followDeletionKey{}) != r {
		return errors.New("未使用事务回调上下文")
	}
	if r.fail == name {
		return errors.New(name)
	}
	return ctx.Err()
}

// LockUserForFollowDeletion 返回待清理账号的独立快照。
func (r *followDeletionMemory) LockUserForFollowDeletion(ctx context.Context, id int64) (*model.User, error) {
	if err := r.stage(ctx, "lock"); err != nil {
		return nil, err
	}
	row, ok := r.users[id]
	if !ok {
		return nil, errdef.ErrUserNotFoundByID
	}
	return &row, nil
}

// GetFollowRelationsForDeletion 每批读取剩余双向记录，包含软删除记录，由用例判断是否需要扣减计数。
func (r *followDeletionMemory) GetFollowRelationsForDeletion(ctx context.Context, id int64, size int) ([]*model.UserFollow, error) {
	if err := r.stage(ctx, "read followers"); err != nil {
		return nil, err
	}
	rows := make([]*model.UserFollow, 0)
	for key, row := range r.follows {
		if key[0] == id || key[1] == id {
			rows = append(rows, &row)
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].UserID == rows[j].UserID {
			return rows[i].FollowUserID < rows[j].FollowUserID
		}
		return rows[i].UserID < rows[j].UserID
	})
	if len(rows) > size {
		rows = rows[:size]
	}
	r.batches = append(r.batches, len(rows))
	return rows, nil
}

// GetExistingFollowOwners 排除缺失用户，孤立关系仍会在后续步骤被删除。
func (r *followDeletionMemory) GetExistingFollowOwners(ctx context.Context, ids []int64) ([]int64, error) {
	if err := r.stage(ctx, "read owners"); err != nil {
		return nil, err
	}
	result := make([]int64, 0)
	for _, id := range ids {
		if _, ok := r.users[id]; ok {
			result = append(result, id)
		}
	}
	return result, nil
}

// DecreaseFollowingCounts 模拟原子扣减并检查计数下溢。
func (r *followDeletionMemory) DecreaseFollowingCounts(ctx context.Context, ids []int64) error {
	if err := r.stage(ctx, "count"); err != nil {
		return err
	}
	for _, id := range ids {
		row := r.users[id]
		if row.CntFollows < 1 {
			return errdef.ErrFollowWriteConflict
		}
		row.CntFollows--
		row.Version.Int64++
		r.users[id] = row
	}
	return nil
}

// DeleteFollowPairs 按本批明确的关系主键统一删除关注及粉丝镜像，不扩大到其他目标。
func (r *followDeletionMemory) DeleteFollowPairs(ctx context.Context, rows []*model.UserFollow) error {
	if err := r.stage(ctx, "delete pairs"); err != nil {
		return err
	}
	for _, row := range rows {
		key := [2]int64{row.UserID, row.FollowUserID}
		if _, ok := r.follows[key]; !ok {
			return errdef.ErrFollowWriteConflict
		}
		delete(r.follows, key)
	}
	if r.fail == "delete fans" {
		return errors.New("delete fans")
	}
	for _, row := range rows {
		delete(r.fans, [2]int64{row.FollowUserID, row.UserID})
	}
	return nil
}

// DeleteUserFanRows 清理目标账号的双向粉丝记录。
func (r *followDeletionMemory) DeleteUserFanRows(ctx context.Context, id int64) error {
	if err := r.stage(ctx, "purge fans"); err != nil {
		return err
	}
	for key := range r.fans {
		if key[0] == id || key[1] == id {
			delete(r.fans, key)
		}
	}
	return nil
}

// GetFollowLists 返回本人全部列表，验证清理用例复用普通仓储读取而不要求必须存在默认列表。
func (r *followDeletionMemory) GetFollowLists(ctx context.Context, id int64) ([]*model.FollowList, error) {
	if err := r.stage(ctx, "read lists"); err != nil {
		return nil, err
	}
	rows := make([]*model.FollowList, 0)
	for _, row := range r.lists {
		if row.UserID == id {
			rows = append(rows, &row)
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ListID < rows[j].ListID })
	return rows, nil
}

// DeleteFollowLists 按用户与列表 ID 删除，默认列表保护由普通删除用例负责。
func (r *followDeletionMemory) DeleteFollowLists(ctx context.Context, id int64, ids []int64) error {
	if err := r.stage(ctx, "lists"); err != nil {
		return err
	}
	for _, listID := range ids {
		row, ok := r.lists[listID]
		if !ok || row.UserID != id {
			return errdef.ErrFollowWriteConflict
		}
		delete(r.lists, listID)
	}
	return nil
}

// ChangeFollowCount 复用按增量调整关注数的约定，校验清理用例传入正确的负值。
func (r *followDeletionMemory) UpdateFollowCount(ctx context.Context, id, delta int64) error {
	if err := r.stage(ctx, "reset"); err != nil {
		return err
	}
	row := r.users[id]
	if row.CntFollows+delta < 0 {
		return errdef.ErrFollowWriteConflict
	}
	row.CntFollows += delta
	row.Version.Int64++
	r.users[id] = row
	return nil
}

// TestCleanupUserFollowData 验证双方关系、默认列表、有效计数及重复清理，保留用户和无关数据。
func TestCleanupUserFollowData(t *testing.T) {
	r := newFollowDeletionMemory()
	u := &FollowUsecase{repo: r, tx: r}
	if err := u.CleanupUserFollowData(context.Background(), 7); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int64]int64{7: 0, 10: 2, 11: 0, 12: 1} {
		if r.users[id].CntFollows != want {
			t.Fatalf("用户 %d 关注数错误: %d", id, r.users[id].CntFollows)
		}
	}
	if len(r.follows) != 3 || len(r.fans) != 3 || len(r.lists) != 1 {
		t.Fatalf("残留或误删关系: %d %d %d", len(r.follows), len(r.fans), len(r.lists))
	}
	if r.lists[3].UserID != 10 || r.users[7].Status != UserStatusDeleting {
		t.Fatal("误删其他用户的列表或注销账号本身")
	}
	users := maps.Clone(r.users)
	if err := u.CleanupUserFollowData(context.Background(), 7); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(users, r.users) {
		t.Fatal("重复清理再次扣减计数或修改版本")
	}
}

// TestCleanupUserFollowDataRollback 验证各阶段及提交失败都回滚关系和计数，保留注销中状态。
func TestCleanupUserFollowDataRollback(t *testing.T) {
	for _, stage := range []string{"lock", "read followers", "read owners", "count", "delete pairs", "delete fans", "purge fans", "read lists", "lists", "reset", "commit"} {
		t.Run(stage, func(t *testing.T) {
			r := newFollowDeletionMemory()
			before := newFollowDeletionMemory()
			// 固定软删除时间，保证快照比较只反映清理造成的变化。
			before.users, before.follows, before.fans, before.lists = maps.Clone(r.users), maps.Clone(r.follows), maps.Clone(r.fans), maps.Clone(r.lists)
			r.fail = stage
			err := (&FollowUsecase{repo: r, tx: r}).CleanupUserFollowData(context.Background(), 7)
			if err == nil || r.rollbacks != 1 || r.commits != 0 {
				t.Fatalf("清理故障未回滚: %v", err)
			}
			if !reflect.DeepEqual(r.users, before.users) || !reflect.DeepEqual(r.follows, before.follows) {
				t.Fatal("失败后关注关系或计数未恢复")
			}
			if !reflect.DeepEqual(r.fans, before.fans) || !reflect.DeepEqual(r.lists, before.lists) {
				t.Fatal("失败后粉丝或列表未恢复")
			}
		})
	}
}

// TestCleanupUserFollowDataBatches 验证多批清理有效和软删除记录，仅有效关系扣减一次关注数。
func TestCleanupUserFollowDataBatches(t *testing.T) {
	r := newFollowDeletionMemory()
	r.follows = make(map[[2]int64]model.UserFollow)
	r.fans = make(map[[2]int64]model.UserFan)
	for i := 0; i < 405; i++ {
		id := int64(1000 + i)
		deleted := gorm.DeletedAt{Time: time.Now(), Valid: i%3 == 0}
		count := int64(1)
		if deleted.Valid {
			count = 0
		}
		r.users[id] = model.User{UserID: id, CntFollows: count}
		r.follows[[2]int64{id, 7}] = model.UserFollow{UserID: id, FollowUserID: 7, DeletedAt: deleted}
		r.fans[[2]int64{7, id}] = model.UserFan{UserID: 7, FollowerID: id, DeletedAt: deleted}
	}
	if err := (&FollowUsecase{repo: r, tx: r}).CleanupUserFollowData(context.Background(), 7); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r.batches, []int{200, 200, 5, 0}) || len(r.follows) != 0 || len(r.fans) != 0 {
		t.Fatalf("分批清理跳过数据: %v", r.batches)
	}
	for id, row := range r.users {
		if id >= 1000 && row.CntFollows != 0 {
			t.Fatalf("关注者 %d 未扣减计数", id)
		}
	}
}

// TestCleanupUserFollowDataOnlyDeletedIncoming 验证全部入向记录均已软删除时仍清理记录，不重复扣减其他用户。
func TestCleanupUserFollowDataOnlyDeletedIncoming(t *testing.T) {
	r := newFollowDeletionMemory()
	for key, row := range r.follows {
		if key[1] == 7 && !row.DeletedAt.Valid {
			row.DeletedAt = gorm.DeletedAt{Time: time.Now(), Valid: true}
			r.follows[key] = row
			if owner, ok := r.users[key[0]]; ok {
				owner.CntFollows--
				r.users[key[0]] = owner
			}
		}
	}
	before := maps.Clone(r.users)
	if err := (&FollowUsecase{repo: r, tx: r}).CleanupUserFollowData(context.Background(), 7); err != nil {
		t.Fatal(err)
	}
	if len(r.follows) != 3 || len(r.fans) != 3 {
		t.Fatal("软删除入向记录未清理，或误删了无关关系")
	}
	for id, user := range before {
		if id != 7 && !reflect.DeepEqual(user, r.users[id]) {
			t.Fatalf("软删除记录导致用户 %d 再次扣减计数或修改版本", id)
		}
	}
}

// TestCleanupUserFollowDataGuards 验证正常或不存在账号不能清理，错误计数不会下溢。
func TestCleanupUserFollowDataGuards(t *testing.T) {
	for _, scenario := range []string{"active", "missing", "underflow", "invalid ID"} {
		t.Run(scenario, func(t *testing.T) {
			r := newFollowDeletionMemory()
			id := int64(7)
			var want error
			switch scenario {
			case "active":
				row := r.users[7]
				row.Status = UserStatusActive
				r.users[7] = row
				want = errdef.ErrAccountDeletionNotReady
			case "missing":
				delete(r.users, 7)
				want = errdef.ErrUserNotFoundByID
			case "underflow":
				row := r.users[10]
				row.CntFollows = 0
				r.users[10] = row
				want = errdef.ErrFollowWriteConflict
			case "invalid ID":
				id = 0
				want = errdef.ErrInvalidUserID
			}
			if err := (&FollowUsecase{repo: r, tx: r}).CleanupUserFollowData(context.Background(), id); !errors.Is(err, want) {
				t.Fatalf("清理校验错误: %v", err)
			}
			if r.commits != 0 || r.users[11].CntFollows != 1 {
				t.Fatal("拒绝清理时仍提交了计数变化")
			}
		})
	}
}
