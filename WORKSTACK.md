# WORKSTACK (yozora Setlist, ADR-0073)

Active open threads and latest handoff.

## Open Threads
- (none open)

## Latest Handoff
From→To: gemini.impl → mariyaholic
Done: Fixed SMTC thumbnail COM initialization/locking/read errors, Chromium and Firefox window/omnibox detection, WebP caching and catalog fallback queries, Spotify episode artwork and `spotifyapi` cross-enrichment, engine late-thumbnail and transient UIA retries, and callback stack warmup in SMTC COM fixture tests (`SIM-001`).
Next: Review and merge PR #26 (`fix/thumbnail-resolution`) once GitHub Actions `verify` completes cleanly.
Files: `internal/smtc/`, `internal/browserwin/`, `internal/art/`, `internal/spotifyapi/`, `internal/presence/engine.go`, `internal/presence/thumbnail_resolution_test.go`, `WORKSTACK.md`, `LEARNINGS.md`
Verify: Pending re-run of Windows CI after fixing `TestSessionSkipsAbsentThumbnail`; local `gofmt -l`, `GOOS=windows` build/`go test -c`, `go vet` (only the 4 pre-existing `unsafe.Pointer` diagnostics), portable `browserwin` tests, and `bash scripts/check-state-linux-shadow.sh` passing.
Blockers: None locally (`check-ui.cjs` lacks `playwright` npm module; UI files unchanged).

