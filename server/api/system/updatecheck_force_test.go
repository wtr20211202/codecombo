package system

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"codecombo/server/model"
	"codecombo/server/update"

	"github.com/gin-gonic/gin"
)

// ── GET /updates/check?force=1（P-20261223-5 S3）──
// 手动「检查更新」走 skipCache 口：负缓存退避窗不生效（真出网）、失败如实报
// checkError（行为变更登记：手动失败由「静默回落旧缓存」改为「如实回错误」）。

// forceCountedSource 带到达计数的假源（force 绕过负缓存后真出网的断言依据）
type forceCountedSource struct {
	hits atomic.Int32
	err  error
}

func (s *forceCountedSource) FetchLatest(_ context.Context, _, _ string) (*update.ReleaseInfo, error) {
	s.hits.Add(1)
	if s.err != nil {
		return nil, s.err
	}
	return &update.ReleaseInfo{Version: "0.0.9"}, nil
}

func forceCheckDo(t *testing.T, query string) model.CheckUpdateResponse {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/updates/check"+query, nil)
	CheckUpdate(c)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	var body struct {
		Data model.CheckUpdateResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return body.Data
}

func TestCheckUpdateForceBypassesNegativeCache(t *testing.T) {
	gin.SetMode(gin.TestMode)
	src := &forceCountedSource{err: errors.New("dial tcp: connection refused")}
	update.GetManager().SetSource(src)
	t.Cleanup(func() { update.GetManager().SetSource(nil) })

	// 常规检查失败并记账；退避窗内的再次常规检查不再出网（负缓存）
	resp := forceCheckDo(t, "")
	if resp.CheckError == "" {
		t.Fatalf("first failing check must carry checkError: %+v", resp)
	}
	if n := src.hits.Load(); n != 1 {
		t.Fatalf("first check hits = %d", n)
	}
	resp = forceCheckDo(t, "")
	if resp.CheckError == "" {
		t.Fatalf("negative-window check must replay the error: %+v", resp)
	}
	if n := src.hits.Load(); n != 1 {
		t.Fatalf("negative window must not refetch, hits = %d", n)
	}
	// force=1：绕过负缓存真出网，失败如实回错误
	resp = forceCheckDo(t, "?force=1")
	if resp.CheckError == "" {
		t.Fatalf("force check must surface the real error: %+v", resp)
	}
	if n := src.hits.Load(); n != 2 {
		t.Fatalf("force must really fetch, hits = %d", n)
	}
}
