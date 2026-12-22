# Estate patches

What this fork carries on top of `router-for-me/CLIProxyAPI`, and why. At each upstream sync, drop what upstream now
covers, move what upstream relocated, and update this list in the same pull request
([estate-hub.md](estate-hub.md), "Upstream updates and m6 releases"). Started 15 Dec 2026 at the sync to upstream
`466d4c96b` (t35178); the 8 Dec sync (t33727) linked this file without adding it.

## Routing and accounts

- **Consume-first routing** (`routing.strategy: consume-first`): spend the account whose allowance resets soonest,
  by the shared pace law (t30857). Session affinity keeps a conversation on its account.
- **Pins and groups**: the `X-CPA-Account` header names an account or group; `pin_only` credentials serve pinned
  requests only (t8306).
- **Holds**: an account held in its auth JSON is skipped.
- **Paid-credits guard**: an account whose included allowance is used up is refused, so the hub never spends paid
  credits (#26).
- **Lane usage ledger**: `X-CPA-Lane` records token usage per estate lane, read per window.

- **Claude Code only** (`upstream.claude.non-claude-code-clients: serve|watch|refuse`): a gate at the top of
  the Claude executor's Execute, ExecuteStream and CountTokens refuses (or logs) Claude OAuth requests that the
  detector does not confirm as Claude Code ([estate-hub.md](estate-hub.md), "Claude subscriptions serve only
  Claude Code").

## Usage and the dashboard

- `/hub` dashboard and the provider usage refresher; `/v8/management/credentials/usage`.
- **Dashboard keys** (`internal/api/handlers/management/dashboard_token.go`): `/hub` trades the management key for a
  signed key that reaches only the page's four calls, and keeps only that in the browser (t39091). The check is
  in the management middleware; upstream's own panel still uses the management key.
- **Management panel pin** (`internal/managementasset/updater.go`, `serveManagementControlPanel`): upstream's
  `/management.html` is served only at the pinned release's SHA-256, under a strict Content-Security-Policy; the
  latest-release auto-update and the unverified fallback page are gone (t39899).
- Pollers: Codex credit balance, Devin daily and weekly quota, Muse windows, Grok's weekly pool, Claude banked resets (`cedar_ember`).

## Credential safety

- **Hub credential authority** (`internal/hubauth`, opt-in, not active on m6): `RunHubRefresh` at the top of the
  Claude, Codex, Antigravity, xAI, Meta and Devin refreshes; `GuardHubTransport` on every provider HTTP client.
  An authority-held login refreshes once and never retries or shares a refresh flight, keeps a rotated refresh token
  from a partial response, and returns that record with the error.
  - 15 Dec 2026: upstream moved those refreshes into `sdk/auth` (`codex_grant.go`, `claude_grant.go`,
    `xai_grant.go`, `meta_grant.go`, `antigravity_grant.go`). The once-only refresh, the partial receipts, and Meta's
    `subs_usage` record moved with them. Upstream's new `helps.NewMetaHTTPClient` lacked the transport guard;
    the fork adds it. Upstream also made these refreshes public. `sdk/auth.RefreshCredential` refuses an
    authority-held login, and `RefreshClaude`, `RefreshCodexOuter`, `RefreshCodexGrants`, `RefreshXAI` and
    `RefreshMeta` call `cliproxyauth.HubRefreshAllowed`, which passes such a login only inside the authority's own
    `RunHubRefresh` callback; otherwise a direct SDK call would rotate a one-use grant behind the authority.
    Upstream's Codex refresh claims a legacy grant in the refresh journal first. The hub path skips that journal
    (the coordinator keeps its own bookkeeping) and refuses a login that still carries an unresolved legacy claim.
  - 15 Dec 2026 (t38224): the Antigravity AICode background probe's refresh_token exchange now builds its client
    through `coreauth.GuardHubTransport` (`sdk/cliproxy/antigravity_models.go`), so a queued probe is refused at
    dispatch after the authority changes or stops. `TestAICodeProbeTokenExchangeFencedByHubAuthority` proves it.
- **Codex rejected grant**: a forced refresh that finds only an already-rejected grant answers "sign in again"
  instead of returning the stale token. Upstream's planner covers it only when the grant has a known expiry.
- **Ineffective-refresh backoff** by remaining validity (t25903).
- **Native-file failover**: config watching and the standby's credential mirror (#61, automancer-ops
  `docs/hub-failover.md`).

- **Request size limits** (t43303; [estate-hub.md](estate-hub.md), "Request size limits"): `max-request-body-bytes: 0`
  means 128 MiB here, not upstream's "no limit" (`EffectiveMaxRequestBodyBytes`); the zstd request decoder's window is
  bounded by it (`decodeZstdRequestBody`), Responses WebSocket messages are limited after decompression
  (`readLimitedWebsocketMessage`), and the two keyless OAuth callback routes take at most 64 KiB (`oauthCallbackBodyLimit`).
- **Private failure summaries** (t42378). When request logging is off, the middleware counts body bytes
  for connection reuse without copying them. The file logger retains only route, ID, timing and status.
  Model access logs omit query strings. Keep the opt-in detailed logging path separate during upstream syncs.
- **Request spool sweep and private request logs** (`internal/logging/request_logger_temp_sweep.go`): request-body
  spools an earlier process left mid-request are deleted (at start and every 5 minutes, after a 10-minute grace),
  and the request logger writes its folders 0700 and files 0600 (t40334; [estate-hub.md](estate-hub.md), "Request
  spools and error logs").
- **Stored tokens stay on the hub** (t40908; [estate-hub.md](estate-hub.md), "Stored tokens stay on the hub"):
  `DownloadAuthFile` (v0 `auth-files/download`, v8 `credentials/download`) answers only a loopback caller that no
  proxy forwarded and that is not the hub's own `api-call` (marker header); `APICall` substitutes `$TOKEN$` only into
  a credential header sent over https to the provider calls the panel makes (exact host and path prefix), with no
  cross-host redirect; `PatchAuthFileFields` refuses fields that steer a login (`type`, URLs, endpoints, hosts).
  All in `api_call_token_scope.go`. Upstream's api-call tests reach their httptest servers through a TestMain-only
  loopback allowance.
- **Config keys stay on the hub** (t41691; [estate-hub.md](estate-hub.md), "Config keys stay on the hub"): the
  management `Middleware` replaces every config key (client keys, provider API keys, secret headers) with a stable
  HMAC placeholder in responses to a non-loopback caller, restores placeholders on the config write routes only, and
  `persistLocked`, `saveConfigAndSnapshotLocked`, `PutConfigYAML` and `ConfigV8` refuse a remote write that sends a
  stored key to a new section or upstream origin, or into a field that does not hold keys, unless the caller sent
  the key itself. Plugin loading settings and plugin installs are loopback-only, and plugin fallback routes run
  under the same redaction (`ServeProtected`). All in `config_secret_redaction.go`.

## Provider behaviour

- Antigravity: the executor reads stored tokens with `AntigravityAccessToken` (request and 401-recovery paths), and
  the model-probe queue and signature-grant binding fall back to `accessToken`, so legacy records match upstream's
  readiness check (15 Dec 2026; upstream read only `access_token`); TOS deactivation kept, Muse
  Code pins (t20568); the `antigravity-keys` agy-only client key
  (`access.antigravity-keys`, t15617); a `TransportDecorator` on the model probe.
- OpenCode Go: a concurrency-limit 429 is a short retry, not quota (#90).
- OpenAI-compatible: content lists are flattened into `content` and `reasoning_content` (t29368).
- Devin: pre-header connection resets retry on the same login.
- Responses WebSocket: downstream stays open when upstream Codex disconnects; late interrupts after a terminal event
  are refused.
- Model list: an interceptor cannot add back models the client key may not see (`keepCatalogIDs`).

## Catalogs

- `estate/devin_models.json` (`models.devin-catalog`): upstream's Devin catalog without paid variants, with limits
  measured from the Devin CLI. `TestEstateDevinCatalog` lists the omitted ones.
- The general catalog follows upstream (`models.catalog: ""`) since 15 Dec 2026. The fork copy
  (`estate/models.json`) was deleted then; `estate/README.md` says how to bring one back for a model upstream lacks.

## CI and docs

- `.github/workflows/estate-ci.yml` is the fork's only CI; upstream's workflows are disabled on the fork (t10411).
  Job timeout is the stuck-job floor, 20 minutes; `main` requires `build-and-test`; a govulncheck job (t38202)
  (15 Dec 2026).
- `/hub` carries a strict Content-Security-Policy, since the page holds a hub key (t38202).
- `scripts/estate-build.sh` builds both release candidates (15 Dec 2026).
- `docs/estate-hub.md`, `docs/estate-hub-plan.md`, `docs/t3-code.md`, this file.

## Dropped at the 15 Dec 2026 sync

- Partial cherry-picks of upstream's Persistent mode (PR #102): the merge brings the same commits.
- `estate/models.json` and `TestEstateCatalogCarriesGPT63Astra`.

## Test changes against upstream

- `internal/runtime/executor/estate_review_regression_test.go` and `sdk/auth/refresh_registry_hub_test.go`: the
  the two reviews' refresh findings (15 Dec 2026).

- `internal/home` `TestEnsureClientsWaitsForPreviousTargetClose`: 10 s instead of 1 s to see `ensureClients`
  continue, which a loaded full-suite run missed (15 Dec 2026).
- `internal/hubauth` static routes: a forced refresh may be refused (upstream 4481f7901); it must still create no
  refresh intent.
