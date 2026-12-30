// flow.js: follows the energy through the programs, for the pictures (S47). It turns answers
// of /api/v1/flow and /flame into trees of watts, and says which steps are worth a name. No
// page and no network here; web/logic_test.js tests it. Every watt below the total is an
// estimate.
(function (root) {
  "use strict";
  const L = root.EcoLogic || require("./logic.js");

  const sum = function (list, of) { return list.reduce(function (a, x) { return a + (of ? of(x) : x); }, 0); };

  // both is the ± of two parts together, or of the difference between two values: 0 if one is
  // not known.
  const both = function (a, b) { return a > 0 && b > 0 ? Math.hypot(a, b) : 0; };

  // byChance says whether a change from before to after is smaller than its ±.
  const byChance = function (x) { return x.pm > 0 && Math.abs(x.after - x.before) < x.pm; };

  // spread is the ± of watts by how much they differed from one part of the time to the next:
  // work that comes and goes is less sure than work that is always there. seconds has the
  // length of each part. It is the same as Spread in internal/chance, with Student's t for 95%.
  const STUDENT = [0, 12.71, 4.30, 3.18, 2.78, 2.57, 2.45, 2.36, 2.31, 2.26, 2.23, 2.20];

  function spread(curve, seconds) {
    const n = curve ? curve.length : 0;
    if (n < 3 || n !== seconds.length) return 0;
    const time = sum(seconds), mean = sum(curve.map(function (w, i) { return w * seconds[i]; })) / time;
    const squares = sum(curve.map(function (w, i) { return Math.pow((w - mean) * seconds[i], 2); }));
    return STUDENT[Math.min(n - 1, STUDENT.length - 1)] * Math.sqrt(squares * n / (n - 1)) / time;
  }

  // begins is when each part of a curve begins; times is when it ends. That is where the part
  // before it ends. Where something is missing, because the computer slept or the agent did not
  // run, it is one usual step before its own end.
  function begins(times) {
    const steps = times.slice(1).map(function (t, i) { return t - times[i]; }).sort(function (a, b) { return a - b; });
    const usual = steps[Math.floor((steps.length - 1) / 2)] || 60000;
    return times.map(function (t, i) { return i && t - times[i - 1] <= 3 * usual ? times[i - 1] : t - usual; });
  }

  // plus adds two curves, or takes away the second one (sign -1). A curve can be missing.
  function plus(a, b, sign) {
    return a && b ? a.map(function (x, i) { return x + (sign || 1) * b[i]; }) : a || b;
  }

  // secondsOf is the time that a window's energy is from. It is less than from..to if something
  // in between is missing, for example because the computer slept.
  function secondsOf(win) {
    const s = win.covered_s || (Date.parse(win.to) - Date.parse(win.from)) / 1000;
    return s > 0 ? s : win.seconds || 1;
  }

  // steady sorts by watts, but lets two that are about equal keep their order, so that a
  // picture that is drawn every second does not jump.
  function steady(a, b) {
    const size = function (x) { return x.w > 0 ? Math.round(3 * Math.log2(x.w)) : -99; };
    return size(b) - size(a) || (a.name < b.name ? -1 : a.name > b.name ? 1 : 0);
  }

  // read turns a /flow answer into watts: what the processor draws, what of it is idle, and
  // the programs with their steps.
  function read(answer) {
    const win = answer.window, sec = secondsOf(win);
    const step = function (s) {
      return {
        name: s.name, label: s.label || s.name, kind: s.kind, by: s.started_by || "", w: s.energy_j / sec, pm: (s.margin_j || 0) / sec, more: s.more, curve: s.curve,
        steps: s.steps.map(step).sort(steady),
        burned: (s.burned || []).map(function (b) { return { name: b.function, w: b.energy_j / sec, pm: (b.margin_j || 0) / sec, curve: b.curve }; }),
      };
    };
    const programs = answer.programs.map(function (p) {
      const out = step({ name: p.comm, kind: "program", energy_j: p.energy_j, margin_j: p.margin_j, steps: p.steps, more: p.more, curve: p.curve });
      out.comm = p.comm;
      out.service = p.service;
      out.pids = p.pids;
      return out;
    });
    const times = (win.curve || { times: [] }).times.map(Date.parse), curve = win.curve || {};
    const seconds = begins(times).map(function (t, i) { return (times[i] - (i ? t : Date.parse(win.from))) / 1000; });
    return {
      parts: seconds, swing: spread(curve.package_w, seconds), // with points= only: the length of each part, and the ± of total
      total: win.package_j / sec, idle: win.idle_j / sec, active: win.active_j / sec, unsplit: win.unattributed_j / sec,
      seconds: sec, intervals: win.intervals, from: Date.parse(win.from), to: Date.parse(win.to), programs: programs.sort(steady),
      never: win.samples > 0 ? 1.96 * Math.sqrt(win.variance_j2 / win.samples) / sec : 0, // the ± of what has no sample at all
    };
  }

  // PASS: a function that hands on this part of its energy to one other function only passes
  // it on. The other one says more.
  const PASS = 0.9;

  function settle(step) {
    let s = step;
    while (s.kind === "function" && s.steps.length) {
      const next = s.steps.reduce(function (a, b) { return b.w > a.w ? b : a; });
      if (next.w < PASS * s.w) break;
      s = next;
    }
    return s;
  }

  // pieces are the steps after a step, without those that only pass energy on, and the rest:
  // what the step used itself, with everything that is too small to be listed. Together they
  // are exactly the step.
  function pieces(step) {
    const out = step.steps.map(settle);
    const rest = step.w - sum(out, function (x) { return x.w; });
    if (rest > 1e-6 * step.w && rest > 1e-6) {
      out.push({ name: step.name, label: step.label, kind: "rest", of: step, w: rest, steps: [], burned: step.burned, more: step.more });
    }
    return out;
  }

  // without is the curve of a step without these parts of it.
  function without(step, list) {
    return list.reduce(function (curve, x) { return plus(curve, x.curve, -1); }, step.curve);
  }

  // leaves are the functions that burned the energy of a step, wherever below it. What is too
  // small to be listed is one entry with few set.
  function leaves(step) {
    const by = new Map();
    let more = 0;
    (function walk(s) {
      more += s.more || 0;
      for (const b of s.burned) {
        const sum = by.get(b.name);
        by.set(b.name, sum ? { name: b.name, w: sum.w + b.w, pm: both(sum.pm, b.pm), curve: plus(sum.curve, b.curve) } : { name: b.name, w: b.w, pm: b.pm, curve: b.curve });
      }
      s.steps.forEach(walk);
    })(step);
    const out = Array.from(by.values()).sort(steady);
    const rest = step.w - sum(out, function (x) { return x.w; });
    if (rest > 1e-3 * step.w && rest > 1e-6) out.push({ name: "", few: Math.max(1, more), w: rest, curve: without(step, out) });
    return out;
  }

  // to is the page that says more about a piece of the flow. program is the one that the piece
  // belongs to; without it, the piece is a program itself. link makes the address (app.js).
  function to(link, x, program) {
    const here = program ? { comm: program.comm, service: program.service, pid: null } : {};
    const all = function (more) { return Object.assign({}, here, more); };
    switch (x.kind) {
      case "program": return link("now", { comm: x.comm, service: x.service, pid: null });
      case "request": return link("now", all({ step: x.name }));
      case "outside": return link("outside", here);
      case "other": return program ? link("outside", here) : null;
      case "function": return x.name.startsWith("[") ? link("stacks", here) : link("function", all({ fn: x.name }));
      case "rest": return x.of.kind === "program" ? link("functions", here) : link("function", all({ fn: x.of.name }));
      default: return program ? link("functions", here) : link("programs", { comm: null, service: null, pid: null }); // a few small ones
    }
  }

  // group puts everything that is less than min watts into one entry, with an honest sum.
  function group(list, min) {
    const big = [], small = [];
    for (const x of list) (x.few || x.w < min ? small : big).push(x);
    if (small.length === 1 && !small[0].few) return list.slice();
    if (small.length) big.push({ name: "", kind: "few", few: sum(small, function (x) { return x.few || 1; }), w: sum(small, function (x) { return x.w; }) });
    return big;
  }

  const same = function (p, want) {
    return !!want && (want.pid ? p.pids.includes(want.pid) : p.comm === want.comm && (!want.service || p.service === want.service));
  };

  // KEEP: the function in the headline stays there until another one uses clearly more.
  const KEEP = 0.85;
  const biggest = function (list, size, keep, wanted) {
    const chosen = wanted && list.find(function (x) { return x.name === wanted; });
    if (chosen) return chosen;
    let best = null;
    for (const x of list) if (x.kind !== "rest" && (!best || size(x) > size(best))) best = x;
    const old = keep && list.find(function (x) { return x.kind !== "rest" && x.name === keep; });
    return old && size(old) >= KEEP * size(best) ? old : best || list[0] || null;
  };

  const all = function (x) { return x.w; };
  // Of the requests, the one with the biggest function in it counts: a function can be made
  // cheaper, a kind of request only in pieces.
  const inside = function (x) {
    const list = pieces(x).filter(function (y) { return y.kind !== "rest"; });
    return list.length ? Math.max.apply(null, list.map(all)) : x.w;
  };

  // subject picks what a page talks about: the program that uses the most, the way through it
  // to the biggest function, and that function. want asks for another program
  // (comm and service, or pid) and for steps in it (their names). last is the subject of a
  // moment ago.
  //   way: the columns of the picture, each a list with the chosen entry first
  //   fn:  the chosen function, or null if the program has no names at all
  function subject(programs, want, last) {
    const program = programs.find(function (p) { return same(p, want); }) || (want ? null : programs[0]);
    if (!program) return null;
    const keep = last && same(program, last.program) ? last.names : [];
    const server = program.steps.some(function (s) { return s.kind === "request"; });
    const way = [];
    let at = program, fn = null;
    for (let depth = 0; depth < 2; depth++) {
      const list = depth === 0 && server ? withRest(at) : pieces(at);
      if (!list.length || list.length === 1 && list[0].kind === "rest") break;
      const chosen = biggest(list, depth === 0 && server ? inside : all, keep[depth], want && want.steps && want.steps[depth]);
      if (chosen.kind === "rest") break;
      way.push([chosen].concat(list.filter(function (x) { return x !== chosen; }).sort(steady)));
      at = chosen;
      if (chosen.kind !== "request" && chosen.kind !== "outside") fn = chosen;
    }
    return { program: program, way: way, fn: fn, step: way.length ? way[0][0] : null, server: server,
      names: way.map(function (c) { return c[0].name; }) };
  }

  // withRest is like pieces, for the requests of a server: none of them is passed over.
  function withRest(step) {
    const rest = step.w - sum(step.steps, function (x) { return x.w; });
    const out = step.steps.slice();
    if (rest > 1e-3 * step.w) out.push({ name: step.name, label: step.name, kind: "rest", of: step, w: rest, steps: [], burned: [], more: step.more, curve: without(step, out) });
    return out;
  }

  // --- One function: what it calls (from /flame) ---

  // callsOf is the tree below a function: everything it calls, with watts. Stacks without it
  // don't count. In a recursion the first call counts.
  function callsOf(stacks, fn, seconds) {
    const top = { name: fn, w: 0, self: 0, kids: new Map() };
    for (const s of stacks) {
      const i = s.frames.indexOf(fn);
      if (i < 0) continue;
      const w = s.energy_j / seconds;
      let at = top;
      top.w += w;
      for (const f of s.frames.slice(i + 1)) {
        let k = at.kids.get(f);
        if (!k) at.kids.set(f, k = { name: f, w: 0, self: 0, kids: new Map() });
        k.w += w;
        at = k;
      }
      at.self += w;
    }
    return top;
  }

  // calls are the callees of a node, without those that only pass energy on, and what it used
  // itself. via is the function that was called, if the entry shows a later one. If two calls
  // end in the same function, they keep their own names, or it would be listed twice.
  function calls(node) {
    const last = function (k) {
      const next = Array.from(k.kids.values()).find(function (x) { return x.w >= 0.98 * k.w; });
      return next ? last(next) : k;
    };
    const kids = Array.from(node.kids.values()), ends = kids.map(last);
    const out = kids.map(function (k, i) {
      const twice = ends.some(function (e, j) { return j !== i && e.name === ends[i].name; }), at = twice ? k : ends[i];
      return { name: at.name, via: at === k ? "" : k.name, w: k.w, self: at.self, kids: at.kids };
    });
    if (node.self > 1e-6) out.push({ name: node.name, itself: true, w: node.self, self: node.self, kids: new Map() });
    return out.sort(steady);
  }

  // --- All stacks, for the page Stacks ---

  // fold puts a chain of calls that only pass energy on into one box: names holds all of them,
  // the last one is shown.
  function fold(node) {
    const names = [node.name];
    let at = node;
    while (at.children.size === 1 && at.self < 0.01 * at.value) {
      const only = at.children.values().next().value;
      if (at.kind === "root" || at.kind === "process") break;
      at = only;
      names.push(at.name);
    }
    return { names: names, node: at };
  }

  // stackBoxes places the call trees from left to right: x is the column, y and h are in
  // watts. Boxes lower than min are left out. path leads to the box from the root.
  function stackBoxes(tree, zoom, seconds, min) {
    const found = L.findPath(tree, zoom), boxes = [];
    const place = function (node, path, col, y) {
      const w = node.value / seconds;
      if (w < min) return;
      const f = fold(node), here = path.concat(f.names);
      boxes.push({ names: f.names, name: f.node.name, kind: f.node.kind, col: col, y: y, h: w, self: f.node.self / seconds, path: here });
      let at = y;
      const kids = Array.from(f.node.children.values()).map(function (c) { return { name: c.name, w: c.value / seconds, node: c }; }).sort(steady);
      for (const k of kids) {
        place(k.node, here, col + 1, at);
        at += k.w;
      }
    };
    if (found.path.length) {
      place(found.node, found.path.slice(0, -1), 0, 0);
    } else {
      let at = 0;
      const kids = Array.from(tree.children.values()).map(function (c) { return { name: c.name, w: c.value / seconds, node: c }; }).sort(steady);
      for (const k of kids) {
        place(k.node, [], 0, at);
        at += k.w;
      }
    }
    return { boxes: boxes, total: found.node.value / seconds, path: found.path };
  }

  // --- Curves ---

  // smooth is the average of every value and its neighbours.
  function smooth(list) {
    return list.map(function (x, i) {
      const near = list.slice(Math.max(0, i - 1), i + 2);
      return sum(near) / near.length;
    });
  }

  // into lets the end of a curve run into a value: the average that the picture goes on with.
  function into(list, value) {
    const n = list.length, k = Math.min(6, n);
    return list.map(function (x, i) { return i > n - k ? value + (x - value) * (n - 1 - i) / (k - 1 || 1) : x; });
  }

  const mean = function (list) { return list.length ? sum(list) / list.length : 0; };

  // change finds the moment where a curve went to another level and stayed there: at least
  // 10 values on both sides, a step of at least a tenth of the level, and clearly more than
  // the curve moves by itself. null if there is none.
  function change(times, watts) {
    const SIDE = 10, FAR = 40;
    let best = null;
    for (let i = SIDE; i <= watts.length - SIDE; i++) {
      const before = watts.slice(Math.max(0, i - FAR), i), after = watts.slice(i, i + FAR);
      const a = mean(before), b = mean(after);
      const spread = Math.sqrt(mean(before.map(function (x) { return (x - a) * (x - a); }).concat(after.map(function (x) { return (x - b) * (x - b); }))));
      const step = Math.abs(b - a);
      if (step < 0.1 * Math.max(a, b) || step < 2.5 * spread) continue;
      const clear = step - spread;
      if (!best || clear > best.clear) best = { i: i, t: begins(times)[i], before: a, after: b, clear: clear };
    }
    return best;
  }

  // started finds when a curve that was almost nothing before began: the time of the first
  // reading that has it. It is null if it was there all the time.
  function started(times, watts) {
    const now = mean(watts.slice(-10));
    if (!(now > 0)) return null;
    let i = watts.length - 1;
    while (i >= 0 && watts[i] > 0.15 * now) i--;
    return i >= 5 && mean(watts.slice(0, i + 1)) < 0.15 * now ? times[i + 1] : null;
  }

  // --- Two times ---

  // parts splits everything that runs into parts that don't overlap: the requests of a server
  // and the work outside them, or a whole program.
  function parts(flow) {
    const out = [];
    for (const p of flow.programs) {
      if (p.steps.some(function (s) { return s.kind === "request"; })) {
        for (const s of withRest(p)) out.push({ key: p.comm + "|" + p.service + "|" + s.name, program: p, step: s, w: s.w });
      } else {
        out.push({ key: p.comm + "|" + p.service, program: p, step: p, w: p.w });
      }
    }
    return out;
  }

  // compare says what changed between two /flow answers (already read): every part with its
  // watts before and after, the biggest change first, and the functions of that one. A change
  // that can be chance comes after all others. In each of the two times, chance is one reason
  // for another value the next time, and a load that comes and goes is another: the larger ±
  // of the two counts, as in `ecobpf compare`.
  function compare(before, after) {
    const unsure = function (x, flow) { return Math.max(x.pm || 0, spread(x.curve, flow.parts)); };
    const by = new Map();
    const add = function (flow, side) {
      for (const p of parts(flow)) {
        const row = by.get(p.key) || { key: p.key, program: p.program, step: p.step, before: 0, after: 0, steps: {}, pms: { before: before.never, after: after.never } };
        row[side] = p.w;
        row.pms[side] = unsure(p.step, flow);
        row.steps[side] = p.step;
        if (side === "after") {
          row.program = p.program;
          row.step = p.step;
        }
        by.set(p.key, row);
      }
    };
    add(before, "before");
    add(after, "after");
    const judged = function (map) {
      const size = function (r) { return Math.abs(r.after - r.before); };
      const list = Array.from(map.values()).map(function (r) { return Object.assign(r, { pm: both(r.pms.before, r.pms.after) }); });
      return list.sort(function (a, b) { return byChance(a) - byChance(b) || size(b) - size(a); });
    };
    const rows = judged(by);
    const fns = new Map();
    if (rows.length) {
      for (const side of ["before", "after"]) {
        if (!rows[0].steps[side]) continue;
        for (const f of leaves(rows[0].steps[side])) {
          const row = fns.get(f.name) || { name: f.name, few: f.few, before: 0, after: 0, pms: { before: before.never, after: after.never } };
          row[side] = f.w;
          row.pms[side] = unsure(f, side === "before" ? before : after);
          fns.set(f.name, row);
        }
      }
    }
    return { rows: rows, functions: judged(fns), before: before.total, after: after.total };
  }

  // --- A day ---

  // eventsOf makes events from the minutes that /spikes lists: minutes with the
  // same program as their cause, less than half an hour apart. A program that /odd found new is an event too. The
  // list holds the highest ones, the newest first.
  function eventsOf(spikes, odd) {
    const usual = spikes.usual ? spikes.usual.watts : 0, out = [];
    const minutes = spikes.minutes.filter(function (m) { return m.cause && m.watts > 1.15 * usual; })
      .map(function (m) { return { from: Date.parse(m.from), to: Date.parse(m.to), watts: m.watts, cause: m.cause }; }).sort(function (a, b) { return a.from - b.from; });
    for (const m of minutes) {
      let e = out.find(function (e) { return e.comm === m.cause.comm && m.from - e.to < 1800000; });
      if (!e) out.push(e = { key: m.cause.comm + m.from, comm: m.cause.comm, from: m.from, to: m.to, minutes: 0, all: 0, cause: 0, names: new Map() });
      e.to = m.to;
      e.minutes += (m.to - m.from) / 60000;
      e.all += m.watts * (m.to - m.from) / 60000;
      e.cause += (m.cause.program_watts || m.cause.watts) * (m.to - m.from) / 60000; // an old minute only knows its functions
      const name = m.cause.caller || m.cause.function;
      e.names.set(name, (e.names.get(name) || 0) + m.cause.watts);
    }
    for (const e of out) {
      e.watts = e.all / e.minutes;
      e.own = e.cause / e.minutes;
      e.more = e.watts - usual;
      e.name = Array.from(e.names).sort(function (a, b) { return b[1] - a[1]; })[0][0];
    }
    // On a busy morning many programs use a little more. The biggest one stands for all.
    const best = out.sort(function (a, b) { return b.more - a.more; }).filter(function (e, i) { return !out.slice(0, i).some(function (o) { return e.from < o.to && e.to > o.from; }); }).slice(0, 6);
    for (const o of odd ? odd.odd : []) {
      const from = Date.parse(o.first), to = Date.parse(o.last);
      let e = best.find(function (e) { return e.comm === o.comm && e.from < to && e.to > from; });
      if (!e) best.push(e = { key: o.comm + from, comm: o.comm, name: o.function, watts: usual + o.watts, more: o.watts });
      Object.assign(e, { isNew: true, from: from, to: to, minutes: o.seconds / 60, own: o.watts });
    }
    return best.sort(function (a, b) { return b.from - a.from; });
  }

  const highest = function (events) { return events.reduce(function (a, b) { return !a || b.more > a.more ? b : a; }, null); };

  // levelsOf finds a height for each flag of a picture: 0 is the lowest, high the highest, -1 is
  // no place. A flag has its pole at x and its text from a to b. No text covers another one, and
  // no pole goes through a text. The chosen flag gets a place even if others lose theirs.
  function levelsOf(flags, high, chosen) {
    const place = function (order) {
      const levels = new Map();
      for (const f of order) {
        const free = function (level) {
          return Array.from(levels).every(function (one) {
            const g = one[0], l = one[1];
            return l < 0 || (l === level ? f.b < g.a || f.a > g.b : l < level ? f.x < g.a || f.x > g.b : g.x < f.a || g.x > f.b);
          });
        };
        let level = 0;
        while (level <= high && !free(level)) level++;
        if (!levels.has(f)) levels.set(f, level > high ? -1 : level);
      }
      return levels;
    };
    const order = flags.slice().sort(function (f, g) { return g.x - f.x; }); // most texts stand to the right of their pole
    let levels = place(order);
    if (chosen && levels.get(chosen) < 0) levels = place([chosen].concat(order));
    return flags.map(function (f) { return levels.get(f); });
  }

  // runs splits a curve where something is missing: the numbers of the parts in each run, and
  // when it begins.
  function runs(times) {
    const out = [];
    begins(times).forEach(function (t, i) {
      if (i && t === times[i - 1]) out[out.length - 1].to = i + 1;
      else out.push({ from: i, to: i + 1, start: t });
    });
    return out;
  }

  // programsOf makes an answer like that of /programs from the intervals in the agent's
  // memory, for an agent that saves no history.
  function programsOf(intervals) {
    const by = new Map(), n = intervals.length, times = intervals.map(function (iv) { return iv.time; });
    intervals.forEach(function (iv, i) {
      for (const p of iv.processes) {
        const key = p.comm + "\n" + p.service;
        let q = by.get(key);
        if (!q) by.set(key, q = { comm: p.comm, file: "", services: p.service ? [p.service] : [], energy_j: 0, curve: new Array(n).fill(0) });
        q.energy_j += p.energy_j;
        q.curve[i] += p.energy_j / (iv.interval_ms / 1000);
      }
    });
    return { programs: Array.from(by.values()), package_j: sum(intervals, function (iv) { return iv.package_j; }), seconds: sum(intervals, function (iv) { return iv.interval_ms / 1000; }),
      curve: { times: times, idle_w: intervals.map(function (iv) { return iv.idle_j / (iv.interval_ms / 1000); }) } };
  }

  const F = { eventsOf, highest, levelsOf, begins, runs, programsOf, sum, both, byChance, spread, secondsOf, steady, read, settle, pieces, leaves, group, to, subject, callsOf, calls, stackBoxes, smooth, into, change, started, parts, compare };
  if (typeof module !== "undefined" && module.exports) module.exports = F;
  else root.EcoFlow = F;
})(typeof window !== "undefined" ? window : globalThis);
