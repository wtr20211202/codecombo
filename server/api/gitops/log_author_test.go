package gitops

import (
	"fmt"
	"net/url"
	"testing"
)

// ── GET /log 的 author 可重复查询参数 = 多作者 OR 并集（P-20261208-1）──
// handler 归一面：trim 剔空串（`--author=` 空模式匹配全部提交，OR 语义下空串
// 混入会把多选失效为全量）+ 保序去重；单值传参向后兼容（QueryArray 单值形态）。

// newAuthorsFixture 三作者四提交仓库（作者邮箱 example.com 占位；[bot] 名验证
// 字面口径——含 [] 的点选作者名是本提案的动机场景）
func newAuthorsFixture(t *testing.T) *fixtureRepo {
	t.Helper()
	f := &fixtureRepo{t: t, path: t.TempDir()}
	f.run("init", "-b", "main")
	f.run("config", "user.email", "t@t")
	f.run("config", "user.name", "t")
	f.run("config", "core.autocrlf", "false")
	f.run("commit", "-q", "--allow-empty", "--author=Alice <alice@example.com>", "-m", "fix: one")
	f.run("commit", "-q", "--allow-empty", "--author=Bob <bob@example.com>", "-m", "feat: two")
	f.run("commit", "-q", "--allow-empty", "--author=Alice <alice@example.com>", "-m", "fix: three")
	f.run("commit", "-q", "--allow-empty", "--author=dependabot[bot] <bot@example.com>", "-m", "chore: four")
	return f
}

// authorRows 请求 ?author=... 并返回返回行数与各作者名
func authorRows(t *testing.T, f *fixtureRepo, authors []string) (int, []string) {
	t.Helper()
	r := setupLogTest(t, f)
	q := url.Values{}
	for _, a := range authors {
		q.Add("author", a)
	}
	w := get(r, fmt.Sprintf("/api/projects/p1/log?%s", q.Encode()))
	body := decodeBody(t, w)
	rows, ok := body["data"].([]any)
	if !ok {
		t.Fatalf("data should be an array: %s", w.Body.String())
	}
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		m, _ := row.(map[string]any)
		names = append(names, toStringField(m, "author"))
	}
	return len(rows), names
}

func toStringField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, _ := m[key].(string)
	return v
}

func TestLogHandlerMultiAuthor(t *testing.T) {
	f := newAuthorsFixture(t)

	t.Run("单值向后兼容", func(t *testing.T) {
		n, names := authorRows(t, f, []string{"Bob"})
		if n != 1 || names[0] != "Bob" {
			t.Fatalf("single author: n=%d names=%v", n, names)
		}
	})

	t.Run("两作者并集", func(t *testing.T) {
		n, names := authorRows(t, f, []string{"Alice", "Bob"})
		if n != 3 {
			t.Fatalf("union should be 3 rows, got %d: %v", n, names)
		}
		for _, a := range names {
			if a == "dependabot[bot]" {
				t.Fatalf("union must not include bot: %v", names)
			}
		}
	})

	t.Run("大小写不敏感子串", func(t *testing.T) {
		n, _ := authorRows(t, f, []string{"alice"})
		if n != 2 {
			t.Fatalf("case-insensitive substring should match 2, got %d", n)
		}
	})

	t.Run("bot 方括号字面命中", func(t *testing.T) {
		n, names := authorRows(t, f, []string{"dependabot[bot]"})
		if n != 1 || names[0] != "dependabot[bot]" {
			t.Fatalf("literal [bot] should match 1, got n=%d names=%v", n, names)
		}
	})

	t.Run("空串剔除不失效为全量", func(t *testing.T) {
		n, names := authorRows(t, f, []string{"", "Bob"})
		if n != 1 || names[0] != "Bob" {
			t.Fatalf("empty author must be dropped: n=%d names=%v", n, names)
		}
	})

	t.Run("仅空白串等价无过滤", func(t *testing.T) {
		n, _ := authorRows(t, f, []string{"   "})
		if n != 4 {
			t.Fatalf("whitespace-only authors should return all 4, got %d", n)
		}
	})

	t.Run("重复值去重", func(t *testing.T) {
		n, names := authorRows(t, f, []string{"Bob", "Bob", " Bob "})
		if n != 1 || names[0] != "Bob" {
			t.Fatalf("duplicates should be deduped: n=%d names=%v", n, names)
		}
	})
}
