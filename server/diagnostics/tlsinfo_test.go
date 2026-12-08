package diagnostics

import (
	"strings"
	"testing"
)

// tlsinf 单元测试（P-20261127-2 按编排单元重组：轮次命名文件退役，
// 函数体零改动搬运；单测仍走白盒，不加公共 API）

func TestMissingIPs(t *testing.T) {
	got := missingIPs([]string{"10.0.0.5", "10.0.0.6", "192.168.1.9"}, []string{"10.0.0.5", "127.0.0.1"})
	if strings.Join(got, ",") != "10.0.0.6,192.168.1.9" {
		t.Fatalf("missingIPs = %v", got)
	}
	if missingIPs(nil, []string{"1.1.1.1"}) != nil {
		t.Fatal("no SAN -> nil, not a flood of false 'missing' entries")
	}
}
