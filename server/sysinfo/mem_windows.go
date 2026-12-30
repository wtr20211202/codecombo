//go:build windows

package sysinfo

import (
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows 内存采集（P-20261212-1）：kernel32 GlobalMemoryStatusEx（整机）+
// psapi GetProcessMemoryInfo（进程 RSS/私有提交）。x/sys v0.47.0 对两者均无
// Go 包装（diagnostics/processinfo_windows.go 同勘）——NewLazySystemDLL +
// 本地结构体声明，仓内先例 server/update/do_update_windows.go；全无特权、
// 零子进程，微秒级系统调用。
//
// LazyProc.Call 惯例：err 恒为 errno（成功=ERROR_SUCCESS），成败只看返回值 r1。

var winMemOnce sync.Once
var (
	kernel32MemDLL           *windows.LazyDLL
	psapiMemDLL              *windows.LazyDLL
	procGlobalMemoryStatusEx *windows.LazyProc
	procGetProcessMemoryInfo *windows.LazyProc
)

func loadWinMemProcs() {
	kernel32MemDLL = windows.NewLazySystemDLL("kernel32.dll")
	psapiMemDLL = windows.NewLazySystemDLL("psapi.dll")
	procGlobalMemoryStatusEx = kernel32MemDLL.NewProc("GlobalMemoryStatusEx")
	procGetProcessMemoryInfo = psapiMemDLL.NewProc("GetProcessMemoryInfo")
}

// memoryStatusEx kernel32 的 MEMORYSTATUSEX（x/sys 未声明；Length 先填本结构
// 真实大小再调用，API 版本协商字段）
type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

// processMemoryCountersEx psapi 的 PROCESS_MEMORY_COUNTERS_EX（SIZE_T 字段全部
// uintptr；CB 必须是本结构真实大小。与 diagnostics 的同名声明并存不共享——
// 两包结构体声明收敛登记为后续，避免为省 ~15 行引入包间导出面）
type processMemoryCountersEx struct {
	CB                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
	PrivateUsage               uintptr
}

// MachineMemory 整机内存水位：GlobalMemoryStatusEx 的物理内存两字段。
// AvailPhys 是「立即可用」口径（不含备用页回收预估），低于 linux 的
// MemAvailable 口径属平台差异，展示面如实呈现。
func MachineMemory() (MachineMem, error) {
	winMemOnce.Do(loadWinMemProcs)
	var m memoryStatusEx
	m.Length = uint32(unsafe.Sizeof(m))
	if r1, _, err := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&m))); r1 == 0 {
		return MachineMem{}, err
	}
	return MachineMem{
		Total:     m.TotalPhys,
		Available: m.AvailPhys,
		Source:    "GlobalMemoryStatusEx",
	}, nil
}

// ProcessMemory 进程内存：GetProcessMemoryInfo 的 WorkingSetSize（常驻集，
// 含共享页）+ PrivateUsage（私有提交量，仅 Windows 有此口径）。
func ProcessMemory() (ProcessMem, error) {
	winMemOnce.Do(loadWinMemProcs)
	h, err := windows.GetCurrentProcess()
	if err != nil {
		return ProcessMem{}, err
	}
	var pmc processMemoryCountersEx
	pmc.CB = uint32(unsafe.Sizeof(pmc))
	if r1, _, err := procGetProcessMemoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&pmc)), uintptr(pmc.CB)); r1 == 0 {
		return ProcessMem{}, err
	}
	return ProcessMem{RSS: uint64(pmc.WorkingSetSize), Private: uint64(pmc.PrivateUsage)}, nil
}
