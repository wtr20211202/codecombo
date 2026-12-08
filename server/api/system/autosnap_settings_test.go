package system

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"codecombo/server/config"
	"codecombo/server/diagnostics"
	filestore "codecombo/server/filestore"
	"codecombo/server/store"

	"github.com/gin-gonic/gin"
)

// 诊断自动快照 settings/端点面测试（P-20261127-6）：PUT 有效档 + 0=关 +
// 越界 400 + GET 回读；auto-snapshots 清单/latest 双端点在
// 「无目录 / 有效快照 / 坏文件」三形态下的读方容错（absent+reason，绝不 500）

func setupAutoSnapRouter(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	// GetSettings/UpdateSettings 走 store（approvalrules_test 同款最小装配）
	ds := filestore.New(t.TempDir())
	store.SetDefault(store.New(ds))
	t.Cleanup(func() { store.SetDefault(nil) })
	r := gin.New()
	r.GET("/api/settings", GetSettings)
	r.PUT("/api/settings", UpdateSettings)
	r.GET("/api/system/diagnostics/auto-snapshots", DiagnosticsAutoSnapshots)
	r.GET("/api/system/diagnostics/auto-snapshots/latest", DiagnosticsAutoSnapshotLatest)
	return r
}

func TestUpdateSettings_AgentDiagAutoSnapshotMin(t *testing.T) {
	r := setupAutoSnapRouter(t)

	// 缺省回读 = 默认开 6h（行为变化已声明）
	w := doSettingReq(t, r, http.MethodGet, "/api/settings", "")
	var def struct {
		Data struct {
			Min int `json:"agentDiagAutoSnapshotMin"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &def); err != nil {
		t.Fatal(err)
	}
	if def.Data.Min != config.DefaultAgentDiagAutoSnapshotMin {
		t.Fatalf("default = %d, want %d", def.Data.Min, config.DefaultAgentDiagAutoSnapshotMin)
	}

	// 有效档保存 + 回读
	w = doSettingReq(t, r, http.MethodPut, "/api/settings", `{"agentDiagAutoSnapshotMin":120}`)
	if w.Code != http.StatusOK {
		t.Fatalf("save 120 status = %d, body=%s", w.Code, w.Body.String())
	}
	w = doSettingReq(t, r, http.MethodGet, "/api/settings", "")
	var got struct {
		Data struct {
			Min int `json:"agentDiagAutoSnapshotMin"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Data.Min != 120 {
		t.Fatalf("agentDiagAutoSnapshotMin = %d, want 120", got.Data.Min)
	}

	// 显式关闭（0）合法
	w = doSettingReq(t, r, http.MethodPut, "/api/settings", `{"agentDiagAutoSnapshotMin":0}`)
	if w.Code != http.StatusOK {
		t.Fatalf("save 0 status = %d", w.Code)
	}

	// 越界拒绝：负数与超上限
	for _, bad := range []int{-1, config.MaxAgentDiagAutoSnapshotMin + 1} {
		w = doSettingReq(t, r, http.MethodPut, "/api/settings",
			`{"agentDiagAutoSnapshotMin":`+strconv.Itoa(bad)+`}`)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("save %d status = %d, want 400", bad, w.Code)
		}
	}
}

func TestDiagnosticsAutoSnapshotEndpoints(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CC_DATA_DIR", dir)
	r := setupAutoSnapRouter(t)

	// 形态一：目录不存在（新装/刚开启/功能关）——清单缺席+缘由，latest 404 JSON
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/system/diagnostics/auto-snapshots", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("list status = %d", w.Code)
	}
	var list struct {
		Data diagnostics.AutoSnapshotListReport `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.Data.Count != 0 || list.Data.LatestReason == "" || list.Data.Dir != "$DATA_DIR/diagnostics/auto" {
		t.Fatalf("empty list = %+v", list.Data)
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/system/diagnostics/auto-snapshots/latest", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("latest without snapshots status = %d, want 404 (absent, never 500)", w.Code)
	}
	var absent struct {
		Err string `json:"err"`
		Msg string `json:"msg"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &absent); err != nil || absent.Err != "absent" || absent.Msg == "" {
		t.Fatalf("latest absent body = %s", w.Body.String())
	}

	// 形态二：有效快照在盘——清单一条（含触发源）+ latest 200 JSON 下载
	autoDir := diagnostics.AutoSnapshotDir(dir)
	if err := os.MkdirAll(autoDir, 0o700); err != nil {
		t.Fatal(err)
	}
	doc := map[string]any{
		"schemaVersion": 1,
		"kind":          "auto-snapshot",
		"generatedAt":   "2026-11-30T12:00:00Z",
		"trigger":       "periodic",
	}
	raw, _ := json.MarshalIndent(doc, "", "  ")
	snapPath := filepath.Join(autoDir, "snap-20261130-120000.000-0001.json")
	if err := os.WriteFile(snapPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/system/diagnostics/auto-snapshots", nil))
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.Data.Count != 1 || list.Data.Latest == nil || list.Data.Items[0].Trigger != "periodic" {
		t.Fatalf("list with snapshot = %+v", list.Data)
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/system/diagnostics/auto-snapshots/latest", nil))
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("latest status=%d type=%q", w.Code, w.Header().Get("Content-Type"))
	}
	if cd := w.Header().Get("Content-Disposition"); cd == "" || filepath.Base(snapPath) != "snap-20261130-120000.000-0001.json" {
		t.Fatalf("content-disposition = %q", cd)
	}

	// 形态三：最新文件损坏——latest 404 absent+reason，清单 corrupt 计数浮出
	if err := os.WriteFile(filepath.Join(autoDir, "snap-20261130-130000.000-0002.json"), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/system/diagnostics/auto-snapshots/latest", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("latest with corrupt newest status = %d, want 404", w.Code)
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/system/diagnostics/auto-snapshots", nil))
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.Data.Corrupt != 1 || list.Data.Count != 1 {
		t.Fatalf("corrupt must surface in list: %+v", list.Data)
	}
}

func TestDiagAutoSnapshotParamParsing(t *testing.T) {
	// 附带开关语义：缺省开，0/false 显式关（与 mask 同款），1/true 开
	for raw, want := range map[string]bool{"": true, "1": true, "true": true, "0": false, "false": false} {
		if got := diagAutoSnapshotEnabled(raw); got != want {
			t.Fatalf("diagAutoSnapshotEnabled(%q) = %v, want %v", raw, got, want)
		}
	}
}
