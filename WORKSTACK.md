# WORKSTACK (yozora Setlist, ADR-0073)

Active open threads and latest handoff.

## Open Threads
- (none open)

## Latest Handoff
From→To: claude.impl → mariyaholic
Done: Replaced the Yozora Dev detector with the Yozora Agents engine (`internal/devagents/detect`: Claude Code, Codex, Command Code, Cline, WorkBuddy, Gemini CLI, Antigravity, opencode, MiMo Code, Hermes, Freebuff; per-tool doing states, model and effort, logos, session timers), rebuilt `devagents.Service` on it with the same `/api/dev` config, reviewed the Dev state machines and fixed three (card flip between two working agents, stale process start after re-enabling detection, Dev snapshot frozen while paused) plus a missing start time in the publish key, and applied the same keep-the-shown-card rule to music arbitration (`player.ArbitrateKeeping`) so two equal sessions no longer swap the card when Windows reorders its session list; added the Dev `priority` setting (`media`, `agent`, `working`) with a panel select, so an agent card can take the slot from music or video; inventory in `docs/INTERACTION-STATES.md`, `SIM-005` in `LEARNINGS.md`.
Next: Review the PR from `feat/yozora-dev-engine`, run a Yozora Dev build on Windows against live sessions, and decide whether the LOC ceiling moves: Go prod is now `12,206` (detect adds `1,854`) and the recorded total is `17,140` against `14,694`.
Files: `internal/devagents/` (`service.go`, `logo.go`, `detect/`), `internal/player/{player.go,player_test.go}`, `internal/presence/dev_other.go`, `internal/devagents/devagents_test.go`, `internal/presence/{engine.go,dev_hooks.go,dev_yozoradev.go,dev_test.go}`, `internal/cli/dev_yozoradev.go`, `internal/server/ui.html`, `scripts/check-ui.cjs`, `scripts/check-state-linux-shadow.sh`, `go.mod`, `go.sum`, `docs/INTERACTION-STATES.md`, `LEARNINGS.md`, `WORKSTACK.md`
Verify: `go test ./...` and `go test -tags yozoradev ./...` pass on Windows; regular build imports `0` devagents packages; both `go build ./cmd/yozora` variants build (`18,041,856` and `24,546,816` bytes); `GOOS=linux go vet -tags yozoradev ./internal/devagents/...` passes; gofmt clean on LF copies of changed files; `node --check` passes for `check-ui.cjs` and the panel script; `TestDevPauseClearsAndKeepsTheSnapshotCurrent` fails with the old pause guard restored, and `TestArbitrateKeepsTheShownTrackAmongEquals` fails with the tie rule switched off; the priority select was checked in a browser against the `check-ui.cjs` mock server (renders, saves, survives reload, Japanese labels).
Blockers: The panel synthetic suite (`scripts/check-ui.cjs`) was not run because Playwright is not installed here; the Linux shadow script was not run on Linux.
