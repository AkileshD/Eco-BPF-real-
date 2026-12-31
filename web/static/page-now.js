// page-now.js: the pages that show the whole machine as one stream of energy: Now, What if,
// Outside requests and the presentation. From left to right: the last minutes, the programs,
// the parts of the biggest one, and the functions that burn it (black). One watt has the same
// height everywhere on a page, and yellow is what the headline talks about.
(function (root) {
  "use strict";
  const F = root.EcoFlow, W = root.EcoWords, h = root.EcoView.h, Picture = root.EcoDraw.Picture, widthOf = root.EcoDraw.widthOf;
  const pages = root.EcoPages = root.EcoPages || {};
  const clamp = function (x, a, b) { return Math.max(a, Math.min(b, x)); };

  // --- What the pages ask the agent for ---

  // loadStream gets the energy flow, the subject of the page and its power over time.
  async function loadStream(ask, v) {
    const flow = F.read(await ask("/flow?" + v.window));
    const r = v.route, want = r.pid ? { pid: Number(r.pid) } : r.comm ? { comm: r.comm, service: r.service } : null;
    if (want && r.step) want.steps = [r.step];
    const s = v.memory.last = F.subject(flow.programs, want, v.memory.last);
    const d = { flow: flow, s: s, main: s && (s.fn || s.step || s.program), curve: null, since: null };
    if (!flow.intervals) return d;
    const who = s ? "&comm=" + encodeURIComponent(s.program.comm) + (s.program.service ? "&service=" + encodeURIComponent(s.program.service) : "") : "";
    if (v.past) {
      if (v.health && v.health.history) d.curve = pastCurve(await ask("/programs?points=120&from=" + v.iso(v.past.from - 3600000) + "&to=" + v.iso(v.past.to)), s);
    } else {
      const named = d.main && (d.main.kind === "function" || d.main.kind === "request");
      const a = await ask("/functions?window=5m&points=300&n=" + (named ? 0 : 1) + who + (named ? "&function=" + encodeURIComponent(d.main.name) : ""));
      const c = a.window.curve;
      d.curve = { times: c.times.map(Date.parse), total: c.package_w, idle: c.idle_w, program: s ? c.shown_w : null, main: null };
      if (named) d.curve.main = c.times.map(function (_, i) { return F.sum(a.functions, function (f) { return f.total_curve[i]; }); });
      else if (s && d.main === s.program) d.curve.main = d.curve.program;
      d.since = sinceWhen(d, v);
    }
    return d;
  }

  // pastCurve is the hour before a time that was picked in History.
  function pastCurve(a, s) {
    const p = s && a.programs.find(function (p) { return p.comm === s.program.comm && (!s.program.service || p.services.includes(s.program.service)); });
    return { times: a.curve.times.map(Date.parse), total: a.curve.package_w, idle: a.curve.idle_w, program: p ? p.curve : null, main: null };
  }

  // sinceWhen finds out since when the subject runs like this: from the version switches that
  // On Campus reports, or from the curves alone.
  function sinceWhen(d, v) {
    const c = d.curve, swap = d.s && d.s.fn && v.swaps().filter(function (w) { return w.func === d.s.fn.name && Date.parse(w.time) > c.times[0]; }).pop();
    if (swap) return { t: Date.parse(swap.time), started: true };
    const began = c.main && F.started(c.times, c.main);
    if (began) return { t: began, started: true };
    return F.change(c.times, c.total);
  }

  // --- Drawing ---

  // minutes draws the power until now as layers: idle, the other programs, the program, and
  // the subject. x0 to x1 are its edges, long is the time that it covers.
  function minutes(P, d, x0, x1, Y, plate, long) {
    const c = d.curve, now = d.flow, n = c ? c.times.length : 0;
    if (!n) return { line: [[x1, Y(now.total)]], x: function () { return x1; }, from: 0, colour: function () { return "ink"; } };
    const t1 = c.times[n - 1], t0 = c.times[0] - (t1 - long) < 0.02 * long ? c.times[0] : t1 - long;
    const x = function (t) { return x0 + (x1 - plate - x0) * (t - t0) / (t1 - t0 || 1); };
    // Where something is missing, the layers drop to the floor and the line ends.
    const gaps = F.runs(c.times).slice(1).reverse(), floorAt = function (t) { return [x(t), Y(0)]; };
    const layer = function (list, last, line) {
      const out = list.map(function (w, i) { return [x(c.times[i]), Y(w)]; }).concat([[x1, Y(last)]]);
      gaps.forEach(function (r) {
        const again = [x(r.start), Y(list[r.from])];
        out.splice.apply(out, [r.from, 0].concat(line ? [null, again] : [floorAt(c.times[r.from - 1]), floorAt(r.start), again]));
      });
      return out;
    };
    const total = F.into(F.smooth(c.total), now.total);
    const under = function (list, w) { // the top of what lies below a part that hangs from the top
      const l = list ? F.into(F.smooth(list), w) : null;
      return total.map(function (t, i) { return l ? Math.max(0, t - l[i]) : t; });
    };
    const idle = c.idle.map(function (w, i) { return Math.min(w, total[i]); }), pw = d.s ? d.s.program.w : 0, mw = d.main ? d.main.w : 0;
    const others = under(c.program, pw).map(function (w, i) { return Math.max(w, idle[i]); }), rest = under(c.main, mw);
    const floor = [floorAt(c.times[0]), [x1, Y(0)]];
    const most = total.indexOf(Math.max.apply(null, total));
    if (Y(total[most]) < 0) { // the picture cuts it off, so its height stands beside it
      let a = most, b = most;
      while (a > 0 && Y(total[a - 1]) < 20) a--;
      while (b < n - 1 && Y(total[b + 1]) < 20) b++;
      const before = x(c.times[a]) > 90;
      P.text(before ? x(c.times[a]) - 8 : x(c.times[b]) + 8, 2, "up to " + watt(total[most]), { right: before, cls: "ink" });
    }
    P.area(layer(idle, now.idle), floor, "p3").area(layer(others, now.total - pw), layer(idle, now.idle), "p1");
    if (c.program) P.area(layer(rest, now.total - (c.main ? mw : 0)), layer(others, now.total - pw), "p2");
    if (c.main) P.area(layer(total, now.total), layer(rest, now.total - mw), "mark");
    const high = layer(total, now.total), low = c.main ? layer(rest, now.total - mw) : high;
    // colour is what lies under a point: mark where the subject is, so a text there needs its ink
    const colour = function (px, py) {
      const i = high.findIndex(function (p) { return p[0] >= px; });
      return i >= 0 && py >= high[i][1] - 4 && py <= low[i][1] ? "onmark" : "ink";
    };
    return { line: layer(total, now.total, true), x: x, from: t0, colour: colour };
  }

  // sized says how the picture is divided. The highest moment of the last minutes should fit
  // too, but a big one that is over must not make everything else tiny: then it is cut off.
  function sized(w, height, d) {
    const total = d.flow.total, bottom = height - 58, high = d.curve ? Math.max.apply(null, F.smooth(d.curve.total)) : 0;
    const K = Math.max(0.55 * (bottom - 36) / total, Math.min((bottom - 36) / total, (bottom - 4) / high)), top = bottom - total * K;
    // On a small window the past gets less room, so that the names keep theirs.
    const x0 = Math.round(w * clamp(0.16 + 0.187 * (w - 900) / 540, 0.16, 0.347)), rib = clamp(0.028 * w, 20, 48), names = clamp(0.145 * w, 118, 270);
    return { top: top, bottom: bottom, K: K, x0: x0, rib: rib, gap: 9, names: names, col: (w - x0 - 3 * rib - 26 - 12 - names - 32) / 3 };
  }

  // stream draws the columns. cut is the part of the subject that is taken away (What if).
  function stream(P, d, v, g, cut) {
    const flow = d.flow, s = d.s, K = g.K, X = function (c) { return g.x0 + c * (g.col + g.rib); }, oc = v.oc;
    const about = function (x, more) { return Object.assign({ name: W.step(x, oc), value: W.watts(x.w), title: W.full(x, flow.total, oc), few: !!x.few, href: v.to(x, s && s.program) }, more); };
    const saved = s ? d.main.w * K * cut : 0, mainH = s ? d.main.w * K : 0;
    let y = g.top, low = g.bottom;

    // The programs, and idle below them. They are exactly as high as the reading.
    const others = F.group(flow.programs.filter(function (p) { return !s || p !== s.program; }), 15 / K);
    if (flow.unsplit > 0.005 * flow.total) others.push({ kind: "other", name: "No samples", w: flow.unsplit });
    if (s) y += s.program.w * K;
    for (const p of others) {
      P.band(g.x0, y + 1, g.col, p.w * K - 2, "p1", about(p, { key: "p" + p.name, href: v.to(p) }));
      y += p.w * K;
    }
    P.band(g.x0, y, g.col, flow.idle * K, "p3", { name: "Idle", value: W.watts(flow.idle), note: "What this processor uses when nothing runs", href: v.link("sure"), title: "Idle: known from ecobpf calibrate or -idle-watts", key: "idle" });
    if (!s) return { right: g.x0 + g.col, low: g.top };

    // The first piece of every column is what the subject flows through, so its top is yellow.
    // spot is the place for its name: in the yellow if there is room, else in what is below that,
    // else under the piece. The program has the next one there, so its name goes above.
    const spot = function (x, c) {
      const yellow = mainH - saved, rest = x === d.main ? 0 : x.w * K - mainH;
      if (rest >= 18 && (cut || yellow < 18)) return { from: mainH, height: rest };
      if (yellow >= 18) return { from: saved, height: yellow, ink: "onmark" };
      return c ? { from: mainH, height: 19 } : { from: -25, height: 20 };
    };
    const main = function (x, c, more) {
      const at = spot(x, c);
      P.label(X(c), g.top + at.from, g.col, at.height, about(x, Object.assign({ on: true, key: "m" + c, value: W.watts(x.w - d.main.w * cut), ink: at.ink }, more)));
    };

    // The chosen program, and column by column what it is made of. A piece that is too low for
    // a text gets it below.
    P.rect(g.x0, g.top + saved, g.col, s.program.w * K - saved, "p2");
    s.way.forEach(function (column, i) {
      const c = i + 1, parent = i ? s.way[i - 1][0] : s.program, items = [column[0]].concat(F.group(column.slice(1), Math.max(0.04 * parent.w, 3 / K)));
      let from = g.top, to = g.top;
      items.forEach(function (x, j) {
        const height = x.w * K, thin = height < 15, off = j ? 0 : saved;
        P.ribbon(X(c) - g.rib, from + off, X(c), to + off, height - off, j ? "p1" : "p2");
        if (j) P.rect(X(c), to, g.col, height, "p1").label(X(c), thin ? to + height : to, g.col, thin ? 17 : height, about(x, { key: "c" + c + x.kind + x.name }));
        else if (cut || x !== d.main) P.rect(X(c), to + off, g.col, height - off, "p2");
        const name = j ? null : spot(x, c);
        from += height;
        to += Math.max(thin ? height + 21 : height + g.gap, name ? name.from + name.height + 4 : 0);
      });
      low = Math.max(low === g.bottom ? 0 : low, to);
    });

    // The subject flows through all of it.
    const end = X(s.way.length) + g.col;
    P.rect(g.x0, g.top + saved, end - g.x0, mainH - saved, "mark");
    const service = s.program.service && s.program.service !== W.program(s.program, oc) ? s.program.service : "";
    main(s.program, 0, { note: cut ? "" : service, href: v.link("functions", { comm: s.program.comm, service: s.program.service }) });
    s.way.forEach(function (column, i) { main(column[0], i + 1, { note: !cut && column[0].kind === "request" ? W.fn(column[0].name) : "" }); });
    if (!cut) low = Math.max(low, burned(P, d.main, end, v, s.program, g, flow.total));
    return { right: end, low: low };
  }

  // burned draws where a piece of the stream ends: the functions that used it.
  function burned(P, piece, x, v, program, g, total) {
    const all = F.leaves(piece), list = all.length > 9 ? F.group(all, all[7].w) : F.group(all, 2 / g.K);
    const xb = x + g.rib, wide = P.width - xb - 32;
    let from = g.top, to = g.top;
    P.text(xb + 38, g.top - 28, "burned in");
    list.forEach(function (b) {
      const height = b.w * g.K, name = b.few ? W.step(b) : W.fn(b.name) + (b.name === piece.name ? " itself" : "");
      P.ribbon(x, from, xb, to, height, "mark").rect(xb, to, 26, height, "burn");
      P.label(xb, to - 2, wide, Math.max(17, Math.min(height + 4, 44)), { name: name, value: W.watts(b.w), few: !!b.few, left: 38, right: 0, key: "b" + b.name,
        title: W.full(Object.assign({ kind: "function" }, b), total), href: b.few ? v.link("functions", { comm: program.comm, service: program.service }) : v.to({ kind: "function", name: b.name }, program) });
      from += height;
      to += Math.max(height + 5, 20);
    });
    return to;
  }

  // frame draws what every such picture has: the edge of now, the times and the scale.
  function frame(P, past, g, d, v, end) {
    P.line(past.line.concat([[end, g.top]]), { w: 1.75 }).line([[g.x0, g.top - 26], [g.x0, g.bottom]], { w: 1.75 });
    if (past.from) P.text(32, g.bottom + 10, W.clock(past.from));
    P.text(g.x0 + 12, g.bottom + 10, v.past ? W.clock(v.past.from) + " to " + W.clock(v.past.to) : "Now", { cls: "ink" });
    // Switches belong in the picture only if this On Campus is one of the programs in it.
    const marks = v.past || !(v.oc && v.oc.comm) ? [] : v.swaps().filter(function (w) { return Date.parse(w.time) > past.from; }).map(function (w) { return { t: Date.parse(w.time), text: w.feature + " switched to " + w.to, short: "to " + w.to }; });
    if (d.since && !marks.some(function (m) { return Math.abs(m.t - d.since.t) < 5000; })) marks.push({ t: d.since.t, text: "", short: "" });
    let free = g.x0 - 8;
    marks.sort(function (a, b) { return b.t - a.t; }).forEach(function (m) {
      const x = past.x(m.t), room = function (s) { return x + 7 + 6.4 * (6 + s.length) < free; };
      P.line([[x, g.bottom - d.flow.total * g.K * 0.8], [x, g.bottom]], { dash: "1 4" });
      if (x > 84 && room("")) {
        P.text(x + 7, g.bottom + 10, W.clock(m.t) + " " + (room(m.text) ? m.text : room(m.short) ? m.short : ""));
        free = x;
      }
    });
    for (const w of [0.1, 0.2, 0.5, 1, 2, 5, 10, 20, 50, 100]) {
      if (w * g.K < 24 || g.x0 < 160) continue;
      const mid = g.top + 20 + w * g.K / 2, ink = past.colour(28, mid);
      if (ink === past.colour(100, mid)) P.scale(32, g.top + 20, w * g.K, W.count(w, "watt"), ink);
      break;
    }
  }

  // lines are the questions that lead on from a page, each with a short answer.
  function lines(rows, attrs) {
    return h("div", Object.assign({ class: "lines" }, attrs), rows.filter(Boolean).map(function (r) {
      return h(r.href ? "a" : "p", { href: r.href, onclick: r.onclick }, h("b", null, r.q), h("span", null, r.a));
    }));
  }

  // pick is a choice inside a sentence: options has its values with their words.
  function pick(value, options, change, label) {
    return h("select", { "aria-label": label, value: value, onchange: function (e) { change(e.target.value); } }, Object.keys(options).map(function (k) { return h("option", { value: k, selected: k === value }, options[k]); }));
  }

  const WINDOWS = { "10s": "last 10 seconds", "1m": "last minute", "5m": "last five minutes" };

  // under puts the lines into the free corner of a picture, or below it when it is taken.
  function under(P, rows, x, low, g) {
    const height = 46 * rows.length + 38;
    if (P.width - x - 32 > 430 && low < g.bottom - height) {
      P.texts.push(lines(rows, { style: "position:absolute;left:" + x + "px;right:32px;top:" + (g.bottom - height + 38) + "px" }));
      return null;
    }
    return lines(rows);
  }

  // --- Now ---

  function questions(d, v) {
    const s = d.s, here = s ? { comm: s.program.comm, service: s.program.service } : {};
    const can = s && s.fn && s.fn.kind === "function" && !s.fn.name.startsWith("[");
    if (!s && (v.route.comm || v.route.pid)) {
      return [{ q: "Did it run before?", a: "What every program used in the last day, and when", href: v.link("programs", { comm: null, service: null, pid: null }) },
        { q: "What runs now?", a: "Follow the program that uses the most", href: v.link("now", { comm: null, service: null, pid: null }) }];
    }
    return [
      can && { q: "What if it were cheaper?", a: "Half the energy would save about " + watt(d.main.w / 2) + ", a prediction", href: v.link("whatif", Object.assign({ fn: s.fn.name }, here)) },
      s && s.step && s.step.kind === "outside" && { q: "What runs without a visitor?", a: "Everything that " + W.program(s.program, v.oc) + " does outside of requests", href: v.link("outside", here) },
      d.since ? { q: "What changed at " + W.clock(d.since.t) + "?", a: changeWords(d), href: v.link("compare", { kind: "", t: Math.round(d.since.t / 1000) }) } :
        !v.past && { q: "What ran before?", a: v.health && v.health.history ? "The last 24 hours, minute by minute" : "The last minutes, compared with now", href: v.health && v.health.history ? v.link("history") : v.link("compare") },
      { q: "How sure is this?", a: watt(d.flow.total) + (v.mock ? " is made up (mock)" : " is read from the processor") + ". Everything else is an estimate", href: v.link("sure") },
    ].filter(Boolean);
  }

  const watt = function (w) { return W.watts(w) + " W"; };

  function changeWords(d) {
    const c = d.curve, at = c.times.findIndex(function (t) { return t > d.since.t; }), before = c.total.slice(Math.max(0, at - 40), Math.max(1, at - 1));
    const diff = d.since.started ? d.flow.total - F.sum(before) / before.length : d.since.after - d.since.before; // the same number as in the words above
    return Math.abs(diff) < 0.05 * d.flow.total ? "The processor draws about as much as before" : "The processor draws " + watt(Math.abs(diff)) + (diff > 0 ? " more" : " less") + " than before";
  }

  pages.now = {
    load: loadStream,
    draw: function (d, v) {
      const words = W.now(d.flow, d.s, { oc: v.oc, past: !!v.past, since: d.since, want: v.route.comm ? W.program({ comm: v.route.comm }, v.oc) : v.route.pid ? "Process " + v.route.pid : "" });
      return { title: words.title, sub: words.sub, body: function (w, height) {
        if (!d.flow.intervals || !(d.flow.total > 0)) {
          return !v.past ? null : lines([{ q: "Another time", a: "What was unusual in the last day", href: v.link("history", { at: null }) }, { q: "Back to now", a: "Everything that runs at the moment", href: v.link("now", { at: null }) }]);
        }
        return v.phone ? tall(d, v, w) : wide(d, v, w, height);
      } };
    },
  };

  function wide(d, v, w, height) {
    const g = sized(w, height, d), P = new Picture(w, height);
    const past = minutes(P, d, 0, g.x0, function (x) { return g.bottom - x * g.K; }, 16, v.past ? 3600000 : v.long);
    const at = stream(P, d, v, g, 0);
    frame(P, past, g, d, v, at.right);
    const below = under(P, questions(d, v), g.x0 + g.col + g.rib + 12, at.low, g);
    return [P.node(), below];
  }

  // tall is the same picture for a phone: the pieces lie below each other.
  function tall(d, v, w) {
    const flow = d.flow, s = d.s, x0 = Math.round(0.287 * w), K = clamp(420 / flow.total, 6, 60), min = 22 / K;
    const high = d.curve ? Math.max.apply(null, F.smooth(d.curve.total)) : 0, top = 14 + clamp((high - flow.total) * K, 0, 70); // room for a higher moment
    const rows = [];
    const add = function (x, colour, program) { rows.push({ x: x, colour: colour, program: program }); };
    if (s) {
      for (let i = s.way.length - 1; i >= 0; i--) {
        const parent = i ? s.way[i - 1][0] : s.program;
        const others = s.way[i].slice(1), w = F.sum(others, function (x) { return x.w; });
        if (i) add({ kind: "rest", of: parent, name: parent.name, label: "The rest of " + W.step(parent, v.oc), w: w }, "p2", s.program);
        else F.group(others, Math.max(min, 0.05 * parent.w)).forEach(function (x) { add(x, "p2", s.program); });
      }
    }
    F.group(flow.programs.filter(function (p) { return !s || p !== s.program; }), min).forEach(function (p) { add(p, "p1"); });
    if (flow.unsplit > 0.005 * flow.total) add({ kind: "other", name: "No samples", w: flow.unsplit }, "p1");
    const names = s ? [s.program].concat(s.way.map(function (c) { return c[0]; })) : [], first = s ? Math.max(d.main.w * K, 27 * names.length + 50) : 0;
    const height = function (r) { return Math.max(20, r.x.w * K); }, bottom = top + first + F.sum(rows, height) + Math.max(24, flow.idle * K);
    const P = new Picture(w, bottom + 34), scale = (bottom - top) / flow.total;
    const past = minutes(P, d, 0, x0, function (x) { return bottom - x * scale; }, 8, v.past ? 3600000 : v.long);
    let y = top;
    if (s) {
      P.rect(x0, y, w - x0, first, "mark");
      names.forEach(function (x, i) {
        const last = i === names.length - 1;
        P.label(x0, y + 10 + 27 * i, w - x0, 26, { name: W.step(x, v.oc), value: W.watts(x.w), on: last, ink: "onmark", size: last ? 17 : 15, right: 16, key: "n" + i, href: i ? v.to(x, s.program) : v.link("functions", { comm: x.comm, service: x.service }) });
      });
      if (d.main.kind === "function") P.label(x0, y + 12 + 27 * names.length, w - x0, 30, { name: "What burns it", value: "", ink: "onmark", cls: "go", key: "burns", href: v.to(d.main, s.program) });
      y += first;
    }
    for (const r of rows) {
      P.band(x0, y + 0.5, w - x0, height(r) - 1, r.colour, { name: r.x.kind === "rest" && r.x.label || W.step(r.x, v.oc), value: W.watts(r.x.w), few: !!r.x.few || r.x.kind === "rest", right: 16, key: r.colour + r.x.kind + r.x.name, href: v.to(r.x, r.program) });
      y += height(r);
    }
    P.band(x0, y, w - x0, bottom - y, "p3", { name: "Idle", value: W.watts(flow.idle), right: 16, key: "idle", href: v.link("sure") });
    P.line(past.line.concat([[w, top]]), { w: 1.75 }).line([[x0, top - 12], [x0, bottom]], { w: 1.75 });
    if (past.from) P.text(16, bottom + 8, W.clock(past.from));
    P.text(x0 + 12, bottom + 8, v.past ? W.clock(v.past.from) : "Now", { cls: "ink" });
    return [P.node(), lines(questions(d, v))];
  }

  // --- What if ---

  pages.whatif = {
    nav: "now",
    load: async function (ask, v) {
      const d = await loadStream(ask, v);
      const fn = v.route.fn, is = function () { return d.s && d.s.fn && d.s.fn.name === fn; };
      if (fn && !is()) pin(d, fn);
      d.gone = fn && !is() ? fn : "";
      return d;
    },
    draw: function (d, v) {
      const cut = clamp(v.memory.cut === undefined ? 0.9 : v.memory.cut, 0, 1);
      if (d.gone || !d.main || !d.s.fn || !(d.main.w > 0)) {
        return { title: "What if " + (d.gone ? W.fn(d.gone) : "a function") + " were cheaper?", sub: (d.gone ? "It uses nothing right now, so nothing can be saved." : "This page needs a function that runs right now."), body: function () {
          return lines([d.gone ? { q: "The biggest one", a: "The function that uses the most right now", href: v.link("whatif", { fn: null, comm: null, service: null, pid: null }) } : null, { q: "Pick another one", a: "All functions, the biggest first", href: v.link("functions", { fn: null }) }].filter(Boolean));
        } };
      }
      const name = W.fn(d.main.name);
      return { title: "What if " + name + " were cheaper?", sub: "Drag the handle. The gap is power that this processor would no longer draw.", body: function (w, height) {
        const less = d.main.w * cut, race = v.raceOf(d.main.name);
        const rows = [
          race && { q: "Like " + race.to, a: race.pct + "% less energy in the last race: about " + watt(d.main.w * race.pct / 100) + " less", onclick: function () { v.memory.cut = race.pct / 100; v.redraw(); }, href: v.hash },
          { q: "Half as expensive", a: "About " + watt(d.main.w / 2) + " less", onclick: function () { v.memory.cut = 0.5; v.redraw(); }, href: v.hash },
          { q: "How sure is this?", a: "A prediction. It assumes that just as much work comes in, and that nothing else changes", href: v.link("sure") },
        ].filter(Boolean);
        const wide = !v.phone && w >= 960, g = wide && sized(w, height - 52, d), saved = wide ? less * g.K : 0, small = wide && saved <= 30;
        const handle = h("label", { class: "handle", key: "handle" }, h("span", null, "As now"), h("input", { type: "range", min: 0, max: 100, step: 1, value: Math.round(100 * cut), "aria-label": "How much less energy " + name + " needs, in percent",
          oninput: function (e) { v.memory.cut = e.target.value / 100; v.redraw(); } }), h("span", null, "Nothing"), h("b", null, "Needs " + Math.round(100 * cut) + "% less energy"), small ? h("b", null, watt(less) + " less, predicted") : null);
        const say = function (size) { return h("div", { class: "whatif", key: "say" }, h("strong", { style: "font-size:" + size + "px" }, watt(less).replace(" W", " watts") + " less"), h("p", null, "predicted, for the same work")); };
        if (!wide) return [handle, say(44), h("p", { class: "note" }, watt(d.flow.total - less) + " instead of " + watt(d.flow.total) + ", a prediction."), lines(rows)];
        const P = new Picture(w, height - 52);
        const past = minutes(P, d, 0, g.x0, function (x) { return g.bottom - x * g.K; }, 16, v.past ? 3600000 : v.long), at = stream(P, d, v, g, cut);
        frame(P, Object.assign({}, past, { line: past.line.slice() }), g, d, v, g.x0);
        P.line([[g.x0, g.top], [w, g.top]], { dash: "4 4", w: 1.25 }).line([[g.x0, g.top + saved], [w, g.top + saved]], { w: 1.75 });
        if (cut) P.text(w - 32, saved > 150 ? g.top + saved - 26 : g.top + saved + 8, watt(d.flow.total - less) + " predicted", { right: true, cls: "ink strong" });
        if (!small) { // the result stands in the gap
          const size = clamp(0.62 * (saved - 8), 18, 64), one = say(size);
          one.attrs.class += saved < 120 ? " short" : "";
          one.attrs.style = "position:absolute;left:" + (g.x0 + 24) + "px;top:" + (saved < 120 ? g.top + (saved - size) / 2 : g.top + 18) + "px";
          P.texts.push(one);
        }
        const below = under(P, rows, g.x0 + g.col + g.rib + 12, at.low, g);
        return [handle, P.node(), below];
      } };
    },
  };

  // pin makes one function the subject of a flow, wherever it is in its program.
  function pin(d, name) {
    for (const p of d.flow.programs) {
      let found = null;
      const all = [];
      (function walk(s) {
        if (s.name === name && s.kind === "function") {
          all.push(s);
          return;
        }
        s.steps.forEach(walk);
      })(p);
      if (all.length) found = { name: name, label: name, kind: "function", w: F.sum(all, function (s) { return s.w; }), steps: all[0].steps, burned: all[0].burned };
      else {
        const b = F.leaves(p).find(function (x) { return x.name === name; });
        if (b) found = { name: name, label: name, kind: "function", w: b.w, steps: [], burned: [b] };
      }
      if (!found) continue;
      const rest = p.w - found.w, way = [[found].concat(rest > 0.01 ? [{ kind: "rest", of: p, name: p.name, w: rest, steps: [], burned: [] }] : [])];
      d.s = { program: p, way: way, fn: found, step: found, server: false, names: [name] };
      d.main = found;
      if (d.curve) d.curve.program = d.curve.main = null;
      return;
    }
  }

  // --- Outside requests ---

  pages.outside = {
    nav: "programs",
    load: loadStream,
    draw: function (d, v) {
      const p = d.s && d.s.program, out = p && p.steps.find(function (x) { return x.kind === "outside"; });
      const name = p ? W.program(p, v.oc) : v.route.comm || "This program";
      if (!out || !p.steps.some(function (x) { return x.kind === "request"; })) {
        return { title: name + " answers no requests that EcoBPF knows", sub: "Work outside of requests can only be told apart in a server whose handlers have names, such as a Go web server.", body: function () {
          return lines([{ q: "What does it do?", a: "Its functions, the biggest first", href: v.link("functions") }]);
        } };
      }
      return { title: name + (v.past ? " used" : " uses") + " about " + W.watts(out.w) + " watts while nobody asks", sub: "No visitor causes this energy directly, so no request can explain it.", body: function (w, height) {
        const items = out.steps.slice().sort(F.steady), other = out.w - F.sum(items, function (x) { return x.w; });
        if (other > 0.01 * out.w) items.push({ kind: "few", few: Math.max(1, out.more), w: other, name: "", steps: [], burned: [] });
        const link = function (x) { return x.kind === "function" ? v.to(x, p) : null; };
        if (v.phone || w < 760) {
          return h("div", { class: "plain" }, items.map(function (x) { return h("p", null, h("b", null, h(link(x) ? "a" : "span", { href: link(x) }, W.step(x, v.oc))), h("i", null, watt(x.w)), h("small", null, outsideWords(x))); }));
        }
        const x0 = Math.round(0.25 * w), col = clamp(0.139 * w, 140, 230), rib = clamp(0.03 * w, 24, 50), low = height - 58;
        const most = d.curve && d.curve.program ? Math.max.apply(null, F.smooth(d.curve.program)) : 0;
        const K = Math.min(Math.max(0.55 * (low - 36) / p.w, Math.min((low - 36) / p.w, (low - 6) / most)), 150), top = Math.max(36, Math.min(low - p.w * K, 96)), bottom = top + p.w * K, P = new Picture(w, Math.max(height, bottom + 40));
        const small = { flow: { total: p.w, idle: 0 }, s: d.s, main: out, curve: d.curve && d.curve.program && { times: d.curve.times, total: d.curve.program, idle: d.curve.program.map(function () { return 0; }), program: d.curve.program, main: null } };
        const past = minutes(P, small, 0, x0, function (x) { return bottom - x * K; }, 16, v.past ? 3600000 : v.long);
        const x1 = x0 + col + rib, x2 = x1 + col + rib, oh = out.w * K, rest = p.w - out.w, gap = 30;
        P.rect(x0, top + oh, col, rest * K, "p2").rect(x0, top, x1 + col - x0, oh, "mark");
        const thin = oh < 20, at = thin ? top + oh : top, ink = thin ? "" : "onmark"; // the names stand on the yellow, or below it
        P.label(x0, at, col, thin ? Math.max(20, rest * K) : oh, { name: name, value: W.watts(p.w), on: true, ink: ink, key: "p", href: v.link("now", { comm: p.comm, service: p.service }) });
        P.label(x1, at, col, thin ? 20 : oh, { name: "Outside requests", value: W.watts(out.w), on: true, ink: ink, key: "o" });
        P.ribbon(x0 + col, top + oh, x1, top + oh + gap, rest * K, "p1", Math.max(4, rest * K - gap)).band(x1, top + oh + gap, col, Math.max(4, rest * K - gap), "p1", { name: "Answering requests", value: W.watts(rest), key: "r", href: v.link("now", { comm: p.comm, service: p.service }) });
        let from = top, to = top;
        const room = w - x2 - 70, linesOf = function (text, size, bold, room) { return Math.ceil(1.1 * widthOf(text, size, bold) / room); };
        items.forEach(function (x) {
          const height = x.w * K, why = outsideWords(x), high = 21 * linesOf(W.step(x, v.oc), 16, true, room - 40) + 21 * linesOf(why, 17, false, room); // of its text
          P.ribbon(x1 + col, from, x2, to, height, "mark").rect(x2, to, 24, height, "burn");
          P.texts.push(h(link(x) ? "a" : "div", { class: "why", key: x.kind + x.name, href: link(x), title: x.name, style: "left:" + (x2 + 38) + "px;top:" + Math.round(to + height / 2 - 11) + "px" }, h("b", null, W.step(x, v.oc)), h("i", null, W.watts(x.w)), h("small", null, why)));
          from += height;
          to += Math.max(height + 44, height / 2 + high, 66);
        });
        P.line(past.line.concat([[x1 + col, top]]), { w: 1.75 }).line([[x0, top - 26], [x0, bottom]], { w: 1.75 });
        P.text(32, bottom + 10, past.from ? W.clock(past.from) : "").text(x0 + 12, bottom + 10, "Now", { cls: "ink" });
        const mine = items.find(function (x) { return x.kind === "function"; });
        const g = { bottom: P.height - 20 };
        const below = under(P, [
          mine && { q: "Worth a look", a: W.fn(mine.name) + " is this program's own code: about " + watt(mine.w) + " that no visitor asked for", href: v.to(mine, p) },
          { q: "Everything else", a: watt(rest) + " go into answering requests", href: v.link("now", { comm: p.comm, service: p.service }) },
        ].filter(Boolean), x2, to, g);
        return [P.node(), below];
      } };
    },
  };

  // outsideWords says what a piece of work outside of requests is for.
  function outsideWords(x) {
    if (/garbage collector/.test(x.name)) return "Cleans up memory after the requests. Less garbage, less of this";
    if (/scheduler/.test(x.name)) return "Hands out work to the processor's cores";
    if (/HTTP/.test(x.name)) return "Reads requests and writes answers, before and after the handlers";
    if (x.kind === "function") return x.by ? "Runs in the background, started by " + W.fn(x.by) : "Runs in the background";
    return "";
  }

  // --- The presentation ---

  pages.present = {
    full: true,
    load: loadStream,
    slides: function (d, v) {
      const flow = d.flow, s = d.s, total = W.watts(flow.total) + " W";
      if (!s || !flow.intervals) return [{ title: ["Waiting for the first", "reading"], bands: [] }];
      const name = W.program(s.program, v.oc), rows = [];
      const rest = { name: s.way.length ? "The rest of " + name : "", w: s.program.w - d.main.w, colour: "p2" };
      const others = { name: "All other programs", w: flow.active - s.program.w, colour: "p1" }, idle = { name: "Idle, nothing runs", w: flow.idle, colour: "p3" };
      const say = function (a, b) { return [a, b]; };
      rows.push({ title: say("This processor draws", total.replace(" W", " watts") + " right now"), bands: [{ name: "Programs", w: flow.active, colour: "mark" }, idle] });
      rows.push({ title: say(name + " uses " + W.parts(s.program.w / flow.total), "of this processor's power"), bands: [{ name: name, w: s.program.w, colour: "mark" }, others, idle] });
      if (d.main !== s.program) rows.push({ title: say((d.main.kind === "function" ? "One function uses " : W.step(d.main, v.oc) + " uses ") + W.parts(d.main.w / flow.total), "of this processor's power"), bands: [{ name: W.step(d.main, v.oc), w: d.main.w, colour: "mark" }, rest, others, idle] });
      const race = d.main.kind === "function" && v.raceOf(d.main.name), pct = race ? race.pct : 50, left = d.main.w * (1 - pct / 100);
      if (d.main.kind === "function") rows.push({ title: say(race ? race.to + " does the same" : "At half the cost,", (race ? "with " + pct + "% less energy" : "about " + W.watts(d.main.w / 2) + " watts less")), note: race ? "The last race: both versions got the same requests. The watts are a prediction" : "A prediction, if everything else stays the same", gap: d.main.w - left,
        bands: [{ name: W.step(d.main, v.oc), w: left, colour: "mark" }, rest, others, idle] });
      rows.push({ title: say("Only the total is read,", "the split is an estimate"), note: "EcoBPF divides the " + total + " by who used the processor's cycles", bands: [{ name: v.mock ? "Made up (mock)" : "Read", w: flow.total, colour: "p2" }] });
      return rows;
    },
    draw: function (d, v) {
      const slides = pages.present.slides(d, v), at = clamp(v.memory.slide || 0, 0, slides.length - 1), s = slides[at];
      v.memory.slides = slides.length;
      v.memory.slide = at;
      return { bare: true, title: "", sub: "", body: function (w, height) {
        const long = Math.max(s.title[0].length, s.title[1].length), size = Math.min(clamp(Math.min(w / 15.5, height / 9.2), 26, 150), (w - (v.phone ? 28 : 112)) / (0.53 * long)), x0 = Math.round(w * (v.phone ? 0.2 : 0.39)), pad = v.phone ? 14 : 56;
        const small = clamp(0.24 * size, 12, 30);
        // A title that would reach the buttons at the top right begins below them.
        const down = v.phone ? 40 : 0.53 * size * s.title[0].length > w - 2 * pad - 11 * small - 80 ? Math.max(0, 36 + 1.4 * small - 0.6 * size) : 0;
        // The picture is below the title, also where the last minutes were higher than now.
        const room = Math.round(2.45 * size + 84 + (v.phone ? 0 : down)), bottom = height - 64, most = d.curve ? Math.max.apply(null, F.smooth(d.curve.total)) : 0;
        const K = (bottom - room) / (clamp(most, d.flow.total, 2 * d.flow.total) || 1), top = bottom - d.flow.total * K;
        const P = new Picture(w, height), Y = function (x) { return Math.max(room, bottom - x * K); };
        const parts = d.s ? [{ name: "", w: d.flow.total, colour: "mark" }] : [];
        const past = minutes(P, at === 0 || at === slides.length - 1 || !parts.length ? { flow: d.flow, s: null, main: null, curve: d.curve && Object.assign({}, d.curve, { program: null, main: null }) } :
          at === 1 ? Object.assign({}, d, { main: d.s.program, curve: d.curve && Object.assign({}, d.curve, { main: d.curve.program }) }) : d, 0, x0, Y, 14, v.long);
        let y = top + (s.gap || 0) * K;
        s.bands.forEach(function (b, i) {
          const high = b.w * K, big = i === 0 && high > 0.9 * size, fs = Math.min(big ? clamp(0.69 * size, 18, 0.62 * high) : clamp(0.31 * size, 13, Math.max(13, 0.8 * high)), (w - x0 - 1.5 * pad) / (0.56 * (b.name.length + 8)));
          P.rect(x0, y, w - x0, high, b.colour);
          const thin = high <= 12, above = thin && i === 0; // what the slide is about gets its name above it then
          if (!thin || above) P.texts.push(h("p", { class: "say " + (b.colour === "mark" && !above ? "onmark" : ""), key: "b" + i, style: "left:" + (x0 + pad / 2) + "px;right:" + pad + "px;top:" + (big ? y + Math.min(0.5 * size, (high - fs) / 2) : above ? top - 1.5 * fs : y + high / 2 - 0.6 * fs) + "px;font-size:" + fs + "px" }, h("span", null, b.name), h("b", null, W.watts(b.w) + " W")));
          y += high;
        });
        if (s.gap) P.line([[x0, top], [w, top]], { dash: "8 8", w: 2 });
        const thick = clamp(size / 28, 1.75, 5);
        if (s.bands.length) P.line(past.line.concat(s.gap ? [] : [[w, top]]), { w: thick }).line([[x0, top - 0.5 * size], [x0, bottom]], { w: thick });
        P.texts.push(h("h1", { class: "say", style: "left:" + pad + "px;top:" + (0.6 * size + down) + "px;font-size:" + size + "px" }, s.title[0], h("br"), s.title[1]));
        const note = s.note || (v.phone ? "" : "Now. ") + W.watts(d.flow.total) + " watts are " + (v.mock ? "made up (mock)" : "read from the processor") + ", the split is an estimate";
        if (!v.phone) P.text(pad, bottom + 14, past.from ? W.clock(past.from) : "", { style: "font-size:" + small + "px" });
        P.texts.push(h("p", { class: "said", style: "left:" + (v.phone ? pad : x0 + pad / 2) + "px;right:" + pad + "px;top:" + (bottom + 14) + "px;font-size:" + small + "px" }, note));
        P.texts.push(h("nav", { class: "slides", style: "right:" + pad + "px;font-size:" + small + "px" }, h("button", { onclick: function () { v.slide(-1); }, disabled: at === 0, "aria-label": "Slide before" }, "←"), h("span", null, at + 1 + " of " + slides.length), h("button", { onclick: function () { v.slide(1); }, disabled: at === slides.length - 1, "aria-label": "Next slide" }, "→"), h("a", { href: v.link("now") }, "Close")));
        return P.node();
      } };
    },
  };

  root.EcoStream = { loadStream, minutes, sized, stream, burned, frame, lines, pick, WINDOWS, under, watt, clamp };
})(window);
