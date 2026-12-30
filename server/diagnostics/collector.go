package diagnostics

import (
	"archive/zip"
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// 诊断包收集器（P-20261122-10 S2a「全量日志 + 基础运行态」）：
// 一站式排障入口——把「服务为什么不对」需要的全部证据装成一个 zip。
//
// 为什么独立成包（不塞进 server/api/system/servicelogs.go）：
//   - 端点只是薄壳（鉴权/单飞/审计），采集逻辑必须能被 CLI 复用——服务起不来
//     时端点本身就是不可达的，`codecombo diagnostics --out x.zip` 是同一套
//     收集器（用户定向：不能只有控制台入口）；
//   - api/system 已被体量守卫盯着（settings.go 1119 行）；导出模块单开文件
//     是评审硬要求（别把 336 行 servicelogs.go 长成导出模块）。
//
// 分层：本包只依赖 stdlib + sysinfo/update/mask（叶子方向），不 import
// api/*，store 派生面由调用方以 RuntimeInputs 注入（api 层复用 ingress/egress
// 既有投影，零新造暴露面）。
//
// 预算与流式（必改E）：
//   - 单文件 ≤8MiB 全带；>8MiB 头 2MiB + 尾 14MiB（尾部偏置——失败证据在尾），
//     seam 写 `[TRUNCATED n bytes omitted]` 显式行；
//   - raw 总预算 96MiB：新→旧顺序装包，超预算只砍更旧的文件（当天文件已在
//     头部装完，尾部证据绝不因预算被砍）；
//   - zip 上限 64MiB：文本 5-10x 压缩后正常远低于此，触顶时停止装后续条目
//     并在末尾补 TRUNCATED.txt 列明被丢弃的条目（manifest 恒完整——它在前
//     面已写定，TRUNCATED.txt 是运行期预算的补充说明）；
//   - archive/zip 直写调用方 io.Writer（API 侧是 c.Writer）：头先出、流式，
//     中途失败只能断连（无法回滚已写字节）——写进 README 与 runbook。
const (
	// rawBudgetBytes 原文入包总预算
	rawBudgetBytes = 96 << 20
	// zipCapBytes zip 输出上限（防病态不可压缩内容撑爆响应）
	zipCapBytes = 64 << 20
	// defaultLogDays 按日日志默认天数（上限 settings.logRetentionDays）
	defaultLogDays = 3
	// totalBudget 整包采集预算（必改C 纪律：整包 20s）
	totalBudget = 20 * time.Second
)

// 条目状态（manifest.status 的稳定取值；前端/agent 可编程分支）
const (
	// StatusPresent 全量入包
	StatusPresent = "present"
	// StatusTruncated 头+尾截断入包（omittedBytes 记省略字节）
	StatusTruncated = "truncated"
	// StatusAbsent 预期存在却缺席——四个更新链日志的缺席本身就是判别证据
	StatusAbsent = "absent"
	// StatusDerived 包内生成的派生文件（summary/errors/manifest/…）
	StatusDerived = "derived"
	// StatusOmitted 预算裁掉（更旧的文件；绝不砍当天文件）
	StatusOmitted = "omitted"
	// StatusDenied 凭据 denylist 硬拒（整条不入包）
	StatusDenied = "denied"
)

// Options 采集参数
type Options struct {
	// DataDir 数据目录（config.DataDir()）
	DataDir string
	// Version 构建版本（manifest/README 头部）
	Version string
	// LogDays 按日主日志天数（默认 3）
	LogDays int
	// MaxLogDays 上限（settings.logRetentionDays；0 = 不设上限）
	MaxLogDays int
	// Mask 敏感值遮蔽（默认 true；mask=0 显式关）
	Mask bool
	// Now 采集时刻（测试注入）
	Now time.Time
	// Deadline 整包预算终点（零值 = Now+20s）
	Deadline time.Time
	// Runtime store 派生面（api 层注入既有投影；CLI 形态 nil）
	Runtime *RuntimeInputs
	// EffectiveLogLevel 当前生效日志级别（api 层注入；CLI 空）
	EffectiveLogLevel string
	// Source 采集来源：api | cli
	Source string
	// Deep 深度诊断（?deep=1 / --deep）：追加 TLS 全窗扫描、self-probe 等
	// 20s 预算之外的取证面（服务端预算随之上调到 diagDeepBudget=30s）
	Deep bool
	// CPUProfile deep+显式 &cpu=1 时串行采 CPU 档案（P-20261126-3 S3；shallow
	// 绝不采）。采样窗与采集工作并发、在 diagDeepBudget 内（预算不因 cpu=1
	// 延长——显式扣减口径：剩余探针可用窗 = 预算 − 采样窗，重叠执行）
	CPUProfile bool
	// CPUProfileDuration CPU 采样时长（0/负 → CPUProfileDurationDefault=5s；
	// 注入点：集成测试用短时长）
	CPUProfileDuration time.Duration
	// ProjectRoots 项目根路径（host.json 挂载点去重；api 层从 store 注入，
	// CLI 形态为空——不猜项目位置）
	ProjectRoots []string
	// TLSCertFile 当前证书路径（tls.json 公钥元数据；空 = 未启用/未知）
	TLSCertFile string
	// TLSEnabled 监听是否 TLS（决定 HSTS 是否下发 / tls.json 的 enabled）
	TLSEnabled bool
	// ClientReport 浏览器侧诊断报告关联（P-20261126-2 S2，state/browser.json）。
	// nil = ?clientReport=1 参数不在场（**不产生 manifest 条目**——缺席即证据：
	// 恒注 absent 会稀释「absent=该链未走到」的判别语义，diagnostics.go 手册口径）；
	// 非 nil = 参数在场：Report 非空为 derived 条目（api 层已完成 typed 白名单 +
	// 截断 + 逐值脱敏，本包只按字节装箱），Report 空为 absent 条目（Reason 注明
	// cookie 过期/缺失或 /proxy 远程形态 fail-closed）。CLI 形态恒 nil。
	ClientReport *ClientReportSection
	// TerminalEvents 终端事件取证关联（P-20261207-3，state/terminal-events.json）。
	// 注入形态与三态语义与 ClientReport 完全同族（nil=参数不在场不产生条目；
	// Report 空=absent+reason；非空=derived 条目），CLI 形态恒 nil。复用
	// ClientReportSection 载体（api 层预渲染字节 + reason），不另立类型——
	// 同一注入形态两份载荷，装配/编排零特判
	TerminalEvents *ClientReportSection
	// AutoSnapshot 附带最近一份自动快照（P-20261127-6，derived 条目
	// auto/latest-snapshot.json）。true=附带（盘上无快照/坏文件/超附带上限
	// 时如实 absent+reason）；false=不产生 manifest 条目（clientReport 同款
	// 「参数不在场不产生条目」语义——api 侧 autoSnapshot=0 显式关，CLI 默认
	// 附带：盘上快照是落盘证据，离线采集同样有价值）。快照内容在采集时刻
	// 已过 Redactor（捕获点脱敏），导出 mask 开关不改变该文件
	AutoSnapshot bool
}

// ClientReportSection 浏览器侧报告的注入面（Options.ClientReport 的载荷，
// P-20261207-3 起也承载 Options.TerminalEvents——同一注入形态的两份载荷）。
// 内容已在 api 层收口（客户端捕获点脱敏 → 服务端 typed 白名单重 marshal →
// 导出时逐值过 Redactor），collector 不再二次处理——与 share-health/self-probe
// 同族的「注入面 any/预渲染」口径，这里用字节而非 any：脱敏时序（先截断后
// 逐值脱敏，不对整段 JSON 文本跑 mask）由 api 层独占，避免两处实现漂移。
type ClientReportSection struct {
	// Report 服务端重 marshal 后的 JSON 字节（非空 = derived 条目入 zip）
	Report []byte
	// Reason derived/absent 条目的可读缘由（manifest reason 字段）
	Reason string
}

// RuntimeInputs store/更新管理器派生的运行态投影（全部复用既有只读口，
// 零新增暴露面）。
//
// 字段类型用 any 而不是 gin.H：本包不 import gin（CLI 也要用），调用方把
// 既有投影（gin.H 就是 map[string]any）原样塞进来即可。
type RuntimeInputs struct {
	// Ingress 入口面总览（IngressProjection：锁/失败计数/agentToken.Meta/
	// TLS/分享计数/远程主机计数）
	Ingress any
	// Egress 出域面总览（EgressProjection：webhook 脱敏 URL/活跃分享 items/
	// agentToken.Meta/远程主机计数/审计总数）
	Egress any
	// SelfCheck 环境体检单（SelfCheckReport）
	SelfCheck any
	// UpdateStatus 更新状态全字段（updateStatusData）
	UpdateStatus any
	// TerminalSessions 终端会话摘要（数量/状态；绝不含 id/名称/路径/输出）。
	// 由 api 层从 terminal.DefaultManager 组装——本包不 import terminal（CLI
	// 形态没有会话管理器，保持叶子方向）
	TerminalSessions any
	// ShareHealth GET /api/share 阶段耗时投影（P-20261124-1 S1⑥）：由
	// api/share 统计环导出（无 token/path/query）；nil = 未装配写 skipped
	ShareHealth any
	// WSAttach 终端 WS scrollback 回放计时环（P-20261223-8 S4）：api 层从
	// terminal 包注入（字节/帧数/耗时，无会话 id 无输出字节）；nil = 未装配
	// 写 skipped
	WSAttach any
	// Watcher 文件监听统计（P-20261124-1 S1⑥b）：api 层经 watchapi 桥注入
	// （计数/类别，无路径/无 error 原文）；nil = 未装配
	Watcher any
	// SelfProbe 自连接探测（P-20261124-1 S3③）：api 层实现（复用
	// /api/system/network 地址清单），nil = 非 deep 或 CLI 形态
	SelfProbe any
	// TimedOut 超时被放弃的投影名清单（P-20261223-2 S1）：逐项投影超过
	// 「单项 5s 且不越过整包 Deadline」即置 nil 并把名字记在这里——renderRuntime
	// 据此写显式 skipped 占位并入 notes（不再静默省略键），读者不用猜
	// 「这段是 0 还是没采到」
	TimedOut []string
	// Probes 逐项投影计时（P-20261223-2 S2）：api 层在 Plan 之前执行、拿不到
	// CollectionReport（它在 Plan 内部才创建），逐项耗时经这里携带，由编排层
	// 建表后转登为 runtime:<name> 探针行——「预算被谁吃了」从此在
	// collection-report 里可查。CLI 形态恒空
	Probes []RuntimeProbe
	// Notes 注入侧已知的缺席说明（如 store 未初始化）
	Notes []string
}

// RuntimeProbe 单项运行态投影的计时账（RuntimeInputs.Probes 的条目；转登
// collection-report 前的中间形态）。Status 取值与 ProbeStatus 字面一致
// （ok/timeout），编排层直接当字符串状态转登，无再映射
type RuntimeProbe struct {
	// Name 投影名（ingress/egress/selfcheck/…；探针 ID = "runtime:"+Name）
	Name string `json:"name"`
	// DurationMS 实际耗时（含被放弃的等待时长）
	DurationMS int64 `json:"durationMs"`
	// Status ok | timeout
	Status string `json:"status"`
}

// Entry manifest 条目：原大小/含入字节/省略字节/原因
type Entry struct {
	// Name zip 内条目名（logs/… / state/… / 顶层派生文件）
	Name string `json:"name"`
	// Source 源路径（已过路径归一 $DATA_DIR / ~）
	Source string `json:"source,omitempty"`
	// Status present | truncated | absent | derived | omitted | denied
	Status string `json:"status"`
	// OriginalBytes 源文件原大小（absent=0）
	OriginalBytes int64 `json:"originalBytes"`
	// IncludedBytes 实际入包字节（derived=生成内容字节）
	IncludedBytes int64 `json:"includedBytes"`
	// OmittedBytes 被省略字节（truncated/omitted 才有意义）
	OmittedBytes int64 `json:"omittedBytes,omitempty"`
	// Reason 缺席/裁掉/拒绝的缘由（判据可读化）
	Reason string `json:"reason,omitempty"`
}

// Totals manifest 汇总
type Totals struct {
	Entries       int   `json:"entries"`
	IncludedBytes int64 `json:"includedBytes"`
	OmittedBytes  int64 `json:"omittedBytes"`
	Absent        int   `json:"absent"`
	Denied        int   `json:"denied"`
	Truncated     int   `json:"truncated"`
	Omitted       int   `json:"omitted"`
}

// Manifest 包清单（恒完整：先于原文写入，含全部预期条目的状态）
type Manifest struct {
	SchemaVersion int    `json:"schemaVersion"`
	GeneratedAt   string `json:"generatedAt"`
	Version       string `json:"version"`
	Source        string `json:"source"`
	GOOS          string `json:"goos"`
	GOARCH        string `json:"goarch"`
	Mask          bool   `json:"mask"`
	LogDays       int    `json:"logDays"`
	// Deep 深度采集（?deep=1 / --deep）：schemaVersion 仍为 1——新增字段是
	// 增量契约（旧读者忽略未知字段，新读者能分辨「没采」与「采了没有」）
	Deep    bool     `json:"deep,omitempty"`
	Totals  Totals   `json:"totals"`
	Entries []Entry  `json:"entries"`
	Notes   []string `json:"notes,omitempty"`
}

// bundleEntry 待写条目（content 与 open 二选一）
type bundleEntry struct {
	meta    Entry
	content []byte
	open    func() (io.ReadCloser, error)
}

// Bundle 采集结果：manifest + 有序条目
type Bundle struct {
	Manifest Manifest
	// Report 逐探针账本（与 state/collection-report.json 同源；测试/调用方可读）
	Report  *CollectionReport
	entries []bundleEntry
	now     time.Time
}

// Plan 执行采集（探针 + 分析 + 派生文件生成），不写任何字节到输出流。
// ctx 只用于平台探针命令（整包 20s）；文件 IO 用 Options.Deadline 兜底。
//
// P-20261127-2 编排解体：Plan() 收敛为三段——①env 装配 → ②注册表按 phase
// 遍历（探针清单与执行序见 orchestrate.go collectionSteps，快照测试钉序）→
// ③装配 + manifest 不动点（assemble.go，装配表现序原文不动）。
func Plan(ctx context.Context, opts Options) (*Bundle, error) {
	if err := normalizeOptions(&opts); err != nil {
		return nil, err
	}
	budget := time.Until(opts.Deadline)
	if budget < 0 {
		budget = 0
	}
	env := newStepEnv(ctx, opts, budget)
	runCollectionSteps(env)
	return assembleBundle(env)
}

// DeadlineReached 整包预算是否已耗尽（采集各阶段自行让路）
func (o Options) DeadlineReached() bool { return time.Now().After(o.Deadline) }

func normalizeOptions(opts *Options) error {
	if strings.TrimSpace(opts.DataDir) == "" {
		return errors.New("diagnostics: data dir is required")
	}
	opts.DataDir = filepath.Clean(opts.DataDir)
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}
	if opts.Deadline.IsZero() {
		// 20s 是**墙钟**预算（不是 Now+20s：Now 可被单测注入为固定历史时刻，
		// 那会让预算在测试里恒已耗尽——预算的语义是「本次采集最多花 20s」）
		opts.Deadline = time.Now().Add(totalBudget)
	}
	if opts.LogDays <= 0 {
		opts.LogDays = defaultLogDays
	}
	// 上限 = settings.logRetentionDays（留存 1 天的实例只装 1 天，不装作有 3 天）
	if opts.MaxLogDays > 0 && opts.LogDays > opts.MaxLogDays {
		opts.LogDays = opts.MaxLogDays
	}
	if opts.Source == "" {
		opts.Source = "api"
	}
	return nil
}

// openRaw 打开原文条目：full 直读；截断形态 = 头段 + seam 行 + 尾段。
// 全量再过 redactReader（逐行 mask.MaskText + 路径归一）——「原文全带」指的是
// 行内容不做摘要/采样，不是「凭据原样出包」；mask=0 时仍做路径归一（必改D②
// 无开关：用户名/数据目录在任何出口都不该裸奔）。
func openRaw(path string, size int64, inc inclusion, red *Redactor) (io.ReadCloser, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	var src io.Reader = f
	if !inc.full {
		first := inc.head
		tailLen := size - inc.tailAt
		omitted := size - first - tailLen
		seam := fmt.Sprintf("\n[TRUNCATED %d bytes omitted]\n", omitted)
		src = io.MultiReader(
			io.NewSectionReader(f, 0, first),
			strings.NewReader(seam),
			io.NewSectionReader(f, inc.tailAt, tailLen),
		)
	}
	return &redactReadCloser{
		r: &redactReader{br: bufio.NewReaderSize(src, 256<<10), red: red},
		c: f,
	}, nil
}

// redactReader 逐行脱敏/归一的流式 Reader：一次一行（ReadString 只持一行），
// 无整文件缓冲。行长上界由装箱预算兜住（单条目 ≤16MiB），最坏瞬态内存是
// 「一行」而非「一份文件」。
type redactReader struct {
	br  *bufio.Reader
	red *Redactor
	buf []byte
	eof bool
}

func (r *redactReader) Read(p []byte) (int, error) {
	for len(r.buf) == 0 {
		if r.eof {
			return 0, io.EOF
		}
		line, err := r.br.ReadString('\n')
		if line != "" {
			r.buf = append(r.buf, r.red.Line(line)...)
		}
		if err != nil {
			r.eof = true
			if len(r.buf) == 0 {
				return 0, io.EOF
			}
			break
		}
	}
	n := copy(p, r.buf)
	r.buf = r.buf[n:]
	return n, nil
}

type redactReadCloser struct {
	r io.Reader
	c io.Closer
}

func (m *redactReadCloser) Read(p []byte) (int, error) { return m.r.Read(p) }
func (m *redactReadCloser) Close() error               { return m.c.Close() }

// WriteZip 流式写 zip（archive/zip 直写调用方 io.Writer）。
// 头先出：README + manifest 是前两个条目——下载一开始就能看清包里有什么；
// 中途失败只能断连（已写字节无法撤回），调用方按错误入账。
func (b *Bundle) WriteZip(w io.Writer) error {
	cw := &countingWriter{w: w}
	zw := zip.NewWriter(cw)
	var dropped []string
	for _, e := range b.entries {
		switch e.meta.Status {
		case StatusAbsent, StatusOmitted, StatusDenied:
			continue
		}
		if cw.n >= zipCapBytes {
			dropped = append(dropped, e.meta.Name)
			continue
		}
		hdr := &zip.FileHeader{Name: e.meta.Name, Method: zip.Deflate, Modified: b.now}
		hdr.SetMode(0o644)
		fw, err := zw.CreateHeader(hdr)
		if err != nil {
			return fmt.Errorf("diagnostics: create %s: %w", e.meta.Name, err)
		}
		if e.open != nil {
			rc, err := e.open()
			if err != nil {
				return fmt.Errorf("diagnostics: open %s: %w", e.meta.Name, err)
			}
			_, copyErr := io.Copy(fw, rc)
			_ = rc.Close()
			if copyErr != nil {
				return fmt.Errorf("diagnostics: write %s: %w", e.meta.Name, copyErr)
			}
			continue
		}
		if _, err := fw.Write(e.content); err != nil {
			return fmt.Errorf("diagnostics: write %s: %w", e.meta.Name, err)
		}
	}
	if len(dropped) > 0 {
		fw, err := zw.Create("TRUNCATED.txt")
		if err != nil {
			return err
		}
		fmt.Fprintf(fw, "# zip cap %s reached — the entries below were planned but NOT written.\n"+
			"# Every planned entry still appears in manifest.json (which was written before them).\n", humanBytes(zipCapBytes))
		for _, n := range dropped {
			fmt.Fprintln(fw, n)
		}
	}
	if err := zw.Close(); err != nil {
		return fmt.Errorf("diagnostics: close zip: %w", err)
	}
	return nil
}

// countingWriter 已写字节计数（zip 上限判定用）
type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

func sumTotals(entries []Entry) Totals {
	t := Totals{Entries: len(entries)}
	for _, e := range entries {
		t.IncludedBytes += e.IncludedBytes
		t.OmittedBytes += e.OmittedBytes
		switch e.Status {
		case StatusAbsent:
			t.Absent++
		case StatusDenied:
			t.Denied++
		case StatusTruncated:
			t.Truncated++
		case StatusOmitted:
			t.Omitted++
		}
	}
	return t
}

func dedupeNotes(notes []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(notes))
	for _, n := range notes {
		n = strings.TrimSpace(n)
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	return out
}

// renderErrors errors.txt 收尾（封顶说明如实附在末尾；签名去重统计见 S2）
func renderErrors(a *analyzer) string {
	var b strings.Builder
	b.WriteString("# WARN/ERROR first occurrences (deduplicated by signature; masked=" + boolStr(a.red.maskOn) +
		", cap=" + itoa(errorsMaxLines) + " lines / " + humanBytes(errorsMaxBytes) + ")\n")
	b.WriteString("# grouped per file, newest file first; repeated identical errors are counted in the signature table below.\n")
	b.WriteString("# full context is in the raw log files under logs/\n\n")
	b.WriteString(a.errBuf.String())
	if a.errCapped {
		b.WriteString("\n# NOTE: capture capped — remaining unique WARN/ERROR lines were NOT written (raise raw logs in logs/ for the rest)\n")
	}
	if a.errLines == 0 {
		b.WriteString("(no WARN/ERROR lines in the collected window)\n")
	}
	b.WriteString(a.renderSignatures())
	return b.String()
}

func boolStr(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

func itoa(n int) string { return fmt.Sprintf("%d", n) }
