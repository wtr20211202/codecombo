package sysinfo

import (
	"errors"
	"strconv"
	"strings"
)

// 整机内存与进程常驻内存采集（P-20261212-1）：与 disk.go 同款「与业务无关的
// 只读观测面」，系统监控健康端点与巡检通知共用同一采集口，避免各持一份平台
// 分支（diagnostics 的 Linux 两处同口径助手自本版起委托本包，单一出处）。
//
// 口径边界（不与用户侧工具求等值，如实注记）：
//   - MachineMem.Available：linux=MemAvailable（内核估算，缺 MemAvailable 的
//     老内核回落 MemFree 并标记）；windows=GlobalMemoryStatusEx AvailPhys；
//     darwin=vm_stat free+inactive+speculative（通行近似，不等于活动监视器
//     「已用内存」的补数）。容器内 /proc/meminfo 是宿主机视图（cgroup 限额
//     口径不入本包）；WSL2 总量是虚拟机上限非 Windows 宿主机总量。
//   - ProcessMem.RSS：常驻集（含共享页）——Windows 与任务管理器默认「内存」
//     列（活动专用工作集）数值不同属正常；Go runtime 的 MemStats.Sys 是
//     「向 OS 申请过的总量」基本只增不减，两者不是同一口径。
//
// 布局注记：纯解析函数（ParseMeminfo/ParseVmStat）与类型放本文件（无构建
// 标签）——任何开发/门禁主机都能直测；平台文件只留有副作用的采集函数。

// ErrUnsupported 当前平台无整机/进程内存读取源（mem_other.go 分支返回）。
// 调用方按「缺席不是 0」处置：展示面显「—」，巡检面跳过该轮。
var ErrUnsupported = errors.New("memory observation not supported on this platform")

// MachineMem 整机内存水位。字段来自同一次采集调用（darwin 为同一样本的
// 两路来源合并），字节口径，展示层自行换算 MB。
type MachineMem struct {
	Total     uint64 // 物理内存总量（字节）
	Available uint64 // 可用内存（字节；平台口径见文件头注释，Note 有降级说明）
	Source    string // 采集出处（/proc/meminfo | GlobalMemoryStatusEx | hw.memsize+vm_stat）
	Note      string // 降级/口径注记，空串=无（如 MemAvailable 回落 MemFree）
}

// Used 已用内存（展示口径：Total-Available）
func (m MachineMem) Used() uint64 { return m.Total - m.Available }

// UsedPercent 已用百分比（0~100；Total 为 0 时返回 0，避免除零）
func (m MachineMem) UsedPercent() float64 {
	if m.Total == 0 {
		return 0
	}
	return float64(m.Used()) / float64(m.Total) * 100
}

// ProcessMem 进程内存。RSS 三平台都有；Private 仅 Windows 有值（psapi
// PrivateUsage，私有提交量），其他平台恒 0——消费方按「缺席不是 0」处置，
// 不要把 0 当真实值展示。
type ProcessMem struct {
	RSS     uint64 // 常驻集大小（字节；含共享页）
	Private uint64 // 私有提交量（字节；仅 Windows）
}

// joinNotes 共享注记拼接（"; " 分隔，空串条目跳过；与 diagnostics.joinNote
// 同语义——诊断包的解析助手委托本包后口径逐字不变）
func joinNotes(notes ...string) string {
	out := ""
	for _, n := range notes {
		if n == "" {
			continue
		}
		if out != "" {
			out += "; "
		}
		out += n
	}
	return out
}

// ParseMeminfo /proc/meminfo 解析（纯函数，单测直测；诊断包 platform_deep.go
// 的 parseMeminfo 委托本函数，note 文案逐字保持既有契约）。
// 返回 MemTotal/MemAvailable（字节）与口径注记：MemAvailable 缺失（老内核
// <3.14）回落 MemFree 并注明；MemTotal 缺失注记来源不可信。
func ParseMeminfo(text string) (total, avail uint64, note string) {
	var kBAvail, kBFree uint64
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		kb, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			total = kb * 1024
		case "MemAvailable:":
			kBAvail = kb
		case "MemFree:":
			kBFree = kb
		}
	}
	// MemAvailable 缺失（老内核 <3.14）才回落 MemFree，并显式标注口径
	if kBAvail == 0 {
		kBAvail = kBFree
		if kBFree > 0 {
			note = joinNotes(note, "MemAvailable missing (kernel < 3.14) — available falls back to MemFree")
		}
	}
	avail = kBAvail * 1024
	if total == 0 {
		note = joinNotes(note, "MemTotal not found in /proc/meminfo")
	}
	return total, avail, note
}

// ParseVmStat vm_stat 输出解析（纯函数，单测直测；Intel 4K 与 Apple Silicon
// 16K 两种页大小夹具覆盖）。键匹配大小写不敏感、容忍行尾句点；三个可用页
// 字段（free/inactive/speculative——speculative 是老输出缺席项，按 0 计），
// 全部缺席视为不可信输出报错。页大小取自首行「page size of N bytes」，
// 缺失时 hasPageSize=false，调用方回落进程页大小（os.Getpagesize）。
func ParseVmStat(text string) (pages uint64, pageSize uint64, hasPageSize bool, err error) {
	matched := 0
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		lower := strings.ToLower(line)
		if !hasPageSize {
			if idx := strings.Index(lower, "page size of"); idx >= 0 {
				if n, ok := firstUint(line[idx+len("page size of"):]); ok {
					pageSize = n
					hasPageSize = true
				}
			}
		}
		for _, key := range []string{"pages free:", "pages inactive:", "pages speculative:"} {
			if !strings.HasPrefix(lower, key) {
				continue
			}
			// 行尾句点容忍：vm_stat 的数值行形如「Pages free: 24298.」
			if n, ok := firstUint(strings.TrimSuffix(strings.TrimSpace(line[len(key):]), ".")); ok {
				pages += n
				matched++
			}
			break
		}
	}
	if matched == 0 {
		return 0, 0, false, errors.New("no Pages free/inactive/speculative lines in vm_stat output")
	}
	return pages, pageSize, hasPageSize, nil
}

// firstUint 取字符串中的首个十进制无符号整数（vm_stat 数值提取共用）
func firstUint(s string) (uint64, bool) {
	s = strings.TrimSpace(s)
	end := 0
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0, false
	}
	n, err := strconv.ParseUint(s[:end], 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}
