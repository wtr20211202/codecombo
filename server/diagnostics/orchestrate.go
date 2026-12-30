package diagnostics

import (
	"context"
	"fmt"
	"path/filepath"
	"time"
)

// 采集编排（P-20261127-2）：Plan() 的探针注册机制。
//
// 为什么解体（动机实证：P-20261126-3 探针⑧ pprof 曾在 Plan() 函数体内一次加
// 43 行；近 5 案全落诊断包，每案直接往 Plan() 加段致 collector.go 顶破 800 行
// 包内体量纪律）：
//   - 探针以 collectionStep 编排单元注册，新增取证面 = 新增一个 step 结构体 +
//     注册表一行（沿既有「注册表/数据表」扩展模式），不再复制
//     「runDeadline 包装 → ProbeTimeout 分支 → notes append → report.Add」
//     样板（原 Plan() 内该样板重复 8+ 次）；
//   - 单探针可测：每个单元可脱离 Plan() 全链独立 run()（白盒经共享 env，
//     不加公共 API）——orchestrate_test.go 是注册契约与单探针回归入口；
//
// 命名避让：包内 Probe/ProbeResult/ProbeStatus 已被 ?probe=1 体量预览语义
// 占用（probe.go），编排单元不复用裸 probe 词根，取 step 形态。
//
// 行为零变化的机械定义 = orchestrate_test.go 两份快照（ProbeResult 账本全序 +
// manifest 条目全序）。统一的是「env 供给 + notes 汇集 + report 记账」的管线
// 形状；各单元超时分支的差异（fallback 文本/双账本条目/双封顶）是可观察行为
// 的一部分，逐位保留——不做超出一致管线形状的抽象合并。
//
// 数据流：探针间不直调，载荷全部落共享黑板 collectionBoard，装配段按名消费
// （装配序 ≠ 执行序——装配表现序原文不动）。黑板形状在此一次定死：
//   ①raw 计划 → ②日志分析 / ④TLS 摘要 / 装配段消费
//   ③platform.Disk → ⑤存储走查消费；③journal 样本 → ④TLS 摘要消费
//   pre CPU 句柄 → derived profiles 段 stop 收尾消费
// 遍历仍串行（并发化是注册表建成后的独立后续案，本条纪律见任务书风险④）。

// stepPhase 编排阶段：遍历按 phase 分三段（pre → first/main → derived），
// 段内顺序 = 注册表切片序（orchestrate_test.go 钉死非递减）。
type stepPhase int

const (
	// phasePre 全采集前置动作（CPU 档案先行开表——采样窗与其后全部探针并发）
	phasePre stepPhase = iota
	// phaseFirst raw 装箱计划最先（②日志分析/TLS 摘要/装配段都以它为输入）
	phaseFirst
	// phaseMain 主体探针（③-⑦）
	phaseMain
	// phaseDerived 档案与派生面（⑧ + 三处派生注入；账本条目落在走查面之后、
	// manifest 装配之前的现执行位）
	phaseDerived
)

// collectionStep 编排单元（一次采集 = 注册表按 phase 固定序遍历的全部单元）。
type collectionStep interface {
	// id 注册表稳定键（注册契约测试断言唯一性与顺序；与探针账本 ProbeResult.ID
	// 是两套键——后者是 agent 可编程契约，前者只描述编排单元本身）
	id() string
	// kind 单元类别（walk/analysis/platform/…）：注册表可读性与单探针测试组织用
	kind() string
	// phase 编排阶段（pre<first<main<derived）
	phase() stepPhase
	// run 执行采集：统一管线经 env 供给 ctx/opts/red/logDir/deadline/report，
	// 载荷写共享黑板，包级注记 append 到 env.notes（装配段 dedupe）
	run(env *stepEnv)
}

// stepEnv 编排环境：收敛原 Plan() 散传的 ctx/opts/red/logDir/deadline/report
// 引用 + 共享黑板 + notes 汇集。
type stepEnv struct {
	ctx    context.Context
	opts   Options
	red    *Redactor
	logDir string
	// report 逐探针账本（state/collection-report.json 同源）
	report *CollectionReport
	// board 探针间共享黑板（形状见类型注释；装配段按名消费）
	board *collectionBoard
	// notes 包级注记汇集（manifest.notes 原料；dedupeNotes 在装配段收口）
	notes []string
}

// newStepEnv 采集环境的唯一装配点（Plan 与单探针白盒测试共用同一入口）
func newStepEnv(ctx context.Context, opts Options, budget time.Duration) *stepEnv {
	env := &stepEnv{
		ctx:    ctx,
		opts:   opts,
		red:    NewRedactor(opts.DataDir, opts.Mask),
		logDir: filepath.Join(opts.DataDir, "logs"),
		report: NewCollectionReport(opts.Now, budget, opts.Deep),
		board:  &collectionBoard{},
	}
	// 运行态投影计时转登（P-20261223-2 S2 管道闭环）：api 层的 diagRuntimeInputs
	// 在 Plan 之前执行、拿不到 CollectionReport，逐项耗时经 RuntimeInputs.Probes
	// 携带，这里建表后转登为 runtime:<name> 探针行——报告的 probes 首段即
	// 「整包预算之前运行态注入面各花了多久」，超时项（status=timeout）就是
	// 预算被谁吃掉的直接答案。空表（CLI 形态/旧调用方）零条目零行为变化
	if opts.Runtime != nil {
		for _, p := range opts.Runtime.Probes {
			row := ProbeResult{
				ID:         "runtime:" + p.Name,
				Kind:       "runtime",
				Status:     p.Status,
				DurationMS: p.DurationMS,
			}
			if ProbeStatus(p.Status) == ProbeTimeout {
				row.Note = "projection timed out; skipped for this export (see state/runtime.json)"
			}
			env.report.Add(row)
		}
	}
	return env
}

// notef 追加一条包级注记（原文即注记文本的调用方直接 append env.notes）
func (env *stepEnv) notef(format string, args ...any) {
	env.notes = append(env.notes, fmt.Sprintf(format, args...))
}

// budgetReached 整包预算是否耗尽（采集各阶段自行让路；Options.Deadline 透传）
func (env *stepEnv) budgetReached() bool { return env.opts.DeadlineReached() }

// collectionBoard 探针间共享黑板（P-20261127-2 一次定死，防实施期临时发明）。
// 字段序 = 数据流序；只写不读的字段不存在——每个字段都列出消费方。
type collectionBoard struct {
	// ① raw 装箱计划（first 段产出）——消费方：②日志分析（逐文件窗口读）、
	// ④TLS 摘要（包内日志扫描）、装配段（raw 条目追加）
	raw []rawFilePlan
	// ② 日志分析产物——消费方：装配段（logs-summary/slow-requests/stalls/errors/
	// access-summary）
	an          *analyzer
	errorsText  string // renderErrors 收口（errors.txt）
	summaryText string // renderLogSummary 收口（logs-summary.txt）
	// accessSummaryJSON 访问日志自动摘要（P-20261223-8 S6）——消费方：装配段
	// （state/access-summary.json，与 routes.json 的跨重启互补面）
	accessSummaryJSON string
	// ③ 平台基线——消费方：⑤存储走查（Disk 水位）、④TLS 摘要（journal 样本）、
	// 装配段（platform.txt）
	platform PlatformInfo
	// ④ 宿主/进程/网络/TLS——消费方：装配段（state/host|net|tls.json、
	// tls-summary.txt）
	host       HostInfo
	netInfo    NetInfo
	tlsDoc     TLSDoc
	tlsSummary string
	// ④a 进程归因（P-20261223-8 S3，deep 档）——消费方：装配段（state/process-top.json）
	processTopJSON string
	// ⑤ 存储走查——消费方：装配段（state/storage.json / state/large-files.json）
	storage        StorageStats
	largeFilesJSON string
	// ⑥ 目录清点——消费方：装配段（state/data-dir-inventory.txt）
	inventory string
	// ⑦ dsh-web.log 摘要——消费方：装配段（dsh-summary.txt）
	dsh dshCollected
	// pre CPU 采样句柄（先行开表）——消费方：derived 段 profilesStep 无条件 stop
	// 收尾（非 deep 也必须 stop——采样器常开会持续吃开销）
	cpuProf *cpuProfileState
	// ⑧ deep 档案——消费方：装配段（profiles/* 条目追加 + notes）
	profileEntries []bundleEntry
	profileNotes   []string
	// 三处派生注入（原 inProcessDerivedSections/runtimeDerivedSections/
	// opts.ClientReport）——消费方：装配段按现序装箱
	inProcessSections []derivedSection
	runtimeSections   []derivedSection
	clientReport      *ClientReportSection
	terminalEvents    *ClientReportSection // 终端事件取证关联（P-20261207-3，条件性条目）
}

// collectionSteps 编排注册表：切片序 = 执行序（逐位复刻 P-20261127-2 解体前的
// 调用序）。序约束钉死：CPU 开表（pre）先行、raw 计划（first）最先、manifest
// 落位 index 1 在装配段；重排 = 行为变化 = 必须同步 orchestrate_test.go 快照
// 与 TestStepRegistryContract 并写明理由，禁止静默挪序。
//
// 新增取证面的接入方式（沿注册表扩展模式，不再改 Plan()）：实现 collectionStep
// （建议新单元落自己的域文件，如 profilesStep 在 profiles.go）→ 在本表对应执行
// 位插入一行 → orchestrate_test.go 快照补新条目位次。
var collectionSteps = []collectionStep{
	cpuStartStep{},         // pre：CPU 档案先行开表（序约束：开表先行于全部探针）
	rawPlanStep{},          // first：① 原文装箱计划（②/④/装配消费其黑板载荷）
	logAnalysisStep{},      // main：② 逐文件单遍日志分析（消费 ①raw）
	platformStep{},         // main：③ 平台基线+深度采样（⑤消费 Disk、④c 消费 journal 样本）
	hostinfoStep{},         // main：④a 宿主+进程自观测（共用 host.json process 段）
	processTopStep{},       // main：④a2 进程归因 Top 榜（P-20261223-8 S3，deep 档专属）
	netinfoStep{},          // main：④b 网络面
	tlsinfoStep{},          // main：④c TLS 证书元数据+包内日志摘要（消费 ①raw+③journal 样本）
	storageStep{},          // main：⑤ 存储/大文件同一次 WalkDir（消费 ③Disk）
	inventoryStep{},        // main：⑥ 目录清点
	dshSummaryStep{},       // main：⑦ dsh-web.log 采样摘要
	profilesStep{},         // derived：⑧ CPU 无条件收尾 + deep 档案（消费 pre 句柄）
	inProcessDerivedStep{}, // derived：进程内时间线派生面（requests/stalls/goroutine 栈）
	runtimeDerivedStep{},   // derived：注入面派生文件（share-health/self-probe）
	clientReportStep{},     // derived：浏览器侧报告关联（条件性条目）
}

// runCollectionSteps 统一管线：按 phase 三段遍历注册表，段内按切片序。
// deadline/report/notes 管线经 stepEnv 供给——单元 run 内只用 env 的口，
// 不再各自持有 deadline/report 局部变量（原八份样板的收敛点）。
func runCollectionSteps(env *stepEnv) {
	for phase := phasePre; phase <= phaseDerived; phase++ {
		for _, s := range collectionSteps {
			if s.phase() == phase {
				s.run(env)
			}
		}
	}
}
