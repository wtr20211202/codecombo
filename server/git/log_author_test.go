package git

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"codecombo/server/model"
)

// authorsRepoFixture 构造三作者四提交的线性仓库（作者邮箱一律 example.com 占位）：
//
//	A1 "fix: one"    Alice <alice@example.com>
//	A2 "feat: two"   Bob <bob@example.com>
//	A3 "fix: three"  Alice <alice@example.com>
//	A4 "chore: four" dependabot[bot] <bot@example.com>
//
// A4 作者名含 []（BRE 字符类元字符）是多选点选作者名的常态形态（P-20261208-1）。
func authorsRepoFixture(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	must := func(args ...string) string {
		out, err := execGit(repo, args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return out
	}
	must("init", "-q")
	must("config", "user.email", "t@t")
	must("config", "user.name", "t")

	write := func(name, content string) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(repo, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, name), []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	commit := func(author, msg string) {
		must("commit", "-q", "--author="+author, "--allow-empty", "-m", msg)
	}

	write("a.txt", "one\n")
	must("add", ".")
	commit("Alice <alice@example.com>", "fix: one")
	commit("Bob <bob@example.com>", "feat: two")
	commit("Alice <alice@example.com>", "fix: three")
	commit("dependabot[bot] <bot@example.com>", "chore: four")
	return repo
}

// logAuthors 提交作者名清单（测试失败信息用）
func logAuthors(commits []model.Commit) []string {
	names := make([]string, 0, len(commits))
	for _, c := range commits {
		names = append(names, c.Author)
	}
	return names
}

// GetLog 多 --author OR 并集：两作者并集恰好 3 条（不含 bot），无过滤时 4 条
func TestGetLogMultiAuthorOR(t *testing.T) {
	repo := authorsRepoFixture(t)

	all, err := GetLog(repo, "", 50, 0, nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 4 {
		t.Fatalf("no author filter should return all 4 commits, got %d", len(all))
	}

	got, err := GetLog(repo, "", 50, 0, []string{"Alice", "Bob"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("two-author union should be 3 commits, got %d: %v", len(got), logAuthors(got))
	}
	for _, c := range got {
		if strings.Contains(c.Author, "dependabot") {
			t.Fatalf("union must not include bot author: %v", logAuthors(got))
		}
	}
}

// 单值回归：多值参数传单作者 = 旧单值行为
func TestGetLogAuthorSingleValue(t *testing.T) {
	repo := authorsRepoFixture(t)

	got, err := GetLog(repo, "", 50, 0, []string{"Bob"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Author != "Bob" {
		t.Fatalf("single author filter got %v", logAuthors(got))
	}
}

// 字面口径：[bot] 作者名在字面子串匹配下命中（BRE 正则口径下 [] 是字符类必 0 命中）
func TestGetLogAuthorBotLiteral(t *testing.T) {
	repo := authorsRepoFixture(t)

	got, err := GetLog(repo, "", 50, 0, []string{"dependabot[bot]"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Author != "dependabot[bot]" {
		t.Fatalf("literal [bot] author filter got %v", logAuthors(got))
	}
}

// 大小写不敏感子串：alice → Alice 的两条；bob@example.com → 按邮箱命中（git
// --author 匹配 Author <Email> 组合头，前端搜索路径本地过滤对齐此语义）
func TestGetLogAuthorSubstringCaseInsensitive(t *testing.T) {
	repo := authorsRepoFixture(t)

	got, err := GetLog(repo, "", 50, 0, []string{"alice"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("case-insensitive substring should match 2, got %d: %v", len(got), logAuthors(got))
	}

	got, err = GetLog(repo, "", 50, 0, []string{"bob@example.com"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Author != "Bob" {
		t.Fatalf("email substring should match 1, got %v", logAuthors(got))
	}
}
