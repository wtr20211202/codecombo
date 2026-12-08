package system

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"codecombo/server/diagnostics"
	"codecombo/server/middleware"
	"codecombo/server/store"
)

// 浏览器侧终端事件取证直读（P-20261207-3，client-report 终端事件腿承接案）：
//
//	POST /api/system/diagnostics/terminal-events
//	  「导出诊断包」点击同批附带上传的 pane 级终端事件环裁剪版（最新 50 条；
//	  本地 Blob 仍 80 条全量——口径差异见前端 buildTerminalEventsReport），
//	  供下一次导出经 ?terminalEvents=1 条件携带为 state/terminal-events.json
//	  derived 条目入 zip。动机：远控闪类工单里人不在实例跟前，终端闪烁取证
//	  此前只在本机 Blob（要人手动搬运）；进诊断包后 5 分钟窗口内 agent/中央
//	  实例即可直读（与 browser.json 同族三态；周期落盘的 auto/latest-snapshot
//	  是「任意时刻可读」，本条目是「浏览器先导出一次的 5min 窗」——差异在
//	  README/probe 注记如实声明）。
//
// 鉴权四件套继承 / per-route RateLimit 每 IP 30/min / 256KB MaxBytesReader
// 413 / Content-Type 必须 JSON 415 / typed 白名单 DisallowUnknownFields，
// 全部沿 diagnosticsclientreport.go 同族形态（安全推导不重复），会话窗复用
// 同一内存环（TTL 5min/单 session ≤4 份/全局 ≤8 份）与 sc_diag_session
// cookie（Path=/api/system/diagnostics 天然覆盖本子路径）。
//
// 与 client-report 的两处钉死差异（评审必改①②）：
//   - sid 铸造：入站携带未过期 cookie 时复用不重铸（reuseDiagSessionID，
//     本端点与 client-report 共用同一语义——同批双 POST 串行到达，第二请求
//     携带首个响应种的 cookie，两份载荷同 sid，后发覆盖不再打回关联）；
//   - sessionId 原样保留（截 64，requestId 先例）：前端捕获点已按高熵段
//     模板化（sanitizeTerminalSessionId：≥8 位 hex/:id、≥7 位数字/:n），
//     服务端不再过 UUID 模板——多 pane 不塌缩同值，pane 级归因保得住；
//     导出侧再逐值过 Redactor+share.RedactLogLine 行脱敏（与 requestId 同款）。
// detail 是前端固定词汇表构造的短串（计数/布尔/枚举，捕获点已截断 200），
// 入站只做截断兜底 + kind 枚举校验，导出侧逐值脱敏——「先截断后逐值脱敏」
// 次序与 client-report 写死一致。

const (
	// diagTerminalEventsListLimit events 兜底上限（前端环 80 条全量走本地 Blob，
	// POST 取最新 50——unshift 序最新优先，截前 50 即最新 50，与 client-report
	// 「截最新 50 不拒收」同口径）
	diagTerminalEventsListLimit = 50
	// diagTerminalEventsSchemaVersion 与前端 TERMINAL_EVENTS_SCHEMA_VERSION
	// 同一增量契约（独立于 client-report 的 schemaVersion——两载荷各自演进）
	diagTerminalEventsSchemaVersion = 1
	// diagSessionIDMax sessionId 截断界（= diagRequestIDMax 64 的 requestId
	// 先例口径：前端模板化后已是短串，64 只兜病态值）
	diagSessionIDMax = 64
	// diagTerminalDetailMax detail 截断界（前端 DETAIL_MAX=200 同值兜底）
	diagTerminalDetailMax = 200
)

// serverTerminalEvent 单条终端事件（前端 TerminalEventEntry 的服务端镜像，
// 白名单逐字段对齐——无终端输出字节，detail 固定词汇表）
type serverTerminalEvent struct {
	Ts        string `json:"ts"`
	Kind      string `json:"kind"`
	SessionID string `json:"sessionId"`
	Detail    string `json:"detail,omitempty"`
}

// ServerTerminalEventsReport 端点入站契约（= state/terminal-events.json 的
// 服务端权威形状）。exported 供测试构造/断言
type ServerTerminalEventsReport struct {
	SchemaVersion *int                  `json:"schemaVersion"`
	GeneratedAt   string                `json:"generatedAt"`
	Events        []serverTerminalEvent `json:"events"`
}

// diagTerminalEventKinds kind 白名单（与 web/src/utils/terminalEventRing.ts
// TerminalEventKind 八值一一对应；非法枚举 400——枚举是固定契约，异常值=
// 手搓客户端/篡改，fail-closed）
var diagTerminalEventKinds = map[string]bool{
	"lruRemount":       true,
	"visibilityHeal":   true,
	"fitDeep":          true,
	"stormHeal":        true,
	"redrawCall":       true,
	"webglContextLoss": true,
	"connectingOn":     true,
	"connectingOff":    true,
}

// normalize 归一 + 截断 + 枚举校验（client-report normalize 同款纪律）
func (r *ServerTerminalEventsReport) normalize(receivedAt time.Time) error {
	if r.SchemaVersion == nil || *r.SchemaVersion != diagTerminalEventsSchemaVersion {
		return fmt.Errorf("schemaVersion must be %d", diagTerminalEventsSchemaVersion)
	}
	r.GeneratedAt = diagTimestamp(r.GeneratedAt, receivedAt.Format(time.RFC3339))
	if n := len(r.Events); n > diagTerminalEventsListLimit {
		// 前端 unshift 序=最新优先，截前 50 即最新 50（不拒收）
		r.Events = r.Events[:diagTerminalEventsListLimit]
	}
	for i := range r.Events {
		e := &r.Events[i]
		if !diagTerminalEventKinds[e.Kind] {
			return fmt.Errorf("events[%d].kind invalid", i)
		}
		e.Ts = diagTimestamp(e.Ts, "")
		// sessionId 原样保留只截断（评审必改②）：不过 UUID 模板——前端已按
		// 高熵段模板化，多 pane 塌缩同值会丢 pane 级归因
		e.SessionID = diagTruncate(strings.TrimSpace(e.SessionID), diagSessionIDMax)
		e.Detail = diagTruncate(e.Detail, diagTerminalDetailMax)
	}
	return nil
}

// ── POST handler ──────────────────────────────────────────────────────────

// PostDiagnosticsTerminalEvents POST /api/system/diagnostics/terminal-events
func PostDiagnosticsTerminalEvents(c *gin.Context) {
	// Content-Type 必须 JSON（client-report 同款，axios 恒 application/json）
	if ct := c.GetHeader("Content-Type"); !strings.HasPrefix(strings.ToLower(strings.TrimSpace(ct)), "application/json") {
		c.JSON(http.StatusUnsupportedMediaType, gin.H{"err": "unsupportedMediaType", "msg": "Content-Type must be application/json"})
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, diagClientReportMaxBytes)
	dec := json.NewDecoder(c.Request.Body)
	// typed 白名单兜底：未知字段整单拒收——客户端字节不经清洗不得入包
	dec.DisallowUnknownFields()
	var rep ServerTerminalEventsReport
	if err := dec.Decode(&rep); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"err": "payloadTooLarge", "msg": fmt.Sprintf("terminal events payload exceeds %d bytes", diagClientReportMaxBytes)})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"err": "badRequest", "msg": err.Error()})
		return
	}
	if dec.More() {
		c.JSON(http.StatusBadRequest, gin.H{"err": "badRequest", "msg": "unexpected trailing data after JSON document"})
		return
	}
	receivedAt := time.Now()
	if err := rep.normalize(receivedAt); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"err": "badRequest", "msg": err.Error()})
		return
	}
	// sid 复用语义（评审必改①）：入站有未过期 cookie 复用不重铸不重设，仅
	// 无 cookie/窗口已死时新铸——同批双 POST 的 client-report 腿已铸 sid 并
	// Set-Cookie，本请求带同一 cookie，两份载荷记账在同一 sid 名下
	sid, reuse := reuseDiagSessionID(c, receivedAt)
	if !reuse {
		var err error
		sid, err = newDiagSessionID()
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"err": "internal", "msg": "session id unavailable"})
			return
		}
		setDiagSessionCookie(c, sid)
	}
	events, bytes := storeTerminalEvents(sid, rep, receivedAt)
	// 审计只记 size/events 元数据（事件内容绝不入账——内存态红线同 client-report）
	middleware.AuditAppend(c, store.AuditEvent{
		Action: store.AuditDiagnosticsTerminalEvents,
		Result: store.AuditResultSuccess,
		IP:     c.ClientIP(),
		Detail: fmt.Sprintf("bytes=%d events=%d window=5m reused=%t", bytes, events, reuse),
	})
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ── 导出关联（?terminalEvents=1 条件携带，三态同 diagClientReportSection）──

// diagTerminalEventsSection 导出时解析终端事件关联。返回 (section, marker)：
//   - marker "off"     参数不在场 → section=nil（**不产生 manifest 条目**，
//     clientReport A3 同款——防恒注 absent 稀释缺席证据语义）
//   - marker "absent"  参数在场但无关联（cookie 缺失/过期/重启清空/前端未发
//     本腿/**/proxy 远程形态 Path 不匹配 fail-closed）→ absent 条目 + reason
//   - marker "attached" 参数在场且有取证 → derived 条目（导出时逐值脱敏）
func diagTerminalEventsSection(c *gin.Context, dataDir string, maskOn bool) (*diagnostics.ClientReportSection, string) {
	if !diagFlagEnabled(c.Query("terminalEvents")) {
		return nil, "off"
	}
	const absentBase = "terminalEvents requested but no terminal-event ring correlated: "
	sid, err := c.Cookie(DiagSessionCookieName)
	if err != nil || strings.TrimSpace(sid) == "" {
		return &diagnostics.ClientReportSection{
			Reason: absentBase + "no sc_diag_session cookie on this request (never POSTed on this origin within the window, the client skipped the terminal-events leg, or the instance is reached via /proxy — the cookie Path only matches same-origin direct connections; fail-closed)",
		}, "absent"
	}
	rec := lookupTerminalEvents(sid, time.Now())
	if rec == nil {
		return &diagnostics.ClientReportSection{
			Reason: absentBase + "window expired (5 minutes) or process restarted (memory-only, never persisted)",
		}, "absent"
	}
	return &diagnostics.ClientReportSection{
		Report: renderTerminalEventsJSON(rec, dataDir, maskOn),
		Reason: "pane-level terminal event ring POSTed within the 5-minute session window (latest 50 of 80, session ids template-mangled at capture and kept verbatim here, value-masked at export); readable by agents/central until the window closes — unlike auto/latest-snapshot.json this is NOT periodic on-disk state",
	}, "attached"
}

// renderTerminalEventsJSON 导出时渲染 terminal-events.json：深拷贝后
// sessionId/detail 逐字符串值过 Redactor（mask+路径归一）+ share.RedactLogLine
// （纵深防御），再 MarshalIndent——「先截断后逐值脱敏」的后半程，绝不对整段
// JSON 文本跑 mask（renderClientReportJSON 同款纪律）
func renderTerminalEventsJSON(rec *ServerTerminalEventsReport, dataDir string, maskOn bool) []byte {
	out := *rec
	for i := range out.Events {
		e := &out.Events[i]
		e.SessionID = redactDiagValue(e.SessionID, dataDir, maskOn)
		e.Detail = redactDiagValue(e.Detail, dataDir, maskOn)
	}
	raw, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		// typed 结构 marshal 不会失败；兜底空对象不吞条目
		return []byte("{}\n")
	}
	return append(raw, '\n')
}
