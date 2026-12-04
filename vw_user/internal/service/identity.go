package service

import (
	"context"
	"github.com/go-kratos/kratos/v2/log"
	"google.golang.org/protobuf/types/known/emptypb"
	"time"
	idv1 "vw_user/api/v1/identity"
	"vw_user/internal/biz"
)

type UserIdentityService struct {
	idv1.UnimplementedIdentityServer
	identity *biz.UserIdentityUsecase
	deletion *biz.AccountDeletionWorkflow // 首次注销和内部续办共用的业务编排。
	logger   *log.Helper
}

// NewUserIdentityService 装配身份用例及完整注销流程。
func NewUserIdentityService(identity *biz.UserIdentityUsecase, deletion *biz.AccountDeletionWorkflow, logger log.Logger) *UserIdentityService {
	return &UserIdentityService{
		identity: identity,
		deletion: deletion,
		logger:   log.NewHelper(logger),
	}
}

// DeleteAccount 首次确认密码并同步清理，只有业务流程全部完成才返回成功。
func (s *UserIdentityService) DeleteAccount(ctx context.Context, req *idv1.DeleteAccountReq) (*emptypb.Empty, error) {
	if err := s.deletion.DeleteAccount(ctx, req.GetUserId(), req.GetPassword()); err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, nil
}

// RetryAccountDeletion 仅供可信后台调用，不要求已经失效的登录态，不向 HTTP 注册该方法。
func (s *UserIdentityService) RetryAccountDeletion(ctx context.Context, req *idv1.RetryAccountDeletionReq) (*emptypb.Empty, error) {
	if err := s.deletion.RetryAccountDeletion(ctx, req.GetUserId(), req.GetRetryCount()); err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, nil
}

func (s *UserIdentityService) Register(ctx context.Context, req *idv1.RegisterReq) (*idv1.RegisterResp, error) {
	birthday, _ := time.Parse("2006-01-02", req.Birthday)
	userID, isAdmin, err := s.identity.Register(ctx, &biz.RegisterInfo{
		Username:       req.Username,
		Password:       req.Password,
		RepeatPassword: req.RepeatPassword,
		Gender:         req.Gender,
		InputCode:      req.InputCode,
		Email:          req.Email,
		Signature:      req.Signature,
		Birthday:       birthday,
	})
	if err != nil {
		return nil, err
	}
	return &idv1.RegisterResp{
		StatusCode: 200,
		Msg:        "userbiz: " + req.Username + " register successfully.",
		UserID:     userID,
		IsAdmin:    isAdmin,
	}, nil
}

func (s *UserIdentityService) Logout(ctx context.Context, req *idv1.LogoutReq) (*emptypb.Empty, error) {
	return nil, s.identity.Logout(ctx, req.UserId)
}

func (s *UserIdentityService) Login(ctx context.Context, req *idv1.LoginReq) (*idv1.LoginResp, error) {
	return s.identity.Login(ctx, req.Username, req.Password)
}

func (s *UserIdentityService) CacheAccessToken(ctx context.Context, req *idv1.CacheAccessTokenReq) (*emptypb.Empty, error) {
	return nil, s.identity.CacheAccessToken(ctx, req.UserId, req.AccessToken, req.Expiration.AsDuration())
}

// CheckUserActive 供可信网关校验账号状态，不返回个人资料或修改会话。
func (s *UserIdentityService) CheckUserActive(ctx context.Context, req *idv1.CheckUserActiveReq) (*emptypb.Empty, error) {
	if err := s.identity.CheckUserActive(ctx, req.UserId); err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, nil
}

// CheckUserDeleting 校验账号已进入注销中，不向调用服务暴露密码或个人资料。
func (s *UserIdentityService) CheckUserDeleting(ctx context.Context, req *idv1.CheckUserDeletingReq) (*emptypb.Empty, error) {
	if err := s.identity.CheckUserDeleting(ctx, req.GetUserId()); err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, nil
}
