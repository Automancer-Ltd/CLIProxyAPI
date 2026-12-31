# T3 Code across the estate

T3 Code's main server runs on auto-vps, and every estate machine runs its own T3 environment that the
apps can start threads on (Waseem, 2 Nov 2026; see Environments below). Every machine offers the
exact same **seven harnesses** in the picker (Waseem, 24 Dec 2026, `optchat:244473` / `t44816`):
**Claude, Codex, Antigravity, Devin, OpenCode, Muse, and Pi**. Kimi and Grok are disabled in the
picker (their CLIs/logins are not deleted). OMP stays installed on `m6`, `mbp`, and `auto-vps`
(outside the T3 picker). DeepSeek's `dsh` CLI is installed on every machine for factory runs
(outside the T3 picker).

Every thread runs in **Full access**.

Last verified: 2026-12-30 (`t44830`, `wasnewpc`); previously 2026-12-24 (`t44816`) for the other
seven machines. On `m6`, `auto-vps`, `auto-bee`, `auto-hst`, `auto-vault`, `omarchy`, and `mbp`, all
five added harnesses (`antigravity`, `acpRegistry_devin`, `opencode`, `muse`, `pi-hub`) report
`ready` and answered a one-word test thread (`Reply with the single word pong`). `claude` and
`codex` answered on `auto-vps`, `auto-bee`, `auto-hst`, and `auto-vault`; on `omarchy` and `mbp`,
`claude` answered while T3's built-in `codex` hit a pre-existing launcher shadowing issue
(`Missing environment variable: HUB_ACCESS_KEY`) because `codex-hub-launcher` was not first on the
T3 server's `PATH`. On `wasnewpc` (30 Dec 2026) all seven harnesses report `ready` and answered a
test thread: `claude`, `codex` (once the T3 server runs with `HUB_ACCESS_KEY` in its environment,
now set as the machine's user environment variable from `~\.config\estate-hub\env`), `antigravity`
(on `gemini-4-neon` then; its default `gemini-3.8-flash` answered from 30 Dec 2026, `t47027`, once the hub resolves the bare family to the live `gemini-3.8-flash-tiered` variant),
`acpRegistry_devin`, `opencode` v2.7.0, `muse`, and `pi-hub` including
`nexus-deepseek-v4.1-flash-ultrafast`. `dsh` is `0.4.0-rc.2` with the `headless` profile routed
through the local hub forwarder (`http://127.0.0.1:8316/v1`, model `deepseek-v4.1-flash`; see
[dsh headless hub route](#dsh-headless-hub-route) below). The direct BWS `AUT_DEEPSEEK_API_KEY` has
balance -$0.01 (`QUOTA: Insufficient Balance`), and the hub has no `deepseek-flash` alias that
`dsh`'s built-in default asks for. On 30 Dec 2026 (`t47026`), `dsh --profile headless "Reply with
the single word pong"` returned `pong` on `m6`, `auto-vps`, `auto-bee`, `auto-hst`, `auto-vault`,
and `wasnewpc`; `omarchy` and `mbp` were offline. On 31 Dec 2026 (`t47034`), `omarchy`
(`0.4.0-rc.2`, verified that day) also answered `pong` (`rc=0`) with the same two files.
On 31 Dec 2026 (`t47034`/`t47107`), `mbp` (`0.3.0-rc.4`, verified that day) answered `pong`
(`rc=0`) with the same two files applied over SSH, completing the route on every machine.

## Where things are

| What | Where |
|---|---|
| Main server | `auto-vps` user unit `t3code.service`, `http://127.0.0.1:3773`; tailnet `https://automancer-vps.taild6c90e.ts.net:3773` (Tailscale Serve) |
| T3 home | `~/.t3` (settings `~/.t3/userdata/settings.json`; secrets in T3's own secret store, never in that file) |
| Provider config dirs | `~/.config/t3-hub/{claude,codex,pi,opencode}` on `auto-vps` (mode 700; no keys in them) |
| Parity script | [estate-hub-devices/t3-hub-instances.mjs](estate-hub-devices/t3-hub-instances.mjs): idempotent script for every machine; merges over the live map and never touches Claude/Codex instances |
| Keys | BWS `AUT_HUB_AGY_KEY` (Antigravity — must be the agy key, not the general hub key), `AUT_OPENCODE_GO_API_KEY` (OpenCode Go), `AUT_HUB_ACCESS_KEY_<HOST>` (hub access for Codex/Pi), `AUT_HUB_MANAGEMENT_KEY` (T3's usage panel) |

The parity script is the source of truth for adding a new machine or a new harness. A
`providerInstances` write replaces the whole map, so the script reads the live map from
`~/.t3/userdata/settings.json`, merges the five non-built-in harnesses over it, disables `kimi-hub`
and `grok` if present, backs up the file (`settings.json.bak-harness-parity-<stamp>`), and leaves
every other instance (including `claude-hub`/`codex-hub` on `auto-vps` or built-in Claude/Codex
elsewhere) untouched (t14159).

### Onboarding a new machine

1. Ensure the CLIs are installed (do not install second copies if `mise` already manages them, as on `omarchy`):
   - `opencode`: `npm install -g --allow-scripts=opencode-ai opencode-ai@1.19.6` (or `mise` on `omarchy`)
   - `muse`: install `~/.local/bin/muse-launcher` from `https://api.meta.ai/muse-launcher.sh`, symlink `~/.local/bin/muse` -> `muse-launcher` (on `auto-vps`, symlink `~/.local/bin/muse` -> `/opt/automancer/bin/muse` so traffic uses the UK tunnel proxy at `127.0.0.1:3128`), and run `muse --version` once before refreshing so the launcher downloads its binary update.
   - `devin`: prepared through T3's ACP registry (`server.prepareAcpRegistryAgent`).
   - `agy`, `pi`, `dsh`: already installed on estate runners; verify `command -v agy pi dsh`.
2. Ensure provider logins exist:
   - `muse`: `~/.config/muse/auth.json` (mode 600)
   - `devin`: `~/.local/share/devin/credentials.toml` (mode 600)
   - `opencode`: OpenCode Go key from BWS `AUT_OPENCODE_GO_API_KEY` in `~/.local/share/opencode/auth.json` (OpenCode 1.x) and/or `~/.local/share/opencode/opencode.db` table `credential` (OpenCode 2.x; note v2.6+ requires `{"type":"key","key":"..."}` rather than `{"type":"api","key":"..."}`)
   - `antigravity`: configured automatically by the parity script using BWS `AUT_HUB_AGY_KEY` and `GOOGLE_GEMINI_BASE_URL=http://127.0.0.1:8316`. Using the general hub key shows `ready` in T3 but fails turns with `model_not_allowed`.
3. Dry-run, apply, prepare, and verify without restarting T3:
   ```bash
   node docs/estate-hub-devices/t3-hub-instances.mjs --dry-run
   T3_TOKEN=$(t3 auth session issue --label t3-harness-parity --ttl 15m \
     --scope settings:write --scope providers:manage --scope orchestration:read \
     --token-only 2>/dev/null | grep -E '^[A-Za-z0-9._~+/=-]{40,}$') \
     bwrun AGYKEY=AUT_HUB_AGY_KEY -- node docs/estate-hub-devices/t3-hub-instances.mjs
   ```
   Then run RPC calls `server.prepareAcpRegistryAgent {agentId:"devin"}`,
   `provider.auth.start {instanceId:"antigravity"}`, and `server.refreshProviders {}`.
   Verify every harness answers a real one-word thread (`t3 thread start <project> "Reply with the single word pong" --provider <id> --model <model> --wait --json`).
   Finally, revoke every temporary session you issued (`t3 auth session list` / `t3 auth session revoke <id>`).

Never restart T3 or modify a live Claude/Codex instance while sessions are running. On macOS
(`mbp`), match the `t3` binary version to the running `t3 serve` process under
`~/.t3/runtime/versions/<ver>/t3` to avoid `ServerOwnsDatabaseError`.

The built-in `codex` instance (where it is enabled, as on omarchy and mbp) resolves
`codex` from the T3 server's PATH, so that PATH's first `codex` must be the hub
launcher (`~/.local/bin/codex`, which loads `HUB_ACCESS_KEY` from
`~/.config/estate-hub/env`); otherwise Codex fails with `Missing environment
variable: HUB_ACCESS_KEY`. On omarchy the T3 service PATH puts mise's
`command-wrappers/bin` first, so that wrapper is a symlink to
`~/.local/bin/codex-hub-launcher`. On mbp `~/.local/bin/codex` is a symlink to
`codex-hub-launcher` in the same directory, whose real-codex search ends with
`~/.codex/packages/standalone/current/bin/codex`. mise's auto-update can recreate
the omarchy wrapper; check `readlink` after a mise update (t44831). On Windows
(`wasnewpc`) T3 does not run the `.local\bin` `codex` shim, so the T3 server's
own environment must carry `HUB_ACCESS_KEY`; it is set as the machine's user
environment variable from `~\.config\estate-hub\env` (30 Dec 2026, t44830).

## Instances

| Instance id | Name in T3 | Status | Notes |
|---|---|---|---|
| `claude-hub` / built-in `claudeAgent` | Claude | enabled | Hub on `auto-vps` (`ANTHROPIC_BASE_URL` + `ANTHROPIC_AUTH_TOKEN`, `USE_BUILTIN_RIPGREP=0`, `/opt/automancer/bin/agent-shims` first on `PATH`); built-in elsewhere |
| `codex-hub` / built-in `codex` | Codex | enabled | Hub on `auto-vps` (`CODEX_HOME=~/.config/t3-hub/codex`, provider `cliproxy`, websockets on); built-in elsewhere |
| `antigravity` | Antigravity | enabled | Hub via `GOOGLE_GEMINI_BASE_URL=http://127.0.0.1:8316` and `authMethod: "gemini-api-key"` using BWS `AUT_HUB_AGY_KEY` (not the general hub key, and not Google sign-in) |
| `acpRegistry_devin` | Devin | enabled | ACP Registry agent `devin` (distribution `auto`), prepared via `server.prepareAcpRegistryAgent` |
| `opencode` | OpenCode | enabled | OpenCode's own logins (OpenCode Go from BWS `AUT_OPENCODE_GO_API_KEY`; v1.x uses `auth.json` with `type: "api"`, v2.6+ uses `opencode.db` `credential` table with `type: "key"`) |
| `muse` | Muse Code | enabled | Meta login in `~/.config/muse/auth.json`; on Vienna-hosted `auto-vps`, `~/.local/bin/muse` points at `/opt/automancer/bin/muse` to route through the UK tunnel proxy (`127.0.0.1:3128`) |
| `pi-hub` | Pi (hub) | enabled | Hub via `PI_CODING_AGENT_DIR=~/.config/t3-hub/pi` on `auto-vps` or `~/.pi/agent` elsewhere |
| `kimi-hub` | Kimi (hub) | disabled | Removed from picker 24 Dec 2026 (`t44816`); CLI/login files kept |
| `grok` | Grok | disabled | Removed from picker 24 Dec 2026 (`t44816`); CLI/login files kept |
| `cursor` | Grok Build | disabled | Retired/disabled |

### Per-machine check matrix (24 Dec 2026; `wasnewpc` and `dsh` 30 Dec 2026)

| Machine | Active T3 home | All 5 added harnesses ready + pong | `claude` + `codex` | `dsh` installed | Notes |
|---|---|---|---|---|---|
| `m6` | `~/.t3` (:3773) | yes (Gandalf, 24 Dec) | yes | yes (`0.4.0-rc.2`, hub route pong 30 Dec, `t47026`) | OMP stays |
| `auto-vps` | `~/.t3` (:3773) | yes (`antigravity`, `acpRegistry_devin`, `opencode`, `muse`, `pi-hub`) | yes (`claude-hub`, `codex-hub`) | yes (`0.4.0-rc.2`, hub route pong 30 Dec, `t47026`) | `kimi-hub`, `grok` disabled; `~/.local/bin/muse` -> `/opt/automancer/bin/muse`; OMP stays |
| `auto-bee` | `~/.t3` (:3773) | yes | yes | yes (`0.4.0-rc.2`, hub route pong 30 Dec, `t47026`) | `muse` + `devin` + `opencode-go` logins installed; `headless` profile initialized 30 Dec |
| `auto-hst` | `~/.t3` (:3773) | yes | yes | yes (`0.4.0-rc.2`, hub route pong 30 Dec, `t47026`) | `devin` + `opencode-go` logins installed; `headless` profile initialized 30 Dec |
| `auto-vault` | `~/.t3` (:3773) | yes | yes | yes (`0.4.0-rc.2`, hub route pong 30 Dec, `t47026`) | `muse` + `devin` logins installed; `opencode-go` key refreshed |
| `omarchy` | `~/.t3` (:3773) | yes | `claude` yes; `codex` fails missing `HUB_ACCESS_KEY` (mise wrapper shadows `~/.local/bin/codex`) | yes (`0.4.0-rc.2`, hub route pong 31 Dec, `t47034`) | Uses mise installs for `devin`, `opencode` (2.6.7), `muse` |
| `mbp` | `~/.t3` (:3773) | yes | `claude` yes; `codex` fails missing `HUB_ACCESS_KEY` (standalone symlink shadows `codex-hub-launcher`) | yes (`0.3.0-rc.4`, hub route pong 31 Dec, `t47107`) | `opencode-go` key refreshed; OMP stays |
| `wasnewpc` | `~/.t3` (:3774 serve, tailnet :3773) | yes (all 7 ready + pong, 30 Dec 2026, t44830) | `claude` yes; `codex` yes when the T3 server has `HUB_ACCESS_KEY` in its environment (user environment variable set 30 Dec 2026) | yes (`0.4.0-rc.2`, `headless` profile from `m6`; hub route pong 30 Dec, `t47026`) | `pi` 1.12.0 fixed (interrupted npm install left temp shims, no `pi` on PATH); `opencode` moved 1.15.12 -> v2.7.0 `@opencode/cli` (credential row `type:"key"`); DeepSeek ultrafast added to `~/.pi/agent/models.json` and answered; `antigravity` answered on `gemini-4-neon` (its default `gemini-3.8-flash` answered from 30 Dec 2026, `t47027`); `devin` login at `AppData\Roaming\devin\credentials.toml`; `~/.agents/skills` at 936f6ee; OMP left alone |

The Claude instance on `auto-vps` starts with `USE_BUILTIN_RIPGREP=0` and a full PATH with
`/opt/automancer/bin/agent-shims` first. The Claude and Codex config dirs link back to Waseem's
instructions, skills, hooks and plugins in `~/.claude` and `~/.codex`, but hold no login, so his
own seat is untouched. Live lists: Settings → Providers, or `orchestrator_capabilities` from any
T3 agent.

## dsh headless hub route

On 30 Dec 2026 (`t47026`), BWS `AUT_DEEPSEEK_API_KEY` (`DEEPSEEK_API_KEY`) had balance -$0.01
(`api.deepseek.com/user/balance`: `is_available: false`), so `dsh --profile headless` failed with
`QUOTA: Insufficient Balance`. Rather than topping up the direct DeepSeek key, `dsh headless` is
routed through each machine's local estate hub forwarder (`http://127.0.0.1:8316/v1`, which follows
`~/.config/estate-hub/upstream` for failover) using `deepseek-v4.1-flash` (served via
`opencode-go`; `dsh`'s built-in default `deepseek-flash` has no hub alias).

- `~/.dsh/profiles/headless/cordis.patch.yml` (UTF-8 without BOM):
  ```yaml
  - id: agent-default-model
    config:
      provider: deepseek-official
      model: deepseek-v4.1-flash
  ```
- `~/.dsh/.env` (mode `0600` on Unix, UTF-8 without BOM; never write with PowerShell 5
  `Set-Content -Encoding UTF8`, which adds a BOM and breaks `.env` parsing):
  ```dotenv
  DEEPSEEK_API_KEY=<machine HUB_ACCESS_KEY from ~/.config/estate-hub/env>
  DEEPSEEK_BASE_URL=http://127.0.0.1:8316/v1
  ```

`dsh` reads `DEEPSEEK_BASE_URL` only from the launching environment or `$DSH_HOME/.env` (never from
a project `.env`). Because the hub key is stored per machine in `~/.dsh/.env`, keep permissions
`0600` on Unix and verify with `dsh --profile headless "Reply with the single word pong"`. On
30 Dec 2026, `m6`, `auto-vps`, `auto-bee`, `auto-hst`, `auto-vault`, and `wasnewpc` all answered
`pong` (`rc=0`). `omarchy` was offline then; on 31 Dec 2026 (`t47034`) it answered `pong`
(`rc=0`) as `0.4.0-rc.2` after the same two files were applied. `mbp` was still offline on
31 Dec 2026 early; later that day (`t47107`) its headless profile was initialised
(`dsh --profile headless --help`), the same two files were applied over SSH, and it answered
`pong` (`rc=0`) as `0.3.0-rc.4` via the local forwarder. Factory `dsh-herdr` lanes are
separate: they set `DSH_HOME` to a lane directory and route via the `hub` provider with
`HUB_ACCESS_KEY` in the lane environment.

## OpenCode's keys

OpenCode 1.x reads `~/.local/share/opencode/auth.json` (`{"opencode-go": {"type": "api", "key": "..."}}`).
OpenCode 2.x reads provider keys from its SQLite database (`~/.local/share/opencode/opencode.db`,
table `credential`), not `auth.json`. On OpenCode 2.6.7 (`omarchy`), the `value` column requires
`{"type": "key", "key": "..."}` — passing `{"type": "api", ...}` fails schema validation with HTTP 500.
On 28 Oct 2026 the database held an expired OpenCode Go key while BWS `AUT_OPENCODE_GO_API_KEY`
worked (t9518); on 24 Dec 2026 `auto-vault` and `mbp` had expired keys replaced from the same BWS secret.

## Which models each provider shows

T3 keeps one hide list and order per instance on the server (`providerModelPreferences` in
`~/.t3/userdata/settings.json`), so a change applies on every client running the nightly app. Change
it in Settings → Providers → Models. A hide list is a deny list: a model a provider adds later
appears until it is hidden. Pi and Kimi are different: their lists are the config files above.

A model leaves Pi when it gets a native provider in T3 that reaches the hub. Devin's CLI only talks
to Cognition's servers, so Devin's models stay in Pi. The ACP Registry's GLM agent is a third-party
build, and DeepSeek Harness (`dsh`) is not installed, so those stay in Pi too.

## Pins

The hub's `X-CPA-Account` header picks an account or group ([estate-hub.md](estate-hub.md#account-pins)).
T3 has no per-thread environment, so a pin would be a whole extra instance. There is none: Waseem
wants one Claude and one Codex instance (28 Oct 2026), and the hub chooses the account.

## Delegation

Any T3 agent can start children on other instances with the `delegate_task` tool. Checked 28 Oct
2026: a Claude (hub) Sonnet thread delegated one child to Codex (hub) Terra and one to Pi (hub)
`hub/kimi-k3`, waited, and reported both replies. Both children show under the parent as child
threads. The hub log on m6 showed the parent on Claude Gmail Max 20, the Codex child on Codex Pro
Gmail and the Pi child on the Kimi login (`ssh m6 grep "new binding" ~/Library/Logs/hub.log`).

## The `t3 thread` command line

Checked 29 Oct 2026 on nightly 0.1.4 (`t3 thread --help` for the current flags):

- `start` takes `--provider` and `--model` but no effort option, and does not use the project's default model
  selection: a thread started without them came up on Claude (hub) Opus. To set effort, the thread's first turn calls
  the T3 tool `t3_thread_configure` on itself (no `threadId`); its options apply from the next turn.
- `show --json` nests the state under `.thread.status` (`running`, `completed`, ...). An archived thread answers "no
  longer available".
- There is no stop or archive command. Threads started this way still get T3's own tools (`delegate_task`,
  `t3_thread_*`), so a thread can archive itself with `t3_thread_organize`.
- Gandalf's chairs use exactly this: chief-of-staff `scripts/agents/chairs.mjs`, reached over ssh through the cos-helper
  gate, which is his route to T3 until the wrapper below exists.

## Did the automations run?

Scheduled tasks live in `~/.t3/userdata/statev2.sqlite` (open it read-only: `sqlite3 "file:...?mode=ro"`). The
`scheduled_tasks.last_run_status` column says `succeeded` once the turn is queued, even when the agent run then fails.
The real result is `orchestration_v2_projection_runs.status` (`completed`, `failed`, `running`, `queued`) for runs on
the task's thread. On 31 Oct, while m6 was off the tailnet, every run said `succeeded` in `scheduled_tasks` and
`failed` after about 28 minutes of retries in the runs table (t11539).

## Gandalf's route (designed, not wired)

Gandalf runs in a Cloudflare Durable Object, not on auto-vps. He reaches auto-vps services through
the `estate-gateway` tunnel behind a Cloudflare Access service token, like `llm-svc` and
`autodash-svc`.

T3's own MCP endpoint (`/mcp`) cannot serve him without approvals:

- Its sign-in is OAuth with an approval page; the grant lasts 30 days and has no refresh, so Waseem
  would re-approve every month.
- A session issued from the CLI (`t3 auth session issue --subject mcp-client`) needs no approval but
  is capped at **Supervised**: it was refused `runtime_mode_escalation_denied` both when starting a
  Full-access thread and when archiving one.

So the route is a small wrapper on auto-vps:

1. A user unit on `127.0.0.1:<port>` that checks `Authorization: Bearer <AUT_T3_GANDALF_TOKEN>` and
   runs `t3 thread start | send | show | list` (the [host scripts](https://github.com/pingdotgg/t3code/blob/main/docs/user/outside-agents.md#scripts-on-the-host)
   route: no sign-in, project defaults, so Full access). Arguments go as argv to `t3`, never a shell;
   messages go on stdin (`-`).
2. A hostname such as `t3-svc.automancer.uk` on the `estate-gateway` tunnel, added to the
   "estate-gateway (Executor)" Access app, as the hub cut-over's `hub-svc` step does.
3. An Executor app (or a Gandalf tool) holding the Access service token and the bearer.

BWS `AUT_T3_GANDALF_TOKEN` (project personal) holds the wrapper's bearer. It is a random value, not a
T3 session, so it never expires and T3 never asks for approval. The chair wires it after Waseem's trial.

## Sign-ins

Antigravity is signed in with Waseem's Google account (checked 28 Oct 2026 22:35: status
authenticated, a Gemini 3.8 Flash thread answered). If it signs out: Settings → Providers →
Antigravity → **Sign in**, choose Google, finish in the browser.

## Environments

Each estate machine runs T3 as a background service published on the tailnet at
`https://<host>.taild6c90e.ts.net:3773` (Tailscale Serve to loopback). auto-vps and auto-vault: `~/.t3`, port 3773.
auto-hst1: `~/.t3`, port 3773. m6 and omarchy: `~/.t3-service`, port 3774, because a service in the desktop app's
`~/.t3` stops the app opening ("This T3 home is unavailable"); pass `--base-dir ~/.t3-service` to every `t3` command
for those. All run the same nightly as auto-vps. Record, open steps and rollback: automancer-ops
`docs/plans/environments-everywhere.md`; MacBook t13516, WasNewPC t13517.

An app adds a machine under Settings → Environments → Add environment with a pairing link made on that machine
(`t3 pair`). Agents on auto-vps reach another machine through a linked environment (`t3 environment list`), which needs
Settings → Labs → Linked environments on at both ends.

## Clients

Every client is the T3 desktop app paired to auto-vps (`t3 pair --label <device> --ttl 30m`, then the
pairing URL with `localhost` swapped for `automancer-vps.taild6c90e.ts.net` pasted into Settings →
Connections → Add environment). Live list: `t3 auth session list`. Paired: m6, mbp, wasnewpc,
omarchy (AUR `t3code-nightly-bin`; launched over SSH it needs `--ozone-platform=wayland` and
`WAYLAND_DISPLAY=wayland-1`).

## Updates and versions

auto-vps follows the **nightly** channel since 28 Oct 2026 22:05 (`t3 update --channel nightly --yes`),
for two features stable lacks: model hide/order/favourites stored on the server, so one choice applies
on every client, and linked environments (Settings → Labs). Clients should run the nightly desktop
app too; a stable client keeps its own model list. Before the switch, `~/.t3/userdata` was saved to
`/opt/automancer/var/scratch/t3-backup-20261028-2202/`. To go back: `t3 update --channel stable
--allow-downgrade --yes`.

The earlier 0.1.3 rollbacks (27 and 28 Oct) came from 0.1.3 binding `0.0.0.0` as a managed service
while Tailscale Serve holds the tailnet address on :3773 (`EADDRINUSE`). The drop-in
`~/.config/systemd/user/t3code.service.d/host.conf` sets `T3CODE_HOST=127.0.0.1`; with it the
nightly update started first time.
