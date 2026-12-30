package diagnostics

import (
	"encoding/json"
	"fmt"
)

// 进程内时间线派生文件装配（P-20261124-1 S1②③④）：requests.json / stalls.json /
// goroutine 栈 / share-health —— 全部来自进程内存环，导出时才落盘。
//
// 与 collector.go 分开的理由：collector 的职责是「文件枚举 + 预算 + manifest +
// zip」，进程内观测是另一套数据源（无文件、无 stat、无读盘），混写会让两边的
// 预算/失败模型互相污染。collector.go 也守着 800 行体量纪律。

// derivedSection 一个派生文件（名字/内容/缘由）
type derivedSection struct {
	Name    string
	Content string
	Reason  string
}

// inProcessDerivedSections 进程内时间线派生文件
func inProcessDerivedSections(opts Options, red *Redactor) []derivedSection {
	out := []derivedSection{
		{
			Name:    "state/requests.json",
			Content: renderRequestsJSON(opts.Now, red),
			Reason:  "in-process ring: only duration>=1s / status>=500 / panic requests (200 entries); never query/body/header",
		},
		{
			Name:    "state/stalls.json",
			Content: renderStallsJSON(opts.Now, red),
			Reason:  "in-process watchdog: wall vs monotonic clock deltas, 1s sampling, stalls>=2s (32 entries); goroutine profiles are separate entries",
		},
		{
			Name:    "state/store-write.json",
			Content: renderStoreWriteJSON(),
			Reason:  "filestore atomicWrite latency per kind (writes/errors/total/max, >=100ms slow samples, audit-index build stats) — how long a single storage write takes",
		},
	}
	snap := WatchdogSnapshot()
	for i, d := range snap.Dumps {
		header := fmt.Sprintf("# goroutine profile captured after a %dms stall at %s (pprof debug=1: identical stacks aggregated)\n"+
			"# truncated=%t bytes=%d — build paths normalized; tokens are not claimed to be absent, they are never read from goroutines\n\n",
			d.TriggerMS, d.CapturedAt, d.Truncated, d.Bytes)
		out = append(out, derivedSection{
			Name:    fmt.Sprintf("state/goroutine-stalls-%02d.txt", i+1),
			Content: header + d.Text,
			Reason:  "derived at export time only (never written while stalled); ring keeps at most 3, at most one capture per 10 minutes",
		})
	}
	return out
}

// runtimeDerivedSections 注入面派生文件（share-health / self-probe / ws-attach）
func runtimeDerivedSections(opts Options) []derivedSection {
	var shareHealth, selfProbe, wsAttach any
	if opts.Runtime != nil {
		shareHealth = opts.Runtime.ShareHealth
		selfProbe = opts.Runtime.SelfProbe
		wsAttach = opts.Runtime.WSAttach
	}
	return []derivedSection{
		{
			Name:    "state/share-health.json",
			Content: renderShareHealthJSON(shareHealth),
			Reason:  "GET /api/share stage timings + slow share items (recent 20 + slowest 20); no token/path/query",
		},
		{
			Name:    "state/self-probe.json",
			Content: renderSelfProbeJSON(selfProbe),
			Reason:  "TCP reachability only (1s dial to addresses the instance is bound to) — does NOT validate certificates or external routing",
		},
		{
			Name:    "state/ws-attach.json",
			Content: renderWSAttachJSON(wsAttach),
			Reason:  "terminal WS scrollback replay timings (bytes/frames/duration per attach/reconnect, single-frame and chunked paths) — how long until history is visible after reconnect",
		},
	}
}

// renderWSAttachJSON 终端 WS 回放计时（nil = 未装配写 skipped——CLI 形态语义，
// 不写空对象）
func renderWSAttachJSON(v any) string {
	if v == nil {
		return `{"status":"skipped","reason":"terminal WS attach stats not assembled (offline collection, or the projection was not wired in this process)"}` + "\n"
	}
	return marshalAnyJSON(v)
}

// renderSelfProbeJSON 自连接探测结果（nil = 未做/不可用，写 skipped）
func renderSelfProbeJSON(v any) string {
	if v == nil {
		return `{"status":"skipped","reason":"self-probe not run (offline CLI collection, or diagnostics request not in deep mode)"}` + "\n"
	}
	return marshalAnyJSON(v)
}

// marshalAnyJSON 通用 JSON 渲染（注入面是 any：api 层投影/本地结构都可）
func marshalAnyJSON(v any) string {
	buf, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "{}\n"
	}
	return string(buf) + "\n"
}

// renderShareHealthJSON 分享管理接口的阶段耗时（nil = 未装配写 skipped，
// 不写空对象——reader 不用猜「0 次慢调用」还是「没采」）
func renderShareHealthJSON(v any) string {
	if v == nil {
		return `{"status":"skipped","reason":"GET /api/share not assembled in this process (share module not started, or offline collection)"}` + "\n"
	}
	return marshalAnyJSON(v)
}

// 三处派生注入的编排单元（P-20261127-2 derived 段）：原 Plan() 装配段内的
// inProcessDerivedSections/runtimeDerivedSections/opts.ClientReport 三处直接
// 调用收编为 derived 编排单元——执行位（走查面之后、装配之前）与载荷位
// （装配段按现序装箱）分离，黑板是两者的桥。
type inProcessDerivedStep struct{}

func (inProcessDerivedStep) id() string       { return "derived-in-process" }
func (inProcessDerivedStep) kind() string     { return "derived" }
func (inProcessDerivedStep) phase() stepPhase { return phaseDerived }

func (inProcessDerivedStep) run(env *stepEnv) {
	// 进程内时间线（requests/stalls/goroutine 栈）：进程内存环，导出时才落盘
	env.board.inProcessSections = inProcessDerivedSections(env.opts, env.red)
}

type runtimeDerivedStep struct{}

func (runtimeDerivedStep) id() string       { return "derived-runtime" }
func (runtimeDerivedStep) kind() string     { return "derived" }
func (runtimeDerivedStep) phase() stepPhase { return phaseDerived }

func (runtimeDerivedStep) run(env *stepEnv) {
	// 注入面派生文件（share-health / self-probe）
	env.board.runtimeSections = runtimeDerivedSections(env.opts)
}

type clientReportStep struct{}

func (clientReportStep) id() string       { return "derived-client-report" }
func (clientReportStep) kind() string     { return "derived" }
func (clientReportStep) phase() stepPhase { return phaseDerived }

func (clientReportStep) run(env *stepEnv) {
	// 浏览器侧报告关联（P-20261126-2 S2）：nil = ?clientReport=1 不在场
	// （装配段不产生条目——缺席即证据，恒注 absent 会稀释判别语义）。
	// P-20261207-3：终端事件取证（terminalEvents）是同一族条件性注入面
	// （同一次导出、同一条 cookie 链、前端同批双 POST）——在本单元一并
	// 装箱，不另立 step（注册表快照/契约零扰动；两载荷三态语义逐条独立）
	env.board.clientReport = env.opts.ClientReport
	env.board.terminalEvents = env.opts.TerminalEvents
}
