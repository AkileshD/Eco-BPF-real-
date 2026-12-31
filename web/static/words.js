// words.js: the names and sentences of the dashboard. It only makes texts, so
// web/logic_test.js tests it. Whatever belongs to one program or function is called "about":
// only the watts of the whole processor are read, the split is an estimate.
(function (root) {
  "use strict";
  const L = root.EcoLogic || require("./logic.js");

  // --- Numbers and times ---

  // watts has two decimals below 1 W, where the second one matters, and one above.
  function watts(w) {
    if (!isFinite(w)) return "–";
    const a = Math.abs(w);
    return a > 0 && a < 0.005 ? "0.01" : w.toFixed(a < 0.995 ? 2 : 1);
  }

  // plusMinus stands behind a number of watts and says how far chance can move it, because the
  // agent only takes samples. It is "" for nothing at all, and if nobody knows: that is so for
  // what was saved before 2026-12-26.
  function plusMinus(w, pm) {
    if (!(pm > 0) || w === 0) return "";
    return " ± " + (pm < 0.005 ? "0.01" : pm.toFixed(Math.abs(w) < 0.995 || pm < 0.05 ? 2 : 1));
  }

  // between says where a number of watts lies, with as many digits as it takes to tell the two
  // ends apart.
  function between(w, pm) {
    const a = Math.max(0, w - pm), b = w + pm, two = function (x) { return x.toFixed(2); };
    const say = [watts, two].find(function (f) { return f(a) !== f(b); });
    return say ? "Between " + say(a) + " and " + say(b) + " W" : "About " + watts(w) + " W";
  }

  function percent(share) {
    if (!isFinite(share)) return "–";
    const p = 100 * share;
    return p > 0 && p < 1 ? "under 1%" : Math.round(p) + "%";
  }

  // parts says a share the way people do: "a third".
  function parts(share) {
    for (const p of [[0.97, 1.01, "all"], [0.71, 0.79, "three quarters"], [0.63, 0.7, "two thirds"], [0.47, 0.53, "half"], [0.3, 0.375, "a third"], [0.23, 0.27, "a quarter"], [0.18, 0.22, "a fifth"], [0.09, 0.11, "a tenth"]]) {
      if (share >= p[0] && share < p[1]) return p[2];
    }
    return percent(share);
  }

  const two = function (n) { return String(n).padStart(2, "0"); };

  function clock(t, seconds) {
    const d = new Date(t);
    return two(d.getHours()) + ":" + two(d.getMinutes()) + (seconds ? ":" + two(d.getSeconds()) : "");
  }

  // at says when something was, seen from now: "at 15:48", "at 03:12 last night",
  // "yesterday at 22:10", "on 24 December at 09:00".
  function at(t, now) {
    const d = new Date(t), n = new Date(now), day = function (x) { return new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime(); };
    const days = Math.round((day(n) - day(d)) / 86400000);
    if (days === 0 && d.getHours() < 6 && n.getHours() >= 6) return "at " + clock(t) + " last night";
    if (days === 0) return "at " + clock(t);
    if (days === 1) return "yesterday at " + clock(t);
    return "on " + d.getDate() + " " + d.toLocaleString("en", { month: "long" }) + " at " + clock(t);
  }

  function count(n, one, many) {
    return n + " " + (n === 1 ? one : many || one + "s");
  }

  // span is a length of time.
  function span(ms) {
    const s = Math.round(ms / 1000);
    if (s < 90 && s !== 60) return count(Math.max(0, s), "second");
    if (s < 90 * 60) return count(Math.round(s / 60), "minute");
    if (s < 48 * 3600) return count(Math.round(s / 3600), "hour");
    return count(Math.round(s / 86400), "day");
  }

  const hours = function (j) { return (j / 3600).toFixed(Math.abs(j) < 36000 ? 1 : 0); }; // watt hours

  // --- Names ---

  // fn is a function's name without the path of its package. One without a name is called after its
  // file and the place where it begins: "libc.so.6+0x198680".
  function fn(name) {
    if (name === "[kernel]") return "the kernel";
    const at = /^\[unknown\] ((?!0x).+?)(\+0x[0-9a-f]+)?$/.exec(name);
    if (at) return at[2] ? at[1] + at[2] : "code without names in " + at[1];
    if (name.startsWith("[unknown]")) return "code without a name";
    return L.shortName(name).replace(/\[go\.shape\..*\]/, "[...]"); // in recordings of before 2027
  }

  // request makes "College report" from the name of a handler, "….(*Server).collegeReport". A
  // handler with the usual name ServeHTTP is called like its type, or else its package.
  function request(name) {
    const rpc = /\._([^._/]+)_(\w+)_Handler$/.exec(name); // gRPC's own function for each method
    if (rpc) return rpc[1] + "/" + rpc[2];
    if (name === "google.golang.org/grpc.(*Server).handleStream") return "gRPC itself";
    const p = L.shortName(name).replace(/\[.*\]/, "").replace(/(\.func\d+)+(\.\d+)*$/, "").replace(/-fm$/, "").split(".");
    let last = p[p.length - 1];
    if (p.length > 1 && /^(HandlerFor|HandlerFunc|(New\w*)?Handler|Handle|next)$/.test(last)) return p[0]; // a library's only handler
    if (last === "ServeHTTP") {
      const type = (p[p.length - 2] || "").replace(/[(*)]/g, "");
      if (!type || p.length < 3 || /^(Handler|Server|Mux|Router|Engine|Echo)$/.test(type)) return p[0];
      last = type;
    }
    const words = last.replace(/([a-z0-9])([A-Z])/g, "$1 $2").replace(/([A-Z])([A-Z][a-z])/g, "$1 $2").replace(/_/g, " ").trim().split(/\s+/)
      .map(function (w) { return /^[A-Z0-9]{2,}$/.test(w) ? w : w.toLowerCase(); }).join(" ");
    return words.charAt(0).toUpperCase() + words.slice(1);
  }

  // program is the name of a program. oc is On Campus's status, if the page knows it.
  function program(p, oc) {
    if (oc && oc.comm && p.comm === oc.comm) return oc.app || p.comm;
    if (p.comm === "[kernel]") return "Kernel threads";
    if (p.comm === "ecobpf") return "EcoBPF itself";
    return p.comm && p.comm !== "?" ? p.comm : "Ended too soon to name"; // it was gone before the agent could ask
  }

  // step names a piece of the energy flow (see flow.js).
  function step(s, oc) {
    if (s.kind === "program") return program(s, oc);
    if (s.kind === "request") return request(s.name);
    if (s.kind === "outside") return "Outside requests";
    if (s.kind === "few" || s.few) return count(s.few, "more", "more");
    if (s.kind === "rest") return "The rest";
    if (s.kind === "other") return s.name;
    return fn(s.name);
  }

  // full is what stands on a piece when the pointer is on it: its whole name and its share.
  function full(s, total, oc) {
    const name = s.kind === "rest" ? "What " + step(s.of, oc) + " uses itself, and what is too small to be shown" : s.few ? "What is too small to be shown" :
      s.kind === "program" ? program(s, oc) + (s.service ? ", " + s.service : "") : s.name || step(s, oc);
    return name + "\nabout " + watts(s.w) + plusMinus(s.w, s.pm) + " W, " + percent(s.w / total) + " of the processor's power";
  }

  // --- The headline ---

  // now says in one sentence what uses the energy, and in a second one why it runs.
  //   flow and s come from flow.js: read() and subject()
  //   o: oc, past (the window is over), since: {t, started, by} the moment it began
  function now(flow, s, o) {
    const used = o.past ? "used" : "uses", total = watts(flow.total);
    if (!flow.intervals) return { title: o.past ? "Nothing was read then" : "Waiting for the first reading", sub: o.past ? "The agent did not run at this time, or it had no history yet." : "The agent reads the processor once in every interval." };
    if (!s && o.want) {
      return { title: o.want + (o.past ? " used nothing at this time" : " uses nothing right now"), sub: "It " + (o.past ? "did not run, or it waited" : "does not run, or it waits") + ". The whole processor " + used + " " + total + " watts." };
    }
    if (flow.active < 0.3 || flow.active < 0.06 * flow.total || !s) {
      return { title: "This processor " + (o.past ? "was" : "is") + " almost idle: " + total + " watts",
        sub: flow.idle > 0 ? "It " + used + " " + watts(flow.idle) + " of them even when nothing runs." : "No idle power is known yet, so all of it counts as work. ecobpf calibrate finds it out." };
    }
    const name = program(s.program, o.oc), step1 = s.step, main = s.fn || step1 || s.program;
    let who, why;
    if (s.fn) {
      who = s.fn.kind === "function" && s.fn.name.startsWith("[unknown]") ? "Code without a name in " + name : step(s.fn, o.oc);
      if (s.fn.kind === "other" || who === "the kernel") who = who.charAt(0).toUpperCase() + who.slice(1);
      if (step1 && step1.kind === "request") why = "It " + (o.past ? "answered " : "answers ") + request(step1.name) + " requests in " + name;
      else if (step1 && step1.kind === "outside") why = "It " + (o.past ? "ran" : "runs") + " in " + name + ", outside of any request";
      else why = "It " + (o.past ? "ran" : "runs") + " in " + name;
    } else if (step1 && step1.kind === "request") {
      who = request(step1.name) + " in " + name;
      why = "This is what the requests for " + fn(step1.name) + (o.past ? " used" : " use");
    } else {
      who = name;
      why = s.program.service && s.program.service !== s.program.comm ? "It is the service " + s.program.service : "The names of its functions are not known";
    }
    const single = !/ requests$/.test(who);
    return { title: who + " " + (o.past ? "used" : single ? "uses" : "use") + " about " + watts(main.w) + " of " + total + " watts", sub: why + sinceWords(o.since) + "." };
  }

  function sinceWords(since) {
    if (!since) return "";
    return since.started ? ", and started at " + clock(since.t) : ". The processor draws " + watts(Math.abs(since.after - since.before)) + " W " + (since.after > since.before ? "more" : "less") + " since " + clock(since.t);
  }

  // number starts a sentence with a number.
  function number(n) {
    return ["No", "One", "Two", "Three", "Four", "Five", "Six", "Seven", "Eight", "Nine"][n] || String(n);
  }

  const W = { number, watts, plusMinus, between, percent, parts, clock, at, count, span, hours, fn, request, program, step, full, now };
  if (typeof module !== "undefined" && module.exports) module.exports = W;
  else root.EcoWords = W;
})(typeof window !== "undefined" ? window : globalThis);
