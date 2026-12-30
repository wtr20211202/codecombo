package filepreview

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ── 嵌入壳页互转链接形态（P-20261213-2） ──
//
// ServeEmbedShell 的全幅/退出互转链接为只带 query 的相对引用（"?"+Encode）
// ——语义是「当前文档路径换参数」：浏览器按真实文档 URL 解析（自带代理
// 前缀，服务端不感知；壳页恒由 embed 端点自身 ui=1 分型提供，路径前提
// 成立）。服务端单测只能断言输出串，浏览器级解析由 api 侧壳页 e2e 闭环
// 例兜底（web/e2e editor-file-preview.spec）。

func TestServeEmbedShell_QueryOnlyToggleLinks(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ServeEmbedShell(w, r, "page.html", 123, []byte("<!doctype html><html><body><p>ok</p></body></html>"), EmbedShellCfg{
			Endpoint: "embed",
			Path:     "docs/doc.docx",
			Entry:    "word/embeddings/page.html",
		}) {
			t.Fatal("ServeEmbedShell must render previewer shell for whitelisted html entry")
		}
	})
	srv := httptest.NewServer(h)
	defer srv.Close()

	get := func(query string) string {
		resp, err := srv.Client().Get(srv.URL + "/any-prefix/embed" + query)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	// 常规态（scripts=1）：入口链接只带 query、set full=1 保 scripts 态；
	// 服务端 r.URL.Path（/any-prefix/embed）零泄漏进任何链接
	s := get("?path=x&e=y&ui=1&scripts=1")
	entryAt := strings.Index(s, `class="shell-full" href="`)
	if entryAt < 0 {
		t.Fatalf("missing full-preview entry link:\n%.600s", s)
	}
	entryHref := s[entryAt+len(`class="shell-full" href="`):]
	entryHref = entryHref[:strings.Index(entryHref, `"`)]
	if !strings.HasPrefix(entryHref, "?") {
		t.Fatalf("entry href must be query-only relative ref, got %q", entryHref)
	}
	if !strings.Contains(entryHref, "full=1") || !strings.Contains(entryHref, "scripts=1") {
		t.Fatalf("entry href must set full=1 and keep scripts state, got %q", entryHref)
	}
	if strings.Contains(s, `href="/any-prefix/embed`) || strings.Contains(s, `action="/any-prefix/embed`) {
		t.Fatalf("shell must not emit absolute path links:\n%.600s", s)
	}

	// 全幅组合态（scripts=1&forms=1&full=1）：退出链接 del full 保 scripts/forms
	// （克隆 query 的既有语义不回归）
	s2 := get("?path=x&e=y&ui=1&scripts=1&forms=1&full=1")
	exitAt := strings.Index(s2, `class="shell-full-exit" href="`)
	if exitAt < 0 {
		t.Fatalf("missing floating exit button:\n%.600s", s2)
	}
	exitHref := s2[exitAt+len(`class="shell-full-exit" href="`):]
	exitHref = exitHref[:strings.Index(exitHref, `"`)]
	if !strings.HasPrefix(exitHref, "?") {
		t.Fatalf("exit href must be query-only relative ref, got %q", exitHref)
	}
	if strings.Contains(exitHref, "full=1") ||
		!strings.Contains(exitHref, "scripts=1") || !strings.Contains(exitHref, "forms=1") {
		t.Fatalf("exit href must del full and keep scripts/forms state, got %q", exitHref)
	}
}
