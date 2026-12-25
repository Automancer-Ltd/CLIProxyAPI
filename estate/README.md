# Estate model catalog

The general model catalog follows upstream again: `models.catalog` is `""` in the hub config since 15 Dec 2026, and
the fork copy `estate/models.json` was deleted (t35178). A stale copy is what broke GPT-6.3 Astra's Persistent mode:
it lacked the `thinking.modes` upstream had added. If upstream ever lacks a model the estate needs, copy upstream's
live `models.json` (`router-for-me/models` main) here, add the model, point `models.catalog` at its raw GitHub URL with
`hub-apply.py config`, add a test that keeps it a superset of upstream, and delete it again when upstream lists the
model. History of the old copy: 9 Nov (Muse Ember 1.0), 8 Dec (Muse Ember 1.1, t33722/t33727), 11 Dec (GPT-6.3
Astra, t35178), 15 Dec (refreshed to upstream, then retired).

`devin_models.json` is the Devin catalog the estate hubs load (`models.devin-catalog` points at this file's raw
GitHub URL). It tracks `router-for-me/models` main, `devin_models.json`, with estate limits and paid variants
excluded. Keep this source selected: an empty `devin-catalog` would restore paid variants on refresh.
Gemini Helium uses the upstream `gemini-helium` id, not an alias to Hydrogen.

- 24 Nov 2026 (t17486): added `swe-2-1` (Cognition released SWE-2.1 that day; Waseem: it replaces SWE-2 and is
  the first choice in its tier while free). Context 262,144 and output 65,536, efforts low/medium/high/xhigh/max,
  all from `devin models list --format json` on m6 (CLI 3000.14.30821). Text input only: image input is not
  confirmed. SWE-2.1 Lightning (`swe-2-1-*-lightning`, $5/$25 per million tokens on Pro) is left out on purpose so
  no lane reaches a paid variant.

- 8 Dec 2026 (t33727): refreshed to upstream's live Devin catalog at v8.1.18. Upstream now lists `swe-2-1` too, but
  this file keeps the limits measured from the Devin CLI (65,536 output, text input) rather than upstream's
  64,000 with image. Upstream's new paid variants `swe-2-1-lightning`, `swe-2-flash-lightning` and
  `nemotron-3-5-lightning` are left out, as SWE-2.1 Lightning was before; `TestEstateDevinCatalog` lists them.
  New here from upstream: `gpt-6-2-astra`, `gpt-6-2-sol`, `gemini-4-hydrogen`, `gemini-4-neon`.
- 15 Dec 2026 (t35178 upstream sync): upstream's embedded Devin catalog added `gpt-6-3-astra`, `ergo-1-0` and
  `swe-2-1-priority`. `devin models list` on m6 prices all three (High, Low and Med cost: $8/$40, $1/$3 and
  $0.50/$2.50 per million input/output tokens), so they stay out of this file like the Lightning variants;
  `TestEstateDevinCatalog` lists them. Adding one is a spending decision for Waseem.
- 25 Dec 2026 (t44897 upstream sync): refreshed to upstream's catalog, whose output limits and thinking levels now come
  from Devin's own model list. `devin models list` on m6 gives the same limits, so the old flat 64,000 cap is gone; `swe-2-1`
  stays text-only here. New upstream entries `claude-opus-5-6`, `claude-sonnet-5-6` and `deepseek-v4-1-flash-1214`
  are priced, so they stay out.
