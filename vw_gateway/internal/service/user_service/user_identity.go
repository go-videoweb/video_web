package user

import (
	"context"
	"github.com/go-kratos/kratos/v2/log"
	"time"
	idv1 "vw_gateway/api/v1/user/identity"
	"vw_gateway/internal/biz/userbiz"
	"vw_gateway/internal/pkg/ecode/errdef"
)

type IdentityService struct {
	idv1.UnimplementedIdentityServer
	logger   *log.Helper
	identity *userbiz.UserIdentityUsecase
	captcha  *userbiz.CaptchaUsecase
	info     *userbiz.UserInfo
}

func NewUserIdentityService(identity *userbiz.UserIdentityUsecase, logger log.Logger) *IdentityService {
	return &IdentityService{
		logger:   log.NewHelper(logger),
		identity: identity,
	}
}

func (uid *IdentityService) Register(ctx context.Context, req *idv1.RegisterRequest) (*idv1.RegisterResp, error) {
	birthday, err := time.Parse("2006-01-02", req.Birthday)

	userID, atoken, rtoken, err := uid.identity.Register(ctx, &userbiz.RegisterInfo{
		Username:       req.Username,
		Password:       req.Password,
		RepeatPassword: req.RepeatPassword,
		Gender:         req.Gender,
		Email:          req.Email,
		Signature:      req.Signature,
		Birthday:       birthday,
		InputCode:      req.InputCode,
	})

	if err != nil {
		return nil, err
	}
	return &idv1.RegisterResp{
		StatusCode: 200,
		Msg:        "register successfully",
		Data: &idv1.RegisterResp_Data{
			UserId:       userID,
			AccessToken:  atoken,
			RefreshToken: rtoken,
		},
	}, nil
}

func (uid *IdentityService) Login(ctx context.Context, req *idv1.LoginRequest) (*idv1.LoginResp, error) {
	userID, atoken, rtoken, err := uid.identity.Login(ctx, req.Username, req.Password)
	resp := &idv1.LoginResp{
		StatusCode: 200,
		Msg:        "login successfully",
		Data:       nil,
	}

	if err != nil {
		resp.Msg = err.Error()
		return nil, err
	}
	resp.Data = &idv1.LoginResp_Data{
		UserId:       userID,
		AccessToken:  atoken,
		RefreshToken: rtoken,
	}
	return resp, nil
}

func (uid *IdentityService) Logout(ctx context.Context, req *idv1.LogoutRequest) (*idv1.LogoutResp, error) {
	err := uid.identity.Logout(ctx, req.UserId)
	if err != nil {
		return nil, err
	}
	return &idv1.LogoutResp{
		StatusCode: 200,
		Msg:        "logout successfully",
	}, nil
}

// CheckUserActive 为鉴权中间件提供内部账号状态校验，不注册为 HTTP 业务接口。
func (uid *IdentityService) CheckUserActive(ctx context.Context, userID int64) error {
	return uid.identity.CheckUserActive(ctx, userID)
}

// DeleteAccount 仅从鉴权上下文获取目标用户，客户端请求不能替换注销身份。
func (uid *IdentityService) DeleteAccount(ctx context.Context, req *idv1.DeleteAccountRequest) (*idv1.DeleteAccountResp, error) {
	userID, ok := ctx.Value("user_id").(int64)
	if !ok || userID <= 0 {
		return nil, errdef.ErrInvalidUserIDUnauthorized
	}
	if err := uid.identity.DeleteAccount(ctx, userID, req.GetPassword()); err != nil {
		return nil, err
	}
	return &idv1.DeleteAccountResp{StatusCode: 200, Msg: "用户注销成功"}, nil
}
