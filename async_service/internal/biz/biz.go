package biz

import "github.com/google/wire"

// ProviderSet 装配异步任务用例，仓储实现由 data 层提供。
var ProviderSet = wire.NewSet(NewAccountDeletionRetryUsecase)
