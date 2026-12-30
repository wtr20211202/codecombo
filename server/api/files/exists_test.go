package files

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// setupExistsTest 复用 file_test.go 的项目装配，挂生产同形的 exists POST 路由
func setupExistsTest(t *testing.T) (*gin.Engine, string) {
	t.Helper()
	r, projPath := setupFileOpsTest(t)
	r.POST("/api/projects/:id/files/exists", FilesExists)
	return r, projPath
}

// TestFilesExists_HandlerHappyPath 全链路：存活/缺失/目录/空串/越界混合批量 →
// 恒 200 逐条布尔（查询面不为任何单个缺失目标出 4xx——本端点存在的意义）。
// 判定口径：SafeJoinProject 通过且 stat 成功且非目录 = true
func TestFilesExists_HandlerHappyPath(t *testing.T) {
	r, projPath := setupExistsTest(t)

	if err := os.WriteFile(filepath.Join(projPath, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(projPath, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}

	body := `{"paths":["a.txt","missing.txt","sub","","../outside.txt","diff:HEAD:wt:a.txt"]}`
	w := doFileJSON(t, r, http.MethodPost, "/api/projects/proj-test/files/exists", body)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Data map[string]bool `json:"data"`
	}
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v (body=%s)", err, w.Body.String())
	}
	want := map[string]bool{
		"a.txt":              true,  // 存活文件
		"missing.txt":        false, // 已删除：布局恢复链据此剔除，不再盲开 404
		"sub":                false, // 目录：打开链会 400，同算不存在
		"":                   false, // 空串防御
		"../outside.txt":     false, // 越界段：SafeJoinProject 拒绝即 false，不出 403
		"diff:HEAD:wt:a.txt": false, // 前端伪键：盘面必不存在 → 剔除
	}
	for k, wantExists := range want {
		got, ok := resp.Data[k]
		if !ok {
			t.Fatalf("data 缺键 %q（逐条布尔契约不允许缺席）: %s", k, w.Body.String())
		}
		if got != wantExists {
			t.Fatalf("data[%q] = %v, want %v", k, got, wantExists)
		}
	}
}

// TestFilesExists_Admission 准入：空清单 400 / 畸形载荷 400 / 超批量上限 400
// （显式拒绝而非静默截断——截断会让消费方把未核实条目误判为不存在）
func TestFilesExists_Admission(t *testing.T) {
	r, _ := setupExistsTest(t)

	w := doFileJSON(t, r, http.MethodPost, "/api/projects/proj-test/files/exists", `{}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("空清单: status = %d, want 400, body=%s", w.Code, w.Body.String())
	}
	w = doFileJSON(t, r, http.MethodPost, "/api/projects/proj-test/files/exists", `not-json`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("畸形载荷: status = %d, want 400, body=%s", w.Code, w.Body.String())
	}

	over := make([]string, filesExistsMaxPaths+1)
	for i := range over {
		over[i] = "p" + strconv.Itoa(i)
	}
	raw, _ := json.Marshal(map[string][]string{"paths": over})
	w = doFileJSON(t, r, http.MethodPost, "/api/projects/proj-test/files/exists", string(raw))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("超上限: status = %d, want 400, body=%s", w.Code, w.Body.String())
	}

	// 恰等于上限照常 200（上限是护栏不是配额）
	atCap := make([]string, filesExistsMaxPaths)
	for i := range atCap {
		atCap[i] = "q" + strconv.Itoa(i)
	}
	raw, _ = json.Marshal(map[string][]string{"paths": atCap})
	w = doFileJSON(t, r, http.MethodPost, "/api/projects/proj-test/files/exists", string(raw))
	if w.Code != http.StatusOK {
		t.Fatalf("恰等于上限: status = %d, want 200, body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"data"`) {
		t.Fatalf("恰等于上限响应缺 data 键: %s", w.Body.String())
	}
}

// TestFilesExists_EchoExactPath 响应键 = 请求路径原样回显（含反斜杠等宿主
// 敏感字符）：消费方按入参 1:1 对位，服务端不做归一改写
func TestFilesExists_EchoExactPath(t *testing.T) {
	r, projPath := setupExistsTest(t)
	if err := os.WriteFile(filepath.Join(projPath, "win-name.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	body := `{"paths":["win-name.txt","a\\b.txt"]}`
	w := doFileJSON(t, r, http.MethodPost, "/api/projects/proj-test/files/exists", body)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Data map[string]bool `json:"data"`
	}
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v (body=%s)", err, w.Body.String())
	}
	if len(resp.Data) != 2 {
		t.Fatalf("data = %v, want 恰 2 键（原样回显不归一）", resp.Data)
	}
	if _, ok := resp.Data["a\\b.txt"]; !ok {
		t.Fatalf("data 缺原样键 a\\b.txt: %v", resp.Data)
	}
}
