package conf

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-kratos/kratos/v2/log"
	"util/remoteconfig"
)

// TestPublishedBootstrap 用单节点模板模拟初始化 Job 的发布内容，校验真实入口和配置字段。
func TestPublishedBootstrap(t *testing.T) {
	files, err := filepath.Glob("../../../deploy/k8s/single-node/config/*-async_service.example.yaml")
	if err != nil || len(files) != 1 {
		t.Fatal("服务配置模板缺失", err)
	}
	example, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	content := strings.ReplaceAll(string(example), "CHANGE_ME_", "test_")
	doc := "schema_version: 1\nrevision: 1\nconfig:\n  " + strings.ReplaceAll(content, "\n", "\n  ")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/nacos/v1/auth/users/login":
			io.WriteString(w, `{"accessToken":"test-token"}`)
		case "/nacos/v2/cs/config":
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": doc})
		default:
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer srv.Close()
	t.Setenv("VIDEOWEB_CONFIG_MODE", "nacos")
	t.Setenv("NACOS_CONFIG_ADDRESS", strings.TrimPrefix(srv.URL, "http://"))
	t.Setenv("NACOS_CONFIG_DATA_ID", "async_service.yaml")
	t.Setenv("NACOS_CONFIG_NAMESPACE_ID", "public")
	t.Setenv("NACOS_CONFIG_GROUP", "VIDEOWEB_CONFIG")
	t.Setenv("NACOS_CONFIG_TIMEOUT", "3s")
	t.Setenv("NACOS_USERNAME", "test")
	t.Setenv("NACOS_PASSWORD", "test")
	var bc Bootstrap
	m, err := remoteconfig.Open("async_service", "missing.yaml", log.NewStdLogger(io.Discard), &bc, Validate)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if m.Current().Revision != 1 {
		t.Fatal("未载入远程初始版本")
	}
	bc.Registry = nil
	if Validate(&bc) == nil {
		t.Fatal("缺少注册配置时仍通过校验")
	}
}
