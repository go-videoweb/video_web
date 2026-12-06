package server

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"async_service/internal/conf"
	"async_service/internal/data"

	"github.com/go-kratos/kratos/v2/log"
	"google.golang.org/protobuf/types/known/durationpb"
)

// TestStopCancelsStartup 验证正常停止能打断较长的 AMQP 握手，不等满启动超时。
func TestStopCancelsStartup(t *testing.T) {
	consul := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`"127.0.0.1:8300"`))
	}))
	defer consul.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	host, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	d, err := data.NewData(&conf.Bootstrap{
		Registry: &conf.Registry{Consul: &conf.Registry_Consul{Address: strings.TrimPrefix(consul.URL, "http://"), Scheme: "http"}},
		Rabbit:   &conf.Rabbit{Host: host, Port: port, Username: "test", Password: "test", Vhost: "video_web", DialTimeout: durationpb.New(30 * time.Second)},
	})
	if err != nil {
		t.Fatal(err)
	}
	worker := NewRabbitMQServer(d, log.NewStdLogger(io.Discard))
	started := make(chan error, 1)
	go func() { started <- worker.Start(context.Background()) }()
	_ = listener.(*net.TCPListener).SetDeadline(time.Now().Add(3 * time.Second))
	connection, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := worker.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-started:
		if err == nil {
			t.Fatal("关闭后握手仍成功")
		}
	case <-time.After(time.Second):
		t.Fatal("关闭未打断启动")
	}
}
