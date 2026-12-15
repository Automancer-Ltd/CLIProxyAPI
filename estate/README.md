# Estate model catalog

`models.json` is the general model catalog every estate hub loads (`models.catalog` in the hub config points at
this file's raw GitHub URL). It is upstream's live catalog (`router-for-me/models` main) plus models upstream has
not listed yet. When upstream lists them, set `models.catalog` back to `""` so the hubs follow upstream again.

- 9 Nov 2026 (Fable): added `muse-ember-1.0` (Meta released it that day; Waseem: cheap work goes to Muse Ember).
  Context 1M, output 512K, inputs text/image/audio/video from Meta's model page; thinking levels copied from
  `muse-spark-1.3`, not confirmed.

- 8 Dec 2026 (t33722): refreshed to upstream's live catalog and added `muse-ember-1.1` (Meta released it 8 Dec
  16:05 UTC; Waseem: move the factory from 1.0 to 1.1). Copied from `muse-ember-1.0`, not confirmed. Hubs
  pointed at this file now serve it until upstream lists it; then set `models.catalog` back to `""`.
- 8 Dec 2026 (t33727): upstream sync to v8.1.18. Upstream's live catalog still lacks `muse-ember-1.1`, so
  `models.catalog` stays on this file. The fork's embedded catalog (`internal/registry/models/models.json`) now
  carries it too, so a hub that cannot reach GitHub at start still serves it.
- 11 Dec 2026 (t35178): added `gpt-6.3-astra` (OpenAI's flagship model, released 11 Dec 2026; Waseem asked for it
  served from the hub). Limits and thinking levels copied from `gpt-6.2-astra`: context 272,000, output 128,000,
  efforts low/medium/high/xhigh/max, text and image input. Upstream's live catalog does not list it yet; the
  embedded copy (`internal/registry/models/models.json`) carries it too, so a hub that cannot reach GitHub at
  start still serves it. `TestEstateCatalogCarriesGPT63Astra` keeps both copies in step.
- 15 Dec 2026: refreshed to upstream's live catalog, which now lists every model this file added (`gpt-6.3-astra`,
  `muse-ember-1.0`, `muse-ember-1.1`) and declares Codex work modes (`thinking.modes`). Codex 0.177 sends the
  Persistent mode as `reasoning.effort: "disabled"`; the hub only accepts it for a model whose catalog entry lists
  `persistent` in `modes`, so without this refresh Persistent failed with `level "disabled" not supported`. This
  file is now identical to upstream's, so `models.catalog` can go back to `""`.

`devin_models.json` is the Devin catalog the estate hubs load (`models.devin-catalog` points at this file's raw
GitHub URL). It is upstream's live Devin catalog (`router-for-me/models` main, `devin_models.json`) plus Devin
models upstream has not listed yet. A hub left on `devin-catalog: ""` refreshes from upstream every 3 hours and
drops anything only the embedded copy carries, so an estate addition must live here. When upstream lists the
model, set `models.devin-catalog` back to `""` and delete this file.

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
