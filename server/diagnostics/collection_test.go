package diagnostics

import (
	"testing"
	"time"
)

// collectio 单元测试（P-20261127-2 按编排单元重组：轮次命名文件退役，
// 函数体零改动搬运；单测仍走白盒，不加公共 API）

func TestRunDeadlineTimeout(t *testing.T) {
	v, timedOut := runDeadline(time.Now().Add(20*time.Millisecond), func() int {
		time.Sleep(300 * time.Millisecond)
		return 7
	})
	if !timedOut || v != 0 {
		t.Fatalf("expected timeout with zero value, got %d timedOut=%t", v, timedOut)
	}
	// 未超时路径
	v, timedOut = runDeadline(time.Now().Add(time.Second), func() int { return 9 })
	if timedOut || v != 9 {
		t.Fatalf("expected 9, got %d timedOut=%t", v, timedOut)
	}
	// 零值 deadline = 不设限
	v, timedOut = runDeadline(time.Time{}, func() int { return 11 })
	if timedOut || v != 11 {
		t.Fatalf("zero deadline must run synchronously, got %d", v)
	}
}
