// E2E for the timestamp gutter of View mode: a muted HH:MM beside the first
// row of each message in thread and coordinator windows and the side panel,
// from the agent's own transcript (Codex rollout JSONL, Claude JSONL,
// opencode's SQLite), else, dimmer and marked "~", from when Dash first saw
// the row arrive. Fixture transcripts and screens only (fake data).
// Artifacts: e2e/artifacts/stamps-*.png and stamps.json.
//
// Ways this could fail, written before the feature existed:
//  S1. A stamp lands on the wrong row: a continuation row, a tool row, the
//      input box, or a message the transcript does not have.
//  S2. A short or unmatched message gets a guessed stamp.
//  S3. Times shown in UTC instead of the browser's local time; no full date
//      on hover.
//  S4. The fallback looks like a transcript time, or shows while a
//      transcript is readable.
//  S5. The toggle is not remembered per window or globally across a reload,
//      or one window's choice changes another's.
//  S6. Raw mode shows the gutter or its text changes.
//  S7. Each poll re-reads the whole transcript instead of what was appended.
//  S8. A locked or missing opencode database errors, hangs the request or
//      breaks the window, instead of falling back and recovering.
//  S9. The side panel's screen is left out.
import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, writeFileSync, appendFileSync, mkdirSync, rmSync, readFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { spawn, execFileSync } from "node:child_process";
import { chromium } from "playwright";
import { artifacts, freePort, startServer, waitFor, stub } from "./helpers.mjs";

mkdirSync(artifacts, { recursive: true });
const tmp = mkdtempSync(join(tmpdir(), "herdr-dash-stamps-"));
const stubLog = join(tmp, "calls.log");
const screens = join(tmp, "screens");
const claudeDir = join(tmp, "claude");
const codexDir = join(tmp, "codex");
const db = join(tmp, "opencode.db");
mkdirSync(screens);
mkdirSync(join(claudeDir, "proj"), { recursive: true });
mkdirSync(join(codexDir, "2026/12/09"), { recursive: true });
writeFileSync(stubLog, "");
const f = (pane) => join(screens, pane.replace(":", "_"));
const iso = (h, m, s = 0) => new Date(Date.UTC(2026, 11, 9, h, m, s)).toISOString();
const ms = (h, m, s = 0) => Date.UTC(2026, 11, 9, h, m, s);
const jl = (rs) => rs.map((r) => JSON.stringify(r)).join("\n") + "\n";
const out = {};

// ---- Codex: alpha/t-0003 (w1C:p1, session 2222…). Browser in UTC+7.
const codexFile = join(codexDir, "2026/12/09/rollout-2026-12-09T05-00-00-22222222-2222-2222-2222-222222222222.jsonl");
const cx = (t, role, text) => ({ timestamp: t, type: "response_item", payload: { type: "message", role, content: [{ type: role === "user" ? "input_text" : "output_text", text }] } });
writeFileSync(codexFile, jl([
  { timestamp: iso(5, 0), type: "session_meta", payload: { model_provider: "openai" } },
  cx(iso(5, 1), "user", "<environment_context>\n  <cwd>/work/widgets</cwd>\n</environment_context>"),
  cx(iso(5, 2, 10), "user", "Read README.md and main.go, then summarise them."),
  { timestamp: iso(5, 2, 30), type: "response_item", payload: { type: "function_call", name: "shell", arguments: "{}" } },
  cx(iso(5, 3, 20), "assistant", "The widget service reads its settings from a config file and starts an HTTP server on the configured port.\n\nIt has no tests yet."),
  cx(iso(5, 4), "user", "ok"),
  cx(iso(5, 7, 30), "assistant", "**Second answer:** the tests use fixture data only."),
]));
const codexScreen = [
  "╭──────────────────────────────────────╮",
  "│ >_ OpenAI Codex (v0.0.0)             │",
  "╰──────────────────────────────────────╯",
  "",
  "› Read README.md and main.go, then summarise them.",
  "",
  "• Explored",
  "  └ Read README.md, main.go",
  "",
  "• The widget service reads its settings from a config file and starts an",
  "  HTTP server on the configured port.",
  "",
  "  It has no tests yet.",
  "",
  "› ok",
  "",
  "› This message has no transcript record at all, so it gets no stamp.",
  "",
  "• Second answer: the tests use fixture data only.",
  "",
  "› Ask Codex to do anything",
  "  gpt-demo high · 80% context left",
].join("\n") + "\n";
writeFileSync(f("w1C:p1"), codexScreen);

// ---- Claude: alpha/t-0001 (w1A:p1, session 1111…).
const cl = (t, type, content, extra = {}) => ({ type, timestamp: t, sessionId: "s", message: { role: type, content }, ...extra });
writeFileSync(join(claudeDir, "proj/11111111-1111-1111-1111-111111111111.jsonl"), jl([
  cl(iso(3, 14), "user", "<command-name>/clear</command-name>", { isMeta: true }),
  cl(iso(3, 15, 5), "user", "Please add a health check endpoint to the widget service."),
  cl(iso(3, 16, 40), "assistant", [{ type: "text", text: "I'll add a /healthz handler that returns 200 when the store is reachable." }]),
  cl(iso(3, 17), "assistant", [{ type: "tool_use", id: "x", name: "Bash", input: { command: "go test ./..." } }]),
  cl(iso(3, 18), "user", [{ type: "tool_result", tool_use_id: "x", content: "ok  example.com/widgets  0.12s" }]),
  cl(iso(3, 20), "assistant", [{ type: "text", text: "Done: the endpoint is in server.go with a test." }]),
]));
writeFileSync(f("w1A:p1"), [
  "> Please add a health check endpoint to the widget service.",
  "",
  "⏺ I'll add a /healthz handler that returns 200 when the store is reachable.",
  "",
  "⏺ Bash(go test ./...)",
  "  ⎿  ok  example.com/widgets  0.12s",
  "",
  "⏺ Done: the endpoint is in server.go with a test.",
  "",
].join("\n"));

// ---- Fallback: alpha/t-0002 (w1B:p1, Claude session 3333… with no transcript).
writeFileSync(f("w1B:p1"), "> An older request that was on screen when the window opened.\n\n⏺ An older answer.\n");

// ---- opencode: the alpha coordinator (w1Z:p1), session ses_stamps.
const panes = JSON.parse(readFileSync(join(stub, "panes.json"), "utf8"));
const oc = panes.result.panes.find((p) => p.pane_id === "w1Z:p1");
oc.agent = "opencode";
oc.agent_session = { agent: "opencode", value: "ses_stamps" };
const paneFile = join(tmp, "panes.json");
writeFileSync(paneFile, JSON.stringify(panes));
writeFileSync(f("w1Z:p1"), [
  "  ┃  Summarise the open pull requests for the widgets repo.",
  "  ┃",
  "",
  "     There are two open pull requests: one adds caching, one fixes a typo.",
  "",
  "     ▣  Build · fixture-model · 4.2s",
  "",
].join("\n"));
const q = (s) => s.replace(/'/g, "''");
function makeDB() {
  const m = (id, role, t) => `('${id}','ses_stamps',${t},${t},'${q(JSON.stringify({ role, time: { created: t } }))}')`;
  const p = (id, mid, t, data) => `('${id}','${mid}','ses_stamps',${t},${t},'${q(JSON.stringify(data))}')`;
  execFileSync("sqlite3", [db, [
    "CREATE TABLE message (id TEXT PRIMARY KEY, session_id TEXT, time_created INTEGER, time_updated INTEGER, data TEXT);",
    "CREATE TABLE part (id TEXT PRIMARY KEY, message_id TEXT, session_id TEXT, time_created INTEGER, time_updated INTEGER, data TEXT);",
    `INSERT INTO message VALUES ${m("m1", "user", ms(1, 30))}, ${m("m2", "assistant", ms(1, 31))};`,
    `INSERT INTO part VALUES ${p("p1", "m1", ms(1, 30), { type: "text", text: "Summarise the open pull requests for the widgets repo." })},`,
    `${p("p0", "m1", ms(1, 30), { type: "text", synthetic: true, text: "Called the read tool with the following input" })},`,
    `${p("p2", "m2", ms(1, 32), { type: "text", text: "There are two open pull requests: one adds caching, one fixes a typo.", time: { start: ms(1, 32) } })};`,
  ].join("\n")]);
}

let url, srv, browser;
before(async () => {
  const port = await freePort();
  url = `http://127.0.0.1:${port}`;
  // No opencode database yet: S8 starts with it missing.
  srv = startServer(port, stubLog, ["--claude-dir", claudeDir, "--codex-dir", codexDir, "--opencode-db", db], { STUB_SCREENS: screens, STUB_PANES: paneFile });
  await waitFor(async () => (await (await fetch(url + "/api/state")).json()).threads.length > 0);
  browser = await chromium.launch();
});
after(async () => {
  writeFileSync(join(artifacts, "stamps.json"), JSON.stringify(out, null, 2) + "\n");
  await browser?.close();
  srv?.kill();
  rmSync(tmp, { recursive: true, force: true });
});

// open: a page in a context of its own (each holds a few streams, and
// Chromium allows six connections per host per context), in UTC+7, a new
// browser profile: Times on by default.
async function open() {
  const ctx = await browser.newContext({ timezoneId: "Asia/Bangkok", viewport: { width: 1440, height: 900 } });
  const page = await ctx.newPage();
  page.errors = [];
  page.on("pageerror", (e) => page.errors.push(e.message));
  await page.goto(url + "/");
  await page.waitForSelector("svg g.node.thread");
  return page;
}
async function win(page, key) {
  await page.evaluate((k) => window.HDThreadWin.open(k), key);
  const w = page.locator(`.hwin[data-win="thread:${key}"]`);
  await w.locator(".screen .tl").first().waitFor({ timeout: 10_000 });
  return w;
}
// Each row of a screen: its text, stamp, stamp source and hover text.
const rows = (scope) => scope.locator(".screen").evaluate((pre) => [...pre.querySelectorAll(".tl")].map((t) => ({
  text: t.textContent, ts: t.dataset.ts || "", src: t.dataset.tsSrc || "", title: t.title || "",
  shown: getComputedStyle(t, "::before").content,
})));
const stampOf = (rs, re) => rs.find((r) => re.test(r.text));
const stamped = (rs) => rs.filter((r) => r.ts).map((r) => [r.text.trim().slice(0, 30), r.ts]);
const api = async (path) => { const t0 = Date.now(); const j = await (await fetch(url + path)).json(); j.took = Date.now() - t0; return j; };
const globalBtn = (page) => page.locator("#ts-toggle");
// Done with a page: its context goes with it.
async function done(page) {
  await page.context().close();
}

test("stamps come from each transcript and land on the first row of each message", async () => {
  const page = await open();
  // On by default in a new browser.
  assert.equal(await globalBtn(page).getAttribute("aria-pressed"), "true", "on by default");
  const cw = await win(page, "alpha/t-0003");
  await waitFor(async () => stampOf(await rows(cw), /Second answer/)?.ts);
  // Off everywhere, and that choice is remembered.
  await globalBtn(page).click();
  assert.equal(await globalBtn(page).getAttribute("aria-pressed"), "false");
  await waitFor(async () => stamped(await rows(cw)).length === 0);
  await page.reload();
  await page.waitForSelector("svg g.node.thread");
  assert.equal(await globalBtn(page).getAttribute("aria-pressed"), "false", "off is remembered");
  const cw2 = await win(page, "alpha/t-0003");
  await page.waitForTimeout(1500);
  assert.equal(stamped(await rows(cw2)).length, 0, "no stamps after a reload while off");
  await globalBtn(page).click();
  assert.equal(await globalBtn(page).getAttribute("aria-pressed"), "true");

  // S1-S3, Codex.
  let rs = await waitFor(async () => { const r = await rows(cw2); return stampOf(r, /Second answer/)?.ts && r; });
  out.codex = stamped(rs);
  assert.equal(stampOf(rs, /Read README\.md and main\.go, then/).ts, "12:02");
  assert.equal(stampOf(rs, /The widget service reads/).ts, "12:03");
  assert.equal(stampOf(rs, /Second answer/).ts, "12:07");
  for (const re of [/HTTP server on the configured/, /It has no tests yet/, /Explored/, /Read README\.md, main\.go/, /› ok/, /no transcript record/, /Ask Codex to do anything/, /OpenAI Codex/])
    assert.equal(stampOf(rs, re).ts, "", "no stamp on: " + re);
  assert.deepEqual(stamped(rs).map((x) => x[1]), ["12:02", "12:03", "12:07"]);
  const first = stampOf(rs, /The widget service reads/);
  assert.equal(first.src, "transcript");
  assert.match(first.title, /2026/);
  assert.match(first.title, /12:03:20/);
  assert.match(first.title, /Codex/);
  assert.notEqual(first.shown, "none", "the gutter is drawn");
  // Rows line up: a stamped row and an unstamped one start at the same x.
  const xs = await cw2.locator(".screen").evaluate((pre) => {
    const ls = [...pre.querySelectorAll(".tl")];
    const a = ls.find((t) => t.dataset.ts), b = ls.find((t) => !t.dataset.ts && /HTTP server/.test(t.textContent));
    const x = (e) => {
      const n = document.createTreeWalker(e, NodeFilter.SHOW_TEXT).nextNode();
      const r = document.createRange();
      r.setStart(n, 0); r.setEnd(n, 1);
      return r.getBoundingClientRect().left;
    };
    return [x(a), x(b)];
  });
  assert.ok(Math.abs(xs[0] - xs[1]) < 2, "text columns line up: " + xs);
  await cw2.screenshot({ path: join(artifacts, "stamps-codex.png") });

  // Claude.
  const aw = await win(page, "alpha/t-0001");
  rs = await waitFor(async () => { const r = await rows(aw); return stampOf(r, /Done: the endpoint/)?.ts && r; });
  out.claude = stamped(rs);
  assert.deepEqual(stamped(rs).map((x) => x[1]), ["10:15", "10:16", "10:20"]);
  assert.equal(stampOf(rs, /Please add a health check/).ts, "10:15");
  assert.equal(stampOf(rs, /I'll add a \/healthz/).ts, "10:16");
  assert.equal(stampOf(rs, /Done: the endpoint/).ts, "10:20");
  assert.equal(stampOf(rs, /Bash\(go test/).ts, "");
  assert.ok(rs.every((r) => r.src !== "seen"), "no fallback while the transcript reads");
  await aw.screenshot({ path: join(artifacts, "stamps-claude.png") });

  // S9: the side panel's screen.
  await page.evaluate(() => window.hd.select("alpha/t-0003"));
  const panel = page.locator("#p-chat");
  rs = await waitFor(async () => { const r = await rows(panel); return stampOf(r, /Second answer/)?.ts && r; });
  assert.equal(stampOf(rs, /The widget service reads/).ts, "12:03");
  assert.deepEqual(page.errors, []);
  await done(page);
});

test("transcripts are read incrementally", async () => {
  // S7
  const path = "/api/thread/alpha/t-0003/stamps";
  const a = await api(path);
  assert.equal(a.source, "codex");
  assert.equal(a.from, 0);
  assert.equal(a.messages.length, 4, "injected context skipped");
  const b = await api(`${path}?gen=${a.gen}&after=${a.total}`);
  assert.equal(b.read, 0, "nothing appended, nothing read");
  assert.equal(b.messages.length, 0);
  const line = JSON.stringify(cx(iso(5, 9), "assistant", "A third answer, appended after the first read.")) + "\n";
  appendFileSync(codexFile, line);
  const c = await api(`${path}?gen=${a.gen}&after=${a.total}`);
  assert.equal(c.gen, a.gen);
  assert.equal(c.read, Buffer.byteLength(line), "only the appended bytes");
  assert.equal(c.from, a.total);
  assert.deepEqual(c.messages.map((m) => m.text), ["A third answer, appended after the first read."]);
  // A half-written line waits for its end.
  const half = JSON.stringify(cx(iso(5, 10), "user", "Half a line then the rest of it arrives."));
  appendFileSync(codexFile, half.slice(0, 20));
  const d = await api(`${path}?gen=${a.gen}&after=${c.total}`);
  assert.equal(d.messages.length, 0);
  appendFileSync(codexFile, half.slice(20) + "\n");
  const e = await api(`${path}?gen=${a.gen}&after=${c.total}`);
  assert.deepEqual(e.messages.map((m) => m.text), ["Half a line then the rest of it arrives."]);
  assert.equal(e.read, Buffer.byteLength(half) + 1);
  out.incremental = { first: a.read, none: b.read, appended: c.read, line: Buffer.byteLength(line) };

  // The window picks the new message up when its row arrives.
  const page = await open();
  const cw = await win(page, "alpha/t-0003");
  writeFileSync(f("w1C:p1"), codexScreen.replace("› Ask Codex", "• A third answer, appended after the first read.\n\n› Ask Codex"));
  const rs = await waitFor(async () => { const r = await rows(cw); return stampOf(r, /A third answer/)?.ts && r; });
  assert.equal(stampOf(rs, /A third answer/).ts, "12:09");
  writeFileSync(f("w1C:p1"), codexScreen);
  await done(page);
});

test("without a transcript: the time Dash first saw a row, marked as such", async () => {
  // S4
  const page = await open();
  const w = await win(page, "alpha/t-0002");
  const pre = w.locator(".screen");
  await page.waitForTimeout(1000);
  assert.deepEqual(stamped(await rows(w)), [], "rows already there when the window opened have no time");
  const now = await page.evaluate(() => Date.now());
  appendFileSync(f("w1B:p1"), "\n> A new request that Dash saw arrive.\n\n⏺ Its answer.\n");
  const rs = await waitFor(async () => { const r = await rows(w); return stampOf(r, /A new request that Dash saw/)?.ts && r; });
  const s = stampOf(rs, /A new request that Dash saw/);
  out.fallback = { stamp: s.ts, title: s.title };
  assert.equal(s.src, "seen");
  assert.match(s.ts, /^~\d\d:\d\d$/);
  const hhmm = await page.evaluate((t) => new Date(t).toTimeString().slice(0, 5), now);
  const next = await page.evaluate((t) => new Date(t + 60_000).toTimeString().slice(0, 5), now);
  assert.ok(s.ts === "~" + hhmm || s.ts === "~" + next, `${s.ts} is about now (${hhmm})`);
  assert.match(s.title, /first saw/i);
  assert.match(s.title, /not the time the message was written/i);
  // Dimmer than a transcript stamp.
  const op = await pre.evaluate((p) => { const t = p.querySelector('.tl[data-ts-src="seen"]'); return getComputedStyle(t, "::before").opacity; });
  assert.ok(+op < 1, "dimmer: " + op);
  assert.equal(stampOf(rs, /Its answer/).ts, "", "one stamp per arrival in the same minute");
  await w.screenshot({ path: join(artifacts, "stamps-fallback.png") });
  assert.deepEqual(page.errors, []);
  await done(page);
});

test("the opencode database missing, locked, then readable", async () => {
  // S8
  const path = "/api/project/alpha/stamps";
  const page = await open();
  const w = await win(page, "hub:alpha");
  let r = await api(path);
  out.opencodeMissing = { source: r.source, reason: r.reason };
  assert.equal(r.source, "");
  assert.match(r.reason, /not found/i);
  assert.ok(r.took < 3000);

  makeDB();
  // A writer holds an exclusive lock: readers are refused.
  const locker = spawn("sqlite3", [db], { stdio: ["pipe", "ignore", "ignore"] });
  locker.stdin.write("PRAGMA busy_timeout=0; BEGIN EXCLUSIVE; UPDATE message SET time_updated=time_updated;\n");
  try {
    await waitFor(async () => {
      try { execFileSync("sqlite3", ["-readonly", db, "SELECT 1 FROM message LIMIT 1;"], { stdio: "pipe" }); return false; } catch { return true; }
    });
    r = await waitFor(async () => { const x = await api(path); return /busy|locked/i.test(x.reason) && x; });
    out.opencodeLocked = { source: r.source, reason: r.reason, took: r.took };
    assert.equal(r.source, "");
    assert.ok(r.took < 3000, "a locked database does not hold the request: " + r.took);
    await page.waitForTimeout(500);
    assert.deepEqual(stamped(await rows(w)).filter((x) => !x[1].startsWith("~")), [], "no transcript stamps while locked");
  } finally {
    locker.stdin.end("ROLLBACK;\n");
    await new Promise((res) => locker.on("exit", res));
  }
  r = await waitFor(async () => { const x = await api(path); return x.source === "opencode" && x; });
  assert.deepEqual(r.messages.map((m) => [m.role, m.t]), [["user", ms(1, 30)], ["assistant", ms(1, 32)]]);
  let rs;
  rs = await waitFor(async () => { const x = await rows(w); return stampOf(x, /There are two open pull/)?.ts && x; });
  out.opencode = stamped(rs);
  assert.equal(stampOf(rs, /Summarise the open pull requests/).ts, "08:30");
  assert.equal(stampOf(rs, /There are two open pull/).ts, "08:32");
  assert.equal(stampOf(rs, /Build · fixture-model/).ts, "");
  assert.match(stampOf(rs, /There are two open pull/).title, /opencode/);
  await w.screenshot({ path: join(artifacts, "stamps-opencode.png") });
  assert.deepEqual(page.errors, []);
  await done(page);
});

test("the toggle is kept per window and globally", async () => {
  // S5
  let page = await open();
  assert.equal(await globalBtn(page).getAttribute("aria-pressed"), "true");
  let cw = await win(page, "alpha/t-0003");
  let aw = await win(page, "alpha/t-0001");
  await waitFor(async () => stampOf(await rows(aw), /Done: the endpoint/)?.ts);
  const btn = (w) => w.locator('.st-btn[data-act="times"]');
  assert.equal(await btn(cw).getAttribute("aria-pressed"), "true");
  await btn(cw).dispatchEvent("click");
  assert.equal(await btn(cw).getAttribute("aria-pressed"), "false");
  await waitFor(async () => stamped(await rows(cw)).length === 0);
  assert.ok(stamped(await rows(aw)).length > 0, "the other window keeps its stamps");
  await page.reload();
  await page.waitForSelector("svg g.node.thread");
  cw = await win(page, "alpha/t-0003");
  aw = await win(page, "alpha/t-0001");
  await waitFor(async () => stampOf(await rows(aw), /Done: the endpoint/)?.ts);
  assert.equal(await btn(cw).getAttribute("aria-pressed"), "false", "the window's choice survives a reload");
  assert.equal(stamped(await rows(cw)).length, 0);
  // Global off turns every window off and clears their own choices.
  await globalBtn(page).click();
  await waitFor(async () => stamped(await rows(aw)).length === 0);
  assert.equal(await btn(aw).getAttribute("aria-pressed"), "false");
  await globalBtn(page).click();
  await waitFor(async () => stampOf(await rows(cw), /Second answer/)?.ts && stampOf(await rows(aw), /Done: the endpoint/)?.ts);
  assert.deepEqual(page.errors, []);
  await done(page);
});

test("raw mode shows no gutter and the same text", async () => {
  // S6
  const page = await open();
  const cw = await win(page, "alpha/t-0003");
  await waitFor(async () => stampOf(await rows(cw), /Second answer/)?.ts);
  const viewText = await cw.locator(".screen").evaluate((p) => p.textContent);
  await cw.locator('.tw-mode [data-mode="raw"]').click();
  await waitFor(async () => (await cw.evaluate((e) => e.dataset.mode)) === "raw");
  const rs = await rows(cw);
  assert.ok(rs.every((r) => r.shown === "none" || r.shown === "normal"), "no gutter drawn in raw mode");
  const pad = await cw.locator(".screen .tl").first().evaluate((t) => getComputedStyle(t).paddingLeft);
  assert.equal(pad, "0px");
  assert.equal(await cw.locator(".screen").evaluate((p) => p.textContent), viewText);
  await cw.screenshot({ path: join(artifacts, "stamps-raw.png") });
  await cw.locator('.tw-mode [data-mode="view"]').click();
  await waitFor(async () => stampOf(await rows(cw), /Second answer/)?.shown !== "none");
  assert.deepEqual(page.errors, []);
  await done(page);
});
