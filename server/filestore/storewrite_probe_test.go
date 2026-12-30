package filestore

import (
	"errors"
	"os"
	"testing"
	"time"
)

// 存储写延迟探针钩子测试（P-20261223-8 S5）：全部写方法的计时收口按 kind 上报，
// 失败带 failed 标记；诊断聚合面的形态由 diagnostics 包内测试钉（两包各自钉）。
func TestStoreWriteProbeRecordedByKind(t *testing.T) {
	dir := t.TempDir()
	doc := New(dir)

	type rec struct {
		kind   string
		failed bool
		ms     int64
	}
	var got []rec
	prev := storeWriteProbe
	storeWriteProbe = func(kind string, d time.Duration, failed bool) {
		got = append(got, rec{kind, failed, d.Milliseconds()})
	}
	t.Cleanup(func() { storeWriteProbe = prev })

	if err := doc.Create("settings", "k1", []byte(`{}`)); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := doc.Update("settings", "k1", []byte(`{"a":1}`)); err != nil {
		t.Fatalf("update: %v", err)
	}
	if err := doc.Patch("settings", "k1", map[string]any{"b": 2}); err != nil {
		t.Fatalf("patch: %v", err)
	}
	if err := doc.CreateBatch("settings", map[string][]byte{"k2": []byte(`{}`)}); err != nil {
		t.Fatalf("createBatch: %v", err)
	}
	if err := doc.UpdateBatch("settings", map[string][]byte{"k2": []byte(`{"x":1}`)}); err != nil {
		t.Fatalf("updateBatch: %v", err)
	}
	if err := doc.Patch("settings", "k3", map[string]any{"missing": true}); err == nil {
		t.Fatalf("patch missing must fail (not-found, no write)")
	}

	if len(got) != 5 {
		t.Fatalf("probe calls = %d, want 5 (the failed pre-write patch must not probe): %+v", len(got), got)
	}
	for _, r := range got {
		if r.kind != "settings" || r.failed {
			t.Fatalf("unexpected probe record: %+v", r)
		}
		if r.ms < 0 {
			t.Fatalf("probe duration must be recorded: %+v", r)
		}
	}

	// 失败路径：Sync 注入失败（durable kind）→ failed=true 且错误原样上抛
	syncFile = func(*os.File) error { return errors.New("injected sync failure") }
	t.Cleanup(func() { syncFile = (*os.File).Sync })
	if err := doc.Update("settings", "k1", []byte(`{"a":2}`)); err == nil {
		t.Fatal("sync failure must propagate")
	}
	last := got[len(got)-1]
	if !last.failed {
		t.Fatalf("failed write must carry failed=true: %+v", last)
	}
	if last.ms < 0 {
		t.Fatalf("duration must be recorded: %+v", last)
	}

	// 放宽档（uistate，Sync 被跳过）：即使 Sync 桩恒败也写成功——failed=false
	if err := doc.Create("uistate", "k1", []byte(`{}`)); err != nil {
		t.Fatalf("relaxed kind must not pay the injected sync failure: %v", err)
	}
	if got[len(got)-1].failed {
		t.Fatalf("relaxed write must not be marked failed: %+v", got[len(got)-1])
	}
}

// 钩子未装配（nil）时写路径零影响、零开销面
func TestStoreWriteProbeNilIsNoop(t *testing.T) {
	prev := storeWriteProbe
	storeWriteProbe = nil
	t.Cleanup(func() { storeWriteProbe = prev })
	doc := New(t.TempDir())
	if err := doc.Create("settings", "k1", []byte(`{}`)); err != nil {
		t.Fatalf("create with nil probe: %v", err)
	}
}
