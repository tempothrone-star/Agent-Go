# Configuration reference

Config file: `$AGENTGO_HOME/config.json` (default `~/.agentgo/config.json`).
Missing file ⇒ built-in defaults. Partial files merge over defaults.

```jsonc
{
  "provider": "openai",            // default endpoint key
  "model": "gpt-4o-mini",          // default model ID for the selected endpoint
  "providers": {
    "openai":    { "kind": "openai", "base_url": "https://api.openai.com/v1",
                   "api_key_env": "OPENAI_API_KEY" },
    "anthropic": { "kind": "anthropic", "base_url": "https://api.anthropic.com" },
    "gemini":    { "kind": "gemini", "base_url": "https://generativelanguage.googleapis.com" },
    "openrouter":{ "kind": "openai", "base_url": "https://openrouter.ai/api/v1" },
    "ollama":    { "kind": "openai", "base_url": "http://127.0.0.1:11434/v1" },
    "lmstudio":  { "kind": "openai", "base_url": "http://127.0.0.1:1234/v1" }
    // any number of custom entries; kind selects the wire format:
    // "openai" covers every OpenAI-compatible server
  },

  "security": {
    "approval_mode": "prompt",     // prompt | deny | allow  (validated)
    "deny":  ["exec"],             // exact kinds: exec, fs.read, fs.write,
                                   // net.fetch, module.invoke:<id>, memory.write, …
    "auto_allow": ["module.invoke:math"], // pre-approved without prompting
    "audit_enabled": true
  },

  "context": {
    "budget_tokens": 8192,         // 512..262144
    "summary_trigger_ratio": 0.75,
    "enable_prompt_caching": true,
    "recall_limit": 8
  },

  "limits": {
    "max_turn_seconds": 120,
    "max_iterations": 10,          // 1..100
    "max_retries": 3,
    "api_tokens_per_minute": 60000,
    "max_module_ms": 5000,
    "max_output_tokens": 4096
  },

  "memory": { "enabled": true, "semantic_enabled": false,
              "working_cache_bytes": 1048576, "retention_days": 90 },
  "monitor": { "active_interval_ms": 500, "idle_interval_ms": 5000 },
  "modules_dir": "",              // default $AGENTGO_HOME/modules
  "theme": "dark"
}
```

## Environment

| Variable | Effect |
|---|---|
| `AGENTGO_HOME` | data directory (config, SQLite, modules, credentials) |
| `AGENTGO_WASM_DIR` | extra wasm module scan dir (development) |
| `OPENAI_API_KEY`, `ANTHROPIC_API_KEY`, … (whatever `api_key_env` names) | provider keys |
| `NO_COLOR` | disable TUI colors |

## CLI

```
agentgo chat        [-home -approval -model -provider]   interactive TUI
agentgo headless    [-p/--prompt -session -json …]       one-shot or stdin loop
agentgo gui                                        desktop GUI (desktopgui tag)
agentgo modules     list|enable <id>|disable <id>
agentgo memory      list|search <text>|add <text>|forget <id>|import <file>|export
agentgo sessions    list
agentgo credentials set <ref>                        reads the secret from stdin
agentgo doctor                                 environment sanity checks
agentgo version
```

Prefer `api_key_env` or `api_key_ref` (OS keyring, protected-file fallback).
A populated literal `api_key` takes priority, followed by the environment
and then the credential reference.

Use `agentgo headless -json` for NDJSON event output. When reading a batch
from stdin, Agent-Go continues after a failed turn and reports a nonzero
exit status at the end if any turn failed.

`summary_trigger_ratio=0` disables auxiliary summaries. `recall_limit=0`
disables automatic memory recall, and `retention_days=0` keeps episodes.
Retention soft-deletes old episodes at startup. Import accepts a bounded
export-shaped JSON array and indexes the new entries with untrusted provenance.
Automatic recall searches user-authored entries by keywords. The
`memory search` command still supports phrase lookup for inspection.

The engine accepts four simultaneous turns across distinct sessions.
`api_tokens_per_minute` reserves estimated prompt and maximum output tokens
for each provider attempt, including retries. Its burst capacity is half
the configured per-minute rate, with a minimum of 100 tokens when enabled.
Requests larger than the burst fail immediately. Rate zero disables the bucket.
Go's `GOGC` and `GOMEMLIMIT` environment variables tune garbage collection.

Set `requests_per_minute` on an endpoint to pace every request attempt,
including retries. For example, `40` allows one request approximately
every 1.5 seconds after the first. The limit is per endpoint in the running
Agent-Go process. Account-wide quotas can also include requests from other
processes and applications.

See [config.example.json](config.example.json) for a starter Ollama configuration.
