package diagnostics

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 跨重启留存测试（P-20261223-8 S7）：粗环聚合纯函数 + 粗环快照/紧凑序列化 +
// 停机最终快照（豁免 tickFresh / 功能关不写 / trigger=shutdown 落盘）。

func TestAggregateCoarsePointSumsMetersKeepsGauges(t *testing.T) {
	win := make([]HostHistoryPoint, 0, coarsePerLong)
	base := time.Date(2026, 12, 24, 10, 0, 0, 0, time.Local)
	for i := 0; i < coarsePerLong; i++ {
		win = append(win, HostHistoryPoint{
			At:            base.Add(time.Duration(i) * 10 * time.Second).Format(time.RFC3339),
			LoadAvg1:      float64(i),
			DiskReadBytes: 100, DiskWriteBytes: 50,
			LogWriteMaxMS:   int64(10 + i),
			LogWriteP95MS:   int64(5 + i%3),
			LogWriteSamples: 2,
			Inflight:        i,
		})
	}
	out := aggregateCoarsePoint(win)
	// 计量面求和：100*6 / 50*6；样本数 12
	if out.DiskReadBytes != 600 || out.DiskWriteBytes != 300 || out.LogWriteSamples != 12 {
		t.Fatalf("metered fields must sum: %+v", out)
	}
	// 峰值面取窗内最大
	if out.LogWriteMaxMS != 15 || out.LogWriteP95MS != 7 {
		t.Fatalf("peak fields must take window max: %+v", out)
	}
	// 状态面取窗内最后一点
	if out.LoadAvg1 != 5 || out.Inflight != 5 || out.At != win[5].At {
		t.Fatalf("gauge fields must take last point: %+v", out)
	}
}

// 60s 聚合窗跨越基线点（首点无前值）：warmup 标记如实继承
func TestAggregateCoarsePointInheritsWarmup(t *testing.T) {
	win := []HostHistoryPoint{{BaselineWarmup: true, ProcessCPUWarmup: true}, {}, {}, {}, {}, {}}
	out := aggregateCoarsePoint(win)
	if !out.BaselineWarmup || !out.ProcessCPUWarmup {
		t.Fatalf("warmup must be inherited: %+v", out)
	}
}

func TestHostHistoryLongSnapshotSkippedWhenNotStarted(t *testing.T) {
	StopHostHistory() // 确保未启动
	doc := HostHistoryLongSnapshot()
	if doc.Status != "skipped" || doc.Reason == "" {
		t.Fatalf("not-started must be skipped with reason: %+v", doc)
	}
	_, _, _, pts, ok := HostHistoryLongCompact()
	if ok || pts != nil {
		t.Fatalf("compact must report not-ok when not started")
	}
}

// 停机最终快照：豁免 tickFresh（watchdog 停着/新鲜度过期照样写）；
// trigger=shutdown；功能关（周期 0）不写
func TestWriteShutdownSnapshot(t *testing.T) {
	dir := t.TempDir()
	seedWatchdog(t, time.Now().Add(-time.Hour), nil) // lastTick 一小时前——新鲜度闸必拒
	seedPeriodProvider(t, 6)                         // 功能开
	s := newTestSnapper(t, dir, time.Now)
	autoSnapState.mu.Lock()
	prev := autoSnapState.s
	autoSnapState.s = s
	autoSnapState.mu.Unlock()
	t.Cleanup(func() {
		autoSnapState.mu.Lock()
		autoSnapState.s = prev
		autoSnapState.mu.Unlock()
	})

	WriteShutdownSnapshot()

	entries, err := os.ReadDir(AutoSnapshotDir(dir))
	if err != nil || len(entries) == 0 {
		t.Fatalf("shutdown snapshot must land on disk even with a stale watchdog (tickFresh exempt): err=%v n=%d", err, len(entries))
	}
	data, err := os.ReadFile(filepath.Join(AutoSnapshotDir(dir), entries[0].Name()))
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	if !strings.Contains(string(data), `"trigger": "shutdown"`) {
		t.Fatalf("snapshot trigger must be shutdown:\n%s", string(data)[:200])
	}
	if !strings.Contains(string(data), `"hostHistoryLong"`) {
		t.Fatalf("snapshot must carry the coarse host-history segment:\n%s", string(data)[:400])
	}
	// 粗环段是紧凑 JSON 数组（无缩进换行）——可反解析回 HostHistoryPoint
	var hdr struct {
		Evidence struct {
			HostHistoryLong struct {
				Status string          `json:"status"`
				Count  int             `json:"count"`
				Points json.RawMessage `json:"points"`
			} `json:"hostHistoryLong"`
		} `json:"evidence"`
	}
	if err := json.Unmarshal(data, &hdr); err != nil {
		t.Fatalf("snapshot not parseable: %v", err)
	}
	long := hdr.Evidence.HostHistoryLong
	if long.Status != "skipped" { // 本测试没起采样器——粗环段如实 skipped
		t.Fatalf("coarse segment must be skipped without the sampler: %+v", long)
	}
}

func TestWriteShutdownSnapshotDisabledDoesNothing(t *testing.T) {
	dir := t.TempDir()
	seedWatchdog(t, time.Now(), nil)
	seedPeriodProvider(t, 0) // 功能关
	s := newTestSnapper(t, dir, time.Now)
	autoSnapState.mu.Lock()
	prev := autoSnapState.s
	autoSnapState.s = s
	autoSnapState.mu.Unlock()
	t.Cleanup(func() {
		autoSnapState.mu.Lock()
		autoSnapState.s = prev
		autoSnapState.mu.Unlock()
	})

	WriteShutdownSnapshot()

	entries, _ := os.ReadDir(AutoSnapshotDir(dir))
	if len(entries) != 0 {
		t.Fatalf("feature-off must not write: %d entries", len(entries))
	}
}

// ── S1b 日志写盘区间统计 ─────────────────────────────────────────────────

// LogWriteMaxMS/P95/Samples 变区间值：首点（无区间）缺席；慢样本落窗即计入，
// 窗外样本不计
func TestHostHistorySampleLogWriteInterval(t *testing.T) {
	resetLogWriteForTesting()
	t.Cleanup(resetLogWriteForTesting)
	StopHostHistory()
	hostHistoryState.mu.Lock()
	prev := hostHistoryState.h
	h := &hostHistory{stop: make(chan struct{}), done: make(chan struct{})}
	hostHistoryState.h = h
	hostHistoryState.mu.Unlock()
	t.Cleanup(func() {
		hostHistoryState.mu.Lock()
		hostHistoryState.h = prev
		hostHistoryState.mu.Unlock()
	})

	h.sample(time.Now()) // 首点：无区间语义，三字段缺席
	h.mu.Lock()
	first := h.pts[len(h.pts)-1]
	h.mu.Unlock()
	if first.LogWriteMaxMS != 0 || first.LogWriteP95MS != 0 || first.LogWriteSamples != 0 {
		t.Fatalf("first point must carry no interval fields: %+v", first)
	}

	// 窗内一条慢样本（20+5=25ms）与窗外（时间戳早于窗起点）一条
	RecordLogWrite(20*time.Millisecond, 5*time.Millisecond)
	logWriteStats.mu.Lock()
	old := LogWriteSample{At: "1970-01-01T00:00:00Z", AtUnixMS: 0, WaitMS: 500, WriteMS: 500}
	logWriteStats.slow = append(logWriteStats.slow, old)
	logWriteStats.mu.Unlock()
	h.sample(time.Now().Add(10 * time.Second))
	h.mu.Lock()
	second := h.pts[len(h.pts)-1]
	h.mu.Unlock()
	if second.LogWriteMaxMS != 25 || second.LogWriteP95MS != 25 || second.LogWriteSamples != 1 {
		t.Fatalf("interval fields wrong: %+v (want max=25 p95=25 samples=1)", second)
	}
}

// LogWriteIntervalStats 纯函数面：零 since=无区间；p95/max 排序口径
func TestLogWriteIntervalStats(t *testing.T) {
	resetLogWriteForTesting()
	t.Cleanup(resetLogWriteForTesting)
	if maxMS, p95, n := LogWriteIntervalStats(time.Time{}); maxMS != 0 || p95 != 0 || n != 0 {
		t.Fatalf("zero since must be no-interval: %d %d %d", maxMS, p95, n)
	}
	now := time.Now()
	RecordLogWrite(100*time.Millisecond, 0) // 100
	RecordLogWrite(10*time.Millisecond, 0)  // 10
	RecordLogWrite(30*time.Millisecond, 0)  // 30
	maxMS, p95, n := LogWriteIntervalStats(now.Add(-time.Minute))
	if n != 3 || maxMS != 100 {
		t.Fatalf("stats = %d %d %d, want max 100 n 3", maxMS, p95, n)
	}
	if p95 != 100 { // 3 样本的 95 分位落最高值（最近邻索引口径）
		t.Fatalf("p95 = %d, want 100", p95)
	}
}
