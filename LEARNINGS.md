<!-- encore:sim -->
# Learnings (Encore SIM Memory, ADR-0071)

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


