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
	db := b.GetData().GetMysql()
	if err := remoteconfig.MySQL(db.GetHost(), db.GetPort(), db.GetUser(), db.GetPassword(), db.GetDatabase(), db.GetMaxIdle(), db.GetMaxOpen()); err != nil {
		return err
	}
	if rabbit := b.GetData().GetRabbit(); rabbit != nil {
		return remoteconfig.Rabbit(rabbit.GetHost(), rabbit.GetPort(), rabbit.GetUsername(), rabbit.GetPassword(), rabbit.GetVhost())
	}
	return nil
}
