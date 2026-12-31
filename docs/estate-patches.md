# Estate patches

What this fork carries on top of `router-for-me/CLIProxyAPI`, and why. At each upstream sync, drop what upstream now
covers, move what upstream relocated, and update this list in the same pull request
([estate-hub.md](estate-hub.md), "Upstream updates and m6 releases"). Started 15 Dec 2026 at the sync to upstream
`466d4c96b` (t35178), synced 25 Dec 2026 to `8dbe34fb5`, v8.1.37 (t44897), last synced 31 Dec 2026 to `7579374b5`, v8.1.44 (t47462); the 8 Dec sync (t33727) linked this file without adding it.

## Routing and accounts

- **Consume-first routing** (`routing.strategy: consume-first`): spend the account whose allowance resets soonest,
  by the shared pace law (t30857). Session affinity keeps a conversation on its account.
- **Pins and groups**: the `X-CPA-Account` header names an account or group; `pin_only` credentials serve pinned
  requests only (t8306). The Muse Code relay honours the header too (t20568).
- **Holds**: an account held in its auth JSON is skipped.
- **Per-model model_not_found stays per-model** (t46418): a `model_not_found` /
  `model_not_in_accessible_catalog` suspension cools only that model for 12h. It no longer
  overwrites the credential's status/message or aggregates to `unavailable=true` when it is the
  only recorded model state, so a healthy login is not reported `status=error` in
  `/v8/management/credentials/usage` and `/hub`. Credential-scoped failures still block the
  whole credential.
- **Paid-credits guard**: an account whose included allowance is used up is refused, so the hub never spends paid
  credits (#26). When all eligible logins are cooling down or spent, 429 cooldown errors and `Retry-After` report the
  earliest reopening among eligible logins (including spent ones, excluding `pin_only`, held, disabled, and
  unauthorized/expired logins, respecting both 5h and 7d windows and any longer cooldown past the window reset; t45231).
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
- **Management lockout** (`authenticate` in `internal/api/handlers/management/handler.go`): five wrong keys lock an
  address out for 30 minutes, as upstream; a request with no key is refused but no longer counts. Five keyless probes
  from m6's loopback had locked out the release's own check (t46261).
- **Management panel pin** (`internal/managementasset/updater.go`, `serveManagementControlPanel`): upstream's
  `/management.html` is served only at the pinned release's SHA-256, under a strict Content-Security-Policy; the
  latest-release auto-update and the unverified fallback page are gone (t39899).
- Pollers: Codex credit balance, Devin daily and weekly quota, Muse windows, Grok's weekly pool, Claude banked resets (`cedar_ember`).

## Credential safety

- **Codex rejected grant**: a forced refresh that finds only an already-rejected grant answers "sign in again"
  instead of returning the stale token. Upstream's planner covers it only when the grant has a known expiry.
- **Portable auth folder** (`internal/config/config_yaml.go`): a config save keeps `~` in `auth-dir`, so the config mirrored
  to a backup hub still points at that host's folder (#61, automancer-ops `docs/hub-failover.md`).

- **Request size limits** (t43303; [estate-hub.md](estate-hub.md), "Request size limits"): `max-request-body-bytes: 0`
  means 128 MiB here, not upstream's "no limit" (`EffectiveMaxRequestBodyBytes`); the zstd request decoder's window is
  bounded by it (`decodeZstdRequestBody`), Responses WebSocket messages are limited after decompression
  (`readLimitedWebsocketMessage`), and the two keyless OAuth callback routes take at most 64 KiB (`oauthCallbackBodyLimit`). Request JSON nested
  past 512 levels is refused where bodies are read (`JSONNestingTooDeep`, t45219; malformed JSON cannot hide its depth, t46272): keep new body readers on
  `ReadRequestBody` or `ReadPlainRequestBody`.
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
  under the same redaction (`ServeProtected`). Upstream's `?raw=true` read (f31bdc4f4) is loopback-only. All in `config_secret_redaction.go`.

## Provider behaviour

- Antigravity: the executor reads stored tokens with `AntigravityAccessToken` (request and 401-recovery paths), and
  the model-probe queue and signature-grant binding fall back to `accessToken`, so legacy records match upstream's
  readiness check (15 Dec 2026; upstream read only `access_token`); the `antigravity-keys` agy-only client key
  (`access.antigravity-keys`, t15617); the AICode probe publishes nothing after its
  login changed or went away.
- Antigravity: new logins on every path (command line, management, `BeginBrowserLogin`) use the Consumer client,
  through `antigravity.IssueUnifiedLogins = false`. Upstream (v8.1.x) issues Unified ones, which a build before that
  support refreshes with the wrong client. Credentials already marked unified still refresh as Unified. Set it to
  true, or drop this patch, once no hub can run or roll back to a build older than this merge (t44897).
  The flag covers our own logins only. A Unified record can still arrive through the exported Unified SDK calls, a
  stored browser session marked unified, an `OAuthClient` passed to `BuildAntigravityAuthWithTier`, a credential
  upload, a file placed in the auth folder or a metadata patch: do not use or import one until then.
- Antigravity: stale explicit aliases whose source model is absent from the credential's catalog no longer block
  synthesizing or routing a live bare Gemini family (t47027; publication half ported into
  `sdk/cliproxy/modelcatalog/publication/antigravity.go` at the v8.1.44 sync).
- OpenCode Go: a concurrency-limit 429 is a short retry, not quota (#90).
- OpenAI-compatible: content lists are flattened into `content` and `reasoning_content` (t29368).
- Devin: pre-header connection resets, and Envoy's 503 for one, retry on the same login; array `type` keywords in tool
  schemas are rewritten for Gemini models (t44796); quota signals are replaced whole.
- Claude logins: sign-in and expiry dates are kept (t43992), a re-login matches the stored identity (t43721), and only
  top-level auth files are listed, so a backup folder never shows as a second seat (t44809).
- One model at a time (`one-model-at-a-time`): a GPU host's group serves one model until its request ends.
- A known model with no serving login answers 503 naming the login that is missing.
- Model list: an interceptor cannot add back models the client key may not see (`keepCatalogIDs`).

## Catalogs

- `estate/devin_models.json` (`models.devin-catalog`): upstream's Devin catalog without paid variants. Limits follow
  upstream since 25 Dec 2026, when they matched the Devin CLI. `TestEstateDevinCatalog` lists the omitted ones.
- The general catalog follows upstream (`models.catalog: ""`) since 15 Dec 2026. The fork copy
  (`estate/models.json`) was deleted then; `estate/README.md` says how to bring one back for a model upstream lacks.

## CI and docs

- `.github/workflows/estate-ci.yml` is the fork's only CI; upstream's workflows are disabled on the fork (t10411).
  Job timeout is the stuck-job floor, 20 minutes; `main` requires `build-and-test`; a govulncheck job (t38202)
  (15 Dec 2026).
- `/hub` carries a strict Content-Security-Policy, since the page holds a hub key (t38202).
- `scripts/estate-build.sh` builds both release candidates (15 Dec 2026).
- `docs/estate-hub.md`, `docs/estate-hub-plan.md`, `docs/t3-code.md`, this file.

## Dropped at the 31 Dec 2026 sync (v8.1.44, t47462)

- **Claude request header indexing backport** (`cf5070862`): now in upstream as `b76f0ac03`.
- **Ineffective-refresh backoff** (`ineffectiveRefreshDelay` in `conductor_refresh.go`, t25903): now in upstream as
  `91168178b` (`expiryRefreshDue` across `NextTokenRefresh`, `CredentialCheck`, Codex outer/SIWC, and Home refresh
  plans). `conductor_ineffective_refresh_test.go` checks the scheduling contract on upstream's code and stays.
- **Local `nocopy_invariant_test.go` entry for `sdk/cliproxy/session/identity.go`**: now in upstream as `c3f69e849`.

## Dropped at the 25 Dec 2026 sync

- **Shared hub credential authority** (`internal/hubauth`, `cmd/hub-native`, `cmd/hub-preflight`, `RunHubRefresh`,
  `GuardHubTransport` and their seams, about 7,000 lines): retired on 4 Nov 2026 (automancer-ops `docs/questions/hub-direct.md`), used by no
  host. Files it only wrapped are back to upstream's text, which removed 7 of 22 merge conflicts.
- **Claude Opus and Sonnet 5.6 support** (`withMissingClaudeBuiltins`, the catalog entries, the request helpers): upstream
  has it in 9f425eddf, 0a50e3490, bdf1abd31 and 9163c0f07, and both catalog URLs list the models. Our
  `claude_56_test.go` files pass on upstream's code and stay.
- **Devin output limits**: upstream's 3802d4961 and 5329abc59.

## Dropped at the 15 Dec 2026 sync

- Partial cherry-picks of upstream's Persistent mode (PR #102): the merge brings the same commits.
- `estate/models.json` and `TestEstateCatalogCarriesGPT63Astra`.

## Test changes against upstream

- `internal/runtime/executor/estate_review_regression_test.go`: the reviews' refresh findings (15 Dec 2026).
- `internal/api/middleware/error_log_finalization_alloc_test.go`: a failure leaves only a summary here (25 Dec 2026).

- `internal/home` `TestEnsureClientsWaitsForPreviousTargetClose`: 10 s instead of 1 s to see `ensureClients`
  continue, which a loaded full-suite run missed (15 Dec 2026).

## Audit against upstream, 25 Dec 2026 (t44897)

Checked against upstream `8dbe34fb5` two ways: the remaining code difference, and our changed test files run on upstream's
own code. The first version of this section said 32 behaviours; that count was wrong.

- **28 local behaviours remain: 27 kept, 1 new** (the Consumer login default). Counted as the entries above, without the CI
  and docs ones and the general catalog. Each has local code that upstream lacks, read in the diff.
- Of our 81 changed test files, 39 do not compile on upstream because the code they call is not there, 16 have a failing
  test, 22 pass and 4 had nothing to run. Those that pass are extra tests of upstream behaviour, not proof of a patch.
- **Removed from this list because no local code was left (3), upstream does them:** the Responses WebSocket staying open
  when Codex disconnects, config reload after an atomic file replacement, and Antigravity TOS deactivation.
- **Dropped because upstream now does it (2):** the Opus and Sonnet 5.6 additions (9f425eddf, 0a50e3490, bdf1abd31,
  9163c0f07), and our own Devin output limits (3802d4961, 5329abc59). Our `TestClaude56*` tests pass on upstream's code.
- **Partly covered (1, kept):** the Devin model list. Upstream carries the limits; we still leave out the paid-only models.
- **Dropped because we retired it (1):** the shared hub credential authority, unused since 4 Nov 2026 (about 7,000 lines).
- The net difference from upstream fell from 287 files and 25,170 added lines to 226 files and 18,295.
- **Worth offering upstream** (nothing opened): Devin pre-header retry, Devin tool schemas for Gemini models, the legacy
  Antigravity token alias, the Codex rejected-grant answer, top-level-only auth listing, a default request size limit,
  and redaction of the raw config read.
