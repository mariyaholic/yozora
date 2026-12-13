<!-- encore:sim -->
# Learnings (Encore SIM Memory, ADR-0071)

### Theme gallery captures

- **Area:** design
- **Problem cluster:** Gallery image resolution during zoom
- **Root cause:** The browser capture returned 560 × 700 images with the initial device scale setting.
- **Rationale:** Set the capture clip scale explicitly and decode each result before saving.
- **Predicted vs observed:** All twelve themes in both languages produced 1120 × 1400 images. Chrome loaded every image and its localized label.
- **Provenance:** scripts/capture-themes.cjs and site/shots.

### Ferry motion

- **Area:** design
- **Problem cluster:** The panel and system can request different motion settings.
- **Root cause:** An animation embedded in a standalone SVG cannot read the panel's motion attribute.
- **Rationale:** Draw the ferry and skyline in one grid row and animate the ferry's background position with the panel stylesheet.
- **Predicted vs observed:** Chrome reported movement in normal mode and a stationary ferry with reduced motion. Classic kept its existing layout.
- **Provenance:** scripts/check-ui.cjs, 2026-12-13.

### Typewriter labels

- **Area:** design
- **Problem cluster:** Thin digits on a cream background
- **Root cause:** Cutive Mono has lighter strokes than the previous face at 11 px.
- **Rationale:** Increase small playback labels to 12 px and reinforce the strokes on Ledger and both Astra themes.
- **Predicted vs observed:** Chrome loaded both typewriter fonts and the panel fit at 320 px in English and Japanese.
- **Provenance:** scripts/check-ui.cjs and site/shots.

### Panel theme switching

- **Area:** design
- **Problem cluster:** Browser checks could stall on the initial theme.
- **Root cause:** The fixture starts on Night sky. Clicking the selected radio leaves the value unchanged, so the panel skips the save.
- **Rationale:** Start on Uika and return to Night sky last so each selection exercises the save path.
- **Predicted vs observed:** Each change should save once. Chrome reached all eleven selections and restored the original headings for all three classic themes.
- **Provenance:** scripts/check-ui.cjs with the synthetic playing track at 360 and 560 px.

### Train motion during blocked playback

- **Area:** design
- **Problem cluster:** Stationary train on first load
- **Root cause:** The train shared the ferry's playback condition, which required music to start.
- **Rationale:** Run the train whenever the visitor allows motion.
- **Predicted vs observed:** With autoplay blocked, the train remained at one position. After the fix it advanced 35 pixels in 800 ms.
- **Provenance:** Chrome at 1440 px with the user gesture policy.

### Harbor railway

- **Area:** design
- **Problem cluster:** Train disappearing mid-scene
- **Root cause:** The railway clip ended at x=747 in a 1600-unit landscape.
- **Rationale:** Extend the bridge across the viewport and loop only after the last carriage exits.
- **Predicted vs observed:** The train previously vanished near the midpoint. Chrome now shows it crossing the center.
- **Provenance:** Night Harbor SVG animation check at 1440 px.

### Music on page entry

- **Area:** design
- **Problem cluster:** Playback after a browser declines autoplay
- **Root cause:** Chrome can require a gesture before playing audible media.
- **Rationale:** Retry playback on interaction while keeping the play button independent. Honor the existing mute preference.
- **Predicted vs observed:** Chrome started immediately when permitted and waited for interaction under the gesture policy. A manual pause persisted across reloads.
- **Provenance:** Desktop and mobile website checks on feat/night-harbor.

### Reduced motion and SVG placement

- **Area:** design
- **Problem cluster:** Missing artwork in reduced motion mode
- **Root cause:** A universal transform reset displaced the SVG groups that position the harbor and sleeve illustrations.
- **Rationale:** Restrict reduced motion rules to transitions and animation. Keep static SVG coordinates intact.
- **Predicted vs observed:** The page should retain its layout when animation stops. The train and ferry moved to the origin and several sleeves lost their pattern until the reset was removed.
- **Provenance:** Chrome screenshots of site/index.html at 1440 and 390 pixels with reduced motion enabled.

## Narrow feature grid

- **Area:** design
- **Problem cluster:** Horizontal scrolling on small phones
- **Root cause:** A 300px minimum column exceeded the 272px content width.
- **Rationale:** Cap the column minimum at the available width.
- **Predicted vs observed:** The original grid required 324px at a 320px viewport.
- **Provenance:** Playwright Chrome, site/index.html, 320 × 900.

New entries follow the Structured Incident Memory schema (`arXiv:2611.18856v1`):
`Area` (`skills|video|deploy|design|state-machines|delegation|cli|security|data`), `Problem cluster`, `Root cause`, `Rationale`, `Predicted vs observed`, and `Provenance`.

## SIM-001 — SMTC COM callback stack relocation in Windows CI (2026-11-25)

Area: state-machines
Problem cluster: `TestSessionSkipsAbsentThumbnail` failed on Windows CI with `wrt: QueryInterface returned null for 00000036-0000-0000-c000-000000000046` while returning `HRESULT` zero from the synthetic `op.vt[0]` callback.
Root cause: New `go test` goroutines start with a 2 KB stack, and passing a stack variable's address as `uintptr` into `syscall.NewCallback` allows `runtime.morestack` inside the callback to relocate the caller's stack while the raw `uintptr` still points to the old stack frame.
Rationale: Pre-expanding the test goroutine stack (`growFixtureStack`) and running a dummy `syscall.SyscallN` call against the vtable callback before calling `Manager.session` or `Manager.thumbnail` ensures stack growth happens before stack-backed `uintptr` out-parameters are taken, matching `TestCapturedThumbnailReusesFirstResult`.
Predicted vs observed: Predicted that omitting the `warm` `syscall.SyscallN` preamble from `TestCapturedThumbnailReusesFirstResult` was harmless for sibling tests; observed `TestSessionSkipsAbsentThumbnail` failing on Windows Actions run `45611725998` while Linux shadow tests stubbed `internal/smtc` and missed the failure locally.
Provenance: `internal/smtc/thumbnail_test.go`, GitHub Actions run `45611725998` (`Test native Windows packages`).

## SIM-002 — Nested `t.Run` inside `testing/synctest.Test` panics on Go 1.27 (2026-11-26)

Area: state-machines
Problem cluster: `TestPollRetryAfter` panicked during `scripts/check-state-linux-shadow.sh` with `panic: testing: t.Run called inside synctest bubble`.
Root cause: Go's `testing/synctest` forbids spawning subtests (`t.Run`) from inside an active `synctest.Test` bubble; each subtest must open its own `synctest.Test` bubble inside `t.Run`.
Rationale: Inverting the nesting to `for ... { t.Run(name, func(t *testing.T) { synctest.Test(t, ...) }) }` isolates virtual clocks per subtest and satisfies Go 1.27's `synctest` runtime check.
Predicted vs observed: Predicted a single outer `synctest.Test` bubble could host table subtests; observed immediate runtime panic in `internal/spotifyapi/poll_test.go` until each subtest created its own bubble.
Provenance: `internal/spotifyapi/poll_test.go`, `scripts/check-state-linux-shadow.sh` on branch `feat/polish-update-hidden-qol`.

## SIM-003 — YouTube cross-track retention leak, SMTC OnceValues error caching, and EnumWindows lparam GC safety (2026-12-03)

Area: state-machines
Problem cluster: Browser YouTube playback leaked the previous video's ID/thumbnail onto subsequent tracks, transient WinRT COM initialization errors permanently poisoned SMTC thumbnail lookups, and `localplayer` passed a Go pointer as `lparam` to `EnumWindows`.
Root cause: `presence.Engine.resolveArtAsync` retained `e.browserPrior` without verifying `previousID == browserIdentity(t)`, `smtc.go` used `sync.OnceValues` which caches transient errors forever, and `localplayer` converted a Go slice pointer to `uintptr` across a Win32 callback boundary.
Rationale: Guarding `browserPrior` with `previousID == browserIdentity(t)`, replacing `sync.OnceValues` with success-only `factoryCache`, and storing `EnumWindows` results in a mutex-guarded package slice eliminates all three failure modes.
Predicted vs observed: Predicted `sync.OnceValues` and `lparam` pointer passing were safe; observed permanent thumbnail failure after a single transient COM error and cross-track thumbnail leaks in `Engine`.
Provenance: `internal/presence/engine.go`, `internal/smtc/smtc.go`, `internal/localplayer/localplayer_windows.go`, `feat/yozora-release-dev`.

## SIM-004 — Windows CI test hang in `discordipc` and failures in `browserwin` and `tray` (2026-12-04)

Area: state-machines
Problem cluster: Native Windows CI (`verify` run `47274116614`) timed out after 600s in `internal/discordipc` (`TestIPCTimeoutDeadlinesAndNamedPipe`), failed in `internal/browserwin` (`TestBrowserMatchingAndParsing`), and failed in `internal/tray` (`TestTrayPumpMenuLabelsCommandsAndDevToggle`); PowerShell then continued into `go test -tags yozoradev ./...` after the first `go test` failed.
Root cause: Consolidating tests merged `blockingTransport` and `deadlineTransport` into one `testTransport` whose `SetWriteDeadline` returned `nil`, causing `runTimed` to call blocking `Write` synchronously without a timer goroutine; `browserwin.StripBrowserDecoration` ran `profileSuffix` unconditionally across all titles instead of only Microsoft Edge suffixes, stripping `" - Audio playing"` / `" - Playing audio"` tab markers and `" - trailer"` on Chrome titles; `ParseYouTubeWatchID` returned the non-empty invalid `youtu.be` path segment alongside `false`; `tray_test.go` dropped `Sources` when overwriting `c.state`; and PowerShell workflow steps lacked `$PSNativeCommandUseErrorActionPreference = $true`.
Rationale: Returning an unsupported error from `testTransport.SetWriteDeadline` when `blocking` is true exercises the goroutine timer fallback cleanly, gating `profileSuffix` on `strings.HasPrefix(sfx, " - Microsoft Edge")` preserves Chrome titles and tab audio suffixes, returning `"", false` for invalid `youtu.be` IDs satisfies the parser contract, keeping `Sources` on `c.state` restores the toggle test precondition, and enabling `$PSNativeCommandUseErrorActionPreference = $true` makes Windows workflow steps stop on the first failing Go command.
Predicted vs observed: Predicted that `GOOS=windows go test -c` compilation plus Linux shadow tests covered the consolidated Windows-only test files; observed three runtime failures and a 600s deadlock on the Windows Actions runner where `//go:build windows` tests actually execute.
Provenance: `internal/discordipc/ipc_test.go`, `internal/browserwin/match.go`, `internal/tray/tray_test.go`, `.github/workflows/verify.yml`, `.github/workflows/release.yml`, GitHub Actions run `47274116614`.

## SIM-005 — Yozora Dev engine port: Linux-only module hash and a frozen Dev snapshot while paused (2026-12-05)

Area: state-machines
Problem cluster: After porting the Yozora Agents detector into `internal/devagents/detect`, `GOOS=linux go vet -tags yozoradev ./internal/devagents/...` failed with `missing go.sum entry for module providing package github.com/google/uuid (imported by modernc.org/libc)`, while every Windows build and test passed. The state review also found that `presence.Engine.step` skipped `stepDev` while sharing was paused, so `/api/dev` and the panel kept the session as it was when the pause began.
Root cause: `modernc.org/libc` imports `github.com/google/uuid` only in its Linux and musl files, so a `go mod tidy` that cannot reach the module proxy leaves go.sum complete for Windows and short for the `linux-logic` shadow job. The pause guard sat in front of the call, and `stepDev`'s own paused branch could never run.
Rationale: Run `go mod tidy` with the module proxy reachable after adding a cgo-free driver, then confirm with `GOOS=linux go vet -tags yozoradev`. `stepDev` now records the snapshot first and returns false while paused, leaving clearing to `stepPause`.
Predicted vs observed: Predicted that a green Windows `go test -tags yozoradev ./...` covered the Linux shadow; observed a Linux-only module gap. Predicted that `stepDev`'s paused branch handled pausing; observed that it was unreachable, and `TestDevPauseClearsAndKeepsTheSnapshotCurrent` fails when the guard is put back.
Provenance: `go.mod`, `go.sum`, `internal/presence/engine.go`, `internal/presence/dev_yozoradev.go`, `internal/presence/dev_test.go`, branch `feat/yozora-dev-engine`.
