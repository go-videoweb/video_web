package biz

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInitResourcePath(t *testing.T) {
	oldPath := resourcePath
	t.Cleanup(func() { resourcePath = oldPath })
	t.Chdir(t.TempDir())
	workingDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	absolutePath := t.TempDir()

	for _, tc := range []struct {
		name string
		path string
		want string
	}{
		{name: "default", want: filepath.Join(workingDir, "resources")},
		{name: "relative", path: "local/media", want: filepath.Join(workingDir, "local", "media")},
		{name: "absolute", path: absolutePath, want: absolutePath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := InitResourcePath(tc.path); err != nil {
				t.Fatal(err)
			}
			if resourcePath != tc.want {
				t.Fatalf("resource path = %q, want %q", resourcePath, tc.want)
			}
		})
	}
}
