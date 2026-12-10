// E2E: a thread's progress starts over when it gets new work. The real
// herdr-dash binary runs against a writable copy of the fixtures with
// stubbed herdr-projects / herdr / gh; the test plays the agent's side by
// writing the files herdr-projects would: the task file's follow-ups, the
// pane's progress record in <root>/.progress/, the thread list row, and the
// pane's agent status.
// Artifacts: e2e/artifacts/progress-reset-*.png and progress-reset.json.
//
// Ways it could fail, written before it existed:
//  R1. A follow-up (`thread prompt` from the coordinator or a routine, which
//      herdr-projects appends to threads/<id>.task.md) leaves the old "100%
//      Done" (or any old percent) on show until the agent reports again.
//  R2. A prompt or a Next line sent from Dash leaves the old percent up.
//  R3. The user types in the pane: the agent goes from idle or done back to
//      working, and the old percent stays.
//  R4. The reset shows a wrong state: a 0% bar that reads as "no progress",
//      no start time for the new task, or the old activity text.
//  R5. The previous run's final percent is lost, or shown in the bar
//      instead of in the timeline.
//  R6. The next report is ignored (the reset sticks), or the reset comes
//      back after it (flicker between the old and the new value).
//  R7. Flicker from status noise: a short idle blip mid-turn, or an answered
//      permission prompt (blocked → working), resets the bar.
//  R8. An old follow-up, already reported on, resets the bar again; a task
//      file whose follow-ups carry no timestamp resets it at all.
//  R9. Only one view changes: the Threads view card, the graph node's
//      tooltip, the side panel and the Master window (last activity) must
//      all agree.
import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, writeFileSync, readFileSync, cpSync, mkdirSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { chromium } from "playwright";
import { td, stub, artifacts, startServer, freePort, waitFor, post } from "./helpers.mjs";

mkdirSync(artifacts, { recursive: true });
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const tmp = mkdtempSync(join(tmpdir(), "herdr-dash-reset-"));
const root = join(tmp, "root"), stubDir = join(tmp, "stub"), screens = join(tmp, "screens"), log = join(tmp, "calls");
const DWELL = 3; // --new-work-after, seconds
let server, base, browser;
const out = {};
const now = () => Math.floor(Date.now() / 1000);
const iso = (s) => new Date(s * 1000).toISOString().replace(/\.\d{3}Z$/, "Z");

// The agent's own report, as `herdr-projects report` writes it.
function record(pane, terminal, percent, activity, reportedAt, extra = {}) {
  mkdirSync(join(root, ".progress"), { recursive: true });
  writeFileSync(join(root, ".progress", `${pane.replace(":", "_")}-0f0f0f0f.json`), JSON.stringify({
    socket: "/fake/herdr.sock", pane_id: pane, terminal_id: terminal, agent: "claude", activity, percent,
    reported_at: reportedAt, reminded_at: reportedAt, session_started_at: 1, session_id: "", ...extra }));
}
// The thread list row herdr-projects' ticker copies from the record.
function row(id, fields) {
  const f = join(stubDir, "thread-list-alpha.json");
  const list = JSON.parse(readFileSync(f, "utf8"));
  Object.assign(list.find((t) => t.id === id), fields);
  writeFileSync(f, JSON.stringify(list));
}
const status = (pane, s) => writeFileSync(join(screens, pane.replace(":", "_") + ".status"), s);
const state = async () => (await (await fetch(base + "/api/state")).json());
const thread = async (key) => (await state()).threads.find((t) => t.key === key);
// What herdr-projects' append_follow_up writes.
function followUp(id, text, at) {
  const f = join(root, "alpha", "threads", id + ".task.md");
  let s = "";
  try { s = readFileSync(f, "utf8"); } catch {}
  if (!s.split("\n").some((l) => l.trim() === "## Follow-ups")) s += (s && !s.endsWith("\n") ? "\n" : "") + "\n## Follow-ups\n";
  s += `\n### ${iso(at)}\n\n${text}\n`;
  writeFileSync(f, s);
}
// n polls' worth of state, to catch a value that comes back.
async function steady(key, check, polls = 4) {
  for (let i = 0; i < polls; i++) {
    const t = await thread(key);
    check(t);
    await sleep(1000);
  }
}

before(async () => {
  cpSync(join(td, "root"), root, { recursive: true });
  cpSync(stub, stubDir, { recursive: true });
  mkdirSync(screens, { recursive: true });
  writeFileSync(log, "");
  // Terminal ids on the panes, as herdr lists them, so records match.
  const pf = join(stubDir, "panes.json");
  const panes = JSON.parse(readFileSync(pf, "utf8"));
  for (const p of panes.result.panes) p.terminal_id = "term_" + p.pane_id.replace(/\W/g, "");
  writeFileSync(pf, JSON.stringify(panes));
  const t = now();
  // t-0003: finished, "100% Done", reported ten minutes ago; its pane is done.
  record("w1C:p1", "term_w1Cp1", 100, "Done", t - 600);
  writeFileSync(join(root, "alpha", "threads", "t-0003.task.md"), "Ship the widget.\n");
  // t-0001: at work, "40% Testing changes", reported five minutes ago.
  record("w1A:p1", "term_w1Ap1", 40, "Testing changes", t - 300);
  const port = await freePort();
  server = startServer(port, log, ["--root", root, "--new-work-after", DWELL + "s"],
    { HERDR_DASH_HERDR_PROJECTS: join(stubDir, "herdr-projects"), STUB_PANES: pf, STUB_SCREENS: screens });
  base = `http://127.0.0.1:${port}`;
  await waitFor(async () => (await thread("alpha/t-0003"))?.percent === 100, 15_000);
  browser = await chromium.launch();
});

after(async () => {
  writeFileSync(join(artifacts, "progress-reset.json"), JSON.stringify(out, null, 2));
  await browser?.close();
  server?.kill();
  rmSync(tmp, { recursive: true, force: true });
});

test("R8: follow-ups without a time, or already reported on, do not reset", async () => {
  // t-0001's fixture task file has a Follow-ups section with no timestamps.
  await steady("alpha/t-0001", (t) => { assert.equal(t.percent, 40); assert.equal(t.run_started, undefined); }, 2);
  // A follow-up older than the last report: the agent already took it in.
  followUp("t-0003", "Old follow-up, reported on since.", now() - 900);
  await steady("alpha/t-0003", (t) => { assert.equal(t.percent, 100); assert.equal(t.activity, "Done"); assert.equal(t.run_started, undefined); }, 3);
});

test("R1, R4, R5, R9: a follow-up resets a Done thread in every view", async () => {
  const at = now();
  followUp("t-0003", "Also handle the zephyr edge case.", at);
  const t = await waitFor(async () => { const x = await thread("alpha/t-0003"); return x.run_started ? x : null; });
  out.followUp = t;
  assert.equal(t.percent, 0, "no estimate yet");
  assert.equal(t.activity, "", "the old activity is gone");
  assert.equal(t.run_started, iso(at), "the new task's start time");
  assert.equal(t.prev_percent, 100);
  assert.ok(Date.parse(t.last_activity) >= at * 1000, "last activity moves to the new work");
  // The Master window's row sees the new activity too.
  const fl = await (await fetch(base + "/api/fleet")).json();
  const alpha = fl.rows.find((r) => r.slug === "alpha");
  assert.ok(Date.parse(alpha.last_activity) >= at * 1000, "Master window: last activity");
  // The timeline keeps the previous run's final percent.
  const tl = await (await fetch(base + "/api/project/alpha/timeline")).json();
  const ev = tl.threads["t-0003"].find((e) => e.type === "newwork");
  out.newworkEvent = ev;
  assert.ok(ev, "a New work event");
  assert.equal(ev.at, iso(at));
  assert.match(ev.text, /100%/);

  const page = await browser.newPage({ viewport: { width: 1400, height: 900 } });
  await page.goto(base);
  await page.waitForFunction(() => window.hd?.state().threads.length > 0);
  // Side panel.
  await page.evaluate(() => window.hd.select("alpha/t-0003"));
  const head = page.locator("#p-head");
  await head.getByText(/no estimate yet/i).waitFor();
  assert.equal(await head.locator(".bar:not(.pending) i").count(), 0, "no old bar in the side panel");
  assert.equal(await head.locator(".bar.pending").count(), 1, "an in-progress bar with no estimate");
  assert.match(await head.innerText(), /started/i);
  // Threads view card, with the timeline event.
  await page.evaluate(() => window.hd.select("hub:alpha"));
  const c = page.locator('.tv-card[data-key="alpha/t-0003"]');
  await c.waitFor();
  assert.equal(await c.locator(".tv-pct").innerText(), "—");
  assert.match(await c.locator(".tv-act").innerText(), /New work · no estimate yet/);
  assert.equal(await c.locator(".tv-bar.pending").count(), 1);
  await c.locator(".tv-expand").click();
  await c.locator('.tv-ev[data-type="newwork"]').getByText(/100%/).waitFor();
  await page.screenshot({ path: join(artifacts, "progress-reset-card.png") });
  // Graph node tooltip.
  await page.evaluate(() => {
    const n = window.d3.selectAll("g.node").filter((d) => d.id === "alpha/t-0003").node();
    n.dispatchEvent(new MouseEvent("mouseenter", { bubbles: true, clientX: 300, clientY: 300 }));
  });
  const tip = await page.waitForFunction(() => { const t = document.querySelector("#tip"); return t && !t.hidden && /New work/.test(t.textContent) ? t.textContent : null; });
  assert.doesNotMatch(await tip.jsonValue(), /Done/);
  await page.close();
});

test("R6: the next report is the new progress, and the reset does not come back", async () => {
  const at = now() + 1;
  record("w1C:p1", "term_w1Cp1", 20, "Reading code", at);
  row("t-0003", { percent: 20, activity: "Reading code" });
  const t = await waitFor(async () => { const x = await thread("alpha/t-0003"); return x.percent === 20 ? x : null; });
  assert.equal(t.activity, "Reading code");
  assert.equal(t.run_started, undefined);
  await steady("alpha/t-0003", (x) => { assert.equal(x.percent, 20); assert.equal(x.activity, "Reading code"); });
});

test("R2: a prompt sent from Dash resets at once", async () => {
  record("w1C:p1", "term_w1Cp1", 100, "Done", now() - 2);
  row("t-0003", { percent: 100, activity: "Done" });
  await waitFor(async () => (await thread("alpha/t-0003")).percent === 100);
  const r = await post(base, "/api/thread/alpha/t-0003/prompt", { text: "One more thing: update the changelog." });
  assert.equal(r.status, 200, JSON.stringify(r.json));
  const t = await waitFor(async () => { const x = await thread("alpha/t-0003"); return x.run_started ? x : null; });
  out.dashPrompt = t;
  assert.equal(t.percent, 0);
  assert.equal(t.prev_percent, 100);
});

test("R7: a short idle blip or an answered prompt does not reset", async () => {
  // Answered permission prompt: blocked for a while, then working again.
  status("w1A:p1", "blocked");
  await waitFor(async () => (await thread("alpha/t-0001")).live_status === "blocked");
  await sleep((DWELL + 1) * 1000);
  status("w1A:p1", "working");
  await waitFor(async () => (await thread("alpha/t-0001")).live_status === "working");
  await steady("alpha/t-0001", (t) => { assert.equal(t.percent, 40); assert.equal(t.run_started, undefined); }, 3);
  // A blip: idle for one poll, then working.
  status("w1A:p1", "idle");
  await waitFor(async () => (await thread("alpha/t-0001")).live_status === "idle");
  status("w1A:p1", "working");
  await waitFor(async () => (await thread("alpha/t-0001")).live_status === "working");
  await steady("alpha/t-0001", (t) => { assert.equal(t.percent, 40); assert.equal(t.run_started, undefined); }, 3);
});

test("R3: idle, then working again (the user typed in the pane) resets", async () => {
  status("w1A:p1", "idle");
  await waitFor(async () => (await thread("alpha/t-0001")).live_status === "idle");
  await sleep((DWELL + 1) * 1000);
  const before = now();
  status("w1A:p1", "working");
  const t = await waitFor(async () => { const x = await thread("alpha/t-0001"); return x.run_started ? x : null; });
  out.typed = t;
  assert.equal(t.percent, 0);
  assert.equal(t.activity, "");
  assert.equal(t.prev_percent, 40);
  assert.ok(Date.parse(t.run_started) >= (before - 1) * 1000, "started when it went back to work");
  // The agent's next report takes over.
  record("w1A:p1", "term_w1Ap1", 10, "Assessing task", now() + 1);
  row("t-0001", { percent: 10, activity: "Assessing task" });
  await waitFor(async () => (await thread("alpha/t-0001")).percent === 10);
  await steady("alpha/t-0001", (x) => { assert.equal(x.percent, 10); assert.equal(x.run_started, undefined); });
});
