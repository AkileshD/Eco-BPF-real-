// Tests for static/logic.js. Run: node logic_test.js (go test ./web runs it when
// node is installed). Exits non-zero on the first failure.
"use strict";
const assert = require("node:assert/strict");
const L = require("./static/logic.js");

let n = 0;
function test(name, fn) {
  try {
    fn();
    n++;
  } catch (e) {
    console.error("FAIL " + name + ": " + e.message);
    process.exit(1);
  }
}
const near = (a, b, eps) => assert.ok(Math.abs(a - b) <= (eps || 1e-9), a + " ≉ " + b);

test("format", () => {
  assert.equal(L.fmtJ(0), "0 J");
  assert.equal(L.fmtJ(NaN), "0 J");
  assert.equal(L.fmtJ(1234), "1.23 kJ");
  assert.equal(L.fmtJ(12.34), "12.3 J");
  assert.equal(L.fmtJ(1.234), "1.23 J");
  assert.equal(L.fmtJ(0.0123), "12.3 mJ");
  assert.equal(L.fmtJ(0.0000123), "12 µJ");
  assert.equal(L.fmtW(15), "15.0 W");
  assert.equal(L.fmtW(Infinity), "– W");
  assert.equal(L.fmtPct(46.666), "46.7%");
  assert.equal(L.fmtPct(NaN), "–");
  assert.equal(L.fmtMs(0.012), "12 µs");
  assert.equal(L.fmtMs(0.0001), "1 µs");
  assert.equal(L.fmtMs(2.578), "2.58 ms");
  assert.equal(L.fmtMs(71.73), "71.7 ms");
  assert.equal(L.fmtMs(0), "–");
  assert.equal(L.fmtMs(NaN), "–");
  assert.equal(L.fmtSpan(23400), "23 s");
  assert.equal(L.fmtSpan(119000), "2 min");
  assert.equal(L.fmtSpan(-5), "0 s");
  assert.equal(L.fmtWeight(1234567890, "cycles"), "1.23 G cycles");
  assert.equal(L.fmtWeight(999, "cycles"), "999 cycles");
  assert.equal(L.fmtWeight(2500000, "cpu-clock"), "2.5 ms CPU");
  assert.equal(L.fmtWeight(3e9, "cpu-clock"), "3.00 s CPU");
  assert.equal(L.fmtWeight(NaN, "cycles"), "–");
});

test("On Campus backoff", () => {
  assert.equal(L.ocRetryAt(1000, true), 0);
  assert.equal(L.ocRetryAt(1000, false), 1000 + L.OC_RETRY_MS);
  assert.ok(L.ocDue(5, 0));
  const at = L.ocRetryAt(0, false);
  assert.ok(!L.ocDue(at - 1, at), "polled again before the backoff");
  assert.ok(L.ocDue(at, at));
  assert.equal(L.OC_RETRY_MS, 10000);
});

test("rowLabels", () => {
  const rows = [
    { function: "a/runtime.mallocgc", comm: "web", pid: 1 },
    { function: "b/runtime.mallocgc", comm: "db", pid: 2 },
    { function: "main.hot", comm: "web", pid: 1 },
  ];
  assert.deepEqual(L.rowLabels(rows), ["runtime.mallocgc · web (1)", "runtime.mallocgc · db (2)", "main.hot"]);
  assert.deepEqual(L.rowLabels([]), []);
});

test("shortName", () => {
  assert.equal(L.shortName("github.com/AkileshD/Eco-BPF-real-/demo/app/search.rankNaive"), "search.rankNaive");
  assert.equal(L.shortName("main.hot"), "main.hot");
  assert.equal(L.shortName("net/http.(*conn).serve"), "http.(*conn).serve");
  assert.equal(L.shortName("pkg/a.F[go.shape.*example.com/x.T]"), "a.F[go.shape.*example.com/x.T]");
  assert.equal(L.shortName("[kernel]"), "[kernel]");
});

test("sortRows", () => {
  const rows = [
    { pid: 1, function: "b", module: "m", self_j: 1 },
    { pid: 1, function: "a", module: "m", self_j: 2 },
    { pid: 2, function: "c", module: "m", self_j: 1 },
  ];
  assert.deepEqual(L.sortRows(rows, "self_j", true).map((r) => r.function), ["a", "b", "c"]);
  assert.deepEqual(L.sortRows(rows, "self_j", false).map((r) => r.function), ["b", "c", "a"]);
  assert.deepEqual(L.sortRows(rows, "function", false).map((r) => r.function), ["a", "b", "c"]);
  assert.equal(rows[0].function, "b", "input not changed");
});

const stacks = [
  { pid: 7, comm: "busy", frames: ["main.main", "main.round", "main.hot"], energy_j: 7 },
  { pid: 7, comm: "busy", frames: ["main.main", "main.round", "main.warm"], energy_j: 3 },
  { pid: 7, comm: "busy", frames: ["main.main", "main.round", "[kernel]"], energy_j: 1 },
  { pid: 9, comm: "web", frames: ["f", "g", "f", "g"], energy_j: 2 },
  { pid: 9, comm: "web", frames: ["[unknown] 0x1"], energy_j: 0 },
];

test("flame tree", () => {
  const t = L.buildFlameTree(stacks);
  near(t.value, 13);
  const busy = t.children.get("busy (7)");
  assert.equal(busy.kind, "process");
  near(busy.value, 11);
  const round = busy.children.get("main.main").children.get("main.round");
  near(round.value, 11);
  near(round.self, 0);
  near(round.children.get("main.hot").self, 7);
  assert.equal(round.children.get("[kernel]").kind, "kernel");
  assert.ok(!t.children.get("web (9)").children.has("[unknown] 0x1"), "zero-energy stacks are skipped");
  // Σ self over the tree = Σ stack energy (the flame graph's invariant).
  let self = 0;
  (function walk(n) { self += n.self; n.children.forEach(walk); })(t);
  near(self, 13);
});

test("flame layout", () => {
  const t = L.buildFlameTree(stacks);
  const lay = L.flameLayout(t, [], 130, 0);
  const by = new Map(lay.rects.map((r) => [r.key, r]));
  const root = by.get("all");
  assert.equal(root.w, 130);
  const busy = by.get("all;busy (7)"), web = by.get("all;web (9)");
  near(busy.w, 110);
  near(web.x, 110); // children in name order: "busy (7)" before "web (9)"
  const hot = by.get("all;busy (7);main.main;main.round;main.hot");
  const kern = by.get("all;busy (7);main.main;main.round;[kernel]");
  near(kern.x, 0); // "[kernel]" sorts before "main.hot"
  near(hot.x, 10);
  near(hot.w, 70);
  assert.equal(hot.depth, 4);
  assert.deepEqual(hot.path, ["busy (7)", "main.main", "main.round", "main.hot"]);
  // A child never spills past its parent.
  for (const r of lay.rects) {
    const parent = by.get(r.key.split(";").slice(0, -1).join(";"));
    if (parent) assert.ok(r.x >= parent.x - 1e-9 && r.x + r.w <= parent.x + parent.w + 1e-9, r.key);
  }
  // minPx drops narrow frames.
  assert.ok(!L.flameLayout(t, [], 130, 15).rects.some((r) => r.name === "[kernel]"));
});

test("flame zoom", () => {
  const t = L.buildFlameTree(stacks);
  const lay = L.flameLayout(t, ["busy (7)", "main.main", "main.round"], 100, 0);
  assert.deepEqual(lay.focus, ["busy (7)", "main.main", "main.round"]);
  near(lay.total, 11);
  const anc = lay.rects.filter((r) => r.ancestor);
  assert.deepEqual(anc.map((r) => r.name), ["all", "busy (7)", "main.main"]);
  assert.ok(anc.every((r) => r.w === 100 && r.x === 0));
  const round = lay.rects.find((r) => r.name === "main.round");
  near(round.w, 100);
  near(lay.rects.find((r) => r.name === "main.hot").w, 100 * 7 / 11);
  assert.ok(!lay.rects.some((r) => r.name === "web (9)"), "siblings of the focus are hidden");
  // A zoom target that left the window falls back to the deepest node still there.
  assert.deepEqual(L.flameLayout(t, ["busy (7)", "gone", "x"], 100, 0).focus, ["busy (7)"]);
});

test("flame search and colour", () => {
  const m = L.searchFlame(stacks, "MAIN.R");
  near(m.j, 11);
  near(m.pct, 100 * 11 / 13);
  assert.equal(L.searchFlame(stacks, "").j, 0);
  assert.ok(L.matches("main.hot", "HOT"));
  assert.ok(!L.matches("main.hot", ""));
  assert.equal(L.frameColor("main.hot", "user"), L.frameColor("main.hot", "user"));
  assert.match(L.frameColor("x", "user"), /^hsl\((2[6-9]|3\d|4[0-7]), 80%, (4[89]|5\d|6[01])%\)$/);
  assert.notEqual(L.frameColor("[kernel]", "kernel"), L.frameColor("[unknown]", "unknown"));
  assert.equal(L.frameKind("[unknown] libc.so+0x1"), "unknown");
});

test("callers and callees", () => {
  const r = L.callersCallees(stacks, 7, "main.round");
  near(r.total, 11);
  near(r.self, 0);
  assert.deepEqual(r.callers.map((c) => c.name), ["main.main"]);
  assert.deepEqual(r.callees.map((c) => [c.name, c.j]), [["main.hot", 7], ["main.warm", 3], ["[kernel]", 1]]);
  // Recursion: f calls g twice on one stack, counted once.
  const f = L.callersCallees(stacks, 9, "g");
  near(f.total, 2);
  near(f.self, 2);
  assert.deepEqual(f.callers.map((c) => [c.name, c.j]), [["f", 2]]);
  assert.deepEqual(f.callees.map((c) => [c.name, c.j]), [["f", 2]]);
  assert.equal(L.callersCallees(stacks, 8, "main.round").total, 0, "other pid");
  assert.equal(L.heaviestStack(stacks, 7, "main.warm").energy_j, 3);
  assert.equal(L.heaviestStack(stacks, 7, "main.round").energy_j, 7, "not a leaf: heaviest containing it");
  assert.equal(L.heaviestStack(stacks, 9, "nope"), null);
});

test("series", () => {
  const s = L.newSeries(3);
  assert.ok(L.seriesAdd(s, 1, new Map([["a", 1]])));
  assert.ok(!L.seriesAdd(s, 1, new Map([["a", 9]])), "same seq ignored");
  L.seriesAdd(s, 2, new Map([["b", 2]]));
  L.seriesAdd(s, 4, new Map([["a", 4], ["b", 4]]));
  assert.deepEqual(L.seriesOf(s, "a"), [1, 0, 4]);
  L.seriesAdd(s, 5, new Map([["b", 5]]));
  assert.deepEqual(s.seqs, [2, 4, 5]);
  assert.deepEqual(L.seriesOf(s, "a"), [0, 4, 0]);
  assert.deepEqual(L.seriesOf(s, "b"), [2, 4, 5]);
  L.seriesAdd(s, 6, new Map());
  L.seriesAdd(s, 7, new Map());
  L.seriesAdd(s, 8, new Map());
  assert.ok(!s.data.has("a") && !s.data.has("b"), "old keys dropped");
  assert.deepEqual(L.seriesOf(s, "zzz"), [0, 0, 0]);
});

test("watts and chart paths", () => {
  const w = L.wattsOf({ seq: 3, time: "2026-12-04T10:00:01Z", interval_ms: 500, package_j: 10, idle_j: 2, active_j: 8 });
  assert.deepEqual(w, { seq: 3, t: Date.parse("2026-12-04T10:00:01Z"), pkg: 20, idle: 4, active: 16 });
  assert.equal(L.wattsOf({ interval_ms: 0, package_j: 1, idle_j: 1, active_j: 0, time: "" }).pkg, 0);
  assert.equal(L.niceMax(0), 1);
  assert.equal(L.niceMax(13), 20);
  assert.equal(L.niceMax(20), 20);
  assert.equal(L.niceMax(0.7), 1);
  assert.equal(L.niceMax(51), 100);
  assert.equal(L.linePath([], 100, 10, 1), "");
  assert.equal(L.linePath([0, 5, 10], 100, 10, 10), "M0.0,10.0L50.0,5.0L100.0,0.0");
  assert.equal(L.linePath([3], 100, 10, 0), "M0.0,10.0");
  assert.equal(L.bandPath([0, 0], [10, 10], 10, 10, 10), "M0.0,0.0L10.0,0.0L10.0,10.0L0.0,10.0Z");
  assert.equal(L.bandPath([], [], 10, 10, 10), "");
});

test("friendly names", () => {
  const oc = { pid: 7, slots: [{ name: "search", label: "Search ranking", variants: [
    { name: "naive", label: "Naive", func: "x/search.rankNaive", helpers: [] },
    { name: "prefetch", label: "Energy-redundant (prefetch)", func: "x/search.rankPrefetch", helpers: ["x/search.prefetchWorker"] }] }] };
  assert.deepEqual(L.friendlyName({ pid: 7, comm: "oncampus", function: "x/search.rankNaive" }, oc),
    { label: "Search ranking: Naive", sub: "search.rankNaive", app: true });
  assert.equal(L.friendlyName({ pid: 7, comm: "oncampus", function: "x/search.prefetchWorker" }, oc).label,
    "Search ranking: Energy-redundant (prefetch) (background)");
  // Same symbol in another process is not On Campus.
  assert.equal(L.friendlyName({ pid: 8, comm: "other", function: "x/search.rankNaive" }, oc).label, "search.rankNaive · other");
  assert.equal(L.friendlyName({ pid: 9, comm: "busyloop", function: "main.hot" }, null).label, "hot · busyloop");
  assert.equal(L.friendlyName({ pid: 9, comm: "busyloop", function: "[kernel]" }, oc).label, "Kernel work for busyloop");
});

test("movers", () => {
  const st = L.newSeries(100);
  for (let i = 1; i <= 4; i++) L.seriesAdd(st, i, new Map([["a", 1], ["b", 1], ["a|total", 9]]));
  assert.deepEqual(L.movers(st, 4, 3, 0.05), []); // not enough history
  for (let i = 5; i <= 8; i++) L.seriesAdd(st, i, new Map([["a", 3], ["b", 1]]));
  const m = L.movers(st, 4, 3, 0.05);
  assert.equal(m.length, 1);
  assert.deepEqual(m[0], { key: "a", before: 4, after: 12, delta: 8 });
  // A steady machine shows no movers.
  const s2 = L.newSeries(100);
  for (let i = 1; i <= 8; i++) L.seriesAdd(s2, i, new Map([["a", 1]]));
  assert.deepEqual(L.movers(s2, 4, 3, 0.05), []);
});

test("variant joules", () => {
  const fns = [{ function: "s.rankPrefetch", total_j: 2 }, { function: "s.prefetchWorker", total_j: 3 }, { function: "other", total_j: 9 }];
  assert.deepEqual(L.variantJ(fns, { func: "s.rankPrefetch", helpers: ["s.prefetchWorker"] }), { j: 5, seen: true });
  assert.deepEqual(L.variantJ(fns, { func: "s.rankNaive" }), { j: 0, seen: false });
  assert.equal(L.kindLabel("redundant"), "Energy-redundant");
  assert.equal(L.kindLabel(undefined), "–");
});

test("advisor", () => {
  const v = (name, label, kind, about, func, helpers) => ({ name, label, kind, about, func, helpers });
  const naive = v("naive", "Naive", "baseline", "Reads every notice again.", "s.rankNaive");
  const opt = v("optimized", "Optimized", "efficient", "Uses an index.", "s.rankOptimized");
  const cached = v("cached", "Cached", "efficient", "Optimized, plus it remembers answers.", "s.rankCached");
  const pre = v("prefetch", "Prefetch", "redundant", "Optimized, plus 8 guessed searches, thrown away.", "s.rankPrefetch", ["s.prefetchWorker"]);
  const all = v("allcores", "All cores", "redundant", "Naive's work spread over every core.", "s.rankAll");
  const slot = (active) => ({ name: "search", label: "Search ranking", active, variants: [naive, opt, cached, pre, all] });
  // the version a redundant one is built on wins; else the first efficient one
  assert.equal(L.pickFix(slot(pre)).name, "optimized");
  assert.equal(L.pickFix(slot(all)).name, "optimized");
  assert.equal(L.pickFix(slot(naive)).name, "optimized");
  assert.equal(L.pickFix(slot(opt)), null);
  const ad = L.advise(slot(pre), [{ function: "s.rankPrefetch", total_j: 3 }, { function: "s.prefetchWorker", total_j: 1 }], 8);
  assert.equal(ad.key, "search:prefetch");
  assert.equal(ad.kind, "redundant");
  assert.match(ad.sections[1].p, /prefetchWorker/);
  assert.match(ad.sections[2].p, /^4\.00 J \(50\.0% of the active energy\)/);
  assert.match(ad.fix.p, /^Switch Search ranking to Optimized \(Efficient\)/);
  // no samples: no energy section, never a made-up number
  assert.equal(L.advise(slot(pre), [], 0).sections.length, 2);
  assert.equal(L.advise(slot(opt), [], 0).fix, null);
  const oc = { slots: [{ name: "a", label: "A", active: opt, variants: [opt] }, slot(pre), { name: "b", label: "B", active: naive, variants: [naive, opt] }] };
  assert.deepEqual(L.advisorFindings(oc).map((x) => x.slot.label), ["Search ranking", "B", "A"]);
  assert.deepEqual(L.advisorFindings(null), []);
});

test("recent swaps", () => {
  const oc = { slots: [{ name: "search", label: "Search ranking" }], swaps: [
    { time: "2026-12-05T10:00:00Z", slot: "search", from: "Naive", to: "Optimized", by: "staff-room" },
    { time: "2026-12-05T10:01:50Z", slot: "report", from: "A", to: "B", by: "compare" }] };
  const now = Date.parse("2026-12-05T10:02:00Z");
  assert.deepEqual(L.recentSwaps(oc, now, 60000), [{ time: "2026-12-05T10:01:50Z", feature: "report", from: "A", to: "B", by: "compare" }]);
  assert.equal(L.recentSwaps(oc, now, 600000)[1].feature, "Search ranking");
  assert.deepEqual(L.recentSwaps(null, now, 1), []);
});

test("hash", () => {
  assert.deepEqual(L.parseHash("#functions;pid=123"), { tab: "functions", pid: 123 });
  assert.deepEqual(L.parseHash(""), { tab: "live", pid: 0 });
  assert.deepEqual(L.parseHash("#nope;pid=x"), { tab: "live", pid: 0 });
  assert.equal(L.makeHash("flame", 0), "#flame");
  assert.equal(L.makeHash("flame", 5), "#flame;pid=5");
  assert.deepEqual(L.parseHash(L.makeHash("variants", 42)), { tab: "variants", pid: 42 });
  assert.deepEqual(L.TABS, ["live", "flame", "functions", "processes", "variants", "advisor"]);
});

console.log("logic.js: " + n + " tests passed");
