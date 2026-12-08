package diagnostics

import (
	"strings"
	"testing"
	"time"
)

// reqrin 单元测试（P-20261127-2 按编排单元重组：轮次命名文件退役，
// 函数体零改动搬运；单测仍走白盒，不加公共 API）

// P-20261124-1 契约：请求环阈值/时间线解析/签名去重/大文件红线/注入面缺席语义

func TestRequestRingOnlyKeepsSlowErrorPanic(t *testing.T) {
	ResetTimelineForTesting()
	t.Cleanup(ResetTimelineForTesting)
	// 快请求被丢弃
	RecordRequest(RequestRecord{Route: "/api/fast", DurationMS: 10, Status: 200})
	if got := RequestsSnapshot(); len(got) != 0 {
		t.Fatalf("fast request must not enter the ring: %+v", got)
	}
	// 慢 / 5xx / panic 三种都入环
	RecordRequest(RequestRecord{Route: "/api/slow", DurationMS: 1500, Status: 200})
	RecordRequest(RequestRecord{Route: "/api/err", DurationMS: 5, Status: 503})
	RecordRequest(RequestRecord{Route: "/api/panic", DurationMS: 5, Status: 500, Panic: true})
	if got := RequestsSnapshot(); len(got) != 3 {
		t.Fatalf("ring size = %d, want 3", len(got))
	}
	// 容量覆盖式：超过 200 只留最新
	for i := 0; i < requestRingCapacity+5; i++ {
		RecordRequest(RequestRecord{Route: "/api/x", DurationMS: 1001, Status: 200})
	}
	got := RequestsSnapshot()
	if len(got) != requestRingCapacity {
		t.Fatalf("ring size = %d, want %d", len(got), requestRingCapacity)
	}
	if doc := renderRequestsJSON(time.Now(), nil); strings.Contains(doc, "query=") || strings.Contains(doc, "body=") {
		t.Fatal("requests.json must never carry query/body fields")
	}
}
