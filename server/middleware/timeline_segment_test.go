package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"codecombo/server/diagnostics"

	"github.com/gin-gonic/gin"
)

// 请求分段测试（P-20261223-8 S4）：FirstByteMS 被动捕获（首字节前睡眠 →
// FirstByte≈睡眠段，Handler≈总时长）；panic 路径 HandlerMS 缺席（处理链没
// 走完的证据）；未入环的快请求不产生记录（环阈值不变）。
func TestRequestTimelineSegmentsFirstByteAndHandler(t *testing.T) {
	diagnostics.ResetTimelineForTesting()
	t.Cleanup(diagnostics.ResetTimelineForTesting)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(RequestTimeline())
	r.Use(RequestID())
	r.GET("/segmented", func(c *gin.Context) {
		time.Sleep(1050 * time.Millisecond) // 首字节前的计算段（>1s 才入环——环阈值不变）
		c.String(http.StatusOK, "ok")
	})
	r.GET("/boom", func(c *gin.Context) { panic("boom-segment-test") })

	if (&serveReq{r: r}).get("/segmented").Code != http.StatusOK {
		t.Fatal("segmented must answer 200")
	}
	if w := (&serveReq{r: r}).get("/boom"); w.Code != http.StatusInternalServerError {
		t.Fatalf("panic must still be 500, got %d", w.Code)
	}

	recs := diagnostics.RequestsSnapshot()
	var seg, boom *diagnostics.RequestRecord
	for i := range recs {
		switch recs[i].Route {
		case "/segmented":
			seg = &recs[i]
		case "/boom":
			boom = &recs[i]
		}
	}
	if seg == nil {
		t.Fatalf("segmented not in ring (sleep<1s?): %+v", recs)
	}
	if seg.FirstByteMS < 1000 {
		t.Fatalf("firstByteMs = %d, want >=1000 (the pre-write sleep)", seg.FirstByteMS)
	}
	if seg.HandlerMS < seg.FirstByteMS {
		t.Fatalf("handlerMs %d < firstByteMs %d (handler completes after first byte)", seg.HandlerMS, seg.FirstByteMS)
	}
	if boom == nil || !boom.Panic {
		t.Fatalf("panic record missing: %+v", recs)
	}
	if boom.HandlerMS != 0 {
		t.Fatalf("panic path must leave handlerMs absent (handler never returned), got %d", boom.HandlerMS)
	}
}

// serveReq httptest 便捷壳（本文件内的小夹具，不动既有测试）
type serveReq struct{ r *gin.Engine }

func (s *serveReq) get(path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w
}
