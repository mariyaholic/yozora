# WORKSTACK (yozora Setlist, ADR-0073)

Active open threads and latest handoff.

## Open Threads
- (none open)

## Latest Handoff
From→To: gemini.tower → mariyaholic
Done: Added `cmd/yozora-dev/main.go` (`//go:build yozoradev`), persisted `devState.needsClear` across failed active-to-idle clears with retry regression test, added `devagents.Service.Edit` + `cfgGen` poll cache guard across server/tray writes, set `Status.Playing = true` for active Dev previews, added `loadDev()` `devSeq` staleness guard in `ui.html`, and compacted LOC to `14,677` (`<= 14,694`).
Next: Monitor GitHub Actions `verify` on `feat/yozora-release-dev` PR and merge into `main`.
Files: `cmd/yozora-dev/main.go`, `internal/browserwin/`, `internal/smtc/`, `internal/art/`, `internal/localplayer/`, `internal/devagents/`, `internal/presence/`, `internal/server/`, `internal/cli/`, `assets/`, `scripts/check-ui.cjs`, `.github/workflows/`, `WORKSTACK.md`, `LEARNINGS.md`
Verify: `gofmt -l` empty, `git diff --check` clean, LOC `10,431` Go prod + `3,481` Go test + `567` `ui.html` + `198` `check-ui.cjs` = `14,677 <= 14,694`, all 3 `GOOS=windows` builds + `devagents` isolation (`0` matches) + `go test -c` (default & `yozoradev`) + `go vet` (4 pre-existing `unsafe.Pointer` diagnostics only) + `bash scripts/check-state-linux-shadow.sh` + `node` JS syntax checks + Flash State-Machine Auditor (`APPROVED`) all passed; `SIM-003` logged in `LEARNINGS.md`, no new SIM incident.
Blockers: None locally (`scripts/check-ui.cjs` requires npm `playwright`; native Windows tests run on GitHub Actions `verify`).


