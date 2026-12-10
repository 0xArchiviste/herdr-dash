// herdr-dash on a phone (700 px wide or less): one view at a time, picked
// from a bottom tab bar within thumb reach.
//
//   Needs you  the home tab: what waits on you, most urgent first
//   Threads    every thread in view, by project, its state in words
//   Map        the project graph (only drawn on screen here)
//   Decisions  the Decisions inbox (static/decisions.js), or why it is off
//   More       filters and search, System and usage, and the tools:
//              Master, Memory, Routing, Night mode and its log, help
//
// The header shrinks to one row: the brand, a search button and a "Filtered"
// chip while a filter hides something. Windows and the panel are
// full-screen sheets with a Back button (static/mobile.css); their height
// follows the visual viewport, so an on-screen keyboard never covers the
// input box. Prompt windows do not open by themselves on a phone: the
// Needs-you list has an Answer button on each.
//
// Wider than a phone, none of this shows and nothing moves: the filters,
// System and usage strips go back where they were.
(() => {
  "use strict";
  if (window.HDOpen?.solo) return; // a pop-out page shows one window
  const $ = (s, r = document) => r.querySelector(s);
  const el = (tag, attrs = {}, ...kids) => {
    const e = document.createElement(tag);
    for (const [k, v] of Object.entries(attrs)) {
      if (v == null || v === false) continue;
      if (k === "class") e.className = v;
      else if (k === "text") e.textContent = v;
      else if (k === "html") e.innerHTML = v;
      else if (k.startsWith("on")) e.addEventListener(k.slice(2), v);
      else e.setAttribute(k, v === true ? "" : v);
    }
    for (const k of kids) if (k != null && k !== false) e.append(k);
    return e;
  };
  const MQ = matchMedia("(max-width: 700px)");
  const phone = () => MQ.matches;
  const KEY = "hd-mtab";
  const ICONS = {
    needs: '<path d="M12 3.5a5.5 5.5 0 0 0-5.5 5.5v3.2L5 15.5h14l-1.5-3.3V9A5.5 5.5 0 0 0 12 3.5Z"/><path d="M10 18.5a2 2 0 0 0 4 0"/>',
    threads: '<path d="M8 6.5h11M8 12h11M8 17.5h11"/><circle cx="4.5" cy="6.5" r="1"/><circle cx="4.5" cy="12" r="1"/><circle cx="4.5" cy="17.5" r="1"/>',
    map: '<circle cx="6" cy="7" r="2.5"/><circle cx="17.5" cy="6" r="2"/><circle cx="12" cy="17" r="3"/><path d="M8.2 8.4l2.4 6M15.9 7.4l-2.6 7.3M8.5 7l7-1"/>',
    decisions: '<path d="M5 4.5h14v15H5z"/><path d="M8.5 9.5l1.5 1.5 3-3M8.5 15h7"/>',
    more: '<circle cx="5.5" cy="12" r="1.4"/><circle cx="12" cy="12" r="1.4"/><circle cx="18.5" cy="12" r="1.4"/>',
    search: '<circle cx="10.5" cy="10.5" r="6"/><path d="M15 15l5 5"/>',
  };
  const icon = (name) => el("span", { class: "m-icw", "aria-hidden": "true", html: `<svg class="m-ico" viewBox="0 0 24 24">${ICONS[name]}</svg>` });
  const TABS = [
    { id: "needs", label: "Needs you" },
    { id: "threads", label: "Threads" },
    { id: "map", label: "Map" },
    { id: "decisions", label: "Decisions" },
    { id: "more", label: "More" },
  ];

  // ---------------------------------------------------------------- DOM
  const tabs = el("nav", { id: "m-tabs", "aria-label": "Sections" }, ...TABS.map((t) =>
    el("button", { type: "button", class: "m-tab", "data-tab": t.id, onclick: () => go(t.id) },
      icon(t.id), el("span", { class: "m-tl", text: t.label }), el("span", { class: "m-badge", hidden: true }))));
  const threads = el("section", { id: "m-threads", class: "m-view", "aria-label": "Threads" });
  const decisions = el("section", { id: "m-decisions", class: "m-view", "aria-label": "Decisions" });
  const filtersBox = el("div", { class: "m-sec", id: "m-filters" }, el("h2", { text: "Filters and search" }));
  const sysBox = el("div", { class: "m-sec", id: "m-system" }, el("h2", { text: "System" }));
  const toolList = el("div", { class: "m-tools" });
  const winList = el("div", { class: "m-tools" });
  const allBtn = el("button", { type: "button", class: "tbtn m-all", onclick: () => window.HDWin?.toggleAll() });
  const winBox = el("div", { class: "m-sec", id: "m-wins", hidden: true }, el("h2", { text: "Open windows" }), winList, allBtn);
  const more = el("section", { id: "m-more", class: "m-view", "aria-label": "More" },
    el("div", { class: "m-sec" }, el("h2", { text: "Tools" }), toolList), winBox, filtersBox, sysBox);
  const searchBtn = el("button", { type: "button", id: "m-search", class: "m-hbtn", "aria-label": "Search threads", title: "Search threads",
    onclick: () => { go("more"); $("#f-search")?.focus(); } }, icon("search"));
  const filtered = el("button", { type: "button", id: "m-filtered", class: "m-hbtn m-filtered", hidden: true, title: "Clear every filter",
    onclick: () => $("#reset-filters")?.click() }, "Filtered · Clear");
  const head = el("div", { id: "m-head" }, filtered, searchBtn);
  $("#top")?.append(head);
  $("#workspace")?.append(threads, decisions, more);
  document.body.append(tabs);

  // Tools: each row presses the page's own button (hidden on a phone), so
  // the tool behaves exactly as on the desktop.
  const press = (sel) => (e) => { e.stopPropagation(); $(sel)?.click(); };
  function nightLog(e) {
    e.stopPropagation();
    const b = $(".nb-log");
    if (b) return b.click();
    $("#night-toggle")?.click();
    // The Night mode window has the log's button: press it, then close that window (Back returns here).
    requestAnimationFrame(() => {
      [...document.querySelectorAll('.hwin[data-win="night"] button')].find((x) => /Night log/.test(x.textContent))?.click();
      window.HDWin?.close("night");
    });
  }
  const TOOLS = [
    { id: "master", src: "#master-open", label: "Master", sub: "Every project at a glance, what needs you first, freeze" },
    { id: "memory", src: "#mem-open", label: "Memory map", sub: "Which projects, threads and processes hold the memory" },
    { id: "routing", src: "#routing-open", label: "Routing", sub: "Which model new threads get, and why" },
    { id: "night", src: "#night-toggle", label: "Night mode", sub: "Approve permission prompts while you sleep", state: () => $("#night-toggle .nt-badge")?.textContent || "" },
    { id: "nightlog", src: "#night-toggle", label: "Night log", sub: "What night mode approved and left for you", on: nightLog },
    { id: "help", src: "#help-btn", label: "Keys and voice commands", sub: "Help" },
    { id: "voice", src: "#voice-settings-btn", label: "Voice settings", sub: "Voice navigation, dictation, notifications" },
  ];
  for (const t of TOOLS) toolList.append(el("button", { type: "button", class: "m-tool", "data-tool": t.id, onclick: t.on || press(t.src) },
    el("span", { class: "m-tool-l", text: t.label }), el("span", { class: "m-tool-s", text: t.sub }), el("span", { class: "m-tool-v" })));

  // ---------------------------------------------------------------- moves
  // The filters and the System and usage strips move into More on a phone
  // and back after: placeholders keep their places.
  const parked = [];
  function park(node, into) {
    if (!node || into.contains(node)) return;
    const ph = document.createComment("m-park");
    node.before(ph);
    into.append(node);
    parked.push([node, ph]);
  }
  function unpark() { for (const [node, ph] of parked.splice(0).reverse()) ph.replaceWith(node); }

  // ---------------------------------------------------------------- tabs
  let tab = (() => { try { return sessionStorage.getItem(KEY) || "needs"; } catch { return "needs"; } })();
  if (!TABS.some((t) => t.id === tab)) tab = "needs";
  function go(id) {
    tab = id;
    try { sessionStorage.setItem(KEY, id); } catch {}
    // A tab shows over any sheet: the panel closes, windows are minimised
    // (More lists them, with Restore all).
    if (window.hd?.selected?.()) window.hd.select(null);
    if (window.HDWin && HDWin.shown().length && !HDWin.allHidden()) HDWin.minimiseAll();
    show();
    if (id === "decisions" && !$("#decisions-toggle")?.hidden) $("#decisions-toggle").click();
    if (id === "threads") renderThreads();
    // The map was not on screen: fit it once it is laid out.
    if (id === "map") requestAnimationFrame(() => requestAnimationFrame(() => $("#fit-graph")?.click()));
    const view = { needs: $("#needs"), threads, decisions, more, map: null }[id];
    if (view) view.scrollTop = 0;
  }
  function show() {
    if (!phone()) { delete document.body.dataset.mtab; return; }
    document.body.dataset.mtab = tab;
    for (const b of tabs.children) {
      const on = b.dataset.tab === tab;
      b.classList.toggle("on", on);
      if (on) b.setAttribute("aria-current", "page"); else b.removeAttribute("aria-current");
    }
  }

  // ---------------------------------------------------------------- threads
  const STATES = () => window.dash?.STATES || {};
  const ORDER = ["blocked", "waiting", "review", "landing", "working", "idle", "leftover", "resolved"];
  function renderThreads() {
    if (!phone() || tab !== "threads") return;
    const st = window.hd?.state?.() || { projects: [], threads: [] };
    const S = STATES();
    const vis = st.threads.filter((t) => window.hd.visible(t));
    const by = new Map();
    for (const t of vis) (by.get(t.project) || by.set(t.project, []).get(t.project)).push(t);
    const row = (key, label, state, title, sub) => el("button", { type: "button", class: "m-trow" + (key.startsWith("hub:") ? " m-coord" : ""), "data-key": key, "data-state": state,
      onclick: () => (key.startsWith("hub:") ? window.hd.select(key) : window.dash.open(key)) },
      el("span", { class: "m-dot", style: `background:${S[state]?.color || "var(--g4)"}`, "aria-hidden": "true" }),
      el("span", { class: "m-st", text: label }), el("span", { class: "m-tt", text: title }), sub ? el("span", { class: "m-sub", text: sub }) : null);
    const kids = [];
    for (const p of st.projects) {
      const ts = (by.get(p.slug) || []).sort((a, b) => ORDER.indexOf(a.state) - ORDER.indexOf(b.state));
      if (!ts.length) continue;
      const c = p.coordinator;
      kids.push(el("section", { class: "m-proj", "data-slug": p.slug },
        el("h2", {}, el("span", { text: p.name || p.slug }), el("small", { text: `${ts.length} thread${ts.length === 1 ? "" : "s"}` })),
        c ? row("hub:" + p.slug, c.needs_you ? S[c.state]?.label || "Needs you" : "Coordinator", c.needs_you ? c.state : "idle", "Coordinator", c.activity || "") : null,
        ...ts.map((t) => row(t.key, S[t.state]?.label || t.state, t.state, t.title, [t.id, t.percent != null ? t.percent + "%" : "", t.activity].filter(Boolean).join(" · ")))));
    }
    if (!kids.length) kids.push(el("div", { class: "m-empty" }, el("p", { text: "No threads match the filters." }),
      el("button", { type: "button", class: "tbtn", text: "Clear filters", onclick: () => window.hd.clearFilters() })));
    threads.replaceChildren(...kids);
  }

  // ---------------------------------------------------------------- decisions
  function renderDecisions() {
    const t = $("#decisions-toggle");
    const on = t && !t.hidden;
    const n = on ? +($(".dc-badge", t)?.textContent || 0) : 0;
    decisions.replaceChildren(on
      ? el("div", { class: "m-empty" }, el("p", { text: n ? `${n} decision${n === 1 ? "" : "s"} wait for your direction.` : "No decisions wait for you." }),
        el("button", { type: "button", class: "tbtn primary", text: "Open the Decisions inbox", onclick: () => t.click() }))
      : el("div", { class: "m-empty" }, el("p", { text: "The Decisions inbox is off on this server." }),
        el("p", { class: "muted", text: "Start herdr-dash with --decisions on to list what the coordinators wait on you to decide." })));
    badge("decisions", n);
  }

  // ---------------------------------------------------------------- badges, header
  function badge(id, n) {
    const b = tabs.querySelector(`[data-tab="${id}"] .m-badge`);
    if (!b) return;
    b.hidden = !n;
    b.textContent = n > 99 ? "99+" : String(n || "");
    const t = tabs.querySelector(`[data-tab="${id}"]`);
    t.setAttribute("aria-label", TABS.find((x) => x.id === id).label + (n ? `, ${n}` : ""));
  }
  function sync() {
    if (!phone()) return;
    badge("needs", parseInt($("#needs-n")?.textContent || "0", 10) || 0);
    renderDecisions();
    filtered.hidden = !!$("#reset-filters")?.hidden;
    for (const t of TOOLS) {
      const b = toolList.querySelector(`[data-tool="${t.id}"]`);
      const src = $(t.src);
      b.hidden = !src;
      const v = t.state ? t.state() : "";
      b.querySelector(".m-tool-v").textContent = v;
      b.querySelector(".m-tool-v").hidden = !v;
    }
    renderThreads();
  }

  // Open windows: each one's row brings it back (the tray hides on a phone).
  function renderWins() {
    if (!phone() || !window.HDWin) return;
    const ids = HDWin.list();
    winBox.hidden = !ids.length && !HDWin.allHidden();
    allBtn.textContent = HDWin.allHidden() ? "Restore all" : "Minimise all";
    winList.replaceChildren(...ids.map((id) => {
      const w = HDWin.get(id);
      return el("button", { type: "button", class: "m-tool", "data-win": id, onclick: () => { if (HDWin.allHidden()) HDWin.restoreAll(); HDWin.restore(id); } },
        el("span", { class: "m-tool-l", text: w?.title || id }), el("span", { class: "m-tool-s", text: "Show" }));
    }));
    // Back, not ×: the sheet goes and what was under it shows.
    for (const b of document.querySelectorAll("#win-layer .hw-close")) b.setAttribute("aria-label", "Back");
  }

  // ---------------------------------------------------------------- viewport
  // The visual viewport (smaller while the on-screen keyboard shows) sizes
  // the sheets, so their input boxes stay above the keyboard.
  const vv = window.visualViewport;
  function viewport() {
    const r = document.documentElement.style;
    if (!phone()) { r.removeProperty("--vvh"); r.removeProperty("--vvt"); return; }
    // Only while the keyboard (or a zoom) leaves less than the page: else the CSS default, the whole screen.
    if (vv && vv.height < innerHeight - 1) {
      r.setProperty("--vvh", Math.round(vv.height) + "px");
      r.setProperty("--vvt", Math.round(vv.offsetTop) + "px");
    } else { r.removeProperty("--vvh"); r.removeProperty("--vvt"); }
    // The keyboard came up (or the screen turned): keep the field being typed in on screen.
    requestAnimationFrame(() => {
      const a = document.activeElement;
      if (a && /^(TEXTAREA|INPUT)$/.test(a.tagName) && a.closest("#panel, .hwin, #m-more")) a.scrollIntoView({ block: "nearest" });
    });
  }
  // Typing in a sheet: the tab bar steps aside for the keyboard.
  const typing = () => {
    const a = document.activeElement;
    document.body.classList.toggle("m-typing", phone() && !!a && (/^(TEXTAREA|SELECT)$/.test(a.tagName) || (a.tagName === "INPUT" && !/^(checkbox|radio|button|submit|range|color|file)$/.test(a.type)) || a.isContentEditable) && !!a.closest("#panel, .hwin, #proj-picker, #agent-picker"));
  };
  document.addEventListener("focusin", typing);
  document.addEventListener("focusout", () => setTimeout(typing, 0));
  vv?.addEventListener("resize", viewport);
  vv?.addEventListener("scroll", viewport);
  addEventListener("resize", viewport);

  // ---------------------------------------------------------------- mode
  let was = null;
  function mode() {
    const on = phone();
    viewport();
    if (on === was) return;
    was = on;
    document.body.classList.toggle("phone", on);
    const close = $("#close");
    if (on) {
      park($("#filters"), filtersBox);
      park($("#sys"), sysBox);
      park($("#usage"), sysBox);
      close?.setAttribute("aria-label", "Back");
      show();
      sync();
      renderWins();
    } else {
      unpark();
      close?.setAttribute("aria-label", "Close");
      for (const b of document.querySelectorAll("#win-layer .hw-close")) b.setAttribute("aria-label", "Close");
      show();
    }
  }
  // "Go to the project on the map" (a focus chip, System's project names):
  // on a phone the map is a tab, so it shows first.
  const goProject = window.dash?.goProject;
  if (goProject) window.dash.goProject = (slug) => {
    if (phone() && tab !== "map") { go("map"); requestAnimationFrame(() => requestAnimationFrame(() => goProject(slug))); return; }
    goProject(slug);
  };
  // "Fit all" beside the focus chips (in More): the same.
  document.addEventListener("click", (e) => {
    const b = e.target.closest?.("#fit-focus");
    if (!b || !phone() || tab === "map") return;
    e.stopImmediatePropagation();
    go("map");
    requestAnimationFrame(() => requestAnimationFrame(() => b.click()));
  }, true);
  MQ.addEventListener("change", mode);
  document.addEventListener("hd-render", sync);
  document.addEventListener("hd-focus", sync);
  document.addEventListener("hdwin:change", renderWins);
  // The other scripts add their buttons and strips as they load: move them
  // once the page is complete.
  if (document.readyState === "complete") mode(); else addEventListener("load", mode);
  setInterval(() => { if (phone() && !document.hidden) sync(); }, 5000);
  window.HDMobile = { go, tab: () => tab, phone };
})();
