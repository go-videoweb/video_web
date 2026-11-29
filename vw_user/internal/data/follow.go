package data

import (
	"context"
	"errors"
	"vw_user/internal/biz"
	"vw_user/internal/data/dal/model"
	"vw_user/internal/domain"
	"vw_user/internal/pkg/ecode/errdef"

	"github.com/go-kratos/kratos/v2/log"
	drivermysql "github.com/go-sql-driver/mysql"
	"gorm.io/gen/field"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type followRepo struct {
	data *Data
	log  *log.Helper
}

// NewFollowRepo 构造用户域关注仓储，不建立额外连接。
func NewFollowRepo(data *Data, logger log.Logger) biz.FollowRepo {
	return &followRepo{data: data, log: log.NewHelper(logger)}
}

// followDB 从统一查询入口获取当前事务，清理模型状态以便在关注域不同表之间使用。
func followDB(ctx context.Context) *gorm.DB {
	return getQuery(ctx).User.WithContext(ctx).UnderlyingDB().Session(&gorm.Session{NewDB: true, Context: ctx})
}

// followWriteError 将同名或重复关系的唯一键错误转换为业务冲突，其他存储故障原样返回。
func followWriteError(err error) error {
	var duplicate *drivermysql.MySQLError
	if errors.Is(err, gorm.ErrDuplicatedKey) || (errors.As(err, &duplicate) && duplicate.Number == 1062) {
		return errdef.ErrFollowConflict
	}
	return err
}

// followAffected 要求业务写入确实命中预期行数，失败由外层事务统一回滚。
func followAffected(result *gorm.DB, want int64) error {
	if result.Error != nil {
		return followWriteError(result.Error)
	}
	if result.RowsAffected != want {
		return errdef.ErrFollowWriteConflict
	}
	return nil
}

// LockFollowOwner 在现有用户行上串行化该用户的关注域写入，避免默认切换、删除和新增关注交错。
// 必须在本地事务内调用；账号进入注销中后拒绝普通写入，避免清理后又创建出向关系或列表。
func (r *followRepo) LockFollowOwner(ctx context.Context, userID int64) error {
	var row model.User
	err := followDB(ctx).Select("user_id").Clauses(clause.Locking{Strength: "UPDATE"}).Where("user_id = ? AND status = ?", userID, biz.UserStatusActive).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return errdef.ErrUserNotFoundByID
	}
	return err
}

// CheckFollowTarget 检查目标账号正常，关注事务用共享锁协调目标账号进入注销中的更新。
// 这样注销状态更新会等待已经校验通过的关注事务完成，清理开始后不会补入新的入向关系。
func (r *followRepo) CheckFollowTarget(ctx context.Context, targetID int64) error {
	var row model.User
	err := followDB(ctx).Select("user_id").Clauses(clause.Locking{Strength: "SHARE"}).Where("user_id = ? AND status = ?", targetID, biz.UserStatusActive).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return errdef.WithMessage(errdef.ErrUserNotFoundByID, "目标用户不存在")
	}
	return err
}

// GetFollowList 使用统一事务入口按用户和列表 ID 精确读取，同时限制列表归属。
// 无匹配返回 gorm.ErrRecordNotFound，供业务层统一转换为 404。
func (r *followRepo) GetFollowList(ctx context.Context, userID, listID int64) (*model.FollowList, error) {
	q := getQuery(ctx).FollowList
	return q.WithContext(ctx).Where(q.UserID.Eq(userID), q.ListID.Eq(listID)).First()
}

// GetFollowLists 返回本人所有列表，默认列表优先，其他按 ID 升序。
func (r *followRepo) GetFollowLists(ctx context.Context, userID int64) ([]*model.FollowList, error) {
	rows := make([]*model.FollowList, 0)
	err := followDB(ctx).Where("user_id = ?", userID).Order("is_default DESC").Order("list_id ASC").Find(&rows).Error
	return rows, err
}

// FollowListNameExists 使用数据库排序规则检查本人同名列表，可排除本次修改的列表。
func (r *followRepo) FollowListNameExists(ctx context.Context, userID int64, name string, exclude int64) (bool, error) {
	var count int64
	err := followDB(ctx).Model(&model.FollowList{}).Where("user_id = ? AND list_name = ? AND list_id <> ?", userID, name, exclude).Count(&count).Error
	return count > 0, err
}

// CreateFollowList 保存普通列表，返回数据库冲突或实际写入失败。
func (r *followRepo) CreateFollowList(ctx context.Context, row *model.FollowList) error {
	return followAffected(followDB(ctx).Create(row), 1)
}

// RenameFollowList 仅修改本人目标列表名称。
func (r *followRepo) RenameFollowList(ctx context.Context, userID, listID int64, name string) error {
	return followAffected(followDB(ctx).Model(&model.FollowList{}).Where("user_id = ? AND list_id = ?", userID, listID).Update("list_name", name), 1)
}

// SetDefaultFollowList 在持有用户行锁的同一事务内先清除原默认标记，再设置目标。
func (r *followRepo) SetDefaultFollowList(ctx context.Context, userID, listID int64) error {
	if err := followAffected(followDB(ctx).Model(&model.FollowList{}).Where("user_id = ? AND is_default = ?", userID, true).Update("is_default", false), 1); err != nil {
		return err
	}
	return followAffected(followDB(ctx).Model(&model.FollowList{}).Where("user_id = ? AND list_id = ?", userID, listID).Update("is_default", true), 1)
}

// DeleteFollowLists 按用户和明确的列表 ID 硬删除，普通删除用例在 biz 校验默认列表保护。
// 注销用例已锁定注销中的用户，可复用本方法删除包含默认列表的全部本人列表。
func (r *followRepo) DeleteFollowLists(ctx context.Context, userID int64, ids []int64) error {
	return followAffected(followDB(ctx).Where("user_id = ? AND list_id IN ?", userID, ids).Delete(&model.FollowList{}), int64(len(ids)))
}

// GetFollowRelation 查询有效的用户对目标关注，无有效记录时返回 nil。
func (r *followRepo) GetFollowRelation(ctx context.Context, userID, targetID int64) (*model.UserFollow, error) {
	var row model.UserFollow
	err := followDB(ctx).Where("user_id = ? AND follow_user_id = ?", userID, targetID).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &row, err
}

// CreateFollowPair 同事务创建关注和粉丝关系，允许恢复联合主键下的旧软删除记录。
// 已有效的关注由 biz 幂等判断；这里不更新关注数或提交事务。
func (r *followRepo) CreateFollowPair(ctx context.Context, row *model.UserFollow) error {
	result := followDB(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "user_id"}, {Name: "follow_user_id"}}, DoUpdates: clause.AssignmentColumns([]string{"followlist_id", "deleted_at", "created_at", "updated_at"})}).Create(row)
	if result.Error != nil {
		return followWriteError(result.Error)
	}
	if result.RowsAffected < 1 || result.RowsAffected > 2 {
		return errdef.WithMessage(errdef.ErrFollowWriteConflict, "关注关系未成功创建")
	}
	fan := &model.UserFan{UserID: row.FollowUserID, FollowerID: row.UserID}
	return followDB(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "user_id"}, {Name: "follower_id"}}, DoUpdates: clause.AssignmentColumns([]string{"deleted_at", "created_at", "updated_at"})}).Create(fan).Error
}

// DeleteFollowPairs 按已核对的用户与目标组合硬删除关注及对应粉丝记录，包含传入的软删除关系。
// 输入：rows 来自业务层在事务内读取的关系；空集合不执行 SQL，不表示删除全部关系。
// 关注删除数量必须与输入一致；允许粉丝镜像缺失，事务由调用方管理。
func (r *followRepo) DeleteFollowPairs(ctx context.Context, rows []*model.UserFollow) error {
	if len(rows) == 0 {
		return nil
	}
	followKeys := make([][]int64, len(rows))
	fanKeys := make([][]int64, len(rows))
	for i, row := range rows {
		if row == nil {
			return errdef.ErrFollowWriteConflict
		}
		if row.UserID <= 0 || row.FollowUserID <= 0 {
			return errdef.ErrFollowWriteConflict
		}
		followKeys[i] = []int64{row.UserID, row.FollowUserID}
		fanKeys[i] = []int64{row.FollowUserID, row.UserID}
	}
	q := getQuery(ctx)
	follows := q.UserFollow
	// 硬删除关注记录
	result, err := follows.WithContext(ctx).Unscoped().Where(
		follows.Columns(follows.UserID, follows.FollowUserID).In(field.Values(followKeys)),
	).Delete()
	if err != nil {
		return err
	}
	if result.RowsAffected != int64(len(rows)) {
		return errdef.ErrFollowWriteConflict
	}
	fans := q.UserFan
	// 硬删除被关注用户的粉丝记录
	_, err = fans.WithContext(ctx).Unscoped().Where(
		fans.Columns(fans.UserID, fans.FollowerID).In(field.Values(fanKeys)),
	).Delete()
	return err
}

// GetFollowsInLists 在用户写事务中读取指定列表下全部有效关系，用于实际解除数量和目标集合。
func (r *followRepo) GetFollowsInLists(ctx context.Context, userID int64, ids []int64) ([]*model.UserFollow, error) {
	rows := make([]*model.UserFollow, 0)
	err := followDB(ctx).Where("user_id = ? AND followlist_id IN ?", userID, ids).Order("follow_user_id ASC").Find(&rows).Error
	return rows, err
}

// MoveFollowee 仅更新有效关注的分组，用户 ID 和目标 ID 同时限定。
func (r *followRepo) MoveFollowee(ctx context.Context, userID, targetID, listID int64) error {
	return followAffected(followDB(ctx).Model(&model.UserFollow{}).Where("user_id = ? AND follow_user_id = ?", userID, targetID).Update("followlist_id", listID), 1)
}

// ChangeFollowCount 在用户行已锁定的事务中原子调整关注数，拒绝下溢或零行更新。
func (r *followRepo) UpdateFollowCount(ctx context.Context, userID, delta int64) error {
	if delta == 0 {
		return nil
	}
	db := followDB(ctx).Model(&model.User{}).Where("user_id = ?", userID)
	if delta < 0 {
		db = db.Where("cnt_follows >= ?", -delta)
	}
	return followAffected(db.Updates(map[string]interface{}{"cnt_follows": gorm.Expr("cnt_follows + ?", delta)}), 1)
}

// GetFolloweesPage 分步计数、分页关系和批量用户查询，返回前按关系顺序重组摘要，不使用 JOIN。
// 已删除或缺失用户在分页前排除；同时间按目标 ID 降序稳定排序，不承诺跨语句快照。
func (r *followRepo) GetFolloweesPage(ctx context.Context, userID, listID int64, page, size int32) (*biz.FollowPage, error) {
	base := func() *gorm.DB {
		liveUsers := followDB(ctx).Model(&model.User{}).Select("user_id")
		db := followDB(ctx).Model(&model.UserFollow{}).Where("user_id = ? AND follow_user_id IN (?)", userID, liveUsers)
		if listID > 0 {
			db = db.Where("followlist_id = ?", listID)
		}
		return db
	}
	result := &biz.FollowPage{Users: make([]*domain.UserSummary, 0), PageNum: page, PageSize: size}
	if err := base().Count(&result.Total).Error; err != nil {
		return nil, err
	}
	rows := make([]*model.UserFollow, 0)
	if err := base().Order("created_at DESC").Order("follow_user_id DESC").Offset(int(int64(page-1) * int64(size))).Limit(int(size)).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return result, nil
	}
	ids := make([]int64, len(rows))
	for i, row := range rows {
		ids[i] = row.FollowUserID
	}
	users := make([]*model.User, 0)
	if err := followDB(ctx).Where("user_id IN ?", ids).Find(&users).Error; err != nil {
		return nil, err
	}
	byID := make(map[int64]*model.User, len(users))
	for _, user := range users {
		byID[user.UserID] = user
	}
	for _, row := range rows {
		if user := byID[row.FollowUserID]; user != nil {
			summary := domain.NewUserSummary(user)
			summary.FollowListID = row.FollowlistID
			result.Users = append(result.Users, summary)
		}
	}
	return result, nil
}
