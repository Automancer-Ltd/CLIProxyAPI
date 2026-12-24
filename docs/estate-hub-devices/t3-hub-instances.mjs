// Ensure the same seven T3 Code harnesses on every estate machine (docs/t3-code.md, t44816).
// Idempotent. Never prints a key. Run on the T3 host.
//
// Check first, with no keys and no write:
//   node docs/estate-hub-devices/t3-hub-instances.mjs --dry-run
//
// Apply (never restarts T3, never changes a Claude or Codex instance):
//   T3_TOKEN=$(t3 auth session issue --label t3-harness-parity --ttl 15m \
//       --scope settings:write --scope providers:manage --scope orchestration:read \
//       --token-only 2>/dev/null | grep -E '^[A-Za-z0-9._~+/=-]{40,}$') \
//     bwrun AGYKEY=AUT_HUB_AGY_KEY -- node docs/estate-hub-devices/t3-hub-instances.mjs
// then revoke that session (`t3 auth session list`, `t3 auth session revoke <id>`).
//
// On a host with existing live Claude/Codex hub instances (auto-vps: claude-hub, codex-hub),
// they are left untouched because this script merges over the live providerInstances map (t14159).
// On a host using the built-in Claude and Codex instances (m6, mbp, omarchy, auto-bee, auto-hst,
// auto-vault), they stay unlisted and enabled.
//
// Removed from the picker per Waseem's 24 Dec 2026 ruling: kimi-hub and grok are switched off
// (enabled: false) when present; their logins and CLI files are left untouched.
//
// Optional environment variables:
//   T3_SETTINGS  Path to settings.json (default: ~/.t3/userdata/settings.json)
//   T3_PORT      Loopback T3 port (default: 3773)
//   T3_TOKEN     Bearer token from `t3 auth session issue` (required without --dry-run)
//   AGYKEY       BWS AUT_HUB_AGY_KEY (required without --dry-run; NOT the general hub key)
import { copyFileSync, readFileSync } from 'node:fs';

const H = process.env.HOME;
const settingsPath = process.env.T3_SETTINGS ?? `${H}/.t3/userdata/settings.json`;
const { T3_TOKEN, AGYKEY } = process.env;
const dryRun = process.argv.includes('--dry-run');
if (!dryRun && (!T3_TOKEN || !AGYKEY)) throw new Error('need T3_TOKEN and AGYKEY in the environment');

const env = (name, value, sensitive = false) => ({ name, value, sensitive });

// The five non-built-in harnesses for parity across every machine (Claude and Codex are built-in
// or kept as existing claude-hub/codex-hub on auto-vps; never overwrite or disable them here).
const instances = {
  antigravity: {
    driver: 'antigravity',
    enabled: true,
    environment: [env('GOOGLE_GEMINI_BASE_URL', 'http://127.0.0.1:8316')],
    config: { authMethod: 'gemini-api-key', apiKey: AGYKEY ?? (dryRun ? '<dry-run>' : undefined) },
  },
  acpRegistry_devin: {
    driver: 'acpRegistry',
    displayName: 'Devin',
    enabled: true,
    config: {
      agentId: 'devin',
      distribution: 'auto',
      registryIconUrl: 'https://cdn.agentclientprotocol.com/registry/v1/latest/devin.svg',
    },
  },
  opencode: { driver: 'opencode', enabled: true },
  muse: { driver: 'muse', enabled: true },
  'pi-hub': { driver: 'pi', displayName: 'Pi (hub)', enabled: true },
};

// Waseem, 24 Dec 2026: Kimi leaves the picker; Grok is not in the seven. Disable only.
const disable = ['kimi-hub', 'grok'];

// T3 stores sensitive values redacted (empty value, valueRedacted true) and keeps the stored
// secret when an entry comes back that way, so live instances can be written back unchanged.
const live = JSON.parse(readFileSync(settingsPath, 'utf8'));
const map = live.providerInstances ?? {};
if (typeof map !== 'object' || Array.isArray(map)) {
  throw new Error('live providerInstances is not a map; refusing to write over it');
}
if (!live.providerInstances) {
  console.log('note: no providerInstances yet, so the write starts from an empty map');
}

const comparable = (v) => JSON.stringify(v, (k, x) => {
  if (x && typeof x === 'object' && !Array.isArray(x)) {
    if ('sensitive' in x && 'name' in x) {
      return { name: x.name, sensitive: x.sensitive, value: x.sensitive ? null : x.value };
    }
    const entries = Object.keys(x).sort().map((key) => {
      if (key === 'apiKey') return [key, x[key] || x.apiKeyRedacted ? '<set>' : x[key]];
      if (key === 'apiKeyRedacted') return null;
      return [key, x[key]];
    }).filter(Boolean);
    return Object.fromEntries(entries);
  }
  return x;
});

const report = { added: [], changed: [], unchanged: [], disabled: [], kept: [] };
for (const id of Object.keys(instances)) {
  if (!(id in map)) report.added.push(id);
  else report[comparable(map[id]) === comparable(instances[id]) ? 'unchanged' : 'changed'].push(id);
}
for (const id of disable) {
  if (map[id]?.enabled) report.disabled.push(id);
}
for (const id of Object.keys(map)) {
  if (!(id in instances) && !disable.includes(id)) report.kept.push(id);
}
for (const [what, ids] of Object.entries(report)) {
  console.log(`${what}: ${ids.join(', ') || '-'}`);
}
if (dryRun) process.exit(0);

const providerInstances = { ...map };
for (const [id, spec] of Object.entries(instances)) providerInstances[id] = spec;
for (const id of disable) {
  if (providerInstances[id]) providerInstances[id] = { ...providerInstances[id], enabled: false };
}

const stamp = new Date().toISOString().replace(/[-:]/g, '').slice(0, 15);
copyFileSync(settingsPath, `${settingsPath}.bak-harness-parity-${stamp}`);

const prefs = {
  ...(live.providerModelPreferences ?? {}),
  muse: { hiddenModels: ['muse-spark-1.2'], modelOrder: [] },
  antigravity: { hiddenModels: ['gemini-4-argon-low', 'gemini-3.8-flash-low'], modelOrder: [] },
  opencode: live.providerModelPreferences?.opencode ?? { hiddenModels: [], modelOrder: [] },
  acpRegistry_devin: live.providerModelPreferences?.acpRegistry_devin ?? { hiddenModels: [], modelOrder: [] },
};

const patch = { providerInstances, providerModelPreferences: prefs };
const port = process.env.T3_PORT ?? '3773';
const ws = new WebSocket(`ws://127.0.0.1:${port}/ws?orchestrationProtocol=2`, {
  headers: { Authorization: `Bearer ${T3_TOKEN}` },
});
setTimeout(() => { console.error('timed out'); process.exit(2); }, 30000);
ws.onopen = () => ws.send(JSON.stringify({
  _tag: 'Request',
  id: '1',
  tag: 'server.updateSettings',
  payload: { patch },
  headers: [],
}));
ws.onerror = () => { console.error(`cannot reach T3 on 127.0.0.1:${port}`); process.exit(3); };
ws.onmessage = (e) => {
  const m = JSON.parse(e.data);
  if (m._tag === 'Ping') return ws.send(JSON.stringify({ _tag: 'Pong' }));
  if (m.requestId !== '1') return;
  const ok = m.exit?._tag === 'Success';
  const saved = ok ? Object.keys(m.exit.value.providerInstances) : [];
  console.log(ok ? `saved: ${saved.join(', ')}` : `failed: ${JSON.stringify(m.exit?.cause ?? m).slice(0, 500)}`);
  process.exit(ok ? 0 : 1);
};
