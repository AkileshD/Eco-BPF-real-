// node staffroom_logic_test.js: checks static/staffroom/logic.js (run by
// TestStaffRoomLogicJS).
"use strict";
const assert = require("assert");
const SR = require("./static/staffroom/logic.js");

let n = 0;
function test(name, fn) { fn(); n++; }

test("formatting", function () {
  assert.strictEqual(SR.fmtW(null), "—");
  assert.strictEqual(SR.fmtW(0), "0 W");
  assert.strictEqual(SR.fmtW(12.345), "12.3 W");
  assert.strictEqual(SR.fmtW(2.5), "2.50 W");
  assert.strictEqual(SR.fmtW(0.0123), "12.3 mW");
  assert.strictEqual(SR.fmtJ(0), "—");
  assert.strictEqual(SR.fmtJ(0.0042), "4.20 mJ");
  assert.strictEqual(SR.fmtJ(3e-6), "3.00 µJ");
  assert.strictEqual(SR.fmtMs(null), "—");
  assert.strictEqual(SR.fmtMs(0.25), "250 µs");
  assert.strictEqual(SR.fmtMs(4.56), "4.6 ms");
  assert.strictEqual(SR.fmtMs(1500), "1.50 s");
  assert.strictEqual(SR.fmtRate(152.4), "152/s");
  assert.strictEqual(SR.fmtRate(2.25), "2.3/s");
  assert.strictEqual(SR.fmtInt(50000), "50,000");
});

test("switch marks", function () {
  assert.deepStrictEqual(SR.changes(undefined), []);
  assert.deepStrictEqual(SR.changes(["a", "a", "b", "b", "a"]), [2, 4]);
  assert.deepStrictEqual(SR.changes([null, "a", null, "b"]), [3]);
});

test("scenario title", function () {
  assert.strictEqual(SR.scenarioTitle(null), "");
  assert.strictEqual(SR.scenarioTitle({ about: "Busy.", users: 48, busiest: "login", rate: 0 }),
    "Busy. (48 users, mostly logins, no rate limit)");
  assert.strictEqual(SR.scenarioTitle({ about: "Calm.", users: 2, busiest: "search", rate: 5 }),
    "Calm. (2 users, mostly searches)");
});

test("labels", function () {
  assert.strictEqual(SR.chipLabel("Energy-redundant (all cores)"), "All cores");
  assert.strictEqual(SR.chipLabel("Naive"), "Naive");
  assert.strictEqual(SR.shortFunc("github.com/x/demo/app/search.rankNaive"), "search.rankNaive");
  assert.strictEqual(SR.kind("redundant").label, "Energy-redundant");
  assert.strictEqual(SR.kind("nope").label, "Baseline");
  assert.strictEqual(SR.noun("attendance"), "check-in");
  assert.strictEqual(SR.noun("x"), "request");
  assert.strictEqual(SR.cap("searches"), "Searches");
  assert.strictEqual(SR.cap(""), "");
  assert.strictEqual(SR.nouns("search"), "searches");
  assert.strictEqual(SR.nouns("attendance"), "check-ins");
  assert.strictEqual(SR.seen({ app_w: 0, slots: {} }), null);
  assert.strictEqual(SR.seen(null), null);
  assert.strictEqual(SR.seen({ app_w: 2 }).app_w, 2);
  assert.deepStrictEqual(SR.parsePair("search:naive:cached"), { slot: "search", a: "naive", b: "cached" });
  assert.strictEqual(SR.parsePair(""), null);
});

test("rates", function () {
  const a = { t: 1000, hot: { search: { requests: 10, busy_ms: 50 }, report: { requests: 4, busy_ms: 0 } }, cpu_s: 2 };
  const b = { t: 3000, hot: { search: { requests: 30, busy_ms: 150 }, report: { requests: 4, busy_ms: 0 } }, cpu_s: 5 };
  const r = SR.rates(a, b);
  assert.strictEqual(r.endpoints.search.reqPerSec, 10);
  assert.strictEqual(r.endpoints.search.msPerReq, 5);
  assert.strictEqual(r.endpoints.report.reqPerSec, 0);
  assert.strictEqual(r.endpoints.report.msPerReq, null);
  assert.strictEqual(r.cores, 1.5);
  assert.deepStrictEqual(SR.rates(null, b), { endpoints: {}, cores: null });
  // A counter that went down (restart) is skipped; unknown CPU gives null.
  const c = { t: 4000, hot: { search: { requests: 1, busy_ms: 1 } }, cpu_s: -1 };
  assert.deepStrictEqual(SR.rates(b, c), { endpoints: {}, cores: null });
});

test("history and sparkline", function () {
  let h = null;
  for (let i = 0; i < 5; i++) h = SR.push(h, i, 3);
  assert.deepStrictEqual(h, [2, 3, 4]);
  assert.strictEqual(SR.sparkPath([0, 2, null, 4], 30, 10), "M0.0 9.0 L10.0 5.0 L30.0 1.0");
  assert.strictEqual(SR.sparkPath([], 30, 10), "");
});

test("race", function () {
  const last = {
    winner: "Optimized", saving_pct: 74.6, note: "",
    phases: [
      { variant: { label: "Naive" }, ms_per_request: 4.2, j_per_request: 0.02 },
      { variant: { label: "Optimized" }, ms_per_request: 0.3, j_per_request: 0.005 },
    ],
  };
  assert.strictEqual(SR.verdict(last, "search"),
    "Optimized used 75% less energy per search than Naive, and answered faster (300 µs vs 4.2 ms).");
  last.phases[1].ms_per_request = 9;
  assert.ok(SR.verdict(last, "search").includes("but answered slower (9.0 ms vs 4.2 ms)"));
  assert.strictEqual(SR.verdict({ winner: "", phases: [] }, "search"), null);

  assert.strictEqual(SR.stageText({ running: false }), "");
  assert.strictEqual(SR.stageText({ running: true, phase: 2, variant: "Cached", stage: "measuring", left_s: 4.2 }),
    "Round 2 of 2: Cached measuring · 5 s left");
  assert.deepStrictEqual(SR.raceProgress({ running: true, phase: 1, stage: "settling", left_s: 2 }, 4, 16), { a: 0.1, b: 0 });
  assert.deepStrictEqual(SR.raceProgress({ running: true, phase: 2, stage: "measuring", left_s: 8 }, 4, 16), { a: 1, b: 0.6 });
  assert.deepStrictEqual(SR.raceProgress({ running: true, phase: 2, stage: "waiting for EcoBPF", left_s: 0 }, 4, 16), { a: 1, b: 1 });
});

test("mix share", function () {
  assert.deepStrictEqual(SR.mixShare({ a: 1, b: 3 }), { a: 25, b: 75 });
  assert.deepStrictEqual(SR.mixShare({ a: 0 }), { a: 0 });
});

console.log("staffroom logic: " + n + " groups ok");
