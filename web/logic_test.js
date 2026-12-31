// Tests for the parts of the dashboard that work without a page: logic.js, words.js, flow.js,
// compare.js, sites.js, view.js and draw.js, and for what app.js does every second. Run: node
// logic_test.js (go test ./web runs it when node is installed). Exits non-zero on the first
// failure. pages_test.js draws the pages themselves.
"use strict";
const assert = require("node:assert/strict"), fs = require("node:fs"), path = require("node:path"), vm = require("node:vm");
process.env.TZ = "Asia/Kolkata";
const L = require("./static/logic.js"), W = require("./static/words.js"), F = require("./static/flow.js"), C = require("./static/compare.js");
require("./static/view.js"); // sets globalThis.EcoView
const D = require("./static/draw.js"), E = require("./static/sites.js");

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
  assert.deepEqual(["github.com/jackc/pgx/v5.(*Conn).Query", "gopkg.in/yaml%2ev3.Marshal", "shop/v1/v2api.Get"].map(L.shortName), ["pgx.(*Conn).Query", "yaml.Marshal", "v2api.Get"]);
  assert.equal(L.shortName("[unknown] a+0x1"), "[unknown] a+0x1");
  assert.deepEqual(["shop::Price::operator/", "operator/", "a/operator/api.Get"].map(L.shortName), ["shop::Price::operator/", "operator/", "api.Get"]);
  for (const [name, end] of [["search.rankNaive", "rankNaive"], ["web.(*Server).search", "search"], ["shop::Basket::sum", "sum"], ["shop::Basket::sum.isra.0", "sum.isra.0"], ["main::{lambda#1}::operator()", "operator()"],
    ["dictFind.isra.0", "dictFind.isra.0"], ["f.part.3.constprop.0.cold", "f.part.3.constprop.0.cold"], ["python3.12", "python3.12"], ["hot", "hot"], ["slices.SortFunc[...]", "slices.SortFunc[...]"], ["", ""]])
    assert.equal(L.ending(name), end, name);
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
  assert.match(L.advise(oc.slots[0]).why, /nobody uses, in the background \(search\.Tokenize\)\./);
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

test("between", () => {
  assert.deepEqual([[5.7, 0.2], [1.12, 0.02], [0.4, 0.05], [0.1, 0.3], [1.1, 0]].map((x) => W.between(x[0], x[1])),
    ["Between 5.5 and 5.9 W", "Between 1.10 and 1.14 W", "Between 0.35 and 0.45 W", "Between 0.00 and 0.40 W", "About 1.1 W"]);
});

test("names", () => {
  assert.equal(W.fn(PKG + "search.rankNaive"), "search.rankNaive");
  assert.equal(W.fn("[kernel]"), "the kernel");
  assert.equal(W.fn("[unknown] kworkerd+0x41a0"), "kworkerd+0x41a0"); // a function whose name nobody knows
  assert.equal(W.fn("[unknown] libc.so.6"), "code without names in libc.so.6"); // all of them, in a comparison
  assert.equal(W.fn("[unknown] 0x7f00deadbeef"), "code without a name");
  assert.equal(W.fn("[unknown]"), "code without a name");
  assert.equal(W.fn("slices.SortFunc[go.shape.[]a/b.T,go.shape.int]"), "slices.SortFunc[...]");
  const handlers = { "web.(*Server).collegeReport": "College report", "web.(*Server).search": "Search", "web.(*Server).checkIn-fm": "Check in", "web.New.func3": "New", "x/fileserver.(*FileServer).ServeHTTP": "File server", "x/reverseproxy.(*Handler).ServeHTTP": "reverseproxy", "web.(*API).getHTTPStatus": "Get HTTP status", "github.com/prometheus/client_golang/prometheus/promhttp.HandlerFor.func1": "promhttp", "example.com/shop/pb._Catalog_Search_Handler": "Catalog/Search", "google.golang.org/grpc.(*Server).handleStream": "gRPC itself",
    "github.com/labstack/echo/v4.(*Echo).ServeHTTP": "echo", "github.com/gofiber/fiber/v2.(*App).next": "fiber", "connectrpc.com/connect.NewUnaryHandler[...].func2": "connect", "main.(*page).ServeHTTP": "Page" };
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

test("two times and a load that comes and goes", () => {
  near(F.spread([2, 6, 3, 2], [1, 2, 2, 1]), 3.30198, 1e-5); // the same numbers as in internal/chance/chance_test.go
  assert.deepEqual([F.spread([5, 5, 5, 5], [1, 2, 2, 1]), F.spread([1, 2], [1, 1]), F.spread(undefined, [])], [0, 0, 0]);
  // Ten parts of a second each. The search works in every second one, everything else all the time.
  const ends = Array.from({ length: 10 }, (_, i) => iso(T0 + 1000 * (i + 1))), flat = (w) => ends.map(() => w), some = (w) => ends.map((_, i) => 2 * w * (i % 2));
  const curves = (a, search) => {
    const total = a.window.package_j / 10;
    a.window.curve = { times: ends, package_w: search(total - 6).map((x) => x + 6) };
    a.programs[0].curve = flat(2);
    const oc = a.programs[1], s = oc.steps[0];
    s.curve = search(s.energy_j / 10);
    s.steps[0].curve = s.steps[0].burned[0].curve = search(0.95 * s.energy_j / 10);
    s.burned[0].curve = search(0.05 * s.energy_j / 10);
    oc.steps.slice(1).forEach((x) => { x.curve = flat(x.energy_j / 10); });
    oc.curve = s.curve.map((x) => x + 4);
    (function chance(x) { x.margin_j = 1; (x.steps || []).concat(x.burned || []).forEach(chance); })({ steps: a.programs });
    return F.read(a);
  };
  const times = { a: [T0 - 60000, T0 - 50000], b: [T0, T0 + 10000] }, words = (f) => { const d = F.compare(f[0], f[1]); return C.timesWords(Object.assign({ flows: f, top: d.rows[0] }, times)); };
  const steady = [curves(answer(40), flat), curves(answer(60), flat)], gone = [curves(answer(40), some), curves(answer(60), some)], d = F.compare(gone[0], gone[1]);
  assert.match(words(steady).sub, /^All of it is Search\. It went from 4\.0 to about 6\.0 watts/);
  assert.equal(words(gone).title, "No clear change since 15:30:00");
  assert.match(words(gone).sub, /^[\d.]+ watts before and [\d.]+ after, but the power goes up and down by more than that anyway/);
  assert.ok(d.rows.every(F.byChance) && d.functions.every(F.byChance) && d.rows[0].step.name.endsWith("search"));
  near(d.rows[0].pm, Math.hypot(4, 6) * 2.26 / 3, 1e-6); // half the time 0 W, half the time twice as much
  // The server's steps and what is left are the server, also in each part.
  assert.deepEqual(F.leaves(gone[0].programs[0].steps[0]).map((x) => x.curve.length), [10, 10]);
});

test("a curve with something missing", () => {
  const m = (list) => list.map((x) => T0 + 60000 * x);
  assert.deepEqual(F.runs(m([1, 2, 3, 4])), [{ from: 0, to: 4, start: T0 }]);
  // The computer slept from minute 3 to minute 480, and later the agent did not run for a while.
  assert.deepEqual(F.runs(m([1, 2, 3, 481, 482, 483, 484, 500])), [{ from: 0, to: 3, start: T0 }, { from: 3, to: 7, start: T0 + 480 * 60000 }, { from: 7, to: 8, start: T0 + 499 * 60000 }]);
  assert.deepEqual(F.runs(m([1, 2, 4, 7])).length, 1, "a minute or two is no gap");
  assert.deepEqual([F.runs([]), F.runs([T0])], [[], [{ from: 0, to: 1, start: T0 - 60000 }]]);
  assert.deepEqual(F.begins(m([1, 2, 481, 482])), m([0, 1, 480, 481]));
  // A step across the gap begins after it, and the first part after it is as long as the others.
  const night = m([...Array(24).keys()].map((i) => (i < 12 ? i : 480 + i))), step = (at) => F.change(night, night.map((_, i) => (i < at ? 5 : 9))).t;
  assert.deepEqual([step(11), step(12), step(13)], [night[10], night[12] - 60000, night[12]]);
  const slept = F.read(Object.assign(answer(), { window: win({ from: iso(T0), curve: { times: m([1, 2, 481]).map(iso), package_w: [5, 5, 9], idle_w: [3, 3, 3] } }) }));
  assert.deepEqual(slept.parts, [60, 60, 60]);
  // Watts are joules by the time that was recorded, not by the time that went by.
  const w = win({ to: iso(T0 + 8 * 3600000), covered_s: 10 });
  assert.equal(F.secondsOf(w), 10);
  near(F.read(Object.assign(answer(), { window: w })).total, 15.6);
});

test("a day", () => {
  const m = (min, watts, cause) => ({ from: iso(T0 + 60000 * min), to: iso(T0 + 60000 * (min + 1)), watts: watts, cause: cause && { comm: cause, function: "f", caller: cause + ".g", watts: watts - 5, usual_watts: 0 } });
  const spikes = { usual: { watts: 5 }, minutes: [m(0, 9, "restic"), m(1, 11, "restic"), m(100, 12, "app"), m(105, 14, "app"), m(102, 6, "db"), m(300, 5.2, "db"), m(400, 9)] };
  const odd = { odd: [{ comm: "miner", first: iso(T0 + 6e6 * 3), last: iso(T0 + 6e6 * 3 + 120000), seconds: 120, watts: 4, function: "[unknown] miner+0x1" }] };
  const e = F.eventsOf(spikes, odd);
  assert.deepEqual(e.map((x) => [x.comm, x.minutes]), [["miner", 2], ["app", 2], ["restic", 2]], "the newest first, a smaller one at the same time is left out");
  assert.ok(e[0].isNew && e[0].more === 4 && !e[1].isNew);
  assert.deepEqual([e[2].watts, e[2].more, e[2].name], [10, 5, "restic.g"]);
  assert.equal(e[2].own, 5, "an old minute only knows the function's 4 and 6 W");
  spikes.minutes.slice(0, 2).forEach((m) => { m.cause.program_watts = m.watts - 1; });
  assert.equal(F.eventsOf(spikes, odd)[2].own, 9, "the whole program's 8 and 10 W");
  assert.equal(F.highest(e).comm, "app");
  assert.equal(F.highest([]), null);
  assert.deepEqual(F.eventsOf({ usual: null, minutes: [] }, null), []);
  const day = F.programsOf([1, 2].map((s) => ({ time: iso(T0 + 1000 * s), interval_ms: 1000, package_j: 10, idle_j: 3, processes: [{ comm: "app", service: "", energy_j: s }] })));
  assert.deepEqual(day.programs[0].curve, [1, 2]);
  assert.deepEqual([day.package_j, day.seconds, day.programs[0].energy_j], [20, 2, 3]);
});

test("flags never cross", () => {
  let seed = 11;
  const chance = () => (seed = (seed * 16807) % 2147483647) / 2147483647;
  for (let i = 0; i < 500; i++) {
    const flags = Array.from({ length: 1 + Math.floor(9 * chance()) }, () => { const x = 1200 * chance(), w = 60 + 120 * chance(); return x + w > 1190 ? { x: x, a: x - w, b: x + 7 } : { x: x, a: x - 7, b: x + w }; });
    const chosen = flags[Math.floor(flags.length * chance())], levels = F.levelsOf(flags, 4, chosen), where = "case " + i + ": ";
    assert.ok(levels[flags.indexOf(chosen)] >= 0, where + "the chosen one has no place");
    flags.forEach((f, j) => flags.forEach((g, k) => {
      if (j === k || levels[j] < 0 || levels[k] < 0) return;
      if (levels[j] === levels[k]) assert.ok(f.b < g.a || f.a > g.b, where + "two texts cover each other");
      if (levels[j] > levels[k]) assert.ok(f.x < g.a || f.x > g.b, where + "a pole goes through a text");
    }));
  }
  assert.deepEqual(F.levelsOf([{ x: 10, a: 3, b: 90 }, { x: 60, a: 53, b: 150 }, { x: 300, a: 293, b: 400 }], 4), [1, 0, 0], "the left one is higher");
  assert.deepEqual(F.levelsOf([], 4), []);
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
  assert.equal(C.lastTime(" 9:15 ", now), new Date(2026, 11, 26, 9, 15).getTime());
  for (const no of ["soon", "99:99", "24:00", "12:60", "12:30:61", "9:5", "12:3045", ""]) assert.equal(C.lastTime(no, now), null, no + " is no time");
});

test("a race", () => {
  const r = C.campusRace(campus(naive));
  assert.deepEqual([r.a.name, r.b.name, r.pct], ["Naive", "Optimized", 92]);
  assert.equal(C.raceWords(r).title, "Optimized needs 92% less energy for the same request");
  assert.match(C.raceLines(r, [])[0].a, /One run each can't tell/);
  assert.match(C.raceLines(r, [{ name: naive.func, w: 5 }]).pop().a, /About 4\.6 W less/);
  assert.equal(C.campusRace({ compare: { last: null } }), null);
  assert.deepEqual(L.campus('{"pid": 7, "slots": [{"active": {"label": "Energy-redundant (all cores)"}, "label": "Search"}]}'), { pid: 7, slots: [{ active: { label: "All cores" }, label: "Search" }] });
  assert.deepEqual([[74.6], [99.4], [99.72], [99.99], [100], [74.6, true], [99.72, true]].map((x) => L.less(...x)), [75, 99, 99.7, 99.9, 100, 74, 99.7], "0.3% is not nothing");

  const unseen = campus(naive), last = unseen.compare.last, cheap = last.phases.find((p) => p.variant.label === last.winner);
  cheap.at_most = true; // no sample hit it
  const least = C.campusRace(unseen);
  assert.equal(C.raceWords(least).title, "Optimized needs at least 92% less energy for the same request");
  assert.match(C.raceLines(least, [])[1].a, /No sample hit Optimized in the whole race/);
  last.winner = "";
  assert.equal(C.campusRace(unseen), null, "too few samples for a winner");
  assert.match(C.raceWords(null).title, /Which version/);

  // Both versions ran several times and took turns. A run that no sample hit has a limit.
  const turns = (winner, a, b) => {
    const oc = campus(naive), last = oc.compare.last;
    last.winner = winner;
    [a, b].forEach((list, i) => {
      last.phases[i].runs = list.map((mj) => ({ j_per_request: Math.abs(mj) / 1000, at_most: mj < 0 }));
      last.phases[i].j_per_request = list.reduce((sum, mj) => sum + Math.max(0, mj), 0) / list.length / 1000;
    });
    return C.campusRace(oc);
  };
  const four = turns("Optimized", [35, 36, 33, 36], [3, 2, -3, 3]);
  assert.deepEqual([four.a.mid, four.b.mid, four.pct, four.apart, four.b.low, four.b.unseen, four.b.limit], [35, 2, 94, true, 0, [false, false, true, false], undefined]);
  assert.equal(C.raceWords(four).title, "Optimized needs 94% less energy for the same request");
  assert.match(C.raceWords(four).sub, /in Search ranking, every bar is one run, the two versions took turns/);
  assert.match(C.raceLines(four, [])[0].a, /^No\. The worst run of Optimized is below the best of Naive$/);
  assert.match(C.raceLines(turns("Optimized", [35, 36], [3, 2]), [])[0].a, /^Two runs each can't tell\. Race them again with 4 runs/);
  const close = turns("", [35, 36, 33, 36], [34, 32, 33, 37]);
  assert.equal(C.raceWords(close).title, "No clear winner between Naive and Optimized");
  assert.match(C.raceLines(close, [])[0].a, /^Maybe\. Some runs of Optimized need more than some of Naive$/);
  assert.equal(turns("", [5, -6, 5, 5], [3, 3, 3, 3]).apart, false, "a run without a sample can have used nothing");

  const lap = (mj, ms) => ({ j_per_request: mj / 1000, ms_mean: ms });
  const lab = (a, b, more) => C.readFile(JSON.stringify(Object.assign({ changed: ["x.go"], same_answers: true, runs: { original: a.map((x) => lap(x, 2)), patched: b.map((x) => lap(x, 3)) } }, more)));
  const good = lab([10, 11, 12], [5, 5.5, 6], { source: "mock" });
  assert.equal(good.key, "ecobpf.lab");
  assert.equal(C.raceWords(good.data).title, "The patch needs 50% less energy for the same request");
  assert.match(C.raceWords(good.data).sub, /mock/);
  assert.match(C.raceLines(good.data, [])[0].a, /^Three runs each can't tell/, "one of ten races ends like this by chance");
  assert.match(C.raceLines(lab([10, 11, 12, 11], [5, 5.5, 6, 6]).data, [])[0].a, /^No\. The worst run of the patch is below the best of the original$/);
  assert.ok(C.raceLines(good.data, []).some((l) => l.q === "Slower?" && l.a.startsWith("Yes")));
  assert.match(C.raceLines(lab([10, 11, 12], [9, 10.5, 13]).data, [])[0].a, /^Maybe/);
  assert.equal(C.raceWords(lab([10, 11, 12], [9, 10.5, 13]).data).title, "No clear winner between the original and the patch");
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
  assert.deepEqual([0.123, 0.5, 12.3].map((x) => [C.limit(x), C.limit(x, true)].join()), ["<\u200a0.12,<\u200a0.2", "<\u200a0.50,<\u200a0.5", "<\u200a12.3,<\u200a13"], "a limit never gets smaller");
});

// --- sites.js ---

// web is an answer of /requests about 10 seconds. A page is [host, path, requests, joules].
const web = (...servers) => ({
  window: { from: "2026-12-28T10:00:00Z", to: "2026-12-28T10:00:10Z", package_j: 156, idle_j: 36, intervals: 10 },
  servers: servers.map((s) => {
    const pages = s.pages.map((p) => ({ method: p[4] || "GET", host: p[0], path: p[1], requests: p[2], energy_j: p[3], samples: Math.round(30 * p[3]), margin_j: 0.1 * p[3] }));
    const rest = s.rest || 0, more = s.more || [0, 0, 0]; // more: pages that are not in the list, their requests and joules
    return { pid: 1, comm: s.comm, service: s.service || s.comm + ".service", energy_j: F.sum(pages, (p) => p.energy_j) + rest + more[2], requests: F.sum(pages, (p) => p.requests) + more[1], count: pages.length + more[0], pages: pages, more_j: more[2], rest_j: rest };
  }),
});

test("sites and pages", () => {
  const app = (service) => ({ comm: "oncampus", service: service, pages: [["campus.example", "/search", 30, 20], ["campus.example", "/", 45, 2]], rest: 1 });
  const answer = web({ comm: "caddy", pages: [["campus.example", "/search", 60, 2], ["campus.example", "/", 90, 0.9], ["docs.example", "/timetable/{id}", 50, 1], ["", "/", 1, 0]], rest: 3, more: [2, 10, 0.5] }, app("a.service"), app("b.service"));
  const d = E.read(answer), campus = d.sites[0], search = campus.pages[0];
  assert.deepEqual(d.sites.map((s) => s.name), ["campus.example", "docs.example", "(no host)"]);
  near(search.w, 4.2);
  assert.equal(search.n, 60, "the proxy and the two copies of the app count the same requests");
  near(search.each, 0.7);
  assert.deepEqual(search.parts.map((x) => [x.program.comm, x.w.toFixed(1), x.program.service]), [["oncampus", "4.0", ""], ["caddy", "0.2", "caddy.service"]], "two services: no single name");
  near(search.pm, Math.hypot(0.2, 0.2, 0.02));
  near(d.rest, 0.5);
  assert.deepEqual([d.more.name, d.more.rate, d.more.w, d.more.each], ["2 more pages", 1, 0.05, 0.05]);
  near(F.sum(d.sites, (s) => s.w) + d.more.w + d.rest, F.sum(answer.servers, (s) => s.energy_j) / 10, 1e-9); // nothing gets lost
  assert.deepEqual([d.total, d.intervals, E.pagesOf(d.sites).length, E.pagesOf(d.sites, "docs.example").length], [15.6, 10, 4, 1]);

  const pick = (route, last) => { const p = E.chosen(d.sites, route, last); return p && p.site + p.path; };
  assert.equal(pick({}), "campus.example/search");
  assert.equal(pick({ site: "docs.example" }), "docs.example/timetable/{id}");
  assert.equal(pick({ of: "campus.example", path: "GET /" }), "campus.example/");
  assert.equal(pick({ site: "campus.example", path: "GET /gone" }), null, "nobody asked for it, and the page says so");
  assert.equal(E.chosen([], {}, { site: "a", key: "GET /" }), null);
  const two = E.read(web({ comm: "a", pages: [["a", "/x", 5, 9], ["a", "/y", 5, 10]] })).sites, at = (path) => ({ site: "a", key: "GET " + path });
  assert.deepEqual([E.chosen(two, {}, null).path, E.chosen(two, {}, at("/x")).path, E.chosen(two, {}, at("/gone")).path], ["/y", "/x", "/y"], "about equal: it stays");
});

test("small pages are one block", () => {
  const list = [{ name: "a", rate: 90, w: 5 }, { name: "b", rate: 0.2, w: 0.01, site: "s" }, { name: "c", rate: 0.4, w: 0.02, site: "s" }, { name: "d", rate: 0.1, w: 1 }], all = { rate: 90.7, w: 6.03 };
  const names = (keep, l) => E.together(l || list, keep, all, 0.01, "more page").map((x) => x.name);
  assert.deepEqual(names(), ["a", "d", "2 more pages"], "d is asked for seldom, but it is expensive");
  assert.deepEqual(names(list[1]), list.map((x) => x.name), "a single one keeps its name");
  assert.deepEqual(names(null, list.concat({ name: "e", rate: 0, w: 2 })), ["a", "d", "3 more pages"], "an earlier request still ran: energy, but no width of its own");
  assert.deepEqual(names(null, [{ name: "e", rate: 0, w: 2 }]), [], "no request at all, no block");
  const both = E.together(list, null, all, 0.01, "more page")[2];
  near(both.each * both.rate, 0.03);
});

test("the blocks", () => {
  const d = E.read(web({ comm: "caddy", pages: [["a.example", "/", 100, 5], ["a.example", "/report", 20, 40], ["a.example", "/export", 1, 12], ["b.example", "/", 60, 3]], more: [40, 20, 1] }));
  const put = (only, w) => E.place(Object.assign(d, { page: E.chosen(d.sites, {}) }), only, 32, w || 1408, 50, 650), g = put();
  assert.deepEqual(g.groups.map((x) => x.site.name + ": " + x.blocks.map((b) => b.p.path || b.p.name)), ["a.example: /export,/report,/", "b.example: /", "40 more pages: 40 more pages"], "the most expensive first");
  const blocks = g.groups.flatMap((x) => x.blocks), report = blocks[1];
  assert.deepEqual(blocks.filter((b) => b.on).map((b) => b.p.path), ["/report"]);
  for (const b of blocks) near(b.w * b.h / (g.KX * g.KY), b.p.w, 1e-6); // the area is the watts
  assert.ok(!blocks.some((b) => b.cut));
  const quiet = E.read(web({ comm: "caddy", pages: [["a.example", "/", 600, 3]] })), only = E.place(quiet, "", 32, 1408, 50, 650).groups[0].blocks[0];
  near(only.w * only.h / (1376 * 600), 0.3 / 15.6, 1e-9); // the only page, but it uses almost nothing, and so it looks

  const one = put("b.example").groups[0].blocks[0];
  assert.deepEqual([one.x, one.y, one.w, one.h], [32, 50, 1376, 600], "who picks a site sees it as big as it can be");
  const thin = put("a.example", 300).groups[0].blocks; // 268 px for 12.1 requests a second
  assert.deepEqual([thin[0].cut, thin[0].h, thin[1].h], [true, 600, 600], "a needle is cut off, so that the others are not flat");
  assert.deepEqual(E.place(Object.assign(E.read(web()), { page: null }), "", 32, 1408, 50, 650).groups, []);
});

test("names never cover each other", () => {
  let seed = 7;
  const chance = () => (seed = (seed * 16807) % 2147483647) / 2147483647, some = (n) => 1 + Math.floor(n * chance());
  for (let i = 0; i < 400; i++) {
    const pages = [];
    for (let s = some(14); s > 0; s--) for (let p = some(12); p > 0; p--) pages.push(["site" + s + ".example".repeat(some(3)), "/" + "page".repeat(some(6)) + p, some(4) === 1 ? 0 : some(10 ** some(4)), 0.01 * some(1000)]);
    const d = E.read(web({ comm: "caddy", pages: pages, more: some(3) === 1 ? [30, 200, 1] : null })), w = 760 + some(1200), only = some(4) === 1 ? d.sites[0].name : "";
    d.page = E.chosen(d.sites, { site: only });
    const g = E.place(d, only, 32, w - 32, 52, 700), blocks = g.groups.flatMap((x) => x.blocks), names = E.names(g.groups, w), where = "case " + i + ": ";
    let end = 32;
    for (const b of blocks) {
      assert.ok(b.x >= end - 1e-6 && b.y >= 52 - 1e-6 && b.x + b.w <= w - 32 + 1e-6, where + "a block out of its place");
      end = b.x + b.w;
    }
    names.forEach((a, j) => {
      assert.ok(a.x >= 8 && a.y >= 0 && a.y + 42 <= 700, where + a.name + " is out of the picture");
      assert.ok(a.x + a.w <= w - 31 || a.x === 8, where + a.name + " is too far right");
      if (!a.inside) for (const b of blocks) assert.ok(a.x >= b.x + b.w || a.x + a.w <= b.x || a.y + 42 <= b.y, where + a.name + " stands on " + b.p.name);
      for (const b of names.slice(j + 1)) assert.ok(a.x >= b.x + b.w || a.x + a.w <= b.x || a.y >= b.y + 42 || a.y + 42 <= b.y, where + a.name + " and " + b.name);
      const l = a.lead; // the line down to its block
      if (l) for (const b of names) assert.ok(a === b || l.x >= b.x + b.w || l.x + l.w <= b.x || l.y >= b.y + 42 || l.y + l.h <= b.y, where + "the line of " + a.name + " runs through " + b.name);
      assert.doesNotMatch(a.name, /undefined/);
    });
  }
});

test("words about pages", () => {
  assert.deepEqual([0, 0.0000421, 0.0005, 0.0042, 0.0349, 0.994, 0.9951, 9.99, 12.34, 104].map((j) => E.joules(j)), ["0.0 mJ", "0.042 mJ", "0.50 mJ", "4.2 mJ", "35 mJ", "994 mJ", "1.00 J", "9.99 J", "12.3 J", "104 J"]);
  assert.deepEqual([E.joules(0.112, true), E.joules(1.05, true)], ["112 millijoules", "1.05 joules"]);
  assert.deepEqual([0, 0.0167, 0.5, 0.97, 1, 6.04, 9.94, 9.96, 3475.5].map(E.often), ["0", "0.017", "0.5", "1", "1", "6", "9.9", "10", "3,476"]);
  assert.equal(E.sum({ each: 0.035, rate: 6, w: 0.21 }), "35 mJ × 6 a second = 0.21 W");

  const d = E.read(web({ comm: "caddy", pages: [["a.example", "/", 90, 0.9], ["a.example", "/cart", 60, 42, "POST"], ["a.example", "/old", 0, 1], ["a.example", "/rare", 1, 0.02]] }));
  const say = (route, past) => { const t = E.words(Object.assign(d, { page: E.chosen(d.sites, route) }), route, past); return t.title.join("|") + ": " + t.sub; };
  assert.equal(say({}), "POST a.example|/cart uses about 4.2 of 15.6 watts: it was asked for 6 times a second. One request costs about 700 millijoules, as much as 70 visits to the start page.");
  assert.equal(say({ of: "a.example", path: "GET /" }, {}), "a.example|/ used about 0.09 of 15.6 watts: it was asked for 9 times a second. One request cost about 10 millijoules.");
  assert.equal(say({ of: "a.example", path: "GET /old" }), "a.example|/old uses about 0.10 of 15.6 watts: nobody asked for it, but an earlier request still ran.");
  assert.match(say({ of: "a.example", path: "GET /rare" }), /it was asked for once\. One request costs about 20 millijoules\.$/);
  assert.equal(say({ site: "a.example", path: "POST /a b" }), "POST a.example|/a b was not asked for: people asked for other pages.");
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
  // A list picks its value among its choices, as a browser does it.
  class Select extends Node {
    get options() { return this.kids.map((o) => ({ value: o.attrs.value === undefined ? o.kids.map((t) => t.data).join("") : o.attrs.value })); }
    get value() { return this.at === undefined ? (this.options[0] || { value: "" }).value : (this.options[this.at] || { value: "" }).value; }
    set value(v) { this.at = this.options.findIndex((o) => o.value === v); }
  }
  class Option extends Node {
    get value() { return this.attrs.value === undefined ? this.kids.map((t) => t.data).join("") : this.attrs.value; }
    set value(v) { this.attrs.value = v; }
  }
  document.createElement = (n) => (n === "select" ? new Select(1, n) : n === "option" ? new Option(1, n) : new Node(1, n));
  const choice = (value) => [h("select", { value: value }, h("option", { value: "" }, "All"), h("option", { value: "a" }, "Only a"))];
  for (const value of ["", "", "a", ""]) {
    patch(box, choice(value));
    assert.equal(box.kids[0].options[box.kids[0].at || 0].value, value, "a list shows the choice " + JSON.stringify(value));
  }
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
  P.label(0, 0, 110, 40, { name: "runtime.mapassign_faststr", value: "0.63", title: "runtime.mapassign_faststr" });
  const long = P.texts[4];
  assert.deepEqual([long.kids[0].kids[0].kids[0], long.attrs.title], ["…mapassign_faststr", "runtime.mapassign_faststr"], "the end of a long name says more than its beginning");
  P.label(0, 0, 60, 40, { name: "work that the kernel does", value: "1" }).label(0, 0, 60, 40, { name: "python3.12 [kernel]", value: "1" });
  assert.deepEqual([5, 6].map((i) => P.texts[i].kids[0].kids[0].kids[0]), ["work that the kernel does", "python3.12 [kernel]"], "only names of functions");
  assert.ok(widthOf("mm", 10) > 0);
  assert.equal(P.node({ title: "t" }).kids[0].tag, "svg");
  assert.equal(new Picture(9, 9).line([[0, 1], [2, 3], null, [4, 5], [6, 7]]).shapes[0].d, "M0 1L2 3M4 5L6 7", "a line with a gap");
});

// --- app.js ---

// Node is as much of an element, or of a text, as view.js and app.js need.
class Node {
  constructor(tag) { Object.assign(this, { localName: tag, nodeType: tag ? 1 : 3, childNodes: [], dataset: {}, classList: { toggle() {} } }); }
  get firstChild() { return this.childNodes[0]; }
  get nextSibling() { return this.parent.childNodes[this.parent.childNodes.indexOf(this) + 1]; }
  get text() { return this.data || this.childNodes.map((k) => k.text).filter(Boolean).join(" "); }
  get all() { return [this, ...this.childNodes.flatMap((k) => k.all)]; }
  remove() { if (this.parent) this.parent.childNodes.splice(this.parent.childNodes.indexOf(this), 1); }
  insertBefore(node, at) {
    node.remove();
    this.childNodes.splice(at ? this.childNodes.indexOf(at) : this.childNodes.length, 0, node);
    node.parent = this;
  }
  getBoundingClientRect() { return { top: 100 }; }
  setAttribute() {}
  removeAttribute() {}
}

// A page is drawn again every second. What has the keyboard focus, is selected or scrolled has
// to be the same element afterwards, or the focus is lost.
async function drawnAgain() {
  const read = (name) => fs.readFileSync(path.join(__dirname, "static", name), "utf8"), nothing = () => {};
  const ids = {}, health = { status: "ok", node: "campus-1", keep: 300, interval_ms: 1000 };
  for (const [, id] of read("index.html").matchAll(/ id="(\w+)"/g)) ids[id] = new Node("div");
  let round = 0, tick;
  const page = { every: 0.1, load: async () => ++round, draw: (d) => ({ title: "Round " + d, sub: "Sub", body: () => [EcoView.h("p", null, "Body " + d), EcoView.h("a", { href: "#now" }, "Link"), EcoView.h("input", { value: "10" }), EcoView.h("input", { value: "20" })] }) };
  const browser = vm.createContext({
    EcoLogic: L, EcoFlow: F, EcoWords: W, EcoPages: { now: page }, location: { hash: "#now" }, innerHeight: 800, scrollY: 0, addEventListener: nothing, setInterval: (fn) => { tick = fn; },
    fetch: async (url) => { assert.ok(url.startsWith("/api/v1/"), "no On Campus here"); return { ok: true, json: async () => health }; },
    document: { getElementById: (id) => ids[id], createElement: (tag) => new Node(tag), createTextNode: (text) => Object.assign(new Node(), { data: text }), addEventListener: nothing, body: new Node("body"), documentElement: Object.assign(new Node("html"), { clientWidth: 1280 }) },
  });
  browser.window = browser;
  for (const name of ["view.js", "app.js"]) vm.runInContext(read(name), browser, { filename: name });
  const settled = () => new Promise(setImmediate), everything = () => [ids.top, ids.words, ids.body].flatMap((e) => e.all);
  await settled();
  const before = everything(), [left, busy] = ids.body.childNodes.slice(-2);
  assert.deepEqual([left.value, busy.value], ["10", "20"]);
  left.value = busy.value = "typed";
  browser.document.activeElement = busy;
  assert.equal(ids.words.text + " " + ids.body.text, "Round 1 Sub Body 1 Link");
  tick();
  await settled();
  assert.equal(ids.words.text + " " + ids.body.text, "Round 2 Sub Body 2 Link");
  assert.ok(everything().length === before.length && everything().every((e, i) => e === before[i]), "drawing the page again made its elements anew");
  assert.deepEqual([left.value, busy.value], ["10", "typed"], "only the field that somebody is in keeps what was typed");
  n++;
}

drawnAgain().then(() => console.log("logic_test.js: " + n + " tests ok"), (e) => {
  console.error("FAIL a page that is drawn again: " + e.message);
  process.exit(1);
});
