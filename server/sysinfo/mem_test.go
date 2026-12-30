package sysinfo

import (
	"errors"
	"strings"
	"testing"
)

// 内存解析纯函数直测（P-20261212-1）：无构建标签全平台可跑。
// 采集函数（MachineMemory/ProcessMemory）的平台行为无法在单一门禁主机上
// 全覆盖（无 mac 硬件），以 GOOS 三平台 build+vet 与实机对账兜底。

// TestParseMeminfo /proc/meminfo 三态：正常 / 缺 MemAvailable 回落并标记 / 垃圾文本
func TestParseMeminfo(t *testing.T) {
	t.Run("normal", func(t *testing.T) {
		text := "MemTotal:       16384000 kB\nMemFree:         1024000 kB\nMemAvailable:    8192000 kB\nBuffers:          102400 kB\n"
		total, avail, note := ParseMeminfo(text)
		if total != 16384000*1024 {
			t.Fatalf("total = %d, want %d", total, 16384000*1024)
		}
		if avail != 8192000*1024 {
			t.Fatalf("avail = %d, want MemAvailable %d", avail, 8192000*1024)
		}
		if note != "" {
			t.Fatalf("note = %q, want empty", note)
		}
	})

	t.Run("missing MemAvailable falls back to MemFree with note", func(t *testing.T) {
		text := "MemTotal:       16384000 kB\nMemFree:         1024000 kB\n"
		total, avail, note := ParseMeminfo(text)
		if total != 16384000*1024 || avail != 1024000*1024 {
			t.Fatalf("total/avail = %d/%d, want MemFree fallback", total, avail)
		}
		if !strings.Contains(note, "MemAvailable missing (kernel < 3.14)") ||
			!strings.Contains(note, "falls back to MemFree") {
			t.Fatalf("note = %q, want fallback annotation", note)
		}
	})

	t.Run("garbage text annotates missing MemTotal", func(t *testing.T) {
		total, avail, note := ParseMeminfo("not a meminfo\nat all\n")
		if total != 0 || avail != 0 {
			t.Fatalf("total/avail = %d/%d, want 0/0", total, avail)
		}
		if note != "MemTotal not found in /proc/meminfo" {
			t.Fatalf("note = %q", note)
		}
	})

	t.Run("both notes joined in order", func(t *testing.T) {
		// 缺 MemAvailable 且缺 MemTotal：两条注记按发生序拼接（; 分隔）
		_, _, note := ParseMeminfo("MemFree: 1024000 kB\n")
		want := "MemAvailable missing (kernel < 3.14) — available falls back to MemFree; " +
			"MemTotal not found in /proc/meminfo"
		if note != want {
			t.Fatalf("note = %q, want %q", note, want)
		}
	})
}

// vm_stat 真实输出样本（Intel Mac，4K 页；行尾句点是 vm_stat 固有形态）
const vmStatIntel = `Mach virtual memory statistics (page size of 4096 bytes)
Pages free:                               24298.
Pages active:                            950623.
Pages inactive:                          152233.
Pages speculative:                         3561.
Pages wired down:                        847116.
Pages purgeable:                          108329.
 "Translation faults":                  34236508.
`

// vm_stat Apple Silicon 样本（16K 页；无 speculative 行——老输出缺席项）
const vmStatAS16K = `Mach virtual memory statistics (page size of 16384 bytes)
Pages free:                               1024
Pages active:                            5010
Pages inactive:                          1024
Pages copy-on-write:                      512
Pages wired down:                        2048
`

// TestParseVmStat vm_stat 解析：16K 页 / 4K 页 / 缺页大小 / 字段缺席 / 垃圾文本
func TestParseVmStat(t *testing.T) {
	t.Run("intel 4K page with trailing periods", func(t *testing.T) {
		pages, pageSize, hasPageSize, err := ParseVmStat(vmStatIntel)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		want := uint64(24298 + 152233 + 3561) // free+inactive+speculative（active 不计）
		if pages != want {
			t.Fatalf("pages = %d, want %d", pages, want)
		}
		if pageSize != 4096 || !hasPageSize {
			t.Fatalf("pageSize = %d hasPageSize = %v, want 4096/true", pageSize, hasPageSize)
		}
	})

	t.Run("apple silicon 16K page without speculative", func(t *testing.T) {
		pages, pageSize, hasPageSize, err := ParseVmStat(vmStatAS16K)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if want := uint64(1024 + 1024); pages != want { // free+inactive（active/wired 不计）
			t.Fatalf("pages = %d, want %d (speculative absent counts 0)", pages, want)
		}
		if pageSize != 16384 || !hasPageSize {
			t.Fatalf("pageSize = %d hasPageSize = %v, want 16384/true", pageSize, hasPageSize)
		}
	})

	t.Run("missing page size line", func(t *testing.T) {
		text := "Pages free: 100.\nPages inactive: 200.\n"
		pages, pageSize, hasPageSize, err := ParseVmStat(text)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if pages != 300 || pageSize != 0 || hasPageSize {
			t.Fatalf("pages=%d pageSize=%d hasPageSize=%v, want 300/0/false", pages, pageSize, hasPageSize)
		}
	})

	t.Run("case insensitive keys", func(t *testing.T) {
		text := "PAGES FREE: 10.\nPages INACTIVE: 20.\npages speculative: 30.\n"
		pages, _, _, err := ParseVmStat(text)
		if err != nil || pages != 60 {
			t.Fatalf("pages = %d err = %v, want 60/nil", pages, err)
		}
	})

	t.Run("garbage text errors", func(t *testing.T) {
		_, _, _, err := ParseVmStat("hello\nworld\n")
		if err == nil {
			t.Fatal("garbage output should error, got nil")
		}
	})
}

// TestMachineMemPercent 展示口径：Used/UsedPercent 与 Total==0 除零保护
func TestMachineMemPercent(t *testing.T) {
	m := MachineMem{Total: 16 * 1024 * 1024 * 1024, Available: 4 * 1024 * 1024 * 1024}
	if m.Used() != 12*1024*1024*1024 {
		t.Fatalf("used = %d", m.Used())
	}
	if got := m.UsedPercent(); got < 74.99 || got > 75.01 {
		t.Fatalf("usedPercent = %v, want 75", got)
	}
	if (MachineMem{}).UsedPercent() != 0 {
		t.Fatal("zero total must not divide by zero")
	}
}

// TestJoinNotes 注记拼接语义（diagnostics.joinNote 同款）
func TestJoinNotes(t *testing.T) {
	if joinNotes("", "b") != "b" || joinNotes("a", "") != "a" || joinNotes("a", "b") != "a; b" {
		t.Fatal("joinNotes semantics broken")
	}
	if joinNotes() != "" {
		t.Fatal("empty joinNotes should be empty string")
	}
}

// TestErrUnsupported other 平台哨兵错误存在（跨平台编译面契约，值断言防手滑删哨兵）
func TestErrUnsupported(t *testing.T) {
	if !errors.Is(ErrUnsupported, ErrUnsupported) || ErrUnsupported.Error() == "" {
		t.Fatal("ErrUnsupported sentinel broken")
	}
}
