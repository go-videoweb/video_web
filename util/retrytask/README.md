# 重试消息契约

此包只定义共享消息结构，不依赖各微服务的私有 proto 或消息客户端。

```json
{
  "version": 1,
  "service": "videoweb.user.service",
  "method": "RetryAccountDeletion",
  "params": {
    "user_id": "7",
    "retry_count": 1
  }
}
```

`user_id` 使用字符串编码 int64。`retry_count` 表示即将执行的自动重试轮次；0 是首次同步执行，不进入本队列。消息 ID `account.delete:7:1` 用于追踪，不提供去重。

消息正文不包含真实实例地址、密码、token 或等待时间。消费者后续根据登记的方法解析参数，经 Consul 定位服务，并从收到消息时按 `2^(retry_count + 5)` 秒计时；这些消费逻辑不属于本批实现。
