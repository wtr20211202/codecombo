package filestore

// 放宽持久档单测（P-20261223-4）：uistate/uisnap 写入跳过 fsync（崩溃丢最近
// 一次保存符合布局现场预期），其余 kind 每次 rename 前 fsync 不变。断言口径：
// ① 放宽清单恰为两 kind（钉子测试——新增放宽必须有意识登记）；
// ② 经 DocumentStore 全部写方法逐个对拍：放宽 kind 0 次 Sync、其它 kind 每次
//   atomicWrite 恰 1 次；
// ③ 写失败路径与放宽档无关：Sync 失败仍删 tmp、不 rename；放宽 kind 的 Sync
//   被跳过、桩即使会失败也写成功——「放宽只动 Sync 的有无，不动错误路径」。
// syncFile 桩仅注入 (*os.File).Sync 位点（filestore 内唯一 fsync）；f.Write
// 位点不可注入，其失败分支与 Sync 失败分支共享同一清理形态（Close+删 tmp+
// 返回 err），由 Sync 失败用例代钉。本文件为包内测试（需触 unexported 桩），
// 与外部 filestore_test 套件（conformance/quarantine）互补。

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"codecombo/server/store"
)

// installSyncStub 把 syncFile 换成记录+委托桩，返回指向已 Sync 文件名切片的
// 指针；t.Cleanup 还原。包内测试串行执行（未用 t.Parallel），无桩竞态
func installSyncStub(t *testing.T, delegate func(*os.File) error) *[]string {
	t.Helper()
	synced := &[]string{}
	prev := syncFile
	syncFile = func(f *os.File) error {
		*synced = append(*synced, f.Name())
		return delegate(f)
	}
	t.Cleanup(func() { syncFile = prev })
	return synced
}

// TestRelaxedDurabilityKindsNail 钉子测试：放宽档恰为 uistate/uisnap——
// 布局现场两 kind（前端 500ms 防抖 / 2s 防抖+60s 心跳高频覆写，崩溃后回默认）。
// 新增 kind 入 relaxedDurabilityKinds 必须改本测试=有意识地登记，防顺手扩散
func TestRelaxedDurabilityKindsNail(t *testing.T) {
	want := []string{"uistate", "uisnap"}
	if len(relaxedDurabilityKinds) != len(want) {
		t.Fatalf("relaxedDurabilityKinds must be exactly %v (新增放宽 kind 须改本测试登记), got %v", want, relaxedDurabilityKinds)
	}
	for _, k := range want {
		if !relaxedDurabilityKinds[k] {
			t.Fatalf("kind %q must stay in relaxedDurabilityKinds", k)
		}
	}
}

// writeAllOps 对某 kind 依次执行全部写方法各一次（每方法恰好一次 atomicWrite），
// 返回 atomicWrite 次数：Create/Update/Patch/Upsert(建)/Upsert(覆)/单批×2/双批×2 = 11
func writeAllOps(t *testing.T, s store.DocumentStore, kind string) int {
	t.Helper()
	const payload = `{"v":1}`
	steps := []struct {
		name string
		run  func() error
	}{
		{"Create", func() error { return s.Create(kind, "a", []byte(payload)) }},
		{"Update", func() error { return s.Update(kind, "a", []byte(payload)) }},
		{"Patch", func() error { return s.Patch(kind, "a", map[string]any{"p": 1}) }},
		{"Upsert-create", func() error { return s.Upsert(kind, "b", []byte(payload)) }},
		{"Upsert-update", func() error { return s.Upsert(kind, "a", []byte(payload)) }},
		{"CreateBatch", func() error {
			return s.CreateBatch(kind, map[string][]byte{"c": []byte(payload), "d": []byte(payload)})
		}},
		{"UpdateBatch", func() error {
			return s.UpdateBatch(kind, map[string][]byte{"c": []byte(payload), "d": []byte(payload)})
		}},
		{"PatchBatch", func() error {
			return s.PatchBatch(kind, map[string]map[string]any{"a": {"q": 2}, "c": {"q": 2}})
		}},
	}
	for _, st := range steps {
		if err := st.run(); err != nil {
			t.Fatalf("%s %s: %v", kind, st.name, err)
		}
	}
	return 11 // 5×单条 + CreateBatch×2 + UpdateBatch×2 + PatchBatch×2
}

// TestSyncCountByKind 全写方法逐个对拍：放宽 kind 0 次 Sync，其它 kind 每次
// atomicWrite 恰 1 次（credentials 为持久档代表——凭据 kind 不在放宽清单）
func TestSyncCountByKind(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	synced := installSyncStub(t, func(f *os.File) error { return nil })

	// 放宽档：11 次 atomicWrite，0 次 Sync
	if n := writeAllOps(t, s, "uistate"); n != 11 {
		t.Fatalf("uistate ops: want 11 writes, got %d", n)
	}
	if len(*synced) != 0 {
		t.Fatalf("relaxed kind must skip Sync entirely, got %d: %v", len(*synced), *synced)
	}

	// 持久档：11 次 atomicWrite，恰 11 次 Sync（每次写一个）
	*synced = nil
	if n := writeAllOps(t, s, "credentials"); n != 11 {
		t.Fatalf("credentials ops: want 11 writes, got %d", n)
	}
	if len(*synced) != 11 {
		t.Fatalf("durable kind must Sync once per write, want 11 got %d: %v", len(*synced), *synced)
	}
	// Sync 位点必须打在 tmp 文件上（rename 前的 tmp fsync 语义）
	for _, name := range *synced {
		if filepath.Ext(name) != ".tmp" {
			t.Fatalf("Sync must target the tmp file before rename, got %q", name)
		}
	}
}

// TestSyncFailurePathUnchanged 写失败路径不变（filestore atomicWrite 清理分支）：
// 持久档 Sync 失败 → 错误上抛、tmp 已删、目标不 rename；放宽档 Sync 被跳过，
// 桩即使注定失败也写成功——放宽只动 Sync 的有无，不动错误路径
func TestSyncFailurePathUnchanged(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	installSyncStub(t, func(f *os.File) error { return errors.New("sync stub failure") })

	kindDir := filepath.Join(dir, "data", "credentials")
	if err := s.Create("credentials", "k", []byte(`{"v":1}`)); err == nil {
		t.Fatal("durable write must fail when Sync fails")
	}
	if _, err := os.Stat(filepath.Join(kindDir, "k.json.tmp")); !os.IsNotExist(err) {
		t.Fatalf("tmp must be removed on Sync failure, stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(kindDir, "k.json")); !os.IsNotExist(err) {
		t.Fatalf("target must not appear on Sync failure, stat err=%v", err)
	}

	// 放宽档：Sync 不在路径上，桩失败不可达——写入照常 rename 落位
	if err := s.Create("uistate", "default", []byte(`{"ns":1}`)); err != nil {
		t.Fatalf("relaxed write must ignore would-fail Sync, got %v", err)
	}
	if got, err := s.Get("uistate", "default"); err != nil || string(got) != `{"ns":1}` {
		t.Fatalf("relaxed read-back: %q, %v", got, err)
	}
}
