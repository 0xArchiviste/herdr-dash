// E2E for the Decisions inbox (decisions.go, static/decisions.js): a
// read-only list of what the user still has to give direction on, across
// projects. Whenever a coordinator's conversation changes (debounced, rate
// limited per project), Dash sends its recent turns to a local
// OpenAI-compatible model and gets back the current list of open
// decisions; it diffs that against the previous list to mark new and
// closed ones. Here a stub LLM (a tiny HTTP server in this file) plays the
// model; the coordinators' native transcripts are fixture files the test
// appends to. Every name and value is made up.
// Artifacts: e2e/artifacts/decisions-*.png and decisions.json.
//
// Ways it could fail, written before the code:
//  D1. Nothing is extracted, or a decision has no link back to the exact
//      coordinator message (ref, time, a quote to find it in the pane).
//  D2. An item whose source_ref is not in the input (an invented one) is
//      kept; options and the default are lost.
//  D3. A user reply does not close a decision, or closes it without a
//      reason; a decision the coordinator dropped stays open.
//  D4. IDs change between recomputes (cards flicker), first_seen resets.
//  D5. Each transcript write triggers a call (no debounce), or a project is
//      recomputed more often than the rate limit allows.
//  D6. The endpoint being down wipes the list or hides that it is stale.
//  D7. Frozen projects are sent to the model or shown.
//  D8. The project focus or the agent filter is ignored by the window or
//      the top-bar counter.
//  D9. The key is logged, returned by the API or written to the state
//      file; the endpoint is hard-coded instead of read from the opencode
//      config the profile names.
// D10. The phone layout overflows or hides the cards.
// D11. The source link does not open the coordinator window at the
//      message.
import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, writeFileSync, appendFileSync, mkdirSync, readFileSync, rmSync, statSync, existsSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import http from "node:http";
import { chromium } from "playwright";
import { artifacts, freePort, startServer, waitFor, stub } from "./helpers.mjs";

mkdirSync(artifacts, { recursive: true });
const tmp = mkdtempSync(join(tmpdir(), "herdr-dash-decisions-"));
const stubLog = join(tmp, "calls.log");
writeFileSync(stubLog, "");
const out = {};
const QUIET = 1000, EVERY = 4000;
const KEY = "test-key-not-a-secret-123";
const statePath = join(tmp, "state", "decisions.json");

// ---------------------------------------------------------------- fixtures
const S = { alpha: "44444444-4444-4444-4444-444444444444", beta: "66666666-6666-6666-6666-666666666666", gamma: "55555555-5555-5555-5555-555555555555" };
const claudeDir = join(tmp, "claude"), codexDir = join(tmp, "codex");
const tAlpha = join(claudeDir, "-projects-alpha", S.alpha + ".jsonl");
const tGamma = join(claudeDir, "-projects-gamma", S.gamma + ".jsonl");
const tBeta = join(codexDir, "2026", "12", "01", `rollout-2026-12-01T08-00-00-${S.beta}.jsonl`);
for (const f of [tAlpha, tGamma, tBeta]) mkdirSync(join(f, ".."), { recursive: true });
let clock = Date.parse("2026-12-01T09:00:00Z");
const ts = () => new Date((clock += 60_000)).toISOString();
let uid = 0;
const claudeMsg = (role, text) => JSON.stringify(role === "user"
  ? { type: "user", uuid: `u-${++uid}`, timestamp: ts(), message: { role: "user", content: text } }
  : { type: "assistant", uuid: `a-${++uid}`, timestamp: ts(), message: { role: "assistant", model: "claude-test", content: [{ type: "thinking", thinking: "hidden" }, { type: "text", text }, { type: "tool_use", name: "Bash", input: { command: "ls" } }] } }) + "\n";
const toolNoise = () => JSON.stringify({ type: "user", uuid: `t-${++uid}`, timestamp: ts(), message: { role: "user", content: [{ type: "tool_result", content: "TOOL OUTPUT NOISE" }] } }) + "\n";
const say = (file, role, text) => appendFileSync(file, claudeMsg(role, text));
const codexMsg = (role, text) => JSON.stringify({ timestamp: ts(), type: "response_item", payload: { type: "message", role, content: [{ type: role === "user" ? "input_text" : "output_text", text }] } }) + "\n";

const MERGE_Q = "Merge PR #12 now, or wait for the second review?";
const CACHE_Q = "Which store should the cache use: SQLite or Postgres?";
writeFileSync(tAlpha, [
  JSON.stringify({ type: "summary", summary: "x" }) + "\n",
  claudeMsg("user", "[hp inbox] t-0002 new report"),
  toolNoise(),
  claudeMsg("assistant", "t-0002 opened PR #12 and its checks pass.\n\nTwo things need you:\n1. Merge PR #12 now, or wait for the second review? I'd merge now.\n2. Which store should the cache use: SQLite (default, simpler) or Postgres?"),
].join(""));
writeFileSync(tGamma, claudeMsg("assistant", "Gamma question: should the frozen project be archived? FROZEN-SECRET"));
writeFileSync(tBeta, [
  JSON.stringify({ timestamp: ts(), type: "session_meta", payload: { model_provider: "openai" } }) + "\n",
  codexMsg("user", "<environment_context>cwd</environment_context>"),
  codexMsg("assistant", "Beta's deploy needs a target. Deploy to staging first, or straight to production?"),
].join(""));

// The panes: beta's coordinator runs Codex with a session; gamma's is live
// (but gamma is frozen); alpha's screen shows the decision message.
const panes = JSON.parse(readFileSync(join(stub, "panes.json"), "utf8"));
for (const p of panes.result.panes) {
  if (p.pane_id === "w2Z:p1") p.agent_session = { agent: "codex", kind: "id", value: S.beta };
  if (p.pane_id === "w3Y:p1") Object.assign(p, { cwd: "/projects/gamma", agent_session: { agent: "claude", kind: "id", value: S.gamma } });
}
const panesFile = join(tmp, "panes.json");
writeFileSync(panesFile, '{"id":"cli:pane:list","result":{"panes":[\n' + panes.result.panes.map((p) => JSON.stringify(p)).join(",\n") + "\n]}}\n");
const screens = join(tmp, "screens");
mkdirSync(screens);
writeFileSync(join(screens, "w1Z_p1"), [...Array(120)].map((_, i) => `older line ${i}`).join("\n") +
  "\n● t-0002 opened PR #12 and its checks pass.\n\n  Two things need you:\n  1. Merge PR #12 now, or wait for the second review? I'd merge now.\n  2. Which store should the cache use: SQLite (default, simpler) or Postgres?\n" +
  [...Array(80)].map((_, i) => `newer line ${i}`).join("\n") + "\n❯ \n");

// Frozen: gamma.
const frozenPath = join(tmp, "frozen.json");
writeFileSync(frozenPath, JSON.stringify({ version: 1, projects: { gamma: { frozen_at: "2026-11-01T00:00:00Z", by: "user@dash" } } }));

// The endpoint comes from the profile → the opencode provider → its key file.
const ocDir = join(tmp, "opencode");
mkdirSync(ocDir);
writeFileSync(join(ocDir, "gpu-box.key"), KEY + "\n");
const profiles = join(tmp, "profiles.toml");
writeFileSync(profiles, '[profiles.local-model]\nagent = "opencode"\nmodel = "gpu-box/qwen-test"\n\n[profiles.claude]\nagent = "claude"\n');

// ---------------------------------------------------------------- stub LLM
const reqs = []; // { slug, at, body, auth }
let down = false;
const plan = {}; // slug -> (msgs, prev) => { decisions, closed }
function parseMsgs(text) {
  const out = [];
  for (const m of text.matchAll(/<message ref="(m\d+)" role="(\w+)"[^>]*>\n([\s\S]*?)\n<\/message>/g)) out.push({ ref: m[1], role: m[2], text: m[3] });
  return out;
}
const refOf = (msgs, needle) => msgs.find((m) => m.text.includes(needle))?.ref;
const llm = http.createServer((req, res) => {
  let b = "";
  req.on("data", (c) => (b += c));
  req.on("end", () => {
    if (down) { res.writeHead(503); res.end("down"); return; }
    if (req.method !== "POST" || req.url !== "/v1/chat/completions") { res.writeHead(404); res.end(); return; }
    const body = JSON.parse(b);
    const user = body.messages.map((m) => m.content).join("\n");
    const slug = (user.match(/^Project: (\S+)/m) || [])[1];
    const prev = JSON.parse((user.match(/<previous>\n([\s\S]*?)\n<\/previous>/) || [, "[]"])[1]);
    reqs.push({ slug, at: Date.now(), body, auth: req.headers.authorization, user });
    const msgs = parseMsgs(user);
    const ans = plan[slug] ? plan[slug](msgs, prev) : { decisions: [], closed: [] };
    res.writeHead(200, { "Content-Type": "application/json" });
    res.end(JSON.stringify({ choices: [{ message: { role: "assistant", content: "<think>reasoning</think>\n```json\n" + JSON.stringify(ans) + "\n```" } }] }));
  });
});
const reqsOf = (slug) => reqs.filter((r) => r.slug === slug);

let server, url, browser, llmPort;
const getD = async () => (await fetch(url + "/api/decisions")).json();
const projD = async (slug) => (await getD()).projects.find((p) => p.slug === slug);

before(async () => {
  llmPort = await freePort();
  await new Promise((r) => llm.listen(llmPort, "127.0.0.1", r));
  writeFileSync(join(ocDir, "opencode.jsonc"), `{
  // a comment, as opencode allows
  "provider": {
    "gpu-box": { "npm": "@ai-sdk/openai-compatible", "options": { "baseURL": "http://127.0.0.1:${llmPort}/v1", "apiKey": "{file:./gpu-box.key}" }, "models": { "qwen-test": {} } },
  },
}`);
  // Alpha: both decisions, plus one with a ref that is not in the input.
  plan.alpha = (msgs) => {
    const r = refOf(msgs, "Two things need you");
    return { decisions: [
      { id: "", question: MERGE_Q, options: ["merge now", "wait for review"], default: "merge now", source_ref: r, quote: "Merge PR #12 now, or wait for the second review?" },
      { id: "", question: CACHE_Q, options: ["SQLite", "Postgres"], default: "SQLite", source_ref: r, quote: "Which store should the cache use" },
      { id: "", question: "Invented question?", options: [], default: "", source_ref: "m999", quote: "" },
    ], closed: [] };
  };
  plan.beta = (msgs) => ({ decisions: [{ id: "", question: "Deploy to staging first, or straight to production?", options: ["staging", "production"], default: "", source_ref: refOf(msgs, "Beta's deploy"), quote: "Deploy to staging first" }], closed: [] });
  plan.gamma = (msgs) => ({ decisions: [{ id: "", question: "Archive gamma?", options: [], default: "", source_ref: msgs[0]?.ref, quote: "" }], closed: [] });
  const port = await freePort();
  url = `http://127.0.0.1:${port}`;
  server = startServer(port, stubLog, ["--claude-dir", claudeDir, "--codex-dir", codexDir, "--session-profiles", profiles, "--opencode-config", ocDir,
    "--frozen-state", frozenPath, "--decisions", "on", "--decisions-profile", "local-model", "--decisions-state", statePath,
    "--decisions-quiet", QUIET + "ms", "--decisions-every", EVERY + "ms"],
  { STUB_PANES: panesFile, STUB_SCREENS: screens });
  await waitFor(async () => (await fetch(url + "/api/decisions")).ok, 20_000);
  browser = await chromium.launch();
});

after(async () => {
  await browser?.close();
  server?.kill();
  llm.close();
  writeFileSync(join(artifacts, "decisions.json"), JSON.stringify(out, null, 2));
  rmSync(tmp, { recursive: true, force: true });
});

test("decisions are extracted with their source, options and default (D1, D2, D9)", async () => {
  const a = await waitFor(async () => { const p = await projD("alpha"); return p?.open?.length === 2 && p; }, 20_000);
  const b = await waitFor(async () => { const p = await projD("beta"); return p?.open?.length === 1 && p; }, 20_000);
  const merge = a.open.find((d) => d.question === MERGE_Q);
  assert.ok(merge, JSON.stringify(a.open));
  assert.deepEqual(merge.options, ["merge now", "wait for review"]);
  assert.equal(merge.default, "merge now");
  assert.equal(merge.project, "alpha");
  assert.equal(merge.source.role, "coordinator");
  assert.equal(merge.source.quote, "Merge PR #12 now, or wait for the second review?");
  assert.match(merge.source.excerpt, /Two things need you/);
  assert.match(merge.source.ts, /^2026-12-01T09:/);
  assert.ok(merge.source.key, "a stable message key");
  assert.ok(merge.first_seen);
  assert.ok(!a.open.some((d) => /Invented/.test(d.question)), "an item citing a message not in the input is dropped");
  assert.equal(a.status.source, "transcript");
  assert.equal(a.status.state, "fresh");
  assert.equal(b.open[0].source.quote, "Deploy to staging first");
  // The request: the configured model, temperature 0, a strict JSON schema,
  // the key as a bearer token; only the conversation's text turns.
  const r = reqsOf("alpha")[0];
  assert.equal(r.body.model, "qwen-test");
  assert.equal(r.body.temperature, 0);
  assert.equal(r.body.response_format?.type, "json_schema");
  assert.equal(r.auth, "Bearer " + KEY);
  assert.match(r.user, /Two things need you/);
  assert.doesNotMatch(r.user, /TOOL OUTPUT NOISE|hidden|"command"/);
  assert.doesNotMatch(reqsOf("beta")[0].user, /environment_context/);
  // The key and the endpoint stay on the server.
  const raw = JSON.stringify(await getD());
  assert.ok(!raw.includes(KEY) && !raw.includes(String(llmPort)), "no key or endpoint in the API");
  out.extracted = { alpha: a, beta: b };
});

test("frozen projects are never sent to the model (D7)", async () => {
  assert.equal(reqsOf("gamma").length, 0);
  assert.ok(!reqs.some((r) => r.user.includes("FROZEN-SECRET")));
  const g = await projD("gamma");
  assert.equal(g?.status?.state, "frozen");
  assert.equal(g.open.length, 0);
});

test("IDs stay stable across recomputes; debounce and rate limit hold (D4, D5)", async () => {
  const before1 = await projD("alpha");
  const ids = Object.fromEntries(before1.open.map((d) => [d.question, [d.id, d.first_seen]]));
  // The model rephrases slightly (case, punctuation, spacing) this time.
  plan.alpha = (msgs) => {
    const r = refOf(msgs, "Two things need you");
    return { decisions: [
      { id: "", question: "merge PR #12 now,  or wait for the second review", options: ["merge now", "wait for review"], default: "merge now", source_ref: r, quote: "Merge PR #12 now" },
      { id: "", question: "Which store should the cache use: SQLite or Postgres", options: ["SQLite", "Postgres"], default: "SQLite", source_ref: r, quote: "Which store" },
    ], closed: [] };
  };
  const n0 = reqsOf("alpha").length;
  const last0 = reqsOf("alpha").at(-1).at;
  // A burst of writes, 200 ms apart: one recompute, after the quiet time.
  let lastWrite = 0;
  for (let i = 0; i < 4; i++) {
    say(tAlpha, "assistant", `Still watching t-0002 (${i}).`);
    lastWrite = Date.now();
    await new Promise((r) => setTimeout(r, 200));
  }
  await waitFor(() => reqsOf("alpha").length > n0, 20_000);
  await new Promise((r) => setTimeout(r, QUIET * 2.5));
  assert.equal(reqsOf("alpha").length, n0 + 1, "a burst of writes makes one call");
  const at = reqsOf("alpha")[n0].at;
  assert.ok(at - lastWrite >= QUIET - 50, `waited for quiet: ${at - lastWrite} ms`);
  assert.ok(at - last0 >= EVERY - 50, `rate limit: ${at - last0} ms since the last call`);
  const after1 = await waitFor(async () => { const p = await projD("alpha"); return p.open.some((d) => d.question.startsWith("merge PR")) && p; });
  assert.equal(after1.open.length, 2);
  for (const d of after1.open) {
    const was = Object.entries(ids).find(([, [id]]) => id === d.id);
    assert.ok(was, `id ${d.id} (${d.question}) kept from before`);
    assert.equal(d.first_seen, was[1][1], "first_seen kept");
  }
  assert.equal(after1.closed.length, 0);
  out.stable = after1;
});

test("a user reply closes a decision with the model's reason (D3)", async () => {
  const p0 = await projD("alpha");
  const merge = p0.open.find((d) => /merge PR/i.test(d.question));
  const cache = p0.open.find((d) => /cache/.test(d.question));
  plan.alpha = (msgs, prev) => {
    assert.ok(prev.some((x) => x.id === merge.id), "the previous list goes to the model");
    return { decisions: [{ id: cache.id, question: "Which store should the cache use: SQLite or Postgres?", options: ["SQLite", "Postgres"], default: "SQLite", source_ref: refOf(msgs, "Two things need you"), quote: "Which store" }],
      closed: [{ id: merge.id, reason: "you answered: merge now" }] };
  };
  say(tAlpha, "user", "Merge it now, the defaults are fine.");
  const p = await waitFor(async () => { const p = await projD("alpha"); return p.closed.length === 1 && p; }, 20_000);
  assert.equal(p.open.length, 1);
  assert.equal(p.open[0].id, cache.id, "the id the model echoed is kept");
  assert.equal(p.closed[0].id, merge.id);
  assert.equal(p.closed[0].reason, "you answered: merge now");
  assert.ok(p.closed[0].closed_at);
});

test("a decision the coordinator dropped closes on its own (D3)", async () => {
  plan.alpha = () => ({ decisions: [], closed: [] }); // no reason given
  say(tAlpha, "assistant", "Dropping the cache question: SQLite stays as before.");
  const p = await waitFor(async () => { const p = await projD("alpha"); return p.open.length === 0 && p.closed.length === 2 && p; }, 20_000);
  const c = p.closed.find((d) => /cache/.test(d.question));
  assert.equal(c.reason, "coordinator dropped it");
  out.closed = p.closed;
});

test("the endpoint down keeps the list and says it is stale (D6)", async () => {
  plan.beta = (msgs) => ({ decisions: [{ id: "", question: "Deploy to staging first, or straight to production?", options: ["staging", "production"], default: "", source_ref: refOf(msgs, "Beta's deploy"), quote: "Deploy to staging first" }], closed: [] });
  down = true;
  appendFileSync(tBeta, codexMsg("assistant", "Still waiting on the deploy target."));
  const p = await waitFor(async () => { const p = await projD("beta"); return p.status.state === "stale" && p; }, 20_000);
  assert.ok(p.status.stale_since);
  assert.match(p.status.error, /503|down|unavailable/i);
  assert.equal(p.open.length, 1, "the last list stays");
  const d = await getD();
  assert.equal(d.status.endpoint, "down");
  out.stale = p;
  // Back up: the next change makes it fresh again.
  down = false;
  appendFileSync(tBeta, codexMsg("assistant", "Deploy target still open."));
  await waitFor(async () => (await projD("beta")).status.state === "fresh", 30_000);
});

test("state file: local, private, no key (D9)", async () => {
  await waitFor(() => existsSync(statePath));
  const st = statSync(statePath);
  assert.equal(st.mode & 0o777, 0o600);
  const raw = readFileSync(statePath, "utf8");
  assert.ok(!raw.includes(KEY));
  const j = JSON.parse(raw);
  assert.ok(j.projects.beta.open.length === 1);
});

test("the window: grouped cards, counter, focus and agent filters, source link (D1, D8, D11)", async () => {
  // Fresh open decisions in two projects again.
  plan.alpha = (msgs) => ({ decisions: [{ id: "", question: "Rename the CLI flag --fast to --quick?", options: ["rename", "keep"], default: "keep", source_ref: refOf(msgs, "flag --fast"), quote: "Rename the CLI flag" }], closed: [] });
  say(tAlpha, "assistant", "One more: Rename the CLI flag --fast to --quick? I'd keep it.");
  await waitFor(async () => (await projD("alpha")).open.length === 1, 20_000);
  const page = await browser.newPage({ viewport: { width: 1440, height: 900 } });
  await page.goto(url + "/");
  const badge = page.locator("#decisions-toggle .dc-badge");
  await waitFor(async () => (await badge.textContent()) === "2");
  await page.click("#decisions-toggle");
  const win = page.locator(".dc-win");
  await win.waitFor();
  await waitFor(async () => (await win.locator(".dc-card.open").count()) === 2);
  const groups = await win.locator(".dc-group").evaluateAll((gs) => gs.map((g) => [g.dataset.project, g.querySelectorAll(".dc-card.open").length]));
  assert.deepEqual(groups.filter(([, n]) => n).map(([s]) => s).sort(), ["alpha", "beta"]);
  const card = win.locator('.dc-group[data-project="alpha"] .dc-card.open').first();
  assert.match(await card.textContent(), /Rename the CLI flag/);
  assert.match(await card.locator(".dc-opts").textContent(), /rename.*keep/);
  assert.match(await card.locator(".dc-default").textContent(), /keep/);
  assert.match(await card.locator(".dc-age").textContent(), /ago|just now/);
  // Recently closed ones show faded, with why.
  const closed = win.locator('.dc-group[data-project="alpha"] .dc-card.closed');
  assert.ok(await closed.count() >= 1);
  assert.match(await closed.first().textContent(), /coordinator dropped it|you answered/);
  await page.screenshot({ path: join(artifacts, "decisions-window.png") });
  // Focus beta: the window and the counter follow.
  await page.evaluate(() => window.hd.setFocus(["beta"]));
  await waitFor(async () => (await badge.textContent()) === "1");
  await waitFor(async () => (await win.locator(".dc-card.open").count()) === 1);
  assert.equal(await win.locator('.dc-group[data-project="alpha"]').count(), 0);
  await page.evaluate(() => window.hd.setFocus([]));
  // The agent filter: Codex only → beta's coordinator.
  await page.evaluate(() => window.HDAgents.set(["codex"]));
  await waitFor(async () => (await badge.textContent()) === "1");
  assert.equal(await win.locator('.dc-group[data-project="beta"] .dc-card.open').count(), 1);
  await page.evaluate(() => window.HDAgents.set(["claude"]));
  await waitFor(async () => (await win.locator('.dc-group[data-project="alpha"] .dc-card.open').count()) === 1 && (await win.locator('.dc-group[data-project="beta"]').count()) === 0);
  await page.evaluate(() => window.HDAgents.set([]));
  // No frozen project in the window.
  assert.equal(await win.locator('.dc-group[data-project="gamma"]').count(), 0);
  // The source link: the coordinator window, found at the message.
  plan.alpha = (msgs) => ({ decisions: [{ id: "", question: MERGE_Q, options: [], default: "", source_ref: refOf(msgs, "Two things need you"), quote: "Merge PR #12 now, or wait for the second review?" }], closed: [] });
  say(tAlpha, "assistant", "Reopening: the merge question is back.");
  await waitFor(async () => (await win.locator('.dc-group[data-project="alpha"] .dc-card.open .dc-q').first().textContent()) === MERGE_Q, 20_000);
  await win.locator('.dc-group[data-project="alpha"] .dc-card.open .dc-src').first().click();
  const tw = page.locator('.hwin[data-win="thread:hub:alpha"]');
  await tw.waitFor();
  const fIn = tw.locator(".sf-input");
  await waitFor(async () => (await fIn.inputValue()) !== "" && /^1\//.test(await tw.locator(".sf-count").textContent()), 20_000);
  assert.match(await fIn.inputValue(), /Merge PR #12 now/);
  const cur = await tw.locator(".tl.hit-cur").textContent();
  assert.match(cur, /Merge PR #12 now/);
  await page.screenshot({ path: join(artifacts, "decisions-source.png") });
  await page.close();
});

test("phone layout: the counter and the cards fit (D10)", async () => {
  const phone = await browser.newPage({ viewport: { width: 390, height: 844 }, isMobile: true });
  await phone.goto(url + "/");
  // Phones: the counter is the Decisions tab's badge; the tab opens the inbox.
  const btn = phone.locator('#m-tabs [data-tab="decisions"]');
  await btn.waitFor();
  await waitFor(async () => /^\d+$/.test(await btn.locator(".m-badge").innerText()));
  const bb = await btn.boundingBox();
  assert.ok(bb && bb.x >= 0 && bb.x + bb.width <= 390, "counter on screen");
  await btn.click();
  const win = phone.locator(".dc-win");
  await waitFor(async () => (await win.locator(".dc-card.open").count()) >= 1);
  const over = await phone.evaluate(() => [...document.querySelectorAll(".dc-win .dc-card")].filter((c) => c.offsetParent).map((c) => c.getBoundingClientRect()).filter((r) => r.left < -1 || r.right > innerWidth + 1).length);
  assert.equal(over, 0, "no card overflows the screen");
  await phone.screenshot({ path: join(artifacts, "decisions-phone.png") });
  await phone.close();
});
