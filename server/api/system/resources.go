package system

import (
	"log/slog"
	"math"
	"os"
	"strconv"
	"sync"
	"time"

	"codecombo/server/sysinfo"
)

// 内存资源采样（P-20261212-1）：健康端点 /api/system/health 的 resources 分组
// 数据源 + 内存水位巡检（memwatch.go）的共用读数口。
//
// 与磁盘采集（disk.go 直接调 sysinfo.Usage）不同，内存走节流缓存：darwin 每
// 样本要 spawn 两路子进程（vm_stat + ps），健康端点被值班大屏 30s 轮询、面板
// 10s 轮询、巡检 5min 复用——不节流会让子进程 spawn 频次随消费方数量放大。
//
// 缓存语义（评审采纳项）：
//   - 成功与失败同样占窗（负缓存）：采样失败返回 null+note，窗口内不重试——
//     并发/紧邻请求不会各自持锁重采，故障机器上的请求不放大子进程 spawn；
//   - single-flight：持锁采样，同窗并发请求在锁上排队共用同一次结果；
//   - 注入点 machineFn/processFn 供单测造水位（真实机器造不出 80%+ 水位）。
const (
	resourceFreshWindow  = 3 * time.Second         // 新鲜窗：窗内直接复用缓存
	resourceSampleBudget = 2500 * time.Millisecond // 整样本预算（darwin 两路子进程并行等待的上限）

	// 内存档位线（与磁盘同数值但独立常量——两类资源语义不同可分调）：
	// >warn% 黄、>crit% 红，边界值属低档；CC_MEM_WARN_PERCENT /
	// CC_MEM_CRIT_PERCENT 可覆盖，非法值回落默认并告警日志
	memWarnPercent = 80.0
	memCritPercent = 90.0
)

// resourcesPayload 健康端点 resources 分组（InstanceHealth.resources）。
// 平台不支持/采样失败 → process/machine 为 null（缺席不是 0，diagnostics
// 同纪律——不装 0 假装读到了），note 承载语言中立原因。
type resourcesPayload struct {
	Process   *resourcesProcess `json:"process"`
	Machine   *resourcesMachine `json:"machine"`
	SampledAt string            `json:"sampledAt"` // 本次（或本次复用）采样的 RFC3339 时刻
	Note      string            `json:"note,omitempty"`
}

// resourcesProcess 进程内存（MB，常驻集含共享页；privateMB 仅 Windows 有值，
// omitempty 让其他平台的 JSON 缺席而非 0）
type resourcesProcess struct {
	RSSMB     float64 `json:"rssMB"`
	PrivateMB float64 `json:"privateMB,omitempty"`
}

// resourcesMachine 整机内存水位（与磁盘卷 diskVolume 同构：服务端判档，
// 前端只渲染 level 不自带阈值）
type resourcesMachine struct {
	TotalMB     uint64  `json:"totalMB"`
	AvailableMB uint64  `json:"availableMB"`
	UsedMB      uint64  `json:"usedMB"`
	UsedPercent float64 `json:"usedPercent"`
	Level       string  `json:"level"` // ok / warn / crit
}

var (
	resourcesMu        sync.Mutex
	resourcesCache     resourcesPayload
	resourcesHaveCache bool
	resourcesCachedAt  time.Time

	// 采集函数注入点：单测造数据/造失败用（不注入时走真实采集）
	machineFn = sysinfo.MachineMemory
	processFn = sysinfo.ProcessMemory
)

// resourcesSnapshot 内存资源快照：新鲜窗内直接复用，否则持锁重采（single-flight）。
// 失败样本与成功样本同样入缓存占窗。
func resourcesSnapshot() resourcesPayload {
	resourcesMu.Lock()
	defer resourcesMu.Unlock()
	if resourcesHaveCache && time.Since(resourcesCachedAt) < resourceFreshWindow {
		return resourcesCache
	}
	payload := sampleResources()
	resourcesCache = payload
	resourcesCachedAt = time.Now()
	resourcesHaveCache = true
	return payload
}

// resourcesResetForTesting 测试间清缓存（进程内状态，无生产调用方）
func resourcesResetForTesting() {
	resourcesMu.Lock()
	defer resourcesMu.Unlock()
	resourcesHaveCache = false
	resourcesCache = resourcesPayload{}
}

// sampleResources 实际采样：两路（进程/整机）并行发起——darwin 下各是一次
// 子进程（vm_stat/ps），并行让整样本耗时 ≈ 单路最慢而非两路之和；linux/
// windows 是微秒级文件读/系统调用，并行无害。整样本超预算的腿如实弃样并
// 注记（后台腿有各自 2s 子进程超时兜底，不会悬挂）。
func sampleResources() resourcesPayload {
	payload := resourcesPayload{SampledAt: time.Now().Format(time.RFC3339)}
	var notes []string

	type procRes struct {
		pm  sysinfo.ProcessMem
		err error
	}
	type machRes struct {
		mm  sysinfo.MachineMem
		err error
	}
	procDone := make(chan procRes, 1)
	machDone := make(chan machRes, 1)
	go func() {
		pm, err := processFn()
		procDone <- procRes{pm, err}
	}()
	go func() {
		mm, err := machineFn()
		machDone <- machRes{mm, err}
	}()

	deadline := time.After(resourceSampleBudget)
	var pr *procRes
	var mr *machRes
collect:
	for pr == nil || mr == nil {
		select {
		case r := <-procDone:
			pr = &r
		case r := <-machDone:
			mr = &r
		case <-deadline:
			notes = append(notes, "sample budget exceeded")
			break collect
		}
	}

	if pr != nil {
		if pr.err != nil {
			notes = append(notes, "process: "+pr.err.Error())
		} else {
			payload.Process = &resourcesProcess{RSSMB: mb1d(pr.pm.RSS)}
			if pr.pm.Private > 0 {
				payload.Process.PrivateMB = mb1d(pr.pm.Private)
			}
		}
	}
	if mr != nil {
		if mr.err != nil {
			notes = append(notes, "machine: "+mr.err.Error())
		} else {
			payload.Machine = &resourcesMachine{
				TotalMB:     mr.mm.Total / 1024 / 1024,
				AvailableMB: mr.mm.Available / 1024 / 1024,
				UsedMB:      mr.mm.Used() / 1024 / 1024,
				UsedPercent: round1(mr.mm.UsedPercent()),
				Level:       memLevelOf(mr.mm.UsedPercent()),
			}
			if mr.mm.Note != "" {
				notes = append(notes, mr.mm.Note)
			}
		}
	}
	payload.Note = joinNotesList(notes)
	return payload
}

// memLevelOf 内存档位：ok / warn（>80%）/ crit（>90%），阈值可环境变量覆盖。
// 与磁盘 diskLevelOf 同数值但独立常量+独立函数——两类资源阈值语义可分调。
func memLevelOf(pct float64) string {
	warn, crit := memThresholds()
	switch {
	case pct > crit:
		return "crit"
	case pct > warn:
		return "warn"
	default:
		return "ok"
	}
}

// memThresholds 生效阈值（CC_MEM_WARN_PERCENT / CC_MEM_CRIT_PERCENT 覆盖，
// 非法值回落默认；每次调用现读——巡检与健康端点都要拿到改后值，微秒级
// 解析在 ≥3s 采样间隔下可忽略）。荒谬组合（warn ≥ crit）钳到 crit 之下。
var (
	memWarnInvalidOnce sync.Once
	memCritInvalidOnce sync.Once
)

func memThresholds() (warn, crit float64) {
	warn, crit = memWarnPercent, memCritPercent
	if v := os.Getenv("CC_MEM_WARN_PERCENT"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 && f < 100 {
			warn = f
		} else {
			memWarnInvalidOnce.Do(func() {
				slog.Warn("invalid CC_MEM_WARN_PERCENT, using default", "value", v, "default", memWarnPercent)
			})
		}
	}
	if v := os.Getenv("CC_MEM_CRIT_PERCENT"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 && f <= 100 {
			crit = f
		} else {
			memCritInvalidOnce.Do(func() {
				slog.Warn("invalid CC_MEM_CRIT_PERCENT, using default", "value", v, "default", memCritPercent)
			})
		}
	}
	if warn >= crit {
		warn = crit - 1
	}
	return warn, crit
}

// mb1d 字节 → MB（一位小数；展示与通知明细够用，不装精度——diagnostics
// mbOf 同款口径）
func mb1d(b uint64) float64 {
	return math.Round(float64(b)/1024/1024*10) / 10
}

// round1 百分比一位小数（JSON 面不出现 87.345678...%）
func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

// joinNotesList 逐条拼接（空串条目跳过；sysinfo.joinNotes 同语义）
func joinNotesList(notes []string) string {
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
