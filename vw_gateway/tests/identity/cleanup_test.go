package identity

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TestAccountCleanupLifecycle 用独立测试进程验证 Fatal 后仍清理、清理失败使测试失败、注册拒绝不误删。
// 子进程的失败是预期结果；只通过无敏感信息的文件标记检查后处理状态，不转发子进程日志。
func TestAccountCleanupLifecycle(t *testing.T) {
	if mode := os.Getenv("IDENTITY_CLEANUP_CHILD"); mode != "" {
		fixture := &identityFixture{deleteError: mode == "cleanup-error"}
		if mode == "rejected" {
			fixture.registerErrors = []int32{4102}
		}
		t.Cleanup(func() {
			wantCalls := 1
			if mode == "rejected" {
				wantCalls = 0
			}
			if fixture.deleteCalls != wantCalls || (fixture.created != nil) != (mode == "cleanup-error") {
				return
			}
			if err := os.WriteFile(os.Getenv("IDENTITY_CLEANUP_MARK"), []byte("checked"), 0600); err != nil {
				t.Error("无法记录清理验证结果")
			}
		})
		suite := fixtureSuite(t, fixture)
		suite.CreateAccount(t, Registration{
			Username: "cleanup-child", Email: "child@example.invalid",
			Password: "child-password", Code: "123456",
		})
		if mode == "fatal" {
			t.Fatal("模拟业务断言失败")
		}
		return
	}
	for _, mode := range []string{"fatal", "cleanup-error", "rejected"} {
		t.Run(mode, func(t *testing.T) {
			executable, err := os.Executable()
			if err != nil {
				t.Fatal("无法定位测试进程")
			}
			mark := filepath.Join(t.TempDir(), "cleanup-result")
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, executable, "-test.run=^TestAccountCleanupLifecycle$")
			cmd.Env = append(os.Environ(), "IDENTITY_CLEANUP_CHILD="+mode, "IDENTITY_CLEANUP_MARK="+mark)
			err = cmd.Run()
			var failed *exec.ExitError
			if !errors.As(err, &failed) || failed.ExitCode() != 1 || ctx.Err() != nil {
				t.Fatal("故意失败的场景未按预期返回失败")
			}
			data, err := os.ReadFile(mark)
			if err != nil || string(data) != "checked" {
				t.Fatal("后处理状态未符合预期")
			}
		})
	}
}
