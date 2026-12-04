# WORKSTACK (yozora Setlist, ADR-0073)

Active open threads and latest handoff.

## Open Threads
- (none open)

## Latest Handoff
From→To: gemini.tower → mariyaholic
Done: Debloated Yozora by 50% (`29,388` → `<=14,694` lines); fixed YouTube-in-browser misdetection and thumbnail caching/oEmbed fallback; added `internal/localplayer` for non-SMTC local media players; added `//go:build yozoradev` harness detection (`internal/devagents`, `/api/dev`, `Yozora-Dev.exe`) isolated from regular `Yozora.exe`; polished all 11 themes and added the mascot-guided tutorial (`/assets/yozora.png`).
Next: Review and merge `feat/yozora-release-dev` PR on GitHub, then tag a release if ready.
Files: `internal/browserwin/`, `internal/smtc/`, `internal/art/`, `internal/localplayer/`, `internal/devagents/`, `internal/presence/`, `internal/server/`, `internal/cli/`, `assets/`, `scripts/check-ui.cjs`, `.github/workflows/`, `WORKSTACK.md`, `LEARNINGS.md`
Verify: `gofmt -l`, `git diff --check`, `GOOS=windows` builds (regular + `-tags yozoradev`), zero `devagents` in regular build, `go test -c` for all packages, `go vet ./...` (4 pre-existing `unsafe.Pointer` diagnostics only), `bash scripts/check-state-linux-shadow.sh` (10x + 100x `-race`), and `node --check` on `ui.html` + `scripts/check-ui.cjs` all passed; `SIM-003` logged in `LEARNINGS.md`.
Blockers: None locally (`scripts/check-ui.cjs` requires npm `playwright`; native Windows tests run on GitHub Actions `verify`).


