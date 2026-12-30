package diagnostics

import (
	"encoding/json"
	"fmt"
	"io"
	"time"
)

// 装配段（P-20261127-2 自 Plan() 抽出； collector.go 守 ≤800 行包内体量纪律）：
// 各编排单元按名从共享黑板供给载荷，本文件只做「装箱顺序 + manifest 不动点」。
//
// 装配表现序原文不动（评审 A2）：装配序 ≠ 执行序——下载端首屏习惯（README+
// manifest 头先出、collection-report 派生面收尾、raw 原文追加、manifest.json
// 物理落位 index 1）是可观察行为的一部分，orchestrate_test.go 快照测试机械
// 守门；改序必须同步快照并写明理由。

// assembleBundle 装配 + manifest 不动点：消费全部黑板载荷，产出 Bundle
// （含 entries 与恒完整的 manifest）。
func assembleBundle(env *stepEnv) (*Bundle, error) {
	opts := env.opts
	red := env.red
	raw := env.board.raw

	runtimeText := renderRuntime(opts, red)
	selfCheckText, statusText, rtNotes := renderRuntimeSections(opts, red)
	env.notes = append(env.notes, rtNotes...)
	// includedBytes 口径如实标注：脱敏/路径归一只会让写入文本变短，manifest
	// 计的是「计划覆盖的源字节」——排障时不至于拿它跟 zip 实际体积对不上而
	// 怀疑包被截了
	env.notes = append(env.notes, "manifest includedBytes counts SOURCE bytes covered by the pack plan; masking/path normalization can only shrink the written text")

	b := &Bundle{now: opts.Now, Report: env.report}
	entries := make([]bundleEntry, 0, len(raw)+30)
	add := func(name, source, status string, original int64, content []byte, reason string) {
		entries = append(entries, bundleEntry{
			meta: Entry{
				Name: name, Source: source, Status: status,
				OriginalBytes: original, IncludedBytes: int64(len(content)),
				Reason: reason,
			},
			content: content,
		})
	}
	add("README.txt", "", StatusDerived, 0, []byte(renderReadme(opts)), "")
	add("logs-summary.txt", "", StatusDerived, 0, []byte(env.board.summaryText), "")
	add("slow-requests.txt", "", StatusDerived, 0, []byte(env.board.an.renderSlowRequests()),
		"slow [GIN] lines (>=1s), Top500, query strings dropped at parse time")
	add("stalls.txt", "", StatusDerived, 0, []byte(env.board.an.renderStallsFile(opts.Now, red)),
		"watchdog primary + log gaps as historical context (gaps without a spanning request are marked likely-idle)")
	add("errors.txt", "", StatusDerived, 0, []byte(env.board.errorsText),
		fmt.Sprintf("WARN+ERROR first occurrence per signature (masked=%t), capped at %d lines / %d bytes; repeated signatures counted with first/last", opts.Mask, errorsMaxLines, errorsMaxBytes))
	add("dsh-summary.txt", "", StatusDerived, 0, []byte(env.board.dsh.text),
		"dsh-web.log sampled windows only: head 8MiB + tail 16MiB + middle samples; line counts are estimated")
	add("platform.txt", "", StatusDerived, 0, []byte(formatPlatformText(env.board.platform)), "")
	add("tls-summary.txt", "", StatusDerived, 0, []byte(env.board.tlsSummary),
		"TLS handshake errors found in packed logs (+journal sample); count scope is the bundle, not the whole host history")
	add("state/host.json", "", StatusDerived, 0, []byte(renderHostJSON(env.board.host)),
		"Linux /proc primary (mounts/diskstats/PSI/status/wchan/io/limits/cgroup); command fallbacks use WaitDelay=500ms")
	add("state/process-top.json", "", StatusDerived, 0, []byte(env.board.processTopJSON),
		"deep-only: top processes in this cgroup by IO-byte delta / CPU% / RSS over a ~2s two-sample window (P-20261223-8 S3); comm only, never command lines; shallow/CLI/non-Linux write skipped")
	add("state/host-history.json", "", StatusDerived, 0, []byte(renderHostHistoryJSON()),
		"10s sampling ring (360 points = 1h), started by the service lifecycle; host CPU%/RSS sampled on ALL platforms (P-20261126-3 S2), /proc host fields on Linux only — offline CLI writes skipped")
	add("state/goruntime.json", "", StatusDerived, 0, []byte(renderGoRuntimeJSON(opts.Source)),
		"Go runtime snapshot (MemStats/GC stats/goroutines/OS threads) + 60s trend ring (120 points = 2h): heap/goroutine/GC-pause deltas — CLI form describes the collector process and says so (scope)")
	add("state/routes.json", "", StatusDerived, 0, []byte(renderRoutesJSON(opts.Now, opts.Source)),
		"route-level hot-spot aggregation, 24h window in fixed hourly buckets: count/totalMs/maxMs/4xx/5xx per route template; WS connections count only (their duration is the connection lifetime); *api-other*/*static* are the unmatched tracks")
	add("state/access-summary.json", "", StatusDerived, 0, []byte(env.board.accessSummaryJSON),
		"access-log percentiles per route template over the packed log days (p50/p95/p99 reservoir-sampled, max/avg exact), >=8s requests, freeze events (fast routes going slow in a 1-minute batch), WS connection jitter, diagnostics-export 409/429 — the cross-restart counterpart of the in-process 24h routes.json")
	add("state/net.json", "", StatusDerived, 0, []byte(renderNetJSON(env.board.netInfo)),
		"addresses/MTU/default route/DNS/TCP states+retransmits/per-interface counters; proxy env hosts only (userinfo never packed)")
	add("state/tls.json", "", StatusDerived, 0, []byte(renderTLSJSON(env.board.tlsDoc)),
		"certificate PUBLIC metadata only (fingerprint/validity/SAN/self-signed); private key is never read")
	// 注入面派生文件（进程内时间线 + share-health + self-probe）——derived
	// 编排单元载荷（P-20261127-2），装配按现序装箱
	for _, d := range env.board.inProcessSections {
		add(d.Name, "", StatusDerived, 0, []byte(d.Content), d.Reason)
	}
	for _, d := range env.board.runtimeSections {
		add(d.Name, "", StatusDerived, 0, []byte(d.Content), d.Reason)
	}
	// 浏览器侧报告（P-20261126-2 S2）：条件性条目——?clientReport=1 在场才出现；
	// 在场而无关联报告注 absent（absent 在 WriteZip 里只进 manifest 不进 zip，
	// 与更新链日志缺席同一证据语义）
	if cr := env.board.clientReport; cr != nil {
		if len(cr.Report) > 0 {
			add("state/browser.json", "", StatusDerived, 0, cr.Report, cr.Reason)
		} else {
			add("state/browser.json", "", StatusAbsent, 0, nil, cr.Reason)
		}
	}
	// 终端事件取证（P-20261207-3）：条件性条目——?terminalEvents=1 在场才出现，
	// 在场而无关联（窗口过期/cookie 缺失/前端未发本腿/经 /proxy 的远程形态
	// cookie Path 不匹配 fail-closed）注 absent+reason；与 browser.json 同族
	// 三态，两条腿各自独立判态（一腿失败不影响另一腿）
	if te := env.board.terminalEvents; te != nil {
		if len(te.Report) > 0 {
			add("state/terminal-events.json", "", StatusDerived, 0, te.Report, te.Reason)
		} else {
			add("state/terminal-events.json", "", StatusAbsent, 0, nil, te.Reason)
		}
	}
	// 自动快照附带（P-20261127-6）：最近一份内存态证据存档作 derived 条目——
	// 崩溃/OOM 后内存环清零，包里能带走的是挂之前最后一次周期快照。absent
	// 缘由（新装/刚开启/坏文件/超限）如实注明；快照在采集时刻已过 Redactor
	if opts.AutoSnapshot {
		latest := LatestAutoSnapshot(opts.DataDir)
		if len(latest.Content) > 0 {
			add(autoSnapLatestName, "", StatusDerived, latest.Bytes, latest.Content,
				fmt.Sprintf("latest automatic snapshot %s (trigger=%s, captured %s); masked at capture time — export mask=0 does not un-mask it",
					latest.Name, latest.Trigger, latest.GeneratedAt))
		} else {
			add(autoSnapLatestName, "", StatusAbsent, 0, nil, latest.Reason)
		}
	}
	add("state/runtime.json", "", StatusDerived, 0, []byte(runtimeText), "")
	add("state/selfcheck.json", "", StatusDerived, 0, []byte(selfCheckText), "")
	add("state/update-status.json", "", StatusDerived, 0, []byte(statusText), "")
	add("state/data-dir-inventory.txt", "", StatusDerived, 0, []byte(env.board.inventory),
		"metadata only (existence/mode/size/entry counts); credential paths never packed")
	add("state/storage.json", "", StatusDerived, 0, []byte(renderStorageJSON(env.board.storage)),
		"storage statistics only (size/entry counts; file content never read)")
	add("state/large-files.json", "", StatusDerived, 0, []byte(env.board.largeFilesJSON),
		"top 20 files from the SAME storage walk (no extra walk); data/ counts only, no file names")
	add("state/collection-report.json", "", StatusDerived, 0, []byte(env.report.render()),
		"per-probe status/duration/skip reason (ok|skipped|timeout|budget|denied) + logWrite probe")
	// deep 档案条目（二进制面：content 原字节直写 zip，status=derived）
	entries = append(entries, env.board.profileEntries...)
	if len(env.board.profileNotes) > 0 {
		env.notes = append(env.notes, env.board.profileNotes...)
	}
	if opts.Deep && opts.Runtime != nil {
		env.notes = append(env.notes, "profiles/* are standard pprof gzip protobuf, written WHOLE or dropped WHOLE (never truncated); "+
			"the binary face is not passed through the text redactor — -trimpath builds embed no build-machine absolute paths")
	}
	for _, rf := range raw {
		rf := rf
		entries = append(entries, bundleEntry{
			meta: rf.meta,
			open: func() (io.ReadCloser, error) { return openRaw(rf.abs, rf.size, rf.inc, red) },
		})
	}
	// manifest.json 落位 README 之后（下载一开始先看见包里有什么）
	manifestIdx := 1
	entries = append(entries, bundleEntry{})
	copy(entries[manifestIdx+1:], entries[manifestIdx:])
	entries[manifestIdx] = bundleEntry{}

	b.entries = entries
	// manifest 是自引用（自身大小影响自身内容）：定长迭代到不动点，
	// 3 轮内必收敛（大小数字位数变化有限）
	var manifestJSON []byte
	for i := 0; i < 4; i++ {
		meta := make([]Entry, 0, len(entries))
		for j, e := range entries {
			if j == manifestIdx {
				meta = append(meta, Entry{
					Name: "manifest.json", Status: StatusDerived,
					IncludedBytes: int64(len(manifestJSON)),
					Reason:        "self-reference — includedBytes is this file's actual size; the field is estimated to a fixed point",
				})
				continue
			}
			meta = append(meta, e.meta)
		}
		b.Manifest = Manifest{
			SchemaVersion: 1,
			GeneratedAt:   opts.Now.Format(time.RFC3339),
			Version:       opts.Version,
			Source:        opts.Source,
			GOOS:          runtimeGOOS(),
			GOARCH:        runtimeGOARCH(),
			Mask:          opts.Mask,
			LogDays:       opts.LogDays,
			Deep:          opts.Deep,
			Entries:       meta,
			Notes:         dedupeNotes(env.notes),
		}
		b.Manifest.Totals = sumTotals(meta)
		next, err := json.MarshalIndent(b.Manifest, "", "  ")
		if err != nil {
			return nil, fmt.Errorf("diagnostics: marshal manifest: %w", err)
		}
		converged := len(next) == len(manifestJSON)
		manifestJSON = next
		if converged {
			break
		}
	}
	b.entries[manifestIdx] = bundleEntry{
		meta: Entry{
			Name: "manifest.json", Status: StatusDerived,
			IncludedBytes: int64(len(manifestJSON)),
			Reason:        "self-reference — includedBytes is this file's actual size; the field is estimated to a fixed point",
		},
		content: manifestJSON,
	}
	return b, nil
}
