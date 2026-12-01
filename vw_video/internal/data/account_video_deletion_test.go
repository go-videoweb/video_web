package data

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"vw_video/internal/data/dal/query"
	"vw_video/internal/pkg/ecode/errdef"
)

// TestAccountVideoDeletionSQL 验证本人查询包含历史软删除，所有关联硬删除限定视频 ID，评论按视频归属删除，不按作者删除。
func TestAccountVideoDeletionSQL(t *testing.T) {
	globalDB, global := offlineExplicitQueryDB(t)
	saved := *query.Q
	query.SetDefault(globalDB)
	defer func() { *query.Q = saved }()
	db, state := offlineExplicitQueryDB(t)
	d := &Data{mysql: db}
	r := &interactRepo{data: d}
	ctx := context.WithValue(context.Background(), transactionContextKey{}, "request")
	err := d.WithTx(ctx, func(ctx context.Context) error {
		ids, err := r.GetOwnedVideoIDs(ctx, 7)
		if err != nil {
			return err
		}
		for _, op := range []func(context.Context, []int64) error{r.DeleteVideoFavorites, r.DeleteVideoStatuses, r.DeleteVideoCommentLikes, r.DeleteVideoComments, r.DeleteVideoBarrageLikes, r.DeleteVideoBarrages, r.DeleteVideoUploadStatuses} {
			if err := op(ctx, ids); err != nil {
				return err
			}
		}
		return r.DeleteOwnedVideos(ctx, 7, ids)
	})
	if err != nil {
		t.Fatal(err)
	}
	wantQuery := "SELECT `video_id` FROM `video` WHERE `video`.`publisher_id` = ? ORDER BY `video`.`video_id`"
	if len(state.queryTexts) != 1 || state.queryTexts[0] != wantQuery || !reflect.DeepEqual(namedValues(state.queryArgs[0]), []any{int64(7)}) {
		t.Fatalf("视频归属查询错误: %v", state.queryTexts)
	}
	tables := []string{"favorite_video", "user_video_status", "user_comment_like", "comment", "user_barrage_like", "barrages", "video_upload_status"}
	if len(state.writeTables) != 8 {
		t.Fatalf("删除数量错误: %v", state.writeTables)
	}
	for i, table := range tables {
		want := "DELETE FROM `" + table + "` WHERE `" + table + "`.`video_id` = ?"
		if state.writeTables[i] != want || !reflect.DeepEqual(namedValues(state.writeArgs[i]), []any{int64(9)}) {
			t.Fatalf("删除范围错误: %s", state.writeTables[i])
		}
	}
	if state.writeTables[7] != "DELETE FROM `video` WHERE `video`.`publisher_id` = ? AND `video`.`video_id` = ?" || !reflect.DeepEqual(namedValues(state.writeArgs[7]), []any{int64(7), int64(9)}) {
		t.Fatal("视频删除缺少本人归属条件")
	}
	if global.queries != 0 || global.writes != 0 || state.commits != 1 {
		t.Fatal("事务逃逸或未成功提交")
	}
}

// TestAccountVideoDeletionFailures 验证空 ID 集合不执行全表删除，数据库错误及行数冲突正常返回。
func TestAccountVideoDeletionFailures(t *testing.T) {
	db, state := offlineExplicitQueryDB(t)
	d := &Data{mysql: db}
	r := &interactRepo{data: d}
	ctx := context.WithValue(context.Background(), transactionContextKey{}, "request")
	err := d.WithTx(ctx, func(ctx context.Context) error {
		for _, op := range []func(context.Context, []int64) error{r.DeleteVideoFavorites, r.DeleteVideoStatuses, r.DeleteVideoCommentLikes, r.DeleteVideoComments, r.DeleteVideoBarrageLikes, r.DeleteVideoBarrages, r.DeleteVideoUploadStatuses} {
			if err := op(ctx, nil); err != nil {
				return err
			}
		}
		return r.DeleteOwnedVideos(ctx, 7, nil)
	})
	if err != nil || state.writes != 0 {
		t.Fatal("空集合触发了 SQL")
	}
	zero := int64(0)
	state.affected = &zero
	err = d.WithTx(ctx, func(ctx context.Context) error { return r.DeleteOwnedVideos(ctx, 7, []int64{9}) })
	if !errors.Is(err, errdef.ErrVideoChanged) {
		t.Fatalf("异常删除行数未拒绝: %v", err)
	}
	fault := errors.New("database unavailable")
	state.failWrite = fault
	err = d.WithTx(ctx, func(ctx context.Context) error { return r.DeleteVideoStatuses(ctx, []int64{9}) })
	if !errors.Is(err, fault) || state.rollbacks != 2 {
		t.Fatal("数据库错误未传播或未回滚")
	}
}
