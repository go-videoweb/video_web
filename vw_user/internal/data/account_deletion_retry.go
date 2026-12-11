package data

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"util/rabbitmq"
	"util/retrytask"
	idv1 "vw_user/api/v1/identity"
	"vw_user/internal/biz"
	"vw_user/internal/conf"
	"vw_user/internal/pkg/ecode/errdef"

	"github.com/go-kratos/kratos/v2/log"
)

// accountDeletionPublisher 是发送边界，业务层不依赖 RabbitMQ 客户端或队列信息。
type accountDeletionPublisher interface {
	PublishRetry(ctx context.Context, body []byte, messageID string) error
}

// accountDeletionRetrySender 将内部续办参数转换为统一消息外壳。
type accountDeletionRetrySender struct {
	publisher accountDeletionPublisher // 已初始化的生产者；nil 表示本机未配置 RabbitMQ。
}

// NewAccountDeletionRetrySender 构造真实发送器，Wire 在启动失败或退出时释放其连接。
// 未配置 data.rabbit 时保留明确的未配置错误，不改变已有本机配置的启动方式。
func NewAccountDeletionRetrySender(c *conf.Data, logger log.Logger) (biz.AccountDeletionRetrySender, func(), error) {
	rabbit := c.GetRabbit()
	if rabbit == nil {
		return &accountDeletionRetrySender{}, func() {}, nil
	}
	timeout := 10 * time.Second
	if configured := rabbit.GetDialTimeout(); configured != nil {
		if err := configured.CheckValid(); err != nil {
			return nil, nil, err
		}
		timeout = configured.AsDuration()
		if timeout <= 0 {
			return nil, nil, errors.New("RabbitMQ 初始化超时必须大于零")
		}
	}
	publisher, err := rabbitmq.NewPublisher(context.Background(), rabbitmq.Config{
		Host:        rabbit.GetHost(),
		Port:        rabbit.GetPort(),
		Username:    rabbit.GetUsername(),
		Password:    rabbit.GetPassword(),
		Vhost:       rabbit.GetVhost(),
		DialTimeout: timeout,
	})
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() {
		if err := publisher.Close(); err != nil {
			log.NewHelper(logger).Error("关闭注销重试消息连接失败")
		}
	}
	return &accountDeletionRetrySender{publisher: publisher}, cleanup, nil
}

// SendAccountDeletionRetry 只发布当前轮次，不计算退避时间、不选择服务实例，也不发送下一轮。
func (s *accountDeletionRetrySender) SendAccountDeletionRetry(ctx context.Context, task *idv1.RetryAccountDeletionReq) error {
	if task == nil {
		return errdef.ErrInvalidAccountDeletionRetry
	}
	if task.UserId <= 0 {
		return errdef.ErrInvalidUserID
	}
	message, err := retrytask.NewAccountDeletion(task.UserId, task.RetryCount)
	if err != nil {
		return errdef.ErrInvalidAccountDeletionRetry.WithCause(err)
	}
	if s.publisher == nil {
		return errdef.ErrAccountDeletionRetryNotConfigured
	}
	body, err := json.Marshal(message)
	if err != nil {
		return err
	}
	return s.publisher.PublishRetry(ctx, body, retrytask.AccountDeletionMessageID(task.UserId, task.RetryCount))
}
