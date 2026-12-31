// logic.js: the thinking of the Staff Room: numbers, names and sentences. It touches no page,
// so staffroom_logic_test.js tests it under node; app.js uses it as window.SR.
(function (root) {
  "use strict";

  // What one request of each feature is called.
  const NOUNS = { notices: "page view", login: "login", search: "search", attendance: "check-in", report: "report" };
  function noun(endpoint) { return NOUNS[endpoint] || "request"; }
  function nouns(endpoint) { const n = noun(endpoint); return n.endsWith("h") ? n + "es" : n + "s"; }

  // rates turns two answers of the server into numbers per second: for each endpoint the
  // requests and the mean time in the feature's function, and how many cores were busy. prev
  // is null at first.
  function rates(prev, cur) {
    const out = { endpoints: {}, cores: null };
    if (!prev || !cur || cur.t <= prev.t) return out;
    const dt = (cur.t - prev.t) / 1000;
    for (const e in cur.hot) {
      const a = prev.hot[e], b = cur.hot[e];
      if (!a || b.requests < a.requests) continue; // a restart reset the counter
      const n = b.requests - a.requests;
      out.endpoints[e] = { reqPerSec: n / dt, msPerReq: n > 0 ? (b.busy_ms - a.busy_ms) / n : null };
    }
    if (prev.cpu_s >= 0 && cur.cpu_s >= prev.cpu_s) out.cores = (cur.cpu_s - prev.cpu_s) / dt;
    return out;
  }

  // --- Numbers ---

  function watts(w) {
    if (w == null) return "–";
    return w > 0 && w < 0.005 ? "0.01" : w.toFixed(w < 0.995 ? 2 : 1);
  }

  function millis(ms) {
    if (ms == null) return "–";
    return ms.toFixed(ms >= 9.95 ? 0 : ms >= 0.995 ? 1 : 2);
  }

  function rate(r) {
    if (r == null) return "–";
    return r.toFixed(r >= 99.95 ? 0 : 1);
  }

  function joules(j) {
    if (!(j > 0)) return "–";
    const unit = j >= 1 ? [1, " J"] : j >= 1e-3 ? [1e-3, " mJ"] : [1e-6, " µJ"], x = j / unit[0];
    return x.toFixed(x >= 99.95 ? 0 : 1) + unit[1];
  }

  function int(n) { return Math.round(n).toLocaleString("en-US"); }

  function count(n, one, many) { return int(n) + " " + (n === 1 ? one : many || one + "s"); }

  // --- Names ---

  // version is the name of a version: "Energy-redundant (all cores)" is just "All cores".
  function version(label) {
    const m = /^Energy-redundant \((.+)\)$/.exec(label || "");
    return m ? m[1].charAt(0).toUpperCase() + m[1].slice(1) : label;
  }

  // shortFunc drops the import path: "…/demo/app/search.rankNaive" is "search.rankNaive".
  function shortFunc(f) { return (f || "").slice((f || "").lastIndexOf("/") + 1); }

  // eco says in a few words what the watts on this page are.
  function eco(energy) {
    if (!energy.ok) return "EcoBPF does not run, so there are no watts";
    return / mock energy/.test(energy.text) ? "EcoBPF makes up its watts (mock)" : "EcoBPF is reading, watts are estimates";
  }

  // whole is about the whole process: its cores, and its watts or how to get them.
  function whole(st, cores) {
    if (cores == null) return "Waiting for the first reading.";
    const le = seen(st.live_energy), busy = "It keeps " + cores.toFixed(cores < 0.095 ? 2 : 1) + " of " + count(st.cores, "core") + " busy";
    if (le) return busy + " and uses about " + watts(le.app_w) + "\u00a0W.";
    return busy + (st.energy.ok ? ". EcoBPF has not seen it at work, so there are no watts." : ". For watts, start EcoBPF: sudo ecobpf serve");
  }

  // seen is the live energy if EcoBPF saw On Campus at all, else null: no samples means that
  // nobody knows, not 0 W.
  function seen(le) { return le && le.app_w > 0 ? le : null; }

  // --- Which version is better ---

  // better is a version that does the same with less work, or null: the efficient one that the
  // active version is built on ("Optimized, plus …"), else the first efficient one. A version
  // with work that nobody needs can also go back to the plain one.
  function better(slot) {
    const a = slot.active;
    if (a.kind === "efficient") return null;
    const of = function (kind) { return slot.variants.filter(function (v) { return v.name !== a.name && v.kind === kind; }); };
    const good = of("efficient"), plain = a.kind === "redundant" ? of("baseline") : [];
    return good.concat(plain).find(function (v) { return (a.about || "").startsWith(v.label + ","); }) || good[0] || plain[0] || null;
  }

  // less is how many percent less a version needs, as in the dashboard: 99.7% is not "100% less",
  // because that would be nothing. least is for a limit: it is never rounded up.
  function less(pct, least) { return pct >= 99.5 ? Math.floor(10 * pct) / 10 : least ? Math.floor(pct) : Math.round(pct); }

  // raced is what the last race says about the active version of a feature: {to, pct}, or null.
  function raced(last, slot) {
    if (!last || last.slot !== slot.name || !(last.saving_pct > 0) || last.winner === slot.active.label) return null;
    return last.phases.some(function (p) { return p.variant.name === slot.active.name; }) ? { to: version(last.winner), pct: less(last.saving_pct) } : null;
  }

  // headline is about the feature that uses the most energy and could use less. hot is its name.
  function headline(st) {
    const le = seen(st.live_energy), w = function (s) { return le ? le.slots[s.name] || 0 : 0; };
    const plain = function (s) { return s.active.kind === "redundant" ? 0 : 1; };
    const s = st.slots.filter(better).sort(function (a, b) { return w(b) - w(a) || plain(a) - plain(b); })[0];
    const sub = "Pick another version, and the next request uses it.";
    if (!s) return { hot: "", title: "Every feature runs its best version", sub: sub };
    const race = raced(st.compare.last, s);
    return { hot: s.name, sub: sub, title: s.label + " runs " + version(s.active.label) + ", " + (race ? race.to + " needs " + race.pct + "% less energy" : version(better(s).label) + " does the same with less work") };
  }

  // --- Lanes: the watts of the last five minutes ---

  // lane is a feature's curve as points in a picture that is w wide and h high. K is the height
  // of a watt.
  function lane(times, values, now, w, h, K) {
    const from = now - 300000;
    return times.map(function (t, i) { return [Math.round(10 * w * Math.max(0, Date.parse(t) - from) / 300000) / 10, Math.round(10 * (h - K * values[i])) / 10]; });
  }

  function highest(slots) {
    let top = 0;
    for (const name in slots) for (const v of slots[name]) if (v > top) top = v;
    return top;
  }

  // --- Races ---

  // progress is how far a race is: 0 to 1 for each of its runs.
  function progress(c) {
    return Array.from({ length: c.phases || 2 }, function (_, i) { return i + 1 < c.phase ? 1 : i + 1 === c.phase ? c.done : 0; });
  }

  // lasts is about how long a race takes. After each run it waits for EcoBPF's next interval.
  function lasts(rounds, settle, run) {
    const s = 2 * rounds * (settle + run + 2);
    return s < 100 ? s + " seconds" : Math.round(s / 60) + " minutes";
  }

  // racing says what a race does at the moment.
  function racing(c) {
    const name = version(c.variant), left = c.left_s > 0 ? ", " + count(Math.ceil(c.left_s), "second") + " left" : "", all = "Versions switch by themselves until the race ends.";
    if (!c.phase) return { title: "The race starts", sub: all };
    const now = c.stage === "settling" ? " warms up" + left : c.stage === "waiting for EcoBPF" ? " is done, waiting for EcoBPF" : " runs" + left;
    return { title: name + now, sub: "Run " + c.phase + " of " + c.phases + ". " + all };
  }

  // rivals reads the pair of a race, "slot:a:b": "Search ranking: Naive against Optimized".
  function rivals(pair, slots) {
    const p = (pair || "").split(":"), slot = slots.find(function (s) { return s.name === p[0]; });
    if (!slot) return "";
    const name = function (v) { const x = slot.variants.find(function (y) { return y.name === v; }); return x ? version(x.label) : v; };
    return slot.label + ": " + name(p[1]) + " against " + name(p[2]);
  }

  // broken says why the last race has no result.
  function broken(error) { return error === "context canceled" ? "The last race was stopped." : "The last race stopped: " + error + "."; }

  // verdict is the result of a race in a sentence, or why there is none.
  function verdict(last, endpoint) {
    const ph = last.phases, n = noun(endpoint);
    if (!last.winner || ph.length !== 2) return ph.some(function (p) { return p.j_per_request > 0; }) ? last.note : "No result: EcoBPF saw none of these functions at work.";
    const win = ph[0].variant.label === last.winner ? ph[0] : ph[1], lose = win === ph[0] ? ph[1] : ph[0];
    const cheap = win.at_most; // too cheap to be seen at all, so there is only a limit for it
    let s = version(win.variant.label) + " needed " + (cheap ? "at least " : "") + less(last.saving_pct, cheap) + "% less energy per " + n + " than " + version(lose.variant.label) + ": " + (cheap ? "less than " : "") + joules(win.j_per_request) + " instead of " + joules(lose.j_per_request);
    if (win.ms_per_request > 0 && lose.ms_per_request > 0) {
      s += win.ms_per_request < lose.ms_per_request ? ". It also answered faster" : ". But it answered slower";
      s += ", in " + millis(win.ms_per_request) + " instead of " + millis(lose.ms_per_request) + " milliseconds";
    }
    const runs = win.runs.length; // with more than one there is a winner only if this is true
    return s + "." + (runs > 1 ? " Each of its " + runs + " runs needed less than every run of " + version(lose.variant.label) + "." : "");
  }

  // --- Traffic ---

  // mixShare is the share of each action, in percent.
  function mixShare(mix) {
    let total = 0;
    for (const k in mix) total += mix[k];
    const out = {};
    for (const k in mix) out[k] = total > 0 ? (100 * mix[k]) / total : 0;
    return out;
  }

  // traffic says what the made-up visitors do now.
  function traffic(st) {
    const t = st.traffic, sc = st.scenarios.find(function (x) { return x.name === st.scenario; });
    if (!t.running) return { title: "Nobody asks for anything right now", sub: "Start a scenario, and made-up students and teachers use On Campus." };
    return { title: (sc ? sc.label : "Your own mix") + " sends " + int(t.req_per_s) + " requests a second", sub: (sc ? sc.about : "Set by hand.") + " " + count(t.users, "visitor") + " at the same time, " + (t.errors ? count(t.errors, "error") : "no errors") + " so far." };
  }

  const SR = { noun, nouns, rates, watts, millis, rate, joules, int, count, version, shortFunc, eco, whole, seen, better, less, raced, headline, lane, highest, progress, lasts, racing, rivals, broken, verdict, mixShare, traffic };
  if (typeof module !== "undefined" && module.exports) module.exports = SR;
  else root.SR = SR;
})(this);
