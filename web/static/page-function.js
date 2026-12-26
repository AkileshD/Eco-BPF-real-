// page-function.js: the pages about functions: one function and what it calls, all of them in
// a table, and the stacks from left to right.
(function (root) {
  "use strict";
  const L = root.EcoLogic, F = root.EcoFlow, W = root.EcoWords, h = root.EcoView.h, Picture = root.EcoDraw.Picture, S = root.EcoStream;
  const pages = root.EcoPages, watt = S.watt, clamp = S.clamp;
  const enc = encodeURIComponent, by = function (key) { return function (x) { return x[key]; }; };

  // --- One function ---

  pages.function = {
    nav: "now",
    load: async function (ask, v) {
      const q = v.filter + "&n=0&function=" + enc(v.route.fn || "");
      const all = await Promise.all([ask("/functions?" + v.window + q), ask("/flame?" + v.window + v.filter), ask("/flow?" + v.window), v.past ? null : ask("/functions?window=5m&points=300" + q)]);
      const win = all[0].window, seconds = F.secondsOf(win), rows = all[0].functions, flow = F.read(all[2]), c = all[3] && all[3].window.curve;
      return {
        name: v.route.fn || "", rows: rows, seconds: seconds, flow: flow, event: v.health ? v.health.event : "cycles",
        w: F.sum(rows, by("total_j")) / seconds, self: F.sum(rows, by("self_j")) / seconds,
        pm: rows.map(by("total_margin_j")).reduce(F.both, rows.length ? 1e-9 : 0) / seconds, samples: F.sum(rows, by("total_samples")),
        tree: F.callsOf(all[1].stacks, v.route.fn, seconds), callers: L.callersOf(all[1].stacks, v.route.fn),
        curve: c && { times: c.times.map(Date.parse), own: c.times.map(function (_, i) { return F.sum(all[3].functions, function (f) { return f.total_curve[i]; }); }), total: c.package_w },
      };
    },
    draw: function (d, v) {
      const name = W.fn(d.name), calls = F.calls(d.tree), top = calls[0], home = whereIs(d.flow, d.name);
      if (!(d.w > 0)) {
        return { title: name || "No function was chosen", sub: "It used nothing " + (v.past ? "at that time." : "in the last 10 seconds."), body: function () {
          return S.lines([
            d.curve && F.sum(d.curve.own) > 0 && { q: "Before that", a: "It ran in the last five minutes, with up to " + watt(Math.max.apply(null, d.curve.own)) },
            { q: "Look for another one", a: "All functions, the biggest first", href: v.link("functions", { fn: null, find: 1 }) }]);
        } };
      }
      const share = W.parts(d.w / d.flow.total), most = !top ? "" : top.itself ? (top.w > 0.97 * d.w ? " It burns all of that itself." : " It burns " + W.parts(top.w / d.w) + " of that itself.") : " " + first(W.parts(top.w / d.w)) + " of that goes into " + W.fn(top.name) + ".";
      return { title: name, sub: "About " + W.watts(d.w) + " watts, " + share + " of what this processor " + (v.past ? "drew." : "draws.") + most, body: function (w, height) {
        const below = S.lines(facts(d, v, home), { style: "--first:260px" });
        return [v.phone || w < 760 ? callList(d, v, calls) : callPicture(d, v, w, height, calls, home), below];
      } };
    },
  };

  // cap starts a sentence. The name of a function stays as it is.
  const cap = function (s) { return / /.test(s) ? s.charAt(0).toUpperCase() + s.slice(1) : s; };

  const first = function (s) { return s.charAt(0).toUpperCase() + s.slice(1); };

  // whereIs finds the requests (and the work outside of them) that a function runs for.
  function whereIs(flow, name) {
    const out = [];
    for (const p of flow.programs) {
      for (const s of p.steps) {
        if (s.kind !== "request" && s.kind !== "outside") continue;
        let w = 0;
        (function walk(x) {
          if (x.kind === "function" && x.name === name) w += x.w;
          else {
            for (const b of x.burned) if (b.name === name) w += b.w;
            x.steps.forEach(walk);
          }
        })(s);
        if (w > 0) out.push({ step: s, w: w });
      }
    }
    return out.sort(function (a, b) { return b.w - a.w; });
  }

  // callPicture draws the function's power over time and everything it calls. Black is where
  // the energy is burned. A piece that goes on but has no more room ends yellow.
  function callPicture(d, v, w, height, calls, home) {
    const top = 26, x0 = Math.round(0.264 * w), col = clamp(0.136 * w, 130, 240), rib = clamp(0.026 * w, 20, 44), leaf = 22, names = clamp(0.15 * w, 150, 250);
    const deep = Math.max(1, Math.floor((w - 32 - x0 - col - rib - leaf - 10 - names) / (col + rib)) + 1), X = function (c) { return x0 + c * (col + rib); };
    const own = d.curve ? F.into(F.smooth(d.curve.own), d.w) : [], high = Math.max.apply(null, own.concat(d.w));
    const K = clamp((height - 250) / high, 0, 420 / d.w), P = new Picture(w, 0), base = top + (high - d.w) * K, bottom = base + d.w * K;
    let low = bottom;
    if (d.curve && own.length > 1) {
      const t0 = d.curve.times[0], t1 = d.curve.times[own.length - 1], xt = function (t) { return (x0 - 16) * (t - t0) / (t1 - t0); };
      const line = own.map(function (x, i) { return [xt(d.curve.times[i]), bottom - x * K]; }).concat([[x0, base]]);
      P.area(line, [[0, bottom], [x0, bottom]], "mark");
      P.line(line.concat([[X(0) + col, base]]), { w: 1.75 });
      P.text(32, bottom + 10, W.clock(t0));
      const began = F.started(d.curve.times, d.curve.own);
      if (began && xt(began) > 90) P.line([[xt(began), base], [xt(began), bottom]], { dash: "1 4" }).text(xt(began) + 7, bottom + 10, W.clock(began));
    }
    P.band(x0, base, col, d.w * K, "mark", { name: W.fn(d.name), value: W.watts(d.w), on: true, title: d.name, key: "self", note: home.length && home[0].step.kind === "request" ? "Answers " + W.request(home[0].step.name) + " requests" : "" });
    P.line([[x0, base - 26], [x0, bottom]], { w: 1.75 }).text(x0 + 12, bottom + 10, v.past ? W.clock(v.past.from) : "Now", { cls: "ink" });

    const place = function (list, c, from, to) { // list: the calls of the piece in column c
      const x = X(c + 1), max = c ? 5 : 7;
      let shown = list.slice();
      if (shown.length > max) shown = shown.slice(0, max - 1).concat([{ name: "", few: shown.length - max + 1, w: F.sum(shown.slice(max - 1), by("w")), kids: new Map() }]);
      let a = from, b = to;
      for (const k of shown) {
        const high = k.w * K, ends = k.itself || !k.kids.size || k.self > 0.97 * k.w, last = ends || k.few || c + 1 >= deep;
        const o = { name: k.itself ? W.fn(k.name) + " itself" : k.few ? W.count(k.few, "more", "more") : W.fn(k.name), value: W.watts(k.w), few: !!k.few, key: "c" + c + from + k.name + (k.itself ? "i" : ""),
          title: k.few ? "" : (k.via ? "through " + k.via + "\n" : "") + k.name + "\nabout " + watt(k.w) + ", " + W.percent(k.w / d.w) + " of " + W.fn(d.name), href: k.itself || k.few ? null : v.link("function", { fn: k.name }) };
        let used = high;
        P.ribbon(X(c) + col, a, x, b, high, "mark");
        if (last) {
          P.rect(x, b, leaf, high, ends || k.few ? "burn" : "mark").label(x, b - 3, leaf + 10 + col + 60, Math.max(17, Math.min(high + 6, 44)), Object.assign(o, { left: leaf + 10, right: 0 }));
        } else {
          P.band(x, b, col, high, "mark", o);
          if (high < 9) P.label(x, b + high, col, 17, o);
          used = Math.max(high, place(F.calls(k), c + 1, b, b));
        }
        a += high;
        b += Math.max(used, 14) + 7;
      }
      low = Math.max(low, b);
      return b - to - 7;
    };
    place(calls, 0, base, base);
    P.height = Math.max(bottom + 40, low + 10);
    return P.node();
  }

  // callList is the same for a phone.
  function callList(d, v, calls) {
    return h("div", { class: "plain bars" }, calls.slice(0, 9).map(function (k) {
      return h(k.itself ? "p" : "a", { href: k.itself ? null : v.link("function", { fn: k.name }), key: k.name + (k.itself ? "i" : "") }, h("b", null, k.itself ? W.fn(k.name) + " itself" : W.fn(k.name)), h("i", null, watt(k.w)),
        h("span", { class: "bar" }, h("span", { style: "width:" + (100 * k.w / d.w).toFixed(1) + "%", class: k.itself || k.self > 0.97 * k.w ? "burn" : "mark" })));
    }));
  }

  // facts are what else there is to say about a function.
  function facts(d, v, home) {
    const mine = L.versionOf(v.oc, d.name), race = v.raceOf(d.name), total = F.sum(d.callers, by("j")), rows = [];
    if (mine) {
      const a = L.advise(mine.slot), active = mine.slot.active.name === mine.version.name;
      if (active && a.better) rows.push({ q: "There is a better version", a: mine.slot.label + " has a version called " + a.better.label + ". " + (race ? "In the last race it needed " + race.pct + "% less energy per request" : a.better.about), href: v.link("compare", { kind: "versions" }) });
      else rows.push({ q: mine.slot.label + ": " + mine.version.label, a: mine.version.about, href: v.link("compare", { kind: "versions" }) });
    }
    if (d.w > 0 && !d.name.startsWith("[")) rows.push({ q: "What if it were cheaper?", a: "Every 10% less would save about " + watt(d.w / 10) + ", a prediction", href: v.link("whatif", { fn: d.name }) });
    if (d.callers.length) {
      rows.push({ q: "Called by", a: d.callers.slice(0, 4).map(function (c, i) { return [i ? ", " : "", h("a", { href: v.link("function", { fn: c.name }), title: c.name }, W.fn(c.name)), d.callers.length > 1 ? " " + W.percent(c.j / total) : ""]; }).concat(d.callers.length > 4 ? [" and " + (d.callers.length - 4) + " more"] : []) });
    }
    if (home.length > 1) rows.push({ q: "It runs for", a: home.slice(0, 4).map(function (x) { return W.step(x.step, v.oc) + " " + W.percent(x.w / F.sum(home, by("w"))); }).join(", ") });
    const began = d.curve && F.started(d.curve.times, d.curve.own);
    if (began) rows.push({ q: "Before " + W.clock(began), a: "It did not run, or used almost nothing", href: v.link("compare", { t: Math.round(began / 1000) }) });
    if (d.pm > 0) {
      rows.push({ q: "How sure is that?", a: "Between " + W.watts(Math.max(0, d.w - d.pm)) + " and " + watt(d.w + d.pm) + ", from " + W.count(d.samples, "sample") + (d.pm > 0.2 * d.w ? ". A longer time makes it surer" : ""), href: v.link("sure") });
    }
    const pids = Array.from(new Set(d.rows.map(by("pid")))), files = Array.from(new Set(d.rows.map(by("module")).filter(Boolean)));
    rows.push({ q: "In numbers", a: L.fmtJ(d.w * d.seconds) + " in " + W.span(1000 * d.seconds) + ", " + L.fmtJ(d.self * d.seconds) + " of it burned in the function itself. " + L.fmtWeight(F.sum(d.rows, by("total_weight")), d.event) + ". " +
      (files.length ? files.join(", ") + ", " : "") + (pids.length > 3 ? pids.length + " processes" : pids.length > 1 ? "processes " + pids.join(", ") : "process " + pids[0]) + "." });
    rows.push({ q: "Where it is in the stacks", a: "Every place where it is called", href: v.link("stacks", { q: d.name, fn: null }) });
    return rows;
  }

  // --- All functions ---

  const SORT = { self: "burned itself", total: "with callees", name: "name", program: "program" };
  const WINDOWS = { "10s": "last 10 seconds", "1m": "last minute", "5m": "last five minutes" };

  pages.functions = {
    load: async function (ask, v) {
      const m = v.memory, win = v.past ? v.window : "window=" + (m.window || "10s");
      const again = !m.lines || Date.now() - m.linesAt > 5000 || m.linesFor !== v.filter;
      const all = await Promise.all([ask("/functions?n=0&" + win + v.filter), ask("/processes?" + win), again && !v.past ? ask("/functions?window=5m&points=60&n=120" + v.filter) : null]);
      if (all[2]) Object.assign(m, { lines: linesOf(all[2]), linesAt: Date.now(), linesFor: v.filter });
      return { rows: rowsOf(all[0].functions, F.secondsOf(all[0].window)), programs: all[1].processes, active: all[0].window.shown_j / F.secondsOf(all[0].window), lines: v.past ? new Map() : m.lines };
    },
    draw: function (d, v) {
      const m = v.memory, sort = m.sort || "self", q = m.q === undefined ? v.route.q || "" : m.q;
      const rows = L.sortRows(d.rows, sort, sort === "self" || sort === "total" ? !m.up : !!m.up, by("key"));
      const top = d.rows.reduce(function (a, b) { return !a || b[sort === "total" ? "total" : "self"] > a[sort === "total" ? "total" : "self"] ? b : a; }, null);
      const found = q ? rows.filter(function (r) { return L.matches(r.name, q) || L.matches(r.program, q); }) : rows, shown = m.all ? found : found.slice(0, 40);
      const set = function (key, value) { return function () { m.up = key === "sort" && m.sort === value ? !m.up : false; m[key] = value; v.redraw(); }; };
      const pick = function (value, options, change, label) { return h("select", { "aria-label": label, value: value, onchange: function (e) { change(e.target.value); } }, Object.keys(options).map(function (k) { return h("option", { value: k, selected: k === value }, options[k]); })); };
      const programs = { "": "All programs" };
      d.programs.forEach(function (p) { programs[p.comm + "\n" + p.service] = W.program(p, v.oc) + (p.service && p.service !== p.comm && p.service !== "/" ? " (" + p.service + ")" : ""); });
      const mine = v.route.comm ? v.route.comm + "\n" + (v.route.service || "") : "";
      if (mine && !programs[mine]) programs[mine] = W.program({ comm: v.route.comm }, v.oc);
      const all = Math.max.apply(null, d.rows.map(by("total")).concat(0.01));
      return {
        title: !top ? "No function ran" : cap(W.fn(top.name)) + (sort === "total" ? " and what it calls use the most" : " burns the most by itself"),
        sub: [pick(mine, programs, function (x) { const p = x.split("\n"); v.go(v.link("functions", { comm: p[0], service: p[1], pid: null })); }, "Program"), ", ",
          v.past ? W.clock(v.past.from) + " to " + W.clock(v.past.to) : pick(m.window || "10s", WINDOWS, function (x) { m.window = x; v.refresh(); }, "Time"), ", sorted by ", pick(sort, SORT, function (x) { set("sort", x)(); }, "Order"), ". " + W.count(d.rows.length, "function") + " ran."],
        find: { value: q, hint: "Find a function", said: q ? W.count(found.length, "function") + ", " + watt(F.sum(found, by("self"))) + " by themselves" : "", set: function (x) { m.q = x; v.redraw(); } },
        body: function (w) {
          const bw = clamp(0.2 * w, 0, 420), sw = Math.round(clamp(0.19 * w, 0, 380)), K = (bw - 20) / all;
          const head = function (key, words, cls) { return h("th", { class: cls, "aria-sort": sort === key ? "descending" : null }, h("button", { onclick: set("sort", key) }, words)); };
          return [!found.length ? null : h("table", { class: "functions" }, h("thead", null, h("tr", null, head("name", "Function"), head("program", "Program", "prog"), head("self", "Itself", "num"), head("total", "With callees", "num wide"),
              bw > 120 && w > 1000 ? h("th", { class: "bars" }, h("i", { class: "key burn" }), "burned itself", h("i", { class: "key" }), "with callees") : null, !v.past && sw > 120 && w > 1000 ? h("th", { class: "line" }, "Last five minutes") : null)),
            h("tbody", null, shown.map(function (r) {
              const on = top && r.key === top.key, line = d.lines && d.lines.get(r.key);
              return h("tr", { key: r.key }, h("td", null, h("a", { href: v.link("function", { fn: r.name, comm: r.comm, service: r.service, pid: v.route.pid }), title: r.name + (r.module ? "\n" + r.module : ""), class: on ? "hl" : "" }, W.fn(r.name)), h("small", null, W.program(r, v.oc))),
                h("td", { class: "prog" }, W.program(r, v.oc)), h("td", { class: "num" }, W.watts(r.self), h("small", null, W.plusMinus(r.self, r.selfPm))), h("td", { class: "num wide" }, W.watts(r.total), h("small", null, W.plusMinus(r.total, r.totalPm))),
                bw > 120 && w > 1000 ? h("td", { class: "bars" }, spark(bw, [["f-p3", box(0, r.total * K)], ["f-burn", box(0, r.self * K)]], 14)) : null,
                sw > 120 && w > 1000 ? h("td", { class: "line" }, line ? spark(sw, [[on ? "f-mark" : "f-p3", shape(line, sw)]], 24) : null) : null);
            }))),
          found.length > shown.length ? h("p", { class: "more" }, h("button", { onclick: function () { m.all = true; v.redraw(); } }, "Show all " + found.length)) : null,
          found.length ? null : h("p", { class: "note" }, q ? "No function has “" + q + "” in its name." : "Nothing of this ran in the time you chose.")];
        },
      };
    },
  };

  const box = function (x, w) { return "M" + x.toFixed(1) + " 0h" + Math.max(0.5, w).toFixed(1) + "v14h" + (-Math.max(0.5, w)).toFixed(1) + "z"; };
  const spark = function (w, shapes, high) { return h("svg", { width: w, height: high, "aria-hidden": "true" }, shapes.map(function (s) { return h("path", { class: s[0], d: s[1] }); })); };
  const shape = function (line, w) {
    const max = Math.max.apply(null, line) || 1, n = line.length - 1 || 1;
    return "M0 24L" + line.map(function (x, i) { return (i / n * w).toFixed(1) + " " + (24 - 22 * x / max).toFixed(1); }).join("L") + "L" + w + " 24z";
  };

  // rowsOf adds up the processes of a program: one row per function and program, in watts.
  function rowsOf(functions, seconds) {
    const all = new Map();
    for (const f of functions) {
      const key = f.function + "|" + f.module + "|" + f.comm + "|" + f.service;
      let r = all.get(key);
      if (!r) all.set(key, r = { key: key, name: f.function, module: f.module, comm: f.comm, service: f.service, program: f.comm, self: 0, total: 0, selfPm: f.self_margin_j / seconds, totalPm: f.total_margin_j / seconds });
      else {
        r.selfPm = F.both(r.selfPm, f.self_margin_j / seconds);
        r.totalPm = F.both(r.totalPm, f.total_margin_j / seconds);
      }
      r.self += f.self_j / seconds;
      r.total += f.total_j / seconds;
    }
    return Array.from(all.values());
  }

  function linesOf(answer) {
    const all = new Map();
    for (const f of answer.functions) {
      const key = f.function + "|" + f.module + "|" + f.comm + "|" + f.service, old = all.get(key);
      all.set(key, old ? old.map(function (x, i) { return x + f.self_curve[i]; }) : f.self_curve);
    }
    return all;
  }

  // --- Stacks ---

  pages.stacks = {
    every: 2,
    load: async function (ask, v) {
      const a = await ask("/flame?" + v.window + v.filter);
      return { stacks: a.stacks, seconds: F.secondsOf(a.window), tree: L.buildFlameTree(a.stacks) };
    },
    draw: function (d, v) {
      const m = v.memory, q = m.q === undefined ? v.route.q || "" : m.q, self = new Map();
      for (const s of d.stacks) {
        const leaf = s.frames[s.frames.length - 1];
        if (leaf) self.set(leaf, (self.get(leaf) || 0) + s.energy_j / d.seconds);
      }
      const top = Array.from(self).sort(function (a, b) { return b[1] - a[1]; })[0], hits = q ? L.searchFlame(d.stacks, q) : null;
      const zoomed = L.findPath(d.tree, m.zoom), total = d.tree.value / d.seconds;
      const go = function (path) { m.zoom = path; m.over = null; v.redraw(); };
      return {
        title: top ? cap(W.fn(top[0])) + " burns the most: about " + W.watts(top[1]) + (top[1] === 1 ? " watt" : " watts") : "No stacks",
        sub: !top ? "Nothing of this ran in the time you chose." : "Read from left to right, who calls whom. A " + (v.dark ? "white" : "black") + " edge is energy burned right there, all of them together are " + W.watts(total) + " watts.",
        find: { value: q, hint: "Find a function", said: hits ? (hits.functions ? watt(hits.j / d.seconds) + " run through " + W.count(hits.functions, "function") : "Not in these stacks") : "", set: function (x) { m.q = x; v.redraw(); } },
        body: function (w, height) {
          const high = height - 44, got = F.stackBoxes(d.tree, zoomed.path, d.seconds, 0.6 * (zoomed.node.value / d.seconds) / high), K = high / (got.total || 1);
          const cols = got.boxes.reduce(function (a, b) { return Math.max(a, b.col + 1); }, 1), cw = Math.max(150, Math.floor(w / Math.max(cols, 5))), P = new Picture(Math.max(w, cols * cw), high);
          got.boxes.forEach(function (b, i) {
            const hot = q ? b.names.some(function (n) { return L.matches(n, q); }) : top && b.name === top[0], y = b.y * K, bh = b.h * K, x = b.col * cw, left = b.col ? 10 : v.phone ? 16 : 32;
            P.rect(x, y, cw - 1, bh - Math.min(1, 0.3 * bh), hot ? "mark" : b.col % 2 ? "p1" : "p2");
            if (b.self * K > 0.6) P.rect(x + cw - 8, y + bh - b.self * K, 7, b.self * K - Math.min(1, 0.3 * bh), "burn");
            if (bh > 10.5) P.label(x, y, cw - 1, bh - 1, { name: (b.names.length > 1 ? "… " : "") + (b.kind === "process" ? b.name : W.fn(b.name)), value: W.watts(b.h), on: hot, ink: hot ? "onmark" : "", left: left, right: 16, key: b.path.join("|"), href: v.hash || "#stacks", title: b.names.join("\n"), cls: "box" });
          });
          const at = function (e) { // the box under the pointer, or the one that the keyboard chose
            const r = e.currentTarget.getBoundingClientRect(), x = e.clientX - r.left, y = e.clientY - r.top, named = e.detail === 0 && e.target.closest(".box");
            return got.boxes.find(function (b) { return named ? b.names.join("\n") === named.title && Math.abs(b.y * K - parseFloat(named.style.top)) < 1 : x >= b.col * cw && x < (b.col + 1) * cw && y >= b.y * K && y < (b.y + b.h) * K; });
          };
          const say = function (b) { return b ? b.name + ": about " + watt(b.h) + ", " + W.percent(b.h / total) + (b.self > 0.004 ? ". " + watt(b.self) + " burned right there" : "") : ""; };
          const pic = P.node({
            style: "height:" + high + "px;width:" + P.width + "px;cursor:pointer",
            onmousemove: function (e) { const b = at(e); if (b !== m.over) { m.over = b; document.getElementById("over").textContent = say(b); } },
            onmouseleave: function () { m.over = null; document.getElementById("over").textContent = ""; },
            onclick: function (e) { const b = at(e); e.preventDefault(); if (b) go(b.path.join("|") === zoomed.path.join("|") ? b.path.slice(0, -b.names.length) : b.path); },
          });
          const last = zoomed.path[zoomed.path.length - 1];
          return [h("div", { class: "wide", tabindex: 0, "aria-label": "Stacks, from left to right" }, pic), h("p", { class: "crumbs" },
            zoomed.path.length ? [h("button", { onclick: function () { go([]); } }, "All stacks"), h("button", { onclick: function () { go(zoomed.path.slice(0, -1)); } }, "One step back"),
              L.frameKind(last) === "user" && zoomed.path.length > 1 ? h("a", { href: v.link("function", { fn: last }) }, "More about " + W.fn(last)) : null] : top ? h("span", null, "Click a piece to look closer.") : null,
            h("span", { id: "over" }, say(m.over)))];
        },
      };
    },
  };
})(window);
