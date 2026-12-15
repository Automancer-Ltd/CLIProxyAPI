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

## Usage and the dashboard

- `/hub` dashboard and the provider usage refresher; `/v8/management/credentials/usage`.
- Pollers: Codex credit balance, Devin daily and weekly quota, Muse windows, Grok's weekly pool, Mistral budget and
  Vibe allowance, Claude banked resets (`cedar_ember`), Qwen Cloud token plan naming.

## Credential safety

- **Hub credential authority** (`internal/hubauth`, opt-in, not active on m6): `RunHubRefresh` at the top of the
  Claude, Codex, Antigravity, xAI, Meta and Devin refreshes; `GuardHubTransport` on every provider HTTP client.
  An authority-held login refreshes once and never retries or shares a refresh flight, keeps a rotated refresh token
  from a partial response, and returns that record with the error.
  - 15 Dec 2026: upstream moved those refreshes into `sdk/auth` (`codex_grant.go`, `claude_grant.go`,
    `xai_grant.go`, `meta_grant.go`, `antigravity_grant.go`). The once-only refresh, the partial receipts, and Meta's
    `subs_usage` record moved with them. Upstream's new `helps.NewMetaHTTPClient` lacked the transport guard;
    the fork adds it.
- **Ineffective-refresh backoff** by remaining validity (t25903).
- **Native-file failover**: config watching and the standby's credential mirror (#61, automancer-ops
  `docs/hub-failover.md`).

## Provider behaviour

- Antigravity: TOS deactivation kept, Muse Code pins (t20568); the `antigravity-keys` agy-only client key
  (`access.antigravity-keys`, t15617); a `TransportDecorator` on the model probe.
- OpenCode Go: a concurrency-limit 429 is a short retry, not quota (#90).
- OpenAI-compatible: content lists are flattened into `content` and `reasoning_content` (t29368).
- Devin: pre-header connection resets retry on the same login.
- Mistral: payload filter and monthly budget window.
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
  Job timeout is the stuck-job floor, 20 minutes (15 Dec 2026).
- `scripts/estate-build.sh` builds both release candidates (15 Dec 2026).
- `docs/estate-hub.md`, `docs/estate-hub-plan.md`, `docs/t3-code.md`, this file.

## Dropped at the 15 Dec 2026 sync

- The fork's 401 for a forced refresh of an already-rejected Codex grant: upstream now refuses any rejected grant
  with "refresh token is invalid; sign-in required".
- Partial cherry-picks of upstream's Persistent mode (PR #102): the merge brings the same commits.
- `estate/models.json` and `TestEstateCatalogCarriesGPT63Astra`.

## Test changes against upstream

- `internal/home` `TestEnsureClientsWaitsForPreviousTargetClose`: 10 s instead of 1 s to see `ensureClients`
  continue, which a loaded full-suite run missed (15 Dec 2026).
- `internal/hubauth` static routes: a forced refresh may be refused (upstream 4481f7901); it must still create no
  refresh intent.
