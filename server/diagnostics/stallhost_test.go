package diagnostics

import (
	"strings"
	"testing"
	"time"
)

// 停顿后宿主现场补采测试（P-20261223-8 S2）：白盒——captureStallContext 直驱
// （不跑真 ticker），补采函数/等待窗/预算全部注入压缩。

func withStallCaptureStubs(t *testing.T, fn func() *StallHostSnapshot, settle time.Duration, budget time.Duration) {
	t.Helper()
	origFn, origSettle, origBudget := stallHostCaptureFn, stallOverlapSettleVar, stallCaptureBudget
	stallHostCaptureFn, stallOverlapSettleVar, stallCaptureBudget = fn, settle, budget
	t.Cleanup(func() {
		stallHostCaptureFn, stallOverlapSettleVar, stallCaptureBudget = origFn, origSettle, origBudget
	})
}

func resetRingOnly(t *testing.T) {
	t.Helper()
	requestRing.mu.Lock()
	requestRing.buf = requestRing.buf[:0]
	requestRing.dropped = 0
	requestRing.mu.Unlock()
	t.Cleanup(func() {
		requestRing.mu.Lock()
		requestRing.buf = requestRing.buf[:0]
		requestRing.dropped = 0
		requestRing.mu.Unlock()
	})
}

// 回填挂进最后一条 stall：Host 现场 + settle 后请求环重叠摘要都落环
func TestCaptureStallContextFillsHostAndOverlap(t *testing.T) {
	withStallCaptureStubs(t, func() *StallHostSnapshot {
		return &StallHostSnapshot{LoadAvg1: 1.5, PressureIO10: 22.5, ProcState: "S"}
	}, time.Millisecond, 100*time.Millisecond)
	resetRingOnly(t)

	winStart := time.Date(2026, 12, 24, 10, 0, 0, 0, time.Local)
	winEnd := winStart.Add(12 * time.Second)
	// 环内两条：一条窗口重叠（慢请求），一条在窗口之前（不应计入）
	RecordRequest(RequestRecord{
		StartedAt:   winStart.Add(2 * time.Second).Format(requestTimeLayout),
		CompletedAt: winEnd.Add(3 * time.Second).Format(requestTimeLayout),
		DurationMS:  13000, Route: "/api/ui-state", Status: 200,
	})
	RecordRequest(RequestRecord{
		StartedAt:   winStart.Add(-10 * time.Second).Format(requestTimeLayout),
		CompletedAt: winStart.Add(-5 * time.Second).Format(requestTimeLayout),
		DurationMS:  5000, Route: "/api/other", Status: 200,
	})

	w := &watchdog{}
	rec := StallRecord{
		StartedAt: winStart.Format(requestTimeLayout),
		EndedAt:   winEnd.Format(requestTimeLayout),
		Suspect:   "stall", DurationMS: 12000, MonoDeltaMS: 11900,
	}
	w.stalls = append(w.stalls, rec)
	w.captureStallContext(rec, winStart, winEnd)

	got := w.stalls[len(w.stalls)-1]
	if got.Host == nil || got.Host.PressureIO10 != 22.5 || got.Host.LoadAvg1 != 1.5 {
		t.Fatalf("host snapshot not backfilled: %+v", got.Host)
	}
	if got.Overlap == nil || got.Overlap.Count != 1 || got.Overlap.MaxDurationMS != 13000 {
		t.Fatalf("overlap summary wrong: %+v", got.Overlap)
	}
	if len(got.Overlap.Routes) != 1 || got.Overlap.Routes[0] != "/api/ui-state" {
		t.Fatalf("overlap routes wrong: %+v", got.Overlap.Routes)
	}
}

// 记录被挤出环（settle 窗内来了 ≥32 条新 stall）：回填按 StartedAt 复核放弃，
// 绝不错挂到别条记录上
func TestCaptureStallContextGivesUpWhenRecordEvicted(t *testing.T) {
	withStallCaptureStubs(t, func() *StallHostSnapshot {
		return &StallHostSnapshot{LoadAvg1: 9}
	}, time.Millisecond, 100*time.Millisecond)
	w := &watchdog{}
	rec := StallRecord{StartedAt: "2026-12-24T10:00:00+08:00", Suspect: "stall"}
	w.stalls = append(w.stalls, rec)
	// 模拟回填发生前本条已被覆盖式挤出（最后一条已是别的记录）
	other := StallRecord{StartedAt: "2026-12-24T10:05:00+08:00", Suspect: "stall"}
	w.stalls[0] = other

	w.captureStallContext(rec, time.Now().Add(-time.Minute), time.Now())
	if w.stalls[0].Host != nil || w.stalls[0].Overlap != nil {
		t.Fatalf("backfill must not land on a different record: %+v", w.stalls[0])
	}
}

// 500ms 预算耗尽：返回带 CaptureFailed 的占位快照（采不到也是证据）
func TestCaptureStallHostSnapshotBudgetExceeded(t *testing.T) {
	withStallCaptureStubs(t, func() *StallHostSnapshot {
		time.Sleep(50 * time.Millisecond)
		return &StallHostSnapshot{LoadAvg1: 1}
	}, time.Millisecond, 10*time.Millisecond)

	snap, err := captureStallHostSnapshot()
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if snap == nil || snap.CaptureFailed == "" {
		t.Fatalf("budget exhaustion must produce a captureFailed placeholder, got %+v", snap)
	}
	if snap.LoadAvg1 != 0 {
		t.Fatalf("partial fields from the timed-out capture must not leak: %+v", snap)
	}
}

// 非 Linux 平台：补采如实注明缺席缘由（captureFailed 非空、字段零值）。
// linux 平台真实现成功返回现场（captureFailed 空、warmup 注记），同样断言
func TestStallHostCapturePlatformContract(t *testing.T) {
	snap := stallHostCapturePlatform()
	if snap == nil {
		t.Fatal("platform capture must always return a snapshot (never nil)")
	}
	if runtimeGOOS() == "linux" {
		if snap.CaptureFailed != "" {
			t.Fatalf("linux capture must succeed on a healthy /proc host (or fail with reason — but never a bare zero snapshot): %+v", snap)
		}
		return
	}
	if snap.CaptureFailed == "" {
		t.Fatalf("platform without /proc must state so in captureFailed: %+v", snap)
	}
}

// 归类提示：suspend / stall+IO 压力 / stall+在途多 / 默认 四分支
func TestStallHintBranches(t *testing.T) {
	suspend := StallRecord{Suspect: "suspend"}
	if h := stallHint(suspend); !strings.Contains(h, "host/VM-level") {
		t.Fatalf("suspend hint missing host/VM classification: %q", h)
	}
	ioStall := StallRecord{Suspect: "stall", InflightAtEnd: 0, Host: &StallHostSnapshot{PressureIO10: 42}}
	if h := stallHint(ioStall); !strings.Contains(h, "IO pressure") || !strings.Contains(h, "host/VM-level") {
		t.Fatalf("io-pressure stall hint wrong: %q", h)
	}
	busyStall := StallRecord{Suspect: "stall", InflightAtEnd: 7, Host: &StallHostSnapshot{PressureIO10: 1}}
	if h := stallHint(busyStall); !strings.Contains(h, "goroutine dump") {
		t.Fatalf("inflight stall hint wrong: %q", h)
	}
	dState := StallRecord{Suspect: "stall", InflightAtEnd: 1, Host: &StallHostSnapshot{PressureIO10: 1, ProcState: "D (uninterruptible sleep)"}}
	if h := stallHint(dState); !strings.Contains(h, "D = uninterruptible") {
		t.Fatalf("proc-state hint wrong: %q", h)
	}
	def := StallRecord{Suspect: "stall", InflightAtEnd: 1, Host: &StallHostSnapshot{PressureIO10: 1, ProcState: "S (sleeping)"}}
	if h := stallHint(def); !strings.Contains(h, "host-history.json") {
		t.Fatalf("default hint wrong: %q", h)
	}
}

// stalls.txt 逐条带提示行与 overlap 摘要行
func TestRenderStallsFileCarriesHintAndOverlap(t *testing.T) {
	seedFreshWatchdog(t, StallRecord{
		StartedAt: "2026-12-24T10:00:00+08:00", EndedAt: "2026-12-24T10:00:12+08:00",
		DurationMS: 12000, MonoDeltaMS: 11900, Suspect: "suspend",
		Host:    &StallHostSnapshot{PressureIO10: 1, ProcState: "S"},
		Overlap: &StallOverlapSummary{Count: 2, MaxDurationMS: 15000, Routes: []string{"/api/a", "/api/b"}, SampledAt: "2026-12-24T10:00:14+08:00"},
	})
	text := (&analyzer{red: NewRedactor(t.TempDir(), true)}).renderStallsFile(time.Now(), NewRedactor(t.TempDir(), true))
	if !strings.Contains(text, "hint: wall clock advanced") {
		t.Fatalf("stalls.txt missing classification hint:\n%s", text)
	}
	if !strings.Contains(text, "overlap: 2 request(s)") || !strings.Contains(text, "/api/a") {
		t.Fatalf("stalls.txt missing overlap line:\n%s", text)
	}
	// stallsDoc 计数面
	doc := stallsDocOf(time.Now())
	if doc.StallOverlaps != 1 {
		t.Fatalf("stallsDoc.stallOverlaps = %d, want 1", doc.StallOverlaps)
	}
}
