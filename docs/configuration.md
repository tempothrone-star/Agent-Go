# Configuration reference

Config file: `$AGENTGO_HOME/config.json` (default `~/.agentgo/config.json`).
Missing file ⇒ built-in defaults. Partial files merge over defaults.

```jsonc
{
  "provider": "openai",            // default endpoint key
  "model": "gpt-4o-mini",          // default model ("provider:model" or bare)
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
    "budget_tokens": 8192,         // ≥ 512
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
  "monitor": { "enabled": true, "active_interval_ms": 500, "idle_interval_ms": 5000 },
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
agentgo memory      list|forget <id>|export
agentgo sessions    list
agentgo credentials set|get|delete <ref>
agentgo doctor                                 environment sanity checks
agentgo version
```

Credential resolution order per endpoint: `api_key_env` → `api_key_ref`
(OS keyring, file fallback) → literal `api_key` (discouraged).
