// page-compare.js: what got better or worse: between two times, between two versions of the same
// code (a race), and from commit to commit. Races and commits come from On Campus, or from the
// files that ecobpf-lab and scripts/blame.py write: the browser opens those, the agent never
// sees them.
(function (root) {
  "use strict";
  const F = root.EcoFlow, L = root.EcoLogic, W = root.EcoWords, h = root.EcoView.h, Picture = root.EcoDraw.Picture, S = root.EcoStream, C = root.EcoCompare;
  const pages = root.EcoPages, watt = S.watt, clamp = S.clamp, enc = encodeURIComponent;

  pages.compare = {
    every: 2,
    load: function (ask, v) {
      return v.route.kind === "versions" ? loadVersions(ask, v) : v.route.kind === "commits" ? {} : loadTimes(ask, v);
    },
    draw: function (d, v) {
      const kind = v.route.kind || "", p = kind === "versions" ? drawVersions(d, v) : kind === "commits" ? drawCommits(v) : drawTimes(d, v);
      p.kinds = [["Two times", ""], ["Two versions", "versions"], ["Commits", "commits"]].map(function (k) { return { name: k[0], on: kind === k[1], href: v.link("compare", { kind: k[1] }) }; });
      return p;
    },
  };

  // --- Two times ---

  // PARTS is into how many parts each time is cut, to see how much the power changes within it.
  const PARTS = 10;

  async function loadTimes(ask, v) {
    const r = v.route, c = (await ask("/functions?window=5m&points=300&n=1")).window.curve, times = c.times.map(Date.parse);
    const pair = C.ranges(r, v.past, times, c.package_w), at = function (x) { return "from=" + v.iso(x[0]) + "&to=" + v.iso(x[1]); };
    if (!pair) return { none: true };
    const flows = (await Promise.all([ask("/flow?points=" + PARTS + "&" + at(pair.a)), ask("/flow?points=" + PARTS + "&" + at(pair.b))])).map(F.read), diff = F.compare(flows[0], flows[1]), top = diff.rows[0];
    const d = { a: pair.a, b: pair.b, flows: flows, diff: diff, top: top, curves: [] };
    if (!top) return d;
    const own = top.step.kind === "request" || top.step.kind === "function", who = "&comm=" + enc(top.program.comm) + (top.program.service ? "&service=" + enc(top.program.service) : "");
    d.curves = (await Promise.all([pair.a, pair.b].map(function (x) { return ask("/functions?points=60&" + at(x) + who + (own ? "&n=0&function=" + enc(top.step.name) : "&n=1")); }))).map(function (a) {
      const c = a.window.curve;
      return { times: c.times.map(Date.parse), total: c.package_w, idle: c.idle_w, program: c.shown_w, part: own ? c.times.map(function (_, i) { return F.sum(a.functions, function (f) { return f.total_curve[i]; }); }) : top.step.kind === "program" ? c.shown_w : null };
    });
    return d;
  }

  function drawTimes(d, v) {
    if (d.none) return { title: "Nothing to compare yet", sub: "The agent has just started. In a few seconds there are two times to look at.", body: null };
    const f = d.flows, words = C.timesWords(d, v.oc);
    return { title: words.title, sub: words.sub, body: function (w, height) {
      const form = choose(d, v), work = h("div", { class: "side" }, h("b", null, "Same amount of work?"), h("p", null, "EcoBPF sees watts, not visitors. If more people came, a part of this is their work. A race sends both versions the same requests."), h("a", { class: "go", href: v.link("compare", { kind: "versions" }) }, "Race two versions"));
      if (!d.top || !(f[0].total > 0) || !(f[1].total > 0)) return [form, S.lines([{ q: "Another time", a: "What was unusual in the last day", href: v.link("history") }])];
      if (v.phone || w < 760) return [timesList(d, v), form, h("div", { class: "help" }, work)];
      const beside = w >= 1000; // room for the text next to the picture
      return [timesPicture(d, v, w, height, beside ? work : null), form, beside ? null : h("div", { class: "help" }, work)];
    } };
  }

  // timesPicture shows both times as layers, with a bridge between them that shows what grew.
  function timesPicture(d, v, w, height, work) {
    const f = d.flows, most = Math.max.apply(null, d.curves.reduce(function (all, c) { return all.concat(F.smooth(c.total)); }, [f[0].total, f[1].total]));
    const top = 40, bottom = height - 84, K = (bottom - top) / most, Y = function (x) { return bottom - x * K; }, P = new Picture(w, height - 46);
    const xa = Math.round(0.247 * w), xb = Math.round(0.444 * w), xe = Math.round(0.692 * w), xr = Math.round(0.722 * w), t = d.top, name = W.program(t.program, v.oc);
    const part = [t.before, t.after], prog = f.map(function (x) { const p = x.programs.find(function (p) { return p.comm === t.program.comm && p.service === t.program.service; }); return p ? p.w : 0; });
    const whole = t.step.kind === "program", layers = [
      { name: "Idle", colour: "p3", w: [f[0].idle, f[1].idle], line: function (c) { return c.idle; } },
      { name: "Other programs", colour: "p1", w: [f[0].total - f[0].idle - prog[0], f[1].total - f[1].idle - prog[1]], line: function (c) { return c.total.map(function (x, i) { return Math.max(0, x - c.idle[i] - c.program[i]); }); } },
      whole ? null : { name: "The rest of " + name, colour: "p2", w: [prog[0] - part[0], prog[1] - part[1]], line: function (c) { return c.part ? c.program.map(function (x, i) { return Math.max(0, x - c.part[i]); }) : c.program.map(function () { return null; }); } },
      { name: whole ? name : W.step(t.step, v.oc), colour: "mark", w: part, on: true, line: function (c) { return c.part || c.program.map(function () { return null; }); } },
    ].filter(Boolean);
    const low = [0, 0], base = [null, null];
    let tops = []; // the upper edge of the highest layer
    layers.forEach(function (l) {
      tops = [];
      const span = [[0, xa - 14], [xb + 14, xe]];
      [0, 1].forEach(function (s) {
        const c = d.curves[s], n = c ? c.times.length : 0, from = span[s][0], to = span[s][1];
        const flat = l.line(c).map(function (x) { return x === null ? l.w[s] : x; }), eased = n > 1 ? (s ? F.into(F.smooth(flat).reverse(), l.w[1]).reverse() : F.into(F.smooth(flat), l.w[0])) : [l.w[s], l.w[s]];
        const xs = n > 1 ? c.times.map(function (t) { return from + (to - from) * (t - c.times[0]) / (c.times[n - 1] - c.times[0]); }) : [from, to];
        const under = base[s] || eased.map(function () { return 0; }), over = eased.map(function (x, i) { return under[i] + x; });
        const line = function (list, end) { const p = list.map(function (x, i) { return [xs[i], Y(x)]; }); return s ? [[xb, Y(end)]].concat(p) : p.concat([[xa, Y(end)]]); };
        const edge = line(over, low[s] + l.w[s]);
        P.area(edge, line(under, low[s]), l.colour);
        tops = tops.concat(edge);
        base[s] = over;
      });
      P.ribbon(xa, Y(low[0] + l.w[0]), xb, Y(low[1] + l.w[1]), l.w[0] * K, l.colour, l.w[1] * K);
      const o = { name: l.name, on: l.on, ink: l.colour === "mark" ? "onmark" : "" };
      [0, 1].forEach(function (s) { if (l.w[s] * K >= 11) P.label(s ? xb + 4 : Math.max(20, xa - 236), Y(low[s] + l.w[s]), s ? xe - xb - 8 : Math.min(236, xa - 20), l.w[s] * K, Object.assign({ value: W.watts(l.w[s]), key: l.name + s }, o)); });
      low[0] += l.w[0];
      low[1] += l.w[1];
    });
    P.line([[xa, Y(f[0].total) - 24], [xa, bottom]], { w: 1.75 }).line([[xb, Y(f[1].total) - 24], [xb, bottom]], { w: 1.75 });
    P.text(32, bottom + 10, "Before, " + range(d.a)).text(xb + 16, bottom + 10, "After, " + range(d.b), { cls: "ink" });
    // The totals stand above the lines, and above the curve next to them.
    const above = function (from, to) { return Math.min.apply(null, tops.filter(function (p) { return p[0] > from && p[0] < to; }).map(function (p) { return p[1]; })) - 30; };
    P.text(xa - 12, above(xa - 110, xa + 1), watt(f[0].total), { right: true, cls: "ink big" }).text(xb + 16, above(xb - 1, xb + 110), watt(f[1].total), { cls: "ink big" });

    // What the change is made of. A function that uses less is an empty outline.
    const list = d.diff.functions.filter(function (x) { return Math.abs(x.after - x.before) * K > 2 && !F.byChance(x); }).slice(0, 9), all = F.sum(d.diff.functions, function (x) { return x.after; });
    let y = Math.max(28, Y(f[1].total)), from = Y(f[1].total);
    P.text(xr + 38, y - 28, list.length ? "burned in" : "");
    list.forEach(function (x) {
      const change = x.after - x.before, high = Math.max(2, Math.abs(change) * K), source = all > 0 ? x.after / all * part[1] * K : 0;
      if (y + high > bottom - (work ? 170 : 10) && y > Y(f[1].total) + 60) return;
      if (change > 0) P.ribbon(xe, from, xr, y, source, "mark", high).rect(xr, y, 26, high, "burn");
      else P.line([[xr + 1, y + 1], [xr + 25, y + 1], [xr + 25, y + high], [xr + 1, y + high], [xr + 1, y + 1]], { dash: "4 4", w: 1.25 });
      P.label(xr, y - 2, w - 32 - xr, Math.max(18, Math.min(high + 4, 44)), { left: 38, right: 0, few: !!x.few, name: x.few ? W.count(x.few, "more", "more") : W.fn(x.name), value: (change > 0 ? "+" : "−") + W.watts(Math.abs(change)), title: x.name, key: "f" + x.name, href: x.few ? null : v.link("function", { fn: x.name, comm: t.program.comm, service: t.program.service }) });
      from += source;
      y += Math.max(high + 6, 21);
    });
    if (work) {
      work.attrs.style = "position:absolute;left:" + (xr + 38) + "px;right:32px;bottom:20px";
      P.texts.push(work);
    }
    return P.node();
  }

  function timesList(d, v) {
    return h("div", { class: "plain" }, d.diff.rows.slice(0, 8).map(function (r) {
      const change = r.after - r.before;
      return h("p", null, h("b", null, r.step.kind === "program" ? W.program(r.program, v.oc) : W.step(r.step, v.oc)), h("i", null, (change > 0 ? "+" : "−") + watt(Math.abs(change))), h("small", null, F.byChance(r) ? "can be chance: " : "", W.watts(r.before) + " before, " + W.watts(r.after) + " after"));
    }));
  }

  const range = function (x) { return W.clock(x[0], x[1] - x[0] < 120000) + " to " + W.clock(x[1], x[1] - x[0] < 120000); };

  // choose lets somebody pick the two times.
  function choose(d, v) {
    const long = Math.round((d.b[1] - d.b[0]) / 1000), sizes = { 10: "10 seconds", 30: "30 seconds", 60: "1 minute", 300: "5 minutes" };
    if (!sizes[long]) sizes[long] = W.span(1000 * long);
    const set = function (a, b, size) { v.go(v.link("compare", { a: [a, a + 1000 * size], b: [b, b + 1000 * size], at: null })); };
    const time = function (value, label, change) { return h("input", { type: "text", inputmode: "numeric", size: 8, maxlength: 8, value: W.clock(value, true), "aria-label": label + ", hours:minutes:seconds", onchange: function (e) { const t = C.lastTime(e.target.value, Date.now()); if (t) change(t); else e.target.value = W.clock(value, true); } }); };
    return h("p", { class: "choose" }, "Compare ", time(d.a[0], "Before", function (t) { set(t, d.b[0], long); }), " with ", time(d.b[0], "After", function (t) { set(d.a[0], t, long); }), ", ",
      h("select", { "aria-label": "How long", value: String(long), onchange: function (e) { set(d.a[0], d.b[0], Number(e.target.value)); } }, Object.keys(sizes).map(function (k) { return h("option", { value: k, selected: Number(k) === long }, sizes[k]); })), " each. ",
      v.route.a ? h("a", { href: v.link("compare", { a: null, b: null, t: null }) }, "Back to the last change") : null);
  }

  // --- Two versions ---

  async function loadVersions(ask, v) {
    if (!v.oc || !v.oc.comm) return { functions: [] };
    const a = await ask("/functions?n=0&" + v.window + "&comm=" + enc(v.oc.comm)), sec = F.secondsOf(a.window);
    return { functions: a.functions.map(function (f) { return { name: f.function, w: f.total_j / sec }; }) };
  }

  function drawVersions(d, v) {
    const file = C.opened(v.saved("ecobpf.lab", "")), race = file || C.campusRace(v.oc), words = C.raceWords(race);
    return { title: words.title, sub: words.sub, body: function (w, height) {
      const c = v.oc && v.oc.compare || {}, last = c.last;
      const rows = race ? C.raceLines(race, d.functions) : (last && last.note ? [{ q: "The last race", a: last.note }] : []).concat([
        c.running ? { q: "A race is running", a: (c.phase ? c.variant + ", run " + c.phase + " of " + c.phases : "It has just started") + ". The result appears here" } :
          { q: "In On Campus", a: "Open the Staff Room, pick two versions of a feature and start the race. The result appears here" },
        { q: "With your own change", a: "ecobpf-lab races a patch against the code as it is: ecobpf-lab -json change.patch > race.json. Then open that file here" }]);
      const files = opener(v, "ecobpf.lab", file, "Open the result of ecobpf-lab"), use = inUse(d, v);
      if (!race) return [S.lines(rows), files, use];
      if (v.phone || w < 1200) return [racePicture(race, w, 380, w - (v.phone ? 32 : 64), v.phone ? 16 : 32), S.lines(rows), files, use];
      const P = racePicture(race, w, height - 10, Math.round(0.717 * w) - 32, 32);
      P.kids.push(h("div", { class: "raced", style: "left:" + Math.round(0.757 * w) + "px" }, S.lines(rows, { style: "--first:128px" })));
      return [P, files, use];
    } };
  }

  // racePicture draws every run of both versions as a bar, and what the better one saves as
  // the gap above its bars.
  function racePicture(r, w, height, room, x0) {
    const P = new Picture(w, height), top = 40, bottom = height - 50, half = (room - 60) / 2, K = (bottom - top) / Math.max.apply(null, r.a.runs.concat(r.b.runs)), Y = function (x) { return bottom - x * K; };
    const bars = function (side, x, colour, space) { // space is how wide its name can be
      const n = side.runs.length, wide = Math.min(200, (half - 10 * (n - 1)) / n);
      side.runs.forEach(function (q, i) { P.rect(x + i * (wide + 10), Y(q), wide, q * K, colour).line([[x + i * (wide + 10), Y(q)], [x + i * (wide + 10) + wide, Y(q)]], { w: 1.75 }).text(x + i * (wide + 10) + 2, Y(q) - 21, side.unseen && side.unseen[i] ? C.limit(q, wide < 34) : C.mj(q), { cls: "ink" }); });
      P.text(x, bottom + 10, side.name + ", " + W.count(n, "run"), { cls: "ink", style: "max-width:" + Math.floor(space) + "px;overflow:hidden;text-overflow:ellipsis" });
      return x + n * wide + 10 * (n - 1);
    };
    const xb = x0 + half + 60, ea = bars(r.a, x0, "p3", half + 50), eb = bars(r.b, xb, "mark", w - xb - 8), a = Y(r.a.mid), b = Y(r.b.mid), end = Math.max(eb, xb + Math.min(half, 300));
    P.line([[x0, bottom], [xb + half, bottom]], { w: 1.75 });
    if (b - a > 14) P.line([[ea, a], [end, a], [end, bottom]], { dash: "4 4", w: 1.25 }).line([[xb, a], [xb, b - 26]], { dash: "4 4", w: 1.25 });
    if (b - a > 150 && w > 899) P.texts.push(h("div", { class: "saved", style: "left:" + (xb + 24) + "px;top:" + (a + 22) + "px" }, h("strong", null, r.pct + "% less"), h("p", null, C.mj(r.a.mid) + " before, " + (r.b.limit ? "less than " : "") + C.mj(r.b.mid) + " now")));
    return P.node();
  }

  // inUse lists what On Campus runs right now, with advice, and what was switched lately.
  function inUse(d, v) {
    if (!v.oc) {
      return h("div", { class: "help" }, h("h2", null, "On Campus does not answer"), h("p", null, "It is the demo server of this project. With it, this page also shows which versions are in use and what was switched. EcoBPF asks at "),
        h("input", { class: "address", type: "url", value: v.ocURL, "aria-label": "Address of On Campus", onchange: function (e) { v.setOnCampus(e.target.value.trim()); } }));
    }
    const swaps = v.swaps().slice(-8).reverse();
    return h("div", { class: "use" }, h("div", null, h("h2", null, "In use now"), v.oc.slots.map(function (s) {
      const names = [s.active.func].concat(s.active.helpers || []), now = F.sum(d.functions.filter(function (f) { return names.includes(f.name); }), function (f) { return f.w; }), a = L.advise(s);
      return h("p", { class: "version", key: s.name }, h("b", null, s.label), h("span", null, h("a", { href: v.link("function", { fn: s.active.func, comm: v.oc.comm }) }, s.active.label), h("small", null, a.why)), h("i", null, now > 0 ? "about " + watt(now) : "not running"), h("span", null, a.verdict, a.better ? h("small", null, a.better.about) : null));
    }), h("p", { class: "note" }, "Versions are switched in the Staff Room of On Campus, never from here. ", h("a", { class: "go", href: v.ocURL + "/staff-room" }, "Open the Staff Room"))),
    swaps.length ? h("div", null, h("h2", null, "Switched lately"), swaps.map(function (x) { return h("p", { class: "swap" }, h("i", null, W.clock(Date.parse(x.time))), h("span", null, x.feature + ": " + x.to), h("small", null, "instead of " + x.from + (x.by === "compare" ? ", by a race" : ""))); })) : null);
  }

  // --- Commits ---

  function drawCommits(v) {
    const log = C.opened(v.saved("ecobpf.blame", "")), words = C.commitWords(log), files = opener(v, "ecobpf.blame", log, "Open blame.json");
    return { title: words.title, sub: words.sub, body: function (w) {
      if (!log) return [h("div", { class: "help" }, h("h2", null, "Run it on the machine with the agent"), h("code", null, "scripts/blame.py HEAD~10..HEAD"), h("p", null, "It builds every version, sends all of them the same requests in turns, and writes blame.json. Open that file here.")), files];
      const wide = !v.phone && w >= 900, room = wide ? Math.round(0.42 * w) : w - (v.phone ? 32 : 64), high = wide ? 54 : 26, K = (room - 10) / Math.max.apply(null, log.commits.map(function (c) { return c.high || 0; }).concat(1e-9));
      return [h("div", { class: "commits" }, h("p", { class: "note" }, "Millijoules per request, the middle run of " + log.runs + ". The line goes from the lowest to the highest run."), log.commits.map(function (c) {
        const m = high / 2, bar = c.mid ? h("svg", { width: room, height: high, "aria-hidden": "true" }, h("path", { class: "f-p3", d: "M0 " + (wide ? 13 : 4) + "h" + (c.grey * K).toFixed(1) + "V" + (high - (wide ? 13 : 4)) + "h" + (-c.grey * K).toFixed(1) + "z" }),
          c.mid > c.grey ? h("path", { class: "f-mark", d: "M" + (c.grey * K).toFixed(1) + " " + (wide ? 13 : 4) + "h" + ((c.mid - c.grey) * K).toFixed(1) + "V" + (high - (wide ? 13 : 4)) + "h" + (-(c.mid - c.grey) * K).toFixed(1) + "z" }) : null,
          h("path", { class: "l-ink", "stroke-width": 1.5, d: "M" + (c.low * K).toFixed(1) + " " + m + "H" + (c.high * K).toFixed(1) + "M" + (c.low * K).toFixed(1) + " " + (m - 5) + "v10M" + (c.high * K).toFixed(1) + " " + (m - 5) + "v10" })) : null;
        return h("div", { class: "commit", key: c.commit }, h("span", { class: "id" }, c.commit), h("span", { class: "subject", title: c.subject }, h("span", { class: c.what === "MORE" ? "hl" : "" }, c.subject)), h("i", null, c.mid ? C.mj(c.mid) : ""), h("span", { class: "barred" }, bar || h("small", null, c.what === "does not build" ? "does not build" : "same program, not run again")), h("b", null, c.change || ""));
      })), log.worst ? S.lines(log.worst.functions.slice(0, 4).map(function (f) { return { q: (f.j > 0 ? "+" : "−") + C.mj(Math.abs(1000 * f.j)) + " mJ", a: W.fn(f.function) + (f.caller ? ", called by " + W.fn(f.caller) : "") + (f.kind ? " (" + f.kind + ")" : "") }; })) : null, files];
    } };
  }

  // --- Files ---

  // opener reads a result file in the browser. Only its few numbers are kept, in this browser.
  function opener(v, key, now, words) {
    const take = function (file) {
      if (!file) return;
      file.text().then(function (text) {
        const got = C.readFile(text);
        v.memory.problem = got.problem || "";
        if (!got.problem) {
          v.save(got.key, JSON.stringify(got.data));
          v.go(v.link("compare", { kind: got.key === "ecobpf.lab" ? "versions" : "commits" }));
        }
        v.redraw();
      });
    };
    return h("p", { class: "open", ondragover: function (e) { e.preventDefault(); }, ondrop: function (e) { e.preventDefault(); take(e.dataTransfer.files[0]); } },
      h("label", null, h("input", { type: "file", accept: ".json,application/json", onchange: function (e) { take(e.target.files[0]); e.target.value = ""; } }), h("span", { class: "go" }, now ? "Open another file" : words), " or drop it here"),
      now ? h("button", { onclick: function () { v.save(key, ""); v.redraw(); } }, "Close " + now.name) : null, v.memory.problem ? h("span", { class: "ink" }, v.memory.problem) : null);
  }
})(window);
