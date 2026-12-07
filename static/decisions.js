// herdr-dash Decisions inbox (decisions.go): what you still have to give
// direction on, across projects, read from each coordinator's conversation
// by a local model. Read-only: you answer the coordinators as usual and the
// list updates itself (answered or dropped items close, with why).
//
// A "Decisions N" counter in the top bar opens the window: one card per
// open decision, grouped by project (question, options, default, age and a
// link to the coordinator message it came from: the coordinator's window
// opens, found at that message). Closed ones fade out in place with the
// reason, and stay a day under "Closed today". The window and the counter
// follow the project focus, the agent filter (the coordinator's agent) and
// leave frozen projects out.
(() => {
  "use strict";
  const $ = (s, r = document) => r.querySelector(s);
  const el = (tag, attrs = {}, ...kids) => {
    const e = document.createElement(tag);
    for (const [k, v] of Object.entries(attrs)) {
      if (v == null || v === false) continue;
      if (k === "class") e.className = v;
      else if (k === "text") e.textContent = v;
      else if (k.startsWith("on")) e.addEventListener(k.slice(2), v);
      else e.setAttribute(k, v === true ? "" : v);
    }
    for (const k of kids) if (k != null && k !== false) e.append(k);
    return e;
  };
  const POLL = 5000;
  const FADE_MS = 30 * 60_000; // a closed card stays in place, faded, this long

  let data = null; // GET /api/decisions
  let win = null;
  const seenOpen = new Set(); // ids this page has shown open (fade on close)

  const toggle = el("button", { id: "decisions-toggle", class: "tbtn dc-toggle", type: "button", title: "Decisions you still need to give direction on (from the coordinators' conversations)", onclick: () => openWin() },
    el("span", { class: "dc-label", text: "Decisions" }), el("span", { class: "dc-badge zero", text: "0" }));
  toggle.hidden = true; // until the server says the inbox is on
  const top = $("#top");
  if (top) top.insertBefore(toggle, $("#night-toggle") || $("#updated"));

  // ---------------------------------------------------------------- helpers
  function ago(iso) {
    if (!iso) return "";
    const s = (Date.now() - Date.parse(iso)) / 1000;
    if (s < 45) return "just now";
    if (s < 3600) return Math.round(s / 60) + "m ago";
    if (s < 86400) return Math.round(s / 3600) + "h ago";
    return Math.round(s / 86400) + "d ago";
  }
  const clock = (iso) => (iso ? new Date(iso).toLocaleString([], { weekday: "short", hour: "2-digit", minute: "2-digit" }) : "");
  const state = () => window.hd?.state?.() || { projects: [], threads: [] };
  const projOf = (slug) => state().projects.find((p) => p.slug === slug);
  // In scope: the focus, the agent filter (the coordinator's agent), not frozen.
  function inScope(slug) {
    const p = projOf(slug);
    if (p?.frozen) return false;
    if (window.dash?.inFocus && !window.dash.inFocus(slug)) return false;
    if (window.HDAgents && p && !window.HDAgents.matchCoord(p)) return false;
    return true;
  }
  const shown = () => (data?.projects || []).filter((p) => p.status?.state !== "frozen" && inScope(p.slug));

  // ---------------------------------------------------------------- data
  let inflight = false;
  async function load() {
    if (inflight) return;
    inflight = true;
    try {
      const r = await fetch("/api/decisions");
      if (!r.ok) throw new Error("HTTP " + r.status);
      data = await r.json();
    } catch { return; } finally { inflight = false; }
    render();
  }
  setInterval(() => { if (!document.hidden) load(); }, POLL);
  document.addEventListener("visibilitychange", () => { if (!document.hidden) load(); });
  document.addEventListener("hd-focus", () => render());
  load();

  function render() {
    const ps = shown();
    const n = ps.reduce((a, p) => a + p.open.length, 0);
    const badge = $(".dc-badge", toggle);
    badge.textContent = String(n);
    badge.classList.toggle("zero", !n);
    const st = data?.status || {};
    const stale = ps.some((p) => p.status?.state === "stale");
    toggle.classList.toggle("stale", stale || st.endpoint === "down");
    toggle.hidden = !st.enabled;
    toggle.setAttribute("aria-label", `Decisions: ${n} open${stale ? ", some stale" : ""}`);
    if (win) renderWin();
  }

  // ---------------------------------------------------------------- window
  function openWin() {
    win = window.HDWin.open("decisions", { title: "Decisions", short: "Decisions", cls: "dc-win", width: 620,
      onClose: () => { win = null; } });
    if (data) renderWin(); else load();
    load();
  }

  async function goSource(d) {
    const key = "hub:" + d.project;
    if (window.HDThreadWin?.seek) {
      const found = await window.HDThreadWin.seek(key, d.source?.quote || "");
      if (!found && d.source?.quote) window.hd?.toast?.("That message is no longer in the coordinator pane's history: its excerpt is on the card.");
    } else if (window.HDOpen?.open) window.HDOpen.open(key);
    else window.hd?.select?.(key);
  }

  function card(d, closed) {
    const fresh = closed && seenOpen.has(d.id);
    const c = el("article", { class: "dc-card " + (closed ? "closed" : "open") + (fresh ? " just-closed" : ""), "data-id": d.id },
      el("div", { class: "dc-q", text: d.question }),
      d.options?.length ? el("div", { class: "dc-opts" }, el("span", { class: "dc-k", text: "Options " }), d.options.join(" · ")) : null,
      d.default ? el("div", { class: "dc-default" }, el("span", { class: "dc-k", text: "Default " }), d.default) : null,
      closed ? el("div", { class: "dc-why", text: "Resolved: " + d.reason }) : null,
      el("div", { class: "dc-meta" },
        el("span", { class: "dc-age", title: "First seen " + clock(d.first_seen), text: closed ? "closed " + ago(d.closed_at) : "raised " + ago(d.source?.ts || d.first_seen) }),
        el("button", { class: "tbtn dc-src", type: "button", title: "Open the coordinator at this message" + (d.source?.quote ? `: “${d.source.quote}”` : ""), text: "↗ Source",
          onclick: () => goSource(d) }),
        d.source?.excerpt ? el("details", { class: "dc-ex" }, el("summary", { text: "Excerpt" }), el("p", { text: d.source.excerpt })) : null));
    if (fresh) seenOpen.delete(d.id);
    return c;
  }

  function statusLine(p) {
    const s = p.status || {};
    if (s.state === "stale") return el("span", { class: "dc-st stale", title: s.error || "", text: `stale since ${clock(s.stale_since)}` });
    if (s.state === "running") return el("span", { class: "dc-st", text: "updating…" });
    if (s.state === "pending") return el("span", { class: "dc-st", text: "update due" });
    if (s.updated) return el("span", { class: "dc-st", title: `From the ${s.source || "conversation"}`, text: "updated " + ago(s.updated) });
    if (s.state === "no-coordinator") return el("span", { class: "dc-st", text: "no live coordinator" });
    return el("span", { class: "dc-st", text: "not read yet" });
  }

  function renderWin() {
    if (!win) return;
    const st = data?.status || {};
    const ps = shown();
    const now = Date.now();
    const head = el("div", { class: "dc-head" },
      el("p", { class: "dc-hint", text: "What the coordinators are waiting on you for. Answer them as usual: answered or dropped items close on their own." }),
      st.endpoint === "down" ? el("p", { class: "dc-warn", text: "The model endpoint is down: lists are kept as they were and marked stale. " + (st.reason || "") }) : null,
      st.endpoint === "unconfigured" ? el("p", { class: "dc-warn", text: "No model endpoint: " + (st.reason || "") }) : null);
    const groups = [];
    let total = 0;
    for (const p of ps) {
      const recent = p.closed.filter((d) => now - Date.parse(d.closed_at) < FADE_MS);
      const older = p.closed.filter((d) => now - Date.parse(d.closed_at) >= FADE_MS);
      if (!p.open.length && !recent.length && !older.length && p.status?.state !== "stale") continue;
      total += p.open.length;
      for (const d of p.open) seenOpen.add(d.id);
      groups.push(el("section", { class: "dc-group", "data-project": p.slug },
        el("h3", { class: "dc-ph" },
          el("button", { class: "dc-pname", type: "button", title: "Open the coordinator", text: p.name || p.slug, onclick: () => (window.HDOpen?.open ? window.HDOpen.open("hub:" + p.slug) : window.hd?.select?.("hub:" + p.slug)) }),
          el("span", { class: "dc-n", text: String(p.open.length) }), statusLine(p)),
        ...p.open.map((d) => card(d, false)),
        ...recent.map((d) => card(d, true)),
        older.length ? el("details", { class: "dc-older" }, el("summary", { text: `Closed today (${older.length})` }), ...older.map((d) => card(d, true))) : null));
    }
    const empty = !groups.length ? el("p", { class: "dc-empty", text: !st.enabled ? "The Decisions inbox is off (--decisions)." : "Nothing waiting on you" + (window.dash?.inFocus && state().projects.some((p) => !inScope(p.slug)) ? " in the projects shown." : ".") }) : null;
    const scroll = win.body.scrollTop;
    win.body.replaceChildren(head, ...groups, empty);
    win.body.scrollTop = scroll;
    win.setTitle?.(`Decisions · ${total}`, "Decisions");
  }

  window.HDDecisions = { open: openWin, reload: load, data: () => data };
})();
