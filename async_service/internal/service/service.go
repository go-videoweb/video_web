package service

import "github.com/google/wire"

// ProviderSet 装配消息校验和任务分发入口。
var ProviderSet = wire.NewSet(NewRetryService)
