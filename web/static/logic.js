// logic.js: the dashboard's pure functions (no DOM, no fetch). Formatting, sorting,
// the flame graph tree and layout, callers/callees, per-function series and chart
// paths. Tested by web/logic_test.js under node (run from `go test ./web`).
// Every joule figure the dashboard shows is an estimate.
(function (root) {
  "use strict";

  // --- Formatting ---

  function fmtJ(j) {
    if (!isFinite(j) || j === 0) return "0 J";
    const a = Math.abs(j);
    if (a >= 1000) return (j / 1000).toFixed(2) + " kJ";
    if (a >= 10) return j.toFixed(1) + " J";
    if (a >= 1) return j.toFixed(2) + " J";
    if (a >= 0.001) return (j * 1000).toFixed(1) + " mJ";
    return (j * 1e6).toFixed(0) + " µJ";
  }

  function fmtW(w) {
    if (!isFinite(w)) return "– W";
    return w.toFixed(1) + " W";
  }

  function fmtPct(p) {
    if (!isFinite(p)) return "–";
    return p.toFixed(1) + "%";
  }

  // fmtWeight shows a sample weight in its event's unit: CPU cycles for "cycles",
  // CPU time for "cpu-clock" (its weight is ns). The eBPF map sums weight per stack,
  // so the weight is what a function's share of the energy comes from.
  function fmtWeight(w, event) {
    if (!isFinite(w) || w < 0) return "–";
    if (event === "cpu-clock") {
      if (w >= 1e9) return (w / 1e9).toFixed(2) + " s CPU";
      if (w >= 1e6) return (w / 1e6).toFixed(1) + " ms CPU";
      return (w / 1e3).toFixed(0) + " µs CPU";
    }
    const units = [[1e12, "T"], [1e9, "G"], [1e6, "M"], [1e3, "k"]];
    for (const u of units) if (w >= u[0]) return (w / u[0]).toFixed(2) + " " + u[1] + " cycles";
    return String(w) + " cycles";
  }

  // fmtSpan is a duration for captions: "25 s" below 90 s, else whole minutes.
  function fmtSpan(ms) {
    const s = Math.max(0, Math.round(ms / 1000));
    return s < 90 ? s + " s" : Math.round(s / 60) + " min";
  }

  // fmtMs is a time per request: µs below 1 ms (a race's fast version used to show
  // "0.01 ms"), then ms with 2 decimals, 1 from 10 ms. No time → "–".
  function fmtMs(ms) {
    if (!(ms > 0) || !isFinite(ms)) return "–";
    if (ms < 1) return Math.max(1, Math.round(ms * 1000)) + " µs";
    return ms.toFixed(ms < 10 ? 2 : 1) + " ms";
  }

  // --- On Campus status polling ---

  // After a failed status fetch the dashboard waits OC_RETRY_MS before the next one
  // (a down On Campus would otherwise log a network error every second).
  const OC_RETRY_MS = 10000;

  function ocRetryAt(now, ok) {
    return ok ? 0 : now + OC_RETRY_MS;
  }

  function ocDue(now, retryAt) {
    return now >= retryAt;
  }

  // shortName drops the import path of a Go symbol:
  // "github.com/a/b/search.rankNaive" → "search.rankNaive". Slashes inside
  // parentheses or brackets (receivers, type parameters) are kept.
  function shortName(name) {
    let cut = name.length;
    for (const c of ["(", "["]) {
      const i = name.indexOf(c);
      if (i >= 0 && i < cut) cut = i;
    }
    const slash = name.lastIndexOf("/", cut - 1);
    return slash >= 0 ? name.slice(slash + 1) : name;
  }

  // rowLabels names each function row by its short name, adding the process
  // ("name · comm (pid)") when the same short name appears for more than one row, so
  // rows of one shared function in many processes (e.g. runtime.mallocgc) can be told
  // apart. Returns labels in row order.
  function rowLabels(rows) {
    const n = new Map();
    for (const r of rows) {
      const s = shortName(r.function);
      n.set(s, (n.get(s) || 0) + 1);
    }
    return rows.map(function (r) {
      const s = shortName(r.function);
      return n.get(s) > 1 ? s + " · " + r.comm + " (" + r.pid + ")" : s;
    });
  }

  function fnKey(f) {
    return f.pid + "|" + f.function + "|" + f.module;
  }

  // --- Plain-language overview (Live) ---

  // friendlyName names a function row for the overview. On Campus functions (its
  // pid, from status.json) are named by feature and version, e.g. "Search ranking:
  // Naive"; a version's background helper adds "(background)". Everything else gets
  // its short name without a "main." prefix, and the process. sub is the function's
  // short name, shown under On Campus labels only (elsewhere the label already is it).
  function friendlyName(f, oc) {
    const sub = shortName(f.function);
    if (oc && f.pid === oc.pid) {
      for (const sl of oc.slots || []) {
        for (const v of sl.variants || []) {
          if (v.func === f.function) return { label: sl.label + ": " + v.label, sub: sub, app: true };
          if ((v.helpers || []).indexOf(f.function) >= 0) return { label: sl.label + ": " + v.label + " (background)", sub: sub, app: true };
        }
      }
    }
    if (f.function === "[kernel]") return { label: "Kernel work for " + f.comm, sub: sub, app: false };
    const short = sub.indexOf("main.") === 0 ? sub.slice(5) : sub;
    return { label: short + " · " + f.comm, sub: sub, app: false };
  }

  // movers compares the last n intervals of each series key with the n before them
  // and returns the biggest changes, largest first: {key, before, after, delta} in
  // joules. Needs 2n intervals; changes under minShare of the busier window's total
  // are dropped, so a steady machine shows none.
  function movers(st, n, top, minShare) {
    if (st.seqs.length < 2 * n) return [];
    const out = [];
    let totA = 0, totB = 0;
    st.data.forEach(function (_, key) {
      if (key.endsWith("|total")) return;
      const v = seriesOf(st, key);
      let b = 0, a = 0;
      for (let i = v.length - 2 * n; i < v.length - n; i++) b += v[i];
      for (let i = v.length - n; i < v.length; i++) a += v[i];
      totB += b;
      totA += a;
      out.push({ key: key, before: b, after: a, delta: a - b });
    });
    const floor = Math.max(totA, totB) * (minShare || 0);
    return out.filter(function (m) { return Math.abs(m.delta) > floor && m.delta !== 0; })
      .sort(function (x, y) { return Math.abs(y.delta) - Math.abs(x.delta) || (x.key < y.key ? -1 : 1); })
      .slice(0, top);
  }

  // variantJ is an On Campus version's estimated joules in a /functions list: its
  // function's inclusive J plus each background helper's (a helper never runs on the
  // version's own stack, so nothing counts twice; Race counts the same way).
  function variantJ(fns, v) {
    const names = [v.func].concat(v.helpers || []);
    let j = 0, seen = false;
    for (const f of fns) {
      if (names.indexOf(f.function) >= 0) {
        j += f.total_j;
        seen = true;
      }
    }
    return { j: j, seen: seen };
  }

  function kindLabel(k) {
    return { efficient: "Efficient", baseline: "Baseline", redundant: "Energy-redundant" }[k] || "–";
  }

  // recentSwaps lists On Campus version switches newer than now − ms, newest first,
  // with the feature's label instead of its slot name.
  function recentSwaps(oc, now, ms) {
    if (!oc || !oc.swaps) return [];
    const label = {};
    for (const sl of oc.slots || []) label[sl.name] = sl.label;
    return oc.swaps.filter(function (w) { return now - Date.parse(w.time) <= ms; })
      .map(function (w) { return { time: w.time, feature: label[w.slot] || w.slot, from: w.from, to: w.to, by: w.by }; })
      .reverse();
  }

  // --- Sorting ---

  // sortRows returns a sorted copy. Numbers sort numerically, everything else as
  // text; ties keep a stable order by key so rows don't jump between refreshes.
  function sortRows(rows, col, desc, key) {
    const k = key || fnKey;
    const out = rows.slice();
    out.sort(function (a, b) {
      const x = a[col], y = b[col];
      let c;
      if (typeof x === "number" && typeof y === "number") c = x - y;
      else c = String(x).localeCompare(String(y));
      if (desc) c = -c;
      if (c !== 0) return c;
      const ka = k(a), kb = k(b);
      return ka < kb ? -1 : ka > kb ? 1 : 0;
    });
    return out;
  }

  // --- Flame graph ---

  function frameKind(name) {
    if (name === "[kernel]") return "kernel";
    if (name.indexOf("[unknown]") === 0) return "unknown";
    return "user";
  }

  // buildFlameTree folds /flame stacks into a tree: root "all" → one node per
  // process ("comm (pid)") → frames, root first. value = inclusive J, self = J of
  // stacks ending at the node.
  function buildFlameTree(stacks) {
    const root = { name: "all", kind: "root", value: 0, self: 0, children: new Map() };
    for (const s of stacks) {
      const e = s.energy_j;
      if (!(e > 0)) continue;
      root.value += e;
      const pname = s.comm + " (" + s.pid + ")";
      let node = child(root, pname, "process");
      node.value += e;
      for (const f of s.frames) {
        node = child(node, f, frameKind(f));
        node.value += e;
      }
      node.self += e;
    }
    return root;
  }

  function child(node, name, kind) {
    let c = node.children.get(name);
    if (!c) {
      c = { name: name, kind: kind, value: 0, self: 0, children: new Map() };
      node.children.set(name, c);
    }
    return c;
  }

  // findPath walks names from the root; it returns the deepest node that exists and
  // the path to it (a zoom target can vanish when its stacks leave the window).
  function findPath(root, path) {
    let node = root;
    const got = [];
    for (const name of path || []) {
      const c = node.children.get(name);
      if (!c) break;
      node = c;
      got.push(name);
    }
    return { node: node, path: got };
  }

  // flameLayout places the tree for a given zoom: the focus node spans the full
  // width, its ancestors are drawn full width above it (marked ancestor), and its
  // descendants split their parent's width by value, children in name order so
  // frames keep their place between refreshes. Rects narrower than minPx are left
  // out. Each rect's key is its path joined by ";".
  function flameLayout(root, focusPath, width, minPx) {
    const f = findPath(root, focusPath);
    const rects = [];
    const names = [];
    let node = root;
    for (let d = 0; d < f.path.length; d++) {
      rects.push(rect(node, names, d, 0, width, true));
      names.push(f.path[d]);
      node = node.children.get(f.path[d]);
    }
    const scale = node.value > 0 ? width / node.value : 0;
    place(node, names, f.path.length, 0, scale, minPx || 0, rects, true);
    return { rects: rects, focus: f.path, total: node.value };
  }

  function rect(node, names, depth, x, w, ancestor) {
    const path = names.concat([node.name]);
    return { key: path.join(";"), path: path.slice(1), name: node.name, kind: node.kind, depth: depth,
      x: x, w: w, value: node.value, self: node.self, ancestor: !!ancestor };
  }

  function place(node, names, depth, x, scale, minPx, rects, isFocus) {
    const w = node.value * scale;
    if (!isFocus && w < minPx) return;
    rects.push(rect(node, names, depth, x, w, false));
    const kids = Array.from(node.children.values()).sort(function (a, b) {
      return a.name < b.name ? -1 : a.name > b.name ? 1 : 0;
    });
    const sub = names.concat([node.name]);
    let cx = x;
    for (const c of kids) {
      place(c, sub, depth + 1, cx, scale, minPx, rects, false);
      cx += c.value * scale;
    }
  }

  // searchFlame sums the J of every stack that has a frame matching q (once per
  // stack), and returns it with the share of the total.
  function searchFlame(stacks, q) {
    const needle = (q || "").toLowerCase();
    let hit = 0, all = 0;
    for (const s of stacks) {
      all += s.energy_j;
      if (needle && s.frames.some(function (f) { return f.toLowerCase().indexOf(needle) >= 0; })) hit += s.energy_j;
    }
    return { j: hit, pct: all > 0 ? (100 * hit) / all : 0 };
  }

  function matches(name, q) {
    return !!q && name.toLowerCase().indexOf(q.toLowerCase()) >= 0;
  }

  // frameColor gives a warm (amber) colour per name, stable across refreshes;
  // kernel frames are red-brown, unknown ones grey, process rows neutral.
  function frameColor(name, kind) {
    if (kind === "kernel") return "hsl(12, 55%, 52%)";
    if (kind === "unknown") return "hsl(30, 6%, 55%)";
    if (kind === "process" || kind === "root") return "hsl(35, 14%, 66%)";
    let h = 0;
    for (let i = 0; i < name.length; i++) h = (h * 31 + name.charCodeAt(i)) >>> 0;
    const hue = 26 + (h % 22);
    const light = 48 + ((h >>> 8) % 14);
    return "hsl(" + hue + ", 80%, " + light + "%)";
  }

  // --- Function detail ---

  // callersCallees sums, over the stacks of one process, the J of stacks where
  // fn is called by each caller (frame above it) and calls each callee (frame below
  // it). Each neighbour counts once per stack. self is the J of stacks ending at fn.
  function callersCallees(stacks, pid, fn) {
    const callers = new Map(), callees = new Map();
    let self = 0, total = 0;
    for (const s of stacks) {
      if (s.pid !== pid) continue;
      const fr = s.frames;
      if (fr.indexOf(fn) < 0) continue;
      total += s.energy_j;
      if (fr[fr.length - 1] === fn) self += s.energy_j;
      const up = new Set(), down = new Set();
      for (let i = 0; i < fr.length; i++) {
        if (fr[i] !== fn) continue;
        if (i > 0) up.add(fr[i - 1]);
        if (i < fr.length - 1) down.add(fr[i + 1]);
      }
      up.forEach(function (n) { callers.set(n, (callers.get(n) || 0) + s.energy_j); });
      down.forEach(function (n) { callees.set(n, (callees.get(n) || 0) + s.energy_j); });
    }
    return { self: self, total: total, callers: byValue(callers), callees: byValue(callees) };
  }

  function byValue(m) {
    return Array.from(m, function (e) { return { name: e[0], j: e[1] }; })
      .sort(function (a, b) { return b.j - a.j || (a.name < b.name ? -1 : 1); });
  }

  // heaviestStack is the stack of one process with the most J whose leaf is fn
  // (or, if fn is never a leaf, that contains fn).
  function heaviestStack(stacks, pid, fn) {
    let best = null, bestAny = null;
    for (const s of stacks) {
      if (s.pid !== pid || s.frames.indexOf(fn) < 0) continue;
      if (s.frames[s.frames.length - 1] === fn && (!best || s.energy_j > best.energy_j)) best = s;
      if (!bestAny || s.energy_j > bestAny.energy_j) bestAny = s;
    }
    return best || bestAny;
  }

  // --- Series (joules over time, per function) ---

  function newSeries(max) {
    return { max: max, seqs: [], data: new Map() };
  }

  // seriesAdd records one interval (seq) of per-key values. A seq already seen is
  // ignored; keys missing from an interval read as 0.
  function seriesAdd(st, seq, values) {
    if (st.seqs.length && seq <= st.seqs[st.seqs.length - 1]) return false;
    st.seqs.push(seq);
    values.forEach(function (v, k) {
      let a = st.data.get(k);
      if (!a) {
        a = [];
        st.data.set(k, a);
      }
      a.push({ seq: seq, v: v });
    });
    if (st.seqs.length > st.max) {
      const first = st.seqs[st.seqs.length - st.max];
      st.seqs = st.seqs.slice(-st.max);
      st.data.forEach(function (a, k) {
        const kept = a.filter(function (p) { return p.seq >= first; });
        if (kept.length) st.data.set(k, kept);
        else st.data.delete(k);
      });
    }
    return true;
  }

  function seriesOf(st, key) {
    const m = new Map();
    for (const p of st.data.get(key) || []) m.set(p.seq, p.v);
    return st.seqs.map(function (s) { return m.has(s) ? m.get(s) : 0; });
  }

  // --- Watts ---

  // wattsOf turns /intervals entries into per-interval power (package, idle,
  // active) at the interval's end time (ms since the epoch).
  function wattsOf(iv) {
    const dt = iv.interval_ms / 1000;
    const w = function (j) { return dt > 0 ? j / dt : 0; };
    return { seq: iv.seq, t: Date.parse(iv.time), pkg: w(iv.package_j), idle: w(iv.idle_j), active: w(iv.active_j) };
  }

  // niceMax rounds up to 1, 2 or 5 × a power of ten (chart y axis).
  function niceMax(v) {
    if (!(v > 0)) return 1;
    const p = Math.pow(10, Math.floor(Math.log10(v)));
    for (const m of [1, 2, 5, 10]) if (v <= m * p) return m * p;
    return 10 * p;
  }

  // linePath is an SVG path through values spread evenly over [0, w], scaled so
  // max sits at the top (0) and 0 at h.
  function linePath(vals, w, h, max) {
    if (!vals.length) return "";
    const step = vals.length > 1 ? w / (vals.length - 1) : 0;
    let d = "";
    for (let i = 0; i < vals.length; i++) {
      const y = h - (max > 0 ? (vals[i] / max) * h : 0);
      d += (i ? "L" : "M") + (i * step).toFixed(1) + "," + y.toFixed(1);
    }
    return d;
  }

  // bandPath fills between two value lines (lower, upper), for stacked areas.
  function bandPath(lower, upper, w, h, max) {
    if (!upper.length) return "";
    const top = linePath(upper, w, h, max);
    const step = lower.length > 1 ? w / (lower.length - 1) : 0;
    let back = "";
    for (let i = lower.length - 1; i >= 0; i--) {
      const y = h - (max > 0 ? (lower[i] / max) * h : 0);
      back += "L" + (i * step).toFixed(1) + "," + y.toFixed(1);
    }
    return top + back + "Z";
  }

  // --- URL hash ---

  const TABS = ["live", "flame", "functions", "processes", "variants", "advisor"];

  // parseHash reads "#functions;pid=123" → {tab, pid}. Unknown tabs → live.
  function parseHash(h) {
    const parts = (h || "").replace(/^#/, "").split(";");
    const out = { tab: TABS.indexOf(parts[0]) >= 0 ? parts[0] : "live", pid: 0 };
    for (const p of parts.slice(1)) {
      const m = /^pid=(\d+)$/.exec(p);
      if (m) out.pid = parseInt(m[1], 10);
    }
    return out;
  }

  function makeHash(tab, pid) {
    return "#" + tab + (pid ? ";pid=" + pid : "");
  }

  // --- Advisor ---
  // The Advisor explains On Campus features in plain words from two sources only:
  // On Campus's version catalogue (status.json: each version's kind and one-line
  // "about") and this agent's estimated joules. It explains; it never changes code.

  const KIND_RANK = { redundant: 0, baseline: 1, efficient: 2 };

  // pickFix is the version to suggest instead of slot's active one: the efficient
  // version the active one is built on ("Optimized, plus …"), else the first efficient
  // one, else the first baseline one. null when the active version is already efficient.
  function pickFix(slot) {
    const a = slot.active;
    if (!a || a.kind === "efficient") return null;
    const others = (slot.variants || []).filter(function (v) { return v.name !== a.name; });
    const eff = others.filter(function (v) { return v.kind === "efficient"; });
    const base = others.filter(function (v) { return v.kind === "baseline"; });
    for (const v of eff.concat(base)) {
      if ((a.about || "").indexOf(v.label + ",") === 0) return v;
    }
    if (eff.length) return eff[0];
    return a.kind === "redundant" && base.length ? base[0] : null;
  }

  // advisorFindings orders On Campus's features for the Advisor: energy-redundant
  // versions first, then baseline ones that have an efficient alternative; features
  // already on an efficient version come last.
  function advisorFindings(oc) {
    if (!oc || !oc.slots) return [];
    return oc.slots.map(function (s) { return { slot: s, fix: pickFix(s) }; })
      .sort(function (x, y) {
        return (KIND_RANK[x.slot.active.kind] ?? 3) - (KIND_RANK[y.slot.active.kind] ?? 3);
      });
  }

  // advise builds the explanation for one feature: fns is a /functions list (for the
  // joules), activeJ the active energy in the same window.
  function advise(slot, fns, activeJ) {
    const a = slot.active, fix = pickFix(slot);
    const e = variantJ(fns || [], a);
    const out = {
      key: slot.name + ":" + a.name,
      title: slot.label + " · " + a.label,
      kind: a.kind,
      func: a.func,
      helpers: a.helpers || [],
      summary: "",
      sections: [],
      fix: null,
    };
    const what = a.about || "";
    if (a.kind === "redundant") {
      out.summary = slot.label + " is running an Energy-redundant version: it gives the right answer, then keeps the CPU busy with work nobody uses.";
      out.sections.push({ h: "What it does", p: what });
      out.sections.push({ h: "Why it costs energy", p: (out.helpers.length
        ? "The extra work runs in the background (" + out.helpers.map(shortName).join(", ") + "), after the reply is sent, so the request looks fast. "
        : "The extra work runs on the request's own path. ") +
        "RAPL counts every busy cycle, so the package draws more power for the same result, and EcoBPF charges those joules to this version." });
    } else if (a.kind === "baseline") {
      out.summary = slot.label + " is running its Baseline version." + (fix ? " A cheaper version of the same feature is built in." : "");
      out.sections.push({ h: "What it does", p: what });
      out.sections.push({ h: "Why it costs energy", p: "It does more work per request than it has to, and every extra cycle is energy RAPL counts." });
    } else {
      out.summary = slot.label + " is already on an Efficient version. Nothing to change here.";
      out.sections.push({ h: "What it does", p: what });
    }
    if (e.seen) {
      const pct = activeJ > 0 ? " (" + fmtPct(100 * e.j / activeJ) + " of the active energy)" : "";
      out.sections.push({ h: "Energy in the last 10 s", p: fmtJ(e.j) + pct + ", estimated: the function and its background helpers, inclusive." });
    }
    if (fix) {
      out.fix = {
        label: fix.label, kind: fix.kind,
        p: "Switch " + slot.label + " to " + fix.label + " (" + kindLabel(fix.kind) + "): " + fix.about,
        how: "In On Campus: Staff Room → " + slot.label + " → " + fix.label + ". Then race " + a.label + " against " + fix.label + " to confirm the saving in joules per request.",
      };
    }
    return out;
  }

  const L = {
    fmtJ, fmtW, fmtPct, fmtWeight, fmtSpan, fmtMs, OC_RETRY_MS, ocRetryAt, ocDue, shortName, rowLabels, fnKey, friendlyName, movers, recentSwaps, variantJ, kindLabel, sortRows, frameKind, buildFlameTree, findPath, flameLayout,
    searchFlame, matches, frameColor, callersCallees, heaviestStack, newSeries, seriesAdd, seriesOf,
    wattsOf, niceMax, linePath, bandPath, TABS, parseHash, makeHash, pickFix, advisorFindings, advise,
  };
  if (typeof module !== "undefined" && module.exports) module.exports = L;
  else root.EcoLogic = L;
})(this);
