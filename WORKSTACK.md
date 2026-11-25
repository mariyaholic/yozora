# WORKSTACK (yozora Setlist, ADR-0073)

Active open threads and latest handoff.

## Open Threads
- (none open)

## Latest Handoff
From→To: gemini.impl → mariyaholic
Done: Fixed SMTC thumbnail COM initialization/locking/read errors, Chromium and Firefox window/omnibox detection, WebP caching and catalog fallback queries, Spotify episode artwork and `spotifyapi` cross-enrichment, and engine late-thumbnail and transient UIA retries, with regression tests added across affected packages.
Next: Review and merge PR on `fix/thumbnail-resolution` after Windows CI checks complete.
Files: `internal/smtc/`, `internal/browserwin/`, `internal/art/`, `internal/spotifyapi/`, `internal/presence/engine.go`, `internal/presence/thumbnail_resolution_test.go`, `WORKSTACK.md`
Verify: `gofmt -l` clean; `GOOS=windows` app build and `go test -c` passed for all packages; `go vet` showed only the 4 pre-existing `unsafe.Pointer` diagnostics; `bash scripts/check-state-linux-shadow.sh` and portable `browserwin` tests passed; `node scripts/check-ui.cjs` stopped on missing `playwright` module; no new SIM incident.
Blockers: None locally (live WinRT SMTC/UIA behavior awaits the GitHub Actions Windows runner).

