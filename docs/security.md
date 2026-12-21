# Security

Security is a core requirement, not a layer: least privilege by default,
prompt-injection-resistant enforcement in **application code**, audit
logging, emergency stop.

## Threat model (summary)

| Threat | Mitigation |
|---|---|
| Prompt injection steering the model toward dangerous actions | Model output never grants permissions. `Gate.Check` evaluates a **config-authored** policy first; model intent only ever *requests*. |
| Malicious/overreaching tool call | Deny list beats everything; auto-allow list is explicit; otherwise prompt (interactive) or deny (headless default). |
| Runaway module (memory/time/output) | WASI sandbox: no fs/net/exec caps granted, wazero memory-limit pages per manifest, context wall-clock deadline, capped stdout/stderr. |
| Tampered module artifact | SHA-256 pinned per enabled version and checked against the exact bytes submitted for first compilation. |
| Secret leakage | Credentials via env or OS keyring (file fallback 0600); audit rows never contain secrets; provider keys resolved on first use; redirects blocked. |
| Log forging / injection into audit | Audit rows are structured (actor, action, subject, decision, detail) — never free-form HTML/JSON concatenation. |
| Denial of service | Token bucket before every provider attempt; bounded event queues (drop+count); bounded history ring; admission control and per-turn iteration, bytes and time limits. |
| Supply chain | Stdlib-first; every third-party dependency is listed with its purpose in docs/dependencies.md; pinned versions + go.sum. |

## Permission model

Policy precedence (strict): **deny > auto-allow > approval mode**
(`prompt` | `deny` `allow`). Patterns are exact `kind` matches with an
optional `:target` suffix (`module.invoke:math`).

Action kinds: `exec`, `fs.read`, `fs.write`, `net.fetch`,
`module.invoke`, `memory.write`, …

- **prompt**: `Gate` asks the attached approver (TUI/GUI modal). No
  approver ⇒ DenyAll (headless).
- **deny / allow**: policy decides without asking (still audited).
- Permission decisions write structured audit rows when auditing is enabled. A failed permission-audit write prevents execution.

The enforcement choke point is `modules.Registry.Execute` — no module
function (native or wasm) runs except through it; the engine's tool loop
adds the gate check before that.

## Prompt-injection resistance

- System prompt states that tool calls are proposals requiring approval.
- Approval inputs to the model are **tool results** (structured, bounded),
  not free-form attacker text with privileges.
- Memory writes provenance: agent-written memories are stored as
  `agent` provenance, never `owner`; recall is provenance-filtered
  before entering prompts.
- Automatic recall injects owner-authored memory. Imports have untrusted
  provenance. Generated summaries are supplied as transcript context.
- Native utilities are trusted code linked into the binary. Third-party
  utilities use WASI. Digests identify content and provide integrity
  checking. The operator still chooses the trusted source for each manifest.
- The SQLite file and its journal hold local conversation and memory content.
  Credential storage covers provider secrets. Configure cloud providers only
  when their receiving the selected conversation context is acceptable.

## Emergency stop

- `SIGINT`/`SIGTERM` → per-turn context cancel: in-flight HTTP streams
  abort, wasm invocations are context-killed (wazero `CloseOnContextDone`),
  the turn is marked cancelled. The last interrupted response stays visible to the current client. Completed response segments and user input remain in storage.
- `agentgo` TUI/GUI: the terminal interrupt key and desktop Stop button cancel active work.
- Monitor keeps sampling so a stuck turn is observable (RSS/CPU gauges).

## Audit

Table `audit(id, ts, actor, action, subject, decision, detail)` —
permission checks, module executions, memory changes, session deletions.
`security.audit_enabled=false` disables writes (not recommended).

## Reporting

Please open a GitHub issue for security bugs (no public exploit details
in the first report). Fixes land with regression tests.
