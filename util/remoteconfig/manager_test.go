package remoteconfig

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-kratos/kratos/v2/log"
	"google.golang.org/protobuf/types/known/typepb"
)

// envelope 使用类型名称模拟一个业务字段，避免公共模块依赖服务内部 protobuf。
func envelope(revision int, name string) string {
	return fmt.Sprintf("schema_version: 1\nrevision: %d\nconfig:\n  name: %q\n", revision, name)
}

// TestRevisionPolicy 同版本可编辑，坏版本不能提高门槛，低版本不能覆盖快照。
func TestRevisionPolicy(t *testing.T) {
	m := &Manager[*typepb.Type]{log: log.NewHelper(log.NewStdLogger(io.Discard)), validate: func(c *typepb.Type) error { return Required("name", c.Name) }}
	boot := new(typepb.Type)
	if err := m.accept([]byte(envelope(7, "boot")), boot); err != nil {
		t.Fatal(err)
	}
	m.boot = boot
	if err := m.accept([]byte(envelope(7, "updated")), new(typepb.Type)); err != nil {
		t.Fatal(err)
	}
	first := m.Current()
	if first.Config.Name != "updated" || len(first.Pending) != 1 || boot.Name != "boot" {
		t.Fatal("同版本变更未隔离启动值")
	}
	first.Config.Name = "mutated"
	first.Pending[0] = "mutated"
	if err := m.accept([]byte(envelope(7, "updated")), new(typepb.Type)); err != nil {
		t.Fatal(err)
	}
	if err := m.accept([]byte(envelope(6, "old")), new(typepb.Type)); !errors.Is(err, ErrRevision) {
		t.Fatal(err)
	}
	if err := m.accept([]byte(envelope(6, "")), new(typepb.Type)); !errors.Is(err, ErrRevision) {
		t.Fatalf("低版本非法内容未优先报告版本错误: %v", err)
	}
	if err := m.accept([]byte(envelope(99, "")), new(typepb.Type)); err == nil {
		t.Fatal("接受了缺少必填值的版本")
	}
	current := m.Current()
	if current.Config.Name != "updated" || current.Pending[0] != "name" || current.AcceptedAt != first.AcceptedAt {
		t.Fatal("已发布快照被修改")
	}
	if err := m.accept([]byte(envelope(8, "boot")), new(typepb.Type)); err != nil || len(m.Current().Pending) != 0 {
		t.Fatal("恢复启动值后仍需重启", err)
	}
}

// TestRejectInvalidDocuments 保证不接受重复键、未知字段、多文档和错误的版本格式。
func TestRejectInvalidDocuments(t *testing.T) {
	good := envelope(1, "sensitive-value")
	for _, bad := range []string{"", good + "---\n" + good, good + "  name: override", good + "  unknown: value", good + "new_key: 1", strings.Replace(good, "revision: 1", "revision: -1", 1), strings.Replace(good, "schema_version: 1", "schema_version: 2", 1)} {
		if _, err := decode([]byte(bad), new(typepb.Type)); !errors.Is(err, ErrDocument) {
			t.Fatalf("非法内容未被拒绝或错误未脱敏: %v", err)
		}
	}
}

// useServer 给当前测试注入隔离的配置中心，不访问任何真实服务。
func useServer(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	for key, value := range map[string]string{
		"VIDEOWEB_CONFIG_MODE": "nacos", "NACOS_CONFIG_ADDRESS": strings.TrimPrefix(srv.URL, "http://"),
		"NACOS_CONFIG_DATA_ID": "trial.yaml", "NACOS_CONFIG_GROUP": "VIDEOWEB_CONFIG", "NACOS_CONFIG_NAMESPACE_ID": "public",
		"NACOS_CONFIG_TIMEOUT": "1s", "NACOS_USERNAME": "tester", "NACOS_PASSWORD": "do-not-log",
	} {
		t.Setenv(key, value)
	}
}

// TestStartupSelection 仅配置明确缺失或暂时不可用时允许读取本地文件。
func TestStartupSelection(t *testing.T) {
	for _, tc := range []struct {
		name   string // 场景名。
		status int    // 配置读取状态码。
		body   string // 模拟 Nacos 返回内容。
		want   string // 成功时的名称，空值表示拒绝启动。
	}{
		{"remote", 200, `{"code":0,"data":"schema_version: 1\nrevision: 2\nconfig: {name: remote}"}`, "remote"},
		{"missing", 404, `{"code":20004}`, "local"},
		{"temporary", 503, "", "local"},
		{"proxy", 404, "", ""},
		{"forbidden", 403, "do-not-log", ""},
		{"empty", 200, `{"code":0,"data":""}`, ""},
		{"broken", 200, `{"code":0,"data":"bad: [do-not-log"}`, ""},
		{"unknown", 200, `{"code":9999}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useServer(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/nacos/v1/auth/users/login":
					io.WriteString(w, `{"accessToken":"test-token"}`)
				case "/nacos" + listenPath:
					<-r.Context().Done()
				default:
					w.WriteHeader(tc.status)
					io.WriteString(w, tc.body)
				}
			})
			path := filepath.Join(t.TempDir(), "config.yaml")
			if tc.want != "remote" {
				if err := os.WriteFile(path, []byte("name: local\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			cfg := new(typepb.Type)
			manager, err := Open("trial", path, log.NewStdLogger(io.Discard), cfg, func(c *typepb.Type) error { return Required("name", c.Name) })
			if err != nil {
				if tc.want != "" || strings.Contains(err.Error(), "do-not-log") {
					t.Fatal(err)
				}
				return
			}
			manager.Close()
			if tc.want == "" || cfg.Name != tc.want {
				t.Fatalf("意外的启动配置来源 %s", cfg.Name)
			}
		})
	}
}

// TestListenAndClose 模拟本地回退后订阅恢复及并发读取，关闭时打断长轮询。
func TestListenAndClose(t *testing.T) {
	var reads atomic.Int32
	blocked := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	useServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/nacos/v1/auth/users/login":
			io.WriteString(w, `{"accessToken":"test-token"}`)
		case "/nacos" + listenPath:
			if reads.Load() == 1 {
				if r.FormValue("Listening-Configs") != "trial.yaml\x02VIDEOWEB_CONFIG\x02\x01" {
					t.Error("监听定位错误")
				}
				io.WriteString(w, "trial.yaml")
				return
			}
			close(blocked)
			select {
			case <-release:
			case <-r.Context().Done():
			}
		case "/nacos" + configPath:
			if r.URL.Query().Get("dataId") != "trial.yaml" || r.URL.Query().Get("accessToken") != "test-token" {
				t.Error("查询参数错误")
			}
			if reads.Add(1) == 1 {
				w.WriteHeader(404)
				io.WriteString(w, `{"code":20004}`)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": envelope(7, "recovered")})
		default:
			t.Error("意外请求")
		}
	})
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("name: local\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := new(typepb.Type)
	m, err := Open("trial", path, log.NewStdLogger(io.Discard), cfg, func(c *typepb.Type) error { return Required("name", c.Name) })
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 500 {
				snap := m.Current()
				if snap.Remote != (snap.Config.Name == "recovered") {
					t.Error("读取到不一致的版本和内容")
					return
				}
			}
		})
	}
	select {
	case <-blocked:
	case <-time.After(4 * time.Second):
		t.Fatal("未恢复监听")
	}
	wg.Wait()
	if m.Current().Revision != 7 || cfg.Name != "local" {
		t.Fatal("刷新未保留静态启动值")
	}
	m.Close()
}

// TestReadCancelled 验证已取消的读取立即释放资源。
func TestReadCancelled(t *testing.T) {
	useServer(t, func(w http.ResponseWriter, r *http.Request) { t.Error("不应发出请求") })
	src, err := fromEnv("trial")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = src.read(ctx); err == nil {
		t.Fatal("取消未生效")
	}
}
