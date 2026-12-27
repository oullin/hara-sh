---
description: Connect Claude Code, Codex, T3 Code and OpenAI-compatible clients to Hara. Configure your base URL, client key and WebSocket transport.
---

# Configure clients

On the Docker host, use `http://localhost:8317`. On another device, use your [Tailscale URL](./networking#tailscale). Install the client separately.

## Get the client key

Run this in a private terminal:

```bash
docker compose -f local/compose.yaml run --rm --no-deps -T tools key claude-api-key
```

Use this key for client requests. The management password and provider tokens are different credentials.

## Claude Code

With Make:

```bash
make claude
make claude ARGS='--model claude-haiku-4-5-20251001'
```

Or configure the environment directly:

```bash
export ANTHROPIC_BASE_URL='http://localhost:8317'
export ANTHROPIC_AUTH_TOKEN="$(./bin/hara key claude-api-key)"
claude
```

`bin/hara` is the [host helper](./operations#make-and-the-host-helper); any `make` action that needs it, such as `make status`, builds it first. On Windows, set `ANTHROPIC_BASE_URL` and `ANTHROPIC_AUTH_TOKEN` in your shell or client settings. Use a normal terminal; a nested desktop session may use its own authentication.

Claude Code uses HTTP with SSE streaming; the Anthropic API does not use the Responses WebSocket.

## Codex

Install the private profile with Make:

```bash
make codex profile
make codex
```

It writes `~/.codex/proxy.config.toml` (or `$CODEX_HOME/proxy.config.toml`), uses `http://localhost:8317/v1`, and has Codex run `bin/hara key claude-api-key` by absolute path whenever it needs the key. Your Codex release must support profile files, command-based auth, and Responses WebSockets.

After connecting an account, verify that Codex stays on WebSockets:

```bash
make codex smoke
```

For another host or port, edit `base_url` in the installed profile. `URL=` does not rewrite it. Run `make codex profile` again if you move this checkout or if an update changes the helper; profiles installed before `bin/hara` call the removed `scripts/hara-key`. It rewrites only `proxy.config.toml`: if the provider is also in `config.toml`, it prints the file and line of each `auth.command` that no longer exists, and `make codex app` refreshes them. If you use T3 Code, run `make t3` again for the same reason. Codex reads the command when it starts, so restart Codex, or T3 Code, afterwards. Without Make, configure the URL and key directly in your client.

Plain `codex` continues to use your usual login. Select the `proxy` profile only when you want Hara. A working answer does not prove WebSocket transport; the smoke check rejects HTTP fallback. Before sending a turn, it also checks that the installed profile still selects Hara's provider. A profile chosen with `CODEX_PROFILE` is yours, so its provider is not checked.

### The Codex app

The Codex app bundled with ChatGPT reads `~/.codex/config.toml` only: started from the Dock, it takes no `--profile`, and Codex 0.164 and later ignore a top-level `profile` key. Make Hara its provider instead:

```bash
make codex app
```

It first copies `config.toml` to the private backups (`make codex backup`), then merges the profile into it: `model_provider = "hara-proxy"`, `instant_interrupt = false` in `[features]`, and the `[model_providers.hara-proxy]` table with this checkout's `bin/hara` as `auth.command`. Every other key the app wrote (`notify`, `[desktop]`, marketplaces, plugins, `[mcp_servers]`) stays where it is, and the file keeps its comments. Running it again changes nothing but a moved helper path, so repeat it after moving the checkout. The file must be valid TOML; if the provider is set in a way the merge does not recognize, such as an inline table, it reports the line and leaves the file alone.

Quit the Codex app with Cmd-Q and reopen it afterwards; it reads the file when it starts. From then on plain `codex` in a terminal uses Hara as well, with or without `--profile proxy`. To return to your ChatGPT login, delete `model_provider` from `config.toml`, or restore the backup.

## T3 Code

[T3 Code](https://t3.codes) runs Claude Code and Codex for you, so each of its provider instances needs the same URL and key as those clients. Prepare it on the Docker host:

```bash
make t3
```

It writes a Codex home that only uses Hara (`~/.codex-t3-hara`), turns off the commit and pull request attribution of Claude Code (`~/.claude-hara/settings.json`) and the Cursor CLI (`~/.cursor/cli-config.json`, once Cursor has created it) unless the file already sets `attribution`, sets T3 Code's Tailscale HTTPS port to 8443 (leaving its settings file untouched when the port is already 8443), and prints the values for this computer. Quit T3 Code with Cmd-Q and reopen it before changing any setting, then add two instances under **Settings → Providers**:

| Instance | Field                  | Value                                       |
| -------- | ---------------------- | ------------------------------------------- |
| Claude   | CLAUDE_CONFIG_DIR path | `~/.claude-hara`                            |
|          | `ANTHROPIC_BASE_URL`   | `http://localhost:8317`, with no `/v1`      |
|          | `ANTHROPIC_AUTH_TOKEN` | Your client key, marked **Sensitive**       |
|          | `ANTHROPIC_API_KEY`    | Empty value                                 |
|          | `NODE_EXTRA_CA_CERTS`  | Use `~/.portless/ca.pem` for a Portless URL |
| Codex    | CODEX_HOME path        | `~/.codex-t3-hara`                          |
|          | Shadow home path       | Empty                                       |
|          | `CODEX_CA_CERTIFICATE` | Use `~/.portless/ca.pem` for a Portless URL |

The separate Claude config directory keeps a cached Anthropic login from replacing the client key. The empty `ANTHROPIC_API_KEY` stops Claude Code from asking for one. The Codex home reads the key through `bin/hara key`, so it needs no ChatGPT login and no shadow home. Without a ChatGPT login, Codex adds no `Co-authored-by` trailer or "Generated with Codex" line either; with one, only the account's own setting turns them off, because Codex reads no configuration key for it.

`make t3` uses `http://localhost:8317` by default. With `HARA_LAN=1` and Portless configured, it uses `https://hara.local` or the name from [`HARA_LAN_NAME`](./networking#optional-lan-access). An explicit `T3_URL` takes precedence. The setup output includes the absolute CA path when needed. Pick models in the thread's model picker. `make ops models` lists them.

Check both instances with real requests:

```bash
make t3 smoke
```

This consumes provider usage. T3 Code's Tailscale HTTPS uses port 8443 because portless in LAN mode holds port 443; see [Network and TLS](./networking#optional-lan-access).

To add tools independently of model inference, see [Connect Executor](./executor). `make t3 executor` configures authenticated MCP access for Claude, Codex, Cursor and Antigravity without changing their model endpoint.

### Share skills

T3 Code's Claude and Antigravity instances read skills from their own config directories, not from `~/.claude` or `~/.gemini`. `make skills` links one folder of skills into every agent on this computer, so they all load the same set. Each skill is a directory with a `SKILL.md`, located either directly in the folder or under its `.agents/skills` subdirectory. Keep a dedicated checkout at `~/.hara-sh/skills`, or name another folder with an absolute path in `FROM`, in your shell, or in the private [host helper settings](./configuration#host-helper-settings), so it stays out of Git:

```bash
SKILLS_DIR=/path/to/skills
```

```bash
make skills
make skills check
make skills sync
make skills schedule
make skills unschedule
make skills FROM=/path/to/checkout REPLACE=1
```

| Host                                    | Folder                                                                                          |
| --------------------------------------- | ----------------------------------------------------------------------------------------------- |
| T3 Code Claude                          | `~/.claude-hara/skills`, or `$T3_CLAUDE_HOME/skills`                                            |
| Claude Code                             | `~/.claude/skills`                                                                              |
| Codex, the ChatGPT Codex app and others | `~/.agents/skills`                                                                              |
| Cursor                                  | `~/.cursor/skills`, or `$T3_CURSOR_HOME/skills`                                                 |
| T3 Code Antigravity                     | `$T3_ANTIGRAVITY_HOME/config/skills`, or `~/.t3/userdata/providers/antigravity/*/config/skills` |
| Antigravity                             | `~/.gemini/config/skills`                                                                       |

T3 Code Claude, Claude Code, Cursor, T3 Code Antigravity and Antigravity are skipped when their home folder does not exist; `~/.agents/skills` is always created as the shared user folder. The T3 Code Codex home needs no copy, because Codex also reads `~/.agents/skills`. To link into other agents instead, set `SKILLS_TARGETS` to their skills folders, as absolute paths separated by `:`; it replaces the list above. A target that resolves to the source folder itself is skipped.

Each skill becomes a symbolic link to the source folder, so editing or pulling that folder updates every host at once. Running it again changes nothing. It removes a link it made when the skill is gone from the source, and repoints a link into the source that names another skill. Symlinks into another folder are kept and reported by default; pass `REPLACE=1` (or `--replace`) to repoint them, and combine with `make skills check REPLACE=1` to preview the changes first. Real files and directories are never overwritten. `make skills check` changes nothing and fails when a link is missing or stale.

`make skills sync` fast-forwards a git-backed source (`git pull --ff-only`) before relinking every installed host. On macOS, `make skills schedule` installs a `LaunchAgent` (`~/Library/LaunchAgents/sh.hara.skills-sync.plist`, hourly by default; override with `INTERVAL=seconds`) that runs `hara skills sync` automatically and logs to `~/.hara-sh/logs/skills-sync.log`. `make skills unschedule` unloads and removes it.

### Pair a phone

A phone or second computer connects to T3 Code's own server, not to Hara. That server listens on port 3773, and Tailscale HTTPS publishes it on port 8443:

| Address                                     | Reaches T3 Code from                                   |
| ------------------------------------------- | ------------------------------------------------------ |
| `https://<host>.<your-tailnet>.ts.net:8443` | Any device signed in to the same tailnet               |
| `http://<host-lan-ip>:3773`                 | The same Wi-Fi, with **Network access** switched on    |
| `https://hara.local`                        | Nowhere; this is Hara, and it answers pairing with 404 |

1. On the host, click **Create pairing code** in T3 Code's settings.
2. On the phone, connect Tailscale, open **Add environment → Remote link** and paste the full pairing URL into **Host**. It fills in the host and the code.
3. Finish within five minutes.

Pairing codes are 12 characters, work once and expire after five minutes. T3 Code generates them; a code you type yourself is rejected. Create a new one for each device or attempt. Check the address from the host with:

```bash
curl -s https://<host>.<your-tailnet>.ts.net:8443/.well-known/t3/environment
```

It returns T3 Code's environment description as JSON.

## OpenAI-compatible clients

| Setting  | Value on the host               |
| -------- | ------------------------------- |
| Base URL | `http://localhost:8317/v1`      |
| API key  | Your client key                 |
| Model    | A model from `tools ops models` |

Test a real request with curl:

```bash
client_key="$(./bin/hara key claude-api-key)"
curl --fail-with-body http://localhost:8317/v1/chat/completions \
  -H "Authorization: Bearer $client_key" \
  -H 'Content-Type: application/json' \
  -d '{"model":"YOUR_MODEL","messages":[{"role":"user","content":"Reply with pong"}]}'
unset client_key
```

Replace `YOUR_MODEL` with an available model. This consumes provider usage. Keep shell tracing off when handling keys.
