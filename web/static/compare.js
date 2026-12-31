// compare.js: the thinking behind the page Compare: which two times, what a race says, and
// which commit made requests more expensive. No page and no network here; web/logic_test.js
// tests it.
(function (root) {
  "use strict";
  const node = typeof module !== "undefined" && module.exports;
  const F = root.EcoFlow || require("./flow.js"), W = root.EcoWords || require("./words.js"), L = root.EcoLogic || require("./logic.js");

  // mj writes millijoules: three digits are enough.
  function mj(x) {
    return x >= 99.95 ? x.toFixed(0) : x >= 0.995 ? x.toFixed(1) : x.toFixed(2);
  }

  // limit writes the most that something can have used, shorter over a narrow bar.
  function limit(x, narrow) {
    return "<\u200a" + (!narrow ? mj(x) : x < 9.95 ? (Math.ceil(10 * x) / 10).toFixed(1) : Math.ceil(x));
  }

  const middle = function (list) {
    const s = list.slice().sort(function (a, b) { return a - b; }), n = s.length;
    return n % 2 ? s[(n - 1) / 2] : (s[n / 2 - 1] + s[n / 2]) / 2;
  };

  // --- Two times ---

  // ranges picks the two times: those in the address, or the minute before and after a moment
  // (t in the address, or the last clear change), or the first and the last minute there is.
  // A little is left out around the moment, where one level goes over into the other.
  function ranges(route, past, times, watts) {
    if (route.a && route.b) return { a: route.a, b: route.b };
    if (past) return { a: [past.from - 600000, past.from - 600000 + (past.to - past.from)], b: [past.from, past.to] };
    const n = times.length, first = times[0], last = times[n - 1];
    if (n < 6) return null;
    const found = route.t ? { t: 1000 * route.t } : F.change(times, watts);
    if (found && found.t < last - 4000 && (found.t > first + 4000 || route.t)) {
      const near = Math.min(4000, (last - found.t) / 4);
      return { a: [found.t - 64000, found.t - 4000], b: [found.t + near, Math.min(last, found.t + near + 60000)] };
    }
    const long = Math.min(60000, (last - first) / 3);
    return { a: [first, first + long], b: [last - long, last] };
  }

  // lastTime is the last moment at which the clock showed "15:48" or "15:48:10".
  function lastTime(text, now) {
    const m = /^\s*([01]?\d|2[0-3]):([0-5]\d)(?::([0-5]\d))?\s*$/.exec(text);
    if (!m) return null;
    const d = new Date(now);
    d.setHours(+m[1], +m[2], +(m[3] || 0), 0);
    if (d.getTime() > now) d.setDate(d.getDate() - 1);
    return d.getTime();
  }

  // timesWords says what changed between two times, and what it is.
  function timesWords(d, oc) {
    const f = d.flows, watts = f[1].total - f[0].total, when = W.clock(d.b[0], d.b[1] - d.b[0] < 60000);
    if (!f[0].intervals || !f[1].intervals) return { title: "Nothing was read " + (f[0].intervals ? "after " : "before ") + "that is still there", sub: "The agent keeps the last minutes in its memory, and older ones only with a history." };
    if (Math.abs(watts) < 0.03 * Math.max(f[0].total, f[1].total)) return { title: "Both times need about the same", sub: W.watts(f[0].total) + " watts before and " + W.watts(f[1].total) + " after." };
    if (Math.abs(watts) < F.both(f[0].swing, f[1].swing)) return { title: "No clear change since " + when, sub: W.watts(f[0].total) + " watts before and " + W.watts(f[1].total) + " after, but the power goes up and down by more than that anyway. Longer times say more." };
    const title = "Since " + when + " this processor draws " + W.watts(Math.abs(watts)) + " watts " + (watts > 0 ? "more" : "less");
    const t = d.top;
    if (!t) return { title: title, sub: "No program ran in either time, so none of them explains it." };
    if (F.byChance(t)) return { title: title, sub: "No single part changed by more than chance can explain. Longer times show smaller changes." };
    const change = t.after - t.before, share = change / watts, name = t.step.kind === "program" ? W.program(t.program, oc) : W.step(t.step, oc);
    const how = share > 1.15 ? "The biggest part is " + name : share > 0.85 ? "All of it is " + name : share > 0.5 ? "Most of it is " + name : "Many things changed a little, the most in " + name;
    return { title: title, sub: how + ". It went from " + W.watts(t.before) + " to about " + W.watts(t.after) + " watts" + (share > 0.85 && share < 1.15 ? ", everything else stayed as it was." : ".") };
  }

  // --- Races ---

  // side is one version in a race: its runs in millijoules per request.
  function side(name, runs, ms, about) {
    return { name: name, runs: runs, mid: middle(runs), low: Math.min.apply(null, runs), high: Math.max.apply(null, runs), ms: ms, about: about || "" };
  }

  // ENOUGH runs of each version can show that a difference is no accident. All runs of one
  // version lie below all of the other by chance in one of 3 races with 2 runs each, of 10 with
  // 3, and of 35 with 4 (internal/lab has the same rule).
  const ENOUGH = 4;

  // finished puts the more expensive version first and says how much less the other one needs.
  function finished(r) {
    if (r.b.mid > r.a.mid) {
      const a = r.a;
      r.a = r.b;
      r.b = a;
    }
    r.pct = L.less(r.a.mid > 0 ? 100 * (1 - r.b.mid / r.a.mid) : 0, r.b.limit);
    r.apart = r.b.high < r.a.low;
    return r;
  }

  // campusRace is the last race of On Campus. null without one, or if too few samples hit the
  // two versions. What no sample hit has a limit, the most that it can have used: a whole
  // version, or only one of its runs.
  function campusRace(oc) {
    const last = oc && oc.compare && oc.compare.last;
    if (!last || last.phases.length !== 2 || !last.phases.every(function (p) { return p.have_energy && p.j_per_request > 0; })) return null;
    if (!last.winner && last.phases.some(function (p) { return p.at_most; })) return null;
    const s = last.phases.map(function (p) {
      const runs = p.runs || [p]; // On Campus had only one run before 2026-12-31
      const x = side(p.variant.label, runs.map(function (r) { return 1000 * r.j_per_request; }), p.ms_per_request, p.variant.about);
      x.mid = 1000 * p.j_per_request; // all runs together, as the Staff Room says it
      x.unseen = runs.map(function (r) { return !!r.at_most; });
      if (x.unseen.includes(true)) x.low = 0;
      x.limit = p.at_most;
      x.func = [p.variant.func].concat(p.variant.helpers || []);
      return x;
    });
    return finished({ a: s[0], b: s[1], what: last.slot_label, when: Date.parse(last.finished), from: "On Campus" });
  }

  const inside = function (name) { return name.replace(/^The /, "the "); }; // a name in the middle of a sentence

  function raceWords(r) {
    if (!r) return { title: "Which version needs less energy?", sub: "A race sends two versions the same requests and compares their energy." };
    const runs = r.a.runs.length, both = " " + inside(r.a.name) + " and " + inside(r.b.name);
    return { title: runs > 1 && !r.apart ? "No clear winner between" + both : r.pct < 1 ? r.a.name + " and " + inside(r.b.name) + " need the same energy" : r.b.name + " needs " + (r.b.limit ? "at least " : "") + r.pct + "% less energy for the same request",
      sub: "Millijoules per request" + (r.what ? " in " + r.what : "") + ", " + (runs > 1 ? "every bar is one run, the two versions took turns" : "one run for each version") + (r.when ? ", " + W.at(r.when, Date.now()) : "") + "." + (r.mock ? " The watts were made up (mock)." : "") };
  }

  // chance says whether the gap between two versions can be an accident.
  function chance(r) {
    const n = r.a.runs.length, a = inside(r.a.name), b = inside(r.b.name);
    if (!r.apart && n > 1) return "Maybe. Some runs of " + b + " need more than some of " + a;
    if (n < ENOUGH) return W.number(n) + (n === 1 ? " run" : " runs") + " each can't tell. Race them again with " + ENOUGH + " runs each: if the gap stays, it is real";
    return "No. The worst run of " + b + " is below the best of " + a;
  }

  // raceLines answers the questions that a race leaves open. functions are the watts now.
  function raceLines(r, functions) {
    const out = [{ q: "Is it chance?", a: chance(r) }];
    if (r.b.limit) out.push({ q: "How little?", a: "No sample hit " + inside(r.b.name) + " in the whole race. " + (r.b.runs.length > 1 ? "Each bar is" : "Its bar is") + " the most that it can have used" });
    if (r.b.about) out.push({ q: "What is different?", a: r.b.about });
    if (r.same === false) out.push({ q: "Same answers?", a: "No: " + (r.differs || "a page differs") + ". Then the energy can't be compared" });
    if (r.a.ms > 0 && r.b.ms > 0) out.push({ q: "Slower?", a: (r.b.ms <= 1.05 * r.a.ms ? "No: " : "Yes: ") + time(r.b.ms) + " instead of " + time(r.a.ms) + " for each request" });
    const now = r.a.func ? F.sum(functions.filter(function (f) { return r.a.func.includes(f.name); }), function (f) { return f.w; }) : 0;
    if (now > 0) out.push({ q: "Worth it here?", a: "About " + W.watts(now * r.pct / 100) + " W less at the current load, a prediction" });
    return out;
  }

  const time = function (ms) { return ms < 1 ? Math.round(1000 * ms) + " microseconds" : (ms < 10 ? ms.toFixed(1) : ms.toFixed(0)) + " milliseconds"; };

  // --- Files ---

  // readFile understands the results of ecobpf-lab -json and scripts/blame.py, and keeps the
  // little that the page shows.
  function readFile(text) {
    let f;
    try {
      f = JSON.parse(text);
    } catch (e) {
      return { problem: "This is no JSON file." };
    }
    if (f && f.runs && Array.isArray(f.runs.original) && f.runs.original.length && Array.isArray(f.runs.patched) && f.runs.patched.length) {
      const s = function (name, list, about) { return side(name, list.map(function (x) { return 1000 * x.j_per_request; }), middle(list.map(function (x) { return x.ms_mean; })), about); };
      return { key: "ecobpf.lab", data: finished({ name: "this race", a: s("The original", f.runs.original), b: s("The patch", f.runs.patched, "The patch changes " + (f.changed || []).join(", ")), from: "ecobpf-lab", same: f.same_answers, differs: f.differs, mock: f.source === "mock" }) };
    }
    if (f && Array.isArray(f.answer) && f.commits) return { key: "ecobpf.blame", data: commits(f) };
    if (f && f.diffs) return { problem: "This file has no answer in it: it is from an older scripts/blame.py." };
    return { problem: "This is no result of ecobpf-lab or scripts/blame.py." };
  }

  function opened(text) {
    try {
      return text ? JSON.parse(text) : null;
    } catch (e) {
      return null;
    }
  }

  // commits prepares the list for the page: how much a request needs in each version, and how
  // much of that is grey (as before) and yellow (added by a commit and never taken back).
  function commits(f) {
    let before = null, runs = 0;
    const list = f.answer.map(function (c, i) {
      const out = { commit: c.commit, subject: c.subject, what: c.what, mid: 0, low: 0, high: 0, grey: 0, change: "" };
      const next = f.answer.slice(i).find(function (x) { return x.before; }), all = c.after || (c.what === "start" && next ? next.before : null);
      if (!all) return out;
      const values = all.map(function (x) { return 1000 * x; });
      runs = Math.max(runs, values.length);
      Object.assign(out, { mid: middle(values), low: Math.min.apply(null, values), high: Math.max.apply(null, values) });
      const old = c.before ? 1000 * middle(c.before) : 0;
      if (old > 0 && (c.what === "MORE" || c.what === "less")) out.change = out.mid > old ? "+" + Math.round(100 * (out.mid / old - 1)) + "%" : "−" + L.less(100 * (1 - out.mid / old)) + "%";
      if (c.what === "MORE" && before === null) before = old;
      if (before !== null && out.mid <= 1.05 * before) before = null; // it was taken back
      out.grey = before === null ? out.mid : Math.min(out.mid, before);
      return out;
    });
    const more = f.answer.filter(function (c) { return c.what === "MORE"; }), size = function (c) { return middle(c.after) / (middle(c.before) || 1); };
    const worst = more.sort(function (a, b) { return size(b) - size(a); })[0] || null;
    return { name: "this file", commits: list, more: more.length, runs: runs, still: before !== null, mock: !!f.agent && f.agent.source === "mock",
      worst: worst && { commit: worst.commit, subject: worst.subject, pct: Math.round(100 * (size(worst) - 1)), functions: worst.functions.slice(0, 5) } };
  }

  function commitWords(log) {
    if (!log) return { title: "Which commit made it more expensive?", sub: "scripts/blame.py runs every version with the same requests and compares their energy." };
    const mock = log.mock ? " The watts were made up (mock)." : "";
    if (!log.more) return { title: "No commit made requests more expensive", sub: "Every version answered the same requests." + mock };
    const w = log.worst, f = w.functions[0];
    return { title: log.more === 1 ? "One commit made every request " + w.pct + "% more expensive" : W.number(log.more) + " commits made requests more expensive, the worst by " + w.pct + "%",
      sub: (f ? "The energy goes into " + W.fn(f.function) + (f.caller ? ", called by " + W.fn(f.caller) : "") + ". " : "") + (log.still ? "Every version since then still pays for it." : "A later commit took it back.") + mock };
  }

  const C = { mj, limit, middle, ranges, lastTime, timesWords, campusRace, raceWords, raceLines, readFile, opened, commitWords };
  if (node) module.exports = C;
  else root.EcoCompare = C;
})(typeof window !== "undefined" ? window : globalThis);
