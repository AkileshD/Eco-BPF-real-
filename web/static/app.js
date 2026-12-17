// app.js: the dashboard's DOM side. It polls the agent's /api/v1 once a second
// (paused while the browser tab is hidden), updates rows in place (no redraw of the
// page), and keeps one view on screen at a time. Pure logic lives in logic.js.
(function () {
  "use strict";
  const L = window.EcoLogic;
  const API = "/api/v1";
  const $ = function (id) { return document.getElementById(id); };
  const SVGNS = "http://www.w3.org/2000/svg";
  const KEEP = 120; // intervals in the watts chart (2 min at 1 s)

  const S = {
    tab: "live", pid: 0, lastSeq: 0, ivs: [], health: null, ticks: 0, busy: false, down: false,
    series: L.newSeries(300),            // per-function self J per interval
    fnMeta: new Map(),                   // series key -> newest function row (for names)
    expanded: new Set(),                 // Live rows opened
    sort: { col: "self_j", desc: true }, fnWindow: "10s", fnRows: [], selected: null,
    zoom: [], flame: null, procs: [],
    ocURL: localStorage.getItem("ecobpf.oncampus") || "http://127.0.0.1:8080", oc: null, ocErr: "", ocRetryAt: 0,
    advSel: "", advMain: {}, advSide: {},
  };

  // --- Small DOM helpers ---

  async function get(path) {
    const r = await fetch(path, { cache: "no-store" });
    if (!r.ok) throw new Error(path + ": " + r.status);
    return r.json();
  }

  function el(tag, cls, text) {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text !== undefined) e.textContent = text;
    return e;
  }

  function svg(tag, attrs) {
    const e = document.createElementNS(SVGNS, tag);
    for (const k in attrs) e.setAttribute(k, attrs[k]);
    return e;
  }

  function setText(e, t) {
    if (e.textContent !== t) e.textContent = t;
  }

  // setCells makes tr hold one td per value. A value is text, or
  // {text, cls, bar (0–100), title, node}. Only changed cells are touched.
  function setCells(tr, vals) {
    while (tr.children.length > vals.length) tr.lastChild.remove();
    vals.forEach(function (v, i) {
      let td = tr.children[i];
      if (!td) td = tr.appendChild(el("td"));
      const o = typeof v === "object" && v !== null ? v : { text: String(v) };
      const cls = o.cls || "n";
      if (td.className !== cls) td.className = cls;
      if (o.title !== undefined && td.title !== o.title) td.title = o.title;
      if (o.node) {
        if (td.firstChild !== o.node) td.replaceChildren(o.node);
        return;
      }
      if (o.bar !== undefined) {
        let b = td.firstChild;
        if (!b || !b.classList || !b.classList.contains("bar-in")) {
          td.replaceChildren(el("span", "bar-in"), document.createTextNode(""));
          b = td.firstChild;
        }
        const w = Math.max(0, Math.min(100, o.bar)) * 0.8 + "%";
        if (b.style.width !== w) b.style.width = w;
        if (td.lastChild.nodeValue !== o.text) td.lastChild.nodeValue = o.text;
        return;
      }
      setText(td, o.text);
    });
  }

  // syncRows keeps tbody's rows (or a list's items: tag "li") in step with items,
  // reusing rows by key and moving them only when the order changed, so a refresh
  // never flickers.
  function syncRows(tbody, items, keyOf, fill, tag) {
    const old = tbody._rows || new Map();
    const next = new Map();
    let prev = null;
    for (const it of items) {
      const k = keyOf(it);
      let tr = old.get(k);
      if (!tr) {
        tr = el(tag || "tr");
        tr.dataset.key = k;
      }
      fill(tr, it);
      next.set(k, tr);
      const want = prev ? prev.nextSibling : tbody.firstChild;
      if (want !== tr) tbody.insertBefore(tr, want);
      prev = tr;
    }
    old.forEach(function (tr, k) { if (!next.has(k)) tr.remove(); });
    tbody._rows = next;
  }

  // --- Tooltip ---

  const tip = $("tip");
  function showTip(ev, nodes) {
    tip.replaceChildren.apply(tip, nodes);
    tip.hidden = false;
    const x = Math.min(ev.clientX + 14, window.innerWidth - tip.offsetWidth - 8);
    const y = ev.clientY + 16 + tip.offsetHeight > window.innerHeight ? ev.clientY - tip.offsetHeight - 8 : ev.clientY + 16;
    tip.style.left = x + "px";
    tip.style.top = y + "px";
  }
  function hideTip() { tip.hidden = true; }
  function tipLine(label, value) {
    const d = el("div");
    d.append(el("span", "dim", label + " "), el("span", "num", value));
    return d;
  }

  // --- Navigation, filter, theme ---

  function applyHash() {
    const h = L.parseHash(location.hash);
    S.tab = h.tab;
    if (h.pid !== S.pid) {
      S.pid = h.pid;
      S.zoom = [];
    }
    for (const a of document.querySelectorAll("#tabs a")) {
      a.classList.toggle("on", a.dataset.tab === S.tab);
      a.href = L.makeHash(a.dataset.tab, S.pid);
    }
    for (const v of document.querySelectorAll(".view")) v.classList.toggle("on", v.id === "view-" + S.tab);
    // On a phone the tab strip scrolls sideways: keep the open tab in sight (centred).
    const strip = $("tabs"), on = strip.querySelector("a.on");
    if (on && strip.scrollWidth > strip.clientWidth) {
      const r = on.getBoundingClientRect(), s = strip.getBoundingClientRect();
      strip.scrollLeft += r.left + r.width / 2 - (s.left + s.width / 2);
    }
    renderFilter();
    tick();
  }

  // setPid and the tab links build the hash from the current state at click time,
  // so a tab clicked right after clearing the filter does not bring it back.
  function setPid(pid) {
    S.pid = pid;
    S.zoom = [];
    location.hash = L.makeHash(S.tab, pid);
  }

  function renderFilter() {
    const chip = $("filter");
    chip.hidden = !S.pid;
    if (S.pid) {
      const p = S.procs.find(function (x) { return x.pid === S.pid; });
      setText($("filter-text"), (p ? p.comm + " " : "pid ") + S.pid);
    }
    const sel = $("fn-proc");
    if (sel.value !== String(S.pid)) {
      if (!sel.querySelector('option[value="' + S.pid + '"]')) sel.append(new Option("pid " + S.pid, S.pid));
      sel.value = String(S.pid);
    }
  }

  function setTheme(t) {
    document.documentElement.dataset.theme = t;
    localStorage.setItem("ecobpf.theme", t);
    setText($("theme"), t === "dark" ? "Light" : "Dark");
  }

  // --- Polling ---

  async function tick() {
    if (document.hidden || S.busy) return;
    S.busy = true;
    try {
      await pollIntervals();
      if (S.ticks % 5 === 0 || !S.health) S.health = await get(API + "/health");
      S.ticks++;
      await pollSeries(); // on every tab: "What changed" and the detail chart need its history
      const view = VIEWS[S.tab];
      if (view) await view();
      S.down = false;
    } catch (e) {
      S.down = true;
      S.err = e.message;
    } finally {
      S.busy = false;
      renderBar();
    }
  }

  async function pollIntervals() {
    const r = await get(API + "/intervals?since=" + S.lastSeq);
    if (r.latest_seq < S.lastSeq) { // the agent restarted
      S.ivs = [];
      S.series = L.newSeries(300);
    }
    S.lastSeq = r.latest_seq;
    S.ivs = S.ivs.concat(r.intervals).slice(-KEEP);
  }

  // pollSeries records the newest interval's per-function self J (for sparklines
  // and the detail pane's chart).
  async function pollSeries() {
    const r = await get(API + "/functions?window=1s&n=500");
    if (r.window.intervals !== 1) return;
    const m = new Map();
    for (const f of r.functions) {
      S.fnMeta.set(L.fnKey(f), f);
      m.set(L.fnKey(f), f.self_j);
      m.set(L.fnKey(f) + "|total", f.total_j);
    }
    L.seriesAdd(S.series, r.window.last_seq, m);
  }

  function renderBar() {
    const last = S.ivs[S.ivs.length - 1];
    const dot = $("dot");
    dot.className = "dot " + (S.down ? "down" : last ? "ok" : "");
    dot.title = S.down ? "Agent not reachable: " + (S.err || "") : last ? "Agent ok" : "Agent: waiting for the first interval";
    if (last) {
      const w = L.wattsOf(last);
      setText($("watts"), L.fmtW(w.pkg));
      const split = "active " + L.fmtW(w.active) + " · idle " + L.fmtW(w.idle);
      setText($("split"), split);
      $("watts").parentNode.title = "Package power of the newest interval: " + split;
    }
    // A dead agent leaves the last readings on screen: say so in a banner and grey them
    // out, so they do not pass for live on a projector.
    $("watts").parentNode.classList.toggle("stale", !!S.down);
    document.querySelector("main").classList.toggle("stale", !!S.down);
    $("down").hidden = !S.down;
    if (S.down) {
      setText($("down"), "EcoBPF agent not reachable" + (last ? "; the numbers below are from " + new Date(L.wattsOf(last).t).toLocaleTimeString() : "") +
        ". Is ecobpf serve still running? This page reconnects by itself.");
    }
    const h = S.health;
    const st = $("status");
    if (!h) {
      setText(st, S.down ? "agent not reachable" : "connecting…");
      return;
    }
    const parts = [
      "event " + h.event, "source " + h.source, "idle " + L.fmtW(h.idle_watts) + " (" + h.idle_source + ")",
      h.cpus + " CPUs @ " + h.freq_hz + " Hz", "interval #" + h.last_seq,
    ];
    if (last) parts.push(last.invariant_ok ? "invariant ok" : "INVARIANT VIOLATED");
    if (h.skipped) parts.push(h.skipped + " skipped");
    const text = (S.down ? "agent not reachable · " : "") + parts.join(" · ");
    setText(st, text);
    st.title = text;
    st.classList.toggle("bad", S.down || (last && !last.invariant_ok));
  }

  function fnQuery(windowArg, n) {
    return API + "/functions?window=" + windowArg + "&n=" + n + (S.pid ? "&pid=" + S.pid : "");
  }

  // --- Live ---

  async function viewLive() {
    const fr = await get(fnQuery("10s", 10));
    // "What's using energy" lists only functions that used some (self J > 0);
    // callers with only inclusive energy are in Functions.
    const rows = fr.functions.filter(function (f) { return f.self_j > 0; });
    let flame = null;
    if (S.expanded.size) flame = await get(API + "/flame?window=10s" + (S.pid ? "&pid=" + S.pid : ""));
    await pollOnCampus();
    renderWatts();
    renderNow();
    renderChanges();
    renderLiveVariant();
    $("live-empty").hidden = rows.length > 0;
    const items = [];
    for (const f of rows) {
      items.push(f);
      if (S.expanded.has(L.fnKey(f))) items.push({ detailOf: f });
    }
    syncRows($("live-top").tBodies[0], items, function (it) {
      return it.detailOf ? "d:" + L.fnKey(it.detailOf) : L.fnKey(it);
    }, function (tr, it) {
      if (it.detailOf) {
        tr.className = "detail";
        fillLiveDetail(tr, it.detailOf, flame);
        return;
      }
      tr.classList.toggle("sel", S.expanded.has(L.fnKey(it)));
      setCells(tr, [
        { node: nameCell(tr, L.friendlyName(it, S.oc)), cls: "fn", title: it.function + "\n" + it.comm + " (" + it.pid + ")" },
        L.fmtJ(it.self_j),
        { text: L.fmtPct(it.self_pct), cls: "share num", bar: it.self_pct },
      ]);
      tr.onclick = function () {
        const k = L.fnKey(it);
        if (S.expanded.has(k)) S.expanded.delete(k); else S.expanded.add(k);
        tick();
      };
    });
  }

  // nameCell is the overview's two-line name: plain label, function name small under
  // it. The node is kept on the row so a refresh only changes its text.
  function nameCell(tr, n) {
    if (!tr._name) {
      tr._name = el("div", "name");
      tr._name.append(el("span"), el("small", "mono dim"));
    }
    setText(tr._name.firstChild, n.label);
    setText(tr._name.lastChild, n.app ? n.sub : "");
    tr._name.classList.toggle("app", n.app);
    return tr._name;
  }

  // renderChanges lists On Campus version switches in the last 2 min and the
  // functions whose energy moved most (last 10 s vs the 10 s before).
  function renderChanges() {
    const items = [];
    for (const w of L.recentSwaps(S.oc, Date.now(), 120000)) {
      items.push({ k: "s" + w.time + w.feature, time: new Date(w.time).toLocaleTimeString([], { hour12: false }),
        text: w.feature + ": " + w.from + " → " + w.to + (w.by === "compare" ? " (race)" : "") });
    }
    for (const m of L.movers(S.series, 10, 3, 0.05)) {
      const f = S.fnMeta.get(m.key);
      if (!f) continue;
      items.push({ k: "m" + m.key, time: m.delta > 0 ? "▲" : "▼",
        text: L.friendlyName(f, S.oc).label + ": " + L.fmtJ(m.before) + " → " + L.fmtJ(m.after) + " per 10 s" });
    }
    if (!items.length) items.push({ k: "none", time: "", text: S.series.seqs.length < 20 ? "Watching… (" + S.series.seqs.length + " of the 20 s it needs)" : "Nothing changed in the last 20 s." });
    syncRows($("changes"), items, function (x) { return x.k; }, function (li, x) {
      if (!li._t) {
        li._t = li.appendChild(el("span", "t num dim"));
        li._x = li.appendChild(el("span"));
      }
      setText(li._t, x.time);
      setText(li._x, x.text);
    }, "li");
  }

  function fillLiveDetail(tr, f, flame) {
    let td = tr.firstChild;
    if (!td) {
      td = tr.appendChild(el("td"));
      td.colSpan = 3;
      td._kv = td.appendChild(el("div", "kv"));
      td._spark = svg("svg", { class: "spark chart", viewBox: "0 0 160 22", preserveAspectRatio: "none" });
      td._spark.append(svg("path", { class: "line" }));
      td._stack = td.appendChild(el("div", "stack mono"));
    }
    // The function's own sample weight over the window (M1: this used to be the whole
    // interval's sample count, the same for every row).
    const last = S.ivs[S.ivs.length - 1];
    const ev = last ? last.event : "cycles";
    const kv = [["process", f.comm + " (" + f.pid + ")"], ["module", f.module || "–"], ["total", L.fmtJ(f.total_j)],
      ["self weight (10 s)", L.fmtWeight(f.self_weight, ev)], ["total weight (10 s)", L.fmtWeight(f.total_weight, ev)]];
    td._kv.replaceChildren();
    for (const p of kv) {
      const s = el("span", "", p[0] + " ");
      s.append(el("b", "num", p[1]));
      td._kv.append(s);
    }
    const spanSpark = el("span", "", "self J per interval ");
    spanSpark.append(td._spark);
    td._kv.append(spanSpark);
    const vals = L.seriesOf(S.series, L.fnKey(f)).slice(-60);
    td._spark.firstChild.setAttribute("d", L.linePath(vals, 160, 20, Math.max.apply(null, vals.concat([1e-12])) * 1.1));
    const st = flame ? L.heaviestStack(flame.stacks, f.pid, f.function) : null;
    const lines = st ? st.frames.map(function (fr, i) { return "  ".repeat(Math.min(i, 12)) + L.shortName(fr); }) : ["(no stack in the window)"];
    const want = lines.join("\n");
    if (td._stack.dataset.v !== want) {
      td._stack.dataset.v = want;
      td._stack.replaceChildren.apply(td._stack, lines.map(function (l) { return el("div", "", l); }));
      td._stack.title = st ? "heaviest stack ending here, root first: " + L.fmtJ(st.energy_j) : "";
    }
  }

  function renderNow() {
    const last = S.ivs[S.ivs.length - 1];
    if (!last) return;
    const w = L.wattsOf(last);
    setText($("now-w"), L.fmtW(w.pkg));
    setText($("now-active"), L.fmtW(w.active));
    setText($("now-idle"), L.fmtW(w.idle));
  }

  function renderLiveVariant() {
    setText($("live-variant"), S.oc ? "" : "On Campus not reachable at " + S.ocURL + ": its functions show by name only.");
  }

  function renderWatts() {
    const box = $("watts-chart");
    const W = box.clientWidth || 800, pad = 22;
    // Height follows the window: 110 px on a small one, up to 260 px on a projector.
    const H = Math.round(Math.min(260, Math.max(110, window.innerHeight * 0.24))), ph = H - 14;
    box.setAttribute("height", H);
    if (!box._init) {
      box._init = true;
      box.append(svg("g", { class: "swaps" }), svg("path", { class: "idle" }), svg("path", { class: "active" }),
        svg("path", { class: "pkg" }), svg("line", { class: "axis" }), svg("text", { class: "ymax" }),
        svg("text", { class: "ymid" }), svg("text", { class: "x0" }), svg("text", { class: "x1" }),
        svg("line", { class: "guide", visibility: "hidden" }));
      box.addEventListener("mousemove", wattsHover);
      box.addEventListener("mouseleave", function () { hideTip(); box.querySelector(".guide").setAttribute("visibility", "hidden"); });
    }
    box.setAttribute("viewBox", "0 0 " + W + " " + H);
    const pts = S.ivs.map(L.wattsOf);
    const cw = W - pad;
    const max = L.niceMax(Math.max.apply(null, pts.map(function (p) { return p.pkg; }).concat([1])));
    const idle = pts.map(function (p) { return p.idle; });
    const pkg = pts.map(function (p) { return p.idle + p.active; });
    const zero = pts.map(function () { return 0; });
    const g = box;
    g.querySelector(".idle").setAttribute("d", L.bandPath(zero, idle, cw, ph, max));
    g.querySelector(".active").setAttribute("d", L.bandPath(idle, pkg, cw, ph, max));
    g.querySelector(".pkg").setAttribute("d", L.linePath(pkg, cw, ph, max));
    for (const p of g.querySelectorAll("path")) p.setAttribute("transform", "translate(" + pad + ",0)");
    const ax = g.querySelector(".axis");
    ax.setAttribute("x1", pad); ax.setAttribute("x2", W); ax.setAttribute("y1", ph + 0.5); ax.setAttribute("y2", ph + 0.5);
    const lab = function (cls, x, y, t, anchor) {
      const e = g.querySelector("." + cls);
      e.setAttribute("x", x); e.setAttribute("y", y); e.setAttribute("text-anchor", anchor || "start");
      setText(e, t);
    };
    lab("ymax", pad - 3, 9, String(max), "end");
    lab("ymid", pad - 3, ph / 2 + 3, String(max / 2), "end");
    // The caption says how much history the chart really holds: it starts when the
    // page opens and grows to KEEP intervals (it used to claim "last 2 min" always).
    const span = pts.length > 1 ? pts[pts.length - 1].t - pts[0].t : 0;
    setText($("watts-cap"), "Package power in watts, last " + L.fmtSpan(span));
    lab("x0", pad, H - 2, pts.length ? "-" + L.fmtSpan(span) : "");
    lab("x1", W, H - 2, "now", "end");
    // Variant swaps from On Campus, placed by time.
    const sw = g.querySelector(".swaps");
    sw.replaceChildren();
    if (S.oc && pts.length > 1) {
      const t0 = pts[0].t, t1 = pts[pts.length - 1].t;
      for (const s of S.oc.swaps) {
        const t = Date.parse(s.time);
        if (t < t0 || t > t1) continue;
        const x = pad + ((t - t0) / (t1 - t0)) * cw;
        const line = svg("line", { class: "swap", x1: x, x2: x, y1: 0, y2: ph });
        const title = svg("title", {});
        title.textContent = s.slot + ": " + s.from + " → " + s.to + " (" + s.by + ")";
        line.append(title);
        const t2 = svg("text", { class: "swap-l", x: x + 3, y: 10 });
        t2.textContent = s.to;
        sw.append(line, t2);
      }
    }
    box._geo = { pad: pad, cw: cw, ph: ph, pts: pts };
  }

  function wattsHover(ev) {
    const box = $("watts-chart"), geo = box._geo;
    if (!geo || geo.pts.length < 2) return;
    const r = box.getBoundingClientRect();
    const x = ((ev.clientX - r.left) / r.width) * (geo.pad + geo.cw);
    const i = Math.round(((x - geo.pad) / geo.cw) * (geo.pts.length - 1));
    const p = geo.pts[Math.max(0, Math.min(geo.pts.length - 1, i))];
    const gx = geo.pad + (Math.max(0, Math.min(geo.pts.length - 1, i)) / (geo.pts.length - 1)) * geo.cw;
    const guide = box.querySelector(".guide");
    guide.setAttribute("x1", gx); guide.setAttribute("x2", gx); guide.setAttribute("y1", 0); guide.setAttribute("y2", geo.ph);
    guide.setAttribute("visibility", "visible");
    showTip(ev, [el("div", "num", new Date(p.t).toLocaleTimeString()), tipLine("package", L.fmtW(p.pkg)),
      tipLine("active", L.fmtW(p.active)), tipLine("idle", L.fmtW(p.idle))]);
  }

  // --- Flamegraph ---

  async function viewFlame() {
    const fr = await get(API + "/flame?window=10s" + (S.pid ? "&pid=" + S.pid : ""));
    S.flame = fr;
    renderFlame();
  }

  function renderFlame() {
    const fr = S.flame;
    if (!fr) return;
    const box = $("flame");
    // Taller rows and bigger labels on a tall window (a projector), so frames read from the back.
    const big = window.innerHeight >= 760;
    const W = box.clientWidth || 900, RH = big ? 22 : 18, CW = big ? 7.6 : 6.4;
    box.classList.toggle("big", big);
    const tree = L.buildFlameTree(fr.stacks);
    const lay = L.flameLayout(tree, S.zoom, W, 0.6);
    S.zoom = lay.focus;
    $("flame-empty").hidden = fr.stacks.length > 0;
    const q = $("flame-search").value.trim();
    const depth = lay.rects.reduce(function (m, r) { return Math.max(m, r.depth); }, 0) + 1;
    const H = depth * RH;
    box.setAttribute("viewBox", "0 0 " + W + " " + H);
    box.setAttribute("height", H);
    const old = box._g || new Map();
    const next = new Map();
    for (const r of lay.rects) {
      let g = old.get(r.key);
      if (!g) {
        g = svg("g", {});
        g.append(svg("rect", { height: RH - 1 }), svg("text", {}));
        g.addEventListener("click", function () { S.zoom = g._r.path; renderFlame(); });
        g.addEventListener("mousemove", function (ev) { flameTip(ev, g._r); });
        g.addEventListener("mouseleave", hideTip);
        box.append(g);
      }
      g._r = r;
      const y = r.depth * RH; // root on top: icicle order reads like the Functions stack
      const rc = g.firstChild, tx = g.lastChild;
      rc.setAttribute("x", r.x.toFixed(1));
      rc.setAttribute("y", y);
      rc.setAttribute("height", RH - 1); // the row height follows the window
      rc.setAttribute("width", Math.max(0.5, r.w).toFixed(1));
      rc.setAttribute("fill", L.frameColor(r.name, r.kind));
      tx.setAttribute("x", (r.x + 4).toFixed(1));
      tx.setAttribute("y", y + (big ? 15.5 : 12.5));
      const label = r.kind === "user" ? L.shortName(r.name) : r.name;
      const fit = Math.floor((r.w - 8) / CW);
      setText(tx, fit < 3 ? "" : label.length > fit ? label.slice(0, fit - 1) + "…" : label);
      const hit = L.matches(r.name, q);
      g.setAttribute("class", (r.ancestor ? "anc " : "") + (q ? (hit ? "hit" : "dim") : ""));
      next.set(r.key, g);
    }
    old.forEach(function (g, k) { if (!next.has(k)) g.remove(); });
    box._g = next;
    box._total = tree.value;
    if (q) {
      const m = L.searchFlame(fr.stacks, q);
      setText($("flame-match"), "match " + L.fmtJ(m.j) + " (" + L.fmtPct(m.pct) + ")");
    } else setText($("flame-match"), L.fmtJ(tree.value) + " in 10 s, estimated");
    setText($("flame-crumb"), lay.focus.length ? "zoom: " + lay.focus.map(L.shortName).join(" › ") + "  (click the top bar to zoom out)" : "click a frame to zoom");
  }

  function flameTip(ev, r) {
    const total = $("flame")._total || 0;
    showTip(ev, [el("div", "mono", r.name), tipLine("total", L.fmtJ(r.value) + " (" + L.fmtPct(total > 0 ? (100 * r.value) / total : 0) + ")"),
      tipLine("self", L.fmtJ(r.self))]);
  }

  // --- Functions ---

  async function viewFunctions() {
    const [fr, pr] = await Promise.all([get(fnQuery(S.fnWindow, 0)), get(API + "/processes?window=" + S.fnWindow + "&n=0")]);
    S.procs = pr.processes;
    fillProcSelect(pr.processes);
    S.fnRows = fr.functions;
    setText($("fn-count"), fr.count + " functions · " + L.fmtJ(fr.window.shown_j) + " over " + fr.window.intervals + " intervals");
    renderFunctions();
    if (S.selected) await renderDetail();
  }

  function fillProcSelect(procs) {
    const sel = $("fn-proc");
    const want = ["0"].concat(procs.map(function (p) { return String(p.pid); }));
    if (S.pid && want.indexOf(String(S.pid)) < 0) want.push(String(S.pid));
    const have = Array.from(sel.options).map(function (o) { return o.value; });
    if (have.join() === want.join()) return;
    sel.replaceChildren(new Option("all", "0"));
    for (const p of procs) sel.append(new Option(p.comm + " (" + p.pid + ")", p.pid));
    if (S.pid && !procs.some(function (p) { return p.pid === S.pid; })) sel.append(new Option("pid " + S.pid, S.pid));
    sel.value = String(S.pid);
  }

  function renderFunctions() {
    const rows = L.sortRows(S.fnRows, S.sort.col, S.sort.desc);
    for (const th of document.querySelectorAll("#fn-table th")) {
      th.classList.toggle("asc", th.dataset.col === S.sort.col && !S.sort.desc);
      th.classList.toggle("desc", th.dataset.col === S.sort.col && S.sort.desc);
    }
    syncRows($("fn-table").tBodies[0], rows, L.fnKey, function (tr, f) {
      tr.classList.toggle("sel", !!S.selected && S.selected.key === L.fnKey(f));
      setCells(tr, [L.fmtJ(f.self_j), L.fmtPct(f.self_pct), L.fmtJ(f.total_j), L.fmtPct(f.total_pct),
        { text: L.shortName(f.function), cls: "fn mono", title: f.function },
        { text: f.module || "–", cls: "l mono", title: f.module }, String(f.pid), { text: f.comm, cls: "l" }]);
      tr.onclick = function () {
        S.selected = { key: L.fnKey(f), f: f };
        renderFunctions();
        renderDetail();
      };
    });
  }

  async function renderDetail() {
    const pane = $("fn-detail");
    if (!S.selected) {
      pane.hidden = true;
      return;
    }
    pane.hidden = false;
    const f = S.fnRows.find(function (x) { return L.fnKey(x) === S.selected.key; }) || S.selected.f;
    setText($("fd-name"), f.function + "  ·  " + f.comm + " (" + f.pid + ")");
    const fl = await get(API + "/flame?window=" + S.fnWindow + "&pid=" + f.pid);
    const cc = L.callersCallees(fl.stacks, f.pid, f.function);
    const fill = function (id, list) {
      syncRows($(id).tBodies[0], list.slice(0, 30), function (x) { return x.name; }, function (tr, x) {
        setCells(tr, [{ text: L.shortName(x.name), cls: "fn mono", title: x.name }, L.fmtJ(x.j),
          L.fmtPct(cc.total > 0 ? (100 * x.j) / cc.total : 0)]);
        tr.onclick = null;
      });
    };
    fill("fd-callers", cc.callers.length ? cc.callers : [{ name: "(root of every stack)", j: cc.total }]);
    fill("fd-callees", cc.callees.length ? cc.callees : [{ name: "(none: a leaf)", j: 0 }]);
    const self = L.seriesOf(S.series, S.selected.key);
    const total = L.seriesOf(S.series, S.selected.key + "|total");
    const box = $("fd-chart");
    const W = box.clientWidth || 300, H = 110;
    box.setAttribute("viewBox", "0 0 " + W + " " + H);
    if (!box.firstChild) box.append(svg("path", { class: "line" }), svg("path", { class: "line2" }), svg("text", { x: 2, y: 10 }));
    const max = L.niceMax(Math.max.apply(null, total.concat(self, [1e-9])));
    box.children[0].setAttribute("d", L.linePath(total, W, H - 4, max));
    box.children[1].setAttribute("d", L.linePath(self, W, H - 4, max));
    setText(box.lastChild, L.fmtJ(max));
    setText($("fd-sum"), "self " + L.fmtJ(cc.self) + " · total " + L.fmtJ(cc.total) + " in the window");
  }

  // --- Processes ---

  async function viewProcesses() {
    const [pr, ep] = await Promise.all([
      get(API + "/processes?window=10s&n=0"),
      get(API + "/endpoints?window=10s&n=0" + (S.pid ? "&pid=" + S.pid : "")),
    ]);
    S.procs = pr.processes;
    renderFilter();
    // A busy machine has dozens of processes, which pushed the endpoints far below the
    // fold: show the top PROC_TOP (plus the filtered one) unless "show all" is on.
    const PROC_TOP = 12, many = pr.processes.length > PROC_TOP + 2;
    const procs = S.procAll || !many ? pr.processes : pr.processes.filter(function (p, i) { return i < PROC_TOP || p.pid === S.pid; });
    $("proc-more").hidden = !many;
    setText($("proc-toggle"), S.procAll ? "Show the top " + PROC_TOP : "Show all " + pr.processes.length + " processes");
    syncRows($("proc-table").tBodies[0], procs, function (p) { return String(p.pid); }, function (tr, p) {
      tr.classList.toggle("sel", p.pid === S.pid);
      setCells(tr, [{ text: p.comm, cls: "l" }, String(p.pid), L.fmtJ(p.energy_j), { text: L.fmtPct(p.pct), cls: "share num", bar: p.pct }]);
      tr.onclick = function () { setPid(p.pid === S.pid ? 0 : p.pid); };
    });
    // Per-endpoint joules (S12): each stack's energy goes to the handler frame in it.
    $("ep-table").hidden = !ep.endpoints.length; // the note below says why it is empty
    syncRows($("ep-table").tBodies[0], ep.endpoints, function (e) { return e.pid + " " + e.handler; }, function (tr, e) {
      setCells(tr, [{ text: e.endpoint, cls: "l", title: e.handler }, { text: e.comm + " (" + e.pid + ")", cls: "l" },
        L.fmtJ(e.energy_j), { text: L.fmtPct(e.pct), cls: "share num", bar: e.pct }]);
    });
    setText($("ep-other"), ep.endpoints.length
      ? "Outside any request handler (background work, GC, other programs): " + L.fmtJ(ep.other_j)
      : "No request handlers in the window. EcoBPF finds them in Go net/http servers (On Campus, the mock web app).");
  }

  // --- Variants (read-only, from On Campus's status endpoint) ---

  // Only the Live, Variants and Advisor views call this. While On Campus is down, the browser
  // logs every failed fetch, so after a failure it waits L.OC_RETRY_MS before trying
  // again (changing the URL retries at once).
  async function pollOnCampus() {
    const now = Date.now();
    if (!L.ocDue(now, S.ocRetryAt)) return;
    let ok = false;
    try {
      const r = await fetch(S.ocURL.replace(/\/+$/, "") + "/staff-room/status.json", { cache: "no-store" });
      if (!r.ok) throw new Error("HTTP " + r.status);
      S.oc = await r.json();
      S.ocErr = "";
      ok = true;
    } catch (e) {
      S.oc = null;
      S.ocErr = e.message;
    }
    S.ocRetryAt = L.ocRetryAt(now, ok);
  }

  async function viewVariants() {
    await pollOnCampus();
    const oc = S.oc;
    setText($("oc-state"), oc ? "ok · pid " + oc.pid + " · " + oc.students + " students" : "not reachable (" + S.ocErr + "), retrying every " + L.OC_RETRY_MS / 1000 + " s");
    let fns = [];
    if (oc) fns = (await get(API + "/functions?window=10s&n=0&pid=" + oc.pid)).functions;
    const slots = oc ? oc.slots : [];
    $("var-table").hidden = !slots.length; // no empty header while On Campus is away
    syncRows($("var-table").tBodies[0], slots, function (s) { return s.name; }, function (tr, s) {
      const e = L.variantJ(fns, s.active);
      const others = s.variants.filter(function (v) { return v.name !== s.active.name; }).map(function (v) { return v.label; });
      setCells(tr, [{ text: s.label, cls: "l" },
        { text: s.active.label, cls: "l", title: s.active.about + (others.length ? "\nOther versions: " + others.join(", ") : "") },
        { text: L.kindLabel(s.active.kind), cls: "l dim" },
        { text: L.shortName(s.active.func), cls: "fn mono", title: [s.active.func].concat(s.active.helpers || []).join("\n") },
        { text: e.seen ? L.fmtJ(e.j) : "–", title: e.seen ? "estimate: the function and " + (s.active.helpers || []).length + " helper(s), inclusive" : "EcoBPF has no samples of this version in the window" }]);
    });
    const c = oc ? oc.compare : null;
    const last = c && c.last;
    setText($("cmp-state"), !c ? "needs On Campus" : c.running ? "running: phase " + c.phase + ", " + c.variant + ", " + c.stage + ", " + Math.round(c.left_s) + " s left"
      : last ? last.slot_label + ", finished " + new Date(last.finished).toLocaleTimeString() : "no race run yet: start one in On Campus's Staff Room (Race)");
    $("cmp-table").hidden = !last;
    syncRows($("cmp-table").tBodies[0], last ? last.phases : [], function (p) { return p.variant.name; }, function (tr, p) {
      setCells(tr, [{ text: p.variant.label, cls: "l", title: p.variant.func }, String(p.requests), p.req_per_s.toFixed(1),
        L.fmtMs(p.ms_per_request),
        p.have_energy ? L.fmtJ(p.energy_j) : "–", p.have_energy && p.j_per_request > 0 ? L.fmtJ(p.j_per_request) : "–", { text: p.note || "", cls: "l dim note", title: p.note || "" }]);
    });
    setText($("cmp-winner"), !last ? "" : last.winner ? "Winner: " + last.winner + ", " + last.saving_pct.toFixed(1) + "% fewer joules per request (estimate)" : (last.note || "No winner: no joules"));
    if ($("swap-details").open) {
      const sw = oc ? oc.swaps.slice().reverse() : [];
      syncRows($("swap-table").tBodies[0], sw, function (s) { return s.time + s.slot; }, function (tr, s) {
        setCells(tr, [{ text: new Date(s.time).toLocaleTimeString(), cls: "l num" }, { text: s.slot, cls: "l" },
          { text: s.from + " → " + s.to, cls: "l" }, { text: s.by, cls: "l dim" }]);
      });
    }
  }

  // --- Advisor ---
  // Explains one On Campus feature at a time (logic.js: advise). A new question gets a
  // short "reading" pause while the answer is put together; the same answer refreshed
  // each second only updates its numbers.

  const ADV_WAIT_MS = 1100;

  async function windowFns() {
    const fr = await get(API + "/functions?window=10s&n=0");
    let active = 0;
    for (const f of fr.functions) active += f.self_j; // Σ self = active energy (invariant)
    return { fns: fr.functions, active: active };
  }

  function renderAdvice(box, ad) {
    const parts = [el("p", "head", ad.title), el("p", "fn mono", ad.func), el("p", "sum", ad.summary)];
    for (const sct of ad.sections) {
      const sec = el("section");
      sec.append(el("h3", "", sct.h), el("p", "", sct.p));
      parts.push(sec);
    }
    if (ad.fix) {
      const fx = el("div", "fix");
      fx.append(el("h3", "", "How to change it"), el("p", "", ad.fix.p), el("p", "dim", ad.fix.how));
      parts.push(fx);
    }
    parts.push(el("p", "foot", "Explains only; it changes no code. Every joule figure is an estimate."));
    box.replaceChildren.apply(box, parts);
  }

  // showAdvice puts ad in box: after a short pause when it is a new question, in place
  // when it only refreshes the one already shown.
  function showAdvice(box, ad, state) {
    const text = JSON.stringify(ad);
    if (state.key === ad.key) {
      if (state.ready && state.text !== text) { state.text = text; renderAdvice(box, ad); }
      state.pending = ad;
      return;
    }
    state.key = ad.key; state.ready = false; state.pending = ad;
    box.replaceChildren(el("p", "head", ad.title), el("p", "wait", "Reading the last 10 s of estimates and the version list"));
    clearTimeout(state.timer);
    state.timer = setTimeout(function () {
      if (state.key !== ad.key) return;
      state.ready = true; state.text = JSON.stringify(state.pending);
      renderAdvice(box, state.pending);
    }, ADV_WAIT_MS);
  }

  async function viewAdvisor() {
    await pollOnCampus();
    const oc = S.oc;
    setText($("adv-state"), oc ? "On Campus ok · pid " + oc.pid : "On Campus not reachable (" + S.ocErr + "), retrying every " + L.OC_RETRY_MS / 1000 + " s");
    const finds = L.advisorFindings(oc);
    $("adv-empty").hidden = finds.length > 0;
    setText($("adv-empty"), "The Advisor explains On Campus's features. Start On Campus, or set its address in Variants.");
    if (!finds.some(function (x) { return x.slot.name === S.advSel; })) S.advSel = finds.length ? finds[0].slot.name : "";
    syncRows($("adv-table").tBodies[0], finds, function (x) { return x.slot.name; }, function (tr, x) {
      const k = x.slot.active.kind, tag = el("span", "tag " + (k || "").charAt(0), (k || "?").charAt(0).toUpperCase());
      tag.title = L.kindLabel(k);
      const name = el("span", "", x.slot.label);
      name.append(el("span", "sub", x.slot.active.label + (x.fix ? " → " + x.fix.label : "")));
      setCells(tr, [{ node: tag, cls: "l" }, { node: name, cls: "l" }]);
      tr.classList.toggle("sel", x.slot.name === S.advSel);
      tr.onclick = function () { S.advSel = x.slot.name; tick(); };
    });
    const pick = finds.find(function (x) { return x.slot.name === S.advSel; });
    if (!pick) { $("adv-body").replaceChildren(); S.advMain = {}; return; }
    const w = await windowFns();
    showAdvice($("adv-body"), L.advise(pick.slot, w.fns, w.active), S.advMain);
  }

  const VIEWS = { live: viewLive, flame: viewFlame, functions: viewFunctions, processes: viewProcesses, variants: viewVariants, advisor: viewAdvisor };

  // --- Wiring ---

  // openAdvisor explains one function in the side panel: the On Campus feature it
  // belongs to when it is one of their versions (or a helper of one), else its joules.
  async function openAdvisor(name) {
    setText($("adv-fn"), name || "");
    $("adv-panel").hidden = false;
    S.advSide = S.advSide || {};
    S.advSide.key = ""; // a new question every time the button is pressed
    S.ocRetryAt = 0;
    await pollOnCampus();
    const slot = S.oc && S.oc.slots.find(function (sl) {
      return [sl.active.func].concat(sl.active.helpers || []).indexOf(name) >= 0;
    });
    const w = await windowFns();
    let ad;
    if (slot) {
      ad = L.advise(slot, w.fns, w.active);
    } else {
      const f = w.fns.find(function (x) { return x.function === name; }) || (S.selected && S.selected.f) || {};
      const pct = w.active > 0 ? L.fmtPct(100 * (f.total_j || 0) / w.active) : "–";
      ad = { key: "fn:" + name, title: L.shortName(name || ""), func: name || "", fix: null,
        summary: "Self " + L.fmtJ(f.self_j || 0) + " · total " + L.fmtJ(f.total_j || 0) + " in the last 10 s (" + pct + " of the active energy, estimated).",
        sections: [{ h: "Where it goes", p: (f.self_j || 0) >= 0.5 * (f.total_j || 0)
          ? "Most of it is spent in this function's own code (self). Look at its loops and allocations first."
          : "Most of it is spent in the functions it calls. Open its callees below, or find it in the Flamegraph." }] };
    }
    showAdvice($("adv-side"), ad, S.advSide);
  }

  function init() {
    setTheme(localStorage.getItem("ecobpf.theme") || "dark");
    $("theme").onclick = function () { setTheme(document.documentElement.dataset.theme === "dark" ? "light" : "dark"); };
    $("filter-clear").onclick = function () { setPid(0); };
    for (const a of document.querySelectorAll("#tabs a")) {
      a.onclick = function (e) {
        e.preventDefault();
        location.hash = L.makeHash(a.dataset.tab, S.pid);
      };
    }
    $("fn-proc").onchange = function (e) { setPid(parseInt(e.target.value, 10) || 0); };
    $("fn-window").onchange = function (e) { S.fnWindow = e.target.value; tick(); };
    for (const th of document.querySelectorAll("#fn-table th")) {
      th.onclick = function () {
        const col = th.dataset.col;
        S.sort = { col: col, desc: S.sort.col === col ? !S.sort.desc : !(col === "function" || col === "module" || col === "comm") };
        renderFunctions();
      };
    }
    $("fd-close").onclick = function () { S.selected = null; renderFunctions(); renderDetail(); };
    $("fd-ask").onclick = function () { if (S.selected) openAdvisor(S.selected.f.function); };
    $("adv-close").onclick = function () { $("adv-panel").hidden = true; };
    $("flame-search").oninput = renderFlame;
    $("proc-toggle").onclick = function () { S.procAll = !S.procAll; tick(); };
    $("oc-url").value = S.ocURL;
    const srLink = function () { $("sr-link").href = S.ocURL.replace(/\/+$/, "") + "/staff-room"; };
    srLink();
    $("oc-url").onchange = function (e) {
      S.ocURL = e.target.value.trim() || "http://127.0.0.1:8080";
      localStorage.setItem("ecobpf.oncampus", S.ocURL);
      srLink();
      S.ocRetryAt = 0;
      tick();
    };
    $("swap-details").ontoggle = tick;
    window.addEventListener("hashchange", applyHash);
    document.addEventListener("keydown", function (e) {
      if (e.altKey || e.ctrlKey || e.metaKey || /^(INPUT|SELECT|TEXTAREA)$/.test(e.target.tagName)) return;
      const tabs = document.querySelectorAll("#tabs a"), i = Number(e.key) - 1;
      if (i >= 0 && i < tabs.length) location.hash = L.makeHash(tabs[i].dataset.tab, S.pid); // keeps the process filter
    });
    window.addEventListener("resize", function () { if (S.tab === "flame") renderFlame(); else if (S.tab === "live") renderWatts(); });
    document.addEventListener("visibilitychange", function () { if (!document.hidden) tick(); });
    applyHash();
    setInterval(tick, 1000);
  }

  init();
})();
