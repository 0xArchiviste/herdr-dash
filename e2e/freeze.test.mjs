// E2E: freezing projects to save memory, and unfreezing them, on the
// generated fake fleet of 30 fictional projects (fleet-fixtures.mjs), with
// the real herdr-dash binary and stubbed herdr-projects / herdr. A freeze is
// a tier-2 bulk action of the Master window (preview, typed count, run): it
// pauses the project, writes a checkpoint of what ran (thread ids, profiles,
// panes, native session ids), closes the coordinator and thread panes, and
// records the project in Dash's frozen state file. Unfreeze resumes the
// project and reopens its coordinator; on request it also brings back the
// threads that ran, resuming their native sessions where it can.
// Artifacts: e2e/artifacts/freeze-*.png and freeze.json.
//
// Ways it could fail, written before the code:
//  F1. A freeze runs without a preview, without the typed count, or runs
//      other commands than the preview showed (wrong pane, another
//      project's pane, a pane closed before the pause).
//  F2. A thread that is working or waiting on a prompt (or a busy
//      coordinator) is stopped without an explicit confirmation; or the
//      preview does not say what will be stopped and the memory it frees.
//  F3. No checkpoint, or one without thread ids, profiles, panes and native
//      session ids; the checkpoint is written after the panes are gone.
//  F4. Frozen is not distinct from paused: a paused-only project shows
//      frozen, a frozen one shows as paused-only, or a plain resume of a
//      frozen project leaves it marked frozen.
//  F5. herdr refuses a pane close with confirmation_required (a worktree
//      group) and the freeze either hides it or closes the group anyway;
//      the pane left open is not flagged.
//  F6. Unfreeze leaves the project paused, does not reopen the coordinator,
//      restarts threads nobody asked for, or (asked) does not resume a
//      native session / does not fall back to `thread restart`.
//  F7. The frozen set is lost when Dash restarts; a frozen project that has
//      live panes again after a restart is not flagged (Attention, API).
//  F8. The audit log misses the freeze or the unfreeze.
//  F9. Freeze candidates: a project with recent activity, one waiting on
//      the user, or one already frozen is suggested; or something is frozen
//      without the user asking.
// F10. The page: no ❄ badge on frozen hubs, frozen hubs not hidden by
//      default, no toggle to show them dimmed, no Frozen filter, no Frozen
//      column or candidates in the Master window, no freed RAM in the
//      Memory map, no Freeze button in the coordinator panel.
// F11. The one-shot register flag does not record projects frozen by hand
//      (no checkpoint), or overwrites an existing entry.
import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { writeFileSync, readFileSync, rmSync, mkdirSync, existsSync, readdirSync } from "node:fs";
import { join } from "node:path";
import { spawnSync } from "node:child_process";
import { chromium } from "playwright";
import { artifacts, startServer, freePort, waitFor, post, repo } from "./helpers.mjs";
import { fleet, NAMES } from "./fleet-fixtures.mjs";
import { FakeProc } from "./fakeproc.mjs";

mkdirSync(artifacts, { recursive: true });
const out = {};
let f, server, url, port, browser, frozenPath, fp, ticker;
const D = 86400e3;
const iso = (msAgo) => new Date(Date.now() - msAgo).toISOString().replace(/\.\d+Z$/, "Z");
const ws = (slug) => `f${String(NAMES.indexOf(slug)).padStart(2, "0")}`;

function start(p) {
  return startServer(p, f.log, ["--root", f.root, "--herdr", join(f.stubDir, "herdr"), "--proc", f.proc, "--fleet-config", f.fleetToml,
    "--frozen-state", frozenPath, "--write-burst", "100", "--write-per-min", "1000"],
  { HERDR_DASH_HERDR_PROJECTS: join(f.stubDir, "herdr-projects"), STUB_PANES: f.panesFile });
}
const getJSON = async (p) => (await fetch(url + p)).json();
const getFleet = () => getJSON("/api/fleet");
const rowOf = async (slug) => (await getFleet()).rows.find((r) => r.slug === slug);
const projOf = async (slug) => (await getJSON("/api/state")).projects.find((p) => p.slug === slug);
const calls = () => readFileSync(f.log, "utf8").split("\n").filter(Boolean);
const writes = (from) => calls().slice(from).filter((l) => !/^herdr-projects (--root \S+ )?(list|thread list|progress)|^herdr (pane (list|read|get|layout|process-info)|agent list|session list)/.test(l));
const preview = (body) => post(url, "/api/fleet/preview", body);
const apply = (body) => post(url, "/api/fleet/apply", body);
const stepOf = (p, slug) => p.steps.find((s) => s.slug === slug);
const auditLines = () => {
  const p = join(f.root, ".fleet", "audit.jsonl");
  return existsSync(p) ? readFileSync(p, "utf8").split("\n").filter(Boolean).map((l) => JSON.parse(l)) : [];
};
const frozenFile = () => JSON.parse(readFileSync(frozenPath, "utf8"));
async function runBatch(prev, confirm) {
  const r = await apply({ token: prev.token, ...(confirm != null ? { confirm: String(confirm) } : {}) });
  assert.equal(r.status, 200, JSON.stringify(r.json));
  return waitFor(async () => {
    const b = await getJSON(`/api/fleet/batch/${r.json.batch}`);
    return b.status !== "running" && b;
  }, 20_000);
}
const panes = () => JSON.parse(readFileSync(f.panesFile, "utf8")).result.panes;
// One pane a line, as herdr prints it: the stub's `pane close` drops a line.
const setPanes = (ps) => writeFileSync(f.panesFile, `{"id":"cli:pane:list","result":{"panes":[\n${ps.map((p) => JSON.stringify(p)).join(",\n")}\n]}}\n`);
const sess = (agent, value) => ({ agent, kind: "id", source: "herdr:" + agent, value });
// Thread lists: make every timestamp of a project's threads old.
function ageThreads(slug, msAgo) {
  const p = join(f.stubDir, `thread-list-${slug}.json`);
  const ts = JSON.parse(readFileSync(p, "utf8"));
  for (const t of ts) for (const k of ["created", "updated", "last_state_change"]) t[k] = iso(msAgo + (k === "created" ? 3600e3 : 0));
  writeFileSync(p, JSON.stringify(ts));
}
function ageCoord(slug, msAgo) {
  const p = join(f.root, slug, ".state/coordinators.json");
  const c = JSON.parse(readFileSync(p, "utf8"));
  c[0].pair_since = iso(msAgo);
  writeFileSync(p, JSON.stringify(c));
}

before(async () => {
  f = fleet();
  // The agents' processes (a fake /proc): the RAM a freeze frees.
  fp = new FakeProc(f.proc);
  for (const [pid, comm, o] of f.procs) fp.add(pid, comm, o);
  fp.write();
  ticker = setInterval(() => fp.advance(), 250);
  frozenPath = join(f.tmp, "dash-config", "frozen.json");
  // Native session ids on a few panes (herdr's agent_session, as Memory
  // Guard records them): nimbus-ops' coordinator and thread run Claude;
  // zephyr-feeds' thread has none (it falls back to `thread restart`).
  // kestrel-ml was frozen by hand earlier: its panes are already closed.
  const ps = panes().filter((p) => !p.pane_id.startsWith(ws("kestrel-ml") + ":"));
  for (const p of ps) {
    if (p.pane_id === `${ws("nimbus-ops")}:c1`) p.agent_session = sess("claude", "coord-sess-11111111");
    if (p.pane_id === `${ws("nimbus-ops")}:p1`) { p.agent_session = sess("claude", "thr-sess-22222222"); p.cwd = "/fleet/wt/nimbus-ops/t-0001"; }
    if (p.pane_id === `${ws("dune-player")}:p1`) { p.agent = "codex"; p.agent_session = sess("codex", "codex-sess-33333333"); }
  }
  setPanes(ps);
  // Freeze candidates: xenon-build (no threads) quiet for 20 days; birch-notes
  // quiet as long but with threads waiting on the user: not a candidate.
  ageCoord("xenon-build", 20 * D);
  ageCoord("birch-notes", 20 * D);
  ageThreads("birch-notes", 20 * D);
  // The one-shot register (F11): two projects frozen by hand earlier, one
  // of them already registered with a note that must stay.
  mkdirSync(join(f.tmp, "dash-config"), { recursive: true });
  writeFileSync(frozenPath, JSON.stringify({ version: 1, projects: { "lumen-docs": { frozen_at: "2026-11-01T00:00:00Z", by: "user@dash", note: "kept" } } }));
  const reg = spawnSync(join(repo, "bin/herdr-dash"), ["--frozen-state", frozenPath, "--freeze-register", "kestrel-ml,lumen-docs"], { encoding: "utf8" });
  assert.equal(reg.status, 0, reg.stderr);
  assert.match(reg.stdout, /kestrel-ml/);
  port = await freePort();
  server = start(port);
  url = `http://127.0.0.1:${port}`;
  await waitFor(async () => (await getFleet()).rows.length === 30, 20_000);
  browser = await chromium.launch();
});

after(async () => {
  clearInterval(ticker);
  await browser?.close();
  server?.kill();
  writeFileSync(join(artifacts, "freeze.json"), JSON.stringify(out, null, 2));
  rmSync(f.tmp, { recursive: true, force: true });
});

test("register: projects frozen by hand, no checkpoint, existing entries kept (F11)", async () => {
  const st = frozenFile();
  assert.equal(st.version, 1);
  assert.equal(st.projects["kestrel-ml"].checkpoint ?? "", "");
  assert.match(st.projects["kestrel-ml"].note, /registered/);
  assert.equal(st.projects["lumen-docs"].note, "kept");
  // Frozen is distinct from paused (F4): kestrel-ml is paused and frozen;
  // in the snapshot and the fleet table it is both.
  const k = await rowOf("kestrel-ml");
  assert.equal(k.status, "paused");
  assert.equal(k.frozen, true);
  assert.equal((await projOf("kestrel-ml")).frozen.checkpoint, false);
  assert.equal((await rowOf("nimbus-ops")).frozen, false);
});

test("ops: freeze and unfreeze are tier 2 (F1)", async () => {
  const ops = await getJSON("/api/fleet/ops");
  const byOp = Object.fromEntries(ops.ops.map((o) => [o.op, o]));
  assert.equal(byOp.freeze.tier, 2);
  assert.equal(byOp.unfreeze.tier, 2);
  const p = (await preview({ op: "freeze", targets: ["nimbus-ops"] })).json;
  assert.equal(p.tier, 2);
  assert.equal(p.needs_confirm, true);
  assert.equal(p.confirm_count, 1);
});

test("freeze refuses working agents unless confirmed, and says what it stops and frees (F2)", async () => {
  const mark = calls().length;
  const p = (await preview({ op: "freeze", targets: ["maple-auth", "aurora-ledger", "delta-forge", "kestrel-ml", "nimbus-ops"] })).json;
  const ma = stepOf(p, "maple-auth");
  assert.equal(ma.verdict, "refuse");
  assert.match(ma.reason, /working/);
  assert.match(ma.reason, /t-0001/);
  assert.match(stepOf(p, "aurora-ledger").reason, /blocked|prompt/);
  assert.match(stepOf(p, "delta-forge").reason, /prompt|blocked/);
  assert.match(stepOf(p, "kestrel-ml").reason, /already frozen/);
  const n = stepOf(p, "nimbus-ops");
  assert.equal(n.verdict, "will");
  assert.match(n.change, /closes 2 panes/);
  assert.match(n.change, /coordinator/);
  assert.match(n.change, /0\.3 GB/);
  assert.match(n.command, /herdr-projects pause nimbus-ops/);
  assert.match(n.command, new RegExp(`herdr pane close ${ws("nimbus-ops")}:p1`));
  // Stopping working agents too: an explicit confirmation turns the refusal
  // into a step that says so.
  const forced = (await preview({ op: "freeze", value: "force", targets: ["maple-auth"] })).json;
  const fm = stepOf(forced, "maple-auth");
  assert.equal(fm.verdict, "will");
  assert.match(fm.change, /stops .*working/);
  assert.notEqual(forced.hash, p.hash);
  assert.deepEqual(writes(mark), [], "a preview runs no command");
  out.refusals = p;
});

test("bulk freeze: typed count, pause, checkpoint, panes closed, audit (F1, F3, F8)", async () => {
  const targets = ["nimbus-ops", "zephyr-feeds", "dune-player"];
  const p = (await preview({ op: "freeze", targets })).json;
  assert.equal(p.confirm_count, 3);
  const mark = calls().length;
  let r = await apply({ token: p.token });
  assert.equal(r.status, 400);
  assert.equal(r.json.code, "confirm_count");
  r = await apply({ token: p.token, confirm: "2" });
  assert.equal(r.status, 400);
  assert.deepEqual(writes(mark), []);
  const b = await runBatch(p, 3);
  assert.equal(b.status, "done", JSON.stringify(b));
  assert.deepEqual(b.results.map((x) => [x.slug, x.result]), targets.map((s) => [s, "ok"]));
  const n = ws("nimbus-ops"), z = ws("zephyr-feeds"), d = ws("dune-player");
  assert.deepEqual(writes(mark), [
    `herdr-projects --root ${f.root} pause nimbus-ops`, `herdr pane close ${n}:p1`, `herdr pane close ${n}:c1`,
    `herdr-projects --root ${f.root} pause zephyr-feeds`, `herdr pane close ${z}:p1`, `herdr pane close ${z}:c1`,
    `herdr-projects --root ${f.root} pause dune-player`, `herdr pane close ${d}:p1`, `herdr pane close ${d}:c1`,
  ]);
  // The checkpoint: written before the panes went, with what ran.
  const st = frozenFile().projects["nimbus-ops"];
  assert.ok(st.frozen_at && st.batch === b.batch, JSON.stringify(st));
  assert.ok(st.freed_rss >= 290e6, "the RSS its panes held");
  assert.ok(existsSync(st.checkpoint), st.checkpoint);
  const cp = JSON.parse(readFileSync(st.checkpoint, "utf8"));
  assert.equal(cp.slug, "nimbus-ops");
  assert.equal(cp.status_before, "active");
  assert.deepEqual(cp.coordinators.map((c) => [c.pane, c.agent, c.session]), [[`${n}:c1`, "claude", "coord-sess-11111111"]]);
  assert.deepEqual(cp.threads.map((t) => [t.id, t.profile, t.pane, t.agent, t.session, t.live]), [["t-0001", "claude", `${n}:p1`, "claude", "thr-sess-22222222", "idle"]]);
  assert.equal(cp.threads[0].cwd, "/fleet/wt/nimbus-ops/t-0001");
  assert.equal(JSON.parse(readFileSync(frozenFile().projects["dune-player"].checkpoint, "utf8")).threads[0].session, "codex-sess-33333333");
  assert.equal(JSON.parse(readFileSync(frozenFile().projects["zephyr-feeds"].checkpoint, "utf8")).threads[0].session, "");
  // Frozen in the table and the snapshot; the panes are gone.
  await waitFor(async () => (await rowOf("nimbus-ops")).frozen && (await rowOf("nimbus-ops")).status === "paused", 10_000);
  assert.ok(!panes().some((x) => x.pane_id.startsWith(n + ":")));
  const pj = await projOf("nimbus-ops");
  assert.equal(pj.frozen.live, 0);
  assert.equal(pj.frozen.checkpoint, true);
  // The audit: one freeze line per project.
  const lines = auditLines().filter((l) => l.batch === b.batch);
  assert.deepEqual(lines.map((l) => [l.op, l.target, l.result]), targets.map((s) => ["freeze", s, "ok"]));
  assert.match(lines[0].output, /checkpoint/);
  assert.match(lines[0].output, /closed 2 panes/);
  out.freeze = { batch: b, checkpoint: cp };
});

test("a paused-only project is not frozen; a plain resume of a frozen one is refused (F4)", async () => {
  const p = (await preview({ op: "resume", targets: ["nimbus-ops"] })).json;
  assert.equal(stepOf(p, "nimbus-ops").verdict, "refuse");
  assert.match(stepOf(p, "nimbus-ops").reason, /frozen/);
  const u = (await preview({ op: "unfreeze", targets: ["cedar-sdk"] })).json;
  assert.equal(stepOf(u, "cedar-sdk").verdict, "refuse");
  assert.match(stepOf(u, "cedar-sdk").reason, /not frozen/);
});

test("a worktree group refusal leaves the pane open and flags it (F5)", async () => {
  const r = ws("raven-mail");
  writeFileSync(join(f.stubDir, `close-confirm-${r}_p1`), "");
  try {
    const p = (await preview({ op: "freeze", targets: ["raven-mail"] })).json;
    const b = await runBatch(p, 1);
    assert.equal(b.results[0].result, "ok");
    assert.match(b.results[0].output, /left open/);
    assert.match(b.results[0].output, /worktree group/);
    await waitFor(async () => (await projOf("raven-mail")).frozen?.live === 1, 10_000);
    const t = await getFleet();
    const item = t.attention.find((a) => a.slug === "raven-mail" && a.kind === "frozen-live");
    assert.ok(item, JSON.stringify(t.attention.map((a) => [a.slug, a.kind])));
    assert.match(item.text, /frozen/i);
    const fz = await getJSON("/api/frozen");
    assert.deepEqual(fz.warnings.map((w) => [w.slug, w.panes.map((x) => x.pane)]), [["raven-mail", [`${r}:p1`]]]);
  } finally {
    rmSync(join(f.stubDir, `close-confirm-${r}_p1`), { force: true });
  }
});

test("unfreeze: resume and reopen the coordinator only, by default (F6, F8)", async () => {
  const p = (await preview({ op: "unfreeze", targets: ["zephyr-feeds"] })).json;
  const s = stepOf(p, "zephyr-feeds");
  assert.equal(s.verdict, "will");
  assert.equal(s.command, "herdr-projects resume zephyr-feeds; herdr-projects open zephyr-feeds");
  assert.match(s.change, /coordinator/);
  const mark = calls().length;
  const b = await runBatch(p, 1);
  assert.equal(b.results[0].result, "ok", JSON.stringify(b));
  assert.deepEqual(writes(mark), [`herdr-projects --root ${f.root} resume zephyr-feeds`, `herdr-projects --root ${f.root} open zephyr-feeds`]);
  assert.equal(frozenFile().projects["zephyr-feeds"], undefined);
  await waitFor(async () => { const r = await rowOf("zephyr-feeds"); return r.status === "active" && !r.frozen; }, 10_000);
  const l = auditLines().find((x) => x.batch === b.batch);
  assert.equal(l.op, "unfreeze");
  assert.equal(l.result, "ok");
});

test("unfreeze with threads: native sessions resumed, the rest restarted (F6)", async () => {
  // Freeze zephyr-feeds again so one of the two has no session.
  setPanes([...panes(), { agent: "claude", agent_status: "idle", cwd: "/fleet/zephyr-feeds", pane_id: `${ws("zephyr-feeds")}:c1`, tab_id: `${ws("zephyr-feeds")}:t0`, workspace_id: ws("zephyr-feeds"), tokens: { hp_project: "zephyr-feeds", hp_sub: "idle" } },
    { agent: "claude", agent_status: "idle", cwd: "/fleet/wt", pane_id: `${ws("zephyr-feeds")}:p1`, tab_id: `${ws("zephyr-feeds")}:t1`, workspace_id: ws("zephyr-feeds") }]);
  await waitFor(async () => (await rowOf("zephyr-feeds")).coordinator.state === "idle", 10_000);
  await runBatch((await preview({ op: "freeze", targets: ["zephyr-feeds"] })).json, 1);
  await waitFor(async () => (await rowOf("zephyr-feeds")).frozen, 10_000);
  const p = (await preview({ op: "unfreeze", value: "threads", targets: ["nimbus-ops", "zephyr-feeds", "dune-player"] })).json;
  const n = stepOf(p, "nimbus-ops");
  assert.match(n.change, /t-0001: resumes claude session thr-sess/);
  assert.match(stepOf(p, "zephyr-feeds").change, /t-0001: thread restart/);
  assert.match(stepOf(p, "dune-player").change, /t-0001: resumes codex session codex-sess/);
  const mark = calls().length;
  const b = await runBatch(p, 3);
  assert.equal(b.status, "done", JSON.stringify(b));
  assert.ok(b.results.every((x) => x.result === "ok"), JSON.stringify(b.results));
  const w = writes(mark);
  const nm = w.slice(0, 4);
  assert.deepEqual(nm.slice(0, 2), [`herdr-projects --root ${f.root} resume nimbus-ops`, `herdr-projects --root ${f.root} open nimbus-ops`]);
  assert.match(nm[2], /^herdr (workspace|tab) create .*--cwd \/fleet\/wt\/nimbus-ops\/t-0001/);
  assert.match(nm[3], /^herdr agent start hp-nimbus-ops-t-0001 --kind claude --pane \S+ -- --resume thr-sess-22222222$/);
  assert.ok(w.includes(`herdr-projects --root ${f.root} thread restart zephyr-feeds t-0001`), w.join("\n"));
  assert.ok(w.some((l) => /^herdr agent start hp-dune-player-t-0001 --kind codex --pane \S+ -- resume codex-sess-33333333$/.test(l)), w.join("\n"));
  out.unfreezeThreads = { plan: p, writes: w };
});

test("candidates: quiet projects with nothing waiting on you, suggested only (F9)", async () => {
  const t = await getFleet();
  const c = t.candidates;
  assert.ok(Array.isArray(c));
  const slugs = c.map((x) => x.slug);
  assert.ok(slugs.includes("xenon-build"), JSON.stringify(c));
  assert.ok(!slugs.includes("birch-notes"), "threads wait on the user");
  assert.ok(!slugs.includes("garnet-api"), "recent activity");
  assert.ok(!slugs.includes("kestrel-ml") && !slugs.includes("raven-mail"), "already frozen");
  const x = c.find((y) => y.slug === "xenon-build");
  assert.ok(x.idle_days >= 19 && x.idle_days <= 21, JSON.stringify(x));
  assert.ok(Math.abs(x.rss - 300e6) < 1e5, String(x.rss)); // whole pages
  assert.equal(t.candidate_days, 14);
  assert.equal((await rowOf("xenon-build")).frozen, false, "a suggestion freezes nothing");
  out.candidates = c;
});

test("the page: badge, hidden by default, toggle, filter, Master column, candidates, Memory map, panel button (F10)", async () => {
  const ctx = await browser.newContext({ viewport: { width: 1440, height: 900 } });
  const page = await ctx.newPage();
  const errors = [];
  page.on("pageerror", (e) => errors.push(e.message));
  await page.goto(url + "/");
  await page.waitForFunction(() => window.hd?.state().projects.length === 30);
  // Frozen hubs are off the graph by default.
  await page.waitForSelector('g.node.hub[data-key="hub:cedar-sdk"]');
  assert.equal(await page.$('g.node.hub[data-key="hub:kestrel-ml"]'), null);
  // The toggle shows them dimmed, with the badge.
  await page.click("#show-frozen");
  await page.waitForSelector('g.node.hub.frozen[data-key="hub:kestrel-ml"]');
  assert.equal(await page.textContent('g.node.hub[data-key="hub:kestrel-ml"] text.frozen-badge'), "❄");
  assert.equal(await page.$('g.node.hub.frozen[data-key="hub:cedar-sdk"]'), null);
  await page.screenshot({ path: join(artifacts, "freeze-graph.png") });
  // The Frozen filter: only frozen projects' hubs.
  await page.click("#show-frozen");
  await page.selectOption("#f-state", "frozen");
  await page.waitForSelector('g.node.hub[data-key="hub:kestrel-ml"]');
  await page.waitForFunction(() => !document.querySelector('g.node.hub[data-key="hub:cedar-sdk"]'));
  await page.selectOption("#f-state", "");
  // The Master window: Frozen column, candidates, a row's Freeze button.
  await page.click("#master-open");
  const W = '.hwin[data-win="master"]';
  await page.fill(`${W} #fl-q`, "kestrel");
  await page.waitForSelector(`${W} #fl-table tr[data-slug="kestrel-ml"] .fl-frozen`);
  await page.fill(`${W} #fl-q`, "");
  await page.waitForSelector(`${W} #fl-cands li[data-slug="xenon-build"]`);
  assert.match(await page.textContent(`${W} #fl-cands li[data-slug="xenon-build"]`), /20 d|19 d|21 d/);
  await page.screenshot({ path: join(artifacts, "freeze-master.png") });
  await page.click(`${W} #fl-cands li[data-slug="xenon-build"] button.fl-freeze`);
  await page.waitForSelector(`${W} #fl-dlg .fl-plan tr[data-slug="xenon-build"][data-verdict="will"]`);
  assert.equal(await page.isDisabled(`${W} #fl-dlg #fl-run`), true, "tier 2: typed count first");
  await page.fill(`${W} #fl-dlg #fl-confirm`, "1");
  await page.click(`${W} #fl-dlg #fl-run`);
  await page.waitForSelector(`${W} #fl-dlg .fl-results[data-status="done"]`, { timeout: 20_000 });
  await page.click(`${W} #fl-dlg #fl-dlg-close`);
  await waitFor(async () => (await rowOf("xenon-build")).frozen, 10_000);
  // The Memory map: RAM freed by freezing, an estimate.
  await page.evaluate(() => window.HDMemory?.open?.());
  await page.waitForSelector("#mm-frozen");
  assert.match(await page.textContent("#mm-frozen"), /Frozen: \d+ projects? .*freed/);
  await page.screenshot({ path: join(artifacts, "freeze-memory.png") });
  // The coordinator panel's button opens the same dialog.
  await page.evaluate(() => window.hd.select("hub:cedar-sdk"));
  await page.waitForSelector('#p-actions button[data-act="freeze"]');
  // The panel slides in and re-renders its actions with each snapshot: a DOM click.
  await page.dispatchEvent('#p-actions button[data-act="freeze"]', "click");
  await page.waitForSelector(`${W} #fl-dlg .fl-plan tr[data-slug="cedar-sdk"]`);
  await page.click(`${W} #fl-dlg #fl-dlg-close`);
  await page.evaluate(() => window.hd.select("hub:kestrel-ml"));
  await page.waitForSelector('#p-actions button[data-act="unfreeze"]');
  assert.deepEqual(errors, []);
  await ctx.close();
});

test("stays frozen across a Dash restart; live panes after a restart are flagged (F7)", async () => {
  server.kill();
  await new Promise((r) => setTimeout(r, 300));
  // While Dash is down, herdr "restores" an agent of a frozen project.
  const k = ws("kestrel-ml");
  setPanes([...panes(), { agent: "claude", agent_status: "idle", cwd: "/fleet/kestrel-ml", pane_id: `${k}:c1`, tab_id: `${k}:t0`, workspace_id: k, tokens: { hp_project: "kestrel-ml", hp_sub: "" } }]);
  writeFileSync(join(f.root, "kestrel-ml", ".state/coordinators.json"), JSON.stringify([{ pane_id: `${k}:c1`, tab_id: `${k}:t0`, agent: "claude", state_change_seq: 1, pair_since: iso(60e3), agent_session: "" }]));
  port = await freePort();
  server = start(port);
  url = `http://127.0.0.1:${port}`;
  await waitFor(async () => (await getFleet()).rows.length === 30, 20_000);
  for (const s of ["kestrel-ml", "lumen-docs", "raven-mail", "xenon-build"]) assert.equal((await rowOf(s)).frozen, true, s);
  const fz = await waitFor(async () => { const j = await getJSON("/api/frozen"); return j.warnings.some((w) => w.slug === "kestrel-ml") && j; }, 10_000);
  assert.ok(fz.projects.some((p) => p.slug === "kestrel-ml"));
  const t = await getFleet();
  assert.ok(t.attention.some((a) => a.slug === "kestrel-ml" && a.kind === "frozen-live"));
  assert.ok(fz.freed_rss > 0);
  out.restart = fz;
});
