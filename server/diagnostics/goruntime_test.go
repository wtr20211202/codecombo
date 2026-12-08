package diagnostics

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// goruntim 单元测试（P-20261127-2 按编排单元重组：轮次命名文件退役，
// 函数体零改动搬运；单测仍走白盒，不加公共 API）

// P-20261126-3 契约：goruntime 快照/趋势环封顶滚动/CLI scope、进程自观测
// tracker 差分与 warmup、档案 oversized 整份丢弃与 goroutine 文本截断、CPU
// 短时长采样、routes 排序/WS 剔除/小时桶过期/sentinel 归一/隐私面、采样率开关

func TestGoRuntimeSnapshotShape(t *testing.T) {
	doc := GoRuntimeSnapshot("api")
	if doc.Status != "ok" || doc.Scope != "service-process" {
		t.Fatalf("status=%q scope=%q, want ok/service-process", doc.Status, doc.Scope)
	}
	if doc.GoVersion == "" || doc.GOMAXPROCS <= 0 || doc.NumGoroutine <= 0 {
		t.Fatalf("snapshot baseline fields empty: goVersion=%q gomaxprocs=%d numGoroutine=%d", doc.GoVersion, doc.GOMAXPROCS, doc.NumGoroutine)
	}
	if doc.HeapAllocBytes <= 0 || doc.SysBytes <= 0 {
		t.Fatalf("memstats look empty: heapAlloc=%d sys=%d", doc.HeapAllocBytes, doc.SysBytes)
	}
	if doc.NumGC == 0 && doc.PauseTotalMS != 0 {
		t.Fatal("pauseTotal must be 0 when NumGC=0")
	}
	// 未启动采样器 → 趋势段 skipped（理由如实，不是静默空环）
	if doc.Trend.Status != "skipped" || doc.Trend.Reason == "" {
		t.Fatalf("trend must be skipped with reason when sampler not started: %+v", doc.Trend)
	}
	// 采样率登记（未安装=false；安装后可读）
	if _, _, installed := ProfileSamplingRates(); installed {
		t.Fatal("rates must not be installed before SetProfileSamplingRates")
	}
	SetProfileSamplingRates(10000, 100)
	t.Cleanup(func() { SetProfileSamplingRates(0, 0) })
	doc2 := GoRuntimeSnapshot("api")
	if !doc2.ProfileRatesInstalled || doc2.BlockProfileRate != 10000 || doc2.MutexProfileFraction != 100 {
		t.Fatalf("rate registration not visible in snapshot: %+v", doc2)
	}
}

func TestGoRuntimeTrendRingCapAndRoll(t *testing.T) {
	s := &goRuntimeSampler{}
	for i := 0; i < goRuntimeCapacity+5; i++ {
		s.record(time.Now())
	}
	s.mu.Lock()
	n := len(s.pts)
	first := s.pts[0]
	s.mu.Unlock()
	if n != goRuntimeCapacity {
		t.Fatalf("ring size = %d, want %d (capped)", n, goRuntimeCapacity)
	}
	if first.BaselineWarmup {
		t.Fatal("first point must have been rolled out (only the oldest point is baselineWarmup)")
	}
	// 每 point 都要有时间戳与 goroutine 数
	if first.NumGoroutine <= 0 || first.At == "" {
		t.Fatalf("point shape broken: %+v", first)
	}
}

func TestGoRuntimeLifecycleStartStop(t *testing.T) {
	// 真实 Start/Stop：启动即采首点（立刻导出也有首点，hosthistory 同款）；
	// 幂等；stop 后快照回 skipped
	ResetGoRuntimeForTesting()
	t.Cleanup(ResetGoRuntimeForTesting)
	StartGoRuntime()
	StartGoRuntime() // 幂等
	doc := GoRuntimeSnapshot("api")
	if doc.Trend.Status != "ok" || doc.Trend.Count < 1 {
		t.Fatalf("started sampler must have at least the boot point: %+v", doc.Trend)
	}
	if doc.Trend.Points[0].NumGoroutine <= 0 {
		t.Fatalf("boot point shape broken: %+v", doc.Trend.Points[0])
	}
	StopGoRuntime()
	StopGoRuntime() // 幂等
	doc2 := GoRuntimeSnapshot("api")
	if doc2.Trend.Status != "skipped" {
		t.Fatalf("stopped sampler must report skipped trend: %+v", doc2.Trend)
	}
}

func TestGoRuntimeCLIScopeDisclosure(t *testing.T) {
	doc := GoRuntimeSnapshot("cli")
	if doc.Status != "skipped" || doc.Scope != "collector-process" {
		t.Fatalf("cli snapshot must be skipped with collector-process scope: %+v", doc)
	}
	if doc.Trend.Status != "skipped" {
		t.Fatalf("cli trend must be skipped: %+v", doc.Trend)
	}
	if !strings.Contains(doc.Reason, "COLLECTOR") {
		t.Fatalf("cli reason must disclose the scope trap: %q", doc.Reason)
	}
	// JSON 渲染不炸（CLI 包内该文件仍存在——缺席即证据的对面：有文件、有说明）
	if out := renderGoRuntimeJSON("cli"); !strings.Contains(out, "collector-process") {
		t.Fatalf("rendered goruntime.json missing scope: %s", out)
	}
}

func TestGoruntimeJSONNeverCarriesFreeText(t *testing.T) {
	out := renderGoRuntimeJSON("api")
	var doc map[string]any
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("goruntime.json invalid JSON: %v", err)
	}
	// 红线：无路径/无 argv/env 面（快照只有计数与枚举）
	for _, banned := range []string{"dataDir", "argv", "env", "CC_DATA_DIR"} {
		if _, ok := doc[banned]; ok {
			t.Fatalf("goruntime.json must not carry %s", banned)
		}
	}
}
