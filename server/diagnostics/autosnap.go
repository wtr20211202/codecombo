package diagnostics

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// 诊断自动快照（P-20261127-6）：内存态证据周期落盘——服务崩溃/OOM 后内存环
// （requests/stalls/hosthistory/goruntime/routes）全部清零，「为什么挂」的证
// 据永久丢失；本文件把 deep-lite 子集证据按周期原子落盘成环形存档，崩溃后
// 最近一份幸存，导出附带 + agent 端点可直取。
//
// 与 P-20261127-2 探针注册表（collectionSteps）的关系（软依赖落地声明）：快照
// 子集**复用各域的 render/snapshot 产物函数**（RequestsSnapshot/
// HostHistorySnapshot/GoRuntimeSnapshot/RoutesSnapshot/WatchdogSnapshot——
// 注册表各编排单元产出的同一批函数），但编排不走 collectionSteps 注册表：
// 那是「一次整包 20s 预算」的装配管线（board+deadline+manifest 快照钉序），
// 周期快照的触发/限流/新鲜度/去重语义与之不匹配；快照器是 app 生命周期的
// 独立采样器（watchdog/hosthistory/goruntime 同款形态）。
//
// 写盘可靠性契约（评审 A2）：
//   - 原子写 tmp+rename——写一半被 kill 不留半截 JSON（.tmp 残留由下一轮
//     sweep 回收）；读方（导出附带/latest 端点）遇坏文件容错降级 absent+reason，
//     绝不 500；
//   - 活跃 stall 窗口判据：快照器自带 tick 新鲜度判定（watchdog 1s tick 超过
//     autoSnapTickStaleAfter 未更新=可能停顿中→本轮跳过顺延）。watchdog 是
//     事后知情者（stall 结束后的下一 tick 才能记下 stall，watchdog.go run()），
//     快照器不能依赖它的事后信号做「停顿中」判定——只能用它做「恢复补采」触发；
//   - 定时器顺延与 S3 恢复触发汇合去重：单 goroutine 单 timer，任一成功采集
//     即重置周期表 + 排空恢复信号——两路径天然只采一份（进程真被停住时定时器
//     同样被停，恢复后追赶触发与恢复信号汇合点单次采集）。
//
// 环形保留：最近 autoSnapKeepFiles 份 + 总量 autoSnapMaxTotalBytes 双兜底；
// 字节封顶优先于份数（单份近 4MB 时按字节删最旧），但至少保
// autoSnapMinKeepFiles 份——全删等于自动快照功能自废（退化声明，评审 A2③）。
//
// 隐私（风险③）：落盘内容=包内同源 + 同一面脱敏（栈/档案文本在捕获点过
// Redactor.Line，panic 摘要入环前已脱敏），路径含 DataDir 归一；「包留在用户
// 机器」信任域不变——快照只落本机数据目录，不新增任何外发通道。

const (
	// autoSnapSchemaVersion 快照 JSON 契约版本（增量契约：新字段向后兼容）
	autoSnapSchemaVersion = 1
	// autoSnapDefaultPeriodMin 默认周期（分钟）= 6h（设置缺省=默认开，行为
	// 变化已在任务书声明）
	autoSnapDefaultPeriodMin = 360
	// autoSnapTickStaleAfter tick 新鲜度阈值：watchdog 1s 采样超过 3s 未更新
	// =3 个连续 tick 丢失，进程可能正停顿中——跳过本轮写盘（停顿不写盘纪律）
	autoSnapTickStaleAfter = 3 * time.Second
	// autoSnapRetryDelay 新鲜度未通过时的顺延间隔（短重试而非整周期——恢复后
	// 尽快补上；与恢复信号汇合去重后仍是单次采集）
	autoSnapRetryDelay = 30 * time.Second
	// autoSnapConfigPollInterval 周期设置巡检间隔：改设置最迟此延迟内重挂周期表
	//（0=关的开启同样经此生效）。表未到期的静止期零采集零写盘，纯一次现读
	autoSnapConfigPollInterval = 30 * time.Second
	// autoSnapRecoveryMinInterval 恢复补采限流：1h 内最多 1 次
	autoSnapRecoveryMinInterval = time.Hour
	// autoSnapKeepFiles 快照份数上限（环形覆盖式）
	autoSnapKeepFiles = 3
	// autoSnapMinKeepFiles 字节封顶退化时至少保留的份数（评审 A2③：字节封顶
	// 优先于份数，但不低于此下限）
	autoSnapMinKeepFiles = 2
	// autoSnapDumpKeepFiles goroutine dump 文本份数上限（与内存环
	// goroutineRingCapacity 同值）
	autoSnapDumpKeepFiles = 3
	// autoSnapMaxTotalBytes 快照目录总量封顶（snap+dump 合计）
	autoSnapMaxTotalBytes = 10 << 20
	// autoSnapProfileMaxBytes 浅档案单份文本上限（goroutine 与 profilesStep 的
	// profileGoroutineMaxBytes 同值；heap 的 debug=1 文本形态同封顶）
	autoSnapProfileMaxBytes = 512 << 10
	// autoSnapAttachMaxBytes 导出附带单份上限（与整包「单文件 ≤8MiB 全带」
	// 同口径；超限=absent+reason，不静默截断派生证据）
	autoSnapAttachMaxBytes = 8 << 20
)

// autoSnapFilePrefix / autoDumpFilePrefix 文件名前缀；时间戳用
// autoSnapStampLayout（零填充定长，字典序=时间序，latest 解析不依赖 mtime——
// mtime 在跨平台复制/同步下不可靠）
const (
	autoSnapFilePrefix  = "snap-"
	autoDumpFilePrefix  = "dump-"
	autoSnapFileExt     = ".json"
	autoDumpFileExt     = ".txt"
	autoSnapStampLayout = "20060102-150405.000"
	autoSnapTmpSuffix   = ".tmp"
	autoSnapLatestName  = "auto/latest-snapshot.json" // 导出附带条目名（zip 内）
	// autoSnapSeqWidth 毫秒内序号宽度（零填充）：同毫秒两次落盘（dump 交接与
	// 快照同至、或时钟回拨重放）同名互相覆盖的事故面在文件名层消灭——序号
	// 置于时间戳之后且零填充，字典序=时间序不被破坏
	autoSnapSeqWidth = 4
)

// autoSnapSeq 落盘序号（进程内单调；wrap 不影响排序正确性——时间戳段主导）
var autoSnapSeq atomic.Uint64

// stamp 文件名时间戳段（零填充定长 → 字典序=时间序，latest 解析不依赖
// mtime——mtime 在跨平台复制/同步下不可靠）。序号 %10000 封顶防进位破坏
// 定宽字典序（同毫秒万次落盘在物理上不可能，wrap 无实义）
func (s *autoSnapper) stamp() string {
	n := autoSnapSeq.Add(1) % 10000
	return s.now().Format(autoSnapStampLayout) + "-" + fmt.Sprintf("%0*d", autoSnapSeqWidth, n)
}

// ── 注入面（叶子包不 import store/api——组合根桥接，diagRuntimeTLS 同款）───

var autoSnapRuntime struct {
	mu sync.Mutex
	// periodProvider 周期设置现读口（app.go 注入 store 桥；nil=静态默认值）。
	// 每轮调度现读——改设置下一轮生效，无需重启
	periodProvider func() int
	// selfCheckProvider state/selfcheck.json 注入面（app.go 注入
	// system.SelfCheckReport 桥；nil 或返回 nil=skipped 占位，CLI 形态语义）
	selfCheckProvider func() any
}

// SetAutoSnapshotPeriodProvider 组合根注入周期设置现读口（app 生命周期装配）
func SetAutoSnapshotPeriodProvider(p func() int) {
	autoSnapRuntime.mu.Lock()
	defer autoSnapRuntime.mu.Unlock()
	autoSnapRuntime.periodProvider = p
}

// SetAutoSnapshotSelfCheckProvider 组合根注入 selfcheck 投影（app 生命周期装配）
func SetAutoSnapshotSelfCheckProvider(p func() any) {
	autoSnapRuntime.mu.Lock()
	defer autoSnapRuntime.mu.Unlock()
	autoSnapRuntime.selfCheckProvider = p
}

func autoSnapshotPeriodMin() int {
	autoSnapRuntime.mu.Lock()
	p := autoSnapRuntime.periodProvider
	autoSnapRuntime.mu.Unlock()
	if p == nil {
		return autoSnapDefaultPeriodMin
	}
	return p()
}

// AutoSnapshotDir 快照落盘目录（$DATA_DIR/diagnostics/auto）。
// 车道 2 声明见 docs/PERSISTENCE_LANES.md（诊断证据面与 logs/ 同域驻留
// DataDir，不走 artifacts/——采集器/手册/agent 文档按 diagnostics 命名域寻址）
func AutoSnapshotDir(dataDir string) string {
	return filepath.Join(dataDir, "diagnostics", "auto")
}

// ── 快照器（app 生命周期：StartAutoSnapshot/StopAutoSnapshot）───────────────

type autoSnapper struct {
	stop chan struct{}
	done chan struct{}
	dir  string
	red  *Redactor
	// now 墙钟注入点（文件名时间戳与限流判定共用——测试可注入快进时钟）
	now func() time.Time

	mu           sync.Mutex
	lastRecovery time.Time // 恢复补采限流锚（0=从未）

	// 周期表状态（仅 run goroutine 触碰——单 goroutine 消费者，无锁）：
	// armed=表上当前挂的延时（含瞬态顺延）；cfgArmed=最近一次**按配置**挂的
	// 延时（巡检对账锚）——两者分开是为了配置巡检只认配置变更，不把停顿
	// 顺延的 30s 瞬态重挂回整周期（那会取消恢复后的快速补采）
	timer    *time.Timer
	armed    time.Duration
	cfgArmed time.Duration
}

var autoSnapState struct {
	mu sync.Mutex
	s  *autoSnapper
}

// StartAutoSnapshot 启动自动快照器（幂等）。app 生命周期拉起；CLI 采集进程
// 不启动（快照描述的是本进程内存态，CLI 进程的内存态对被诊断服务毫无意义，
// profiles/goruntime 的 scope 纪律同源）。周期设置 0=关：不建目录不写盘，
// goroutine 仍驻留做低频（30s）配置轮询——从关到开无需重启。
func StartAutoSnapshot(dataDir string) {
	autoSnapState.mu.Lock()
	defer autoSnapState.mu.Unlock()
	if autoSnapState.s != nil {
		return
	}
	autoSnapState.s = &autoSnapper{
		stop: make(chan struct{}),
		done: make(chan struct{}),
		dir:  AutoSnapshotDir(dataDir),
		red:  NewRedactor(dataDir, true),
		now:  time.Now,
	}
	go autoSnapState.s.run()
}

// StopAutoSnapshot 停止自动快照器（幂等；测试/进程退出用）。盘上存档保留——
// 它们的价值恰在进程死后（崩溃取证）
func StopAutoSnapshot() {
	autoSnapState.mu.Lock()
	s := autoSnapState.s
	autoSnapState.s = nil
	autoSnapState.mu.Unlock()
	if s == nil {
		return
	}
	close(s.stop)
	<-s.done
}

// ResetAutoSnapshotForTesting 停止快照器并清空限流锚（仅测试用）
func ResetAutoSnapshotForTesting() {
	StopAutoSnapshot()
}

// AutoSnapshotRunning 快照器是否在运行（状态端点/测试用）
func AutoSnapshotRunning() bool {
	autoSnapState.mu.Lock()
	defer autoSnapState.mu.Unlock()
	return autoSnapState.s != nil
}

// run 事件循环：单 goroutine 单 timer——周期到期/恢复信号/dump 交接/配置巡检
// 四源汇合，任一成功采集重置周期表并排空信号（评审 A2②去重：两路径同时到期
// 只采一份）。配置巡检（configWatch）让周期设置变更在 autoSnapConfigPollInterval
// 内重挂周期表——否则首表（缺省 6h）会把「调快/开启」的生效点拖到下一轮，
// 「改值下一轮生效」承诺失效（实锚：live E2E 1min 档在 6h 首表上不落地）
func (s *autoSnapper) run() {
	defer close(s.done)
	s.timer = time.NewTimer(s.nextPeriodicDelay())
	defer s.timer.Stop()
	s.armed = s.nextPeriodicDelay()
	s.cfgArmed = s.armed
	poll := time.NewTimer(autoSnapConfigPollInterval)
	defer poll.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-stallResumeNotify:
			s.drainStallNotify()
			// 恢复补采（限流+新鲜度在 handle 内收口）；无论是否采到，信号已消费
			s.handleStallResume()
		case d := <-goroutineDumpNotify:
			// 事件粒度落盘（评审 A5）：不改周期表——dump 交接是快照节奏外的加码
			s.handleDumpPersist(d)
		case <-s.timer.C:
			s.armed = 0 // 表已-fired，重挂前不留旧值
			s.handlePeriodicDue()
		case <-poll.C:
			// 只认**配置派生延时**的变更（瞬态顺延不参与对账——巡检若把它
			// 重挂回整周期，恢复后的快速补采就被取消了）
			if want := s.nextPeriodicDelay(); want != s.cfgArmed {
				s.rearm(want)
				s.cfgArmed = want
			}
			resetTimer(poll, autoSnapConfigPollInterval)
		}
	}
}

// rearm 重挂周期表（仅 run goroutine 调用；调用方按语义自行维护 cfgArmed）
func (s *autoSnapper) rearm(d time.Duration) {
	resetTimer(s.timer, d)
	s.armed = d
}

// nextPeriodicDelay 下一轮周期延时（现读设置；0=关 → 低频配置轮询延时——
// goroutine 驻留等开启，期间零写盘零采集）
func (s *autoSnapper) nextPeriodicDelay() time.Duration {
	if min := autoSnapshotPeriodMin(); min > 0 {
		return time.Duration(min) * time.Minute
	}
	return autoSnapRetryDelay
}

// resetTimer 统一的重置点（timer.Stop+drain 防旧火种重入——time.Timer.Stop
// 的通道残留语义，NewTimer+Reset 的标准姿势）
func resetTimer(t *time.Timer, d time.Duration) {
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
	t.Reset(d)
}

// drainStallNotify 排空恢复信号（去重收口：一次采集只认一个恢复事件）
func (s *autoSnapper) drainStallNotify() {
	for {
		select {
		case <-stallResumeNotify:
		default:
			return
		}
	}
}

// handlePeriodicDue 周期到期：新鲜度通过→采集+重挂周期表；未通过（可能停顿
// 中）→跳过顺延短重试（不写盘纪律）
func (s *autoSnapper) handlePeriodicDue() {
	if autoSnapshotPeriodMin() <= 0 {
		// 配置已关：不采集，继续低频轮询
		s.rearm(s.nextPeriodicDelay())
		return
	}
	if !s.tickFresh() {
		s.rearm(autoSnapRetryDelay) // 瞬态顺延（cfgArmed 不动——巡检不覆盖它）
		return
	}
	s.collectAndReschedule(triggerPeriodic, nil)
}

// handleStallResume 恢复补采（S3）：限流 1h 内最多 1 次；新鲜度未通过（罕见
// 竞态：信号先于恢复 tick 到达）→放弃本轮，周期表不动——周期路径稍后自会补采
func (s *autoSnapper) handleStallResume() {
	if autoSnapshotPeriodMin() <= 0 {
		return // 功能关：不做恢复补采（dump 交接同理在 handleDumpPersist 拒绝）
	}
	if !s.tickFresh() {
		return
	}
	s.mu.Lock()
	last := s.lastRecovery
	s.mu.Unlock()
	now := s.now()
	if !last.IsZero() && now.Sub(last) < autoSnapRecoveryMinInterval {
		return // 限流：1h 内已有恢复补采，本轮跳过（stalls 环已记档，不丢证据）
	}
	stall := latestStallRecord()
	s.mu.Lock()
	s.lastRecovery = now
	s.mu.Unlock()
	s.collectAndReschedule(triggerStallRecovery, stall)
}

// handleDumpPersist dump 文本落盘（评审 A5）：新鲜度门槛（停顿期间不写盘）；
// 失败只记日志不惊动调用链——内存环仍是导出面唯一权威，落盘是加码
func (s *autoSnapper) handleDumpPersist(d GoroutineDump) {
	if autoSnapshotPeriodMin() <= 0 {
		return
	}
	if !s.tickFresh() {
		return
	}
	// 文件名用快照器当下时刻+序号（CapturedAt 是 RFC3339 含冒号，不做文件名字符）
	name := autoDumpFilePrefix + s.stamp() + autoDumpFileExt
	header := fmt.Sprintf("# goroutine profile captured after a %dms stall at %s (pprof debug=1: identical stacks aggregated)\n"+
		"# truncated=%t bytes=%d — persisted at stall-recovery time (P-20261127-6 event-granularity evidence);\n"+
		"# build paths normalized; tokens are not claimed to be absent, they are never read from goroutines\n\n",
		d.TriggerMS, d.CapturedAt, d.Truncated, d.Bytes)
	if err := s.atomicWrite(filepath.Join(s.dir, name), []byte(header+d.Text)); err != nil {
		slogAutoSnapWarn("persist goroutine dump", err)
		return
	}
	s.sweepRetention()
}

// collectAndReschedule 单次采集 + 去重收口：重挂周期表到整周期（配置派生，
// 巡检对账锚随之更新）+ 排空恢复信号——「定时顺延与恢复触发同时到期」在此
// 汇成一次采集（评审 A2②）
func (s *autoSnapper) collectAndReschedule(trigger string, stall *StallRecord) {
	s.collect(trigger, stall)
	s.drainStallNotify()
	d := s.nextPeriodicDelay()
	s.rearm(d)
	s.cfgArmed = d
}

// collect 采一轮子集证据并原子落盘。失败只记日志（快照采集失败走日志不广播，
// 不新增事件——任务书智能体操作面纪律）
func (s *autoSnapper) collect(trigger string, stall *StallRecord) {
	now := s.now()
	doc, report := s.buildDoc(now, trigger, stall)
	buf, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		slogAutoSnapWarn("marshal snapshot", err)
		return
	}
	buf = append(buf, '\n')
	name := autoSnapFilePrefix + s.stamp() + autoSnapFileExt
	if err := s.atomicWrite(filepath.Join(s.dir, name), buf); err != nil {
		slogAutoSnapWarn("write snapshot", err)
		return
	}
	_ = report
	s.sweepRetention()
}

// tickFresh 新鲜度判据（评审 A2②）：watchdog 必须在运行且最近
// autoSnapTickStaleAfter 内完成过 tick——超过即「可能停顿中」，拒绝写盘。
// watchdog 未运行（异常装配）同样拒绝：没有新鲜度信号源就没有停顿不写盘保证
func (s *autoSnapper) tickFresh() bool {
	snap := WatchdogSnapshot()
	if !snap.Running || snap.LastTickAt.IsZero() {
		return false
	}
	return time.Since(snap.LastTickAt) <= autoSnapTickStaleAfter
}

// latestStallRecord 内存环最近一条 stall（恢复补采的上下文标记；环空=nil）
func latestStallRecord() *StallRecord {
	snap := WatchdogSnapshot()
	if n := len(snap.Stalls); n > 0 {
		rec := snap.Stalls[n-1]
		return &rec
	}
	return nil
}

// trigger 采集触发源的稳定枚举（快照 JSON trigger 字段；agent 可编程分支）
const (
	triggerPeriodic      = "periodic"
	triggerStallRecovery = "stall-recovery"
	// triggerShutdown 优雅停机的最终快照（P-20261223-8 S7②）：重启前的证据
	// 不再只靠访问日志反推——停机写盘是显式意图，豁免 tickFresh 新鲜度闸
	triggerShutdown = "shutdown"
)

// ── 快照文档形状（schemaVersion=1；增量契约——新字段向后兼容）──────────────

// autoSnapshotDoc 单份快照（snap-<ts>.json 顶层）。Evidence 各段与整包同名
// state/* 文件同源同形（字段级对齐，agent 读法与包内一致）
type autoSnapshotDoc struct {
	SchemaVersion int    `json:"schemaVersion"`
	Kind          string `json:"kind"` // "auto-snapshot"
	GeneratedAt   string `json:"generatedAt"`
	// Trigger periodic | stall-recovery（崩溃对账锚：恢复补采=停顿刚结束）
	Trigger string `json:"trigger"`
	// IntervalMin 采集时的配置周期（0=关——只在 dump 交接场景出现，快照本体
	// 关闭时不采）
	IntervalMin int `json:"intervalMin"`
	// Stall 恢复补采的触发停顿记录（trigger=periodic 时 nil）
	Stall *StallRecord `json:"stall,omitempty"`
	Note  string       `json:"note"`
	// Evidence deep-lite 子集（整包各 state/* 的同源子集；内存环在快照时刻的
	// 截面——重启清零前的最后证据）
	Evidence autoSnapshotEvidence `json:"evidence"`
	// Collection 逐段采集账（简版 collection-report：段名/状态/字节/缘由）
	Collection []autoSnapSection `json:"collection"`
}

// autoSnapshotEvidence 快照证据子集（S1 清单 + 评审 A1 补入的两个重启清零环）
type autoSnapshotEvidence struct {
	GoRuntime   *GoRuntimeDoc `json:"goruntime"`
	Routes      *routesDoc    `json:"routes"`
	SelfCheck   any           `json:"selfcheck"`
	Requests    *requestsDoc  `json:"requests"`
	HostHistory *HostHistory  `json:"hostHistory"`
	// HostHistoryLong 粗粒度长环紧凑段（P-20261223-8 S7）：24h 视野，Points 是
	// 无缩进+omitempty 的紧凑 JSON 直嵌——盘上增量百 KB 级，对 10MB × 3 份
	// 预算的挤压可忽略
	HostHistoryLong *autoSnapHostHistoryLong `json:"hostHistoryLong,omitempty"`
	Stalls          *stallsDoc               `json:"stalls"`
	GoroutineDumps  []autoSnapDump           `json:"goroutineDumps"`
	Profiles        autoSnapProfiles         `json:"profiles"`
}

// autoSnapHostHistoryLong 粗环紧凑段（Points 为紧凑序列化的 HostHistoryPoint
// 数组——RawMessage 直嵌，读取语义与 state/host-history.json 同形）
type autoSnapHostHistoryLong struct {
	Status     string          `json:"status"` // ok | skipped
	Reason     string          `json:"reason,omitempty"`
	IntervalMS int64           `json:"intervalMs,omitempty"`
	Capacity   int             `json:"capacity,omitempty"`
	Count      int             `json:"count"`
	Points     json.RawMessage `json:"points"`
	Note       string          `json:"note,omitempty"`
}

// autoSnapDump 内存环 dump 的落盘投影（GoroutineDump.Text 带 json:"-"——
// 那是包内 txt 条目的装箱面，快照 JSON 用显式 text 字段）
type autoSnapDump struct {
	CapturedAt string `json:"capturedAt"`
	TriggerMS  int64  `json:"triggerMs"`
	Bytes      int    `json:"bytes"`
	Truncated  bool   `json:"truncated"`
	Text       string `json:"text"`
}

// autoSnapProfiles 浅文本档案（不采 CPU/binary 深档案——采样窗语义与体积，
// 保留手动 deep=1 通道）
type autoSnapProfiles struct {
	Heap      *autoSnapProfileText `json:"heap,omitempty"`
	Goroutine *autoSnapProfileText `json:"goroutine,omitempty"`
}

type autoSnapProfileText struct {
	Bytes     int64  `json:"bytes"`
	Truncated bool   `json:"truncated"`
	Text      string `json:"text"`
}

// autoSnapSection 简版采集账（整包 CollectionReport 的 ProbeResult 子集形状，
// 字段名对齐：id/status/bytes/note→reason）
type autoSnapSection struct {
	ID     string `json:"id"`
	Status string `json:"status"` // ok | skipped | error
	Bytes  int64  `json:"bytes"`
	Reason string `json:"reason,omitempty"`
}

// buildDoc 组装子集证据（全部复用各域既有 snapshot/render 产物函数——
// 与整包探针同一数据源，零平行实现）
func (s *autoSnapper) buildDoc(now time.Time, trigger string, stall *StallRecord) (*autoSnapshotDoc, []autoSnapSection) {
	report := make([]autoSnapSection, 0, 8)
	addSection := func(id, status string, bytes int64, reason string) {
		report = append(report, autoSnapSection{ID: id, Status: status, Bytes: bytes, Reason: reason})
	}

	// requests / stalls / hosthistory / goruntime / routes：内存环截面。
	// requestsDocOf/stallsDocOf 与整包 render 共用同一文档构造（抽取自原
	// render 函数，零复制）
	reqDoc := requestsDocOf(now, s.red)
	histDoc := HostHistorySnapshot()
	histLong := hostHistoryLongSection()
	watchDoc := stallsDocOf(now)
	rtDoc := GoRuntimeSnapshot(collectSourceService)
	routeDoc := RoutesSnapshot(now, collectSourceService)

	// 浅文本档案（捕获点脱敏：文本面含构建路径）
	profiles := s.captureShallowProfiles()

	// selfcheck：注入面（api 层投影；nil=skipped 占位，缺席即证据同款语义）
	selfCheck := s.selfCheckSection()

	dumps := make([]autoSnapDump, 0, 2)
	snap := WatchdogSnapshot()
	for _, d := range snap.Dumps {
		// 栈文本在 watchdog.captureGoroutines 捕获点已过 Redactor——原样入快照
		//（字段同形直转：autoSnapDump 与 GoroutineDump 字段名/类型一致，仅 JSON
		// 标记不同——Text 在后者带 json:"-"，快照 JSON 需要显式 text 位）
		dumps = append(dumps, autoSnapDump(d))
	}

	doc := &autoSnapshotDoc{
		SchemaVersion: autoSnapSchemaVersion,
		Kind:          "auto-snapshot",
		GeneratedAt:   now.Format(time.RFC3339),
		Trigger:       trigger,
		IntervalMin:   autoSnapshotPeriodMin(),
		Stall:         stall,
		Note: "periodic in-process evidence snapshot (P-20261127-6): the same in-memory rings the diagnostics " +
			"pack renders at export time, persisted so crash/OOM post-mortems keep the last pre-crash window. " +
			"Content was masked at capture time (Redactor.Line) — export mask=0 does not un-mask this file. " +
			"Kept: last " + itoa(autoSnapKeepFiles) + " snapshots + " + itoa(autoSnapDumpKeepFiles) + " stall-time goroutine dumps, total <= " +
			humanBytes(uint64(autoSnapMaxTotalBytes)) + " (byte cap evicts oldest first, but at least " + itoa(autoSnapMinKeepFiles) + " snapshots are always kept)",
		Evidence: autoSnapshotEvidence{
			GoRuntime:       &rtDoc,
			Routes:          &routeDoc,
			SelfCheck:       selfCheck,
			Requests:        &reqDoc,
			HostHistory:     &histDoc,
			HostHistoryLong: histLong,
			Stalls:          &watchDoc,
			GoroutineDumps:  dumps,
			Profiles:        profiles,
		},
	}

	addSection("state/goruntime.json", sectionStatus(rtDoc.Status), int64(len(mustJSON(rtDoc))), "")
	addSection("state/routes.json", sectionStatus(routeDoc.Status), int64(len(mustJSON(routeDoc))), "")
	addSection("state/selfcheck.json", selfCheckStatus(selfCheck), mustJSONLen(selfCheck), selfCheckReason(selfCheck))
	addSection("state/requests.json", "ok", int64(len(mustJSON(reqDoc))), "")
	addSection("state/host-history.json", sectionStatus(histDoc.Status), int64(len(mustJSON(histDoc))), "")
	addSection("host-history-long", sectionStatus(histLong.Status), int64(len(histLong.Points)), hostHistoryLongReason(histLong))
	addSection("state/stalls.json", sectionStatus(watchDoc.Status), int64(len(mustJSON(watchDoc))), "")
	addSection("goroutine-dumps", "ok", int64(len(dumps)), fmt.Sprintf("in-memory ring snapshot (%d dumps)", len(dumps)))
	if profiles.Heap != nil {
		addSection("profiles/heap-text", "ok", profiles.Heap.Bytes, profileReason(profiles.Heap))
	} else {
		addSection("profiles/heap-text", "skipped", 0, "heap profile unavailable")
	}
	if profiles.Goroutine != nil {
		addSection("profiles/goroutine-text", "ok", profiles.Goroutine.Bytes, profileReason(profiles.Goroutine))
	} else {
		addSection("profiles/goroutine-text", "skipped", 0, "goroutine profile unavailable")
	}
	doc.Collection = report // 段账先记满再挂（append 可能扩容，头联会拿到旧切片）
	return doc, report
}

// collectSourceService 快照器的采集源标识（GoRuntimeSnapshot/RoutesSnapshot 的
// source 参数：非 "cli" 即服务进程口径——快照器只活在服务进程内）
const collectSourceService = "api"

// hostHistoryLongSection 粗环紧凑段（未启动=skipped 占位——不装 0）
func hostHistoryLongSection() *autoSnapHostHistoryLong {
	intervalMS, capacity, count, pts, ok := HostHistoryLongCompact()
	if !ok {
		return &autoSnapHostHistoryLong{
			Status: "skipped",
			Reason: "coarse host-history ring not started (the sampler is started by the service lifecycle only)",
			Points: json.RawMessage("[]"),
		}
	}
	return &autoSnapHostHistoryLong{
		Status:     "ok",
		IntervalMS: intervalMS,
		Capacity:   capacity,
		Count:      count,
		Points:     pts,
		Note:       "compact JSON (no indent, omitempty) of the 1-minute x 24h coarse ring; same point shape as state/host-history.json",
	}
}

func hostHistoryLongReason(h *autoSnapHostHistoryLong) string {
	if h.Status == "skipped" {
		return "coarse ring not started"
	}
	return "compact form of the 24h coarse ring (no indent, omitempty)"
}

// WriteShutdownSnapshot 优雅停机的最终快照（P-20261223-8 S7②）：在采样器仍
// 存活时同步采一轮并落盘（trigger=shutdown）。挂点在两条停机路径（信号
// goroutine / shutdownFn——POST /api/shutdown、页面重启、自更新重启共用）内、
// app.Run 的 defer（StopAutoSnapshot 等）之前——停机写盘是显式意图，**豁免
// tickFresh 新鲜度闸**（停顿刚恢复就停机时，新鲜度闸会拒写而内存态证据随之
// 全丢）；周期设置 0（功能关）仍不写——「功能关=零写盘」契约不变。
// 阻塞式：轻量采集（内存环截面 + 浅档案），正常亚秒级返回。
func WriteShutdownSnapshot() {
	autoSnapState.mu.Lock()
	s := autoSnapState.s
	autoSnapState.mu.Unlock()
	if s == nil || autoSnapshotPeriodMin() <= 0 {
		return
	}
	s.writeShutdownSnapshot()
}

// writeShutdownSnapshot 采集 + 原子落盘（失败只记日志——停机链不因诊断面
// 中断）。与快照器 goroutine 并发安全：文件名带进程内单调序号不撞名，
// sweepRetention 竞态最坏是保留计数瞬时偏差（良性）
func (s *autoSnapper) writeShutdownSnapshot() {
	now := s.now()
	doc, _ := s.buildDoc(now, triggerShutdown, latestStallRecord())
	buf, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		slogAutoSnapWarn("marshal shutdown snapshot", err)
		return
	}
	buf = append(buf, '\n')
	name := autoSnapFilePrefix + s.stamp() + autoSnapFileExt
	if err := s.atomicWrite(filepath.Join(s.dir, name), buf); err != nil {
		slogAutoSnapWarn("write shutdown snapshot", err)
		return
	}
	s.sweepRetention()
	slog.Info("diagnostics auto-snapshot: final snapshot written at shutdown", "file", name)
}

// captureShallowProfiles 浅文本档案：heap/goroutine 的 pprof debug=1 文本形态
// （可线性截断），捕获后过 Redactor——与 profilesStep 的 goroutine 文本同一
// captureGoroutineText 原语；heap 文本形态是新捕获点（整包 deep 档用的是
// 二进制形态，采样窗语义不同故不复用 captureBinaryProfile）
func (s *autoSnapper) captureShallowProfiles() autoSnapProfiles {
	var out autoSnapProfiles
	if data, truncated, _, skipped := captureProfileText("heap", autoSnapProfileMaxBytes); skipped == "" {
		text := s.red.Line(string(data))
		out.Heap = &autoSnapProfileText{Bytes: int64(len(text)), Truncated: truncated, Text: text}
	}
	if data, truncated, _, skipped := captureGoroutineText(autoSnapProfileMaxBytes); skipped == "" {
		text := s.red.Line(string(data))
		out.Goroutine = &autoSnapProfileText{Bytes: int64(len(text)), Truncated: truncated, Text: text}
	}
	return out
}

// captureProfileText 通用文本档案捕获（debug=1 + 有界截断）；与
// captureGoroutineText 同形但档案名可指（heap 也走文本形态）
func captureProfileText(name string, capBytes int) (data []byte, truncated bool, bytes int64, skipped string) {
	buf := &limitedBuffer{limit: capBytes}
	if err := writeProfileTo(name, buf, 1); err != nil {
		return nil, false, int64(len(buf.data)), "error: " + err.Error()
	}
	return buf.data, buf.truncated, int64(len(buf.data)), ""
}

// selfCheckSection 注入面 selfcheck（nil provider / nil 结果 = skipped 占位，
// 与 renderRuntimeSections 的 CLI 语义一致：不装作采到了）
func (s *autoSnapper) selfCheckSection() any {
	autoSnapRuntime.mu.Lock()
	p := autoSnapRuntime.selfCheckProvider
	autoSnapRuntime.mu.Unlock()
	if p == nil {
		return json.RawMessage(skippedSelfCheckJSON)
	}
	if v := p(); v != nil {
		return v
	}
	return json.RawMessage(skippedSelfCheckJSON)
}

// skippedSelfCheckJSON selfcheck skipped 占位（与 skippedSection("selfcheck",…)
// 同形——预渲染字面量避免每次构造）
const skippedSelfCheckJSON = `{"status":"skipped","section":"selfcheck","reason":"selfcheck projection not wired (service not fully started, or standalone use)"}`

func selfCheckStatus(v any) string {
	if raw, ok := v.(json.RawMessage); ok && strings.Contains(string(raw), `"skipped"`) {
		return "skipped"
	}
	return "ok"
}

func selfCheckReason(v any) string {
	if selfCheckStatus(v) == "skipped" {
		return "selfcheck projection unavailable"
	}
	return ""
}

func sectionStatus(status string) string {
	if status == "" {
		return "ok"
	}
	return status
}

func profileReason(p *autoSnapProfileText) string {
	if p.Truncated {
		return "linearly truncated at cap (text form stays parseable); masked at capture"
	}
	return "masked at capture (build paths normalized)"
}

func mustJSON(v any) []byte {
	buf, err := json.Marshal(v)
	if err != nil {
		return []byte("{}")
	}
	return buf
}

func mustJSONLen(v any) int64 { return int64(len(mustJSON(v))) }

// ── 原子写 + 环形保留（评审 A2①/A2③）─────────────────────────────────────────

// atomicWrite tmp+rename 原子写：写一半被 kill 不留半截正式文件（.tmp 残留
// 由 sweepRetention 回收）。同目录 tmp 保证 rename 原子性（跨卷 rename 在
// Windows 上退化为拷贝）。0600：证据含主机拓扑，信任域=本机用户
func (s *autoSnapper) atomicWrite(path string, data []byte) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	tmp := path + autoSnapTmpSuffix
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp) // nolog: idempotent-cleanup（失败路径清残件，主错误已返回）
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp) // nolog: idempotent-cleanup
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp) // nolog: idempotent-cleanup
		return err
	}
	return os.Rename(tmp, path)
}

// sweepRetention 环形保留（字节封顶优先于份数、保底 autoSnapMinKeepFiles 份）：
// ① 清 .tmp 残留（写一半被 kill 的现场——单写者设计，sweep 与写同 goroutine
// 串行，无并发写可误删）；② 份数超限删最旧；③ 总量超限按字节删最旧（dump
// 可删至 0，snap 保底 2 份）
func (s *autoSnapper) sweepRetention() {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	type snapFile struct {
		name  string
		bytes int64
	}
	var snaps, dumps []snapFile
	var total int64
	for _, e := range entries {
		name := e.Name()
		if strings.HasSuffix(name, autoSnapTmpSuffix) {
			_ = os.Remove(filepath.Join(s.dir, name)) // nolog: idempotent-cleanup
			continue
		}
		info, err := e.Info()
		if err != nil || info.IsDir() {
			continue
		}
		total += info.Size()
		switch {
		case strings.HasPrefix(name, autoSnapFilePrefix) && strings.HasSuffix(name, autoSnapFileExt):
			snaps = append(snaps, snapFile{name, info.Size()})
		case strings.HasPrefix(name, autoDumpFilePrefix) && strings.HasSuffix(name, autoDumpFileExt):
			dumps = append(dumps, snapFile{name, info.Size()})
		}
	}
	// 文件名时间戳零填充定长 → 字典序=时间序（mtime 不可靠时的稳定序）
	sort.Slice(snaps, func(i, j int) bool { return snaps[i].name < snaps[j].name })
	sort.Slice(dumps, func(i, j int) bool { return dumps[i].name < dumps[j].name })

	remove := func(f snapFile) {
		if err := os.Remove(filepath.Join(s.dir, f.name)); err == nil {
			total -= f.bytes
		}
	}
	// ② 份数兜底（各自上限）
	for len(snaps) > autoSnapKeepFiles {
		remove(snaps[0])
		snaps = snaps[1:]
	}
	for len(dumps) > autoSnapDumpKeepFiles {
		remove(dumps[0])
		dumps = dumps[1:]
	}
	// ③ 字节兜底：删最旧直到达标；snap 保底 autoSnapMinKeepFiles 份、dump 可
	// 清空——全保护时（2 份 snap 已含全部剩余）放弃，份数下限赢过字节封顶
	si, di := 0, 0
	for total > autoSnapMaxTotalBytes && (si < len(snaps) || di < len(dumps)) {
		switch {
		case di < len(dumps):
			remove(dumps[di])
			di++
		case len(snaps)-si > autoSnapMinKeepFiles: // 剩余 snap 数 > 保底数才可删
			remove(snaps[si])
			si++
		default:
			return // 全部剩余都在保护下限内：字节封顶让位（退化声明）
		}
	}
}

// ── 读方面（导出附带 / list 端点 / latest 端点——坏文件容错降级，绝不 500）──

// AutoSnapshotEntry list 条目（时刻/大小/触发源/stall 上下文标记——任务书 S5）
type AutoSnapshotEntry struct {
	File        string       `json:"file"`
	GeneratedAt string       `json:"generatedAt"`
	Trigger     string       `json:"trigger"`
	Bytes       int64        `json:"bytes"`
	Stall       *StallRecord `json:"stall,omitempty"`
}

// autoSnapHeader list 侧轻量解码目标（json.Unmarshal 忽略其余大字段——
// Evidence 可达数 MB，list 只取头）
type autoSnapHeader struct {
	SchemaVersion int          `json:"schemaVersion"`
	Kind          string       `json:"kind"`
	GeneratedAt   string       `json:"generatedAt"`
	Trigger       string       `json:"trigger"`
	Stall         *StallRecord `json:"stall"`
}

// AutoSnapshotListReport 快照目录投影（S5 list 端点 + 前端面板状态）
type AutoSnapshotListReport struct {
	// Dir 归一展示路径（$DATA_DIR 前缀）
	Dir string `json:"dir"`
	// Enabled 快照器运行态；IntervalMin 当前配置周期（0=关）
	Enabled     bool  `json:"enabled"`
	IntervalMin int   `json:"intervalMin"`
	Count       int   `json:"count"`
	TotalBytes  int64 `json:"totalBytes"`
	// Corrupt 解析失败份数（坏文件不是静默消失——计数浮出）
	Corrupt int                 `json:"corrupt"`
	Items   []AutoSnapshotEntry `json:"items"` // 新在前
	Latest  *AutoSnapshotEntry  `json:"latest,omitempty"`
	// LatestReason 无有效快照时的缺席缘由（「缺席即证据」纪律：
	// P-20261126-2 browser.json 同款）
	LatestReason string `json:"latestReason,omitempty"`
}

// AutoSnapshotList 枚举快照存档（新在前）。坏文件计入 Corrupt 不进 Items；
// 目录不存在（新装/刚开启/功能关）= Count 0 + LatestReason 说明
func AutoSnapshotList(dataDir string) AutoSnapshotListReport {
	dir := AutoSnapshotDir(dataDir)
	rep := AutoSnapshotListReport{
		Dir:         "$DATA_DIR/diagnostics/auto",
		Enabled:     AutoSnapshotRunning(),
		IntervalMin: autoSnapshotPeriodMin(),
		Items:       []AutoSnapshotEntry{},
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		// 缺席缘由里的系统错误原文含绝对路径——归一 $DATA_DIR 再出门（与包内
		// 路径归一同一纪律）
		rep.LatestReason = "no snapshot directory yet (feature disabled, just enabled, or fresh install) — " + normalizeDataDirPath(err.Error(), dataDir)
		return rep
	}
	var names []string
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, autoSnapFilePrefix) && strings.HasSuffix(name, autoSnapFileExt) && !strings.HasSuffix(name, autoSnapTmpSuffix) {
			names = append(names, name)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names))) // 新在前
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			rep.Corrupt++
			continue
		}
		var h autoSnapHeader
		if err := json.Unmarshal(data, &h); err != nil || h.Kind != "auto-snapshot" {
			rep.Corrupt++
			continue
		}
		entry := AutoSnapshotEntry{
			File:        name,
			GeneratedAt: h.GeneratedAt,
			Trigger:     h.Trigger,
			Bytes:       int64(len(data)),
			Stall:       h.Stall,
		}
		rep.Items = append(rep.Items, entry)
		rep.TotalBytes += entry.Bytes
		rep.Count++
	}
	// dump 文本占用一并计入（目录真实占用=面板「占用」读数）
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), autoDumpFilePrefix) {
			if info, err := e.Info(); err == nil {
				rep.TotalBytes += info.Size()
			}
		}
	}
	if rep.Count > 0 {
		latest := rep.Items[0]
		rep.Latest = &latest
	} else {
		rep.LatestReason = "no valid snapshot on disk (feature just enabled, snapshots purged, or every file failed to parse)"
	}
	return rep
}

// normalizeDataDirPath 读方缘由文本的路径归一（DataDir→$DATA_DIR；与包内
// 路径归一同一出口纪律——缘由会进 manifest/端点响应）
func normalizeDataDirPath(s, dataDir string) string {
	if dataDir == "" {
		return s
	}
	return strings.ReplaceAll(s, dataDir, "$DATA_DIR")
}

// AutoSnapshotFile latest 读结果（Reason 空=有效；非空=absent 缘由）
type AutoSnapshotFile struct {
	Name        string
	GeneratedAt string
	Trigger     string
	Bytes       int64
	Content     []byte
	Reason      string
}

// LatestAutoSnapshot 读最近一份有效快照（导出附带 + latest 端点共用）。
// 读方契约：坏文件/超限/缺席一律 Reason 非空返回，绝不 500——「缺席即证据」
func LatestAutoSnapshot(dataDir string) AutoSnapshotFile {
	dir := AutoSnapshotDir(dataDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return AutoSnapshotFile{Reason: "no snapshot directory yet (feature disabled, just enabled, or fresh install)"}
	}
	var names []string
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, autoSnapFilePrefix) && strings.HasSuffix(name, autoSnapFileExt) && !strings.HasSuffix(name, autoSnapTmpSuffix) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return AutoSnapshotFile{Reason: "no snapshot file on disk (feature just enabled or snapshots purged)"}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	name := names[0]
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return AutoSnapshotFile{Reason: "latest snapshot unreadable: " + normalizeDataDirPath(err.Error(), dataDir)}
	}
	var h autoSnapHeader
	if err := json.Unmarshal(data, &h); err != nil || h.Kind != "auto-snapshot" {
		return AutoSnapshotFile{Reason: fmt.Sprintf("latest snapshot %s failed to parse (truncated write is impossible by tmp+rename design; manual corruption or disk fault) — take an older snapshot or wait for the next round", name)}
	}
	if int64(len(data)) > autoSnapAttachMaxBytes {
		return AutoSnapshotFile{Reason: fmt.Sprintf("latest snapshot %s is %s, above the %s attach cap — not attached (full file remains on disk at $DATA_DIR/diagnostics/auto/%s)", name, humanBytes(uint64(len(data))), humanBytes(uint64(autoSnapAttachMaxBytes)), name)}
	}
	return AutoSnapshotFile{
		Name:        name,
		GeneratedAt: h.GeneratedAt,
		Trigger:     h.Trigger,
		Bytes:       int64(len(data)),
		Content:     data,
	}
}

// ── 日志（快照采集失败走日志不广播，不新增事件——任务书纪律）────────────────

func slogAutoSnapWarn(what string, err error) {
	slog.Warn("diagnostics auto-snapshot: "+what+" failed", "err", err)
}
