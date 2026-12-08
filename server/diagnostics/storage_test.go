package diagnostics

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// storag 单元测试（P-20261127-2 按编排单元重组：轮次命名文件退役，
// 函数体零改动搬运；单测仍走白盒，不加公共 API）

func TestLargeFilesDataDirNamesNeverListed(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "data", "master-key"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "logs", "big.log"), []byte(strings.Repeat("x", 4096)), 0o644); err != nil {
		t.Fatal(err)
	}
	_, files := collectStorage(dir, nil, NewRedactor(dir, true), time.Now(), time.Time{})
	if files.DataFiles != 1 {
		t.Fatalf("data files = %d, want 1", files.DataFiles)
	}
	out := renderLargeFilesJSON(files, dir, NewRedactor(dir, true))
	if strings.Contains(out, "master-key") {
		t.Fatalf("data/ file name leaked into large-files.json:\n%s", out)
	}
	if !strings.Contains(out, "big.log") {
		t.Fatalf("normal log must be listed:\n%s", out)
	}
}
