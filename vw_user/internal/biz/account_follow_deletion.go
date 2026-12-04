package biz

import (
	"context"
	"vw_user/internal/pkg/ecode/errdef"
)

// followDeletionBatchSize 限制每批处理的关注记录数量，避免一次构造过大的 IN 条件。
const followDeletionBatchSize = 200

// CleanupUserFollowData 在本地事务中清理注销账号的关注关系、粉丝记录和全部关注列表。
// 输入：userID 必须为正数且账号已经进入注销中；所有仓储操作使用事务回调的 ctx。
// 输出：任一操作或提交失败均返回错误；事务回滚后可重试，已成功清理的数据不会重复扣减计数。
// 双向关注按批读取并删除，本批同步实现仍由同一事务提交，不删除用户、收藏夹或视频数据。
func (u *FollowUsecase) CleanupUserFollowData(ctx context.Context, userID int64) error {
	if err := validFollowUser(userID); err != nil {
		return err
	}
	return u.tx.WithTx(ctx, func(ctx context.Context) error {
		owner, err := u.repo.LockUserForFollowDeletion(ctx, userID)
		if err != nil {
			return err
		}
		if owner.Status != UserStatusDeleting {
			return errdef.ErrAccountDeletionNotReady
		}
		for {
			// 获取待注销用户的关注用户
			relations, err := u.repo.GetFollowRelationsForDeletion(ctx, userID, followDeletionBatchSize)
			if err != nil {
				return err
			}
			if len(relations) == 0 {
				break
			}
			activeFollowerIDs := make([]int64, 0, len(relations))
			for _, relation := range relations {
				// 注销账号自己的关注数最后统一清零；软删除关系也不再次扣减。
				if relation.UserID == userID || relation.DeletedAt.Valid {
					continue
				}
				activeFollowerIDs = append(activeFollowerIDs, relation.UserID)
			}
			countedOwners, err := u.repo.GetExistingFollowOwners(ctx, activeFollowerIDs)
			if err != nil {
				return err
			}
			if err := u.repo.DecreaseFollowingCounts(ctx, countedOwners); err != nil {
				return err
			}
			// 普通取消和注销清理使用同一个删除入口，关系与粉丝镜像一起删除。
			if err := u.repo.DeleteFollowPairs(ctx, relations); err != nil {
				return err
			}
		}
		// 额外清除缺少关注关系的粉丝记录，完整移除该用户的粉丝数据。
		if err := u.repo.DeleteUserFanRows(ctx, userID); err != nil {
			return err
		}
		lists, err := u.repo.GetFollowLists(ctx, userID)
		if err != nil {
			return err
		}
		if len(lists) > 0 {
			ids := make([]int64, len(lists))
			for i, list := range lists {
				ids[i] = list.ListID
			}
			// 注销清理包含默认列表，普通删除入口仍在 biz 校验默认列表不可删除。
			if err := u.repo.DeleteFollowLists(ctx, userID, ids); err != nil {
				return err
			}
		}
		if owner.CntFollows != 0 {
			// 用户行已锁定，按本次读到的数量扣减即可清零，复用已有的下溢与行数检查。
			return u.repo.UpdateFollowCount(ctx, userID, -owner.CntFollows)
		}
		return nil
	})
}
