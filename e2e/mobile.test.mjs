// E2E for the phone layout (static/mobile.js, static/mobile.css): a bottom
// tab bar (Needs you, Threads, Map, Decisions, More), one compact header,
// windows and the panel as full-screen sheets with a Back button.
//
// Ways this could fail, written before the change:
//  M1. A view is out of reach on a phone, or needs more than two taps from
//      the home tab (Needs you): the graph, the Threads list, Decisions,
//      the filters, search, System, Master, Memory, Routing, Night mode and
//      its log, help, a thread and its coordinator, their windows, prompts.
//  M2. The home tab does not answer "what needs me now": the header, the
//      filters and the map push the queue below the fold, or a prompt
//      window opened by itself covers it.
//  M3. Something is wider than the screen (horizontal scroll), or a control
//      is smaller than 44x44 px, on the home tab or in any view.
//  M4. A sheet leaves no clear way back, or Back leaves the page stuck
//      behind an overlay; or a sheet hides the tab bar, so the other views
//      are out of reach until it is closed.
//  M5. The on-screen keyboard hides the input box of a thread window or
//      the panel (simulated by shrinking the viewport's height).
//  M6. A prompt cannot be answered from the phone with one big button, or
//      the answer sends other keys than the option's.
//  M7. Desktop and tablet change: the phone layer must leave the page as it
//      was at 1440 and 768 px (same pixels with and without it).
//  M8. The safe areas are ignored: the tab bar sits under the home
//      indicator.
//
// Artifacts: e2e/artifacts/mobile-<width>-<view>.png and mobile.json.
import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, writeFileSync, mkdirSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { chromium } from "playwright";
import { artifacts, freePort, startServer, waitFor, stubLogger, td } from "./helpers.mjs";

mkdirSync(artifacts, { recursive: true });
const tmp = mkdtempSync(join(tmpdir(), "herdr-dash-mobile-"));
const stubLog = join(tmp, "calls.log");
const screens = join(tmp, "screens");
mkdirSync(screens);
writeFileSync(stubLog, "");
const log = stubLogger(stubLog);
// alpha/t-0002 runs in w1B:p1 (claude, blocked on a permission prompt).
writeFileSync(join(screens, "w1B_p1"), readFileSync(join(td, "prompts", "claude-bash.txt"), "utf8"));
const hp = "herdr-projects --root " + join(td, "root");

const PHONES = [[360, 740], [390, 844], [430, 932]];
const out = { views: {} };
let url, srv, browser;
before(async () => {
  const port = await freePort();
  url = `http://127.0.0.1:${port}`;
  srv = startServer(port, stubLog, ["--write-burst", "100", "--write-per-min", "600"], { STUB_SCREENS: screens });
  await waitFor(async () => (await (await fetch(url + "/api/state")).json()).threads.some((t) => t.prompt));
  browser = await chromium.launch();
});
after(async () => {
  writeFileSync(join(artifacts, "mobile.json"), JSON.stringify(out, null, 1));
  await browser?.close();
  srv?.kill();
  rmSync(tmp, { recursive: true, force: true });
});

async function phone(w, h) {
  const ctx = await browser.newContext({ viewport: { width: w, height: h }, isMobile: true, hasTouch: true, deviceScaleFactor: 1, reducedMotion: "reduce" });
  const page = await ctx.newPage();
  page.errors = [];
  page.problems = [];
  page.on("pageerror", (e) => page.errors.push(e.message));
  await page.goto(url + "/");
  await page.waitForSelector("#m-tabs");
  await page.waitForSelector("#needs .chip");
  return page;
}

// What a finger can hit, and what is too small or too wide: visible
// controls on top at their centre (not behind a sheet), smaller than
// 44x44 px. A checkbox counts as its label; links inside running text are
// the inline exception.
const audit = (page) => page.evaluate(() => {
  const sel = "button, select, input:not([type=hidden]), textarea, a[href], summary, [role=button], [role=tab], [role=menuitem]";
  const small = [];
  for (const e of document.querySelectorAll(sel)) {
    let r = e.getBoundingClientRect();
    if (!r.width || !r.height || getComputedStyle(e).visibility === "hidden") continue;
    const x = Math.min(innerWidth - 1, Math.max(0, r.left + r.width / 2)), y = Math.min(innerHeight - 1, Math.max(0, r.top + r.height / 2));
    if (r.bottom <= 0 || r.top >= innerHeight || r.right <= 0 || r.left >= innerWidth) continue;
    const hit = document.elementFromPoint(x, y);
    if (!hit || !(hit === e || e.contains(hit) || hit.contains(e))) continue;
    if (e.matches(".md a, p a, li a")) continue;
    if (e.type === "checkbox" || e.type === "radio") { const l = e.closest("label"); if (l) r = l.getBoundingClientRect(); }
    if (r.height < 43.5 || r.width < 43.5) small.push(`${e.tagName.toLowerCase()}${e.id ? "#" + e.id : ""}${e.className && typeof e.className === "string" ? "." + e.className.trim().split(/\s+/).join(".") : ""} "${(e.textContent || e.getAttribute("aria-label") || "").trim().slice(0, 24)}" ${Math.round(r.width)}x${Math.round(r.height)}`);
  }
  const wide = [...document.querySelectorAll("body *")].filter((e) => {
    const r = e.getBoundingClientRect();
    if (!r.width || r.right <= innerWidth + 1) return false;
    // Inside a box that scrolls sideways on purpose (a terminal screen, a code block).
    for (let p = e.parentElement; p; p = p.parentElement) {
      const s = getComputedStyle(p);
      if (/(auto|scroll|hidden|clip)/.test(s.overflowX) && p.getBoundingClientRect().right <= innerWidth + 1) return false;
    }
    return getComputedStyle(e).visibility !== "hidden";
  }).map((e) => e.tagName.toLowerCase() + (e.id ? "#" + e.id : "") + "." + String(e.className).split(" ")[0]).slice(0, 8);
  return { scrollW: document.documentElement.scrollWidth, vw: innerWidth, small, wide };
});
async function check(page, name, w) {
  await page.waitForTimeout(250);
  const a = await audit(page);
  out.views[`${w}-${name}`] = a;
  await page.screenshot({ path: join(artifacts, `mobile-${w}-${name}.png`) });
  // Collected, then asserted once per phone: one run names every view's problems.
  if (a.scrollW > a.vw) page.problems.push(`${name}: page scrolls sideways (${a.scrollW} > ${a.vw})`);
  for (const x of a.wide) page.problems.push(`${name}: wider than the screen: ${x}`);
  for (const x of a.small) page.problems.push(`${name}: under 44px: ${x}`);
}
const tab = (page, id) => page.locator(`#m-tabs [data-tab="${id}"]`).click();
// Back from a sheet: the front window's or the panel's.
async function back(page) {
  const win = page.locator("#win-layer > .hwin:not(.behind) .hw-close").last();
  if (await win.count() && await win.isVisible()) await win.click();
  else await page.locator("#panel.open #close").click();
  await page.waitForTimeout(150);
}
const sheetUp = (page, sel) => page.locator(sel).first().waitFor({ state: "visible" });
// Full screen: from the top down to the tab bar, which stays in reach above
// it (a modal such as help may cover the bar too).
const fills = (page, sel) => waitFor(() => page.locator(sel).first().evaluate((e) => {
  const r = e.getBoundingClientRect(), tabs = document.querySelector("#m-tabs").getBoundingClientRect();
  return r.top <= 1 && r.left <= 1 && r.right >= innerWidth - 1 && r.bottom >= tabs.top - 2;
}), 3000).catch(() => false);

for (const [w, h] of PHONES) {
  test(`phone ${w}x${h}: home answers what needs me; every view in two taps`, async () => {
    const page = await phone(w, h);
    // M2: home is Needs you; the first item is near the top, nothing covers it.
    assert.equal(await page.locator("body").getAttribute("data-mtab"), "needs");
    const first = await page.locator("#needs .chip").first().boundingBox();
    assert.ok(first.y < 200, `first item at ${first.y}px`);
    assert.equal(await page.locator("#win-layer > .hwin:not(.behind)").count(), 0, "no window opened by itself on a phone");
    assert.equal(await page.locator("#graph").isVisible(), false, "the map waits for its tab");
    // M8: the tab bar is at the bottom and pads for the safe area.
    const bar = await page.locator("#m-tabs").boundingBox();
    assert.ok(Math.abs(bar.y + bar.height - h) <= 1, "tab bar at the bottom");
    assert.match(await page.locator("#m-tabs").evaluate((e) => e.style.cssText + getComputedStyle(e).paddingBottom), /px/);
    assert.ok((await page.evaluate(() => [...document.styleSheets].flatMap((s) => { try { return [...s.cssRules].map((r) => r.cssText); } catch { return []; } }).join("\n"))).includes("safe-area-inset-bottom"));
    await check(page, "home", w);

    // M1 one tap: the tabs.
    await tab(page, "threads");
    await page.locator("#m-threads .m-trow").first().waitFor();
    await check(page, "threads", w);
    await tab(page, "map");
    await page.waitForSelector("svg g.node.thread");
    const g = await page.locator("#graph").boundingBox();
    assert.ok(g.height > h * 0.5, "the map fills its tab");
    await check(page, "map", w);
    await tab(page, "decisions");
    await page.locator("#m-decisions").waitFor({ state: "visible" }); // the inbox is off in this fixture: it says so
    await check(page, "decisions", w);
    await tab(page, "more");
    await page.locator("#m-more").waitFor({ state: "visible" });
    await check(page, "more", w);
    await page.locator("#m-more").evaluate((e) => { e.scrollTop = e.scrollHeight; });
    await check(page, "more-end", w);

    // Two taps: More, then each tool; each opens a full-screen sheet with Back.
    const tools = [["master", '.hwin[data-win="master"]'], ["memory", '.hwin[data-win="memory"]'], ["routing", '.hwin[data-win="routing"]'], ["night", '.hwin[data-win="night"]'], ["nightlog", '.hwin[data-win="night-log"]'], ["help", "#voice-help"], ["system", "#sys-pop"]];
    for (const [id, sel] of tools) {
      await tab(page, "more");
      // System: its strip moved into More; a figure opens the details.
      await page.locator(id === "system" ? '#m-more #sys .sysc[data-id="cpu"]' : `#m-more [data-tool="${id}"]`).click();
      await sheetUp(page, sel);
      assert.ok(await fills(page, sel), `${id} is a full-screen sheet: ${await page.locator(sel).first().evaluate((e) => JSON.stringify(e.getBoundingClientRect()))}`);
      await check(page, id, w);
      // M4
      if (id === "help" || id === "system") await page.locator(`${sel} .close`).first().click();
      else await back(page);
      await page.locator(sel).first().waitFor({ state: "hidden" });
    }
    // Filters live in More: the focus picker opens in place.
    await tab(page, "more");
    await page.locator("#f-project").click();
    await page.locator("#proj-picker").waitFor({ state: "visible" });
    await check(page, "focus-picker", w);
    await page.locator("#pp-done").click();
    // Search: More, then type; the Threads list follows it.
    await page.locator("#f-search").fill("widget");
    await tab(page, "threads");
    await waitFor(async () => (await page.locator("#m-threads .m-trow").count()) >= 1 && (await page.locator("#m-threads .m-trow", { hasText: "widget" }).count()) >= 1);
    await tab(page, "more");
    await page.locator("#f-search").fill("");

    // One tap from home: a thread and a coordinator open as full-screen
    // panels; a window and the prompt dialog as sheets.
    await tab(page, "needs");
    await page.locator("#needs .chip:not(.coord)").first().click();
    await page.locator("#panel.open").waitFor();
    assert.ok(await fills(page, "#panel"), "the panel is a full-screen sheet");
    assert.equal(await page.locator("#close").getAttribute("aria-label"), "Back");
    await check(page, "thread-panel", w);
    await back(page);
    assert.equal(await page.locator("#panel.open").count(), 0);
    const coord = page.locator("#m-threads .m-coord").first();
    await tab(page, "threads");
    await coord.click();
    await page.locator("#panel.open").waitFor();
    await check(page, "coord-panel", w);
    await back(page);
    await tab(page, "needs");
    await page.locator("#needs .chip-win").first().click();
    await sheetUp(page, ".hwin.thread-win");
    assert.ok(await fills(page, ".hwin.thread-win"), "the thread window is a full-screen sheet");
    await check(page, "thread-window", w);
    // View and Raw, in the window's own bar.
    assert.ok(await page.locator(".hwin.thread-win .tw-mode-btn[data-mode='view']").isVisible());
    await back(page);
    await page.locator('#needs .chip-answer[data-key="alpha/t-0002"]').click();
    await sheetUp(page, '.hwin[data-win="prompt:alpha/t-0002"] .pc-opt');
    await check(page, "prompt", w);
    await back(page);
    assert.equal(await page.locator("#win-layer > .hwin:not(.behind)").count(), 0, "Back closed every sheet");
    assert.deepEqual(page.errors, []);
    assert.deepEqual(page.problems, [], `${w}px: no sideways scroll, every target 44px`);
    await page.context().close();
  });
}

test("phone: a prompt answered with one big button", async () => {
  // M6
  const page = await phone(390, 844);
  await page.locator('#needs .chip-answer[data-key="alpha/t-0002"]').click();
  const opt = page.locator('.hwin[data-win="prompt:alpha/t-0002"] .pc-opt', { hasText: /^1\s*Yes$/ });
  await opt.waitFor();
  const b = await opt.boundingBox();
  assert.ok(b.height >= 48 && b.width >= 300, `big button: ${b.width}x${b.height}`);
  const m = log.mark();
  await opt.tap();
  await waitFor(() => log.since(m).includes(`${hp} thread keys alpha t-0002 1`), 4000);
  assert.deepEqual(log.since(m), [`${hp} thread keys alpha t-0002 1`]);
  await page.screenshot({ path: join(artifacts, "mobile-prompt-answered.png") });
  await page.context().close();
});

test("phone: the input box stays above the on-screen keyboard", async () => {
  // M5: the keyboard takes ~45% of the screen; the viewport shrinks.
  const page = await phone(390, 844);
  await page.locator('#needs .chip-win[data-key="alpha/t-0001"], #needs .chip-win').first().click();
  const input = page.locator(".hwin.thread-win .tw-input");
  await input.waitFor();
  await input.focus();
  await page.setViewportSize({ width: 390, height: 460 });
  await page.waitForTimeout(400);
  const inView = (sel) => page.locator(sel).first().evaluate((e) => { const r = e.getBoundingClientRect(); return r.top >= 0 && r.bottom <= innerHeight + 0.5 && r.height > 20; });
  await waitFor(() => inView(".hwin.thread-win .tw-input"), 3000);
  assert.ok(await inView(".hwin.thread-win .tw-send"), "Send shows beside it");
  await page.screenshot({ path: join(artifacts, "mobile-keyboard-window.png") });
  // The panel's chat box too.
  await page.setViewportSize({ width: 390, height: 844 });
  await back(page);
  await page.locator('#needs .chip[data-key="alpha/t-0002"]').click();
  await page.locator("#panel.open #chat-input").waitFor();
  await page.locator("#chat-input").focus();
  await page.setViewportSize({ width: 390, height: 460 });
  await waitFor(() => inView("#chat-input"), 3000);
  await page.screenshot({ path: join(artifacts, "mobile-keyboard-panel.png") });
  await page.context().close();
});

test("phone: tabs and the open sheet survive turning the phone; back to desktop restores the page", async () => {
  const page = await phone(390, 844);
  await tab(page, "map");
  await page.setViewportSize({ width: 844, height: 390 }); // landscape: wider than a phone, the normal page
  await waitFor(async () => (await page.locator("#m-tabs").isVisible()) === false);
  assert.ok(await page.locator("#filters").isVisible(), "filters back in the header");
  assert.notEqual(await page.locator("#stage").evaluate((e) => getComputedStyle(e).display), "none", "the map is back");
  await page.setViewportSize({ width: 390, height: 844 });
  await page.locator("#m-tabs").waitFor();
  // The CSS shows the bar at once; the media-query listener sets the tab just after.
  await waitFor(async () => (await page.locator("body").getAttribute("data-mtab")) === "map", 3000).catch(() => {});
  assert.equal(await page.locator("body").getAttribute("data-mtab"), "map", "the tab is kept");
  await page.context().close();
});

// M7: the same page at desktop and tablet widths with and without the phone
// layer, pixel for pixel (live numbers and the moving graph masked; time fixed).
for (const [w, h] of [[1440, 900], [768, 1024]]) {
  test(`desktop ${w}x${h} unchanged by the phone layer`, async () => {
    async function shot(block) {
      const ctx = await browser.newContext({ viewport: { width: w, height: h }, reducedMotion: "reduce" });
      const page = await ctx.newPage();
      await page.clock.setFixedTime(new Date("2026-12-10T12:00:00Z"));
      if (block) await page.route(/\/mobile\.(js|css)$/, (r) => r.fulfill({ status: 200, body: "", contentType: r.request().url().endsWith(".css") ? "text/css" : "text/javascript" }));
      await page.goto(url + "/");
      await page.waitForSelector("svg g.node.thread");
      await page.waitForSelector("#needs .chip-answer");
      await page.waitForTimeout(1200);
      // Windows opened by themselves for prompts: the same on both, closed for the comparison.
      await page.evaluate(() => { for (const id of window.HDWin?.list() || []) window.HDWin.close(id); });
      await page.waitForTimeout(300);
      assert.equal(await page.locator("#m-tabs:visible, #m-more:visible, #m-threads:visible").count(), 0, "no phone UI");
      const png = await page.screenshot({ mask: [page.locator("#graph"), page.locator("#sys"), page.locator("#usage"), page.locator("#updated"), page.locator("#toasts")] });
      writeFileSync(join(artifacts, `mobile-desktop-${w}${block ? "-without-phone-layer" : ""}.png`), png);
      await ctx.close();
      return png;
    }
    // The two loads are a moment apart, and the stub server's data can move
    // in between: take the pair again, up to three times. A phone rule that
    // leaks into this width differs every time, so it still fails.
    let same = false;
    for (let i = 0; i < 3 && !same; i++) same = (await shot(true)).equals(await shot(false));
    assert.ok(same, `the ${w}px page differs with the phone layer (see artifacts/mobile-desktop-${w}*.png)`);
  });
}
