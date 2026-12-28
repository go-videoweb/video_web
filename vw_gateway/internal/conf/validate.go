package conf

import (
	"errors"
	"util/remoteconfig"
)

// Validate 校验启动和更新时的整份候选配置，错误中仅包含字段及失败原因。
func Validate(b *Bootstrap) error {
	n := b.GetRegistry().GetNacos()
	if err := remoteconfig.Registry(n.GetAddress(), n.GetGroup(), n.GetUsername(), n.GetPassword()); err != nil {
		return err
	}
	if n.Timeout != nil && n.Timeout.AsDuration() <= 0 {
		return errors.New("registry.nacos.timeout 必须为正数")
	}
	if err := remoteconfig.Address("server.grpc.addr", b.GetServer().GetGrpc().GetAddr()); err != nil {
		return err
	}
	if b.GetTrace() == nil {
		return errors.New("缺少 trace 配置")
	}
	redis := b.GetData().GetRedisCluster()
	if err := remoteconfig.Redis(redis.GetHost(), redis.GetPort(), redis.GetPassword()); err != nil {
		return err
	}
	if err := remoteconfig.Address("server.http.addr", b.GetServer().GetHttp().GetAddr()); err != nil {
		return err
	}
	jwt := b.GetJwt()
	if err := remoteconfig.Required("jwt.secret", jwt.GetSecret()); err != nil {
		return err
	}
	if jwt.GetAccessTokenExpiration() <= 0 || jwt.GetRefreshTokenExpiration() <= 0 {
		return errors.New("jwt 有效期必须大于零")
	}
	email := b.GetEmail()
	if email == nil {
		return errors.New("缺少 email 配置")
	}
	// 生成脚本允许整体跳过 SMTP，但启用时须提供配套的认证和 TLS 字段。
	if email.GetSmtpHost() != "" || email.GetSmtpUsername() != "" || email.GetSmtpPassword() != "" || email.GetSmtpServername() != "" {
		for field, value := range map[string]string{"smtp_host": email.GetSmtpHost(), "smtp_username": email.GetSmtpUsername(), "smtp_password": email.GetSmtpPassword(), "smtp_servername": email.GetSmtpServername()} {
			if err := remoteconfig.Required("email."+field, value); err != nil {
				return err
			}
		}
		if email.GetSmtpPort() < 1 || email.GetSmtpPort() > 65535 {
			return errors.New("email.smtp_port 无效")
		}
	}
	dtm := b.GetDtm().GetDtmConfig()
	if err := remoteconfig.Address("dtm.target", dtm.GetTarget()); err != nil {
		return err
	}
	if err := remoteconfig.Address("dtm.user_endpoint", dtm.GetUserEndpoint()); err != nil {
		return err
	}
	if err := remoteconfig.Address("dtm.video_endpoint", dtm.GetVideoEndpoint()); err != nil {
		return err
	}
	if err := remoteconfig.Required("service.video.endpoint", b.GetService().GetVideo().GetEndpoint()); err != nil {
		return err
	}
	return remoteconfig.Required("service.user.endpoint", b.GetService().GetUser().GetEndpoint())
}
