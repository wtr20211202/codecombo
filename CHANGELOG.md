# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).
Version history starts at the first public release (v0.0.1-beta.1); earlier internal
history is not part of this public changelog.

## [Unreleased]

## [0.0.1-beta.13] - 2026-12-30

### Added

- **Remote instances stay consistent** — working on a remote instance now
  keeps every panel on the same page: file preview, note saving when its
  tab closes, and deploy/clone progress channels all follow the instance
  you are currently in; the Settings page labels which instance it is
  showing; and the Agent operations channel deliberately reconnects on an
  instance switch, so remote Agent events are no longer silently lost.
  Saving the main settings package while connected to a remote instance
  now shows a one-time "saved to the local instance" notice, so a change
  meant for the remote machine is not mistaken for a local one.
- **Whole-machine memory monitoring** — the system monitor gains a
  host-level memory watermark (sampled from a throttled health endpoint on
  all four platforms, with process memory accounting corrected to the
  same yardstick), plus latched notifications that fire when usage crosses
  a level instead of chattering around it.
- **Diagnostics: what happened around a stall** — the diagnostics bundle
  gains seven additions: host state captured right after a detected stall,
  per-process I/O and CPU attribution, disk latency timeline, per-stage
  request breakdown and WebSocket replay timing, a storage write-latency
  probe, an automatic summary of the access log, and retention across
  restarts. Exporting is also honest about itself: a running collection is
  injected with a bounded wait instead of blocking, a status endpoint
  reports progress, and the frontend polls it and reports the real
  outcome (queued / done / failed) instead of guessing.
- **Live terminal: visitors can replay history** — a visitor joining a
  shared terminal mid-stream now receives the full scrollback (offset
  aligned, fed in chunks, within an 8 MB budget), so redraw-heavy programs
  (such as coding agents) show the visitor the same history the host
  sees, instead of only what happens after they joined.
- **Host list ordering** — remote-management host groups and hosts can be
  reordered (move up/down, drag headers and hosts, root-level drag order),
  and the file manager's path bar segments are click-to-edit.
- **Notes: untitled notes are distinguishable** — multiple "Untitled
  note" tabs and sidebar entries now carry persistent per-note numbers
  (lowest free number reused), assigned by the server so every window
  agrees.
- **Commit history: filter by author** — recognized authors appear as
  multi-select filter tags; the server side OR-s the selected authors
  together, with case-insensitive substring matching consistent between
  list and search.

### Changed

- **Faster everywhere it was waiting** — server logs are written
  asynchronously through a bounded queue (responses no longer wait for
  log flushes, roughly three orders of magnitude fewer write syscalls;
  dropped lines are counted, shutdown drains what it can); UI-state saves
  skip the disk sync while keeping atomic replacement, so saving a layout
  no longer stalls on disk; the dashboard's outbound checks (instance
  probing, update check) run in parallel with limits and back off after
  failures instead of blocking or retrying in a tight loop; and the
  dashboard version lookup is cached in-process and fetched after the
  page settles instead of competing with startup.
- **Update checks remember failures** — when the update source is
  unreachable, checks within a backoff window (starting at 10 minutes,
  doubling per consecutive failure, capped at 6 hours) return the last
  conclusion without paying another connection timeout; switching sources
  clears the memory, and `?force=1` on the check endpoint bypasses it.
- **Interface polish** — the project home adapts faster and lists projects
  sooner; workspace keyboard navigation and tab scrolling are smoother
  with the dashboard and share manager loaded on demand; large-directory
  scrolling and terminal output handling are optimized and project forms
  behave consistently.

### Fixed

- **Layout restore no longer opens vanished files** — restoring a layout
  verifies every file against the instance first (batch existence check),
  drops the dead entries and persists the cleaned layout, instead of
  surfacing 404 errors; instance switching also resets in-memory preview
  state and skips deep links to files outside the current instance.
- **Remote file preview through a proxy** — HTML previews use relative
  bases (page shell links and docx embedded media included), so
  proxied instances no longer resolve assets against the wrong prefix.
- **Special characters in file names** — names containing `#`, `?` or
  `%` now survive the instance proxy byte-for-byte (escaped-path
  forwarding, no double decoding), matching direct access; path-traversal
  protection is unchanged.
- **Multi-tab settings stomping** — reading UI state no longer resets the
  dirty-key baseline, so two tabs editing settings no longer overwrite
  each other's changes on save (reads and writes are separated; the
  baseline is established once at startup).
- **Status-bar version badge self-heals** — a badge that failed to load at
  startup now retries with backoff and can be retriggered, with a loading
  placeholder instead of staying blank.
- **Diagnostics disk statistics** — fixed `/proc/diskstats` column
  misparsing (real 14-column layout, read/write times now filled) and
  triple counting across whole-disk/partition/device mappings (only
  physical disks are counted).

## [0.0.1-beta.12] - 2026-12-08

### Added

- **Diagnostics auto-snapshot** — evidence no longer depends on catching the
  moment: the server periodically writes an in-memory evidence snapshot
  (runtime state, routes, recent requests, stall history with stacks,
  shallow heap and goroutine listings) into `diagnostics/auto/` under its
  data directory, keeping the most recent copies within a size cap with
  atomic writes. When a detected stall recovers, a fresh capture is taken
  automatically (rate-limited to once per hour). Exporting a bundle
  attaches the latest snapshot by default, and the offline agent can list
  or fetch snapshots directly without exporting the whole bundle. The
  interval is configurable in Settings (default 6 hours; 0 turns it off)
  and takes effect without a restart.
- **Terminal flicker forensics** — terminal panes keep a ring of recent
  events (resizes, visibility changes, replays) that ships inside the
  diagnostics bundle, so a flicker report now carries the actual
  server-side and terminal-side sequence instead of a written description.
  On the client, self-healing redraws are deduplicated so a hidden pane
  coming back no longer flickers, and the last frame is kept while a pane
  remounts instead of flashing blank.
- **Approval badge: collapse and drag** — the persistent "fully allowed"
  badge can be collapsed to a small pulsing dot (click it to bring the
  full badge back; reloading returns the full badge, so the reminder is
  never lost). The collapsed dot can be dragged anywhere on screen and the
  position is remembered; a reset button in Settings → General puts it
  back in the corner.

### Changed

- **Ctrl+` focuses the terminal first** — when the terminal panel is open
  but not focused, pressing Ctrl+` now focuses it instead of closing it;
  only an already-focused panel closes. Opening the panel also focuses
  the terminal directly, so the first keystroke no longer needs the mouse
  (matching common editor-keyboard conventions).

### Fixed

- **Live terminal: visitors saw a scrambled first screen** — the
  "stair-step" misaligned output on the share page is fixed at the root:
  the first screen is now seeded through the same replay chain the live
  view uses (history and visible screen joined with proper line endings
  plus the real cursor position), instead of a raw line-feed replay that
  walked every line down the screen.
- **Notes: false "changed by someone else" conflicts** — typing in a note
  no longer pops conflict warnings: saves are serialized per note, a
  conflict against your own last save heals itself silently, and the
  conflict notice stays docked instead of jumping around.
- **Notes: real conflicts merge automatically** — when two writers
  genuinely diverge (a second tab, a collaborator), appended lines are
  merged with a strict tail-append three-way merge instead of forcing one
  side to be discarded; returning to the tab re-checks freshness before
  writing, so the two-sided result is kept.
- **Terminal unresponsive after sitting idle** — leaving a session open
  overnight no longer freezes input: panes evicted by the memory cache
  remount with their focus chain restored, and the terminal now wakes its
  own connection on activity instead of waiting for a push that never
  arrives.
- **Sidebar resize handle** — dragging the panel divider no longer sticks
  mid-drag or ignores fast movements (pointer capture with cancel and
  window-blur fallbacks); the handle's hit zone now hugs the divider so
  grabbing it no longer misses, dragging against the min/max edge shows a
  clear "not allowed" cursor instead of doing nothing, and a locked
  layout explains why dragging is disabled.
- **File tree tooltips** — hovering a file shows its full path again (a
  shortcut hint had hijacked the tooltip for every row); rows whose name
  is truncated by the column now show the complete path on hover.
- **Commit history search** — searching now respects the selected branch
  instead of always searching all branches, with an "all branches" toggle
  next to the search box; the branch selection also survives closing and
  reopening the panel.

## [0.0.1-beta.11] - 2026-11-27

### Added

- **Diagnostics bundle v2: server-side forensics** — the bundle now answers
  "which request was slow, where did the time go, was it the machine or the
  network": a request timeline (requests of 1 s or more, route-templated,
  query strings never recorded); an in-process stall watchdog sampled every
  second that tells a blocked process apart from a suspended VM or host
  (stalls of 10 s or more carry aggregated goroutine stacks); errors grouped
  by normalized signature, so a repeating handshake error no longer crowds
  out everything else; host state (mounts, disk, pressure, I/O — `/proc` on
  Linux, command fallbacks elsewhere) with a one-hour history; a TLS
  certificate summary (public metadata only — private keys are never read —
  listing the names that no longer match the machine's current addresses);
  network state (addresses, MTU, routes, DNS, TCP retransmits; proxy
  variables as `scheme://host:port` only); per-stage timings of the share
  list; and the largest files with a log-rotation check. Every probe writes
  its outcome to `collection-report.json` — a probe that times out is
  recorded, not hidden.
- **"Deep diagnostics" option** — a new checkbox (~30 s) adds host,
  certificate and network forensics plus pprof profiles (heap, goroutine,
  block, mutex; a 5 s CPU profile on request) that can be read offline with
  `go tool pprof`. Profiles never contain build-machine paths. Block and
  mutex sampling runs at a low rate from startup so those profiles have
  data (`CC_DIAG_PROFILE_RATE=0` turns it off). The offline CLI gains the
  same mode: `codecombo diagnostics --out diag.zip --deep`.
- **Performance evidence** — `goruntime.json` (memory statistics, GC pause
  distribution, goroutine and thread counts, with a two-hour trend ring);
  process self-observation on all three platforms (CPU, memory, handles,
  threads — Windows and macOS were previously skipped); and `routes.json`, a
  24-hour per-route table of count, total, average and maximum time plus
  4xx/5xx counts — the first place to look for "which endpoint is slow".
- **Browser-side diagnostics** — Settings → Monitor → Service logs gains
  "Export browser diagnostics": this session's failed requests, uncaught
  errors, WebSocket close codes and resource load failures, sanitized at
  capture time (no bodies or tokens; URLs lose their origin, query string
  and share tokens), downloaded as a local JSON file without going through
  the server. "Export diagnostics" now posts a fresh browser snapshot first,
  so one zip carries both the server and the browser side
  (`state/browser.json`); if that upload fails the server-side bundle still
  downloads, with a short notice. Instances opened through remote `/proxy`
  access omit the browser entry.

### Changed

- **Paste uploads: higher default, now configurable** — pasting into the
  local terminal accepts files up to 100 MB (images up to 20 MB), up from
  20 MB / 10 MB; share visitors and remote terminals keep 20 MB / 10 MB. A
  new "Paste upload limits" block in Settings → Terminal sets the file and
  image limit per context — the local terminal can go up to 512 MB, share
  and remote can only be tightened below their defaults — and takes effect
  immediately after saving. Over-limit errors name the limit in MB instead
  of a raw byte count, and the frontend checks the size after image
  compression, before anything is uploaded.
- **Visual effects: Standard or Reduced** — a new Settings → Appearance
  option. Reduced turns off frosted-glass blur and decorative animations
  (loading spinners and other necessary feedback stay) and makes overlays
  opaque; it is recommended over remote-control tools (UU, Sunlogin,
  TeamViewer), screen sharing and on low-end machines, where it means fewer
  overlay flickers and dropped frames. The choice is per device. Frosted
  blur is also off by default on modal masks and panels (the lock screen
  keeps its blur for privacy). `?__lowfx=1` switches it on without opening
  Settings. Reduced lowers flicker; it cannot remove flicker that comes from
  the remote-control capture side itself.
- **Shared terminal on wide, short windows** — a "Fit window / Zoom in"
  toggle in the page header shrinks the font so every row is visible (never
  smaller than 12 px — below that it falls back to width-first zoom). By
  default the page chooses automatically. Full-screen programs that use the
  alternate screen stay anchored to the bottom and re-layout when they
  switch buffers, and the header compacts on short viewports. `?fit=window`
  or `?fit=width` forces a mode in the link.

### Fixed

- **Shared terminal scrolling, second pass** — scroll writes are merged
  into one per animation frame, with a short suppression window after a
  wheel gesture and a two-frame confirmation at the bottom, so resizing or
  new output no longer yanks the view back. Scrollback history is reachable
  again in the oversized view: keep scrolling up past the top to read it,
  and leave with the "Back to live" button or by scrolling back down. The
  replay tail grows from 128 KB to 512 KB, so a reconnect restores more of
  the recent output.
- **Share creation dialog width** — on a 1920 px screen the dialog
  stretched across the whole window (inputs nearly 1900 px wide); it is now
  560 px and centered.
- **Paste upload limit inputs** — the six number inputs rendered with zero
  width (the unit suffix squeezed them out); they now have a fixed width,
  wrap per row on narrow screens and carry accessible labels.
- **"Restore default" for paste limits** — it used to write 0, which was
  clamped to 1 MB and left the row marked as changed; it now writes the
  real default values, and the limits count toward unsaved changes.
- **Remote terminal uploads** — the remote paste path was missing the
  request body size cap that the local and share paths already had.

## [0.0.1-beta.10] - 2026-11-23

### Added

- **One-shot diagnostics bundle** — a new "Export diagnostics" button in
  Settings → Monitor → Service logs (backed by `GET /api/system/diagnostics/export`)
  packs everything needed to triage one machine into a single zip: all-module
  daily logs (3 days by default, capped by `logRetentionDays`), the update
  chain (`update.log`, `update-subprocess.log`, `update-restart.log`),
  `crash.log`, `dsh-web.log`, the PID file with its version line,
  `update-result.json`, a `logs-summary.txt` (line/level/module counts and
  first/last timestamps per file), an `errors.txt` with every WARN/ERROR line,
  the platform baseline (OS/arch/CPU/memory/timezone/disk; `cmd /c ver` and
  `sc query` on Windows, `uname`/`sw_vers` elsewhere) and basic runtime state
  (supervise form, argv, whitelisted `CC_*` env, ingress/egress projections,
  self-check report, update status). Files that are expected but missing appear
  as `absent` in `manifest.json` — a missing `update.log` is itself evidence.
  Credential paths (`master-key`, `data/`, `config.json`, `*.pem`, `*.key`,
  `id_*`, `*cookie*`, `*authorization*`) are never packed, log lines are masked
  by default (`mask=0` opts out) and the data directory appears as `$DATA_DIR`.
  Files over 8 MiB keep a 2 MiB head plus a 14 MiB tail with an explicit
  truncation seam (failure evidence lives at the end); `?probe=1` previews the
  size before downloading. Exports are single-flight with a 30 s cooldown and
  audited as `diagnostics.export`. When the service does not start at all,
  `codecombo diagnostics --out x.zip` runs the same collector offline.

- **Diagnostics bundle: platform deep sampling** — the bundle now answers "what
  is supervising this process, what is it listening on, what is running" on all
  three platforms: macOS `launchctl print gui/<uid>/com.codecombo` (capped at
  200 lines / 32 KiB; job state, run count and last exit code are the first-hand
  evidence for the launchd group-kill failure class), Linux `systemctl show
  -p Restart,KillMode,Type,User` (`KillMode=process` is the discriminator) plus
  a best-effort 200-line `journalctl` tail and `ss -ltnp`, Windows `sc query`
  plus `netstat -ano -p tcp` (no process tree on Windows — scan cost versus
  value; `tasklist` hint instead), and a `ps` process tree on unix filtered to
  this binary plus up to three tmux lines. Machine memory comes from
  `/proc/meminfo`, `sysctl hw.memsize` or `wmic` (absent WMIC is skipped, not an
  error). Each command is read-only, capped at 3 s, runs unprivileged, and its
  output is masked/path-normalized line by line; a missing tool or permission
  denial is recorded as `skipped`. macOS `log show` is never run automatically
  (slow, redacts `<private>`) — the command and the `DiagnosticReports` path
  hint are documented in the bundle README. New `state/storage.json` reports
  data-directory size/entry counts per top-level entry (statistics only, file
  content is never read) and `state/runtime.json` gains a terminal-session
  summary (counts/status by kind/origin/backend; never ids, names, paths or
  output). The offline CLI marks the session summary as skipped.

- **Guest paste-to-upload in writable shares** — a guest holding write access
  can paste images and files into the shared terminal the same way the owner
  can: images are compressed when needed, the file is uploaded, and its path
  is inserted into the input line. While the guest can type, pasted files go
  to the terminal; without typing rights they still land in the
  collaboration inbox. Viewers also gain link detection, an in-terminal find
  bar, selection copy (Ctrl+Shift+C or the copy button, with a fallback for
  restricted contexts) and a WebGL fallback on context loss; inline image
  rendering stays disabled while text masking is on.

- **Failure evidence on disk** — the update swap subprocess now writes its
  own stdout/stderr to `logs/update-subprocess.log` and its exit
  code/signal is recorded on the parent's verdict line; fatal crashes
  (a panic in any goroutine, fatal runtime errors) land in `logs/crash.log`;
  and `CC_LOG_LEVEL=debug|info|warn|error` controls log verbosity without a
  settings toggle (the effective value is visible in `/api/selfcheck`).
  Panics in event subscribers, scheduled jobs and webhooks are logged with
  their stack, rate-limited to one per minute per site, instead of vanishing.

- **A visible upload button in the guest delivery panel** — in addition to
  drag-and-drop and paste, so a guest who cannot drop a file still has an
  obvious path; per-file results and retry come with it.

### Changed

- **Update outcome says which version you are on** — when an update attempt
  ends with the service reachable but still on the old version, the version
  panel now states it explicitly ("update not completed, still on vX") with
  a link to download manually, instead of a generic unknown state.

- **Access hints and default ports documented** — install script output,
  README, site and docs now show `https://` access with a self-signed
  certificate note (and an `http` fallback hint when TLS startup fails), and
  a new "default ports" section explains each port and how to turn it off:
  9999 main (TLS on by default; `--no-tls` or `CC_TLS=0`), 10000 the
  loopback helper (exists only with TLS), 10001 the share sub-service, 10002
  the plaintext companion port (`httpPort: 0` to disable).

- **macOS manual-replacement guidance** — the upgrade docs spell out the
  quarantine and launchd process-group cases with a three-way triage, so an
  in-app update that appears stuck can be identified from the log files in
  one step.

### Fixed

- **launchd installs no longer roll back on every release after the first
  one** — the stale-instance check that runs after the swap used to accept
  *any* PID-file version line as proof that the running instance was already
  the new binary. Every instance that can write the version line — including
  the one KeepAlive relaunches from the old binary mid-swap — writes it with
  its own version, so from the second in-app update onward the pre-swap
  instance was never terminated, the version gate never saw the target
  version, and the update rolled back after the ten-minute guard. The check
  is now a single shared predicate: the running instance is skipped only when
  its version line equals the target (center-deployed updates have no
  concrete target and compare against the pre-update version instead). A PID
  file without a live instance is no longer "nothing to do" either: the
  updater waits up to 10 s for the relaunched instance to write its PID file
  and fails honestly — rolling back within seconds instead of after the
  ten-minute guard — when none appears. The `launchd terminate` log line now
  states the real reason (no version line / version mismatch / unverifiable)
  instead of claiming a swap that was never verified.
- **macOS launchd in-app updates no longer die silently** — the swap
  subprocess now starts in its own process group, so launchd's cleanup when
  the main process exits can no longer kill it before it even writes its
  log (on launchd installs up to v0.0.1-beta.9 the update never completed:
  the app silently stayed on the old version, with no error and no result
  file). Both plist writers (install script and remote deployer) now emit
  `AbandonProcessGroup=true` as a second layer — it applies to older
  binaries as soon as the plist is rewritten, and remote-deployed macOS
  instances pick it up from a fresh remote deploy. Together with the
  stale-instance termination in this release, a launchd install now
  actually lands on the new version.
- **Guest paste no longer "does nothing"** — every pre-gate cause (no write
  access, application pending, input control not held, access revoked or
  expired) shows a specific hint at the paste surface, and attempts are
  recorded before the gate so the diagnostics trail is no longer empty; a
  writable guest's input line also focuses itself as soon as typing is
  allowed.
- **Ctrl/Cmd+V works in a focused shared terminal** — a focused writable
  share terminal passes paste through natively: images and files go to the
  upload chain, plain text goes through the normal paste path, and the host
  no longer receives a literal `^V`. Read-only share pages keep their
  previous behavior.
- **No more scroll flicker in shared terminals** — the shared terminal now
  has a single scroll surface: reading history no longer gets yanked back
  to the bottom when new output arrives, and the scrollbar belongs to the
  page instead of xterm's own. In the oversized (scrollable) view the wheel
  scrolls the page rather than being forwarded to full-screen apps' mouse
  reporting — their own scroll keys still work; the fitted view behaves
  exactly as before.
- **Writable shares reconnect instead of giving up** — a dropped connection
  now backs off (1s → 2s → 5s → 10s), probes whether sharing is still on,
  and resumes in place without a reload (scrollback preserved). Turning
  sharing off, expiry, revocation and password changes route to their final
  states instead of retrying forever, and a writer-limit denial shows a
  visible message.
- **Keyboard control is always handed back** — revoking, rotating or
  expiring a share now always releases the input gates; previously a gate
  could leak and keep the owner locked out of their own terminal.
- **Resize feedback loop in write-enabled shares** — the write-enabled
  terminal no longer bounces viewport changes between owner and viewer
  (extra columns, state refreshes, an owner attach that never settles); the
  grid settles at the intended size.
- **Dropping a file on any share page is safe** — read-only, live,
  terminal, canvas and frozen pages all intercept file drops, so the
  browser no longer navigates away to the dropped file.
- **The collaboration inbox only receives intended files** — paste
  arbitration now listens at the window capture phase, so unrelated pastes
  are no longer delivered to the inbox.
- **npm installs: a settings-page restart no longer breaks the app** — the
  npm wrapper is now a loop supervisor: the restarted process reports
  readiness through a dedicated exit handshake, the wrapper tells "restart
  requested" apart from a genuine crash, and the PID file is only removed
  by the process that wrote it.
- **Silent failures surfaced** — fifteen backend paths that discarded
  errors without a trace now log them, and the frontend's silent-failure
  classes (network, storage, clipboard, resize observers) were classified
  and fixed; a static check keeps new silent discards out.
- **Narrow-window layout** — the home top bar wraps instead of overflowing
  at narrow widths, and file-tree header titles no longer break mid-word.

### Upgrade notes

- **macOS launchd installs (one-line script) on v0.0.1-beta.9 or older
  cannot complete in-app updates.** Re-run the install script once: it
  rewrites the launchd plist with `AbandonProcessGroup=true`, which takes
  effect immediately and does not depend on the binary version. Instances
  installed by a central instance's remote deploy must instead get a fresh
  remote deploy from a central instance on beta.10 or later — **never**
  re-run the install script on those (it drops `PATH`/`WorkingDirectory`/
  `NoNewPrivileges` and reverts the bind address to loopback). If the
  binary was ever replaced by hand with a browser-downloaded artifact,
  clear the quarantine attribute (`xattr -d com.apple.quarantine <binary>`)
  or download it with `curl`.
- **Windows services, systemd installs and bare/foreground processes** need
  no manual step: this release arrives through the normal in-app update.
  Self-built systemd units must keep `KillMode=process` — the systemd
  default (`control-group`) kills the swap subprocess the same way launchd
  did, with the same silent result.
- **npm installs** upgrade with `npm i -g codecombo@latest`.

## [0.0.1-beta.9] - 2026-11-22

### Added

- **In-app file preview** — preview documents right in the editor without
  creating a share link first: a breadcrumb "Original ↔ Preview" toggle
  renders markdown, CSV, spreadsheets, Word documents (images and embedded
  attachments included), PDFs, images and sandboxed HTML, with per-format
  preference remembered. The share-preview pipeline was extracted into a
  shared package, so fixes and features land on both sides at once.
- **Terminal share "Permanent" tier** — live terminal shares can now be
  truly permanent: an explicit server-side channel, a "permanent" badge
  across the management UI, an expiry editor on each share row, and a
  warning-instead-of-error combination with the unfiltered mode.
- **Guest keyboard input, unified** — the two guest-typing modes
  (application+approval and open direct input) are consolidated into one
  state machine: the switches no longer race over the owner's keyboard,
  arrival of an application is always visible to the owner (notification +
  10-minute validity + pending projection), the old direct-input endpoints
  are retired, and auditing is unified under a single event.
- **docx embedded attachments** — embedded objects (OLE packages) in shared
  Word documents are visible with a 📎 download link and correct original
  filenames (GBK decoding supported); previewable types open in a dedicated
  viewer page; and the extraction chain now works against real Word files,
  where it previously failed systematically.
- **Quickdrop multi-file delivery** — guests stage files (drag / paste /
  multi-select) with thumbnails and upload progress, and get a local
  delivery history; owners get a delivery log with per-file listing,
  sensitive-file marking, direct browser downloads and one-click revoke;
  the share link can be re-copied across days.
- **`frontend.reload` device targeting** — agents driving a page refresh
  can target a specific device/browser binding, with session affinity and
  a graceful notification fallback.

### Changed

- **Share visitor pages, polished** — the terminal view scales up on wide
  screens (font up to ~3×, filling the viewport instead of leaving large
  empty margins) with the view pinned to the latest output; all visitor
  pages follow the light/dark theme switch; embedded-attachment shells gain
  a full-screen mode and an auto-collapsing options block; the writable
  banner and entry bars were merged; and the terminal canvas stays dark
  for readable input in light theme.
- **Quickdrop visitor page visual pass** — branded two-column layout,
  background ambience matching the document-share page, equal-height
  columns, and honest "text or files — at least one" wording.
- **Install script mirror fallback** — when the official download fails,
  install.sh retries via a mirror prefix (override or disable via
  `CODECOMBO_MIRROR`); root installs register the service directly instead
  of misrouting through sudo.
- **Share link picking** — loopback candidates are included, the browser
  address is preferred for loopback entries, and low-quality interface
  candidates are warned about at copy time.

### Fixed

- **Self-update no longer false-rolls-back** — the post-swap health wait is
  liveness-driven instead of a 15-second deadline, so slow machines are no
  longer rolled back mid-startup; the rollback path itself is hardened
  against losing the backup, and failures snapshot the ExecStart path for
  diagnosis.
- **Markdown preview** — wide images fit their column and open in a
  lightbox; the unified preview layout no longer leaks over the git panel
  or loses the toolbar on deep scroll.
- **dsh external targets** — the management surface works with non-loopback
  tokens, liveness checks dial TCP with an explicit not-ready state, and
  empty states explain what to do next.

## [0.0.1-beta.8] - 2026-11-15

### Added

- **Notes gain a tag system** — tag a note from the editor (chip row with
  autocomplete, up to 8 tags, merged into the same debounced save as the
  content), filter the library by tag server-side (AND-ed with the
  sidebar search), and see inline tag badges in the sidebar list.
- **Workspace panels remember state per scene** — the home page and
  project pages now keep separate memories for the notes/terminal/share/
  dashboard panels: each scene restores its own panel layout on entry
  (before the host mounts, so no flicker), and opening a workbench on the
  home page no longer implies the same panel state inside a project.
- **The npm install shape is recognized in the update panel** — update
  check/status responses carry an `npmManaged` flag; the version panel
  replaces the update button with an npm guidance block and a one-click
  copy of the install command; the getting-started page notes that the
  in-app updater steps aside for this install shape.
- **One-line installers hardened on macOS and Windows** — the one-liner
  now downloads the script to a temp file and runs it (instead of piping
  straight into `sh`/`iex`), with an end-of-script sentinel: a truncated
  or proxy-mangled download refuses to execute and points at the npm
  channel instead. macOS `sh` misreport fixes (POSIX-braced variables),
  TLS pinned for old .NET on Windows, and two new content gates keep the
  scripts ASCII-clean and sentinel-synced.
- **Site documentation pages** — getting-started and FAQ pages
  (zero-framework, bilingual, inlined into the site) with two-way
  navigation from the landing page.

### Changed

- **`npm i -g codecombo` tracks the newest release again** — the release
  workflow moves the `latest` dist-tag on every 0.x publish (it had been
  frozen at beta.2); README and site command surfaces updated for the
  transition.
- **Unified positioning strings** — the CLI `-h` header, systemd unit
  descriptions, Windows service name and the home subtitle now share one
  wording (self-hosted single-binary workbench).
- **README restructured** — a ten-minute "First steps" loop, an expanded
  what's-inside table, slimmer module highlights, and a two-entry Docs
  section (site user docs + in-repo architecture docs).
- **Release pages use explicit anchor ids** for the bilingual sections.
- **Notes tabs polish** — double-click empty tab-strip/sidebar space to
  create a note, double-click a tab to rename, keyboard cycling across
  tabs; the notes sidebar is width-adjustable (180–400 px).

### Fixed

- **Share manager** — the stale-snapshot badge now has a real lifecycle
  (lazy mtime comparison + bus subscription) with quick refresh; batch
  freeze carries the server-side constraint wording; the re-share dialog
  shows an explicit mode guide (batch rows disallow switching modes).
- **Editor tabs** — drag cursor semantics settled: no grab cursor over
  tabs, and the close button no longer starts a drag.
- **Notes survive home round-trips** — going home and back no longer
  force-closes the notes workbench (an explicit Esc still closes it, and
  that choice is remembered).
- **UI state hygiene** — two dead persistence keys retired (they were
  never wired); panel-state restore semantics are now pinned by a
  code-level registry, a lint gate and an e2e matrix.

## [0.0.1-beta.7] - 2026-11-12

### Added

- **Update restarts respect how the app is supervised** — after a
  self-update, the restart is routed per supervision form: Windows
  services hand back to SCM (`sc.exe start`), macOS launchd forms let
  KeepAlive relaunch, and bare/foreground processes respawn with the
  original command-line arguments — previously `--host`/`--data-dir`
  flags were silently lost on update. The new process detaches from the
  console (closing the window no longer kills it), its output lands in a
  log file under the data directory, and rollback chains follow the same
  per-form routing.
- **Session auto-naming** — agent terminal sessions are automatically
  named from their first user message (a short content summary); manual
  renames always win, and a settings switch turns auto-naming off (hot).
- **Terminal session groups** — custom groups gain collapse chevrons with
  member-count badges (parity with project groups), drag-and-drop with
  whole-section drop targets (drop anywhere on a group; reordering works
  from both surfaces), and a live hint when the runtime view hides
  groups. Agents can manage groups over the ops API
  (create/rename/reorder/delete, move sessions in and out) with change
  broadcasts to every open UI.
- **Release notes rendered in the update panel** — the in-app update
  panel shows the release notes as sanitized markdown with
  expand/collapse, plus a "view release page" external link.
- **`frontend.reload` agent primitive** — agents can trigger a page or
  view reload (handy after batch edits), gated by the same per-atom
  settings as the other frontend primitives.
- **dsh 0.2.2-rc.1 known-defect marking** — the version dialog flags the
  known-broken dsh release with a warning and upgrade guidance to
  rc.2+.

### Changed

- **Bilingual release notes get anchor navigation** — GitHub release
  pages now open with a language switch line ([English] | [中文]) and
  each language in its own anchored section (English first), replacing
  the collapsed fold; the switch line, both sections and their order are
  asserted at assembly time, so a malformed template fails the release
  instead of shipping silently.
- **Update restart troubleshooting docs** — README and the Linux deploy
  guide now document how each supervision form behaves across a
  self-update (systemd, Windows service incl. the transient STOPPED
  window, launchd, bare/daemonized), with logs and rollback notes.
- **Share visitor page status bar** — the snapshot/expiry two-line hint
  merges into one compact bar (full sentences remain on hover).

### Fixed

- **Notes handle external edits without disruption** — your own saves no
  longer echo back as external updates (per-window origin nonce);
  external changes from other windows swap in without unmounting the
  editor (cursor and selection stay anchored; identical content is a
  no-op); and the 409 conflict bar now actually appears on the real save
  path (it previously never fired due to an error-shape mismatch).
- **Sidebar resizer no longer steals text selection** — resize handles
  only respond on the sidebar side of the divider; the remote host list
  default width rises to 320 px (min 220), existing remembered widths
  are untouched.

## [0.0.1-beta.6] - 2026-11-11

### Added

- **Self-update downloads resume where they dropped** — large update
  downloads keep a `.part` file and resume at the byte offset on retry;
  splice safety is enforced with strong-ETag If-Range / 206 identity
  checks (a changed or swapped remote is refused and cleared, never
  spliced into your package); 200/416 responses fall back to a clean full
  download; and the package swap happens only after the integrity gate
  passes (atomic rename).
- **Automatic retry folded into the resume chain** — transient download
  failures retry with backoff and resume from the offset (progress never
  resets); deterministic failures such as 403/404 don't waste attempts;
  stale temp files are cleaned up after 7 days; and the failed-update
  card gains a one-click "Retry update".
- **Resume progress is visible** — the downloading state reports
  "resumed xx MB" (new `resumedBytes` field), so a long update over a
  flaky connection reads honestly instead of restarting at 0%.
- **System proxy detection joins the update routing** — outbound routing
  is now four-tier: explicit setting > environment variables > system
  proxy auto-detection (off by default; reads the registry on Windows,
  `scutil` on macOS, `gsettings` on GNOME) > direct. The detection tier
  honors NO_PROXY, every proxied path remains guarded by the
  official-domain allowlist, and the version panel shows the effective
  route backed by a new proxy-status diagnostics endpoint (addresses
  redacted, refreshable on demand).

### Changed

- **Update-proxy documentation** — the README gains a bilingual
  update-proxy section (the four tiers, the NO_PROXY stance, when
  detection runs); the Linux deploy guide shows systemd
  `HTTPS_PROXY`/`NO_PROXY` examples with a daemon-reload note; and the
  upgrade decision table adds the Windows-service row plus why re-running
  the installer is safe.

## [0.0.1-beta.5] - 2026-11-10

### Added

- **Update downloads through a proxy** — a new update-proxy setting with
  three-state outbound routing (direct / proxy / auto) lets self-update
  traffic go through your HTTP(S) proxy; proxy-routed requests are guarded
  by an official-domain allowlist so the update chain cannot be pointed at
  arbitrary hosts.
- **Update progress stays visible** — self-updates are accepted
  asynchronously and report their lifecycle from the server side: a global
  progress badge with staged detail (download → verify → swap → restart)
  keeps you informed after you leave the version panel, and failures
  surface as notifications instead of dying quietly.
- **Terminal selection-copy hardening** — the OSC 52 clipboard hand-off is
  unified across all terminal surfaces with tmux `set-clipboard on`;
  tmux version floors surface as a two-tier hint; a failed clipboard write
  gets a fallback toast; and a new tmux mouse-capture toggle (default on,
  hot-switchable, with a one-click "copy-first mode" shortcut) keeps
  drag-copy and scrolling working across TUI applications and older tmux
  builds.
- **Installer parameters documented** — README and the website now show
  one-line installer parameter examples, and `CODECOMBO_DATA_DIR` is
  honored end-to-end through service installation.

### Changed

- **`codecombo update` no longer swaps the binary while the server is stopped** —
  the standalone offline update path (download + replace without signature
  verification) is retired for supply-chain safety. The command now prints
  guidance instead: start the server and update via the verified in-app flow
  (signature verification + auto-rollback), or use your package manager (npm
  installs are pointed at `npm i -g codecombo@latest`). When the server is
  running, `codecombo update` keeps triggering the same verified,
  auto-rollback update as before.
- **"Already up to date" is now visible** — a successful update check
  renders an explicit success state and a checking state; the up-to-date
  decision is unified so the notification panel and the version panel can
  no longer disagree.
- **Upgrade guidance for existing installs** — the README gains an
  install-type decision table, route ranking, and diagnostics for the
  common `203/EXEC` systemd failure.

### Fixed

- **Windows background start survives console close** — `codecombo start`
  now detaches the daemon from the controlling console (closing the
  launcher window used to kill it); the installer diagnostics line runs a
  genuinely foreground `--serve`, and foreground/background wording is
  unified.
- **Script-installed instances can self-update and restart** — the install
  script provisions the same polkit rules the remote deployer uses, so the
  post-update `systemctl restart codecombo` is authorized instead of
  silently leaving the service down.
- **Windows installer upgrade ordering** — the service is stopped before
  the binary is moved into place, pre-checks fail fast before anything is
  overwritten, and a failed overwrite rolls back.
- **The 6-hour auto update check honors its switch** — turning off
  "auto check updates" now actually stops the frontend timer (with hot
  switching), instead of only muting the server-side check.
- **Update companion-asset failures surface** — signature/hash sidecar
  download failures are distinguished by state, retried a bounded number
  of times with cache bypass, and flagged at check time instead of
  surfacing only at install time.
- **Restart-from-page works over LAN** — restarting the app from the web
  UI now accepts a valid lock token over LAN connections (loopback-only
  before), authorized on both paths.
- **Install script downloads resume** — the main-package download in
  install.sh / install.ps1 passes curl `-C -` alongside the existing
  retries, so a dropped connection resumes the ~50 MB download instead of
  starting over.

## [0.0.1-beta.4] - 2026-11-09

### Added

- **Notes become a real multi-document library** — notes leave the sidebar
  strip: a notepad-style independent view opens as an overlay on the home
  page or fills the project page's main area; multi-document management with
  a recycle bin; a single global notes library with automatic migration of
  existing per-project notes (the old per-project storage and its endpoints
  are retired); three keyboard shortcuts in the notes domain; new notes
  start empty; the agent channel is fully open (agents can create, read and
  edit notes over the ops API).
- **Writable shares: "let the other side type" remote assistance** — a
  shared live terminal can now be opened for direct visitor input: the
  owner grants keyboard access per share behind an explicit confirmation
  and a mandatory passphrase; visitor keystrokes flow over a WebSocket
  uplink bridge straight into the PTY with token-bucket rate limiting;
  pasted blocks (large or multi-line) pass a command-risk pre-check and wait
  in an approval queue until the owner decides; disconnect releases the
  grant immediately and the owner's keyboard is restored; one-click revoke
  from the session badge, the share manager or the notification; the whole
  flow is audited.
- **Visitor terminal pages match the in-app terminal** — the three visitor
  pages (live / frozen / recorded) adapt their layout to the viewport;
  visitor rendering fidelity is aligned with the product terminal; live and
  frozen shares gain a server-side sensitivity-redaction toggle (unfiltered
  mode is labeled end-to-end); the share dialog surfaces TTL and passphrase;
  the collaboration bar overlays no longer squeeze terminal content; guests
  can paste images and files.
- **Mouse-mode Shift-drag selection** — when the terminal captures the mouse
  (DECSET 1000/1002/1003), holding Shift now still selects and copies text:
  an OSC 52 exclusive takeover replaces the clipboard addon, a hint bar on
  the pane marks the mode, insecure contexts fall back gracefully, and
  app-initiated copies suppress the hint so it does not nag after every
  successful copy.
- **Adjustable sidebars** — a generic sidebar resizer (drag, remembered
  width, min/max clamp, double-click reset, keyboard accessible); the
  remote-console host list is now adjustable between 200 and 480 px.
- **Session manager polish** — right-click menus gain the same share/export
  actions and live badge as the bottom terminal; going home now means a
  clean home (the session manager closes instead of following you around),
  while entering a project restores that project's previous layout.

### Changed

- **Home toolbar tidy-up** — lock-related actions get distinct icons
  (layout lock becomes a pin with two states), the version badge is folded
  into the logo entry, and the overflow menu gains icons.

### Fixed

- **Share dialogs invisible on the home page** — the four share-family
  dialogs now host at the app root so they render above any view instead of
  being trapped under the session-manager overlay.
- **Session manager blank after a home round-trip** — the selected icon
  stayed lit while the panel went blank; keep-alive watches now sync
  immediately with the selection.

## [0.0.1-beta.3] - 2026-11-06

### Fixed

- **Update checks never actually worked** — the built-in official source is
  a github.com web URL while fetch endpoints are REST API paths; the
  missing URL normalization made every check decode HTML as JSON and fail,
  surfacing as a misleading "no distribution source configured" toast.
  Web repo URLs now normalize to api.github.com, and check failures are no
  longer flattened into "up to date": an empty stable channel (only
  pre-releases published) says so and points to the "Follow pre-releases"
  toggle, while other failures (network, invalid source) surface their
  actual reason (beta.1/beta.2 regression).
- **Windows service data directory** — the service command line now carries
  `--data-dir` directly, pinning the data directory to the installing
  user's profile (`%USERPROFILE%\.codecombo`); the previous
  environment-variable approach silently did not take effect under
  LocalSystem, so the service started with an empty data directory instead
  of reusing the existing one.
- **Legacy upgrade via remote deploy** — migrating an old installation no
  longer fails with `install binary exit 1`: the binary is installed
  directly to the final ExecStart path (the legacy directory is renamed as
  a whole during the first-start migration), removing the chicken-and-egg
  deadlock between the install directory and the migration target. Failed
  installs now surface the remote command's stderr in the task log.
- **Path normalization on Windows** — short (8.3) components in a missing
  target's tail segment are resolved consistently; ancestor resolution
  used to drop the last path segment, causing false traversal rejections
  in edge cases.
- **Recent decisions overlay** — the recent-approval bar is now manually
  dismissable (✕) and only surfaces decisions from the last 48 hours, so
  it no longer permanently covers the terminal panel.

### Changed

- **Update settings take effect immediately** — the "follow pre-releases"
  toggle, update-source changes and the auto-check switch now apply on save
  without a restart. A "Restart app" button in the version panel covers the
  few settings that genuinely need one: Windows services restart via SCM
  failure-recovery, systemd via `systemctl restart`, foreground instances
  respawn themselves with the original arguments.
- **npm platform packages renamed** — `codecombo-win32-*` packages are now
  `codecombo-windows-*` (npm's spam heuristics weigh "win32" naming
  heavily; same-structure darwin/linux packages passed untouched). The
  `os: win32` field stays as npm's standard platform identifier, so
  `npm i -g codecombo` platform selection is unchanged.
- **npm publish flow** — the main package publishes first and a single
  package failure no longer aborts the rest; failures are collected and
  summarized at the end of the run.

## [0.0.1-beta.2] - 2026-11-05

### Added

- **Windows service support** — the registered Windows service now runs the
  real workbench: full SCM protocol (status reporting, stop/shutdown handling
  via the existing graceful exit path, 10s stop grace), service context
  detection in `--serve`, data directory pinned to the installing user
  profile via service environment.

### Fixed

- **Windows installer hardening** (five field incidents on PS 5.1):
  ASCII-only no-BOM script (encoding broke `irm | iex` parsing),
  `WindowsIdentity::Current` property access (method-call crash), line-by-line
  execution guard via WebClient single-string bootstrap, explicit curl exit
  checks (silent failures slid into verification), download progress bar with
  retry/timeouts (silent 50MB download looked like a hang), root/system
  account guard, service start verification with RUNNING polling and
  diagnostics instead of an unconditional "started" message.

## [0.0.1-beta.1] - 2026-11-03

First public release (beta).

### Added

- **Terminal workspace** — multi-session/multi-split/terminal tabs backed by
  real PTYs (ConPTY on Windows, creack/pty on Unix, optional tmux persistent
  sessions with output replay and service-restart recovery), scrollback
  bookmarks, full-output search, command blocks and run-state markers,
  image paste upload.
- **Agent collaboration** — one-click integration of local AI agent runtimes
  (claude / codex / dsh), approval cards for high-risk commands and batch
  replacements (per-item allow/deny), session continuation chains, scheduled
  agent tasks, dual-agent comparison, and an AI-queryable operations manual.
- **Agent ops channel** — agents can operate the workbench itself over a
  structured API: browser downloads, clipboard, open-file-at-line, dev-server
  preview links, ask/approval cards and cross-device notifications, with a
  rendered handbook (`GET /api/ops-manual`).
- **Git workbench** — hunk-level staging/unstage/discard, three-way diff,
  interactive rebase (pick/squash/fixup/reword/drop with drag-and-drop),
  merge preview, changelists and shelves, patch export/import, branch
  management, conflict resolution (text and 3-way), reflog, tags, submodules,
  worktrees, LFS, GPG signing support.
- **Credentials & auth** — per-host PAT/password storage, GitHub/Gitea OAuth
  Device Flow with auto refresh, SSH key generation/import with automatic
  per-host injection, AES-256 encryption of all secrets at rest via a local
  master key.
- **Remote capabilities** — remote host management (SSH credentials encrypted
  at rest), remote terminals (SSH PTY with optional remote tmux), one-click
  remote deployment pipelines (systemd service + dependency bootstrap) with
  live log streaming, port forwarding and an on-call health dashboard.
- **Multi-instance management** — one instance can manage multiple remote
  Codecombo instances through a central proxy (health overview, terminal and
  panel take-over, instance-to-instance sync, machine migration via encrypted
  `.scpkg` packages).
- **Sharing** — visitor links for files/folders/snippets/terminals with TTL,
  password gate, view-once (burn-after-reading) and frozen (read-only
  snapshot) modes.
- **Security foundation** — global lock with first-start password setup,
  idle auto-lock, per-IP rate limiting, approval-boundary output redaction,
  audit log with CSV export.
- **Self-update** — online update check with zero-config default source
  (the official GitHub repo; clear `updateURL` in settings to opt out),
  signature/checksum verification, child-instance binary cache forwarding,
  and automatic rollback on failed updates.
- **npm distribution** — `npm i -g codecombo` installs a thin wrapper plus
  the native binary for the detected platform (Windows/Linux/macOS,
  amd64/arm64) via optional dependencies — no postinstall scripts. Pre-release
  versions publish to the `next` channel (`codecombo@next`); npm-installed
  instances update through npm while the in-app updater steps aside.
- **Project website** — bilingual landing page with screenshots, scenarios
  and quickstart: https://wtr20211202.github.io/codecombo/
- **Cross-platform** — single static binary for Windows/Linux/macOS
  (amd64/arm64), no external database; all state in `~/.codecombo/`.

### Changed

- Documentation overhaul: quickstart moved to the front, complete
  what's-inside toolbox inventory, typical-scenario walkthroughs, and an
  open contribution guide (DCO-signed PRs welcome).

[Unreleased]: https://github.com/wtr20211202/codecombo/compare/v0.0.1-beta.13...HEAD
[0.0.1-beta.13]: https://github.com/wtr20211202/codecombo/releases/tag/v0.0.1-beta.13
[0.0.1-beta.12]: https://github.com/wtr20211202/codecombo/releases/tag/v0.0.1-beta.12
[0.0.1-beta.11]: https://github.com/wtr20211202/codecombo/releases/tag/v0.0.1-beta.11
[0.0.1-beta.10]: https://github.com/wtr20211202/codecombo/releases/tag/v0.0.1-beta.10
[0.0.1-beta.9]: https://github.com/wtr20211202/codecombo/releases/tag/v0.0.1-beta.9
[0.0.1-beta.8]: https://github.com/wtr20211202/codecombo/releases/tag/v0.0.1-beta.8
[0.0.1-beta.7]: https://github.com/wtr20211202/codecombo/releases/tag/v0.0.1-beta.7
[0.0.1-beta.6]: https://github.com/wtr20211202/codecombo/releases/tag/v0.0.1-beta.6
[0.0.1-beta.5]: https://github.com/wtr20211202/codecombo/releases/tag/v0.0.1-beta.5
[0.0.1-beta.4]: https://github.com/wtr20211202/codecombo/releases/tag/v0.0.1-beta.4
[0.0.1-beta.3]: https://github.com/wtr20211202/codecombo/releases/tag/v0.0.1-beta.3
[0.0.1-beta.2]: https://github.com/wtr20211202/codecombo/releases/tag/v0.0.1-beta.2
[0.0.1-beta.1]: https://github.com/wtr20211202/codecombo/releases/tag/v0.0.1-beta.1
