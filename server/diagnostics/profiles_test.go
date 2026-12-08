package diagnostics

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

// profile 单元测试（P-20261127-2 按编排单元重组：轮次命名文件退役，
// 函数体零改动搬运；单测仍走白盒，不加公共 API）

func TestProfileBinaryOversizeDroppedWhole(t *testing.T) {
	prev := writeProfileTo
	t.Cleanup(func() { writeProfileTo = prev })
	// 假档案写 cap+10 字节 → truncated → 整份丢弃（data=nil），不落死字节
	writeProfileTo = func(name string, w io.Writer, _ int) error {
		_, err := w.Write(bytes.Repeat([]byte{0x1f}, profileHeapMaxBytes+10))
		return err
	}
	data, written, skipped := captureBinaryProfile("heap", profileHeapMaxBytes)
	if data != nil {
		t.Fatal("oversized binary profile must be dropped WHOLE (nil data)")
	}
	if skipped == "" || !strings.Contains(skipped, "oversized") || !strings.Contains(skipped, "WHOLE") {
		t.Fatalf("skipped must explain the whole-drop policy: %q", skipped)
	}
	if written != profileHeapMaxBytes+10 {
		t.Fatalf("bytes must report the ORIGINAL written amount, got %d", written)
	}
	// 正常尺寸：整份保留
	writeProfileTo = func(name string, w io.Writer, _ int) error {
		_, err := w.Write(bytes.Repeat([]byte{0x1f}, 100))
		return err
	}
	data, written, skipped = captureBinaryProfile("heap", profileHeapMaxBytes)
	if data == nil || skipped != "" || written != 100 {
		t.Fatalf("normal-size profile must be kept: data=%d bytes=%d skipped=%q", len(data), written, skipped)
	}
}

func TestProfileGoroutineTextTruncation(t *testing.T) {
	prev := writeProfileTo
	t.Cleanup(func() { writeProfileTo = prev })
	writeProfileTo = func(name string, w io.Writer, level int) error {
		if level != 1 {
			t.Fatalf("goroutine text must use debug=1 aggregation, got %d", level)
		}
		_, err := w.Write(bytes.Repeat([]byte("g 1 [running]\n"), 100))
		return err
	}
	small := 64 // 收紧上限注入截断
	data, truncated, bytes, skipped := captureGoroutineText(small)
	if skipped != "" {
		t.Fatalf("text form must be packed even when truncated: %q", skipped)
	}
	if !truncated || len(data) != small || int64(len(data)) != bytes {
		t.Fatalf("linear truncation semantics broken: truncated=%v len=%d bytes=%d", truncated, len(data), bytes)
	}
	if !strings.Contains(string(data), "g 1 [running]") {
		t.Fatal("truncated text must keep its leading content")
	}
}

func TestCPUProfileShortDurationAndConflict(t *testing.T) {
	// 短时长注入（B1）：真实 StartCPUProfile 50ms；进程内单飞——第一张在采期间
	// 第二张 start 即 "already in use"，其 stop 转 skipped（不炸、不覆盖）
	opts := Options{CPUProfile: true, CPUProfileDuration: 50 * time.Millisecond}
	h := startCPUProfile(opts)
	if h == nil || h.startErr != "" {
		t.Fatalf("cpu profile start failed: %+v", h)
	}
	h2 := startCPUProfile(opts)
	if h2 == nil || h2.startErr == "" || !strings.Contains(h2.startErr, "in use") {
		t.Fatalf("second concurrent start must fail with 'already in use': %+v", h2)
	}
	if data2, _, skipped2, _ := h2.stop(opts.CPUProfileDuration); data2 != nil || skipped2 == "" {
		t.Fatalf("conflicting handle must be skipped: skipped=%q", skipped2)
	}
	data, bytes, skipped, window := h.stop(opts.CPUProfileDuration)
	if skipped != "" || data == nil || bytes <= 0 {
		t.Fatalf("short cpu profile must succeed: bytes=%d skipped=%q", bytes, skipped)
	}
	if window < 50*time.Millisecond || window > 2*time.Second {
		t.Fatalf("cpu window should honor the injected 50ms target: %v", window)
	}
	// CPUProfile=false → 不启动
	if h3 := startCPUProfile(Options{}); h3 != nil {
		t.Fatal("shallow/without cpu=1 must not start a cpu profile")
	}
}

func TestDeepPlanPacksProfilesShallowDoesNot(t *testing.T) {
	dir, now := fixtureDir(t)
	// deep：档案条目在包 + collection-report 逐条登记
	b, err := Plan(context.Background(), Options{
		DataDir: dir, Version: "9.9.9", Now: now, Mask: true, Deep: true,
		Runtime: &RuntimeInputs{}, // api 形态（CLI 形态 profiles 如实 skipped）
	})
	if err != nil {
		t.Fatalf("Plan(deep): %v", err)
	}
	have := map[string]Entry{}
	for _, e := range b.Manifest.Entries {
		have[e.Name] = e
	}
	for _, name := range []string{"profiles/heap", "profiles/goroutine", "profiles/block", "profiles/mutex"} {
		e, ok := have[name]
		if !ok || e.Status != StatusDerived || e.IncludedBytes <= 0 {
			t.Fatalf("deep plan must pack %s: entry=%+v", name, e)
		}
	}
	if _, packed := have["profiles/cpu"]; packed {
		t.Fatal("deep plan without cpu=1 must not invent profiles/cpu")
	}
	reported := map[string]ProbeResult{}
	for _, p := range b.Report.Probes() {
		if p.Kind == "profile" {
			reported[p.ID] = p
		}
	}
	for _, id := range []string{"profile:heap", "profile:goroutine", "profile:block", "profile:mutex"} {
		if p, ok := reported[id]; !ok || p.Status != "ok" {
			t.Fatalf("collection-report missing ok entry for %s: %+v", id, p)
		}
	}
	// shallow：一张档案都没有
	b2, err := Plan(context.Background(), Options{DataDir: dir, Version: "9.9.9", Now: now, Mask: true, Runtime: &RuntimeInputs{}})
	if err != nil {
		t.Fatalf("Plan(shallow): %v", err)
	}
	for _, e := range b2.Manifest.Entries {
		if strings.HasPrefix(e.Name, "profiles/") {
			t.Fatalf("shallow plan must contain zero profiles/* entries, got %s", e.Name)
		}
	}
	// 新契约文件恒在包
	contract := map[string]bool{}
	for _, e := range b2.Manifest.Entries {
		contract[e.Name] = true
	}
	for _, name := range []string{"state/goruntime.json", "state/routes.json"} {
		if !contract[name] {
			t.Fatalf("manifest missing %s", name)
		}
	}
	// probe 契约清单含新条目
	probe, err := Probe(Options{DataDir: dir, Version: "9.9.9", Now: now, Deep: true})
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	joined := strings.Join(probe.Derived, ",")
	for _, name := range []string{"state/goruntime.json", "state/routes.json", "profiles/heap", "profiles/block"} {
		if !strings.Contains(joined, name) {
			t.Fatalf("probe derivedFiles missing %s", name)
		}
	}
}

func TestProbeShallowNotesProfilesAreDeepOnly(t *testing.T) {
	dir, now := fixtureDir(t)
	rep, err := Probe(Options{DataDir: dir, Version: "9.9.9", Now: now})
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	found := false
	for _, n := range rep.Notes {
		if strings.Contains(n, "deep-only") {
			found = true
		}
	}
	if !found {
		t.Fatalf("shallow probe must note profiles are deep-only: %v", rep.Notes)
	}
}

func TestProfileRatesEnvSwitch(t *testing.T) {
	// installDiagProfileRates 的开关语义在 app 包；这里验证登记面三态可读
	t.Cleanup(func() {
		profileRatesConfigured.mu.Lock()
		profileRatesConfigured.installed = false
		profileRatesConfigured.mu.Unlock()
	})
	SetProfileSamplingRates(10000, 100)
	block, frac, installed := ProfileSamplingRates()
	if !installed || block != 10000 || frac != 100 {
		t.Fatalf("rate registration roundtrip broken: %d %d %v", block, frac, installed)
	}
	SetProfileSamplingRates(0, 0)
	block, frac, installed = ProfileSamplingRates()
	if !installed || block != 0 || frac != 0 {
		t.Fatalf("explicit-off registration broken: %d %d %v", block, frac, installed)
	}
}
