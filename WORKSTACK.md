# WORKSTACK (yozora Setlist, ADR-0073)

Active open threads and latest handoff.

## Open Threads
- (none open)

## Latest Handoff
From→To: gemini.tower → mariyaholic
Done: Fixed Windows CI failures from run `47274116614` (`browserwin.StripBrowserDecoration` Edge-only `profileSuffix`, `discordipc` blocking `testTransport.SetWriteDeadline` fallback, `tray_test.go` `Sources` map preservation), added `$PSNativeCommandUseErrorActionPreference = $true` to `.github/workflows/verify.yml` and `release.yml`, and logged `SIM-004` in `LEARNINGS.md`.
Next: Verify PR #28 passes both `windows` and `linux-logic` jobs on GitHub Actions, then merge into `main` and monitor the `release` workflow.
Files: `internal/browserwin/match.go`, `internal/discordipc/ipc_test.go`, `internal/tray/tray_test.go`, `.github/workflows/verify.yml`, `.github/workflows/release.yml`, `LEARNINGS.md`, `WORKSTACK.md`
Verify: `gofmt -l` empty, `git diff --check` clean, LOC `10,435` Go prod + `3,484` Go test + `567` `ui.html` + `198` `check-ui.cjs` = `14,684 <= 14,694`, all 3 `GOOS=windows` builds + `devagents` isolation (`0` matches) + `go test -c` (default & `yozoradev`) + `TestBrowserMatchingAndParsing` (`PASS`) + `bash scripts/check-state-linux-shadow.sh` + `node` JS syntax checks all passed; `SIM-004` logged in `LEARNINGS.md`.
Blockers: None.
