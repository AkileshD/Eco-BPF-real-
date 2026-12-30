// node staffroom_logic_test.js: checks static/staffroom/logic.js (run by
// TestStaffRoomLogicJS).
"use strict";
const assert = require("assert");
const SR = require("./static/staffroom/logic.js");
const eq = assert.strictEqual, same = assert.deepStrictEqual;

let n = 0;
function test(name, fn) { try { fn(); n++; } catch (e) { e.message = name + ": " + e.message; throw e; } }

// The features as the server sends them, only smaller.
const V = {
  naive: { name: "naive", label: "Naive", kind: "baseline", about: "Scores every note on its own." },
  optimized: { name: "optimized", label: "Optimized", kind: "efficient", about: "One pass with an index." },
  cached: { name: "cached", label: "Cached", kind: "efficient", about: "Keeps the last answers." },
  allcores: { name: "allcores", label: "Energy-redundant (all cores)", kind: "redundant", about: "Cached, plus the same search on every core." },
  standard: { name: "standard", label: "Standard", kind: "baseline", about: "Checks once." },
  everycore: { name: "everycore", label: "Energy-redundant (every core)", kind: "redundant", about: "Standard, plus the same check on every core." },
};
const search = function (active) { return { name: "search", label: "Search ranking", endpoint: "search", active: V[active], variants: [V.naive, V.optimized, V.cached, V.allcores] }; };
const login = function (active) { return { name: "login", label: "Login check", endpoint: "login", active: V[active], variants: [V.standard, V.everycore] }; };
const race = function (winner, pct, phases) { return { slot: "search", winner: winner, saving_pct: pct, note: "", phases: phases }; };
const lap = function (v, ms, j) { return { variant: V[v], ms_per_request: ms, j_per_request: j }; };

test("numbers", function () {
  same([null, 0, 0.001, 0.24, 0.996, 6.24].map(SR.watts), ["–", "0.00", "0.01", "0.24", "1.0", "6.2"]);
  same([null, 0.25, 3.04, 9.96, 212.4].map(SR.millis), ["–", "0.25", "3.0", "10", "212"]);
  same([null, 0, 2.25, 152.4].map(SR.rate), ["–", "0.0", "2.3", "152"]);
  same([0, 0.0042, 3e-6, 0.4, 12].map(SR.joules), ["–", "4.2 mJ", "3.0 µJ", "400 mJ", "12.0 J"]);
  eq(SR.int(50000), "50,000");
  eq(SR.count(1, "core") + ", " + SR.count(8, "core"), "1 core, 8 cores");
});

test("names", function () {
  eq(SR.version("Energy-redundant (all cores)"), "All cores");
  eq(SR.version("Naive"), "Naive");
  eq(SR.shortFunc("github.com/x/demo/app/search.rankNaive"), "search.rankNaive");
  eq(SR.noun("attendance") + ", " + SR.noun("x"), "check-in, request");
  eq(SR.nouns("search") + ", " + SR.nouns("attendance"), "searches, check-ins");
});

test("what the watts are", function () {
  eq(SR.eco({ ok: true, text: "EcoBPF ok: rapl energy, cycles sampling" }), "EcoBPF is reading, watts are estimates");
  eq(SR.eco({ ok: true, text: "EcoBPF ok: mock energy, cpu-clock sampling" }), "EcoBPF makes up its watts (mock)");
  eq(SR.eco({ ok: false, text: "EcoBPF not running" }), "EcoBPF does not run, so there are no watts");
  const st = { cores: 8, energy: { ok: true }, live_energy: { app_w: 9.24 } };
  eq(SR.whole(st, null), "Waiting for the first reading.");
  eq(SR.whole(st, 3.44), "It keeps 3.4 of 8 cores busy and uses about 9.2\u00a0W.");
  assert.ok(SR.whole(st, 0.04).startsWith("It keeps 0.04 of 8 cores busy"));
  st.live_energy.app_w = 0;
  assert.ok(SR.whole(st, 1).endsWith("EcoBPF has not seen it at work, so there are no watts."));
  st.energy.ok = false;
  assert.ok(SR.whole(st, 1).endsWith("start EcoBPF: sudo ecobpf serve"));
  // No samples of On Campus: nobody knows, which is not 0 W.
  eq(SR.seen({ app_w: 0, slots: {} }), null);
  eq(SR.seen(null), null);
  eq(SR.seen({ app_w: 2 }).app_w, 2);
});

test("rates", function () {
  const a = { t: 1000, hot: { search: { requests: 10, busy_ms: 50 }, report: { requests: 4, busy_ms: 0 } }, cpu_s: 2 };
  const b = { t: 3000, hot: { search: { requests: 30, busy_ms: 150 }, report: { requests: 4, busy_ms: 0 } }, cpu_s: 5 };
  const r = SR.rates(a, b);
  same(r.endpoints, { search: { reqPerSec: 10, msPerReq: 5 }, report: { reqPerSec: 0, msPerReq: null } });
  eq(r.cores, 1.5);
  same(SR.rates(null, b), { endpoints: {}, cores: null });
  // A counter that went down (restart) is skipped; unknown CPU gives null.
  const c = { t: 4000, hot: { search: { requests: 1, busy_ms: 1 } }, cpu_s: -1 };
  same(SR.rates(b, c), { endpoints: {}, cores: null });
});

test("a better version", function () {
  eq(SR.better(search("optimized")), null);
  eq(SR.better(search("naive")).name, "optimized");
  eq(SR.better(search("allcores")).name, "cached"); // the one it is built on
  eq(SR.better(login("everycore")).name, "standard");
  eq(SR.better(login("standard")), null); // nothing better is known
});

test("headline", function () {
  const st = { slots: [login("standard"), search("naive")], live_energy: null, compare: {} };
  same(SR.headline(st), { hot: "search", title: "Search ranking runs Naive, Optimized does the same with less work", sub: "Pick another version, and the next request uses it." });
  // A race of the version in use gives a number; one between two others doesn't.
  st.compare.last = race("Optimized", 91.9, [lap("naive", 14, 0.035), lap("optimized", 2, 0.003)]);
  eq(SR.headline(st).title, "Search ranking runs Naive, Optimized needs 92% less energy");
  st.slots[1] = search("allcores");
  eq(SR.headline(st).title, "Search ranking runs All cores, Cached does the same with less work");
  // Of two, the one that uses more; without watts, the one with work that nobody needs.
  st.slots = [search("naive"), login("everycore")];
  eq(SR.headline(st).hot, "login");
  st.live_energy = { app_w: 8, slots: { search: 6, login: 1 } };
  eq(SR.headline(st).hot, "search");
  st.slots = [search("cached"), login("standard")];
  eq(SR.headline(st).title, "Every feature runs its best version");
  eq(SR.headline(st).hot, "");
});

test("lanes", function () {
  const now = Date.parse("2026-12-26T12:05:00Z");
  same(SR.lane(["2026-12-26T11:59:00Z", "2026-12-26T12:02:30Z", "2026-12-26T12:05:00Z"], [0, 2, 6], now, 300, 90, 13), [[0, 90], [150, 64], [300, 12]]);
  eq(SR.highest({ search: [0, 6.5], login: [1] }), 6.5);
  eq(SR.highest({}), 0);
});

test("race", function () {
  const last = race("Optimized", 74.6, [lap("naive", 4.2, 0.02), lap("optimized", 0.3, 0.005)]);
  eq(SR.verdict(last, "search"), "Optimized needed 75% less energy per search than Naive: 5.0 mJ instead of 20.0 mJ. It also answered faster, in 0.30 instead of 4.2 milliseconds.");
  last.phases[1].ms_per_request = 9;
  assert.ok(SR.verdict(last, "search").endsWith("But it answered slower, in 9.0 instead of 4.2 milliseconds."));
  last.phases[1].ms_per_request = 0;
  assert.ok(SR.verdict(last, "search").endsWith("5.0 mJ instead of 20.0 mJ."));
  last.phases[1].at_most = true; // no sample hit it
  eq(SR.verdict(last, "search"), "Optimized needed at least 74% less energy per search than Naive: less than 5.0 mJ instead of 20.0 mJ.");
  eq(SR.verdict(race("", 0, [lap("naive", 4, 0), lap("cached", 4, 0)]), "search"), "No result: EcoBPF saw none of these functions at work.");
  eq(SR.verdict(Object.assign(race("", 0, [lap("naive", 4, 0.02), lap("cached", 4, 0)]), { note: "No samples of the second one." }), "search"), "No samples of the second one.");

  const at = function (phase, stage, left) { return { running: true, phase: phase, variant: "Energy-redundant (all cores)", stage: stage, left_s: left }; };
  eq(SR.racing({ running: true, phase: 0 }).title, "The race starts");
  same(SR.racing(at(1, "settling", 1)), { title: "All cores warms up, 1 second left", sub: "Round 1 of 2. Versions switch by themselves until the race ends." });
  eq(SR.racing(at(2, "measuring", 4.2)).title, "All cores runs, 5 seconds left");
  eq(SR.racing(at(2, "waiting for EcoBPF", 0)).title, "All cores is done, waiting for EcoBPF");
  eq(SR.rivals("search:naive:allcores", [login("standard"), search("naive")]), "Search ranking: Naive against All cores");
  eq(SR.rivals("", []), "");
  eq(SR.broken("context canceled") + " " + SR.broken("no such version"), "The last race was stopped. The last race stopped: no such version.");
  same(SR.progress({ running: false }, 4, 16), { a: 0, b: 0 });
  same(SR.progress(at(1, "settling", 2), 4, 16), { a: 0.1, b: 0 });
  same(SR.progress(at(2, "measuring", 8), 4, 16), { a: 1, b: 0.6 });
  same(SR.progress(at(2, "waiting for EcoBPF", 0), 4, 16), { a: 1, b: 1 });
});

test("traffic", function () {
  same(SR.mixShare({ a: 1, b: 3 }), { a: 25, b: 75 });
  same(SR.mixShare({ a: 0 }), { a: 0 });
  const st = { traffic: { running: false, users: 1, req_per_s: 0, errors: 0 }, scenario: "", scenarios: [{ name: "quiet", label: "Quiet night", about: "A few students." }] };
  eq(SR.traffic(st).title, "Nobody asks for anything right now");
  st.traffic = { running: true, users: 1, req_per_s: 151.6, errors: 1 };
  same(SR.traffic(st), { title: "Your own mix sends 152 requests a second", sub: "Set by hand. 1 visitor at the same time, 1 error so far." });
  st.scenario = "quiet"; st.traffic.users = 24; st.traffic.errors = 0;
  same(SR.traffic(st), { title: "Quiet night sends 152 requests a second", sub: "A few students. 24 visitors at the same time, no errors so far." });
});

console.log("ok: " + n + " groups");
