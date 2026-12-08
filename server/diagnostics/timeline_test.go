package diagnostics

import (
	"strings"
	"testing"
	"time"
)

// timelin 单元测试（P-20261127-2 按编排单元重组：轮次命名文件退役，
// 函数体零改动搬运；单测仍走白盒，不加公共 API）

func TestInjectedSectionsSkippedWhenAbsent(t *testing.T) {
	ResetTimelineForTesting()
	t.Cleanup(ResetTimelineForTesting)
	if got := renderShareHealthJSON(nil); !strings.Contains(got, `"skipped"`) {
		t.Fatalf("absent share health must be skipped: %s", got)
	}
	if got := renderSelfProbeJSON(nil); !strings.Contains(got, "skipped") {
		t.Fatalf("absent self-probe must be skipped: %s", got)
	}
	doc := renderStallsJSON(time.Now(), nil)
	if !strings.Contains(doc, `"status": "skipped"`) {
		t.Fatalf("watchdog not started must be skipped: %s", doc)
	}
}
