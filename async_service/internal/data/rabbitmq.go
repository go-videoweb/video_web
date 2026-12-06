package data

import (
	"context"
	"net"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// dialRabbit 为 TCP 和 AMQP 握手设置共同截止时间，请求取消时关闭底层连接。
func dialRabbit(ctx context.Context, uri string, timeout time.Duration) (rabbitConnection, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var socket net.Conn
	var stopCancellation func() bool
	connection, err := amqp.DialConfig(uri, amqp.Config{
		Dial: func(network, address string) (net.Conn, error) {
			var dialErr error
			socket, dialErr = dialRabbitSocket(ctx, network, address)
			if dialErr != nil {
				return nil, dialErr
			}
			stopCancellation = context.AfterFunc(ctx, func() { _ = socket.Close() })
			return socket, nil
		},
	})
	if stopCancellation != nil {
		stopCancellation()
	}
	if err != nil {
		if socket != nil {
			_ = socket.Close()
		}
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = socket.Close()
		return nil, err
	}
	return connection, nil
}

// dialRabbitSocket 在握手期间限制读写时间，建连完成后由 AMQP 客户端恢复心跳管理。
func dialRabbitSocket(ctx context.Context, network, address string) (net.Conn, error) {
	socket, err := (&net.Dialer{}).DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	deadline, _ := ctx.Deadline()
	if err := socket.SetDeadline(deadline); err != nil {
		_ = socket.Close()
		return nil, err
	}
	return socket, nil
}
