//go:build linux

package diagnostics

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Linux 宿主时序采样（只读 /proc；不 spawn 任何命令）

var hostHistPrev struct {
	mu     sync.Mutex
	have   bool
	totals diskTotalsSample
	// throttle 前值（cgroup cpu.stat 节流增量；与 stall 补采的 stallHostPrev
	// 各自独立——两处采样节拍不同，共享前值会互相偷走对方的增量窗）
	throttleN int64
	throttleU int64
}

// diskTotalsSource / cgroupThrottleSource 采样源注入点（测试夹具替换，
// 不触真实 /proc；生产即 diskTotals/cgroupThrottleTotals）
var (
	diskTotalsSource     = diskTotals
	cgroupThrottleSource = cgroupThrottleTotals
)

// diskTotalsSample 物理整盘 diskstats 全字段累计（P-20261223-8 S1a：延迟/吞吐
// 派生需要 ms 列与完成数列——扇区列早在 P-20261223-6 修正，列语义见
// procinfo_linux.go parseDiskStats 注释的内核 iostats 14 列表）
type diskTotalsSample struct {
	readSectors  int64
	writeSectors int64
	readMs       int64
	writeMs      int64
	ioTicksMs    int64
	readOps      int64
	writeOps     int64
}

// sampleHostPoint 采一个点（先算 disk 增量再回填；首点 baselineWarmup）
func sampleHostPoint(now time.Time) (HostHistoryPoint, bool) {
	pt := HostHistoryPoint{At: now.Format(time.RFC3339)}
	if s, err := readFileBounded("/proc/loadavg"); err == nil {
		if v := parseLoadAvg(s); len(v) > 0 {
			pt.LoadAvg1 = v[0]
		}
	}
	if p, err := readPressureSample("/proc/pressure/cpu"); err == nil {
		pt.PressureCPU10, pt.PressureCPU60, pt.PressureCPU300 = p.SomeAvg10, p.SomeAvg60, p.SomeAvg300
	}
	if p, err := readPressureSample("/proc/pressure/memory"); err == nil {
		pt.PressureMem10, pt.PressureMem60, pt.PressureMem300 = p.SomeAvg10, p.SomeAvg60, p.SomeAvg300
	}
	if p, err := readPressureSample("/proc/pressure/io"); err == nil {
		pt.PressureIO10, pt.PressureIO60, pt.PressureIO300 = p.SomeAvg10, p.SomeAvg60, p.SomeAvg300
	}
	totals, ok := diskTotalsSource()
	thN, thU, thOK := cgroupThrottleSource()
	if ok {
		hostHistPrev.mu.Lock()
		if hostHistPrev.have {
			prev := hostHistPrev.totals
			readSectors := maxi64(0, totals.readSectors-prev.readSectors)
			writeSectors := maxi64(0, totals.writeSectors-prev.writeSectors)
			pt.DiskReadBytes = readSectors * 512
			pt.DiskWriteBytes = writeSectors * 512
			// 吞吐（MB/s，按标称采样间隔折算——停顿后追点的墙钟间隔会偏大，
			// 该点吞吐按低估处理，见 doc.Note）
			sec := hostHistoryInterval.Seconds()
			pt.DiskReadMBps = float64(pt.DiskReadBytes) / (1024 * 1024) / sec
			pt.DiskWriteMBps = float64(pt.DiskWriteBytes) / (1024 * 1024) / sec
			// 延迟（avg ms per IO = Δms / Δ完成数；Δ=0 的方向缺席——没有 IO
			// 发生时「延迟」无意义，0 会被误读成「极快」）
			if dOps := maxi64(0, totals.readOps-prev.readOps); dOps > 0 {
				pt.DiskReadLatencyMS = float64(maxi64(0, totals.readMs-prev.readMs)) / float64(dOps)
			}
			if dOps := maxi64(0, totals.writeOps-prev.writeOps); dOps > 0 {
				pt.DiskWriteLatencyMS = float64(maxi64(0, totals.writeMs-prev.writeMs)) / float64(dOps)
			}
			// 设备忙占比（ΔioTicks / 采样间隔；>100% 只在时钟追点时出现，钳到 100）
			pt.DiskUtilPct = float64(maxi64(0, totals.ioTicksMs-prev.ioTicksMs)) /
				float64(hostHistoryInterval.Milliseconds()) * 100
			if pt.DiskUtilPct > 100 {
				pt.DiskUtilPct = 100
			}
			// cgroup CPU 节流增量（nr_throttled 次数 / throttled_usec 微秒；
			// 读不到=缺席——cgroup v1 缺 cpu.stat 时保持缺席语义）
			if thOK {
				pt.CgroupThrottledEventsDelta = maxi64(0, thN-hostHistPrev.throttleN)
				pt.CgroupThrottledUSecDelta = maxi64(0, thU-hostHistPrev.throttleU)
			}
		} else {
			pt.BaselineWarmup = true
		}
		if thOK {
			// 前值播种每点都做（含 warmup 点）——否则第一个差分点会把进程
			// 启动以来的节流量全算进去
			hostHistPrev.throttleN, hostHistPrev.throttleU = thN, thU
		}
		hostHistPrev.totals = totals
		hostHistPrev.have = true
		hostHistPrev.mu.Unlock()
	}
	return pt, true
}

// readPressureSample 单资源 PSI 文件读取（10/60/300 三窗一次拿齐）
func readPressureSample(path string) (PressureSample, error) {
	s, err := readFileBounded(path)
	if err != nil {
		return PressureSample{}, err
	}
	return parsePressure(s), nil
}

// wholeDiskClassifier /proc/diskstats 设备行整盘判定（P-20261223-6 S2/S3：
// 判定可注入，测试用桩替代 sysfs 探测）
type wholeDiskClassifier func(device string) bool

// diskSectorTotals /proc/diskstats 物理整盘读写扇区累计（扇区=512B）。
// S1a 起为 diskTotals 的扇区投影（stallhost 与 skippedFields 沿用）
func diskSectorTotals() (read, write int64, ok bool) {
	totals, ok := diskTotals()
	return totals.readSectors, totals.writeSectors, ok
}

// diskTotals /proc/diskstats 物理整盘全字段累计（P-20261223-8 S1a：延迟/吞吐
// 派生数据源）
func diskTotals() (diskTotalsSample, bool) {
	text, err := readFileBounded("/proc/diskstats")
	if err != nil {
		return diskTotalsSample{}, false
	}
	return diskTotalsFrom(text, isPhysicalWholeDisk)
}

// diskTotalsFrom 对 diskstats 文本按整盘判定逐行累计全字段。
// f[3] 读完成 f[5] 读扇区 f[6] 读耗时ms f[7] 写完成 f[9] 写扇区 f[10] 写耗时ms
// f[12] IO耗时ms（列语义=P-20261223-6 修正后的内核 iostats 14 列表；
// f[0..2]=major/minor/名 非数字，解析从 f[3] 起）
func diskTotalsFrom(text string, classify wholeDiskClassifier) (diskTotalsSample, bool) {
	var totals diskTotalsSample
	ok := false
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		f := strings.Fields(line)
		if len(f) < 14 {
			continue
		}
		vals := make([]int64, 11)
		bad := false
		for i := 3; i < 14; i++ {
			v, err := strconv.ParseInt(f[i], 10, 64)
			if err != nil {
				bad = true
				break
			}
			vals[i-3] = v
		}
		if bad || !classify(f[2]) {
			continue
		}
		// vals 下标即 f[3..13]：0 读完成 1 读合并 2 读扇区 3 读耗时ms
		// 4 写完成 5 写合并 6 写扇区 7 写耗时ms 8 在途 9 IO耗时ms 10 加权
		totals.readOps += vals[0]
		totals.readSectors += vals[2]
		totals.readMs += vals[3]
		totals.writeOps += vals[4]
		totals.writeSectors += vals[6]
		totals.writeMs += vals[7]
		totals.ioTicksMs += vals[9]
		ok = true
	}
	return totals, ok
}

// diskSectorTotalsFrom 兼容口（P-20261223-6 的测试/调用面）：全字段的扇区投影
func diskSectorTotalsFrom(text string, classify wholeDiskClassifier) (read, write int64, ok bool) {
	totals, ok := diskTotalsFrom(text, classify)
	return totals.readSectors, totals.writeSectors, ok
}

// stackedVirtualDevice 堆叠/虚拟设备名模式（不求 sysfs）。这些设备叠在下层
// 物理盘上：LVM/RAID/多路径以 dm-* 呈现、bcache 是 backing 盘+cache 盘+bcache
// 设备三行并存、md 是软 RAID、loop/zram/ram/sr 是回环/内存盘/光驱——求和会
// 把同一份 IO 重复计数。
func stackedVirtualDevice(device string) bool {
	for _, prefix := range []string{"dm-", "md", "bcache", "loop", "zram", "ram", "sr"} {
		if strings.HasPrefix(device, prefix) {
			return true
		}
	}
	return false
}

// isPhysicalWholeDisk 整盘判定：排除分区（/sys/class/block/<dev>/partition
// 在场即分区）与堆叠/虚拟设备，只累计物理整盘。
// 注：以 dm 呈现的多路径物理盘会被排除而显示为 0——按「宁少勿多」处理，
// 好过把同一份 IO 数两遍误导判断。sysfs stat 每行一次、10s 采样节拍，
// 块设备数个位数~几十个，量级可忽略。
func isPhysicalWholeDisk(device string) bool {
	if stackedVirtualDevice(device) {
		return false
	}
	if _, err := os.Stat("/sys/class/block/" + device + "/partition"); err == nil {
		return false
	}
	return true
}

// hostHistorySkippedFields 字段级缺席清单（缺 PSI/diskstats 时单项跳过，
// 不整段 skipped——补充评审⑪）
func hostHistorySkippedFields() []string {
	var out []string
	if _, err := readFileBounded("/proc/pressure/cpu"); err != nil {
		out = append(out, "pressureCpuAvg10", "pressureMemAvg10", "pressureIoAvg10")
	}
	if _, _, ok := diskSectorTotals(); !ok {
		out = append(out, "diskReadBytesDelta", "diskWriteBytesDelta")
	}
	if _, err := readFileBounded("/proc/loadavg"); err != nil {
		out = append(out, "loadAvg1")
	}
	return out
}
