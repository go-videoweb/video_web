// Package rabbitmq 提供后台服务和生产者共用的 AMQP 1.0 连接与重试路由能力。
package rabbitmq

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	amqp "github.com/Azure/go-amqp"
	rmq "github.com/rabbitmq/rabbitmq-amqp-go-client/pkg/rabbitmqamqp"
)

// Config 是服务配置映射后的连接参数，不依赖任何服务私有配置类型。
type Config struct {
	Host        string        // RabbitMQ 主机名或 IP，不包含端口和协议。
	Port        string        // AMQP 监听端口。
	Username    string        // vhost 的认证用户名。
	Password    string        // 认证密码，不写入日志。
	Vhost       string        // 目标虚拟主机。
	DialTimeout time.Duration // TCP 与 AMQP 握手超时，零值默认 10 秒。
}

// URI 校验参数并编码凭据和 vhost，显式区分路径分隔符与 vhost 自身的斜线。
func (c Config) URI() (string, error) {
	if strings.TrimSpace(c.Host) == "" {
		return "", errors.New("RabbitMQ 主机不能为空")
	}
	port, err := strconv.Atoi(c.Port)
	if err != nil || port < 1 || port > 65535 {
		return "", errors.New("RabbitMQ 端口必须为 1 至 65535")
	}
	if c.Username == "" || c.Password == "" {
		return "", errors.New("RabbitMQ 用户名及密码不能为空")
	}
	if c.Vhost == "" {
		return "", errors.New("RabbitMQ vhost 不能为空")
	}
	uri := url.URL{
		Scheme:  "amqp",
		Host:    net.JoinHostPort(c.Host, strconv.Itoa(port)),
		User:    url.UserPassword(c.Username, c.Password),
		Path:    "/" + c.Vhost,
		RawPath: "/" + url.PathEscape(c.Vhost),
	}
	return uri.String(), nil
}

// Dial 在共同截止时间内建立 TCP 和 AMQP 连接，请求取消时释放握手中的连接。
func Dial(ctx context.Context, uri string, timeout time.Duration) (*rmq.AmqpConnection, error) {
	if timeout == 0 {
		timeout = 10 * time.Second
	}
	if timeout < 0 {
		return nil, errors.New("RabbitMQ 连接超时必须大于零")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	parsed, err := rmq.ParseURI(uri)
	if err != nil {
		return nil, errors.New("RabbitMQ 连接地址无效")
	}
	// AMQP 1.0 默认使用匿名认证，必须显式选择用户名/密码认证。
	// 关闭 SDK 默认重连与拓扑恢复，保持本轮仅首次建连的范围。
	connection, err := rmq.Dial(ctx, uri, &rmq.AmqpConnOptions{
		SASLType: amqp.SASLTypePlain(parsed.Username, parsed.Password),
		RecoveryConfiguration: &rmq.RecoveryConfiguration{
			ActiveRecovery: false,
		},
		TopologyRecoveryOptions: rmq.TopologyRecoveryDisabled,
	})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("RabbitMQ 建连失败，请检查地址、凭据、vhost 及超时配置")
	}
	return connection, nil
}
