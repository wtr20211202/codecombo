package system

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"codecombo/server/agentops"
	shareapi "codecombo/server/api/share"
	terminalapi "codecombo/server/api/terminal"
	"codecombo/server/api/watchapi"
	"codecombo/server/config"
	"codecombo/server/diagnostics"
	"codecombo/server/middleware"
	"codecombo/server/store"
	"codecombo/server/terminal"

	"github.com/gin-gonic/gin"
)

// 诊断包导出（P-20261122-10 S2a「全量日志 + 基础运行态」）：一站式排障入口。
//
//	GET /api/system/diagnostics/export?days=&mask=&probe=
//	  - 缺省：流式回一个 zip（application/zip），内容见 server/diagnostics 包
//	    的 README（随包携带）
//	  - probe=1：只回 manifest 级体量预览 JSON（不打包/不分析/不起命令），
//	    agent 先看体量再决定要不要拉几十 MB 的流式响应
//
// 鉴权：继承 /api/system/* 四件套（router.go 全局 api 组的 LockCSRF +
// LockMiddleware + TokenAuth + AgentGuard）——诊断包含日志原文与运行态，
// 与 servicelogs 同级管理面；**不入 guardedRoutes**（不是高危写面，但外发
// 动作必须留痕）：每次导出成功/失败都 AuditAppend 一条 diagnostics.export。
//
// 为什么不塞进 servicelogs.go：那是 336 行的只读查看器，导出是另一个职责
// （体量预算/流式/单飞/审计）；采集逻辑全在 server/diagnostics（CLI
// `codecombo diagnostics` 复用同一套 collector——服务起不来时端点不可达，
// 离线采集是本案的一半价值）。
//
// 单飞 + 冷却：导出是 20s 级、几十 MB 的流式响应，双击/多标签并发会把磁盘
// IO 与内存复制放大数倍。单飞互斥（409）+ 30s 冷却（429 + Retry-After）——
// 与既有导出族「一次动作一次审计」姿态一致。

const (
	// diagDefaultDays 按日日志默认天数（必改A：默认 3，上限 settings.logRetentionDays）
	diagDefaultDays = 3
	// diagMaxDays 请求侧天数硬上限（再大也只在 retention 内，这里防病态入参）
	diagMaxDays = 31
	// diagCooldown 两次导出的最小间隔
	diagCooldown = 30 * time.Second
	// diagExportBudget 整包采集预算（必改C：整包 20s）
	diagExportBudget = 20 * time.Second
	// diagDeepBudget 深度诊断预算（P-20261124-1 S3④）：host-history/TLS 全窗
	// 扫描/self-probe 追加约 10s——导出路由同步豁免 WriteTimeout 60s
	diagDeepBudget = 30 * time.Second
)

// 诊断运行时注入（P-20261124-1 S3②③）：证书路径/监听形态/绑定地址只在组合根
// 可知（CLI 覆盖优先于 config），api/system 经此桥读取，不重读 config/env。
// 启动期一次写、请求期只读（mutex 仅为测试可复位）。
var diagRuntimeTLS struct {
	mu       sync.RWMutex
	certFile string
	tlsOn    bool
	host     string
	port     int
}

// SetDiagnosticsTLS 组合根装配 TLS/监听信息（server/app/app.go 在证书解析后调用）
func SetDiagnosticsTLS(certFile string, tlsOn bool, host string, port int) {
	diagRuntimeTLS.mu.Lock()
	diagRuntimeTLS.certFile = certFile
	diagRuntimeTLS.tlsOn = tlsOn
	diagRuntimeTLS.host = host
	diagRuntimeTLS.port = port
	diagRuntimeTLS.mu.Unlock()
}

func diagnosticsTLSSnapshot() (certFile string, tlsOn bool, host string, port int) {
	diagRuntimeTLS.mu.RLock()
	defer diagRuntimeTLS.mu.RUnlock()
	return diagRuntimeTLS.certFile, diagRuntimeTLS.tlsOn, diagRuntimeTLS.host, diagRuntimeTLS.port
}

// diagDeepEnabled ?deep=1 / true（与 probe/mask 同款宽松解析）
func diagDeepEnabled(raw string) bool {
	return diagFlagEnabled(raw)
}

// diagFlagEnabled 布尔 query 参数的宽松解析（1/true，缺省 false）——deep 与
// clientReport（P-20261126-2 S2）共用同一口径
func diagFlagEnabled(raw string) bool {
	v := strings.ToLower(strings.TrimSpace(raw))
	return v == "1" || v == "true"
}

// diagLastRun 最近一次导出动作的结局（状态端点 lastRun 字段：只有计数与时间；
// errCode 是稳定分类标记——agent/前端可编程分支，errMsg 经 Redactor 脱敏 +
// 截断，无路径无令牌）
type diagLastRun struct {
	StartedAt  string `json:"startedAt"` // RFC3339，acquire 时刻（与冷却同基准）
	DurationMS int64  `json:"durationMs"`
	Bytes      int64  `json:"bytes"`
	Entries    int    `json:"entries"`
	// ErrCode plan_failed | write_failed | client_aborted；成功为空
	ErrCode string `json:"errCode,omitempty"`
	// ErrMsg 脱敏后的英文短文本，只作失败类别下的次要详情行
	ErrMsg string `json:"errMsg,omitempty"`
}

// 导出结局的稳定分类标记（S3）：前端按类别映射 i18n 键，不直出英文错误串
const (
	diagRunErrPlanFailed    = "plan_failed"
	diagRunErrWriteFailed   = "write_failed"
	diagRunErrClientAborted = "client_aborted"
)

// diagRunOutcome 一次导出动作的结局原料（releaseDiagExport 时并入 lastRun）
type diagRunOutcome struct {
	bytes   int64
	entries int
	errCode string
	errMsg  string
}

// diagExportState 导出闸门（进程级：单飞 + 冷却）+ 最近结局记账。用 mutex 而非
// atomic，因为「判定 + 落 startedAt」与「结局并入 lastRun」都必须原子
var diagExportState struct {
	mu        sync.Mutex
	running   bool
	startedAt time.Time   // 当前/最近一次导出的开始时刻——冷却基准（acquire 即入账，既有语义）
	lastRun   diagLastRun // 最近一次已完结导出的结局
	hasLast   bool        // lastRun 是否已有完结记录（零值结构与「尚未跑过」不可分）
}

// acquireDiagExport 申请一次导出（ok=false 时 retryAfter>0 表示冷却剩余）
func acquireDiagExport(now time.Time) (ok bool, retryAfter time.Duration) {
	diagExportState.mu.Lock()
	defer diagExportState.mu.Unlock()
	if diagExportState.running {
		return false, 0
	}
	if !diagExportState.startedAt.IsZero() {
		if wait := diagCooldown - now.Sub(diagExportState.startedAt); wait > 0 {
			return false, wait
		}
	}
	diagExportState.running = true
	diagExportState.startedAt = now
	return true, 0
}

// releaseDiagExport 结束单飞并把本次结局并入 lastRun（P-20261223-2 S3）：
// bytes/entries 由调用方计数 writer 收集，errCode/errMsg 由调用方分类脱敏；
// startedAt/durationMs 以闸门入账为准（冷却同基准）
func releaseDiagExport(outcome diagRunOutcome) {
	diagExportState.mu.Lock()
	defer diagExportState.mu.Unlock()
	diagExportState.running = false
	run := diagLastRun{
		Bytes: outcome.bytes, Entries: outcome.entries,
		ErrCode: outcome.errCode, ErrMsg: outcome.errMsg,
	}
	if !diagExportState.startedAt.IsZero() {
		run.StartedAt = diagExportState.startedAt.Format(time.RFC3339)
		run.DurationMS = time.Since(diagExportState.startedAt).Milliseconds()
	}
	diagExportState.lastRun = run
	diagExportState.hasLast = true
}

// diagMaskEnabled mask 参数语义与 servicelogs 逐字一致：缺省开，0/false 显式关
func diagMaskEnabled(raw string) bool {
	v := strings.ToLower(strings.TrimSpace(raw))
	return v != "0" && v != "false"
}

// diagAutoSnapshotEnabled 自动快照附带开关（P-20261127-6）：缺省开（与 mask
// 同款「缺省开、0/false 显式关」），autoSnapshot=0/false 不附带——manifest
// 不产生 auto/latest-snapshot.json 条目（与 clientReport 不在场语义一致）
func diagAutoSnapshotEnabled(raw string) bool {
	return diagMaskEnabled(raw)
}

// diagDays 解析天数：非正/非法回落默认，超硬上限钳制（真上限是 retention）
func diagDays(raw string) int {
	n := diagDefaultDays
	if v, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && v > 0 {
		n = v
	}
	if n > diagMaxDays {
		n = diagMaxDays
	}
	return n
}

// diagLogRetentionDays settings.logRetentionDays（同 app.go dailyHandler 的动态
// 读取口：留存 1 天的实例不该被导成 3 天——那 2 天本来就不该存在）
func diagLogRetentionDays() int {
	if s := store.Get(); s != nil {
		if sc := s.Settings.Get(); sc != nil {
			return sc.Server.LogRetentionDaysOrDefault()
		}
	}
	return config.DefaultLogRetentionDays
}

// diagProjection 运行态注入面的单项投影（名字 + 只读采集函数 + 装配位）。
// run 返回 error = 投影不可用（如实注记、不失败、导出照常）；超时由统一的
// 截止包装处置（置 nil + TimedOut/Probes 记账）
type diagProjection struct {
	name string
	// deepOnly 仅深度档采集（self-probe 同款）；shallow 直接跳过不计时
	deepOnly bool
	run      func() (any, error)
	// assign 投影值回填 RuntimeInputs 的装配位
	assign func(rt *diagnostics.RuntimeInputs, v any)
}

// diagStandardProjections 全量投影注册表（序 = 探针行转登序）：全部复用既有
// 只读投影（ingress/egress/selfcheck/update-status/终端会话/share/watcher/
// self-probe），本表只做装配，不新造读取路径
func diagStandardProjections() []diagProjection {
	return []diagProjection{
		{name: "ingress", run: func() (any, error) { return IngressProjection() },
			assign: func(rt *diagnostics.RuntimeInputs, v any) { rt.Ingress = v }},
		{name: "egress", run: func() (any, error) { return EgressProjection() },
			assign: func(rt *diagnostics.RuntimeInputs, v any) { rt.Egress = v }},
		{name: "selfcheck", run: func() (any, error) { return SelfCheckReport(), nil },
			assign: func(rt *diagnostics.RuntimeInputs, v any) { rt.SelfCheck = v }},
		{name: "updateStatus", run: func() (any, error) { return updateStatusData(), nil },
			assign: func(rt *diagnostics.RuntimeInputs, v any) { rt.UpdateStatus = v }},
		{name: "terminalSessions", run: func() (any, error) { return diagTerminalSessions(), nil },
			assign: func(rt *diagnostics.RuntimeInputs, v any) { rt.TerminalSessions = v }},
		// 运行态子健康（P-20261124-1 S1⑥）：share 全阶段计时 + watcher 统计。
		// 两者都由各自包/桥导出「无 token/无路径」的计数面；未装配时各自写 skipped
		{name: "shareHealth", run: func() (any, error) { return shareapi.ShareHealthStats(), nil },
			assign: func(rt *diagnostics.RuntimeInputs, v any) { rt.ShareHealth = v }},
		{name: "watcher", run: func() (any, error) { return watchapi.WatcherStats(), nil },
			assign: func(rt *diagnostics.RuntimeInputs, v any) { rt.Watcher = v }},
		// 终端 WS 回放计时（P-20261223-8 S4）：api/terminal 包内存环的只读快照
		// （字节/帧数/耗时，无会话 id 无输出字节）
		{name: "wsAttach", run: func() (any, error) { return terminalapi.WSAttachStatsSnapshot(), nil },
			assign: func(rt *diagnostics.RuntimeInputs, v any) { rt.WSAttach = v }},
		{name: "selfProbe", deepOnly: true, run: func() (any, error) {
			_, tlsOn, host, port := diagnosticsTLSSnapshot()
			return runSelfProbe(host, port, tlsOn), nil
		}, assign: func(rt *diagnostics.RuntimeInputs, v any) { rt.SelfProbe = v }},
	}
}

// diagProjectionsFor 投影清单供给（测试可整表替换——注入慢投影验证有界闸）
var diagProjectionsFor = diagStandardProjections

// diagProjectionTimeout 单项投影上限（P-20261223-2 S1）：任一投影读盘慢都不得
// 把单飞闸占住超过这个时长（用户 12-21 实况：无界投影把闸占住 35 分钟、
// 14 次重试全 409、应用一直显示「已开始」）
const diagProjectionTimeout = 5 * time.Second

// diagRuntimeInputs 运行态注入面：每项投影经截止时间包装执行（单项上限
// diagProjectionTimeout 且不越过整包 Deadline）——超时项置 nil、名字记进
// TimedOut、耗时记进 Probes（S2：orchestrate 建表后转登 runtime:<name> 探针行）。
// deadline 零值（非导出调用方）退化为单项 5s 上限
func diagRuntimeInputs(deep bool, deadline time.Time) *diagnostics.RuntimeInputs {
	rt := &diagnostics.RuntimeInputs{}
	for _, proj := range diagProjectionsFor() {
		if proj.deepOnly && !deep {
			continue
		}
		start := time.Now()
		itemDeadline := start.Add(diagProjectionTimeout)
		if !deadline.IsZero() && itemDeadline.After(deadline) {
			itemDeadline = deadline
		}
		// 投影结果经包装结构携带——区分「投影报了不可用」与「值为 nil」，
		// error 路径如实注记（同既有「… projection unavailable: …」口径）
		type projOutcome struct {
			v   any
			err error
		}
		out, timedOut := diagnostics.RunDeadline(itemDeadline, func() projOutcome {
			v, err := proj.run()
			return projOutcome{v: v, err: err}
		})
		elapsed := time.Since(start).Milliseconds()
		if timedOut {
			rt.TimedOut = append(rt.TimedOut, proj.name)
			rt.Probes = append(rt.Probes, diagnostics.RuntimeProbe{
				Name: proj.name, DurationMS: elapsed, Status: string(diagnostics.ProbeTimeout),
			})
			continue
		}
		rt.Probes = append(rt.Probes, diagnostics.RuntimeProbe{
			Name: proj.name, DurationMS: elapsed, Status: string(diagnostics.ProbeOK),
		})
		if out.err != nil {
			rt.Notes = append(rt.Notes, proj.name+" projection unavailable: "+out.err.Error())
			continue
		}
		proj.assign(rt, out.v)
	}
	return rt
}

// diagProjectRoots 项目根清单（host.json 挂载点判定的上下文）：只读 store
// 既有 List，不 stat、不递归；失败如实返回空（host.json 仍可报 / 与数据目录）
func diagProjectRoots() []string {
	st := store.Get()
	if st == nil || st.Project == nil {
		return nil
	}
	list, err := st.Project.List()
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, p := range list {
		if strings.TrimSpace(p.Path) != "" {
			out = append(out, p.Path)
		}
	}
	return out
}

// diagTerminalSessions 终端会话摘要（S2b⑥）：数量/状态，**绝不含**会话 id /
// 名称 / 项目路径 / 输出——排障要的是「有没有会话、几个在跑、什么形态」，不是
// 用户终端里的内容。
//
// 口径与 GET /api/terminals/running-count、whoami 配额块同源（OscRunningState /
// RunningState / MaxSessions），不新造状态判定。单次 ListSessions 快照内聚合
// （列表有界 ≤ MaxSessions，读路径零额外分配）。
func diagTerminalSessions() map[string]any {
	sessions := terminal.DefaultManager.ListSessions()
	byKind := map[string]int{}
	byOrigin := map[string]int{}
	byBackend := map[string]int{}
	oscRunning := 0
	probeRunning := 0
	probeKnown := 0
	probeUnknown := 0
	for _, s := range sessions {
		byKind[s.Kind]++
		byOrigin[s.Origin]++
		byBackend[s.Backend]++
		if running, _ := s.OscRunningState(); running {
			oscRunning++
		}
		if running, known := s.RunningState(); known {
			probeKnown++
			if running {
				probeRunning++
			}
		} else {
			probeUnknown++
		}
	}
	return map[string]any{
		"total":  len(sessions),
		"max":    terminal.MaxSessions(),
		"byKind": byKind, "byOrigin": byOrigin, "byBackend": byBackend,
		// oscRunning / probe* 是同快照内的两种运行态来源：OSC 133 帧（三平台
		// 一致）与前台进程探测（平台受限，Windows 恒 unknown）——分开报，
		// 避免把「探测不了」写成「空闲」
		"oscRunning":   oscRunning,
		"oscIdle":      len(sessions) - oscRunning,
		"probeRunning": probeRunning,
		"probeIdle":    probeKnown - probeRunning,
		"probeUnknown": probeUnknown,
		"note":         "counts/status only — no session ids, names, paths or output",
	}
}

// DiagnosticsExport GET /api/system/diagnostics/export —— 诊断包导出/体量探针
func DiagnosticsExport(c *gin.Context) {
	deep := diagDeepEnabled(c.Query("deep"))
	// &cpu=1（P-20261126-3 S3/B1）：deep 档显式追加 5s CPU 档案（时长可注入，
	// 默认 CPUProfileDurationDefault）；仅 deep 生效，shallow 忽略。
	// 预算口径：diagDeepBudget **不因 cpu=1 延长**——显式扣减 5s 采样窗
	// （剩余探针可用窗 = 30s − 5s，采样与采集重叠执行），README 注明
	// 「采的是导出窗口内 5s、含导出自身 CPU」。
	cpuProfile := deep && diagDeepEnabled(c.Query("cpu"))
	certFile, tlsOn, _, _ := diagnosticsTLSSnapshot()
	opts := diagnostics.Options{
		DataDir:           config.DataDir(),
		Version:           buildVersion,
		LogDays:           diagDays(c.Query("days")),
		MaxLogDays:        diagLogRetentionDays(),
		Mask:              diagMaskEnabled(c.Query("mask")),
		Source:            "api",
		EffectiveLogLevel: EffectiveLogLevel(),
		Deep:              deep,
		CPUProfile:        cpuProfile,
		ProjectRoots:      diagProjectRoots(),
		TLSCertFile:       certFile,
		TLSEnabled:        tlsOn,
	}

	// 体量探针：不占单飞/冷却（无 IO 放大），只 stat + 截断决策
	if diagFlagEnabled(c.Query("probe")) {
		report, err := diagnostics.Probe(opts)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"err": "internal", "msg": err.Error()})
			return
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, gin.H{"data": report})
		return
	}

	// 浏览器侧报告关联（P-20261126-2 S2）：?clientReport=1 条件携带——参数
	// 不在场 section=nil（manifest 不产生 browser.json 条目）；在场则读
	// sc_diag_session cookie 关联 5 分钟会话窗内最近一份报告（attached）或
	// 注 absent+reason（fail-closed，导出照常 200）。脱敏随包 mask 开关在
	// 导出侧逐值执行（diagClientReportSection 注释）
	clientReportSection, clientReportMarker := diagClientReportSection(c, config.DataDir(), opts.Mask)
	opts.ClientReport = clientReportSection

	// 终端事件取证关联（P-20261207-3）：?terminalEvents=1 条件携带，三态同
	// clientReport（off=不产生条目 / absent+reason / attached）——pane 级终端
	// 事件环（渲染侧闪源取证）随包直读面，与 browser.json 相互独立判态
	terminalEventsSection, terminalEventsMarker := diagTerminalEventsSection(c, config.DataDir(), opts.Mask)
	opts.TerminalEvents = terminalEventsSection

	// 自动快照附带（P-20261127-6）：默认附带最近一份周期落盘证据
	//（auto/latest-snapshot.json derived 条目）；autoSnapshot=0 显式关。
	// 与周期设置 agentDiagAutoSnapshotMin 是两个控制面（附带开关 × 采集周期，
	// 命名域统一 autoSnapshot 族防混淆——评审 A3）；参数不在场 = 附带开
	//（diagMaskEnabled 同款「缺省开、0/false 显式关」语义，clientReport 的
	// 「不在场不产生条目」反向口径——附带默认是有值证据，缺席才是异常）
	opts.AutoSnapshot = diagAutoSnapshotEnabled(c.Query("autoSnapshot"))

	maskOn := opts.Mask
	// 预算与请求 ctx 在取闸之前建立（P-20261223-2 S1）：单飞闸持有时长 =
	// 运行态注入 + Plan 采集 + zip 写出，三者共用同一 Deadline——闸不再被
	// 无界读盘占住，期间的重试不再必然 409（用户 12-21 实况：闸被占 35 分钟、
	// 14 次重试全 409、应用一直显示「已开始」）
	budget := diagExportBudget
	if deep {
		budget = diagDeepBudget
	}
	now := time.Now()
	opts.Now = now
	opts.Deadline = now.Add(budget)
	ctx, cancel := context.WithTimeout(c.Request.Context(), budget)
	defer cancel()

	ok, retryAfter := acquireDiagExport(now)
	if !ok {
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(int(retryAfter.Seconds()+0.5)))
			c.JSON(http.StatusTooManyRequests, gin.H{
				"err": "cooldown",
				"msg": fmt.Sprintf("diagnostics export cooling down, retry in %ds (one export per %ds)", int(retryAfter.Seconds()+0.5), int(diagCooldown.Seconds())),
			})
			return
		}
		c.JSON(http.StatusConflict, gin.H{
			"err": "busy",
			"msg": "diagnostics export already in progress (single-flight — one export at a time)",
		})
		return
	}
	var outcome diagRunOutcome
	defer func() { releaseDiagExport(outcome) }()

	// 运行态注入面：逐项 5s 截止包装（S1）——超时项置 nil 并记 TimedOut/Probes，
	// renderRuntime 对其写显式 skipped 占位（runtime.json 不再静默省略键），导出照常
	opts.Runtime = diagRuntimeInputs(deep, opts.Deadline)

	bundle, err := diagnostics.Plan(ctx, opts)
	if err != nil {
		outcome.errCode = diagRunErrPlanFailed
		outcome.errMsg = diagSanitizeErrMsg(err.Error(), opts)
		c.JSON(http.StatusInternalServerError, gin.H{"err": "internal", "msg": err.Error()})
		return
	}

	name := "codecombo-diagnostics-" + now.Format("20060102-150405") + ".zip"
	c.Header("Content-Type", "application/zip")
	// 下载名是服务端常量（时间戳），unquoted-token 形式即安全
	c.Header("Content-Disposition", "attachment; filename="+name)
	c.Header("Cache-Control", "no-store")

	cw := &diagCountWriter{w: c.Writer}
	writeErr := bundle.WriteZip(cw)
	outcome.bytes = cw.n
	outcome.entries = len(bundle.Manifest.Entries)
	// browser=off|absent|attached 是关联态元数据不是内容（P-20261126-2 S2：
	// 审计沿用 diagnostics.export 只记字节/条目口径）
	detail := fmt.Sprintf("bytes=%d entries=%d days=%d mask=%t deep=%t cpu=%t browser=%s termEvents=%s", cw.n, len(bundle.Manifest.Entries), opts.LogDays, maskOn, deep, cpuProfile, clientReportMarker, terminalEventsMarker)
	if writeErr != nil {
		// 流式输出中途失败：已写字节无法撤回，只能断连；审计按 failure 入账
		//——「导出动作发生过」比结果更重要。结局分类（S3）：客户端断开
		//（下载条「网站出了问题」的服务端真身）与真实写盘失败分开记账——
		// 前者重试通常有效，后者多半是磁盘/权限问题
		if c.Request.Context().Err() != nil {
			outcome.errCode = diagRunErrClientAborted
		} else {
			outcome.errCode = diagRunErrWriteFailed
		}
		outcome.errMsg = diagSanitizeErrMsg(writeErr.Error(), opts)
		middleware.AuditAppend(c, store.AuditEvent{
			Action: store.AuditDiagnosticsExport,
			Result: store.AuditResultFailure,
			IP:     c.ClientIP(),
			Detail: detail + " err=" + writeErr.Error(),
		})
		// 响应头已发出，不能再回 JSON；连接由 gin/net-http 收尾
		return
	}
	middleware.AuditAppend(c, store.AuditEvent{
		Action: store.AuditDiagnosticsExport,
		Result: store.AuditResultSuccess,
		IP:     c.ClientIP(),
		Detail: detail,
	})
}

// diagCountWriter 已写字节计数（审计 Detail 与流式体量如实记账）
type diagCountWriter struct {
	w http.ResponseWriter
	n int64
}

func (d *diagCountWriter) Write(p []byte) (int, error) {
	n, err := d.w.Write(p)
	d.n += int64(n)
	return n, err
}

// diagErrMsgMaxRunes 状态端点 errMsg 的长度上限（短文本详情行，非完整错误串）
const diagErrMsgMaxRunes = 240

// diagSanitizeErrMsg 状态端点 errMsg 的收口：既有 Redactor 逐行脱敏（token 遮蔽
// + $DATA_DIR/~ 路径归一，与导出内容同口径）+ 截断短文本——errCode 才是稳定
// 分类，文本只作次要详情，绝不携带路径/令牌
func diagSanitizeErrMsg(msg string, opts diagnostics.Options) string {
	red := diagnostics.NewRedactor(opts.DataDir, opts.Mask)
	s := red.Line(msg)
	runes := []rune(strings.TrimSpace(s))
	if len(runes) > diagErrMsgMaxRunes {
		runes = runes[:diagErrMsgMaxRunes]
	}
	return string(runes)
}

// DiagnosticsExportStatusReport GET /api/system/diagnostics/export/status 的
// 响应体：只有计数与时间（无路径无令牌；errMsg 经 Redactor 脱敏 + 截断）
type DiagnosticsExportStatusReport struct {
	// Running 单飞闸是否被占
	Running bool `json:"running"`
	// StartedAt 运行中才有（acquire 时刻，RFC3339）；空闲省略
	StartedAt string `json:"startedAt,omitempty"`
	// ElapsedMS 运行中 = now-startedAt；空闲 = 0
	ElapsedMS int64 `json:"elapsedMs"`
	// CooldownRemainingMS 与 acquireDiagExport 同口径（startedAt 基准）；
	// 仅闸门空闲时有意义（运行中是 409-busy，不走冷却），无冷却 = 0
	CooldownRemainingMS int64 `json:"cooldownRemainingMs"`
	// LastRun 最近一次已完结导出的结局；尚无完结记录（进程启动后没跑过）缺席
	LastRun *diagLastRun `json:"lastRun,omitempty"`
}

// DiagnosticsExportStatus GET /api/system/diagnostics/export/status —— 导出状态
// 只读面（P-20261223-2 S3）：前端排队等待与成败如实提示的数据源，agent 亦可据
// lastRun.errCode/durationMs 判断导出成败。与导出同鉴权组（router.go 组中间件
// 四件套），不占单飞/冷却（只读快照），Cache-Control: no-store（状态面禁缓存）
func DiagnosticsExportStatus(c *gin.Context) {
	diagExportState.mu.Lock()
	running := diagExportState.running
	startedAt := diagExportState.startedAt
	var lastRun *diagLastRun
	if diagExportState.hasLast {
		lr := diagExportState.lastRun
		lastRun = &lr
	}
	diagExportState.mu.Unlock()

	now := time.Now()
	report := DiagnosticsExportStatusReport{Running: running}
	if running && !startedAt.IsZero() {
		report.StartedAt = startedAt.Format(time.RFC3339)
		report.ElapsedMS = now.Sub(startedAt).Milliseconds()
	}
	if !running && !startedAt.IsZero() {
		if wait := diagCooldown - now.Sub(startedAt); wait > 0 {
			report.CooldownRemainingMS = wait.Milliseconds()
		}
	}
	report.LastRun = lastRun
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"data": report})
}

func init() {
	// 智能体手册登记：诊断包导出是 agent 排障的「打包一切」原语（比逐个
	// curl 更省往返，且离线 CLI 形态覆盖服务起不来）。Order 23 紧随 server-logs
	// （22）——同属本机观测/排障面
	agentops.RegisterSection(agentops.Section{
		ID: "diagnostics", Title: "诊断包（一站式排障）", Order: 23,
		Summary: "GET /api/system/diagnostics/export 导出诊断 zip（全模块按日日志+更新链日志+dsh-web.log+crash.log+平台基线+**平台深度采样**+**v2 取证**〔慢请求/停顿时间线 requests·stalls·slow-requests、宿主/进程态 host·host-history、Go 运行时快照+趋势 goruntime、路由热点聚合 routes、证书/网络 tls·net·self-probe、日志增长 large-files·dsh-summary、逐探针 collection-report；deep=1 另有 pprof 档案 profiles/*（cpu=1 追加 5s CPU 档）〕+存储统计+终端会话摘要，逐行脱敏、凭据路径硬拒）；probe=1 先看体量；GET /api/system/diagnostics/export/status 只读查询导出运行态/冷却/上次结局（lastRun.errCode/durationMs 判成败，不占闸）；服务起不来时用 `codecombo diagnostics --out x.zip` 同一收集器",
		Body: `用户报「服务不对/升级失败/没日志」时，先拉一个诊断包再问细节——比逐个
端点拼证据少一半往返，且包内 README 说明脱敏边界与阅读顺序。
性能取证（「为什么慢、什么在吃资源、优化哪里」）：goruntime.json（GC/堆/协程
快照 + 2h 趋势环）→ routes.json（哪个接口是热点）→ deep 档 profiles/* 直接
喂 go tool pprof 找热点函数。

- GET /api/system/diagnostics/export?probe=1        体量预览（不打包）：
                                                    {data:{files:[{name,status,originalBytes,includedBytes}],totals,limits}}
- GET /api/system/diagnostics/export?days=3&mask=1  导出 zip（流式，application/zip）
  - days   按日主日志天数（默认 3，上限 settings.logRetentionDays 与 31）
  - mask   敏感值遮蔽，缺省开；mask=0 关（取证对账档）
  - deep=1 深度取证（约 30s；self-probe/TLS 全窗/dmesg/pprof 档案；导出路由豁免 WriteTimeout）
  - cpu=1  仅 deep 生效：追加 5s CPU 档案 profiles/cpu（采导出窗口内 5s、含导出
           自身 CPU；预算不延长，与采集重叠执行）
  - 单飞互斥（并发 409）+ 30s 冷却（429 + Retry-After）；运行态注入逐项 5s 有界
    （P-20261223-2：慢投影不再占住闸——超时项在 runtime.json 为 skipped 占位、
    collection-report 的 runtime:<name> 行 status=timeout 可查）
  - GET /api/system/diagnostics/export/status 只读查询 {running, elapsedMs,
    cooldownRemainingMs, lastRun{startedAt,durationMs,bytes,entries,errCode,errMsg}}
    ——errCode: plan_failed|write_failed|client_aborted（空=成功）；不占闸不占冷却
  - 每次导出成功/失败都入审计（action=diagnostics.export，Detail 只记字节/条目/天数/遮蔽/deep/cpu）

包内容：manifest.json（每条目 present/truncated/absent/derived/omitted/denied
+ 原大小/含入字节/省略原因）、logs-summary.txt（每文件总行/级别计数/模块前缀
top15/首末时间戳）、errors.txt（WARN+ERROR 原文，2 万行封顶）、platform.txt
（OS/arch/CPU/内存/时区/磁盘/内核探针 + 平台深度采样：macOS「launchctl print」
〔state/runs/last exit code，#26 组杀第一手证据〕、Linux「systemctl show
-p Restart,KillMode,Type,User」+「journalctl -n 200」best-effort、unix「ps」
进程树〔过滤本二进制+tmux〕、OS 监听表〔ss/lsof/netstat〕、机器内存）、
state/runtime.json（服务形态/argv/CC_* env 白名单〔含 CC_DIAG_PROFILE_RATE
采样开关〕+ ingress/egress 既有投影 + 终端会话摘要〔数量/状态，不含 id/名称/
路径/输出〕）、state/selfcheck.json、state/update-status.json、
state/update-result.json、state/pid.txt（含版本行）、
state/data-dir-inventory.txt（只元数据）、state/storage.json（data/ 大小/条目数，
只统计不入内容）、state/browser.json（P-20261126-2 浏览器侧报告：失败请求/WS
关闭码/脚本异常的最新 50 条，条件性条目——仅导出 URL 带 clientReport=1 且该
浏览器 5 分钟会话窗内 POST 过报告时入包；manifest status=absent 表示窗口内
无关联报告，不等于浏览器环为空）、state/terminal-events.json（P-20261207-3
pane 级终端事件环：重挂/可见性自愈/风暴自愈/重绘/WebGL 降级等渲染侧闪源
最新 50 条 + sessionId〔捕获点已模板化〕——终端「隔一会就闪」的闪源判别面，
条件性条目同 browser.json（导出 URL 带 terminalEvents=1 且同会话窗内
POST 过）；该族是浏览器导出后 5min 内存窗，非 auto/latest-snapshot.json 的
周期落盘任意时刻可读；远端实例经 /proxy 形态 cookie Path 不匹配恒 absent，
直读面限直连）、logs/（原文：按日全模块日志 + update.log/
update-subprocess.log/update-restart.log/crash.log/dsh-web.log + logs/*.log）。

v2 取证文件（P-20261124-1，先读 collection-report 看哪些探针 skipped/timeout）：
slow-requests.txt（≥1s 的 [GIN] 行，query 已丢弃）、stalls.txt（看门狗 wall/mono
为主源，日志 gap 无跨越请求证据标 likely-idle）、state/requests.json（慢/5xx/panic
请求环 200 条）、state/host.json（Linux /proc：挂载/diskstats/PSI/wchan/io/limits/
cgroup；三平台另有 process 段：CPU%/RSS/句柄/线程——Windows=GetProcessTimes/
psapi/toolhelp、Linux=/proc、darwin=ps best-effort，口径看 basis 字段）、
state/host-history.json（10s×1h，三平台：Linux 宿主面 / Windows·mac 进程
CPU%/RSS，缺项走 skippedFields）、state/tls.json（证书公钥元数据）、
tls-summary.txt（包内日志握手错误）、state/net.json、state/share-health.json
（/api/share 全阶段耗时）、state/large-files.json（data/ 只计数）。

性能取证文件（P-20261126-3）：state/goruntime.json（MemStats/GC 暂停分布/
goroutine/OS 线程快照 + 60s×120 点趋势环：堆/协程/GC 暂停增量——定位泄漏/
GC 风暴/协程堆积时间点，与 stalls 对时；CLI 形态 scope=collector-process 明示
不是服务进程）、state/routes.json（24h 小时桶按路由模板聚合 count/totalMs/
maxMs/4xx/5xx，≤64 条按 totalMs 降序——热点接口榜；WS 只计次不计时长〔连接
生命周期不代表阻塞〕；*api-other*/*static* 是未匹配路由的两条分轨）、
deep=1 的 profiles/{heap,goroutine,block,mutex}（标准 pprof 格式，可离线
` + "`go tool pprof`" + ` 分析；二进制档案超限整份丢弃不截断〔截断即死字节〕，
goroutine 文本可截断 ≤512KB；block/mutex 采样率启动期低速率常开，env
CC_DIAG_PROFILE_RATE=0 全关——档案为空先看这个开关与 goruntime.json 采样率
登记）。

平台深度采样纪律：单命令 3s、无特权、失败/无权限 → skipped 不标红；Windows
只「sc query」+「netstat」（不做进程树——扫描贵、值低）；macOS「log show」
**不自动跑**（慢 + 「<private>」遮挡），命令与 DiagnosticReports 路径见包内 README。

缺席即证据：manifest 里 status=absent 的条目（如四个更新链日志）说明那条链
根本没走到——不要把它当"没收集到"忽略。
凭据永不入包：master-key / data/ / config.json / *.pem / *.key / id_* /
*cookie* / *authorization* 硬拒（status=denied）；日志行过 mask.MaskText，
DataDir→$DATA_DIR、家目录→~。主机名/内网 IP/项目路径/端口刻意保留（排障必需）。

## 推荐用法（示例）

` + "```bash" + `
# 先看体量
curl "{{BASE}}/api/system/diagnostics/export?probe=1" -H "X-Lock-Token: $CC_LOCK_TOKEN"
# 再拉包（deep+cpu=1 拿全性能取证：pprof 档案 + 5s CPU 档）
curl -o diag.zip "{{BASE}}/api/system/diagnostics/export?days=3&deep=1&cpu=1" -H "X-Lock-Token: $CC_LOCK_TOKEN"
` + "```" + `
服务起不来时端点不可达：` + "`codecombo diagnostics --out diag.zip`" + ` 用同一收集器离线采集
（store 派生的 selfcheck/update-status 会如实标注 skipped；pprof 档案/Go 运行时
趋势只在服务进程内有意义，CLI 形态如实 skipped）。`,
	})
}
