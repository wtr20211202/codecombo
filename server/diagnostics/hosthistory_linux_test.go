//go:build linux

package diagnostics

import (
	"strings"
	"testing"
	"time"
)

// hostHistoryDiskFixture 与 procinfo_linux_test.go 同款夹具形态：整盘 sda、
// 分区 sda1/sda3、LVM 卷 dm-0 是同一份 IO 的三个视图（P-20261223-6 S2）。
// 各行 f[5]/f[9]（读/写扇区）数值互不相同，多算任何一行即红。
const hostHistoryDiskFixture = `   8       0 sda 1001 1002 1003 1004 1005 1006 1007 1008 1009 1010 1011 1012 1013
   8       1 sda1 201 0 202 203 204 0 205 206 207 208 209
   8       3 sda3 301 0 302 303 304 0 305 306 307 308 309
 252       0 dm-0 401 402 403 404 405 406 407 408 409 410 411
`

// partitionStub 分区判定桩（模拟 sysfs /sys/class/block/<dev>/partition 探测，
// 不触真实 /sys）+ dm 堆叠设备排除
func partitionStub(device string) bool {
	if device == "sda1" || device == "sda3" {
		return false
	}
	return !strings.HasPrefix(device, "dm-")
}

// TestDiskSectorTotalsOnlyWholeDisks diskSectorTotalsFrom 只累计判定通过的
// 物理整盘——夹具四行里只有 sda 入账；分区/LVM 一行都不许加进来
func TestDiskSectorTotalsOnlyWholeDisks(t *testing.T) {
	read, write, ok := diskSectorTotalsFrom(hostHistoryDiskFixture, partitionStub)
	if !ok {
		t.Fatal("ok = false, want true (sda must be counted)")
	}
	if read != 1003 || write != 1007 {
		t.Fatalf("read/write sectors = %d/%d, want 1003/1007 (sda only; partition sda1=202/205, sda3=302/305, dm-0=403/407 must NOT be summed — all-rows sum would be 1910/1924)", read, write)
	}
}

// TestDiskSectorTotalsEmptyNoRows 无可入账行时 ok=false（skippedFields 如实
// 报缺，宁可显式缺席也不落一个 0 冒充「无 IO」）
func TestDiskSectorTotalsEmptyNoRows(t *testing.T) {
	if _, _, ok := diskSectorTotalsFrom("", partitionStub); ok {
		t.Fatal("ok = true on empty text, want false")
	}
	allExcluded := func(string) bool { return false }
	if _, _, ok := diskSectorTotalsFrom(hostHistoryDiskFixture, allExcluded); ok {
		t.Fatal("ok = true when every row is excluded, want false")
	}
}

// TestStackedVirtualDevice 堆叠/虚拟设备名模式（纯函数，不求 sysfs）：
// 命中 dm-/md/bcache/loop/zram/ram/sr 前缀的一律排除
func TestStackedVirtualDevice(t *testing.T) {
	stacked := []string{"dm-0", "dm-127", "md0", "md127", "bcache0", "loop0", "loop7", "zram0", "ram0", "ram15", "sr0"}
	whole := []string{"sda", "sda1", "sdb", "nvme0n1", "nvme0n1p1", "mmcblk0", "vda", "xvda", "hda"}
	for _, d := range stacked {
		if !stackedVirtualDevice(d) {
			t.Errorf("stackedVirtualDevice(%q) = false, want true", d)
		}
	}
	for _, d := range whole {
		if stackedVirtualDevice(d) {
			t.Errorf("stackedVirtualDevice(%q) = true, want false", d)
		}
	}
}

// ── S1a 磁盘延迟/吞吐时序（P-20261223-8）─────────────────────────────────

// diskTotalsFrom 全列累计：sda 行 f[3]读完成=1001 f[5]读扇区=1003 f[6]读耗时=1004
// f[7]写完成=1005 f[9]写扇区=1007 f[10]写耗时=1008 f[12]IO耗时=1010；分区/LVM 不入账
func TestDiskTotalsFromFullColumns(t *testing.T) {
	totals, ok := diskTotalsFrom(hostHistoryDiskFixture, partitionStub)
	if !ok {
		t.Fatal("ok = false, want true")
	}
	want := diskTotalsSample{
		readOps: 1001, readSectors: 1003, readMs: 1004,
		writeOps: 1005, writeSectors: 1007, writeMs: 1008,
		ioTicksMs: 1010,
	}
	if totals != want {
		t.Fatalf("totals = %+v, want %+v", totals, want)
	}
}

// sampleHostPoint 两窗派生：吞吐 MBps / 延迟 ms-per-op / utilPct / 节流增量；
// 首点 warmup；无 IO 方向的延迟缺席
func TestSampleHostPointDerivedFields(t *testing.T) {
	prevDisk, prevThrottle := diskTotalsSource, cgroupThrottleSource
	hostHistPrev.mu.Lock()
	prevState := hostHistPrev.have
	prevTotals := hostHistPrev.totals
	prevN, prevU := hostHistPrev.throttleN, hostHistPrev.throttleU
	hostHistPrev.have = false
	hostHistPrev.mu.Unlock()
	t.Cleanup(func() {
		diskTotalsSource, cgroupThrottleSource = prevDisk, prevThrottle
		hostHistPrev.mu.Lock()
		hostHistPrev.have = prevState
		hostHistPrev.totals = prevTotals
		hostHistPrev.throttleN, hostHistPrev.throttleU = prevN, prevU
		hostHistPrev.mu.Unlock()
	})

	diskTotalsSource = func() (diskTotalsSample, bool) {
		return diskTotalsSample{readOps: 100, readSectors: 1000, readMs: 200,
			writeOps: 0, writeSectors: 0, writeMs: 0, ioTicksMs: 300}, true
	}
	cgroupThrottleSource = func() (int64, int64, bool) { return 10, 500000, true }

	pt1, ok1 := sampleHostPoint(time.Now())
	if !ok1 || !pt1.BaselineWarmup {
		t.Fatalf("first point must be warmup: ok=%v %+v", ok1, pt1)
	}

	diskTotalsSource = func() (diskTotalsSample, bool) {
		return diskTotalsSample{readOps: 300, readSectors: 2000, readMs: 500,
			writeOps: 40, writeSectors: 800, writeMs: 400, ioTicksMs: 900}, true
	}
	cgroupThrottleSource = func() (int64, int64, bool) { return 13, 800000, true }

	pt2, _ := sampleHostPoint(time.Now())
	// 字节：读 (2000-1000)*512=512000 → 512000/1MiB/10s ≈ 0.488 MB/s；写 800*512=409600
	if pt2.DiskReadBytes != 512000 || pt2.DiskWriteBytes != 409600 {
		t.Fatalf("byte deltas wrong: %+v", pt2)
	}
	// 512000B/1MiB/10s ≈ 0.0488 MB/s；409600B/1MiB/10s = 0.0390625 MB/s
	if pt2.DiskReadMBps <= 0.048 || pt2.DiskReadMBps >= 0.049 || pt2.DiskWriteMBps <= 0.039 || pt2.DiskWriteMBps >= 0.040 {
		t.Fatalf("MBps wrong: read=%f write=%f", pt2.DiskReadMBps, pt2.DiskWriteMBps)
	}
	// 延迟：读 Δms=300/Δops=200=1.5ms；写 Δops=40>0 → Δms=400/40=10ms
	if pt2.DiskReadLatencyMS != 1.5 || pt2.DiskWriteLatencyMS != 10 {
		t.Fatalf("latency wrong: read=%f write=%f", pt2.DiskReadLatencyMS, pt2.DiskWriteLatencyMS)
	}
	// utilPct：ΔioTicks=600 / 10000ms * 100 = 6%
	if pt2.DiskUtilPct != 6 {
		t.Fatalf("utilPct = %f, want 6", pt2.DiskUtilPct)
	}
	// 节流增量：次数 13-10=3；微秒 800000-500000=300000
	if pt2.CgroupThrottledEventsDelta != 3 || pt2.CgroupThrottledUSecDelta != 300000 {
		t.Fatalf("throttle deltas wrong: %+v", pt2)
	}
}
