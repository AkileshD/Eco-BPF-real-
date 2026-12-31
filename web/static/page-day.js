// page-day.js: the pages about longer times: History (what was unusual in the last day) and
// Programs (who used how much of it). Both need the agent's saved minutes, -history; without
// them they show the last minutes that the agent has in its memory.
(function (root) {
  "use strict";
  const F = root.EcoFlow, W = root.EcoWords, h = root.EcoView.h, Picture = root.EcoDraw.Picture, S = root.EcoStream;
  const pages = root.EcoPages, watt = S.watt, clamp = S.clamp;
  const HOUR = 3600000, SPANS = { "3h": "last 3 hours", "24h": "last 24 hours", "168h": "last 7 days" };
  const max = function (list) { return Math.max.apply(null, list.concat(0)); };

  // --- History ---

  pages.history = {
    every: 30,
    load: async function (ask, v) {
      if (!v.health || !v.health.history) return { none: true, now: await ask("/functions?window=5m&points=300&n=1") };
      const win = "?window=" + (v.memory.span || "24h"), all = await Promise.all([ask("/programs" + win + "&points=720"), ask("/spikes" + win + "&n=500"), ask("/odd" + win)]);
      return { programs: all[0], spikes: all[1], odd: all[2], events: F.eventsOf(all[1], all[2]) };
    },
    draw: function (d, v) {
      if (d.none) return noHistory(d, v);
      const m = v.memory, now = Date.parse(d.programs.to), events = d.events, chosen = events.find(function (e) { return e.key === m.chosen; }) || events.find(function (e) { return e.isNew; }) || F.highest(events);
      const pick = h("select", { "aria-label": "Time", value: m.span || "24h", onchange: function (e) { m.span = e.target.value; v.refresh(); } }, Object.keys(SPANS).map(function (k) { return h("option", { value: k, selected: k === (m.span || "24h") }, SPANS[k]); }));
      const words = eventWords(d, chosen, now, v);
      return { title: words.title, sub: [words.sub, " Shown: the ", pick, "."], body: function (w) {
        return [day(d, v, w, events, chosen, now), h("div", { class: "day" },
          events.length ? h("table", null, h("tbody", null, events.map(function (e) {
            return h("tr", { key: e.key, class: e === chosen ? "sel" : "", onclick: function () { m.chosen = e.key; v.redraw(); } },
              h("td", null, W.clock(e.from)), h("td", null, h("button", { "aria-pressed": e === chosen ? "true" : "false" }, W.program(e, v.oc))), h("td", { class: "what" }, (e.name ? W.fn(e.name) : "no name") + ", " + W.span(e.minutes * 60000)),
              h("td", { class: "num" }, watt(e.watts)), h("td", { class: "say" }, e.isNew ? "New here" : [watt(e.more) + " more", h("span", null, " than usual")]));
          }))) : h("p", { class: "note" }, "No minute stood out."), chosen ? details(d, v, chosen, now) : null)];
      } };
    },
  };

  // since says from when on there is a history, if that is less than hours ago.
  function since(v, hours, now) {
    const t = Date.parse(v.health.history && v.health.history.oldest);
    return t > now - hours * HOUR + HOUR / 6 ? "since " + W.at(t, now).replace(/^at /, "") : "";
  }

  function eventWords(d, e, now, v) {
    const usual = d.spikes.usual ? "Usually this processor draws " + W.watts(d.spikes.usual.watts) + " watts." : "";
    const from = since(v, (now - Date.parse(d.programs.from)) / HOUR, now);
    if (!e) return { title: "Nothing unusual " + (from || "in the " + SPANS[v.memory.span || "24h"]), sub: usual };
    const name = W.program(e, v.oc);
    if (e.isNew) {
      return { title: "A new program ran " + W.at(e.from, now), sub: name + " used about " + W.watts(e.own) + " watts for " + W.span(e.minutes * 60000) + ". " + (d.odd.learned_seconds > 3600 ? "In the " + W.span(1000 * d.odd.learned_seconds) + " saved before that, it never ran." : "It is not in the time saved before.") };
    }
    return { title: name + " needed the most " + W.at(e.from, now), sub: "The processor drew " + W.watts(e.watts) + " watts for " + W.span(e.minutes * 60000) + ", " + W.watts(e.more) + " more than usual. " + (e.name ? "Most of it went into " + W.fn(e.name) + "." : "") };
  }

  // day draws the power of the whole time, with a flag on every event. Yellow is the share
  // of the program that is chosen.
  function day(d, v, w, events, chosen, now) {
    const c = d.programs.curve, times = c.times.map(Date.parse), n = times.length, tall = v.phone ? 260 : 384, bottom = tall - 24, P = new Picture(w, tall + 22);
    if (!n) return null;
    const t0 = Date.parse(d.programs.from), t1 = Math.max(now, times[n - 1]), x = function (t) { return clamp((t - t0) / (t1 - t0) * w, 0, w); };
    const flags = v.phone ? (chosen ? [chosen] : []) : events, room = v.phone ? 34 : 34 + 27 * Math.min(4, flags.length), K = (bottom - room) / (max(c.package_w) || 1), Y = function (q) { return bottom - q * K; };
    const own = chosen && d.programs.programs.find(function (p) { return p.comm === chosen.comm && p.curve; });
    const part = times.map(function (t, i) { return own && t >= chosen.from - 60000 && t <= chosen.to + 180000 ? i : -1; }).filter(function (i) { return i >= 0; });
    F.runs(times).forEach(function (r) {
      const row = function (list) { return [[x(r.start), Y(list[r.from])]].concat(list.slice(r.from, r.to).map(function (q, i) { return [x(times[r.from + i]), Y(q)]; })); }, floor = [[x(r.start), bottom], [x(times[r.to - 1]), bottom]];
      P.area(row(c.package_w), floor, "p2").area(row(c.idle_w.map(function (q, i) { return Math.min(q, c.package_w[i]); })), floor, "p3");
      const from = Math.max(r.from, part[0] - 1), to = Math.min(r.to, part[part.length - 1] + 2), cut = function (list) { return row(list).slice(from - r.from + 1, to - r.from + 1); };
      if (to > from) P.area(cut(c.package_w), cut(c.package_w.map(function (q, i) { return q - own.curve[i]; })), "mark");
      P.line(row(c.package_w), { w: 1.25 });
    });

    // Flags, from left to right. Each one stands on the lowest level where there is room.
    const marks = flags.slice().sort(function (a, b) { return a.from - b.from; }).map(function (e) {
      const text = W.clock(e.from) + " " + W.program(e, v.oc), wide = 7.2 * text.length + 20, at = x((e.from + Math.min(e.to, t1)) / 2), left = at + wide > w - 8;
      return { e: e, text: text, left: left, x: at, a: left ? at - wide : at - 7, b: left ? at + 7 : at + wide };
    });
    const levels = F.levelsOf(marks, Math.min(4, flags.length), marks.find(function (m) { return m.e === chosen; })), shown = marks.filter(function (m, j) { return levels[j] >= 0; });
    levels.forEach(function (level, j) {
      if (level < 0) return;
      const m = marks[j], e = m.e, y = room - 34 - 27 * level, i = Math.max(0, times.findIndex(function (t) { return t >= (e.from + e.to) / 2; })), top = Y(max(c.package_w.slice(Math.max(0, i - 2), i + 3)));
      P.line([[m.x, y + 21], [m.x, Math.max(y + 21, top - 5)]]);
      P.text(m.x, y, m.text, { right: m.left, cls: "flag " + (e === chosen ? "on" : ""), href: v.hash || "#history", onclick: function (ev) { ev.preventDefault(); v.memory.chosen = e.key; v.redraw(); } });
    });

    // The hours, or the days if it is longer than two.
    const long = t1 - t0 > 48 * HOUR, step = long ? 24 * HOUR : t1 - t0 > 4 * HOUR ? (v.phone ? 6 : 3) * HOUR : HOUR / 2, first = new Date(t0);
    first.setMinutes(0, 0, 0);
    if (step >= HOUR) first.setHours(long ? 0 : Math.floor(first.getHours() / (step / HOUR)) * (step / HOUR));
    for (let t = first.getTime(); t < t1; t += step) {
      if (x(t) <= 0 || x(t) > w - 44) continue;
      P.line([[x(t), bottom], [x(t), bottom + 8]]).text(x(t) + 4, bottom + 7, long ? new Date(t).toLocaleString("en", { weekday: "short", day: "numeric" }) : W.clock(t));
    }
    for (const q of [0.5, 1, 2, 5, 10, 20, 50]) {
      if (q * K < 40) continue;
      // As far left as no flag is in its way.
      const at = [32].concat(shown.map(function (m) { return m.b + 24; })).sort(function (a, b) { return a - b; }).find(function (x0) { return x0 < w - 90 && shown.every(function (m) { return m.b < x0 - 8 || m.a > x0 + 80; }); });
      if (!v.phone && x(times[0]) < 40 && at) P.scale(at, 4, q * K, W.count(q, "watt"));
      break;
    }
    return P.node();
  }

  function details(d, v, e, now) {
    const p = d.programs.programs.find(function (p) { return p.comm === e.comm; }), to = Math.min(e.to, e.from + v.long); // as much as the agent adds up
    return h("div", { class: "facts" }, h("h2", null, W.program(e, v.oc)), h("dl", null,
      p && p.file ? [h("dt", null, "File"), h("dd", null, p.file)] : null,
      h("dt", null, "Service"), h("dd", null, p && p.services.length ? p.services.join(", ") : "none"),
      h("dt", null, "Ran"), h("dd", null, W.clock(e.from) + " to " + W.clock(e.to)),
      h("dt", null, "Used"), h("dd", null, "about " + watt(e.own) + ", " + W.hours(e.own * 60 * e.minutes) + " watt hours")),
    h("p", null, h("a", { class: "go", href: v.link("now", { at: [e.from, to], comm: e.comm }) }, "Show this time on every page"), h("a", { class: "go", href: v.link("programs", { at: null }) }, "All programs")));
  }

  function noHistory(d, v) {
    const c = d.now.window.curve;
    return { title: "This agent keeps no history", sub: "It has the last " + W.span(v.long) + " in its memory. With a folder for it, it also saves every minute.", body: function (w) {
      const P = new Picture(w, 260), top = max(c.package_w), n = c.times.length, row = function (list) { return list.map(function (q, i) { return [i / (n - 1 || 1) * w, 220 - 200 * q / (top || 1)]; }); }, floor = [[0, 220], [w, 220]];
      if (n > 1) P.area(row(c.package_w), floor, "p2").area(row(c.idle_w), floor, "p3").line(row(c.package_w), { w: 1.25 }).text(32, 228, W.clock(Date.parse(c.times[0]))).text(w - 32, 228, "Now", { right: true });
      return [P.node(), h("div", { class: "help" }, h("h2", null, "Start it with a folder"), h("code", null, "sudo ecobpf serve -history /var/lib/ecobpf/history"), h("p", null, "The installer does this by itself. Then this page shows what was unusual in the last day, and which program was new."))];
    } };
  }

  // --- Programs ---

  pages.programs = {
    every: 5,
    load: async function (ask, v) {
      const saved = v.health && v.health.history, m = v.memory, win = v.past ? v.window : "window=10s";
      if (!m.day || Date.now() - m.dayAt > 30000) {
        m.day = saved ? await Promise.all([ask("/programs?window=24h&points=288"), ask("/odd?window=24h")]) : [F.programsOf((await ask("/intervals?since=0")).intervals), null];
        m.dayAt = Date.now();
      }
      const now = await Promise.all([ask("/processes?" + win), m.open ? ask("/endpoints?" + win + "&comm=" + encodeURIComponent(m.open.split("\n")[0])) : null]);
      return { day: m.day[0], odd: m.day[1], saved: saved, now: now[0], requests: now[1] };
    },
    draw: function (d, v) {
      const m = v.memory, sec = F.secondsOf(d.now.window), known = new Set(d.day.programs.map(function (p) { return p.comm; }));
      // The history has one entry for all kernel threads. They are in no service, and in the outermost cgroup.
      const nameOf = function (q) { return !known.has(q.comm) && known.has("[kernel]") && !q.service && q.cgroup === "/" ? "[kernel]" : q.comm; };
      const odd = new Map((d.odd ? d.odd.odd : []).map(function (o) { return [o.comm + "\n" + o.file, o]; }));
      const rows = d.day.programs.map(function (p) {
        const mine = d.now.processes.filter(function (q) { return nameOf(q) === p.comm && (!p.services.length || p.services.includes(q.service) || !q.service); });
        return { key: p.comm + "\n" + p.file, p: p, name: W.program(p, v.oc), now: F.sum(mine, function (q) { return q.energy_j; }) / sec, processes: mine, odd: odd.get(p.comm + "\n" + p.file) };
      });
      for (const q of d.now.processes) if (!rows.some(function (r) { return r.p.comm === nameOf(q); })) rows.push({ key: q.comm + "\n", p: { comm: q.comm, file: "", services: [q.service].filter(Boolean), energy_j: 0, curve: [] }, name: W.program(q, v.oc), now: q.energy_j / sec, processes: [q] });
      rows.sort(function (a, b) { return b.p.energy_j - a.p.energy_j; });
      const some = m.all || rows.length <= 14 ? rows : rows.filter(function (r, i) { return i < 11 || r.odd; }), young = d.saved ? since(v, 24, Date.now()) : "", long = young || (d.saved ? "in the last 24 hours" : "in the last " + W.span(v.long)), most = rows[0];
      const fresh = rows.filter(function (r) { return r.odd; }), one = fresh[0];
      return {
        title: one ? (fresh.length === 1 ? "One of " + rows.length + " programs is new here" : W.number(fresh.length) + " of " + rows.length + " programs are new here") : most ? most.name + " used the most " + long : "No program ran",
        sub: one ? one.name + " ran " + W.at(Date.parse(one.odd.first), Date.now()) + " for the first time in " + W.span(1000 * d.odd.learned_seconds) + ". All others were here before." : most ? "About " + W.hours(most.p.energy_j) + " of " + W.hours(d.day.package_j) + " watt hours, " + W.count(rows.length, "program") + " ran." : d.saved ? "Nothing used the processor " + long + ", or this agent has just started." : "This agent has just started. In a few seconds it knows more.",
        body: function (w) {
          const lane = v.phone ? 0 : Math.round(w - Math.max(0.486 * w, 500)), // from here to the right edge
             c = d.day.curve, times = (c && c.times || []).map(Date.parse), runs = F.runs(times), t0 = times[0], t1 = times[times.length - 1], K = Math.min(12, 130 / (max(rows.map(function (r) { return max(r.p.curve || []); })) || 1));
          const hours = [];
          if (lane && d.saved) for (let t = new Date(t0).setMinutes(0, 0, 0); t < t1; t += HOUR) if (new Date(t).getHours() % 6 === 0 && t > t0 && (t - t0) / (t1 - t0) * lane < lane - 40) hours.push(h("span", { style: "left:" + ((t - t0) / (t1 - t0) * lane).toFixed(0) + "px" }, W.clock(t)));
          return h("div", { class: "programs", style: "--lane:" + (lane + 48) + "px" },
            h("div", { class: "row head" }, h("span", null, young ? young.charAt(0).toUpperCase() + young.slice(1) : d.saved ? "Last 24 hours" : "Last " + W.span(v.long)), h("span", null, "Watt hours"), h("span", null, "Watts now"), lane ? h("div", null, hours) : null),
            some.map(function (r) { return programRow(r, d, v, lane, K, times, runs); }),
            h("div", { class: "row last" }, h("div", null, h("b", null, "Idle"), h("small", null, "What the processor uses when nothing runs")), h("i", null, W.hours(F.sum(c && c.idle_w || []) / (times.length || 1) * d.day.seconds)), h("i", null, W.watts(d.now.window.idle_j / sec)), null),
            some.length < rows.length ? h("p", { class: "more" }, h("button", { onclick: function () { m.all = true; v.redraw(); } }, "Show all " + rows.length + " programs")) : null);
        },
      };
    },
  };

  function programRow(r, d, v, lane, K, times, runs) {
    const m = v.memory, open = m.open === r.key, p = r.p, line = p.curve || [], high = Math.max(60, max(line) * K + 12), n = line.length;
    const about = [p.services.filter(function (s) { return s !== "/"; }).join(", "), r.odd || !p.services.length ? p.file : "", !p.services.length && p.comm !== "[kernel]" ? "no service" : "", p.comm === "[kernel]" ? "work that the kernel does for itself" : ""].filter(Boolean).join(", ");
    const x = function (t) { return clamp((t - times[0]) / (times[times.length - 1] - times[0]) * lane, 0, lane).toFixed(1); }, y = function (q) { return (high - Math.max(q > 0 ? 0.8 : 0, q * K)).toFixed(1); };
    const path = n > 1 ? runs.map(function (r) {
      return "M" + x(r.start) + " " + high + "V" + y(line[r.from]) + line.slice(r.from, r.to).map(function (q, i) { return "L" + x(times[r.from + i]) + " " + y(q); }).join("") + "V" + high + "z";
    }).join("") : "";
    return h("div", { key: r.key, class: "program" },
      h("div", { class: "row", style: lane ? "min-height:" + high + "px" : "" },
        h("button", { "aria-expanded": open ? "true" : "false", onclick: function () { m.open = open ? "" : r.key; v.refresh(); v.redraw(); } }, h("b", null, h("span", { class: r.odd ? "hl" : "" }, r.name)), h("small", null, about)),
        h("i", null, W.hours(p.energy_j)), h("i", null, r.now > 0 ? W.watts(r.now) : "0"),
        lane ? h("div", null, h("svg", { width: lane, height: high, "aria-hidden": "true" }, h("path", { class: r.odd ? "f-mark" : "f-p3", d: path })), r.odd && times.length ? ran(r.odd, times, lane) : null) : null),
      open ? inside(r, d, v) : null);
  }

  // ran says when a new program ran: right of its piece in the lane, or left of it, where there is room.
  function ran(odd, times, lane) {
    const from = Date.parse(odd.first), to = Date.parse(odd.last), x = function (t) { return (t - times[0]) / (times[times.length - 1] - times[0]) * lane; }, wide = 180;
    const left = x(to) + 8 + wide <= lane ? x(to) + 8 : x(from) - 8 - wide;
    return left < 0 ? null : h("span", { style: "left:" + left.toFixed(0) + "px;bottom:4px" }, W.clock(from) + " to " + W.clock(to) + ", never before");
  }

  // inside is what a program shows when it is opened: its requests and its processes.
  function inside(r, d, v) {
    const sec = F.secondsOf(d.now.window), here = { comm: r.p.comm, service: r.p.services[0] || null, pid: null }, list = d.requests ? d.requests.endpoints : [];
    return h("div", { class: "inside" },
      list.length ? h("div", null, h("h2", null, "Requests"), list.slice(0, 8).map(function (e) { return h("a", { href: v.link("function", Object.assign({ fn: e.handler }, here)), title: e.handler }, h("span", null, W.request(e.handler)), h("i", null, watt(e.energy_j / sec))); }), d.requests.other_j > 0 ? h("a", { href: v.link("outside", here) }, h("span", null, "Outside requests"), h("i", null, watt(d.requests.other_j / sec))) : null) : null,
      h("div", null, h("h2", null, r.processes.length ? "Processes" : "Not running now"), r.processes.slice(0, 8).map(function (q) { return h("a", { href: v.link("functions", { pid: q.pid, comm: null, service: null }) }, h("span", null, "Process " + q.pid), h("i", null, watt(q.energy_j / sec))); }), r.processes.length > 8 ? h("p", null, r.processes.length - 8 + " more") : null),
      h("div", null, h("h2", null, "Look closer"), h("a", { href: v.link("now", here) }, h("span", null, "Follow its energy")), h("a", { href: v.link("functions", here) }, h("span", null, "Only its functions")), h("a", { href: v.link("stacks", here) }, h("span", null, "Only its stacks"))));
  }
})(window);
