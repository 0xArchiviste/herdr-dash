// E2E for routing to any configured profile: opencode profiles on any
// provider (self-hosted, metered, unknown) are eligible candidates; billing
// is shown, never a reason to refuse; an optional per-provider "exclude
// from auto-routing" switch is stored in routing.toml. The fixture is shaped
// like a real multi-provider opencode setup, with fictional or public
// provider names and loopback / .example addresses only.
// Artifacts land in e2e/artifacts/routing-billing-*.
//
// Ways this could fail, written before the change:
//  B1. A metered opencode profile (7API, RefuseLess) is still refused as
//      "metered" or "model_mismatch", or the list order is not honoured
//      (the first eligible candidate is not the one chosen).
//  B2. Billing is wrong or missing: a known per-token provider is not
//      metered, a loopback provider is not self-hosted, an unknown one is
//      guessed, a routing.toml billing override is ignored, or a readable
//      balance (OpenRouter-style /credits) is not shown.
//  B3. Unknown opencode usage (no meter, no balance API) blocks instead of
//      "no meter, allowed" with a visible note.
//  B4. "Why this choice?" hides that the choice is paid, or words it as a
//      refusal.
//  B5. The exclude switch does not stick (not in routing.toml, lost on
//      reload), does not skip the provider's candidates, or cannot be
//      turned off again; or the panel still says "not allowed".
//  B6. The page and the CLI disagree.
import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import http from "node:http";
import { mkdtempSync, writeFileSync, mkdirSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { chromium } from "playwright";
import { artifacts, freePort, repo, startServer, waitFor, post, td } from "./helpers.mjs";

mkdirSync(artifacts, { recursive: true });
const tmp = mkdtempSync(join(tmpdir(), "herdr-dash-routing-billing-"));
const stubLog = join(tmp, "calls.log");
writeFileSync(stubLog, "");
const now = Date.now();
const iso = (ms) => new Date(ms).toISOString();

// A balance endpoint shaped like OpenRouter's /credits.
const KEY = "sk-test-not-real-0042";
const balanceCalls = [];
const prov = http.createServer((req, res) => {
  balanceCalls.push({ url: req.url, auth: req.headers.authorization || "" });
  const send = (o, status = 200) => { res.writeHead(status, { "Content-Type": "application/json" }); res.end(JSON.stringify(o)); };
  if (req.url === "/router/api/v1/credits" && req.headers.authorization === `Bearer ${KEY}`) return send({ data: { total_credits: 10, total_usage: 5.5 } });
  send({ error: "no route" }, 404);
});

// ---------------------------------------------------------------- fixtures
const cfgDir = join(tmp, "config", "herdr-projects");
mkdirSync(cfgDir, { recursive: true, mode: 0o700 });
const policyPath = join(cfgDir, "routing.toml");
const ORIGINAL = `version = 1

[global]
enabled = true

[[global.modes.coding]]
provider = "opencode"
profile = "7api-ds"

[[global.modes.coding]]
provider = "opencode"
profile = "rl-glm"

[[global.modes.coding]]
provider = "opencode"
profile = "local-qwen"

[[global.modes.planning]]
provider = "opencode"
profile = "mystery-m"

[[global.modes.planning]]
provider = "codex"
profile = "codex"

[[global.modes.crawl]]
provider = "opencode"
profile = "router-x"

[[global.modes.crawl]]
provider = "opencode"
profile = "flat-f"

[providers.flatrate]
billing = "subscription"
`;
writeFileSync(policyPath, ORIGINAL, { mode: 0o600 });

const profilesPath = join(tmp, "profiles.toml");
const profile = (name, model) => `[profiles.${name}]\nagent = "opencode"\nmodel = "${model}"\n`;
writeFileSync(profilesPath, [
  profile("7api-ds", "7api/ds-test"),
  profile("7api-glm", "7api/glm-test"),
  profile("rl-glm", "refuseless/glm-test"),
  profile("rl-kimi", "refuseless/kimi-test"),
  profile("local-qwen", "lab-box/qwen-test"),
  profile("router-x", "openrouter/x-test"),
  profile("mystery-m", "mystery/m-test"),
  profile("flat-f", "flatrate/f-test"),
  `[profiles.codex]\nagent = "codex"\n`,
].join("\n"));

// Codex: a session that saw its rate limits a minute ago.
const codexDay = join(tmp, "codex", "2026", "11", "03");
mkdirSync(codexDay, { recursive: true });
writeFileSync(join(codexDay, "rollout-2026-11-03T08-00-00-44444444-4444-4444-4444-444444444444.jsonl"), JSON.stringify({
  timestamp: iso(now - 60_000), type: "event_msg", payload: { type: "token_count", rate_limits: {
    primary: { used_percent: 20, window_minutes: 300, resets_at: Math.floor((now + 2 * 3600_000) / 1000) },
    secondary: { used_percent: 35, window_minutes: 10080, resets_at: Math.floor((now + 3 * 86400_000) / 1000) },
    plan_type: "pro" } } }) + "\n");

const ocDir = join(tmp, "opencode");
mkdirSync(ocDir);
let serverArgs, url, srv, browser, provURL;
const assertions = [];
const record = (name, ok, detail = {}) => assertions.push({ name, ok, ...detail });
const usageEnv = { HERDR_DASH_USAGE: "codex,opencode" };

before(async () => {
  await new Promise((r) => prov.listen(0, "127.0.0.1", r));
  provURL = `http://127.0.0.1:${prov.address().port}`;
  writeFileSync(join(ocDir, "opencode.jsonc"), `{
  // the default model: a self-hosted box on loopback
  "model": "lab-box/qwen-test",
  "provider": {
    "lab-box": { "name": "Lab box", "options": { "baseURL": "http://127.0.0.1:9/v1" }, "models": { "qwen-test": {} } },
    "7api": { "name": "7API", "options": { "baseURL": "https://api.7api.example/v1", "apiKey": "x" }, "models": { "ds-test": {}, "glm-test": {} } },
    "refuseless": { "name": "Refuseless", "options": { "baseURL": "https://api.refuseless.example/v1" }, "models": { "glm-test": {}, "kimi-test": {} } },
    "openrouter": { "name": "OpenRouter", "options": { "baseURL": "${provURL}/router/api/v1", "apiKey": "${KEY}" }, "models": { "x-test": {} } },
    "mystery": { "name": "Mystery LLM", "options": { "baseURL": "https://llm.mystery.example/v1" }, "models": { "m-test": {} } },
    "flatrate": { "name": "Flatrate", "options": { "baseURL": "https://flat.example/v1" }, "models": { "f-test": {} } },
  },
}`);
  serverArgs = [
    "--routing-config", policyPath,
    "--session-profiles", profilesPath,
    "--codex-dir", join(tmp, "codex"),
    "--opencode-config", ocDir,
    "--opencode-data", join(tmp, "opencode-data"),
    "--write-burst", "100", "--write-per-min", "600",
  ];
  const port = await freePort();
  url = `http://127.0.0.1:${port}`;
  srv = startServer(port, stubLog, serverArgs, usageEnv);
  await waitFor(async () => (await (await fetch(url + "/api/state")).json()).threads.length > 0);
  browser = await chromium.launch();
});
after(async () => {
  writeFileSync(join(artifacts, "routing-billing-assertions.json"), JSON.stringify(assertions, null, 2));
  try { writeFileSync(join(artifacts, "routing-billing-policy-after.toml"), readFileSync(policyPath)); } catch {}
  await browser?.close();
  srv?.kill();
  prov.close();
  rmSync(tmp, { recursive: true, force: true });
});

const getState = async () => (await fetch(url + "/api/routing")).json();
const preview = async (body) => post(url, "/api/routing/preview", body);
function cli(...args) {
  const base = { ...process.env };
  for (const k of Object.keys(base)) if (/^HERDR_DASH_/.test(k)) delete base[k];
  const out = execFileSync(join(repo, "bin/herdr-dash"), ["routing", "preview", "--json", "--root", join(td, "root"), ...serverArgs, ...args],
    { env: { ...base, ...usageEnv } });
  return JSON.parse(out.toString());
}

test("metered opencode profiles are chosen in list order (B1, B4, B6)", async () => {
  const { status, json: d } = await preview({ project: "alpha", mode: "coding" });
  assert.equal(status, 200);
  assert.equal(d.outcome, "select", d.reason);
  assert.equal(d.selected.profile, "7api-ds");
  assert.deepEqual(d.candidates.map((c) => c.code), ["ok", "ok", "ok"]);
  assert.deepEqual(d.candidates.map((c) => c.status), ["selected", "standby", "standby"]);
  for (const c of d.candidates) assert.doesNotMatch(c.reason, /not allowed|only the self-hosted/);
  assert.equal(d.candidates[0].billing.provider, "7api");
  assert.equal(d.candidates[0].billing.kind, "metered");
  assert.match(d.candidates[0].reason, /paid: metered provider 7API/);
  assert.match(d.reason, /paid: metered provider/);
  assert.equal(d.candidates[1].billing.kind, "metered");
  assert.equal(d.candidates[2].billing.kind, "self-hosted");
  const c = cli("--project", "alpha", "--mode", "coding");
  assert.equal(c.selected.profile, d.selected.profile);
  assert.deepEqual(c.candidates.map((x) => x.code), d.candidates.map((x) => x.code));
  record("metered-in-order", true, { selected: d.selected.profile, reason: d.reason });
});

test("billing labels, balance and the unknown-meter note (B2, B3)", async () => {
  const st = await getState();
  assert.equal(st.valid, true, JSON.stringify(st.errors));
  const b = Object.fromEntries(st.billing.map((x) => [x.provider, x]));
  assert.equal(b["lab-box"].kind, "self-hosted");
  assert.equal(b["7api"].kind, "metered");
  assert.equal(b.refuseless.kind, "metered");
  assert.equal(b.openrouter.kind, "metered");
  assert.equal(b.mystery.kind, "unknown");
  assert.equal(b.flatrate.kind, "subscription");
  assert.equal(b.flatrate.source, "routing.toml");
  assert.equal(b.codex.kind, "subscription");
  assert.equal(b.openrouter.balance.remaining, 4.5);
  assert.equal(b.openrouter.balance.unit, "USD");
  assert.ok(!b["7api"].balance, "no balance API: none invented");
  assert.ok(!JSON.stringify(st.billing).includes("127.0.0.1"), "addresses stay on the server");
  assert.ok(!JSON.stringify(st).includes(KEY), "keys stay on the server");

  const plan = (await preview({ project: "alpha", mode: "planning" })).json;
  assert.equal(plan.selected.profile, "mystery-m", plan.reason);
  assert.equal(plan.candidates[0].billing.kind, "unknown");
  assert.match(plan.candidates[0].reason, /no usage meter/);
  const crawl = (await preview({ project: "alpha", mode: "crawl" })).json;
  assert.equal(crawl.selected.profile, "router-x", crawl.reason);
  assert.match(crawl.candidates[0].reason, /\$4\.50/);
  assert.equal(crawl.candidates[1].billing.kind, "subscription");
  record("billing", true, { billing: st.billing.map((x) => `${x.provider}:${x.kind}`) });
});

test("the panel shows billing; exclude switch saves, skips and clears (B5)", async () => {
  const page = await browser.newPage({ viewport: { width: 1440, height: 1000 } });
  page.errors = [];
  page.on("pageerror", (e) => page.errors.push(e.message));
  await page.goto(url + "/");
  await page.waitForSelector("svg g.node.thread");
  await page.click("#routing-open");
  await page.waitForSelector('.hwin[data-win="routing"] .rt-mode[data-mode="coding"] .rt-card');
  const card = (p) => `.rt-mode[data-mode="coding"] .rt-card[data-profile="${p}"]`;
  assert.equal(await page.getAttribute(`${card("7api-ds")} .rt-bill`, "data-kind"), "metered");
  assert.match(await page.textContent(`${card("7api-ds")} .rt-bill`), /Metered/);
  assert.equal(await page.getAttribute(`${card("local-qwen")} .rt-bill`, "data-kind"), "self-hosted");
  const usage = await page.textContent(`${card("7api-ds")} .rt-usage`);
  assert.doesNotMatch(usage, /not allowed|skipped/);
  assert.match(usage, /no usage meter/i);

  const sw = '.rt-providers input[data-provider="7api"]';
  assert.equal(await page.isChecked(sw), false, "exclude is off by default");
  await page.check(sw);
  await page.click("#rt-save");
  await page.waitForFunction(() => /Saved/.test(document.querySelector("#rt-status")?.textContent || ""));
  const saved = readFileSync(policyPath, "utf8");
  assert.match(saved, /\[providers\.7api\]\s*\nexclude = true/);
  assert.match(saved, /\[providers\.flatrate\]\s*\nbilling = 'subscription'/, "hand-set billing survives a save");
  let d = (await preview({ project: "alpha", mode: "coding" })).json;
  assert.equal(d.selected.profile, "rl-glm");
  assert.equal(d.candidates[0].code, "excluded");
  assert.match(d.candidates[0].reason, /excluded from auto-routing/);
  await page.click("#rt-why");
  await page.waitForSelector('.rt-pv-cand[data-profile="7api-ds"][data-status="skipped"]');
  assert.match(await page.textContent(".rt-pv-reason"), /paid: metered provider Refuseless/);
  await page.screenshot({ path: join(artifacts, "routing-billing-excluded.png"), fullPage: true });

  await page.reload();
  await page.waitForSelector('.hwin[data-win="routing"] .rt-providers');
  assert.equal(await page.isChecked(sw), true, "the switch survives a reload");
  await page.uncheck(sw);
  await page.click("#rt-save");
  await page.waitForFunction(() => /Saved/.test(document.querySelector("#rt-status")?.textContent || ""));
  assert.doesNotMatch(readFileSync(policyPath, "utf8"), /providers\.7api/);
  d = (await preview({ project: "alpha", mode: "coding" })).json;
  assert.equal(d.selected.profile, "7api-ds");
  await page.screenshot({ path: join(artifacts, "routing-billing-panel.png"), fullPage: true });
  assert.deepEqual(page.errors, []);
  record("exclude-switch", true);
  await page.close();
});

test("a bad providers table is refused field by field (B5)", async () => {
  const { revision } = await getState();
  const bad = await post(url, "/api/routing", { expected_revision: revision, ops: [{ op: "set_provider", scope: { project: "alpha" }, provider: "7api", exclude: true }] });
  assert.equal(bad.status, 422);
  const badId = await post(url, "/api/routing", { expected_revision: revision, ops: [{ op: "set_provider", scope: {}, provider: "../x", exclude: true }] });
  assert.equal(badId.status, 422);
  record("provider-guard", true);
});
