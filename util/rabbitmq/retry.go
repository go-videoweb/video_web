package rabbitmq

import (
	"context"
	"errors"
	"sync"
	"time"

	amqp "github.com/Azure/go-amqp"
	rmq "github.com/rabbitmq/rabbitmq-amqp-go-client/pkg/rabbitmqamqp"
)

const (
	RetryExchange   = "retry_exchange" // 重试消息使用的 Direct Exchange。
	RetryQueue      = "retry_queue1"   // 当前唯一工作队列，后缀用于区分队列名与绑定键。
	RetryRoutingKey = "retry_queue"    // 发送及绑定均使用此键精确匹配。
)

// TopologyManagement 定义声明重试路由需要的 AMQP 1.0 管理操作，供生产者与消费者复用。
type TopologyManagement interface {
	DeclareExchange(ctx context.Context, specification rmq.IExchangeSpecification) (*rmq.AmqpExchangeInfo, error)
	DeclareQueue(ctx context.Context, specification rmq.IQueueSpecification) (*rmq.AmqpQueueInfo, error)
	Bind(ctx context.Context, specification rmq.IBindingSpecification) (string, error)
}

// DeclareRetryTopology 幂等声明 Direct 交换机、工作队列与绑定，不设置 TTL 或消费者。
// SDK 声明的交换机和队列均为持久资源，零值保留非排他、非自动删除属性。
func DeclareRetryTopology(ctx context.Context, management TopologyManagement) error {
	if _, err := management.DeclareExchange(ctx, &rmq.DirectExchangeSpecification{
		Name: RetryExchange,
	}); err != nil {
		return errors.New("声明重试交换机失败")
	}
	if _, err := management.DeclareQueue(ctx, &rmq.ClassicQueueSpecification{
		Name: RetryQueue,
	}); err != nil {
		return errors.New("声明重试工作队列失败")
	}
	if _, err := management.Bind(ctx, &rmq.ExchangeToQueueBindingSpecification{
		SourceExchange:   RetryExchange,
		DestinationQueue: RetryQueue,
		BindingKey:       RetryRoutingKey,
	}); err != nil {
		return errors.New("绑定重试工作队列失败")
	}
	return nil
}

// publishLink 表达 AMQP 发送链路边界，离线测试无需真实 RabbitMQ。
type publishLink interface {
	Publish(ctx context.Context, message *amqp.Message) (*rmq.PublishResult, error)
	Close(ctx context.Context) error
}

// publisherConnection 只负责生产者拥有的连接资源释放。
type publisherConnection interface {
	Close(ctx context.Context) error
}

// Publisher 复用一个 AMQP 1.0 连接和发送链路，用互斥保护发送与关闭。
type Publisher struct {
	mu         sync.Mutex          // 防止请求发送与资源释放并发执行。
	connection publisherConnection // 当前生产者拥有的连接。
	link       publishLink         // 固定发送到重试交换机和路由键的链路。
	closed     bool                // 已停止接受发送，不表示服务端已确认优雅关闭。
}

// NewPublisher 建连并声明路由，初始化失败时释放连接，不启动消费者或重连循环。
func NewPublisher(ctx context.Context, c Config) (*Publisher, error) {
	uri, err := c.URI()
	if err != nil {
		return nil, err
	}
	timeout := c.DialTimeout
	if timeout == 0 {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	connection, err := Dial(ctx, uri, timeout)
	if err != nil {
		return nil, err
	}
	err = DeclareRetryTopology(ctx, connection.Management())
	if err != nil {
		closeContext, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer closeCancel()
		_ = connection.Close(closeContext)
		return nil, err
	}
	link, err := connection.NewPublisher(ctx, &rmq.ExchangeAddress{
		Exchange: RetryExchange,
		Key:      RetryRoutingKey,
	}, nil)
	if err != nil {
		closeContext, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer closeCancel()
		_ = connection.Close(closeContext)
		return nil, errors.New("初始化 RabbitMQ 发送链路失败")
	}
	return &Publisher{
		connection: connection,
		link:       link,
	}, nil
}

// PublishRetry 发送持久 JSON 消息，并等待 AMQP 1.0 的服务端接收结果。
// 只有 Accepted 表示已接收；取消、拒绝和未路由等结果均返回错误，本方法不补投。
func (p *Publisher) PublishRetry(ctx context.Context, body []byte, messageID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.closed {
		return errors.New("RabbitMQ 发送器已关闭")
	}
	contentType := "application/json"
	createdAt := time.Now().UTC()
	message := rmq.NewMessage(body)
	message.Header = &amqp.MessageHeader{Durable: true}
	message.Properties = &amqp.MessageProperties{
		ContentType:  &contentType,
		MessageID:    messageID,
		CreationTime: &createdAt,
	}
	result, err := p.link.Publish(ctx, message)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("发送 RabbitMQ 重试消息失败")
	}
	if result == nil {
		return errors.New("RabbitMQ 未返回重试消息接收结果")
	}
	if _, accepted := result.Outcome.(*rmq.StateAccepted); !accepted {
		return errors.New("RabbitMQ 未接受重试消息")
	}
	return nil
}

// Close 串行关闭发送链路及连接，可重复调用；为 SDK 关闭操作传入五秒 context。
// SDK 底层 TCP 关闭仍使用自身等待机制，不能将此 context 视为完整关闭耗时的硬上限。
func (p *Publisher) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	// SDK 在关闭时即终止资源使用，返回错误也不能继续发送，因此先禁止新请求。
	p.closed = true
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var linkErr, connectionErr error
	if p.link != nil {
		linkErr = p.link.Close(ctx)
	}
	// 即使链路关闭失败也继续释放连接，并保留两处错误。
	if p.connection != nil {
		connectionErr = p.connection.Close(ctx)
	}
	return errors.Join(linkErr, connectionErr)
}
