# amnesiai Backup Scope Policy

**Status:** Authoritative  
**Audience:** Contributors, security auditors, users evaluating trust  
**Note:** This document is provided for transparency — it is not a legal instrument. It documents the rationale for scope decisions. It has not been reviewed by legal counsel and does not constitute legal advice.

---

## 1. Purpose

This document defines exactly what amnesiai reads, writes, and ignores — and why. It is the authoritative reference for any scope decision. When the code and this document conflict, treat the conflict as a bug and open an issue.

---

## 2. Governing Principles

These rules apply to all four providers and to any future provider. A scope change that violates a principle requires an explicit principle revision, not just a path addition.

| # | Principle |
|---|-----------|
| P1 | **Instruction data IN, everything else OUT.** Back up what the user authored: system prompts, custom instructions, hooks, agent definitions, key bindings. Never back up runtime state, conversation history, credentials, or machine-local overrides. |
| P2 | **Allowlist over blocklist.** Prefer explicit allowlists (`allowedTopLevel`) to blocklists. Unknown future files from a provider are excluded by default, not included. |
| P3 | **Credentials are never touched.** No file whose name matches a credential pattern is read, backed up, or restored, even if it appears inside an otherwise in-scope directory. Guards exist at both Discover() and Restore(). |
| P4 | **Instruction files are never parsed for operational instructions.** CLAUDE.md, GEMINI.md, copilot-instructions.md, and instructions.md are treated as opaque byte blobs. amnesiai does not execute, interpret, or act on their contents. |
| P5 | **Fail closed on scan errors.** If the gitleaks scan cannot complete, the backup is aborted. No partial backups with unknown secret exposure. |
| P6 | **Controlled symlink handling.** Symlinks-to-files are followed so dotfile-manager setups work correctly. Symlinks-to-directories are always skipped to avoid traversal loops. On restore, if the destination is a symlink the write goes through to the symlink target — the link itself is never replaced with a regular file. |
| P7 | **Path traversal is rejected at restore.** Every provider validates that the resolved destination path is a descendant of the provider's base directory before writing. |
| P8 | **metadata.json leaks nothing sensitive.** The unencrypted sidecar contains: tool categories changed, per-provider file counts (`_filecount_*`), timestamp, encryption flag, and (when secrets are found) per-finding rule ID, sanitized relative path (`<project>/...` for per-project files so local directory names never leak), and SHA-256 of the raw secret bytes. It never contains raw secret values, file content, or local absolute paths. |
| P9 | **Hooks changes require explicit separate confirmation on restore.** Hooks can execute arbitrary code. A line diff is shown and a second confirmation (or `--allow-hooks` in non-TTY automation) is required before any modified hook-bearing file is written to live destinations. |
| P10 | **Scope changes require a compliance review.** Adding a path, loosening an exclusion, or weakening a credential filter is a CODEOWNERS-gated change requiring an update to this document. |

---

## 3. Per-Provider Scope Tables

### 3.1 Claude Code (`~/.claude/` or `$CLAUDE_CONFIG_DIR`)

Implementation: `pkg/provider/claude/claude.go`  
Strategy: explicit top-level file allowlist (`CLAUDE.md`, `settings.json`, `keybindings.json`) plus recursive walking of `agents/`, `commands/`, `rules/`, `hooks/`, `agent-memory/`, and `skills/` subdirectories via shared `internal/provider/fsutil`.

| Path | Status | Rationale |
|------|--------|-----------|
| `~/.claude/CLAUDE.md` | IN | Global user instructions — the primary artifact being backed up. |
| `~/.claude/settings.json` | IN | Hooks, permissions, model preferences. Gitleaks scans for inline secrets. |
| `~/.claude/keybindings.json` | IN (if present) | User-authored key bindings. |
| `~/.claude/agents/*.md` | IN | User-authored subagent definitions. |
| `~/.claude/commands/*.md` | IN | User-authored slash commands. |
| `~/.claude/rules/*.md` | IN | User-authored path-scoped context rules. |
| `~/.claude/hooks/**` (non-hidden, excluding `__pycache__/`, `*.pyc`) | IN | User-authored lifecycle hook scripts (protected by P9 on restore). |
| `~/.claude/agent-memory/**` (non-hidden) | IN | Persistent per-agent memory (`MEMORY.md`, technique/feedback notes). |
| `~/.claude/skills/<name>/**` (excluding hidden dirs like `.trash/` and `skills/synced/`) | IN | User-authored agent skills; cloud-synced cache (`synced/`) and deleted skills (`.trash/`) are skipped. |
| Per-project `<project>/CLAUDE.md`, `<project>/.mcp.json` | IN | Project-scoped instructions and MCP server definitions. |
| Per-project `<project>/.claude/settings.json` & `{agents,commands,rules,skills,hooks}/` | IN | Project-scoped settings, rules, agents, skills, and hooks (NOT `settings.local.json`). |
| `~/.claude/projects/`, `statsig/`, `todos/`, `ide/`, `daemon/`, `plugins/`, `sessions/` | OUT | Runtime state, conversation history, caches, re-installable plugins. |
| `~/.claude/.credentials.json`, `~/.claude/.oauth-token`, `~/.claude/settings.local.json` | OUT | Credentials and machine-local overrides. |
| `~/.claude.json` | OUT | Monolithic 400KB+ file mixing telemetry/caches/OAuth metadata with `mcpServers`. |

### 3.2 Gemini CLI & Antigravity (`~/.gemini/` or `$GEMINI_CLI_HOME/.gemini`)

Implementation: `pkg/provider/gemini/gemini.go`  
Strategy: explicit top-level file allowlist (`settings.json`, `GEMINI.md`, `projects.json`, `trustedFolders.json`) plus recursive walking of `themes/`, `agents/`, `commands/`, `extensions/`, `skills/`, `hooks/`, `policies/`, Antigravity's `config/` (`config.json`, `mcp_config.json`, `agents/`, `rules/`, `skills/`, `projects/`, `sidecars/`), and `antigravity-cli/settings.json`.

| Path | Status | Rationale |
|------|--------|-----------|
| `~/.gemini/settings.json`, `GEMINI.md`, `projects.json`, `trustedFolders.json` | IN | Core Gemini CLI settings, instructions, and folder trust. |
| `~/.gemini/{themes,agents,commands,extensions,skills,hooks,policies}/**` | IN | User-authored themes, subagents, commands, extensions, skills, hooks, and policies (skips hidden dirs like `.git/`). |
| `~/.gemini/config/{config.json,mcp_config.json}` | IN | Antigravity global settings and MCP server configuration (resolves GAP-02). |
| `~/.gemini/config/{agents,rules,skills,projects,sidecars}/**` | IN | Antigravity custom subagents, rules, skills, project configs, and sidecars. |
| `~/.gemini/antigravity-cli/settings.json` | IN | Antigravity CLI user settings. |
| Per-project `<project>/GEMINI.md`, `<project>/.gemini/settings.json`, `<project>/.gemini/{agents,commands,skills,hooks,policies}/**` | IN | Project-scoped Gemini CLI configuration. |
| `~/.gemini/config/plugins/`, `~/.gemini/antigravity-cli/{brain,cache,crashes,bin,plugin_data}/`, `antigravity-oauth-token`, `conversation_summaries.db*` | OUT | Third-party plugin caches, runtime state, crash logs, OAuth tokens, and SQLite conversation history. |
| Any credential-named file (`*.key`, `*.pem`, `auth*`, `*oauth*`, `*creds*`, `*credential*`, `*token*`, `*secret*` for non-markdown files) | OUT | Credential material (P3). |

### 3.3 GitHub Copilot CLI (`~/.copilot/` or `$COPILOT_HOME`)

Implementation: `pkg/provider/copilot/copilot.go`  
Strategy: explicit top-level file allowlist plus recursive walking of `agents/`, `instructions/`, `skills/`, `hooks/`, and `extensions/`; sensitive-named files excluded at both `Discover()` and `RestoreTo()`.

| Path | Status | Rationale |
|------|--------|-----------|
| `settings.json`, `config.json`, `mcp-config.json`, `lsp-config.json`, `permissions-config.json`, `providers.json` | IN | User settings, app state, MCP/LSP config, saved repo permissions, BYOK provider registry. |
| `agents/*.md`, `instructions/*.md`, `skills/**`, `hooks/**`, `extensions/**` | IN | User-authored custom agents, instructions, skills, hooks (P9), and extensions. |
| Per-project `.github/copilot-instructions.md` & `.github/{agents,instructions,skills,hooks}/**` | IN | Repository-level Copilot configuration for each path in `project_paths`. |
| `command-history-state.json`, `session-store.db*`, `vscode.session.metadata.cache.json`, `logs/`, `session-state/`, `ide/`, `installed-plugins/` | OUT | Chat history, SQLite session state, runtime logs, caches. |
| Any non-markdown file whose name contains `token`, `secret`, `key`, `credential`, or `auth` (case-insensitive) | OUT | Sensitive credential terms (P3). |

### 3.4 OpenAI Codex CLI (`~/.codex/` or `$CODEX_HOME`)

Implementation: `pkg/provider/codex/codex.go`  
Strategy: explicit top-level file allowlist plus `<profile>.config.toml` profiles and recursive walking of `agents/`, `rules/`, `memories/`, `skills/`, and `hooks/`.

| Path | Status | Rationale |
|------|--------|-----------|
| `~/.codex/config.toml`, `<profile>.config.toml` | IN | Top-level and named-profile Codex CLI configurations. |
| `~/.codex/AGENTS.md`, `AGENTS.override.md`, `instructions.md`, `hooks.json` | IN | Global instructions, overrides, and hook configuration. |
| `~/.codex/agents/*.toml`, `rules/*.rules`, `memories/**`, `skills/**` (excl. `.system/`), `hooks/**` | IN | User-authored agents, behavioural rules, durable memories, skills, and hooks (P9). |
| Per-project `<project>/AGENTS.md`, `AGENTS.override.md`, `<project>/.codex/config.toml`, `<project>/.codex/rules/*.rules` | IN | Project-scoped Codex instructions and overrides. |
| `auth.json`, `history.jsonl`, `sessions/`, `log/`, `cache/`, `*.sqlite*`, `models_cache.json`, `installation_id`, `version.json`, `skills/.system/` | OUT | Auth state, conversation history, runtime DBs/caches, binary-shipped skills. |

### 3.5 Shared Agent Skills (`~/.agents/` or `$AGENTS_HOME`)

Implementation: `pkg/provider/agents/agents.go`  
Strategy: backs up the cross-agent open Agent Skills standard directory (`~/.agents/skills/**` and per-project `<project>/.agents/skills/**`), shared by Claude Code, Codex CLI, Gemini CLI, Antigravity, Copilot CLI, and OpenCode. Skips hidden/junk directories (`.git/`, `.trash/`, `__pycache__/`, `node_modules/`) and credential filenames.

### 3.6 OpenCode (`~/.config/opencode/` or `$OPENCODE_CONFIG_DIR`)

Implementation: `pkg/provider/opencode/opencode.go`  
Strategy: explicit top-level allowlist (`opencode.json`, `opencode.jsonc`, `AGENTS.md`, `tui.json`) plus recursive `agents/*.md`, `commands/*.md`, and `skills/**` (and per-project `opencode.json[c]` + `.opencode/{agents,commands,skills}/`). Excludes `node_modules/`, `package.json`, `package-lock.json`, `*.bak*`, `*.yours-backup*`, `agents-backup-*`, and credential filenames.

---

## 4. Secret Handling Policy

### 4.1 Gitleaks scan

- Embedded gitleaks library (not a subprocess) scans every in-scope file before any bytes reach the archive.
- Scan runs on the raw file content before encryption or compression.
- If the scan cannot complete for any reason, the backup is aborted (P5 — fail closed).

### 4.2 Encryption ON (default)

- gitleaks runs in report-only mode; it does not modify file content.
- Raw bytes (including any inline secrets) are encrypted into `payload.age`.
- User is shown: `N secrets detected (encrypted in archive) [press d for details]`
- Findings are written to `metadata.json`:
  - Per-file, per-rule-ID entry
  - SHA256 of the raw secret bytes (not the raw value)
  - This lets users audit what was detected without decrypting the payload.
- Raw secret values are never written anywhere outside the encrypted payload.

### 4.3 Encryption OFF + `--force-no-encrypt`

Two flags are required; `--no-encrypt` alone is refused when gitleaks finds anything.

- gitleaks redacts matched secrets to `<REDACTED:rule-id>` placeholders in the bytes that reach the archive.
- On restore, placeholder values are written to disk, overwriting any real values that were there. This is intentional and irreversible.
- A loud warning is shown at both backup and restore time.
- This escape hatch exists for CI/automation environments where encryption is handled at a higher layer. It is not the recommended path.

### 4.4 `--no-encrypt` alone (no `--force-no-encrypt`)

- If gitleaks finds any secrets: backup is refused with an error.
- If gitleaks finds nothing: backup proceeds unencrypted. (Low-risk path for users with no inline credentials.)

### 4.5 metadata.json

Written unencrypted alongside `payload.age`. Contains:
- Timestamp
- Tool categories modified
- Per-category file count
- Ciphertext SHA256 (integrity check)
- Gitleaks findings: per-file, per-rule-ID, SHA256 of raw secret bytes

Never contains: filenames, file paths, file content, raw secret values, passphrase, user identity.

---

## 5. Change Management

### 5.1 What requires a compliance review

Any of the following changes must update this document and receive approval from a CODEOWNERS-designated reviewer before merge:

- Adding a path to any provider's in-scope set
- Loosening a credential filter (e.g., narrowing the `sensitiveTerms` list)
- Removing an excluded directory or file from any blocklist
- Changing what metadata.json contains
- Changing the gitleaks integration behavior (report-only vs. redact, abort conditions)

### 5.2 CODEOWNERS coverage

The following paths must have CODEOWNERS entries requiring explicit reviewer approval:

- `pkg/provider/*/` (all provider implementations)
- `docs/backup-scope-policy.md` (this file)
- `internal/sanitize/` or equivalent gitleaks integration package
- Any code that writes to `~/.amnesiai/config.toml` or `~/.amnesiai/state.json`

### 5.3 Audit trail

Each scope decision should be traceable to a dated decision record. Future decisions should be recorded in a `docs/decisions/` ADR directory.

---

## 6. Known Gaps

The following are known divergences between this document and the current code. They are open issues — contributions to close them are welcome.

### GAP-01: Claude provider top-level allowlist is now explicit

**Status: Resolved**

The claude provider now uses an explicit top-level allowlist (`CLAUDE.md`, `settings.json`, `keybindings.json`) matching the other providers. Unknown new files under `~/.claude/` are excluded by default (P2).

### GAP-02: Gemini / Antigravity `mcp_config.json` and `config/` tree

**Status: Resolved**

Antigravity migrated its user config to `~/.gemini/config/` (including `mcp_config.json`, `config.json`, `agents/`, `rules/`, `skills/`, `projects/`, `sidecars/`) and `~/.gemini/antigravity-cli/settings.json`. All are now allowlisted in `pkg/provider/gemini/gemini.go` while excluding `config/plugins/`, `antigravity-oauth-token`, `brain/`, `cache/`, `crashes/`, and SQLite DBs. All files pass through gitleaks scanning before archiving.

### GAP-03: Cross-provider credential & hidden-dir filter alignment

**Status: Resolved**

All providers now share `internal/provider/fsutil`, enforcing consistent credential-filename filtering (P3), hidden/junk directory skipping (`.git/`, `.trash/`, `.system/`, `__pycache__/`, `node_modules/`), junk file skipping (`*.pyc`, `*.sqlite*`, `*.db*`, `*.bak*`), symlink handling (P6), and path-traversal checks (P7).

---

## 7. Summary

**We back up:**
- Your AI assistant system prompts and custom instructions (Claude, Gemini, Copilot, Codex)
- Your tool settings: hooks, permissions, model preferences, key bindings
- Your agent definitions and rule files
- Your custom themes

**We never back up:**
- Conversation history or session logs
- Credentials, auth tokens, or API keys (file-name-filtered out; inline secrets are encrypted into the payload or redacted if you opt out of encryption)
- Machine-local config overrides (settings.local.json and equivalents)
- IDE extension caches or OAuth session state
- Claude's internal telemetry state (statsig/) or task lists (todos/)

**Security properties:**
- Secrets found inline in config files are encrypted inside the backup archive (never written to unencrypted storage)
- Unencrypted backups are refused when secrets are detected, unless you explicitly pass `--force-no-encrypt`
- Symlinks-to-files are followed on backup; symlinks-to-directories are skipped; on restore, writes go through symlinks to the underlying target — symlinks are never replaced with regular files
- Path traversal is blocked on restore
