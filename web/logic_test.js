// Tests for the parts of the dashboard that work without a page: logic.js, words.js, flow.js,
// compare.js, view.js and draw.js. Run: node logic_test.js (go test ./web runs it when node is
// installed). Exits non-zero on the first failure. pages_test.js draws the pages themselves.
"use strict";
const assert = require("node:assert/strict");
process.env.TZ = "Asia/Kolkata";
const L = require("./static/logic.js"), W = require("./static/words.js"), F = require("./static/flow.js"), C = require("./static/compare.js");
require("./static/view.js"); // sets globalThis.EcoView
const D = require("./static/draw.js");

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
const PKG = "github.com/AkileshD/Eco-BPF-real-/demo/app/";

// --- logic.js ---

test("format", () => {
  assert.deepEqual([0, NaN, 1234, 12.34, 1.234, 0.0123, 0.0000123].map(L.fmtJ), ["0 J", "0 J", "1.23 kJ", "12.3 J", "1.23 J", "12.3 mJ", "12 µJ"]);
  assert.deepEqual([0.012, 0.0001, 2.578, 71.73, 0, NaN].map(L.fmtMs), ["12 µs", "1 µs", "2.58 ms", "71.7 ms", "–", "–"]);
  assert.equal(L.fmtWeight(1234567890, "cycles"), "1.2 billion cycles");
  assert.equal(L.fmtWeight(512, "cycles"), "512 cycles");
  assert.equal(L.fmtWeight(2.5e9, "cpu-clock"), "2.50 s of processor time");
  assert.equal(L.fmtWeight(3e6, "cpu-clock"), "3.0 ms of processor time");
  assert.equal(L.shortName(PKG + "search.rankNaive"), "search.rankNaive");
  assert.equal(L.shortName("net/http.(*conn).serve"), "http.(*conn).serve");
  assert.equal(L.shortName("slices.SortFunc[go.shape.[]a/b.T]"), "slices.SortFunc[go.shape.[]a/b.T]");
  assert.equal(L.shortName("[unknown] a+0x1"), "[unknown] a+0x1");
});

test("sortRows", () => {
  const rows = [{ k: "b", w: 1 }, { k: "a", w: 1 }, { k: "c", w: 3 }], key = (r) => r.k;
  assert.deepEqual(L.sortRows(rows, "w", true, key).map(key), ["c", "a", "b"]);
  assert.deepEqual(L.sortRows(rows, "w", false, key).map(key), ["a", "b", "c"]);
  assert.deepEqual(L.sortRows(rows, "k", false, key).map(key), ["a", "b", "c"]);
  assert.equal(rows[0].k, "b", "the list itself stays as it is");
});

test("addresses", () => {
  const h = L.makeHash("function", { fn: PKG + "search.(*Index).rank;x", comm: "on campus", service: null, pid: "", at: [1766700720000, 1766700780500] });
  assert.equal(h, "#function;fn=github.com/AkileshD/Eco-BPF-real-/demo/app/search.(*Index).rank%3Bx;comm=on%20campus;at=1766700720-1766700780");
  assert.deepEqual(L.parseHash(h), { page: "function", fn: PKG + "search.(*Index).rank;x", comm: "on campus", at: [1766700720000, 1766700780000] });
  assert.deepEqual(L.parseHash(""), { page: "now" });
  assert.deepEqual(L.parseHash("#nonsense;pid=12"), { page: "now", pid: 12 });
  assert.deepEqual(L.parseHash("#now;pid=x;at=9-3;b=5-6;q=%E0%A4%A;alone"), { page: "now", b: [5000, 6000] }, "what makes no sense is left out");
  // Addresses from before S47, such as a bookmark.
  assert.deepEqual(L.parseHash("#live;comm=a"), { page: "now", comm: "a" });
  assert.deepEqual(["#flame", "#processes", "#functions"].map((x) => L.parseHash(x).page), ["stacks", "programs", "functions"]);
  assert.deepEqual(L.parseHash("#advisor"), { page: "compare", kind: "versions" });
});

const STACKS = [
  { pid: 1, comm: "app", energy_j: 4, frames: ["main", "a", "hot"] },
  { pid: 1, comm: "app", energy_j: 2, frames: ["main", "a"] },
  { pid: 1, comm: "app", energy_j: 1, frames: ["main", "b", "hot", "hot"] },
  { pid: 2, comm: "db", energy_j: 3, frames: ["loop", "[kernel]"] },
];

test("stacks", () => {
  const t = L.buildFlameTree(STACKS);
  assert.equal(t.value, 10);
  const all = (x) => x.self + Array.from(x.children.values()).reduce((s, c) => s + all(c), 0);
  assert.equal(all(t), 10, "what every box burned itself is the total");
  assert.equal(L.findPath(t, ["app (1)", "main", "a"]).node.value, 6);
  assert.deepEqual(L.findPath(t, ["app (1)", "gone", "a"]).path, ["app (1)"]);
  assert.deepEqual(L.searchFlame(STACKS, "HOT"), { j: 5, share: 0.5, functions: 1 });
  assert.equal(L.searchFlame([], "x").share, 0);
  assert.deepEqual(L.callersOf(STACKS, "hot"), [{ name: "a", j: 4 }, { name: "b", j: 1 }], "a recursion is no caller");
  assert.deepEqual(["[kernel]", "[unknown] x", "main"].map(L.frameKind), ["kernel", "unknown", "user"]);
});

test("trouble", () => {
  assert.equal(L.trouble({}, { tries: 1 }), "No answer from the agent");
  assert.equal(L.trouble(null, null), "");
  assert.equal(L.trouble({ sampler: { cpu_samples: 800, dropped: 2 } }), "", "a few lost samples don't change a share");
  assert.equal(L.trouble({ sampler: { cpu_samples: 800, dropped: 200 } }), "Samples were lost");
  assert.match(L.trouble({ broken: true }), /add up/);
  assert.match(L.trouble({ stalled: true }), /No new reading/);
  assert.match(L.trouble({ last_error: "x" }), /failed/);
});

// --- On Campus's status ---

const naive = { name: "naive", label: "Naive", kind: "redundant", about: "Reads all again.", func: PKG + "search.rankNaive", helpers: [PKG + "search.Tokenize"] };
const optimized = { name: "optimized", label: "Optimized", kind: "efficient", about: "Uses an index.", func: PKG + "search.rankOptimized" };
const campus = (active) => ({ app: "On Campus", comm: "oncampus", slots: [{ name: "search", label: "Search ranking", active: active, variants: [naive, optimized] }],
  swaps: [{ time: "2026-12-26T10:00:00Z", slot: "search", from: "Optimized", to: "Naive", func: naive.func }],
  compare: { last: { slot: "search", slot_label: "Search ranking", finished: "2026-12-26T10:00:00Z", winner: "Optimized", saving_pct: 91.9,
    phases: [{ variant: naive, requests: 800, ms_per_request: 14, have_energy: true, j_per_request: 0.035 }, { variant: optimized, requests: 800, ms_per_request: 1.2, have_energy: true, j_per_request: 0.0028 }] } } });

test("versions", () => {
  const oc = campus(naive);
  assert.equal(L.swaps(oc)[0].feature, "Search ranking");
  assert.deepEqual(L.swaps(null), []);
  assert.equal(L.versionOf(oc, naive.helpers[0]).version, naive);
  assert.equal(L.versionOf(oc, "main.main"), null);
  assert.deepEqual(L.raceOf(oc, naive.func), { to: "Optimized", pct: 92, slot: "search" });
  assert.equal(L.raceOf(oc, optimized.func), null, "the winner has nothing to gain");
  assert.equal(L.raceOf(null, naive.func), null);
  assert.equal(L.betterOf(oc.slots[0]), optimized);
  assert.equal(L.betterOf(campus(optimized).slots[0]), null);
  const plus = { name: "index-plus", label: "Index plus", kind: "redundant", about: "Batched, plus a second pass." }, batched = { name: "batched", label: "Batched", kind: "efficient" };
  assert.equal(L.betterOf({ active: plus, variants: [optimized, batched, plus] }), batched, "the version that it is built on");
  assert.match(L.advise(oc.slots[0]).why, /in the background after the answer was sent \(search\.Tokenize\)/);
  assert.equal(L.advise(oc.slots[0]).verdict, "Switch to Optimized");
  assert.equal(L.advise(campus(optimized).slots[0]).verdict, "Nothing to do");
  assert.ok(!L.ocDue(1000, L.ocRetryAt(0, false)) && L.ocDue(L.OC_RETRY_MS, L.ocRetryAt(0, false)) && L.ocDue(0, L.ocRetryAt(0, true)));
});

// --- words.js ---

test("numbers and times", () => {
  assert.deepEqual([0, 0.001, 0.2, 0.996, 5.66, 15.64, NaN].map(W.watts), ["0.00", "0.01", "0.20", "1.0", "5.7", "15.6", "–"]);
  assert.deepEqual([0, 0.004, 0.35, 1, NaN].map(W.percent), ["0%", "under 1%", "35%", "100%", "–"]);
  assert.deepEqual([0.36, 0.5, 0.25, 0.61, 0.99].map(W.parts), ["a third", "half", "a quarter", "61%", "all"]);
  assert.deepEqual([0, 1, 2, 12].map(W.number), ["No", "One", "Two", "12"]);
  assert.equal(W.count(1, "program"), "1 program");
  assert.equal(W.count(3, "process", "processes"), "3 processes");
  assert.deepEqual([1000, 60000, 89000, 91000, 46 * 60000, 5 * 3600000, 72 * 3600000].map(W.span), ["1 second", "1 minute", "89 seconds", "2 minutes", "46 minutes", "5 hours", "3 days"]);
  assert.deepEqual([11600, 72000].map(W.hours), ["3.2", "20"]);
  const now = new Date(2026, 11, 26, 15, 49, 5).getTime();
  assert.equal(W.clock(now), "15:49");
  assert.equal(W.clock(now, true), "15:49:05");
  assert.equal(W.at(new Date(2026, 11, 26, 3, 12).getTime(), now), "at 03:12 last night");
  assert.equal(W.at(new Date(2026, 11, 26, 14, 2).getTime(), now), "at 14:02");
  assert.equal(W.at(new Date(2026, 11, 25, 23, 5).getTime(), now), "yesterday at 23:05");
  assert.equal(W.at(new Date(2026, 11, 20, 9, 0).getTime(), now), "on 20 December at 09:00");
});

test("names", () => {
  assert.equal(W.fn(PKG + "search.rankNaive"), "search.rankNaive");
  assert.equal(W.fn("[kernel]"), "the kernel");
  assert.equal(W.fn("[unknown] kworkerd+0x41a0"), "code without a name");
  assert.equal(W.fn("slices.SortFunc[go.shape.[]a/b.T,go.shape.int]"), "slices.SortFunc[…]");
  const handlers = { "web.(*Server).collegeReport": "College report", "web.(*Server).search": "Search", "web.(*Server).checkIn-fm": "Check in", "web.New.func3": "New", "x/fileserver.(*FileServer).ServeHTTP": "File server", "x/reverseproxy.(*Handler).ServeHTTP": "reverseproxy", "web.(*API).getHTTPStatus": "Get HTTP status", "github.com/prometheus/client_golang/prometheus/promhttp.HandlerFor.func1": "promhttp" };
  for (const name in handlers) assert.equal(W.request(name), handlers[name]);
  const oc = campus(naive);
  assert.deepEqual([{ comm: "oncampus" }, { comm: "[kernel]" }, { comm: "ecobpf" }, { comm: "" }].map((p) => W.program(p, oc)), ["On Campus", "Kernel threads", "EcoBPF itself", "Ended too soon to name"]);
  assert.equal(W.program({ comm: "oncampus" }), "oncampus");
  assert.deepEqual([{ kind: "outside" }, { kind: "few", few: 3 }, { kind: "rest" }].map((s) => W.step(s)), ["Outside requests", "3 more", "The rest"]);
  assert.match(W.full({ kind: "function", name: PKG + "search.rankNaive", w: 5 }, 10), /demo\/app\/search\.rankNaive\nabout 5\.0 W, 50% of the processor's power/);
});

// --- flow.js ---

const T0 = Date.parse("2026-12-26T10:00:00Z"), iso = (t) => new Date(t).toISOString();
const win = (o) => Object.assign({ from: iso(T0), to: iso(T0 + 10000), package_j: 156, idle_j: 36, active_j: 120, unattributed_j: 0, intervals: 10, invariant_ok: true }, o);
const step = (kind, name, j, steps, burned) => ({ kind: kind, name: name, energy_j: j, steps: steps || [], burned: (burned || []).map((b) => ({ function: b[0], energy_j: b[1] })), more: 0 });
// A server with a search that takes most, a database, and the kernel. 10 seconds, 12 W.
const answer = (searchJ) => ({ window: win(searchJ === undefined ? {} : { package_j: 96 + searchJ, active_j: 60 + searchJ }), programs: [
  { comm: "postgres", service: "pg.service", pids: [9], energy_j: 20, more: 0, steps: [step("function", "main", 20, [step("function", "exec", 19.5, [], [["scan", 19.5]])], [["main", 0.5]])] },
  { comm: "oncampus", service: "oc.service", pids: [7], energy_j: 40 + (searchJ === undefined ? 60 : searchJ), more: 0, steps: [
    step("request", PKG + "web.(*Server).search", searchJ === undefined ? 60 : searchJ, [step("function", PKG + "search.rank", searchJ === undefined ? 57 : 0.95 * searchJ, [], [[PKG + "search.Tokenize", searchJ === undefined ? 57 : 0.95 * searchJ]])], [["other", searchJ === undefined ? 3 : 0.05 * searchJ]]),
    step("outside", "outside", 25, [], [["gc", 25]]), step("request", PKG + "web.(*Server).login", 15, [], [["bcrypt", 15]])] }] });

test("the flow adds up", () => {
  const f = F.read(answer());
  assert.deepEqual([f.total, f.idle, f.active, f.seconds], [15.6, 3.6, 12, 10]);
  assert.deepEqual(f.programs.map((p) => p.comm), ["oncampus", "postgres"]);
  near(F.sum(f.programs, (p) => p.w), f.active);
  const oc = f.programs[0];
  near(F.sum(F.pieces(oc), (x) => x.w), oc.w);
  near(F.sum(F.leaves(oc), (x) => x.w), oc.w);
  assert.equal(F.leaves(oc)[0].name, PKG + "search.Tokenize");
  assert.equal(F.settle(f.programs[1].steps[0]).name, "exec", "main only passes its energy on");
  const g = F.group([{ name: "a", w: 5 }, { name: "b", w: 0.2 }, { name: "c", w: 0.1, few: 4 }], 1);
  assert.equal(g.length, 2);
  assert.equal(g[1].few, 5);
  near(g[1].w, 0.3);
  assert.equal(F.group([{ name: "a", w: 5 }, { name: "b", w: 0.2 }], 1)[1].name, "b", "one small piece keeps its name");
});

test("the subject of a page", () => {
  const f = F.read(answer()), s = F.subject(f.programs, null, null);
  assert.equal(s.program.comm, "oncampus");
  assert.ok(s.server);
  assert.equal(s.step.name, PKG + "web.(*Server).search");
  assert.equal(s.fn.name, PKG + "search.rank");
  near(F.sum(s.way[0], (x) => x.w), s.program.w);
  assert.equal(F.subject(f.programs, { comm: "postgres" }).fn.name, "exec");
  assert.equal(F.subject(f.programs, { pid: 9 }).program.comm, "postgres");
  assert.equal(F.subject(f.programs, { comm: "gone" }), null, "no other program instead");
  assert.equal(F.subject(f.programs, { comm: "oncampus", steps: [PKG + "web.(*Server).login"] }).step.name, PKG + "web.(*Server).login");
  assert.equal(F.subject([], null, null), null);
  // Two that are about equal: the headline stays with the one that was there.
  const near2 = F.read(answer(24)).programs; // search 2.4 W, outside 2.5 W
  assert.equal(F.subject(near2, null, s).step.name, PKG + "web.(*Server).search");
  assert.equal(F.subject(near2, null, null).step.kind, "outside");
  // The biggest function counts, not the biggest kind of request.
  const fn = (name, j) => step("function", name, j, [], [[name, j]]), two = F.read({ window: win(), programs: [{ comm: "shop", service: "", pids: [1], energy_j: 90, more: 0, steps: [
    step("request", "web.cart", 50, [fn("a", 18), fn("b", 17), fn("c", 15)]), step("request", "web.report", 40, [fn("build", 39)])] }] }).programs;
  assert.equal(F.subject(two, null, null).fn.name, "build");
});

test("where a piece of the flow leads to", () => {
  const shop = { kind: "program", comm: "shop", service: "shop.service" }, at = (x, program) => F.to(L.makeHash, x, program);
  assert.equal(at(shop), L.makeHash("now", { comm: "shop", service: "shop.service" }));
  assert.equal(at({ kind: "few", few: 5 }), "#programs"); // five programs
  assert.equal(at({ kind: "few", few: 2 }, shop), L.makeHash("functions", { comm: "shop", service: "shop.service" })); // two requests of one program
  assert.equal(at({ kind: "other" }), null);
  assert.equal(at({ kind: "function", name: "a/b.f" }, shop), L.makeHash("function", { comm: "shop", service: "shop.service", fn: "a/b.f" }));
  assert.equal(at({ kind: "function", name: "[kernel]" }, shop), L.makeHash("stacks", { comm: "shop", service: "shop.service" }));
});

test("calls and boxes", () => {
  const top = F.callsOf(STACKS, "a", 2);
  assert.deepEqual([top.w, top.self], [3, 1]);
  assert.deepEqual(F.calls(top).map((c) => [c.name, c.w]), [["hot", 2], ["a", 1]]);
  const ways = F.callsOf([["r", "one", "db"], ["r", "two", "db"], ["r", "three", "log"]].map((frames, i) => ({ pid: 1, comm: "x", frames: frames, energy_j: 3 - i })), "r", 1);
  assert.deepEqual(F.calls(ways).map((c) => c.name), ["one", "two", "log"], "two ways to db");
  const got = F.stackBoxes(L.buildFlameTree(STACKS), [], 2, 0);
  near(got.total, 5);
  near(F.sum(got.boxes, (b) => b.self), 5, 1e-9);
  assert.deepEqual(got.boxes.filter((b) => b.col === 0).map((b) => [b.name, b.y, b.h]), [["app (1)", 0, 3.5], ["db (2)", 3.5, 1.5]]);
  const zoom = F.stackBoxes(L.buildFlameTree(STACKS), ["app (1)", "main", "a", "gone"], 2, 0);
  assert.deepEqual(zoom.path, ["app (1)", "main", "a"]);
  near(zoom.total, 3);
});

test("curves", () => {
  assert.deepEqual(F.smooth([0, 3, 0]), [1.5, 1, 1.5]);
  const low = Array.from({ length: 40 }, (_, i) => 10 + (i % 2) * 0.4), high = low.map((x) => x + 5), times = Array.from({ length: 80 }, (_, i) => T0 + 1000 * i);
  const c = F.change(times, low.concat(high));
  assert.equal(c.i, 40);
  near(c.after - c.before, 5, 1e-6);
  assert.equal(F.change(times, low.concat(low)), null);
  assert.equal(F.started(times, low.map(() => 0).concat(high)), times[40]);
  assert.equal(F.started(times, low.concat(high)), null, "it ran before");
});

test("two times", () => {
  const before = F.read(answer(6)), after = F.read(answer()), d = F.compare(before, after);
  assert.equal(d.rows[0].step.name, PKG + "web.(*Server).search");
  near(d.rows[0].after - d.rows[0].before, 5.4);
  near(F.sum(d.rows, (r) => r.after - r.before), after.active - before.active);
  assert.equal(d.functions[0].name, PKG + "search.Tokenize");
  near(F.sum(d.functions, (x) => x.after - x.before), 5.4);
  const words = C.timesWords({ flows: [before, after], a: [T0 - 60000, T0], b: [T0, T0 + 60000], top: d.rows[0] });
  assert.match(words.title, /^Since 15:30 this processor draws 5\.4 watts more$/);
  assert.match(words.sub, /^All of it is Search\. It went from 0\.60 to about 6\.0 watts, everything else stayed as it was\.$/);
  assert.match(C.timesWords({ flows: [after, after], a: [0, 1], b: [T0, T0 + 1], top: d.rows[0] }).title, /about the same/);
  assert.match(C.timesWords({ flows: [{ intervals: 0 }, after], a: [0, 1], b: [T0, T0 + 1] }).title, /Nothing was read before/);
});

test("two times and chance", () => {
  // The database went from 2 to 3 W, and the search from 0.6 to 6 W.
  const with2 = (a, db, dbMargin) => {
    Object.assign(a.window, { samples: 900, variance_j2: 9 }); // 1.96 * sqrt(9 / 900) = 0.196 J for something never seen
    Object.assign(a.programs[0], { energy_j: db, margin_j: dbMargin });
    a.programs[1].steps.forEach((s) => { s.margin_j = 3; });
    return F.read(a);
  };
  const before = with2(answer(6), 20, 8), after = with2(answer(), 30, 9), d = F.compare(before, after), db = d.rows.find((r) => r.program.comm === "postgres");
  near(before.never, 0.0196);
  near(db.pm, Math.hypot(0.8, 0.9));
  assert.ok(F.byChance(db), "1 W more is less than its ± of 1.2 W");
  assert.ok(!F.byChance(d.rows[0]) && d.rows[0].step.name.endsWith("search"));
  assert.equal(d.rows.filter(F.byChance).length, d.rows.length - d.rows.findIndex(F.byChance), "what can be chance comes last");
  assert.equal(F.both(0, 3), 0, "without samples there is no ±");
  assert.match(C.timesWords({ flows: [before, after], a: [T0 - 60000, T0], b: [T0, T0 + 60000], top: db }).sub, /^No single part changed by more than chance can explain/);
  assert.deepEqual([W.plusMinus(4.2, 0.31), W.plusMinus(0.42, 0.031), W.plusMinus(4.2, 0.031), W.plusMinus(1, 0.001), W.plusMinus(1, 0), W.plusMinus(0, 0.01)], [" ± 0.3", " ± 0.03", " ± 0.03", " ± 0.01", "", ""]);
  assert.match(W.full({ kind: "function", name: "main.hot", w: 5, pm: 0.4 }, 10), /about 5\.0 ± 0\.4 W, 50%/);
});

test("a day", () => {
  const m = (min, watts, cause) => ({ from: iso(T0 + 60000 * min), to: iso(T0 + 60000 * (min + 1)), watts: watts, cause: cause && { comm: cause, function: "f", caller: cause + ".g", watts: watts - 5, usual_watts: 0 } });
  const spikes = { usual: { watts: 5 }, minutes: [m(0, 9, "restic"), m(1, 11, "restic"), m(100, 12, "app"), m(105, 14, "app"), m(102, 6, "db"), m(300, 5.2, "db"), m(400, 9)] };
  const odd = { odd: [{ comm: "miner", first: iso(T0 + 6e6 * 3), last: iso(T0 + 6e6 * 3 + 120000), seconds: 120, watts: 4, function: "[unknown] miner+0x1" }] };
  const e = F.eventsOf(spikes, odd);
  assert.deepEqual(e.map((x) => [x.comm, x.minutes]), [["miner", 2], ["app", 2], ["restic", 2]], "the newest first, a smaller one at the same time is left out");
  assert.ok(e[0].isNew && e[0].more === 4 && !e[1].isNew);
  assert.deepEqual([e[2].watts, e[2].more, e[2].name], [10, 5, "restic.g"]);
  assert.equal(F.highest(e).comm, "app");
  assert.equal(F.highest([]), null);
  assert.deepEqual(F.eventsOf({ usual: null, minutes: [] }, null), []);
  const day = F.programsOf([1, 2].map((s) => ({ time: iso(T0 + 1000 * s), interval_ms: 1000, package_j: 10, idle_j: 3, processes: [{ comm: "app", service: "", energy_j: s }] })));
  assert.deepEqual(day.programs[0].curve, [1, 2]);
  assert.deepEqual([day.package_j, day.seconds, day.programs[0].energy_j], [20, 2, 3]);
});

test("the headline", () => {
  const f = F.read(answer()), oc = campus(naive), say = (flow, s, o) => W.now(flow, s, Object.assign({ oc: oc }, o));
  assert.equal(say(f, F.subject(f.programs)).title, "search.rank uses about 5.7 of 15.6 watts");
  assert.equal(say(f, F.subject(f.programs)).sub, "It answers Search requests in On Campus.");
  assert.match(say(f, F.subject(f.programs), { past: true }).title, /used about/);
  assert.equal(say(f, null, { want: "restic" }).title, "restic uses nothing right now");
  assert.match(say({ total: 3.7, idle: 3.6, active: 0.1, intervals: 10 }, null, {}).title, /almost idle: 3\.7 watts/);
  assert.match(say({ intervals: 0 }, null, {}).title, /Waiting/);
  assert.match(say(f, F.subject(f.programs), { since: { t: T0, before: 10, after: 15 } }).sub, /5\.0 W more since 15:30/);
});

// --- compare.js ---

test("which two times", () => {
  const times = Array.from({ length: 300 }, (_, i) => T0 + 1000 * i), flat = times.map((_, i) => 10 + (i % 2) * 0.2), last = times[299];
  assert.equal(C.ranges({}, null, times.slice(0, 5), flat.slice(0, 5)), null);
  assert.deepEqual(C.ranges({}, null, times, flat), { a: [T0, T0 + 60000], b: [last - 60000, last] });
  const r = C.ranges({}, null, times, flat.map((x, i) => (i < 200 ? x : x + 5)));
  assert.ok(r.a[1] < times[199] && r.b[0] > times[200] && r.b[1] === Math.min(last, r.b[0] + 60000), "a little space around the change");
  assert.deepEqual(C.ranges({ a: [1, 2], b: [3, 4] }, null, times, flat), { a: [1, 2], b: [3, 4] });
  assert.deepEqual(C.ranges({}, { from: 7200000, to: 7260000 }, times, flat), { a: [6600000, 6660000], b: [7200000, 7260000] });
  const now = new Date(2026, 11, 26, 9, 30).getTime();
  assert.equal(C.lastTime("09:15:20", now), new Date(2026, 11, 26, 9, 15, 20).getTime());
  assert.equal(C.lastTime("23:00", now), new Date(2026, 11, 25, 23, 0).getTime());
  assert.equal(C.lastTime("soon", now), null);
});

test("a race", () => {
  const r = C.campusRace(campus(naive));
  assert.deepEqual([r.a.name, r.b.name, r.pct], ["Naive", "Optimized", 92]);
  assert.equal(C.raceWords(r).title, "Optimized needs 92% less energy for the same request");
  assert.match(C.raceLines(r, [])[0].a, /One run each can't tell/);
  assert.match(C.raceLines(r, [{ name: naive.func, w: 5 }]).pop().a, /About 4\.6 W less/);
  assert.equal(C.campusRace({ compare: { last: null } }), null);
  assert.match(C.raceWords(null).title, /Which version/);

  const lap = (mj, ms) => ({ j_per_request: mj / 1000, ms_mean: ms });
  const lab = (a, b, more) => C.readFile(JSON.stringify(Object.assign({ changed: ["x.go"], same_answers: true, runs: { original: a.map((x) => lap(x, 2)), patched: b.map((x) => lap(x, 3)) } }, more)));
  const good = lab([10, 11, 12], [5, 5.5, 6], { source: "mock" });
  assert.equal(good.key, "ecobpf.lab");
  assert.equal(C.raceWords(good.data).title, "The patch needs 50% less energy for the same request");
  assert.match(C.raceWords(good.data).sub, /mock/);
  assert.match(C.raceLines(good.data, [])[0].a, /^No\. The worst run of the patch is below the best of the original$/);
  assert.ok(C.raceLines(good.data, []).some((l) => l.q === "Slower?" && l.a.startsWith("Yes")));
  assert.match(C.raceLines(lab([10, 11, 12], [9, 10.5, 13]).data, [])[0].a, /^Maybe/);
  assert.match(C.raceWords(lab([10, 11, 12], [20, 21, 22]).data).title, /^The original needs 48% less/, "a patch can be worse");
  assert.ok(C.raceLines(lab([10], [5], { same_answers: false, differs: "/search" }).data, []).some((l) => /\/search/.test(l.a)));
});

test("commits", () => {
  const c = (commit, what, before, after, functions) => ({ commit: commit, subject: commit, what: what, before: before, after: after, functions: functions || [] });
  const f = { agent: { source: "intel-rapl" }, commits: [], answer: [c("a", "start"), c("b", "about the same", [0.01, 0.011, 0.01], [0.01, 0.0101, 0.0102]), c("c", "does not build"), c("d", "MORE", [0.01, 0.0101, 0.0102], [0.02, 0.0202, 0.0199], [{ function: "p/q.f", caller: "p/q.g", kind: "", j: 0.01 }]), c("e", "same program")] };
  const got = C.readFile(JSON.stringify(f)).data;
  assert.deepEqual(got.commits.map((x) => [x.commit, x.change, +x.mid.toFixed(1), +x.grey.toFixed(1)]), [["a", "", 10, 10], ["b", "", 10.1, 10.1], ["c", "", 0, 0], ["d", "+98%", 20, 10.1], ["e", "", 0, 0]]);
  assert.equal(C.commitWords(got).title, "One commit made every request 98% more expensive");
  assert.match(C.commitWords(got).sub, /q\.f, called by q\.g\. Every version since then/);
  f.answer.push(c("g", "less", [0.02, 0.0202, 0.0199], [0.01, 0.01, 0.01]));
  assert.match(C.commitWords(C.readFile(JSON.stringify(f)).data).sub, /A later commit took it back/);
  f.answer = f.answer.slice(0, 2);
  assert.match(C.commitWords(C.readFile(JSON.stringify(f)).data).title, /No commit/);
  assert.match(C.commitWords(null).title, /Which commit/);
  for (const [text, why] of [["no", /no JSON/], ["null", /no result/], ["{}", /no result/], ['{"commits":[],"diffs":{}}', /older/], ['{"runs":{"original":[],"patched":[]}}', /no result/]]) assert.match(C.readFile(text).problem, why);
  assert.equal(C.opened("{"), null);
  assert.deepEqual([0.123, 5, 99.94, 120.4].map(C.mj), ["0.12", "5.0", "99.9", "120"]);
});

// --- view.js and draw.js ---

test("patch changes only what differs", () => {
  // As much of a document as view.js needs.
  class Node {
    constructor(type, name) { Object.assign(this, { nodeType: type, localName: name, kids: [], attrs: {}, data: "", up: null }); }
    get firstChild() { return this.kids[0] || null; }
    get nextSibling() { return (this.up && this.up.kids[this.up.kids.indexOf(this) + 1]) || null; }
    remove() { this.up.kids.splice(this.up.kids.indexOf(this), 1); this.up = null; }
    insertBefore(k, at) { if (k.up) k.remove(); this.kids.splice(at ? this.kids.indexOf(at) : this.kids.length, 0, k); k.up = this; }
    setAttribute(k, v) { this.attrs[k] = v; }
    removeAttribute(k) { delete this.attrs[k]; }
    get text() { return this.nodeType === 3 ? this.data : this.kids.map((k) => k.text).join(" "); }
  }
  globalThis.document = { createTextNode: (t) => Object.assign(new Node(3), { data: t }), createElement: (n) => new Node(1, n), createElementNS: (_, n) => new Node(1, n), activeElement: null };
  const { h, patch } = EcoView, box = new Node(1, "div"), list = (...names) => names.map((x) => h("p", { key: x, title: x }, "is ", x));
  patch(box, list("a", "b", "c"));
  const [a, b, c] = box.kids;
  patch(box, list("c", "a"));
  assert.deepEqual(box.kids, [c, a], "the elements move, none is made again");
  assert.equal(b.up, null);
  patch(box, h("div", null, h("input", { value: "x", disabled: true, class: null }), null, false, [h("b", null, 5)]).kids);
  const field = box.kids[0];
  assert.deepEqual([field.value, field.attrs, box.text], ["x", { disabled: "" }, " 5"]);
  document.activeElement = field;
  patch(box, [h("input", { value: "y" }), h("b", null, 6)]);
  assert.deepEqual([box.kids[0], field.value, field.attrs, box.text], [field, "x", {}, " 6"], "what somebody is typing stays");
  delete globalThis.document;
});

test("a picture", () => {
  const { Picture, widthOf } = D, P = new Picture(200, 100);
  P.rect(0, 0, 10, 20, "p1").rect(10, 0, 10, 20, "p1").rect(0, 0, 0, 5, "p2");
  assert.equal(P.shapes.length, 1, "one shape for one colour, none for nothing");
  P.band(20, 0, 160, 80, "mark", { name: "search.rank", value: "5.7", note: "a note" }).band(20, 80, 100, 5, "p1", { name: "low" });
  assert.equal(P.texts.length, 1, "too low for a name");
  assert.match(P.texts[0].attrs.class, /onmark/);
  assert.equal(P.texts[0].kids[1].tag, "small");
  P.label(0, 0, 60, 40, { name: "a name that is far too long for this", value: "1" });
  assert.match(P.texts[1].attrs.style, /font-size:10\.5px/);
  P.label(0, 0, 120, 60, { name: "search.rankNaive", value: "5.7" }).label(0, 0, 120, 40, { name: "search.rankNaive", value: "5.7" });
  assert.match(P.texts[2].attrs.class, /two/, "the value goes below a long name");
  assert.doesNotMatch(P.texts[3].attrs.class, /two/, "too low for two lines");
  assert.ok(widthOf("mm", 10) > 0);
  assert.equal(P.node({ title: "t" }).kids[0].tag, "svg");
});

console.log("logic_test.js: " + n + " tests ok");
