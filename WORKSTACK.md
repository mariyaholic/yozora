# WORKSTACK (yozora Setlist, ADR-0073)

Active open threads and latest handoff.

## Open Threads
- (none open)

## Latest Handoff
From→To: gemini.tower → mariyaholic
Done: Polished the updating system (download byte/percent progress, last-checked time, dev-build status, GitHub 403/429 rate-limit messages, attempt-guarded `POST /api/update/dismiss`), polished the show/hide track system (fixed unhide artwork skip + hide abort, `hidden_matches`, atomic `unhide_track` + batch `remove_rules`, preview Show on Discord button, manual rule add/filter/active highlight, tray menu-open snapshot Hide/Unhide), added zero-bloat QoL (`publish_reason`, Spotify HTTP 429 `Retry-After` backoff/UI cooldown, Recent quick-hide), and drafted `docs/HARNESS-YOZORA-ARCHITECTURE.md` for a separate layered harness-presence app.
Next: Review and merge the PR for `feat/polish-update-hidden-qol`, or open a separate repo for the harness-presence app based on `docs/HARNESS-YOZORA-ARCHITECTURE.md`.
Files: `internal/update/`, `internal/player/`, `internal/presence/`, `internal/spotifyapi/`, `internal/server/`, `internal/tray/`, `internal/cli/traymenu*.go`, `docs/HARNESS-YOZORA-ARCHITECTURE.md`, `WORKSTACK.md`, `LEARNINGS.md`
Verify: `gofmt -l`, `git diff --check`, `ui.html` JS syntax check, `GOOS=windows` app build and `go test -c` for all packages, `GOOS=windows go vet ./...` (only the 4 pre-existing `unsafe.Pointer` diagnostics), `bash scripts/check-state-linux-shadow.sh` (10x + 100x `-race`), and `gpt-6.2-astra` re-verification (`APPROVED`) all passed; `SIM-002` logged in `LEARNINGS.md`.
Blockers: None locally (`scripts/check-ui.cjs` requires npm `playwright`; native Windows tests run on GitHub Actions `verify`).


