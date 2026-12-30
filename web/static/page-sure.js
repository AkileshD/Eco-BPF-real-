// page-sure.js: how sure the numbers are, and what to show when there are none.
(function (root) {
  "use strict";
  const F = root.EcoFlow, L = root.EcoLogic, W = root.EcoWords, h = root.EcoView.h, Picture = root.EcoDraw.Picture, S = root.EcoStream;
  const pages = root.EcoPages, watt = S.watt, clamp = S.clamp;

  pages.sure = {
    nav: "now",
    load: async function (ask, v) {
      const all = await Promise.all([ask("/flow?" + v.window), ask("/functions?by=program&n=0&" + v.window), ask("/health")]), flow = F.read(all[0]);
      const lost = F.sum(all[1].functions, function (f) { return f.function.startsWith("[unknown]") ? f.self_j : 0; }) / F.secondsOf(all[1].window);
      v.memory.last = F.subject(flow.programs, null, v.memory.last);
      return { flow: flow, s: v.memory.last, window: all[1].window, lost: lost, health: all[2] };
    },
    draw: function (d, v) {
      const f = d.flow, total = W.watts(f.total), main = d.s && (d.s.fn || d.s.step || d.s.program), hl = d.health;
      return { title: total + " watts are " + (v.mock ? "made up" : "read") + ", the split is an estimate", sub: "No processor says which function used its energy. EcoBPF works it out from samples.", body: function (w, height) {
        const facts = h("dl", { class: "sure" }, reading(d, v).map(function (r) { return h("div", null, h("dt", null, r[0]), h("dd", null, r[1])); }));
        const more = S.lines([
          main && main.pm > 0 && { q: "What does ± mean?", a: "Chance. " + W.step(main, v.oc) + " used about " + W.watts(main.w) + W.plusMinus(main.w, main.pm) + " W. Look at the same work 20 times, and about 19 of the values are off by no more than that" },
          { q: "Does each cycle cost the same?", a: "No. Work on memory or with vector instructions can cost more, so such functions can use more than you see here" },
          { q: "What is not in here?", a: "Memory, disk, screen and fans. The counter covers the processor" },
          { q: "Can I trust a comparison?", a: "Yes, if both sides did the same work. That is why a race gives both versions the same requests", href: v.link("compare", { kind: "versions" }) },
        ], { style: "--first:300px" });
        if (!f.intervals || !(f.total > 0)) return [facts, more];
        if (v.phone || w < 900) {
          const line = function (cls, name, value, note) { return h("p", { class: cls }, h("b", null, name), h("i", null, value), h("small", null, note)); };
          return [h("div", { class: "steps" }, line("p2", v.mock ? "Made up (mock)" : "Read from the processor", total, readNote(v)), line("p3", "Idle", W.watts(f.idle), idleNote(hl)), line("p2", "Everything that runs", W.watts(f.active), leftNote(f)),
            main ? line("mark", W.step(main, v.oc), "about " + W.watts(main.w) + W.plusMinus(main.w, main.pm), shareNote(main.w, f)) : null), facts, more];
        }
        const right = w - 330, rib = clamp(0.14 * w - 98, 40, 130), col = (right - 32 - 2 * rib) / 3, xb = 32 + col + rib, xc = xb + col + rib, top = 26, gap = 14, K = Math.min(420, height - 280) / f.total, P = new Picture(right + 6, top + f.total * K + gap + 34);
        const own = main ? main.w * K : 0, aH = f.active * K, yi = top + aH + gap, rest = aH - own, yo = top + own + gap;
        P.text(32, 0, "read").text(xb, 0, "read, minus idle").text(xc, 0, "estimated from samples");
        P.band(32, top, col, f.total * K, "p2", { name: v.mock ? "Made up (mock)" : "Read from the processor", value: total, on: true, note: readNote(v), key: "read" });
        P.ribbon(32 + col, top, xb, top, aH, "p2").band(xb, top, col, aH, "p2", { name: "Everything that runs", value: W.watts(f.active), on: true, note: leftNote(f), key: "active" });
        P.ribbon(32 + col, top + aH, xb, yi, f.idle * K, "p3").band(xb, yi, col, f.idle * K, "p3", { name: "Idle", value: W.watts(f.idle), on: true, note: idleNote(hl), key: "idle" });
        if (main) P.ribbon(xb + col, top, xc, top, own, "mark").band(xc, top, col, own, "mark", { name: W.step(main, v.oc), value: "about " + W.watts(main.w) + W.plusMinus(main.w, main.pm), on: true, note: shareNote(main.w, f), key: "main" });
        P.ribbon(xb + col, top + own, xc, yo, rest, "p1").band(xc, yo, col, rest, "p1", { name: main ? "Everything else" : "All programs", value: "about " + W.watts(f.active - (main ? main.w : 0)), note: W.percent(rest / (aH || 1)) + " of the cycles", key: "rest" });
        return [h("div", { class: "beside" }, P.node(), facts), more];
      } };
    },
  };

  const readNote = function (v) { return v.mock ? "There is no counter here, so EcoBPF was told what to say (-mock-watts)." : "The processor counts the energy it uses. EcoBPF reads this counter in every interval (Intel RAPL)."; };
  const shareNote = function (w, f) { return W.percent(w / f.active) + " of the processor's cycles, so " + W.percent(w / f.active) + " of the " + W.watts(f.active) + " watts"; };

  function leftNote(f) { return f.idle > 0 ? "What is left without the idle power" : "All of it, as long as the idle power is not known (ecobpf calibrate)"; }

  function idleNote(hl) {
    if (!(hl.idle_watts > 0)) return "Not known yet, so it counts as work. ecobpf calibrate finds it out";
    return /calibrat/.test(hl.idle_source) ? "Read while nothing ran, by ecobpf calibrate" : hl.idle_source === "-idle-watts" ? "Set by hand with -idle-watts" : "From " + hl.idle_source;
  }

  // reading lists what the agent says about its own work.
  function reading(d, v) {
    const hl = d.health, s = hl.sampler, eco = d.flow.programs.find(function (p) { return p.comm === "ecobpf"; }), per = s && hl.interval_ms ? Math.round(s.cpu_samples * 1000 / hl.interval_ms) : 0;
    const bare = s ? s.stack_errors + s.missing_stacks : 0, bad = s ? [s.dropped ? s.dropped + " lost" : "", bare ? bare + " without a stack" : ""].filter(Boolean) : [];
    return [
      ["Samples", s ? per + " a second, " + (bad.length ? bad.join(" and ") + " in the last interval" : "none lost") : "none yet"],
      ["Counted in", (hl.event === "cycles" ? "processor cycles" : hl.event === "cpu-clock" ? "processor time, because this machine has no cycle counter" : hl.event) + ", on " + W.count(hl.cpus, "core")],
      ["Names found", d.flow.active > 0 ? "for " + W.percent(1 - d.lost / d.flow.active) + " of the energy" : "nothing ran"],
      ["Adds up", d.window.invariant_ok ? "yes, all functions together are " + W.watts(d.flow.active - d.flow.unsplit) + "\u00a0W" : "no. The parts differ from the total, please report this"],
      d.flow.unsplit > 0 ? ["Without samples", watt(d.flow.unsplit) + " that nobody can be named for"] : null,
      ["EcoBPF itself", eco ? "about " + watt(eco.w) : "too little to be seen"],
      ["Interval", "number " + hl.last_seq + ", every " + (hl.interval_ms / 1000) + " s, " + hl.freq_hz + " samples a second per core" + (hl.skipped ? ". " + hl.skipped + " were skipped" : "")],
      ["Saved", hl.history ? W.span(hl.history.minutes * 60000) + ", " + (hl.history.used_bytes < 1048576 ? "less than 1" : Math.round(hl.history.used_bytes / 1048576)) + " MB" + (hl.history.last_error ? ". " + hl.history.last_error : "") : "nothing, there is no history folder"],
      hl.last_error ? ["Last problem", hl.last_error] : null,
    ].filter(Boolean);
  }

  // --- No numbers ---

  pages.down = {
    // draw shows what was read before the agent stopped answering.
    draw: function (d, v) {
      const node = v.health ? v.health.node : "", when = v.since ? W.clock(v.since) : "";
      return { title: when ? "No reading since " + when : "The agent does not answer", sub: (node ? "The agent on " + node : "The agent") + " does not answer. This page asks again every second.", body: function (w, height) {
        const help = h("div", { class: "help" }, h("h2", null, "Is it running?"), h("code", null, "systemctl status ecobpf"), h("h2", null, "Why did it stop?"), h("code", null, "journalctl -u ecobpf -n 20"),
          when ? [h("h2", null, "Still there"), h("p", null, v.health && v.health.history ? "Everything until " + when + " is saved. History, Compare and Programs show it once the agent answers again." : "This agent keeps no history. When it starts again, it begins with nothing.")] : null);
        const c = d && d.curve, n = c && c.total ? c.times.length : 0;
        if (!n || v.phone || w < 900) return help;
        const x0 = Math.round(0.347 * w), bottom = height - 58, K = (bottom - 36) / (Math.max.apply(null, c.total) || 1), P = new Picture(w, height), t1 = Date.now(), t0 = t1 - 300000;
        const at = c.times.map(function (t, i) { return [t, i]; }).filter(function (p) { return p[0] >= t0; }), row = function (list) { return at.map(function (p) { return [(p[0] - t0) / (t1 - t0) * x0, bottom - list[p[1]] * K]; }); };
        if (at.length > 1) {
          const line = row(F.smooth(c.total)), end = line[line.length - 1], floor = [[line[0][0], bottom], [end[0], bottom]];
          P.area(line, floor, "p2");
          if (c.idle) P.area(row(c.idle), floor, "p3");
          P.line(line, { w: 1.75 }).line([end, [end[0], bottom]], { dash: "4 4", w: 1.25 }).text(clamp(end[0] - 16, 80, x0 - 60), bottom + 10, when, { cls: "ink" });
        }
        P.line([[x0, 10], [x0, bottom]], { w: 1.75 }).text(32, bottom + 10, W.clock(t0)).text(x0 + 12, bottom + 10, "Now");
        help.attrs.style = "position:absolute;left:" + (x0 + 40) + "px;top:36px;right:32px;max-width:640px;padding:0";
        P.texts.push(help);
        return P.node();
      } };
    },

    // refused is a question that the agent answered with an error.
    refused: function (why, v) {
      return { title: "The agent can't answer this", sub: "It says: " + why, body: function () {
        return S.lines([{ q: "Back to now", a: "Everything that runs at the moment", href: L.makeHash("now", {}) }, v.past ? { q: "Another time", a: "What was unusual in the last day", href: v.link("history", { at: null }) } : null]);
      } };
    },
  };
})(window);
