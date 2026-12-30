//go:build linux

package diagnostics

import (
	"strings"
	"testing"
)

// diskstatsFixture 逐列数值互不相同（P-20261223-6 S3）：任何一列错位即红。
//   - sda：内核 ≥5.0 整盘行形态，16 列（末尾两列是 flush 请求数/flush 耗时，
//     属合法扩展——解析必须忽略而不是当成缺列「补齐」）；读/写合并数非零。
//   - sda1：分区行仍 14 列，合并数恒 0（分区不做合并）。
//   - dm-0：LVM 卷，14 列。
//   - sdb：只写盘（读侧全 0）——旧零过滤 vals[0]==0 && vals[3]==0 实为
//     「读完成==0 && 读耗时==0」，会把只写设备整行滤掉；新过滤按读/写完成判定。
//   - broken：f[3] 非数字，解析失败整行跳过；short：列数 <14，守卫跳过。
const diskstatsFixture = `   8       0 sda 1001 1002 1003 1004 1005 1006 1007 1008 1009 1010 1011 1012 1013
   8       1 sda1 201 0 202 203 204 0 205 206 207 208 209
 252       0 dm-0 301 302 303 304 305 306 307 308 309 310 311
   8      16 sdb 0 0 0 0 401 402 403 404 405 406 407 408 409
   8       2 broken notanumber 1 2 3 4 5 6 7 8 9 10 11
   7       0 short 1 2 3
`

// TestParseDiskStatsColumnMapping 断言每个字段落在正确的列
// （内核 admin-guide/iostats.rst 的 14 列语义；错一列即红）
func TestParseDiskStatsColumnMapping(t *testing.T) {
	got := parseDiskStats(diskstatsFixture)
	want := []DiskStatSample{
		//                     Reads  ReadSectors ReadMs Writes WriteSectors WriteMs InFlight IOTicksMS IOTimeMS
		{Device: "sda", Reads: 1001, ReadSectors: 1003, ReadMs: 1004,
			Writes: 1005, WriteSectors: 1007, WriteMs: 1008,
			InFlight: 1009, IOTicksMS: 1010, IOTimeMS: 1011},
		{Device: "sda1", Reads: 201, ReadSectors: 202, ReadMs: 203,
			Writes: 204, WriteSectors: 205, WriteMs: 206,
			InFlight: 207, IOTicksMS: 208, IOTimeMS: 209},
		{Device: "dm-0", Reads: 301, ReadSectors: 303, ReadMs: 304,
			Writes: 305, WriteSectors: 307, WriteMs: 308,
			InFlight: 309, IOTicksMS: 310, IOTimeMS: 311},
		// 只写设备：读完成/读耗时双零曾被旧零过滤误杀，必须保留
		{Device: "sdb", Reads: 0, ReadSectors: 0, ReadMs: 0,
			Writes: 401, WriteSectors: 403, WriteMs: 404,
			InFlight: 405, IOTicksMS: 406, IOTimeMS: 407},
	}
	if len(got) != len(want) {
		t.Fatalf("rows = %d, want %d (broken/short rows must be skipped)", len(got), len(want))
	}
	for i, g := range got {
		w := want[i]
		if g != w {
			t.Errorf("row[%d] %s\n got %+v\nwant %+v", i, w.Device, g, w)
		}
	}
}

// TestParseDiskStatsZeroFilter 零过滤语义：读完成与写完成双零才滤
// （只有读耗时的行 = 旧错位列下的假象，须保留；双零空转设备滤掉）
func TestParseDiskStatsZeroFilter(t *testing.T) {
	text := "" +
		"   8       0 sda 0 0 0 55 60 0 70 80 90 95 100\n" + // reads=0 writes=55 → 保留
		"   8      16 sdb 0 0 0 0 0 0 0 0 0 0 0\n" + // 全零 → 滤
		"   8      32 sdc 1 0 2 0 3 0 4 5 6 7 8\n" + // reads=1 writes=3 → 保留
		"   8      48 sdd 0 0 0 9 0 0 9 9 9 9 9\n" + // reads=0 写完成=0 但读耗时=9（旧过滤会保留——错位假象）→ 滤
		""
	got := parseDiskStats(text)
	var devs []string
	for _, g := range got {
		devs = append(devs, g.Device)
	}
	if want := "sda,sdc"; strings.Join(devs, ",") != want {
		t.Fatalf("kept devices = %q, want %q (sda: write-only kept; sdd: old filter kept on misread column, new filter drops)", devs, want)
	}
}
