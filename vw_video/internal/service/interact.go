package service

import (
	"context"
	"util/helper"
	interactv1 "vw_video/api/v1/interact"
	"vw_video/internal/biz"

	"github.com/go-kratos/kratos/v2/log"
	"google.golang.org/protobuf/types/known/emptypb"
)

type InteractService struct {
	interactv1.UnimplementedVideoInteractServer
	interactUsecase *biz.InteractUsecase
	log             *log.Helper
}

func NewInteractService(interactUsecase *biz.InteractUsecase, logger log.Logger) *InteractService {
	return &InteractService{
		interactUsecase: interactUsecase,
		log:             log.NewHelper(logger),
	}
}

func (s *InteractService) VideoUpvote(ctx context.Context, req *interactv1.VideoUpvoteReq) (*emptypb.Empty, error) {
	err := s.interactUsecase.UpvoteVideo(ctx, req.VideoId, req.UpvoteFlag)
	if err != nil {
		return nil, err
	}
	return nil, nil
}
func (s *InteractService) VideoUpvoteRevert(ctx context.Context, req *interactv1.VideoUpvoteReq) (*emptypb.Empty, error) {
	req.UpvoteFlag = -req.UpvoteFlag
	return s.VideoUpvote(ctx, req)
}

// SetVideoFavorite 将明确操作和关系 ID 交给视频用例；不读取个人状态或编排 Saga。
// 输出：本地事务提交后的状态；取消后的记录 ID 为 0，失败时不构造成功响应。
func (s *InteractService) SetVideoFavorite(ctx context.Context, req *interactv1.SetVideoFavoriteReq) (*interactv1.SetVideoFavoriteResp, error) {
	result, err := s.interactUsecase.SetVideoFavorite(ctx, &biz.FavoriteCommand{
		UserID: req.GetUserId(), VideoID: req.GetVideoId(), FavoriteID: req.GetFavoriteId(), RecordID: req.GetFavoriteRecordId(), Favorite: req.GetFavorite(),
	})
	if err != nil {
		return nil, err
	}
	message := "取消收藏成功"
	if result.IsFavorited {
		message = "收藏成功"
	}
	return &interactv1.SetVideoFavoriteResp{IsFavorited: result.IsFavorited, FavoriteId: result.FavoriteID, FavoriteRecordId: result.RecordID, Message: message}, nil
}

// CleanupUserFavorites 仅为账号注销清理视频侧收藏数据，提交成功才返回空成功响应。
func (s *InteractService) CleanupUserFavorites(ctx context.Context, req *interactv1.CleanupUserFavoritesReq) (*emptypb.Empty, error) {
	if err := s.interactUsecase.CleanupUserFavorites(ctx, req.GetUserId()); err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, nil
}

// CleanupUserInteractions 为账号注销删除个人互动记录，本地事务提交成功后才返回成功。
func (s *InteractService) CleanupUserInteractions(ctx context.Context, req *interactv1.CleanupUserInteractionsReq) (*emptypb.Empty, error) {
	if err := s.interactUsecase.CleanupUserInteractions(ctx, req.GetUserId()); err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, nil
}

// CleanupUserVideos 仅在视频记录及当前实例的用户媒体目录均清理成功后返回成功。
func (s *InteractService) CleanupUserVideos(ctx context.Context, req *interactv1.CleanupUserVideosReq) (*emptypb.Empty, error) {
	if err := s.interactUsecase.CleanupUserVideos(ctx, req.GetUserId()); err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, nil
}

func (s *InteractService) VideoThrowShells(ctx context.Context, req *interactv1.VideoThrowShellsReq) (*emptypb.Empty, error) {
	err := s.interactUsecase.UpdateVideoShells(ctx, req.VideoId, req.Shells)
	if err != nil {
		return nil, err
	}
	return nil, nil
}
func (s *InteractService) VideoThrowShellsRevert(ctx context.Context, req *interactv1.VideoThrowShellsReq) (*emptypb.Empty, error) {
	err := s.interactUsecase.UpdateVideoShells(ctx, req.VideoId, -req.Shells)
	if err != nil {
		return nil, err
	}
	return nil, nil
}

// RecordVideoShare 记录当前用户的分享，只在视频服务事务提交后返回成功。
func (s *InteractService) RecordVideoShare(ctx context.Context, req *interactv1.RecordVideoShareReq) (*emptypb.Empty, error) {
	if err := s.interactUsecase.RecordVideoShare(ctx, req.GetUserId(), req.GetVideoId()); err != nil {
		return nil, helper.WithRPCBusinessCode(err)
	}
	return &emptypb.Empty{}, nil
}

// VideoSendBarrage 接收整数秒位置，只有弹幕及视频计数提交成功才返回成功。
func (s *InteractService) VideoSendBarrage(ctx context.Context, req *interactv1.VideoSendBarrageReq) (*emptypb.Empty, error) {
	err := s.interactUsecase.SendBarrage(ctx, req)
	if err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, nil
}

func (s *InteractService) BarrageUpvote(ctx context.Context, req *interactv1.UpvoteBarrageReq) (*emptypb.Empty, error) {
	err := s.interactUsecase.UpvoteBarrage(ctx, req.BarrageId, req.Upvote)
	if err != nil {
		return nil, err
	}
	return nil, nil
}
func (s *InteractService) BarrageUpvoteRevert(ctx context.Context, req *interactv1.UpvoteBarrageReq) (*emptypb.Empty, error) {
	return s.BarrageUpvote(ctx, req)
}

func (s *InteractService) GetUserVideoStatus(ctx context.Context, req *interactv1.GetUserVideoStatusReq) (*interactv1.GetUserVideoStatusResp, error) {
	status, shellsCount, err := s.interactUsecase.GetUserVideoStatus(ctx, req.UserId, req.VideoId)
	if err != nil {
		return nil, err
	}

	return &interactv1.GetUserVideoStatusResp{
		Status:      status,
		ShellsCount: shellsCount,
	}, nil
}

func (s *InteractService) GetUserBarrageStatus(ctx context.Context, req *interactv1.GetUserBarrageStatusReq) (*interactv1.GetUserBarrageStatusResp, error) {
	status, err := s.interactUsecase.GetUserBarrageStatus(ctx, req.UserId, req.BarrageId)
	if err != nil {
		return nil, err
	}

	return &interactv1.GetUserBarrageStatusResp{
		Status: status,
	}, nil
}

func (s *InteractService) SetUserVideoStatus(ctx context.Context, req *interactv1.SetUserVideoStatusReq) (*emptypb.Empty, error) {
	err := s.interactUsecase.SetUserVideoStatus(ctx, req.UserId, req.VideoId, req)
	if err != nil {
		return nil, err
	}
	return nil, nil
}
func (s *InteractService) SetUserVideoStatusRevert(ctx context.Context, req *interactv1.SetUserVideoStatusReq) (*emptypb.Empty, error) {
	err := s.interactUsecase.SetUserVideoStatusRevert(ctx, req.UserId, req.VideoId, req)
	if err != nil {
		return nil, err
	}
	return nil, nil
}

func (s *InteractService) SetUserBarrageStatus(ctx context.Context, req *interactv1.SetUserBarrageStatusReq) (*emptypb.Empty, error) {
	err := s.interactUsecase.SetUserBarrageStatus(ctx, req.UserId, req.BarrageId, req)
	if err != nil {
		return nil, err
	}
	return nil, nil
}
func (s *InteractService) SetUserBarrageStatusRevert(ctx context.Context, req *interactv1.SetUserBarrageStatusReq) (*emptypb.Empty, error) {
	err := s.interactUsecase.SetUserBarrageStatusRevert(ctx, req.UserId, req.BarrageId, req)
	if err != nil {
		return nil, err
	}
	return nil, nil
}
