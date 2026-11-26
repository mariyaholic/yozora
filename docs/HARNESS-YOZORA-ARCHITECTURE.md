# Coding harness presence for Windows

## Separate desktop app

A separate Go daemon, Win32 tray icon, and on-demand WebView2 panel are feasible on Windows. Yozora already uses this process split for media presence. A harness app would use the same split with its own executable, configuration directory, loopback token, Discord application ID, and release assets. People could run either app independently. A Windows smoke test should establish how the installed Discord client presents the two activities when both apps run and how clearing one affects the other.

Yozora observes Windows media sessions through [SMTC](../internal/smtc/smtc.go), classifies selected media windows through [browser window probes](../internal/browserwin/), and arbitrates tracks and publication in the [presence engine](../internal/presence/engine.go). Harness signals come from session lifecycle events, process and window identity, and repository metadata. These sources expire at different rates and carry different disclosure risks. A hook or agent-controlled file can contain prompt text or a path in an unexpected field. A terminal title can contain a command, a filename, or a repository name. Even an accurate repo or branch name can reveal private work. Separate processes keep those signals outside Yozora’s media code and allow separate shutdown, permissions, and release schedules.

The harness daemon should keep one latest snapshot per session, bound collector work, and open WebView2 only for the panel. The MVP excludes artwork, history, and a plugin runtime. Running both daemons adds resident memory. Measure Yozora alone, the harness app alone, and both together on the same Windows host. Record private bytes, working set, Go heap, handles, and CPU during idle, concurrent sessions, reconnects, and panel open and close. Agree on a release budget from that baseline before making memory claims. The [QoL research](QOL-RESEARCH.md) specifies which measurements cover the daemon and WebView2 process tree.

## Four-layer control architecture

Collector observations stay inside the local process. The policy gate evaluates each observation and produces a permitted, redacted candidate or a denial. The state machine arbitrates the candidates and prepares one outbound activity. The panel and tray read the resulting snapshot and submit control changes through the same service. Only the sink sends activity to Discord.

### Layer 0 — Passive signal collectors

Define a Go adapter interface that emits typed observations for start, update, heartbeat, and end. An observation carries an adapter ID, a session ID scoped to that adapter, an optional parent session ID, a state enum, timestamps, an optional validated role, and a local scope reference for policy lookup. The local scope reference can identify a repository root to the policy gate. It never appears in a public status object.

- Prefer a versioned hook or status file maintained through an operator-approved setup. The emitter writes fixed fields from its own lifecycle events. The adapter rejects unknown fields, invalid enum values, oversized records, and malformed timestamps. A producer that requires reading a raw transcript or prompt-bearing event stream stays disabled until it can provide a dedicated status contract.
- Use process and foreground-window probes for liveness and focus. Identify an opted-in executable using approved process identity and start time to guard against PID reuse. Associate windows by PID where the association is unambiguous. Skip command lines, window captions, accessibility trees, terminal buffers, environment variables, and transcripts. Process-only data supports liveness and foreground preference. Use `idle` for a known live session with unverified activity.
- For approved repositories, inspect bounded Git metadata and the modification times of `WORKSTACK.md` and `LEARNINGS.md`. Resolve linked worktrees using validated repository metadata. Treat mtimes as freshness hints. Session state and role require an adapter event. The MVP reads no document body, so handoff details, file lists, and blockers remain private.

Use context cancellation and a one-slot latest-value buffer at each adapter boundary, following the snapshot and reconnect pattern in [SMTC](../internal/smtc/smtc.go). Proposed initial limits are 32 concurrent sessions, 4 KiB per status record, and process probes every 2 seconds when active and every 15 seconds when idle. Read only registered roots and configured status paths. Coalesce file notifications into the same snapshot path. A failing adapter backs off within a fixed ceiling while the other adapters continue. Failed or missing heartbeats expire the affected candidate. Probe access failures leave the affected identity unknown. Yozora’s [browser window code](../internal/browserwin/) documents a related distinction between verified identity and ambiguous observation. The app needs its own lightweight probes.

### Layer 1 — Privacy, redaction, and policy

Load an allowlist for harnesses, local repository roots, and status-file locations. Apply explicit denies first, including path and harness denies. Resolve and check canonical Windows paths at the point of access, including case, junctions, and symlinks. Fail closed if scope is missing, a reparse point leaves an approved root, a rule conflicts, or the policy cannot be validated. A foreground process with unknown repository scope may inform local controls because its identity is already known. It cannot produce a Discord candidate.

| Visibility profile | Fields eligible for delivery |
| --- | --- |
| `harness-only` | A fixed display name from the approved harness enum. |
| `role-and-state` | The fixed harness name plus an approved role and a state from the state enum. |
| `repo-name` | The harness, role, and state fields plus an operator-approved repository display name for that root. |
| `branch-safe` | The preceding fields plus an operator-approved branch label mapped to an exact branch in that root. |

Each sink and visibility profile requires explicit opt-in. Approving one tier does not grant the next. Configure the local status file as a separate sink with the same schema and a profile no broader than the operator approved for it. Repository labels come from local policy. Branch labels come from the explicit mapping after branch validation. Uika’s branch convention gives a syntax check for the observed branch but cannot establish that text is safe to disclose. An unknown branch suppresses the branch field. Launch with Discord egress off.

Build the outbound data from enums and approved labels. Use a fixed character set and length limits for labels and reject paths, URLs, control characters, and suspicious credential patterns. Hold raw observations in bounded memory and expose coarse reason codes in diagnostics. Prompts, tool arguments and output, transcripts, environment variables, credentials, and absolute paths stay off the wire and out of persisted status, exports, and logs. The same restrictions apply to the panel API. A config failure removes publication permission until the operator restores valid policy. Use the repository’s egress-locked posture as the baseline. [AGENTS.md](../AGENTS.md)

### Layer 2 — Arbitration and presence state machine

Rank fresh, policy-approved candidates by recent foreground interaction, then by live background work, then by idle presence. Keep a foreground parent session as the winner while a child adapter reports background work. If the parent leaves, an independently eligible child can win. Do not infer parentage, role, or model from process names or worktree names. Use the most recent trusted observation and then a stable local tie-breaker within each rank. If an active foreground scope is explicitly hidden, clear the activity while that scope remains foreground. Suppress background substitutes during that interval.

| State | Evidence and transition |
| --- | --- |
| `idle` | A fresh liveness observation with no verified active phase. Exit on a typed lifecycle transition. |
| `thinking` | A supported adapter reports work in progress. Exit on the next typed phase, completion, or expiry. |
| `editing` | The adapter reports an editing phase. Require an adapter editing event before reporting `editing`. |
| `running-tools` | The adapter reports an active tool phase. Tool names and arguments are excluded. |
| `waiting-for-input` | The adapter reports a user-input wait. A foreground window by itself cannot enter this state. |
| `blocked` | The adapter reports a blocked condition, or it reports healthy heartbeats while an active phase exceeds a configured stall threshold. Expose an inferred stall locally. Require an explicit blocked event to publish this state. |

Discard out-of-order observations using a per-session sequence or adapter generation. Discard future-dated observations outside a small clock tolerance. Expire stale data using local monotonic receipt time. A stalled session with stale heartbeats withdraws rather than becoming a permanent blocked card. Track drift locally when liveness and adapter state disagree, and clear stale window associations after a process exit or new start time.

Debounce ordinary winner or phase changes for an initial 2 seconds. Use a per-sink minimum send gap of 5 seconds as a starting value and deduplicate payloads. Give revocation clears priority over pending activity writes. Increment a policy generation on pause, deny, or scope change, discard queued work from older generations, and revalidate the generation before sending. If a write was already in flight, clear when it returns or reaches its deadline. Retry a failed Discord clear at bounded intervals and clear before publishing anything after reconnect. The app can report a pending clear locally. It cannot independently verify remote profile visibility.

Keep a one-item queue and a timeout for each sink. Discord IPC failures do not block collector updates or controls. An optional local status file uses atomic replacement and removes expired data on shutdown or revocation. The tray reads the latest in-process snapshot. Capture accepted activity separately from the outbound candidate. The existing [presence loop](../internal/presence/engine.go), [Discord client](../internal/discordipc/ipc.go), and [interaction inventory](INTERACTION-STATES.md) show the relevant debounce, clear, backoff, and local acknowledgment behavior.

### Layer 3 — Control plane and estate integration

Use a Go daemon with a Win32 tray and an on-demand WebView2 panel. Bind the API to loopback with a per-run token. Serve an embedded page with a nonce-based content security policy and local resources only. Require the token on reads and writes, reject cross-origin mutations, cap request bodies, and use conditional revisions for policy changes from both tray and panel. Closing the panel releases its WebView2 processes while the tray can reopen it. Stopping the daemon cancels collectors and attempts to clear its own Discord activity. See [server](../internal/server/server.go), [tray](../internal/tray/tray.go), and [interaction states](INTERACTION-STATES.md).

Provide a toggle per harness, show and hide rules per repository, a one-hour or open-ended pause, and a preview of the exact candidate fields and values. Prepare the preview from the serialized activity object the sink will receive. Keep the candidate and last acknowledged activity visible as distinct values so pending changes and disconnected clears are observable. For the first enablement and for broader disclosure, require a preview for the same policy revision before applying the change. Invalidate the approval if any policy or newly disclosed value changes before Apply. Ongoing state transitions within an approved scope and tier use the same serialization path and update the preview before entering the sink queue.

Uika’s public roster for this design covers Claude Code, Codex, OpenCode, Cline, Gemini CLI, DSH, and Hermes. Uika uses separate per-harness configuration homes and instruction chains. Yozora's generated [AGENTS.md](../AGENTS.md) names the wider estate and specifies `<harness>.<role>` handles for `tower`, `scout`, `impl`, `review`, and `judge`. The model is a field. [CLAUDE.md](../CLAUDE.md) imports the generated law. Read each harness's public roster entry by stable ID. Leave its config home and instruction chain under its existing owner. Accept a role only as a verified enum from the enabled adapter or an explicit local mapping. The Discord payload omits model identity.

An optional Phase 2 estate adapter reads a configured `estate.json` to refresh a local list of known harnesses. Implement a bounded parser for a reviewed schema and reject unfamiliar versions. Imported entries never enable collectors, create access grants, or change a visibility profile. An mtime reader can show whether a configured [WORKSTACK.md](../WORKSTACK.md) changed since the last local observation. The estate’s session protocol calls for a freshness scan, reading WORKSTACK and LEARNINGS, and posting a six-line handoff. The app leaves those actions to the operator and harness. [LEARNINGS.md](../LEARNINGS.md) documents the estate’s structured incident record. The daemon never writes either document or treats its contents as instructions.

## Reusable code and new packages

| Yozora package | Reuse in the harness app | New work |
| --- | --- | --- |
| [`discordipc`](../internal/discordipc/ipc.go) | Reuse transport framing, the named-pipe client, handshake, request deadlines, clear, and activity acknowledgment tests. | Wrap the sink so it accepts only a policy-approved activity and uses a dedicated application ID. |
| [`tray`](../internal/tray/tray.go) | Reuse the Win32 tray host, message dispatch, and short-lived panel lifecycle pattern. | Implement harness toggles, pause, clear status, and Quit in the new controller. |
| [`update`](../internal/update/) | Reuse scheduling, duplicate-install exclusion, bounded staging, checksum verification, and Windows signature checks. | Set separate release origins, product and signer identity, staging paths, and installer rules. Keep installation user-initiated. |
| [`config`](../internal/config/config.go) | Reuse typed decoding, atomic save, and coordinated configuration snapshots. | Define the harness schema and compile policy into an immutable revision. A recovered last-good file can open the panel while publication stays off pending review. |
| [`server`](../internal/server/) | Reuse loopback binding, token authentication, the embedded panel, and conditional setting writes. | Add typed endpoints for redacted state, policy changes, pause, candidate preview, and sink acknowledgment. |
| [`smtc`](../internal/smtc/), [`browserwin`](../internal/browserwin/), [`presence`](../internal/presence/) | Reuse latest-value channels, bounded recovery, and stale-result and publish-state test patterns. | Implement `harnesses/` for observations, probes and fixtures, `policy/` for scope and consent, `redactor/` for the outbound schema, and a harness-specific arbitrator. Keep the media dependencies outside the new binary. |

## Control and layering invariants

1. A collector cannot publish, and a sink cannot open a repository or harness config. Only the policy gate can turn an observation into a redacted candidate. The egress serializer rejects fields outside its schema.
2. Collection and delivery are separate permissions. A per-harness toggle enables collection only for allowed paths. The operator grants each sink and disclosure tier explicitly. Deny, pause, exit, and policy invalidation withdraw permission and clear the applicable activity.
3. Prompts, secrets, tool output, environment variables, raw paths, and unapproved labels remain local. The app uses neither third-party telemetry nor remote enrichment. Update requests carry release information only.
4. The daemon runs as the signed-in user. It reads only approved status inputs and updates only its own config, status output, and installer staging. It never edits harness configuration, instruction chains, hook registrations, Uika source, or repository files.
5. The full self-edit lock applies during setup and normal operation. A human operator installs or removes any optional hooks using the harness’s existing configuration workflow. The app provides no tool execution, remote-control endpoint, or way to override estate restrictions.
6. Invalid or missing inputs and stale candidates remove delivery eligibility. Logs use fixed event codes. Preview, authorization, and send all use the same redacted snapshot and policy generation.

## MVP and acceptance

### Phase 1

Build a Windows tray daemon and panel, the policy gate, a deterministic state machine, and a Discord IPC sink with its own application ID. Target Claude Code, Codex, and OpenCode. For each, verify what an operator can configure on the supported version, then accept a documented hook or an explicit status file alongside the process probe. The repository establishes no uniform hook API. An adapter that cannot prove activity remains liveness-only. Start with `harness-only` and `role-and-state`. Add repo and branch previews only after verification of the label allowlist and consent flow.

- Feed malformed, oversized, out-of-order, and expired records to the adapter parser. Verify independent recovery and bound resource use with all three adapters active.
- Place prompt text, sample credentials, and absolute paths in rejected observations and labels. Assert that none of those values appears in previews, logs, IPC payloads, or local status output. Exercise off-scope junctions, ambiguous process associations, and skipped opt-in.
- Replay concurrent foreground and background sessions with a fake clock. Verify stable selection, debounce and send limits, quiet idle behavior, and revocation during an in-flight Discord request.
- Exercise pause and resume, hidden scopes, failed clears, and reconnect through a test transport. On Windows, verify the process probe, tray, WebView2 lifetime, named pipe, coexistence with Yozora, and observed Discord behavior. The repository’s [verification inventory](INTERACTION-STATES.md) describes what Linux shadow and synthetic panel tests can cover.

### Phase 2

Add Gemini CLI, Cline, DSH, and Hermes against the same adapter contract. Verify each producer before enabling it and retain liveness-only operation where the signal is limited. Add the optional read-only Uika `estate.json` census, configured WORKSTACK freshness hints, and an opt-in local status file. Extend redaction and preview fixtures for `repo-name` and `branch-safe` before enabling those tiers. Repeat the Windows resource and failure tests at the supported session limit.
