package conf

import (
	"testing"
	"time"

	"github.com/go-kratos/kratos/v2/config"
	"github.com/go-kratos/kratos/v2/config/file"
)

// TestRabbitExampleConfig 验证新增 data.rabbit 能通过实际配置加载链路解码。
func TestRabbitExampleConfig(t *testing.T) {
	c := config.New(config.WithSource(file.NewSource("../../configs/config-demo.yaml")))
	defer c.Close()
	if err := c.Load(); err != nil {
		t.Fatal(err)
	}
	var bootstrap Bootstrap
	if err := c.Scan(&bootstrap); err != nil {
		t.Fatal(err)
	}
	rabbit := bootstrap.GetData().GetRabbit()
	if rabbit == nil {
		t.Fatal("未读取到 data.rabbit 配置")
	}
	if rabbit.GetPort() != "5672" || rabbit.GetVhost() != "video_web" {
		t.Fatal("端口或 vhost 配置不正确")
	}
	if rabbit.GetDialTimeout().AsDuration() != 10*time.Second {
		t.Fatal("初始化超时配置不正确")
	}
}
