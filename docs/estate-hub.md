# Estate hub: consume-first routing, holds and account pins

This fork adds three things on top of upstream CLIProxyAPI so one hub can replace per-machine
account switchers (cswap for Claude, cxswap for Codex):

- **`consume-first` routing**: spend the account whose allowance resets soonest.
- **Holds**: take one account out of every selection path until a set time, without a restart.
- **Account pins**: a client names the account (or group of accounts) it must use, and is refused
  with a clear error instead of being rotated elsewhere when that account cannot serve it.

## Upstream updates and m6 releases

Merge `router-for-me/CLIProxyAPI`'s `main` into a branch from this fork's `main`, then open the
pull request against **Automancer-Ltd/CLIProxyAPI**, base `main`. Keep a merge commit when landing
an upstream sync: squashing drops upstream's ancestry and makes the next sync repeat the same
history. Upstream's own pull requests still target `dev`.

Resolve conflicts without dropping consume-first routing, pins, holds, the paid-credits guard,
`/v8/management/credentials/usage`, or `/hub`. [estate-patches.md](estate-patches.md) lists every patch the fork
carries and why; at each sync, drop the ones upstream now covers and update that list. Keep it current: on
15 Dec 2026 upstream moved every grant refresh into `sdk/auth`, and the hub-authority rules had to follow them there
(the list says where each lives now). Two checks catch what a merge hides: every provider HTTP client builder in
`internal/runtime/executor/helps` must wrap its transport in `GuardHubTransport` (upstream's new Meta client did
not), and `TestEstateDevinCatalog` fails when upstream adds Devin models, which `devin models list` prices before
they go in. Enable `git config rerere.enabled true` before resolving, so a restarted merge replays your
resolutions. Run `go test ./...` with the toolchain in `go.mod`
on a fleet build host, and compile `./cmd/server`. Authentication changes take the independent
review route in the lane brief before merge.

When exporting source on Windows, use `git -c core.autocrlf=false archive` so raw JSON fixtures
keep their committed line endings. Boat shells can inherit `CAP_DAC_READ_SEARCH`, which defeats
permission-denial fixtures even for a non-root user. Run the tests with that capability dropped:
`setpriv --inh-caps=-dac_read_search --ambient-caps=-dac_read_search go test ./...`.

Build the deployed artifacts from the verified commit (the merged `main` commit, so the served revision matches
`main`) with one command. It refuses a dirty tree or a commit without the Codex refresh journal, downloads the
`go.mod` toolchain when the host has none (m6 has none), checks it against go.dev's published SHA256, and prints
both candidates' SHA256 lines:

```bash
scripts/estate-build.sh dist      # prints "candidates dist/<commit>-<time>-<pid>": cliproxyapi-darwin-arm64 (m6),
                                  # cliproxyapi-linux-amd64 (standbys) and SHA256SUMS; each run gets its own folder
```

The toolchain stays in `ESTATE_BUILD_CACHE` (default `$TMPDIR/estate-build`); run the tests with it as
`"$ESTATE_BUILD_CACHE/go<version>/go/bin/go" test ./...`, with `GOTOOLCHAIN=local`.

Before replacing the executable, record a baseline with estate-watch
`deploy.start({product: "estate-hub", host: "m6", commit: "<full sha>"})` and keep the returned run
id. It reads the served revision from `https://hub-svc.automancer.uk/revision`, which sits behind
Cloudflare Access and reports only the commit; no management key is involved. After the swap, call
`deploy.verify({run: "<run id>"})` and read its verdict with `deploy.get`. `deploy.recent({product:
"estate-hub"})` lists the retained runs.

Do not swap the binary by hand. Release it with the automancer-ops detached transaction
([hub-journal-release.md](https://github.com/Automancer-Ltd/automancer-ops/blob/main/docs/hub-journal-release.md)),
the one procedure for a hub binary. It replaces m6, auto-bee and auto-vps together, so a standby cannot refresh a
Codex grant whose outcome the old binary left unknown, and it rolls all three back if any step fails. A live,
primary-only swap is refused by `hub-apply.py` for that reason. The kit is installed in
`~/.local/share/hub-release` on all three hosts (19 Nov 2026, t20576); the auto-bee and auto-vps standby controllers
are the journal-aware ones.

1. Build both candidates from one commit with `scripts/estate-build.sh` (above).
2. Stage each at `~/.local/state/hub-release/candidate` on its host and take SHA256 from the local build bytes.
3. Fill the manifest and run `scripts/hub-release.py start` as that document's "Stage and start" says. While
   the transaction holds its release fence, `hub-apply.py` answers `busy` instead of starting a config reload, so
   it cannot read the restart as a failed reload. (The 18 Nov 2026 t20568 rollback came from a hand swap with no fence.)
4. Wait for `result` to report `ok`. `rolled_back` and `rollback_failed` leave the retained state described there.

The m6 service is `gui/$(id -u)/uk.automancer.hub`, executable `~/.local/hub/cliproxyapi`; the first spawn after a
replacement can fail with `OS_REASON_CODESIGNING` and launchd's KeepAlive retry has recovered it within seconds.
The standbys run `~/.local/hub-standby/cliproxyapi`. Before an outage relies on a new build, use the spare-port proof in
[ops hub-failover.md](https://github.com/Automancer-Ltd/automancer-ops/blob/main/docs/hub-failover.md#spare-port-proof-and-releases).
After `ok`, confirm all three `--version` lines name the same commit and read each guard's `hub-standby.service`
journal: a `primary config and credentials mirrored` line after the install means the commits matched.

Verify the running revision, `/healthz`, `/hub`, and the credential usage response. Compare
the account inventory before and after, and inspect poll errors. Executor's `hub-readonly.usage`
reads that inventory without exposing the management key. If direct SSH from a lane device
refuses its key, use that device's configured fleet transit route; never copy private keys.

On m6 the hub itself listens on `127.0.0.1:8317`, which Tailscale serves to the tailnet as
`https://waseems-mac-mini-m6.taild6c90e.ts.net:8317`. `127.0.0.1:8316` is `hub-forward`, which
passes every header through to that address. m6 has no Go toolchain and no BWS wrappers. To read a
management endpoint, run `bwrun K=AUT_HUB_MANAGEMENT_KEY` on auto-vps (`hc exec --on auto-vps`) and
send the key to the tailnet address on stdin (`curl -H @-`), never in argv.

Rollback: the transaction rolls back by itself on failure. After an `ok` release you want to undo, run a new
transaction with the previous revision's candidates; do not copy an old binary back by hand. The binary update does not require changing the
hub config or credential files.

## Config

```yaml
routing:
  strategy: "consume-first"
  session-affinity: true      # keep each conversation on its account (cache reuse)
  session-affinity-ttl: "1h"
```

`consume-first` also accepts `consumefirst` and `cf`. It is hot-reloaded like the other strategies.
Everything else (holds, groups, pins) lives in the auth JSON files or the request, not in the config.

Antigravity quota comes from the official `agy usage --json` command. The local CLI serves its signed-in account.
To read an additional account, sign the official CLI in on a separate trusted SSH host. Under
`routing.usage-refresh.antigravity-cli-hosts`, map the account's lowercase email to that host's SSH alias.
The hub uses the host's `~/.local/bin/agy` and checks `agy login --status` before and after each reading.
It calls each CLI at most once per 15 minutes for usage and reports unavailable when no matching session has a reading.
A Google Workspace (Gemini Team) seat, such as `hello@waseemilyas.uk` read on auto-bee, gets a successful reply with
empty buckets and "Contact your administrator for usage details": Google keeps no per-user figure for those seats
(google-antigravity/antigravity-cli issue 2628). The hub reports it as "Google reports no per-user usage for this
Workspace seat" in the error field and invents no percentage. The hub makes no direct Google quota call for Antigravity.

## OpenCode Go and the other API-key upstreams

OAuth subscriptions live as credential files under `~/.cli-proxy-api`. API-key subscriptions live
in `~/.local/hub/config.yaml` under `api-keys.openai-compatibility`, one group per service. The
OpenCode Go plan is the `opencode-go` group: `base-url: https://opencode.ai/zen/go/v1`, the group
header `x-opencode-session: estate-hub`, and one `api-key`. It serves these ids:

| Upstream model | Hub id |
| --- | --- |
| `omen-alpha` | `omen-alpha` |
| `kimi-k3.1-pro` | `kimi-k3.1-pro` |
| `glm-5.3` | `glm-5.3` (fallback tier, see below) |
| `glm-5.3-flash` | `glm-5.3-flash` (fallback tier) and `glm-5.3-flash-oc` |
| `deepseek-v4.1-flash` | `deepseek-v4.1-flash` |
| `beam-free` | `beam-free` |

One hub id can map to more than one upstream: model entries with the same alias in different
API-key groups form a priority pool. The group with the higher `priority` serves while its
credential is ready; a refusal cools that credential and the next tier serves the same id. The
free OpenCode Zen tier (`opencode-zen-free`, `priority: -10`) backs `deepseek-v4.1-flash` this way.

The Z.AI GLM Coding Plan (`zai` group, `priority: 10` over OpenCode Go for the GLM ids, t14543)
expired and was removed on 15 Dec 2026 at Waseem's request: its quota endpoint answered "no
coding plan", and nothing had asked for a GLM id since at least 13 Dec. `glm-5.3` and
`glm-5.3-flash` are served by `opencode-go` alone now; `glm-5.4` was Z.AI-only and is gone.

Priority governs new bindings and failover, not existing sessions. With session affinity on
(the hub's default), a conversation that fell back to a lower tier stays bound to it until the
binding expires (`session-affinity-ttl`, 1h), a failure rebinds it, or a new conversation starts.

`glm-5.3-flash-oc` remains the explicit OpenCode-only copy for times the estate wants OpenCode Go
directly. A hub id must not contain a slash when a harness prefixes it
with a provider name: `opencode run -m <provider>/<id>` splits at the slash, so an id like
`opencode-go/glm-5.3-flash` reaches opencode as a model it cannot resolve. Keep hub ids
slash-free. The `opencode-go` models spend the OpenCode Go plan's own allowance; `beam-free` is
free and mechanical-only in the routing table.

The Qwen Cloud token plan (the `qwencloud` group, `deepseek-v4.1-flash-1017`), the CommandCode plan and the Z.AI
GLM Coding Plan are all retired (Waseem, 16 Dec 2026, t39210). None has a group in m6's config, in the
auto-bee or auto-vps standby mirrors, or in the usage refresher; see [Retired subscriptions](#retired-subscriptions-t39210).
Qwen models that remain are the independent local ones (`local/qwen3.8-27b`, `local/qwen3.8-flash-next`).

**Gemini 4 routes** (Waseem, 18 Nov 2026, t20570). Argon is retired outright: `oauth.excluded-models.antigravity`
on m6 lists `gemini-4-argon*`, and every Argon alias is gone. Carbon is the premium route (high), Neon the medium
route and Hydrogen the cheap route (both medium); none runs at xhigh by default. Antigravity names Hydrogen and
Neon only by their ceiling (`gemini-4-hydrogen-xhigh`, `gemini-4-neon-xhigh`; Carbon tops out at `-high`), but the
level comes from the request: Hydrogen used 600, 1,851 and 5,482 reasoning tokens at low, medium and xhigh for one
question. agy sends the plain names, so the aliases map `gemini-4-hydrogen` and `gemini-4-neon` to those ids. Neon
reached the hub through upstream's live catalogue (router-for-me/models) on 18 Nov 23:42 UTC; agy 1.5.11 does not
list it, so its lane uses `--model gemini-api://gemini-4-neon --effort medium`. The hub-apply registry check uses
the general client key, which cannot see Antigravity ids: name a non-Antigravity id there and probe Antigravity ids
with agy's key.

To check which credential serves an id, read
`GET /v8/management/credentials/models?name=openai-compatibility:<group>:<id>` for each group
(the management key applies; send it on stdin, never argv), and make one cold completion (no
session headers) against the id: the selection log line in `~/Library/Logs/hub.log` names the
credential that took it. Within a pool it is the priority tier that decides, not consume-first,
so a missing `priority` silently hands an id to whichever group's allowance resets sooner.

Native-file failover and its migration/rollback are documented in
[ops hub-failover.md](https://github.com/Automancer-Ltd/automancer-ops/blob/main/docs/hub-failover.md).
The one-shot `go run ./cmd/hub-native -config <shared config> -output <new directory>` exporter
runs only after both old provider processes are disabled and stopped, on their last owner's host.
It recovers that host's local spool and emits a manifest with active, held, quarantined and disabled
counts, without account identities. Shared rollback is safe only before the first native refresh;
afterward fix forward or reauthenticate. Preserve current native files and all old snapshots.

The config watcher watches the containing directory, so both atomic replacement and later
in-place edits reload without a restart. Confirm `config file changed, reloading` in
`~/Library/Logs/hub.log`, then verify the changed setting or model registry. Shared
`hub-authority` mode deliberately disables this watcher; use the coordinated restart procedure
until native-file mode is installed. A healthy HTTP response alone does not prove a reload.

## Devin catalogue: SWE-2.1 (t17486)

Devin models reach the hub through the Devin catalogue, which a hub on `models.devin-catalog: ""` reads
from upstream (`router-for-me/models`) at start and every 3 hours, replacing the copy embedded in the
binary. SWE-2.1 (released 24 Nov 2026) is not in upstream's catalogue yet, so the estate serves
`estate/devin_models.json` (upstream plus `swe-2-1`) by pointing `models.devin-catalog` at its raw
GitHub URL; see [estate/README.md](../estate/README.md). The resolver needs no change: `devin/swe-2-1`
at `medium` becomes Devin's `swe-2-1-medium`, and with no effort it defaults to `swe-2-1-high`, as for
SWE-2. SWE-2.1 Lightning is paid on the Pro plan and is not in the catalogue.

The catalogue source is hot-reloaded with the config, so switching it needs no binary swap or restart:
edit the `models:` block in place, confirm `config file changed, reloading` in `~/Library/Logs/hub.log`,
then `GET /v1/models` lists `devin/swe-2-1`. Undo by setting `devin-catalog: ""` again.

## Claude subscriptions serve only Claude Code

Waseem's rule (26 Oct 2026): a Claude subscription is used only through Claude Code. Anthropic permits
subscription sign-in only for Claude Code and its own apps, so a cloaked request from another client
risks the account. `upstream.claude.non-claude-code-clients` enforces it for Claude OAuth credentials:

- `serve` (the default): today's behaviour; other clients are cloaked as Claude Code.
- `watch`: serve, and log each request that is not from Claude Code at warn level, as
  `claude-code-only: would refuse ...` with its claimed `user_agent`, `x_app`, `entrypoint`, the
  detection signals, `path`, `client_ip`, `model` and `source_format`.
- `refuse`: answer 403 ("Claude subscriptions on this hub serve only Claude Code ...") before any
  translation or upstream call. The error is request-scoped: no credential cools down and rotation stops.

A request counts as Claude Code (`helps.IsClaudeCodeClient`) when the existing detector confirms it, or
when it sends `X-App: cli` (or `cli-bg`), a `claude-cli/<version> (external, <entrypoint>)` User-Agent of
any version, and one Claude Code marker: the `claude-code-20250219` beta, a `metadata.user_id`, or
`X-Claude-Code-Session-Id`. The detector's version window and measured helper profiles are not used for
identity, because a Claude Code update would otherwise be refused on every request.

The refusal is its own error type: operator `request-scoped-errors` rules never apply to it, and it is not
recorded against the credential (no failure count, cooldown or persist), like the Antigravity rejection.

Limits:
- The gate reads only what the client sends. It stops honest misconfiguration, such as another harness
  pointed at the hub. A client that deliberately imitates Claude Code's headers and body passes, and does not
  appear in the `watch` log.
- A model id served by both a Claude OAuth credential and another provider is refused or served depending on
  which credential the scheduler picks first. On m6 the Claude model ids are served only by Claude OAuth.
- `HttpRequest` (the usage refresher and management calls) is not gated; it carries no client traffic.

Run `watch` first and check the log holds no real Claude Code before switching to `refuse`. The setting
hot-reloads with the config, and `serve` rolls it back.

## Antigravity is agy's alone (t15617)

Waseem's Antigravity allowance is spent only by agy (decision 2.5 B). agy runs in API-key mode
(`GOOGLE_GEMINI_BASE_URL` at the hub, settings `modelProvider: gemini`) with its own client key,
listed under `access.antigravity-keys`:

```yaml
access:
  api-keys:
    - "<the existing client key>"
  antigravity-keys:
    - "<agy's key>"      # accepted like an api-keys entry; do not repeat it there
```

Each client key gets a provider-access role once, when it authenticates, from the same config
snapshot that accepted it. The request carries that role for its whole life, so a config reload
mid-request cannot widen it, and a key removed from the list is refused rather than turned into
an ordinary key. While the list has any key:

- **A paired key reaches Antigravity only.** Every listing (`/v1/models`, `/v1/models/<id>`,
  `/v1beta/models` and its single-model read, the Claude, Codex, Grok and Home catalogs) shows it
  only models Antigravity serves. A request for a model Antigravity does not serve is refused with
  403 `model_not_allowed` ("this API key reaches Antigravity only ..."). A model Claude and
  Antigravity both serve goes to Antigravity, never a Claude account.
- **Every other key never reaches Antigravity.** Models only Antigravity serves are not listed
  for it, and a request for one is refused with 403 `model_not_allowed` ("model ... is served
  only to the Antigravity client key"). A model another provider also serves goes to that
  provider.
- **A request with no role fails closed.** Internal callers, management calls and
  `VerifyInference` (the management "test this credential" call) carry no client key, so they
  never reach Antigravity while the list has a key. Verifying an Antigravity credential then
  answers 403; empty the list for that check, or verify through agy.

One check at the attempt boundary enforces the role: every upstream attempt passes it, whatever
picked the credential (native routing, Home dispatch and its credits path, session-affinity
bindings, retries, websocket, plugin executors, count-tokens, `HttpRequest`). A refusal there is
request-scoped, so it never cools the credential down. Selection applies the same role first, so
a client sees a clean 403 instead of a failed attempt. Catalogs filter on the provider that serves
each model, in the registry's own snapshot, before any id rewrite (the Claude catalog renames
non-Claude ids), and again after interceptors, recomputing `first_id`/`last_id`. A catalog that
cannot be read under a restricted role is served empty. An empty or missing list turns all of
this off. The list is hot-reloaded with the rest of the config, and keys are never logged. Tests:
`go test ./sdk/cliproxy/auth -run TestAntigravityPairing`, `./sdk/api/handlers -run
TestModelCatalogsFollowAntigravityPairing`, `./internal/access/config_access`, `./internal/api -run
TestAuthMiddlewareCarriesProviderAccess`, `./internal/pluginhost -run AntigravityPairing`.

Home is not enabled on m6 (the live config has no `home` section, read 5 Nov 2026); its paths are
guarded anyway.

Exhaustion never falls back elsewhere: a paired key cannot reach Claude or any other provider, so
a spent Antigravity pool answers with Antigravity's own error. Whether a spent pool may be
refilled from paid credits is the separate `oauth.providers.antigravity.antigravity-credits`
setting, which this pairing does not change.

agy names its models without effort and sends the effort in the request
(`generationConfig.thinkingConfig.thinkingLevel`, `LOW`/`MEDIUM`/`HIGH`; captured from agy 1.5.1
on 5 Nov 2026). It also sends a side request for `gemini-3.1-flash-lite-preview`. Antigravity's
hub ids carry `-high` but take the effort from the request, so aliases are all agy needs:

```yaml
oauth:
  model-alias:
    antigravity:
      - {name: gemini-3.8-flash-high, alias: gemini-3.8-flash, fork: true}
      - {name: gemini-4-carbon-high, alias: gemini-4-carbon, fork: true}
      - {name: gemini-4-hydrogen-xhigh, alias: gemini-4-hydrogen, fork: true}
      - {name: gemini-4-neon-xhigh, alias: gemini-4-neon, fork: true}
      - {name: gemini-3.1-flash-lite, alias: gemini-3.1-flash-lite-preview, fork: true}
```

**The third-party pool is retired** (Waseem, 19 Dec 2026, t40988; hub side t42450, 21 Dec 2026). Antigravity's
"Claude and GPT models" pool is no longer spent: `oauth.excluded-models.antigravity` on m6 lists `claude-*` and
`gpt-*` beside `gemini-4-argon*`, so agy's key lists no Claude or GPT id and a request for one (for example
`claude-sonnet-5-5-high`) answers 400 `model_not_found`. Gemini ids are unchanged. The usage refresher no longer
reports that pool's windows. Do not alias a Claude or GPT id onto Antigravity. Rollback: restore
`~/.local/hub/config.yaml.pre-hub-apply-20261221T165314Z-78880` on m6 through `hub-apply.py config` (that backup
predates the Stencil group too, so re-add it afterwards if it should stay).

agy reaches a model it does not list through its bare custom-model form, with no host in it:

```sh
GEMINI_API_KEY=<agy's key> GOOGLE_GEMINI_BASE_URL=<hub base URL> \
  agy --settings '{"modelProvider":"gemini"}' --model gemini-api://gemini-4-neon --effort medium
```

agy sends that to `<base>/v1beta/models/gemini-4-neon:streamGenerateContent?alt=sse` with `thinkingLevel: MEDIUM`
(the form was captured 5 Nov 2026). Do not put a host in the form: `gemini-api://<host:port>/models/<id>` is sent
as model `<host:port>/models/<id>`.
`modelProvider: gemini` can live in agy's `~/.gemini/antigravity-cli/settings.json`; the custom
model must be passed with `--model` (a `model` setting is ignored for it), and `--effort` works only
on the command line.

## Local models: one model at a time

An OpenAI-compatible group with `one-model-at-a-time: true` serves one upstream model at a time:
while a request for one model is in flight on the group, an attempt for a different model is
refused with 503 ("local serves one model at a time and is busy with ..."). Attempts for the
same upstream model pass, whatever alias they used. The GPU host swaps models in and out of
memory, so a second model would evict the first mid-answer (Waseem, 5 Nov 2026). The gate holds
only the group actually picked for the attempt, from the attempt boundary until the answer ends
(a stream until it is drained, also after an error or panic). Its refusal is request-scoped, so
it never cools the credential down and another group serving the same alias can still take the
request. Two groups that each set it are gated separately. Token counts are not gated. Test: `go
test ./sdk/cliproxy/auth -run TestOneModelAtATime`.

Decision 2.2 A routes the hub straight to the GPU PC over the tailnet. Before it, the `local`
group's `base-url` was `http://automancer-vps:8100/v1`, a Caddy router on auto-vps that forwards
to `https://omarchy.taild6c90e.ts.net` (Linux boot) then `https://wasnewpc.taild6c90e.ts.net`
(Windows boot) of the same PC. Proposed group (not applied; the gateway key is unchanged):

```diff
   openai-compatibility:
     - name: local
-      base-url: http://automancer-vps:8100/v1
+      base-url: https://wasnewpc.taild6c90e.ts.net/v1
+      one-model-at-a-time: true
       models:
-        - name: gemma-26b
-          alias: local/gemma-26b
         - name: qwen3.8-27b
           alias: local/qwen3.8-27b
         - name: qwen3.8-flash-next
           alias: local/qwen3.8-flash-next
-        - name: lfm2.5-8b-a1b
-          alias: local/lfm2.5-8b-a1b
       keys:
         - api-key: <unchanged>
+    - name: local-omarchy
+      base-url: https://omarchy.taild6c90e.ts.net/v1
+      one-model-at-a-time: true
+      models:
+        - name: qwen3.8-27b
+          alias: local/qwen3.8-27b
+        - name: qwen3.8-flash-next
+          alias: local/qwen3.8-flash-next
+      keys:
+        - api-key: <the same key>
```

The two groups share the aliases, so whichever boot is up serves them. `gemma-26b` is dropped:
m6's `hub.log` (back to 26 Oct 2026) has no request for it. `lfm2.5-8b-a1b` is not on the gateway. The gateway refuses new
work with 503 `gateway_desk_busy` while Waseem is using the PC, including `/v1/models`; its open
`GET /status/models` lists the catalogue at any time.

### Rotating the OpenCode Go key

`AUT_OPENCODE_GO_API_KEY` in BWS is the estate's source of truth for the key. The hub keeps its
own copy in the config, so a rotation must update both; updating BWS alone does not change what
`allowances` reads.

1. Create the new key on opencode.ai and put it in BWS as `AUT_OPENCODE_GO_API_KEY`. Keep it out
   of chat, notes, logs and command arguments.
2. On m6, back up the config:
   `cp -p ~/.local/hub/config.yaml ~/.local/hub/config.yaml.pre-<change>-$(date -u +%Y%m%dT%H%M%SZ)`.
3. Replace the `api-key` under the `opencode-go` group only. Leave the base URL, the
   `x-opencode-session` header and the model list alone.
4. Check that the file parses, then let the watcher reload it (or restart with
   `launchctl kickstart -k gui/$(id -u)/uk.automancer.hub`).
5. Read `/healthz`, `/hub` and `/v1/models`, and make one short completion against one of the
   ids. The usage refresher reads `GET opencode.ai/zen/go/v1/usage` with the same key, so a wrong
   key shows as a poll error on `/hub`.
6. Rollback: restore the backup, reload, and repeat the health and usage reads.

## How consume-first ranks accounts

The proxy already records the quota headers each account returned on its last response
(Claude `anthropic-ratelimit-unified-*`, Codex `x-codex-primary-*` / `x-codex-secondary-*`).
Among the accounts that can serve the request right now (not cooling down after a 429, not
disabled, not held, matching any pin), it picks the first by:

1. **Not spent before spent.** An account is spent when any observed window (5-hour, daily or weekly) is
   at 95% or more. Spent accounts are still used as a last resort until a window reaches 100%;
   then the paid-credits guard (below) removes them.
2. **Known reset before unknown.** The rank uses the account's longest window: weekly for Claude
   (`7d`), and for Codex whichever of primary/secondary has the longer `window-minutes`.
3. **Soonest weekly reset first.** That allowance is the one about to be lost.
4. **Least used, then credential ID** as tie-breaks.

A reset is **unknown** when the account has not returned quota headers since the hub started,
when its weekly window has already reset since it was observed, or when the window has not
started (0% used and the reset is a whole window away, which providers report as a moving
placeholder). Unknown accounts rank after every account with a known reset.

**When a provider has no reset data** (Gemini, Antigravity, API-key credentials, or any account
before its first response), every candidate is unknown and the order falls back to credential ID,
which is the same order as `fill-first`. Priority tiers (`priority` in the auth JSON) still apply
first, exactly as for the other strategies.

**Session affinity** wraps the strategy unchanged: a conversation that is bound to an account
stays on it while that account is available, even if another account now ranks higher. It moves
only when its account starts cooling down, is held, disabled, or excluded by a pin.

### Differences from cxswap / cswap

- Same ordering rule (viable first, soonest weekly reset, unknown last, most headroom), same 95%
  spent line and the same "window not started" rule.
- No 5-minute reset margin: the hub chooses per new conversation, not by moving a shared pointer,
  so there is nothing to ping-pong.
- Spent accounts are a last resort rather than refused, up to 100%; past that the paid-credits
  guard refuses them.
- Usage comes from the hub's own traffic and, when the usage refresher is on, from the providers'
  usage endpoints for idle accounts (see below). Without the refresher the snapshot is in memory
  only, so after a restart each account is "unknown" until it serves a request.
- Codex per-model "additional" limits (for example Spark) are not ranked on.

## Usage refresher

Quota headers only arrive while an account serves traffic. The refresher asks each provider's usage
endpoint for accounts that are idle, and keeps the last reading across restarts:

```yaml
routing:
  usage-refresh:
    interval: "10m"   # empty or 0 turns it off (the default)
    providers: []     # claude, codex, kimi, xai, antigravity, meta,
                      # opencode-go, fireworks, stencil; empty means all of them
```

- An account is polled when its last poll is older than `interval` and, for Claude and Codex, it has
  not returned quota headers within `interval` either. A Codex or Claude account that keeps serving traffic is
  still polled once an hour, because its banked resets only come from the poll. Disabled accounts are
  also polled for visibility; polling never enables them for requests. Muse is polled at most every
  three hours whatever the interval: Meta locks out a login that is polled often.
- API keys from the config file (`openai-compatibility`) are polled when their `base-url` points at
  a service with a usage endpoint: `opencode.ai/zen/go` (`opencode-go`), `api.fireworks.ai` (`fireworks`, the
  Nexus plan) and `cloud.stencil.so` (`stencil`, the omp pass). The retired DeepSeek direct,
  CommandCode, Z.AI, Qwen Cloud and Mistral hosts have no probe (t39210, t40997, t41007). The name
  given to the entry does not matter. Any other API key, including Claude, Codex and Gemini keys,
  is not polled.
- A failed poll is retried after `interval`, not sooner. The dashboard shows the error.
- A Claude or Codex login whose usage read is refused with HTTP 401 is refreshed once and read again:
  a provider can refuse an access token before it expires, and an idle login is otherwise not
  refreshed until it nears expiry. If the refresh itself is refused (`invalid_grant` or 401), the
  login is marked `unauthorized`, as a refused refresh on a request would mark it (t10411).
- Claude and Codex readings are stored as the same quota headers their responses carry, so
  consume-first ranks idle accounts on them. A poll never replaces newer headers from traffic.
  Devin readings are stored as the daily and weekly signals its executor records, so a Devin
  window at 95% is spent and one at 100% is held out by the paid-credits guard, as for Claude and
  Codex (t15619). A window Devin reports without a reset time is ignored. Each reading replaces
  the previous Devin observation whole, so an old reset never pairs with a new percentage, and it
  reaches the routing scheduler at once.
- The plan is read fresh on every poll. Devin reports the plan of the current billing period:
  on 5 Nov 2026 it still said "Max" with the period ending 10 Nov 2026 18:24 UTC, after Waseem
  downgraded to Pro, so the downgrade shows from then.
- The last reading of every account is written to `<auth-dir>/usage-snapshot.cache` (not `.json`,
  so the watcher never loads it as a credential). It holds figures only, no tokens. After a
  restart it is read back, so the router order is known immediately. The Postgres store clears
  the auth directory at startup, so there the snapshot does not survive a restart.
- The interval and provider list are read on every one-minute tick, so a config reload applies
  without a restart.

| Provider | Endpoint (as CodexBar reads it) | What it reports |
|---|---|---|
| Claude | `GET api.anthropic.com/api/oauth/usage`, `anthropic-beta: oauth-2025-04-20` | 5-hour and weekly utilization (percent) and resets; Opus, Sonnet and model-scoped weekly limits (for example "Fable only") |
| Codex | `GET chatgpt.com/backend-api/wham/usage`, `ChatGPT-Account-Id` | plan, 5-hour and weekly used percent, window length, reset; per-model additional limits; the credit balance (`credits`) as `usage.balance` |
| Claude banked resets | the Claude usage read itself, `GET api.anthropic.com/api/oauth/usage?cedar_ember=1&skip_spend=1`, with the Claude Code user agent from `upstream.claude.header-defaults` (a built-in version when empty; an old one answers `ineligible_reason: cli_version`) | one banked reset per remaining reset (`resets_left`) of each `cedar_ember.grants[]` entry, with its `id`, `label`, `ends_at`, `usable_now` and `unavailable_reason`, so the usage door lists and checks Claude resets from this reading instead of calling the endpoint itself (t40457). A failed read keeps the last list |
| Codex banked resets | `GET chatgpt.com/backend-api/wham/rate-limit-reset-credits`, same headers plus `OpenAI-Beta: codex-1` | each available banked reset and its expiry. A failed read keeps the last list |
| Kimi | `GET api.kimi.com/coding/v1/usages` | membership level (plan); 5-hour, weekly and monthly pools as used ratios, or the older used/limit counts |
| Grok (`xai`) | `GET cli-chat-proxy.grok.com/v1/billing?format=credits`, `x-xai-token-auth: xai-grok-cli` | subscription tier; credit used percent for the billing period and its end |
| Antigravity | the official `agy usage --json` only (see [Config](#config)); no Google API call | remaining fraction and reset of the Gemini pool's 5-hour and weekly buckets. The retired Claude and GPT pool is skipped; a Workspace seat reports that Google gives no per-user figure |
| Devin | `POST server.codeium.com/exa.seat_management_pb.SeatManagementService/GetUserStatus` with the CLI login's session token (the call the Devin executor makes; CodexBar instead reads app.devin.ai with a browser session) | plan; daily and weekly remaining percent and resets. These replace the windows the executor records |
| Muse (`meta`) | `POST api.meta.ai/muse-code/key` with the device (`dca:`) token in the Authorization header, an empty body, `x-api-version: 1.0.0` and the current Muse user agent | tier name; short window and weekly used percent and resets, from `subs_usage`. The key this call mints is discarded. A body that repeats the token, or the old `muse-code/1.0.2` user agent, returns the plan with `subs_usage` left out (t29199) |
| OpenCode Go (API key) | `GET opencode.ai/zen/go/v1/usage` | rolling 5-hour, weekly and monthly used percent and resets |
| Fireworks Nexus (`fireworks`, API key) | with the group's own key as Bearer: `GET api.fireworks.ai/v1/accounts` (account id), `/v1/accounts/<a>/users` (user id), then `/v1/accounts/<a>/users/<u>/nexusPlanUsage`, the private call Fireworks' own Nexus desktop app reads. The ids are cached, so a steady poll is one call | the monthly window (length from its start and end, reset at its end) and the rolling 5-hour window, as used percent. No plan name |
| Stencil omp pass (`stencil`, API key) | `GET cloud.stencil.so/v1/usage`, `Authorization: Bearer <sk-omp- key>`, with the hub's `CLIProxyAPI/<version>` user agent (Cloudflare there refuses Python-urllib's with error 1010) | plan name; rolling 5-hour and weekly windows as `usedFraction` × 100, with their `resetsAt` |

**omp pass: shown, never routed** (Waseem, 21 Dec 2026, t42450). Waseem's Stencil Cloud omp pass (Pro) appears in
Subscriptions, but no traffic goes through it. It is the `stencil` group in m6's `api-keys.openai-compatibility`, with
`base-url: https://cloud.stencil.so/v1`, its key (BWS `AUT_STENCIL_OMP_PASS_API_KEY`) and `models: []`. A group with
no models registers no model id, so it is in no catalogue, no consume-first candidate list and no pin match: a request
for `stencil` answers 400 `model_not_found`, and `X-CPA-Account: stencil` answers 400 `account_not_found`. It is
deliberately not `disabled`, held or pin-only, because the Tracker's allowances read treats those as unusable and greys
the row out. Never add a model to it. `go test ./sdk/cliproxy -run TestOpenAICompatGroupWithoutModelsServesNothing`
covers the rule. It went in with hub-apply run `20261221T165314Z-78880` (with the Antigravity exclusions above);
rollback: restore `~/.local/hub/config.yaml.pre-hub-apply-20261221T165314Z-78880` through `hub-apply.py config`. The
standbys' `mirror-current/config.yaml` follow m6 on the next mirror pass.

## Dashboard

The hub serves its own dashboard at **`/hub`** (for example
`https://<hub>:8317/hub`). It asks for the management key once, trades it for a **dashboard key**
and keeps only that in the browser's local storage (below). It is one HTML file embedded in the
binary, with no build step, and it is turned off with the stock panel
(`management.disable-control-panel: true`) or when the management API is off.

### Dashboard keys

The management key can download every stored credential (OAuth refresh tokens included) and rewrite
the config, so the browser never keeps it (t39091). On sign-in the page sends it once to
`POST /v8/management/dashboard/key` and stores the dashboard key that comes back. A dashboard key
reaches exactly the four calls the page makes, and every other management route answers 403:

| Call | Body fields a dashboard key may send |
| --- | --- |
| `GET /v8/management/credentials/usage` | (none) |
| `PATCH /v8/management/credentials/fields` | `name`, `hold_until`, `note`, `group` |
| `PATCH /v8/management/credentials/status` | `name`, `disabled` |
| `POST /v8/management/dashboard/key` (renew) | (none) |

So it can read allowances and hold, release, disable, enable, rename or regroup an account, but it
cannot download or list credentials, read the config or logs, set a proxy, priority, pin or
`allow_credits`, or reach any `/v0` or plugin route. `go test ./internal/api -run
TestHubDashboardKeyReachesOnlyDashboardCalls` walks every registered management route (194 on
16 Dec 2026) and fails if a dashboard key reaches any other; add a route to `dashboardRoutes` in
`internal/api/handlers/management/dashboard_token.go` only for a call the page itself makes.

- **Form.** `cpad1.<expiry and nonce>.<HMAC-SHA256>`, signed with a key derived from the stored
  (bcrypt-hashed) management key, or `MANAGEMENT_PASSWORD` when no key is configured. The hub stores
  nothing, so keys survive restarts and releases. The non-HTTP management check (the Redis queue
  protocol) refuses them.
- **Lifetime.** 30 days from the last renewal. The page renews its key whenever it opens and every
  6 hours while open, so it lapses only after 30 days unused; then the page asks for the management key again.
- **Sign every dashboard out:** change the management key. Every dashboard key stops working at
  once. Keep the key hashed in the config file (the hub writes it hashed at start); a plaintext key
  that cannot be written back is re-hashed on every load, which also signs dashboards out.
- **Earlier browsers.** A page that stored the management key before this change trades it for a
  dashboard key on its next visit and deletes it.
- **Rollback.** Releasing the previous binary restores the old page, which asks for the management
  key again; nothing on disk changes.

The page is also served under a strict Content-Security-Policy (t38202): only its one inline
`<script>` runs, allowed by a SHA-256 hash the server computes from the embedded file at start; it
may fetch only from the hub itself (`connect-src 'self'`); and no other site may frame it
(`frame-ancestors 'none'`, `X-Frame-Options: DENY`). Markup that slips into the page (an account
name that escapes `esc()`, say) cannot run code or send the key elsewhere. Keep the page to one
`<script>` block with listeners attached in it: an inline `on...=` handler or a second script block
is blocked by the browser, and `go test ./internal/api -run TestHubDashboardContentSecurityPolicy`
fails on either.

The page is one list, phone first, in the order consume-first spends (Waseem, 28 Oct 2026: "one
table, shown graphically, with proper logos for each service, showing a bar, allowance left, in
spend-first order, resets shown alongside ... closer to what sysdash shows"). Above it is only the
title and the time of the last refresh: the table's order already says what is spent next.

Each row is one plan: the provider's logo, the plan's name, a smooth bar of the weekly
allowance left (or the longest window when there is no weekly one), and under it a thin bar for the
tightest other window, usually the 5-hour one. A bar's colour runs smoothly with what is left, on
sysdash's bands: green from 70% left, amber at 40%, red at 15% or less. On the right are the percent left (a USD balance for prepaid API keys) and
the time to the reset, with the exact time on hover. Tags mark **Next** (the router's next account
for a provider with several), **Spent**, **Held**, **Cooling**, **Poll failed** and **N banked**
(Codex banked resets; amber with the first expiry when it is within three days). Antigravity is one
row per model pool, as `allowances` shows it.

The order across all providers is consume-first's: usable rows by soonest reset, then rows with no
reset, then spent rows (any window at 95% or more used, showing when they are back), then held,
cooling and disabled rows at the bottom. Routing priorities apply within a provider and do not
move its rows ahead of other providers on the page. The **Next** tag respects those priorities and
excludes accounts reserved for pinned requests.

Tapping a row opens each window with its reset and pace, then plan, login, balance, banked resets,
groups, cooldowns, recent requests and the age of the figures, then the actions: hold (1 hour,
5 hours, 1 day or until its weekly reset), release, disable or enable, and set its name (`note`) and
groups, through the management API calls below. Config-file API keys are shown but are edited in the
config. The pace line is CodexBar's arithmetic: the window is assumed to keep being spent at its
average rate so far ("12 spare, lasts to reset", "5 over, runs out in 17h 30m"). The page refreshes
every 30 seconds while it is visible and keeps open rows open. Logos are lobe-icons (MIT) inlined in
the page; a provider without one gets its initial.

A hold takes an account out of every routing path (all strategies, pinned or not) until a time:

```json
{ "hold_until": "2026-10-28T09:00:00Z" }
```

Set it in the account's auth JSON (the file watcher picks it up), or live through the management API:

```bash
curl -X PATCH "$HUB/v8/management/credentials/fields" \
  -H "Authorization: Bearer $MANAGEMENT_KEY" -H "Content-Type: application/json" \
  -d '{"name": "<auth file name>", "hold_until": "2026-10-28T09:00:00Z"}'
```

Clear it with `"hold_until": null` (or any time in the past). The value must be RFC3339; a value
that does not parse is ignored. For an open-ended hold use the existing `disabled` flag
(`PATCH /v8/management/credentials/status` with `{"name": "...", "disabled": true}`).

### Management panel pin

Upstream's own panel (`/management.html`, from router-for-me/Cli-Proxy-API-Management-Center) runs
with the full management key. Until t39899 the hub installed every new upstream release within
minutes and without review: seven between 24 Nov and 16 Dec 2026. A compromised release would have
run with that key on any browser that opened it.

The hub now serves one reviewed release, pinned in
`internal/managementasset/updater.go` (`PinnedPanelTag`, `PinnedPanelSHA256`; v1.29.8 since
17 Dec 2026):

- It serves `management.html` only when the file's SHA-256 is the pin. A missing or different file
  is replaced from the pinned tag's release asset (`releases/download/<tag>/management.html` in
  `management.panel-github-repository`). If that download does not match, the page answers 503 and
  the hub log names both hashes. The unverified fallback download (`cpamc.router-for.me`) is gone.
- The periodic updater only puts the pinned file back. It makes no network call while the file
  matches.
- The page carries a Content-Security-Policy. Only its own inline script runs (by hash), it can
  fetch and open sockets only to this hub, it loads nothing from other sites, and it cannot be
  framed. So an injected script cannot send the key or a credential elsewhere. This also means the
  panel manages only the hub that serves it.

To adopt a newer panel, open a pull request that moves the tag and its SHA-256 (the release's
asset `digest` from `gh api repos/router-for-me/Cli-Proxy-API-Management-Center/releases/tags/<tag>`).
Before merging, load it on a test hub and check that the console shows no Content-Security-Policy
violations. If you roll back to a hub built before t39899, upstream auto-updates come back.

## Request spools and error logs

With `observability.logs.request-log: false`, the file logger writes a short summary for each failure.
It records the registered route pattern, request ID, timestamp, duration and status, including an error
reported after streaming starts. Match the ID to the access log. Model access logs omit query strings.
The request logger does not spool the input or save headers, prompts, responses, upstream attempts,
WebSocket transcripts or error text in this mode. Enabling detailed logging affects new requests only.

With `request-log: true`, detailed logs and temporary files can contain whole conversations, code and tool
output. Keep this off for normal use. Existing files stay private and rotate as before. The newest
`error-logs-max-files` error files are kept when a summary is written (zero disables cleanup).
On m6 the directory is `~/.local/hub/auths-native/logs`.

A stopped process can leave a detailed request spool behind. The following protections apply in both modes.

- The hub sweeps its logs directory at start and every 5 minutes, and deletes `request-log-parts-*` folders and
  `request-body-*.tmp` / `response-body-*.tmp` files that were last changed before it started and more than
  10 minutes ago (`internal/logging/request_logger_temp_sweep.go`). Its own live requests' spools are never
  touched, however long they run. The grace period protects a second hub process sharing the folder. The hub
  log says `removed N request spool(s) (B bytes) left by an earlier process`.
- Everything the request logger writes is private to the hub's user: the logs folder and spool folders are
  created 0700, spools and request and error logs 0600 (upstream used 0755 and 0644). Files written before
  this change keep their mode until they rotate out.

## Request size limits

One hub serves the whole estate, so one request must not be able to exhaust its memory. Until 22 Dec 2026 (t43303)
nothing bounded a request body: on a test hub a single 1 GB `POST` to an OAuth callback, with no key, killed a hub
capped at 3 GB, and a 67-byte body (zstd inside zstd) sent with a client key took it from 82 MB to 2.7 GB.

- **128 MiB per request.** `server.max-request-body-bytes: 0` (the live setting, and the default) now means the
  built-in `DefaultMaxRequestBodyBytes`, four times Anthropic's own 32 MB limit. It counts the body as sent and again after
  zstd or gzip decoding, and each Responses WebSocket message after decompression. A larger request answers 413; a
  larger WebSocket message closes with code 1009. Set a positive number to change the limit, or a negative one to
  remove it. The setting hot-reloads.
- **64 KiB for the OAuth callbacks** (`POST /v0/management/oauth-callback`, `POST /v8/management/oauth/callback`),
  the only routes that read a body without a key. The setting above cannot raise this.

The limit is per request, not in total: refusing one oversized compressed body still costs about 270 MB for a moment,
so many at once from a client that holds a key can still use a lot of memory.

`go test ./internal/api -run 'DefaultBodyLimit|OAuthCallbackBodies|MaxRequestBody'` covers these rules.

## Stored tokens stay on the hub

The management key can do almost anything to the hub, but since 19 Dec 2026 (t40908) it cannot take a stored login
away from it. Before, anyone holding the key on the tailnet could download every auth file, refresh tokens included,
and keep using those accounts after the key was changed. They could also have the hub send an account's access token
to a host of their choosing through `api-call`, or have `api-call` fetch the download route from the hub itself. A test
hub with two dummy logins gave all 5 of their tokens to such a caller in 16 different calls; the same probe now gets
none.

- **Credential export is local.** `GET /v8/management/credentials/download` (and the v0 `auth-files/download`)
  answers only a caller on the hub's own host: a loopback connection with no `X-Forwarded-For`, `X-Real-IP`,
  `Forwarded` or `Tailscale-User-Login` header, and not one of the hub's own `api-call` requests (every call
  without `$TOKEN$` carries `X-Cpa-Management-Api-Call`; calls with a token can reach only fixed provider hosts). Through Tailscale serve (every tailnet caller on m6, the stock panel's download
  button included) it answers 403 and sends nothing. To copy a login, copy the file on the host, or run `curl`
  against `http://127.0.0.1:8317` there.
- **`$TOKEN$` goes only to the calls the panel makes.** `api-call` substitutes it only when all of these hold;
  otherwise it answers 403 before it reads the token or sends anything:
  - the URL is `https` and matches one of the provider's calls in `apiCallTokenRoutes`
    (`internal/api/handlers/management/api_call_token_scope.go`): an exact host and path prefix, such as Claude's
    `api.anthropic.com/api/oauth/usage` or Codex's `chatgpt.com/backend-api/wham/`. A config API-key credential may
    also call any path on its own `base_url` host or its provider's hosts, since that key is in the config already. A file login's `base_url` widens
    nothing. Paths with `..` segments are refused. Hosts that could mint a lasting credential with the token (a
    Google service-account key, a GitHub SSH key, a Claude or Meta API key) are deliberately not on the list, so the
    stock panel's Meta quota call to `api.meta.ai/muse-code/key` answers 403. Vertex has no routes: a file Vertex
    login's `$TOKEN$` calls answer 403;
  - `$TOKEN$` sits in an `Authorization`, `X-Api-Key`, `X-Goog-Api-Key` or `Api-Key` header, which services read
    and do not store. In a body or any other header a provider could save it where someone else can read it. The one
    exception is Devin's seat check at `server.codeium.com`, which reads its key from the body, as the stock panel
    sends it;
  - a `Host` header, if given, names the same host, and a redirect to another host is not followed (the caller gets
    the redirect response).

  Calls without `$TOKEN$` are unchanged. The panel's quota pages and the estate usage door's Claude and Codex calls
  (usage, profile, credits, grant resets) all fit. A new quota page that needs another call answers 403 until that
  call is added to the table in a pull request. Never add one that creates a key or a login.
- **A login cannot be pointed elsewhere.** `PATCH /v8/management/credentials/fields` (and v0 `auth-files/fields`)
  refuses, with 403, any field that decides where the login's tokens go: `type`, `provider`, `source`, a key ending
  in `url`, `uri` or `endpoint` (`base_url`, `token_endpoint`, ...), a host, domain, location or region (Vertex
  builds its host from `location`), including plurals and keys inside an object such as `headers.Host`. `proxy_url` is still allowed, since a proxy sees only the TLS tunnel. Edit such a field in
  the file on the host.

Holding the management key still lets a caller use, hold or replace accounts, so keep it as secret as before. What
changed is that rotating it now ends a leak of the OAuth logins, and since 20 Dec 2026 of the config's keys too (next
section).

`go test ./internal/api/handlers/management -run 'TokenScope|RefusesToken|SameHostRedirects|LocalOnly|SteersToken|ExportThrough'`
covers these rules.

## Config keys stay on the hub

Since 20 Dec 2026 (t41691) the management API shows a remote caller no key stored in the config: not the hub's client
keys (`access.api-keys`, `access.antigravity-keys`), not the upstream API keys (OpenCode Go, OpenCode Zen and every
other `api-keys` group), and not `server.github-token`, the Codex live ICE credentials or credential headers. Before, one `GET /v0/management/config` from the tailnet with the management key returned all 14
of m6's keys (9 client keys, 5 provider keys), and `PATCH /v0/management/openai-compatibility` could point a group's
`base-url` at another host, so the hub itself would send that group's key there on the next request. Either way a
leaked management key meant rotating every key in the estate; now changing the management key ends the leak.

- **Remote reads show placeholders.** Every management response to a caller that is not on the hub's own host (the
  same `isLoopbackClient` rule as credential export: Tailscale serve, `hub-forward` and every tailnet caller count as
  remote) has each stored key replaced, wherever it appears, also inside a longer string: config JSON and YAML (v0
  and v8), the key lists, usage keyed by key, error text, plugin management pages. A placeholder is the key's public
  prefix, then `redacted-` and 20 hex digits of an HMAC of the key, for example `sk-redacted-3f9a...` or
  `bl-<lane>-<host>-redacted-...`. The prefix is kept only when it is at most half the key and at least 20 characters
  follow it, so boat-lane still finds its own `bl-` lane keys by lane and host. The HMAC key is random and lives only
  in the hub process, so nobody can test guesses against a placeholder offline; placeholders change when the hub
  restarts. Values under 8 characters are not treated as keys. A remote `Range` header is ignored, so a download
  cannot split a key across two responses.
- **Writes take placeholders back.** On the config writes (`PUT /v0/management/config.yaml`, the v0 key lists
  `api-keys`, `*-api-key` and `openai-compatibility`, and v8 `/config`, `/config.yaml` and `/config/<path>`) a known
  placeholder in the body or query becomes its key again before the handler runs, so a client can read a list or the
  whole YAML, change something else and write it back, and `DELETE /api-keys?value=<placeholder>` removes that key.
  Text that looks like a placeholder but matches no stored key (an old management key, another hub) answers 409
  `stale_redacted_key` and saves nothing. Every other route keeps a placeholder as literal text; above all `api-call`,
  which would otherwise send a key to any address.
- **A hidden key stays where it was.** A remote config write is refused with 403 `hidden_key_destination`, and nothing
  is saved or changed in memory, when a stored key would end up somewhere it was not before: a different section, a
  different upstream URL (scheme, host, port and path of its `base-url`; over plain `http` also its proxy), or any
  field that does not hold keys (a header, a payload rule, a plugin's settings, a YAML alias, text glued to it with a
  YAML escape). This holds whether the write
  names the key by placeholder or leaves it out, as a `base-url`-only patch does. A caller that sends the key itself
  may move it, since it already knows the key; so may any caller on the hub's own host.
- **Plugins are set up on the host.** A plugin runs as native code inside the hub, and `plugins.store-auth` sends
  any environment variable to a matching registry, so a remote caller can neither change `plugins.enabled`, `dir`,
  `store-sources` or `store-auth` (403 `host_only_setting`) nor install a plugin from the store.

On the hub's own host nothing changed: `curl http://127.0.0.1:8317/v0/management/config.yaml` on m6 still returns the
file as it is, and the TUI and local tools still read and write real keys. To read a key, use BWS (for example
`AUT_OPENCODE_GO_API_KEY`) or the file on the host. The stock panel shows placeholders where it used to show keys; to
enter a new key, type the key itself.

`go test ./internal/api/handlers/management -run 'ConfigKey|HiddenConfigKey|StaleConfigKey|PublicSecretPrefix'`
covers these rules (`config_secret_redaction.go`).

## Paid-credits guard

Once an included window is used up, the provider keeps answering if the account can pay: a Codex
account with credits (a Team workspace's credits, a Pro account's credit balance) or a Claude
account with extra usage. Each such answer is billed. Waseem allows no paid fallback, so while
any observed window of an account reads **100% used and has not reset**, the hub routes nothing to
it: unpinned traffic goes to another account, and a pin is refused with 429, `Retry-After` set to
the reset, and the reason `included allowance used up until <reset> (paid credits refused)`.
Found on 29 Oct 2026, when Codex Team GDP served about 690 requests after its weekly window read
100% and its workspace credits then read 0 (t9765).

The figures are the quota headers the account last returned, or the usage refresher's poll. A
guarded account serves no traffic, so the refresher polls it every `interval`, and an early reset
(a redeemed banked reset) lifts the guard at the next poll.

**Undo, per account:** `"allow_credits": true` in the auth JSON, or live:

```bash
curl -X PATCH "$HUB/v8/management/credentials/fields" \
  -H "Authorization: Bearer $MANAGEMENT_KEY" -H "Content-Type: application/json" \
  -d '{"name": "<auth file name>", "allow_credits": true}'
```

Remove it again with `"allow_credits": null`. The credential listing shows `"allow_credits": true`
while it is set. Rolling back the whole guard means deploying the previous binary.

**Granted credit pools** (the ChatGPT Pro Codex credits, a Team workspace's credits) are already
paid for and expire. With the provider's own top-up off, the grant is its own cap, so a pool like
that is spent by setting `allow_credits` on the account (t10647): the guard above stops holding
it out at 100% and consume-first still spends every included window first. The credit balance
appears in the listing's `usage.balance` (`currency: "credits"`), which `allowances` prints.

**The hub cannot cap credit spend exactly.** It has no single point where every request's cost is
counted: a failed or cancelled stream, a turn on an open Codex websocket, and the many copies of an
account's state (scheduler snapshots, in-flight updates) each see a different figure. An attempt to
spend a granted credit pool down to a hub-side floor (`credits_floor`, Automancer-Ltd/CLIProxyAPI#37,
t10647) went through twelve independent review rounds, each finding another path that spent past
it. Put the hard cap at the provider (a prepaid balance with auto-reload off, or a credit grant that
cannot top itself up) and use the hub only to choose when to spend.

## Account pins

A client pins a request with one header:

```
X-CPA-Account: <account or group>
```

The value matches, case-insensitively, any of: the credential ID, its auth file name (with or
without `.json`), its label, its email, or one entry of its `group` field. Groups are a
comma-separated string in the auth JSON:

```json
{ "group": "personal,pro" }
```

**Pin-only accounts.** `"pin_only": true` in an account's auth JSON (or `PATCH
/v8/management/credentials/fields` with `{"name": "...", "pin_only": true}`, live) keeps it out of
unpinned routing entirely: no strategy, fallback or session binding of an unpinned request reaches
it, even when every other account is unusable. A pin that matches it is served as usual. Holds and
`disabled` still apply on top. This is cxswap's "disabled but `cxswap run` still works" seat
(Codex Team GDP on the estate hub). The credential listing shows `"pin_only": true`.

With a pin, only matching accounts are considered (consume-first still orders them). The hub
refuses the request immediately, without trying another account, when:

| Situation | Status | Error code |
|---|---|---|
| No account matches the pin for this model | 400 | `account_not_found` |
| Every matching account is held or at its limit | 429 with `Retry-After` (soonest return) | `account_unavailable` |
| Every matching account is disabled or otherwise unusable | 503 | `account_unavailable` |

The message names the pin and the reason, for example
`account "team" cannot serve model "claude-opus-4-1": held until 2026-10-28T09:00:00Z`.
The header is read by the hub only; it is never forwarded upstream.

Client examples:

- Claude Code: `ANTHROPIC_CUSTOM_HEADERS="X-CPA-Account: personal"` in the `env` block of
  `~/.claude/settings.json` or the process environment (the `cswap run <slot>` equivalent).
- Codex: in `~/.codex/config.toml`, under `[model_providers.cliproxy]`, add
  `http_headers = { "X-CPA-Account" = "pro" }` (the `cxswap run <slot>` equivalent).

## Codex image generation (`image_gen`)

Codex (0.166 and later) offers its built-in `image_gen` tool only when its provider is OpenAI
itself, sets `requires_openai_auth`, or sends an `x-openai-actor-authorization` header. The hub's
`cliproxy` provider is none of these, so without the header Codex never offers the tool and
`codex-imagegen` fails with "the built-in image_gen tool isn't available in this session" (t10301).
Every client's provider block therefore carries the header; its value is not checked:

```toml
[model_providers.cliproxy]
name = "Estate hub"
base_url = "http://127.0.0.1:8316/v1"
wire_api = "responses"
http_headers = { "x-openai-actor-authorization" = "estate-hub" }
requires_openai_auth = false
supports_websockets = true
experimental_bearer_token = "..."
```

With a pin, add `"X-CPA-Account"` to the same `http_headers` table. The tool then posts to the
hub's `/v1/images/generations` and `/v1/images/edits` (model `gpt-image-2`), which the hub serves
from a Codex subscription account like any other request. No local Codex login is needed. The hub
copies only named headers upstream, so this one never reaches OpenAI.

## Usage per lane

The hub keeps the tokens each estate lane spends, so the tracker can show cost per finished item
by route (t10833). A client names its lane in an `X-CPA-Lane` header, for example `ln-1a2b3c4d`.
The hub reads the header into the request's usage record and never sends it upstream. Requests
without the header, or with a value that is not a short name (letters, digits, `.`, `_`, `:`, `-`,
at most 64 characters), are not kept.

- Claude Code: `ANTHROPIC_CUSTOM_HEADERS="X-CPA-Lane: ln-1a2b3c4d"` in the lane's environment.
  A second header goes on its own line in the same variable (for example a pin).
- Codex: under `[model_providers.cliproxy]`, `env_http_headers = { "X-CPA-Lane" = "CPA_LANE" }`
  sends the value of the `CPA_LANE` environment variable when it is set.

The ledger holds one bucket per UTC hour, lane, provider and model: `requests`, `failed`, and the
token counts `input_tokens` (uncached input), `cache_read_tokens`, `cache_write_tokens`,
`output_tokens` (without reasoning), `reasoning_tokens`, `unclassified_tokens` (a provider whose
split is unknown) and `total_tokens`. These buckets do not overlap, so they can be priced. It is
saved every minute and at shutdown to `<auth-dir>/lane-usage.cache` and keeps 100 days.

`GET /v8/management/observability/usage/lanes?since=&until=&lane=` (management key) reads it.
`since` and `until` are RFC 3339 times or Unix milliseconds (default: the last 24 hours); `lane`
may repeat or hold a comma-separated list (default: every lane). An hour counts when it starts in
[`since` rounded down to the hour, `until`). The answer is `{since, until, lanes: [{lane,
first_hour, last_hour, requests, failed, <token counts>, models: [{provider, model, requests,
failed, <token counts>}]}]}`, the latest lane first. The hub knows models, not Dispatcher routes:
the tracker joins each lane to its route.

## Reading the state (for a dashboard)

`GET /v8/management/credentials/usage` is the dashboard's single source: `strategy`,
`usage_refresh`, and `accounts`, which holds every credential file entry (as below) plus the
config-file API keys (`source: "config"`), each with `cooldowns` and `usage`.

`GET /v8/management/credentials` (management key required) returns one entry per account with:

- `id`, `name`, `label`, `email`, `provider`, `priority`
- `disabled`, `status`, `unavailable`, `next_retry_after` (cooldown end)
- `hold_until` and `group` when set
- `quota.observed_at` and `quota.signals`: the raw quota headers from the last response
- `consume_first`: the figures the router ranks on, so a dashboard can show the same order:
  `reset_at` (omitted when unknown), `used_percent` (highest live window), `spent`
- `usage`: `windows` (each `used_percent`, `window_minutes`, `reset_at`, and a `label` for
  extra windows), `plan`, `fetched_at` and the last poll `error`. Claude and Codex main windows
  come from the live quota headers; the rest from the last refresher poll. `balance` (`left`,
  `total` when known, `currency`) for a Codex account that holds credits
  (`currency: "credits"`); `banked_resets` (each `expires_at`, and for Claude its grant's `id`, `label`, `usable_now` and `unavailable_reason`) for Codex and Claude

`consume_first.reset_at` is the account's main-window reset (a window with no future reset counts as
unused, reset one window length away); `used_percent` stays the highest live window, and `spent`
means a window at or above 98% with a future reset. The router's own order within a priority tier
is the shared pace law (Waseem, 1 Dec 2026, t30845; the Tracker's `mainWindow` and `betterReading`):
not `spent`, then a known main window, then under pace (used is 0, or below the share of the window
already gone) before on or over pace, then soonest main reset, then least used, then `id`.

## Retired subscriptions (t39210)

CommandCode, the Z.AI GLM Coding Plan (`zai`) and the Qwen Cloud token plan (`qwencloud`) ended and were retired on
16 Dec 2026 (Waseem, optchat:208907). `qwencloud` left m6's config between 13 Dec 00:29Z and 14 Dec 19:55Z (the backups either side of that span differ) and
`zai` on 15 Dec 21:01Z (hub-apply run `20261215T210157Z-77700`); no CommandCode group remained in any kept backup. Independent models stay:
`opencode-go` (including its `glm-5.3` and `glm-5.3-flash`), `local/qwen3.8-*`, Devin's `devin/*` ids. Mistral and the
DeepSeek direct API followed on 19 Dec (t40997 and t41007, see below).

- **Source of truth:** m6 `~/.local/hub/config.yaml`, changed only through `hub-apply.py config` (backup and automatic
  rollback). The standbys hold no config of their own in native mode: `~/.local/hub-standby/mirror-current/config.yaml`
  is a rsync copy of m6's, so a sync after a retirement carries the removal. Nothing restores an old config; a restore
  is always the `config.yaml.pre-hub-apply-<stamp>` backup that run wrote.
- **Code:** the usage refresher no longer maps `commandcode.ai`, `api.z.ai` or `open.bigmodel.cn` hosts to a probe, and
  the parsers are deleted. A leftover config group for those hosts is therefore never polled, and
  `TestUsageKindMatchesAPIKeysByBaseURL` asserts it. `/hub` no longer carries their logos or names.
- **Stale files:** auto-vps `~/.local/hub-standby/` still held ten pre-native `config*.yaml` copies (9 Nov) with a
  `zai` group; no unit reads them. They moved, not deleted, to `retired-t39210-20261216T165446Z/` (mode 700).
- **Rollback:** move those files back (`mv -n retired-t39210-*/* .`), or for m6 restore a
  `config.yaml.pre-hub-apply-*` backup through `hub-apply.py config`. m6's old backups keep the dead keys; they are
  rollback evidence, not routes.
- **Client model lists (t39208):** harnesses do not read the hub's catalogue. Each host keeps its own hand-written list
  of hub ids, and nothing regenerates it, so removing a hub group leaves dead client aliases that fail with HTTP 400.
  The lists are in `~/.config/opencode/opencode.json` (`.jsonc` on auto-vps), `~/.omp/agent/models.json` and
  `models.yml`, `~/.pi/agent/models.json`, and on auto-vps T3's `~/.config/t3-hub/{opencode,pi}/` and the
  `hiddenModels` lists in `~/.t3/userdata/settings.json`. They exist on m6, omarchy, mbp, auto-vps and WasNewPC. On
  16 Dec, t39208 removed `commandcode/deepseek-v4.1-flash` and `commandcode/glm-5.3-flash` from 15 of those files,
  with a `.bak-t39208-20261216T170153Z` copy beside each one. WasNewPC was offline, and t39230 covers it. T3
  rebuilds `~/.t3/caches/pi-hub.json` from its config on its own 5-minute provider refresh, with no restart. When a
  group is retired, prune these lists in the same change.
- **Mistral (t40997, 19 Dec 2026):** Waseem brought the 23 Dec retirement forward (optchat:218442). At 15:12Z the
  `mistral` and `mistral-vibe` provider groups and the `mistral-*` payload filter left m6's `config.yaml` through
  `hub-apply.py config` (run `20261219T151156Z-64523`, 145 to 142 model ids, sessions untouched). The usage refresher
  no longer maps `api.mistral.ai` to a probe. Both standbys' `mirror-current/config.yaml` match m6's byte for byte
  and hold no Mistral text. Credentials stay in the vault; the Mistral account and billing were not touched.
  **Rollback:** restore `~/.local/hub/config.yaml.pre-hub-apply-20261219T151156Z-64523` on m6 through `hub-apply.py
  config` (a copy is also in `~/.local/hub/retired-t40997-20261219T151136Z/`, mode 700); the standbys follow on the
  next mirror pass. A restore only helps while the Mistral account is live (it expires 23 Dec).
- **DeepSeek direct API (19 Dec 2026, t41007):** Waseem retired the direct API (optchat:218581). At 15:19Z the
  `deepseek` `openai-compatibility` group (`base-url: https://api.deepseek.com`, alias `deepseek-flash`) left m6's
  `config.yaml` through `hub-apply.py config` (run `20261219T151949Z-73324`, outcome ok, 141 ids settled; sessions
  untouched). Read-back at 15:20Z: `deepseek-flash` answers HTTP 400 `model_not_found`, while `deepseek-v4.1-flash`
  (OpenCode Go) answers HTTP 200. Both standbys' `mirror-current/config.yaml` match m6's byte for byte and hold no
  `api.deepseek.com`. The usage refresher no longer maps `api.deepseek.com` to a probe and `parseDeepSeekBalance` is
  deleted; `/hub` no longer carries its logo or name. DeepSeek models stay reached through OpenCode Go
  (`deepseek-v4.1-flash`), OpenCode Zen free and Devin. The BWS key stays in the vault: no revocation, no account
  deletion, no spend. **Rollback:** restore `~/.local/hub/config.yaml.pre-hub-apply-20261219T151949Z-73324` on m6
  through `hub-apply.py config` (a copy is also in `~/.local/hub/retire-deepseek-20261219/config.yaml.before`, mode
  600); the standbys follow on the next mirror pass. Revert the code PR to restore the probe and dashboard entry.
