// Staff Room logic: pure helpers with no DOM, shared by app.js (as window.SR) and by
// staffroom_logic_test.js (node, through module.exports).
(function (root) {
  "use strict";

  // Kinds of version (variant.Kind*), as the page names and colours them.
  const KINDS = {
    efficient: { label: "Efficient", short: "E", cls: "k-eff", hint: "Less work for the same answer." },
    baseline: { label: "Baseline", short: "B", cls: "k-base", hint: "The plain, first-draft way." },
    redundant: { label: "Energy-redundant", short: "R", cls: "k-red", hint: "Same answer, often as fast, plus work nobody needs." },
  };
  function kind(k) { return KINDS[k] || KINDS.baseline; }

  // What one request of each feature is, for "per …" labels.
  const NOUNS = { notices: "page view", login: "login", search: "search", attendance: "check-in", report: "report" };
  function noun(endpoint) { return NOUNS[endpoint] || "request"; }
  function nouns(endpoint) { const n = noun(endpoint); return n.endsWith("h") ? n + "es" : n + "s"; }

  // rates turns two state polls into per-second numbers: for each endpoint the
  // requests a second and the mean ms in the hot function per request since the last
  // poll, and the cores the process kept busy. prev may be null (first poll).
  function rates(prev, cur) {
    const out = { endpoints: {}, cores: null };
    if (!prev || !cur || cur.t <= prev.t) return out;
    const dt = (cur.t - prev.t) / 1000;
    for (const e in cur.hot) {
      const a = prev.hot[e], b = cur.hot[e];
      if (!a || b.requests < a.requests) continue; // a restart reset the counter
      const n = b.requests - a.requests;
      out.endpoints[e] = { reqPerSec: n / dt, msPerReq: n > 0 ? (b.busy_ms - a.busy_ms) / n : null };
    }
    if (prev.cpu_s >= 0 && cur.cpu_s >= prev.cpu_s) out.cores = (cur.cpu_s - prev.cpu_s) / dt;
    return out;
  }

  // push appends v to a history, keeping the last max values.
  function push(hist, v, max) {
    const h = hist ? hist.slice(Math.max(0, hist.length - max + 1)) : [];
    h.push(v);
    return h;
  }

  // sparkPath is an SVG path through the values, scaled to w×h (nulls are skipped).
  function sparkPath(values, w, h) {
    const pts = [];
    let top = 0;
    for (const v of values) if (v != null && v > top) top = v;
    if (top <= 0) top = 1;
    const step = values.length > 1 ? w / (values.length - 1) : 0;
    values.forEach(function (v, i) {
      if (v == null) return;
      const x = (i * step).toFixed(1), y = (h - (v / top) * (h - 2) - 1).toFixed(1);
      pts.push((pts.length ? "L" : "M") + x + " " + y);
    });
    return pts.join(" ");
  }

  function round(x, digits) {
    if (x >= 100) return x.toFixed(0);
    if (x >= 10) return x.toFixed(Math.min(1, digits));
    return x.toFixed(digits);
  }

  function fmtW(w) {
    if (w == null) return "—";
    if (w === 0) return "0 W";
    if (w >= 1) return round(w, 2) + " W";
    if (w >= 1e-3) return round(w * 1e3, 1) + " mW";
    return round(w * 1e6, 1) + " µW";
  }

  function fmtJ(j) {
    if (j == null || !(j > 0)) return "—";
    if (j >= 1) return round(j, 2) + " J";
    if (j >= 1e-3) return round(j * 1e3, 2) + " mJ";
    return round(j * 1e6, 2) + " µJ";
  }

  function fmtMs(ms) {
    if (ms == null) return "—";
    if (ms >= 1000) return round(ms / 1000, 2) + " s";
    if (ms >= 1) return round(ms, 1) + " ms";
    return round(ms * 1000, 0) + " µs";
  }

  function fmtRate(r) {
    if (r == null) return "—";
    return (r >= 10 ? r.toFixed(0) : r.toFixed(1)) + "/s";
  }

  function cap(t) { return t ? t.charAt(0).toUpperCase() + t.slice(1) : t; }

  function fmtInt(n) { return Math.round(n).toLocaleString("en-US"); }

  // chipLabel is a version's label for its button: "Energy-redundant (all cores)"
  // becomes "All cores" (the button's colour already says energy-redundant).
  function chipLabel(label) {
    const m = /^Energy-redundant \((.+)\)$/.exec(label || "");
    return m ? m[1].charAt(0).toUpperCase() + m[1].slice(1) : label;
  }

  // shortFunc drops the import path: "…/demo/app/search.rankNaive" → "search.rankNaive".
  function shortFunc(f) { return (f || "").slice((f || "").lastIndexOf("/") + 1); }

  // raceProgress is how far a running race is, 0–1, given its settle and run seconds.
  function raceProgress(c, settle, run) {
    if (!c || !c.running || !c.phase) return { a: 0, b: 0 };
    const total = settle + run;
    let p = 1;
    if (c.stage === "settling") p = total > 0 ? (settle - c.left_s) / total : 0;
    else if (c.stage === "measuring") p = total > 0 ? (total - c.left_s) / total : 1;
    p = Math.min(1, Math.max(0, p));
    return c.phase === 1 ? { a: p, b: 0 } : { a: 1, b: p };
  }

  // seen is the live energy when EcoBPF saw On Campus at all in its window, else
  // null: no samples is "no estimate", not "0 W" (the Mac's mock energy never
  // samples On Campus).
  function seen(le) { return le && le.app_w > 0 ? le : null; }

  // parsePair reads the race pair "slot:a:b".
  function parsePair(p) {
    const parts = (p || "").split(":");
    return parts.length === 3 ? { slot: parts[0], a: parts[1], b: parts[2] } : null;
  }

  // verdict is a finished race in one plain sentence, or null when it has no winner.
  function verdict(last, endpoint) {
    if (!last || !last.winner || last.phases.length !== 2) return null;
    const ph = last.phases;
    const win = ph[0].variant.label === last.winner ? ph[0] : ph[1];
    const lose = win === ph[0] ? ph[1] : ph[0];
    let s = win.variant.label + " used " + Math.round(last.saving_pct) + "% less energy per " + noun(endpoint) +
      " than " + lose.variant.label;
    if (win.ms_per_request > 0 && lose.ms_per_request > 0) {
      const faster = win.ms_per_request < lose.ms_per_request;
      s += faster ? ", and answered faster (" : ", but answered slower (";
      s += fmtMs(win.ms_per_request) + " vs " + fmtMs(lose.ms_per_request) + ")";
    }
    return s + ".";
  }

  // stageText is a running race's progress in plain words.
  function stageText(c) {
    if (!c || !c.running) return "";
    if (!c.phase) return "Starting…";
    const left = c.left_s > 0 ? " · " + Math.ceil(c.left_s) + " s left" : "";
    const what = { settling: "warming up", measuring: "measuring", "waiting for EcoBPF": "waiting for EcoBPF's numbers" }[c.stage] || c.stage;
    return "Round " + c.phase + " of 2: " + c.variant + " " + what + left;
  }

  // changes lists the indexes where a history of names differs from the point before
  // it (where the active version was switched); nulls never count as a change.
  function changes(names) {
    const out = [];
    let last = null;
    (names || []).forEach(function (n, i) {
      if (n == null) return;
      if (last != null && n !== last) out.push(i);
      last = n;
    });
    return out;
  }

  // scenarioTitle is a scenario's description for its menu tooltip.
  function scenarioTitle(sc) {
    if (!sc) return "";
    return sc.about + " (" + sc.users + " users, mostly " + nouns(sc.busiest) + (sc.rate ? "" : ", no rate limit") + ")";
  }

  // mixShare is each action's share of the traffic mix, in percent (0 when empty).
  function mixShare(mix) {
    let total = 0;
    for (const k in mix) total += mix[k];
    const out = {};
    for (const k in mix) out[k] = total > 0 ? (100 * mix[k]) / total : 0;
    return out;
  }

  const SR = { cap, kind, noun, nouns, seen, chipLabel, shortFunc, raceProgress, rates, push, sparkPath, fmtW, fmtJ, fmtMs, fmtRate, fmtInt, parsePair, verdict, stageText, mixShare, scenarioTitle, changes, KINDS };
  if (typeof module !== "undefined" && module.exports) module.exports = SR;
  else root.SR = SR;
})(this);
