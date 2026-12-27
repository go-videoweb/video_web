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
	retry := b.GetRetry()
	if retry.GetMaxConcurrency() < 0 || (retry.GetRpcTimeout() != nil && retry.GetRpcTimeout().AsDuration() <= 0) {
		return errors.New("retry 并发或 RPC 超时无效")
	}
	rabbit := b.GetRabbit()
	return remoteconfig.Rabbit(rabbit.GetHost(), rabbit.GetPort(), rabbit.GetUsername(), rabbit.GetPassword(), rabbit.GetVhost())
}
