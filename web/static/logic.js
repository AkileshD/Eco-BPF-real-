// logic.js: numbers, addresses, stacks and On Campus's status, without a page and without a
// network. web/logic_test.js tests it under node (run from `go test ./web`). Every joule and
// watt that belongs to one function is an estimate.
(function (root) {
  "use strict";

  // --- Numbers ---

  // less is how many percent less something needs. What still needs 0.3% is not "100% less",
  // because that would be nothing. least is for a limit: it is never rounded up.
  function less(pct, least) {
    return pct >= 99.5 ? Math.floor(10 * pct) / 10 : least ? Math.floor(pct) : Math.round(pct);
  }

  function fmtJ(j) {
    if (!isFinite(j) || j === 0) return "0 J";
    const a = Math.abs(j);
    if (a >= 1000) return (j / 1000).toFixed(2) + " kJ";
    if (a >= 10) return j.toFixed(1) + " J";
    if (a >= 1) return j.toFixed(2) + " J";
    if (a >= 0.001) return (j * 1000).toFixed(1) + " mJ";
    return (j * 1e6).toFixed(0) + " µJ";
  }

  // fmtWeight shows the weight of samples in the unit of their event: processor cycles for
  // "cycles", processor time for "cpu-clock" (its weight is ns). A function's share of the
  // weight is its share of the energy.
  function fmtWeight(w, event) {
    if (!isFinite(w) || w < 0) return "–";
    if (event === "cpu-clock") {
      if (w >= 1e9) return (w / 1e9).toFixed(2) + " s of processor time";
      return (w / 1e6).toFixed(1) + " ms of processor time";
    }
    for (const u of [[1e12, " trillion"], [1e9, " billion"], [1e6, " million"], [1e3, " thousand"]]) if (w >= u[0]) return (w / u[0]).toFixed(1) + u[1] + " cycles";
    return w + " cycles";
  }

  // fmtMs is a time per request: µs below 1 ms, then ms with 2 decimals, 1 from 10 ms.
  function fmtMs(ms) {
    if (!(ms > 0) || !isFinite(ms)) return "–";
    if (ms < 1) return Math.max(1, Math.round(ms * 1000)) + " µs";
    return ms.toFixed(ms < 10 ? 2 : 1) + " ms";
  }

  // shortName drops the import path of a Go symbol: "github.com/a/b/search.rankNaive" →
  // "search.rankNaive". Slashes inside parentheses or brackets (receivers, type parameters)
  // are kept. Names from C++ and Rust have no path, but a division is called
  // "shop::Price::operator/" there.
  function shortName(name) {
    if (name.includes("::") || name.endsWith("operator/")) return name;
    let cut = name.length;
    for (const c of ["(", "["]) {
      const i = name.indexOf(c);
      if (i >= 0 && i < cut) cut = i;
    }
    const version = /(\/|%2e)v\d+\./.exec(name.slice(0, cut)); // pgx/v5.Connect is pgx.Connect
    if (version) {
      cut = version.index;
      name = name.slice(0, cut) + name.slice(cut + version[0].length - 1);
    }
    const slash = name.lastIndexOf("/", cut - 1);
    return slash >= 0 ? name.slice(slash + 1) : name;
  }

  // ending is the last part of a long name, which says more than its beginning: "rankNaive" of
  // "search.rankNaive", "sum" of "shop::Basket::sum". The compiler's own ending stays: "dictFind.isra.0".
  // Code without a name is told apart by its place: "+0x198680" of "libc.so.6+0x198680".
  function ending(name) {
    const at = name.search(/\+0x[0-9a-f]+$/);
    if (at > 0) return name.slice(at);
    const m = /^(.*?)((?:\.(?:isra|part|constprop|cold|llvm|lto_priv)(?:\.\d+)*)*)$/.exec(name), last = m[1].split(/\.|::/).pop();
    return /[[\]]/.test(name) || /^\d*$/.test(last) ? name : last + m[2]; // python3.12 is no function
  }

  // sortRows returns a sorted copy: numbers by size, everything else as text. Rows that are
  // equal keep the order of their keys, so they don't jump between two answers.
  function sortRows(rows, column, down, key) {
    return rows.slice().sort(function (a, b) {
      const x = a[column], y = b[column];
      const c = typeof x === "number" && typeof y === "number" ? x - y : String(x).localeCompare(String(y));
      return (down ? -c : c) || (key(a) < key(b) ? -1 : key(a) > key(b) ? 1 : 0);
    });
  }

  // --- Addresses ---

  const PAGES = ["now", "whatif", "outside", "present", "function", "functions", "stacks", "history", "programs", "sites", "compare", "sure"];
  const TIMES = ["at", "a", "b"]; // from-to, in seconds: the time that is shown, and the two of Compare
  // The pages of the dashboard before S47. Their addresses still work.
  const BEFORE = { live: ["now"], flame: ["stacks"], processes: ["programs"], variants: ["compare", "versions"], advisor: ["compare", "versions"] };

  // parseHash reads "#functions;comm=oncampus;at=1766700720-1766700780" into
  // {page: "functions", comm: "oncampus", at: [from, to]}. Unknown pages are Now.
  function parseHash(hash) {
    const parts = (hash || "").replace(/^#/, "").split(";"), old = BEFORE[parts[0]];
    const out = { page: old ? old[0] : PAGES.includes(parts[0]) ? parts[0] : "now" };
    if (old && old[1]) out.kind = old[1];
    for (const p of parts.slice(1)) {
      const i = p.indexOf("=");
      if (i < 1) continue;
      let value = p.slice(i + 1);
      try {
        value = decodeURIComponent(value);
      } catch (e) {
        continue; // not an address that this page wrote
      }
      const key = p.slice(0, i), at = /^(\d+)-(\d+)$/.exec(value);
      if (TIMES.includes(key)) {
        if (at && +at[2] > +at[1]) out[key] = [1000 * at[1], 1000 * at[2]];
      } else if (key === "pid") {
        if (/^\d+$/.test(value)) out.pid = Number(value);
      } else {
        out[key] = value;
      }
    }
    return out;
  }

  function makeHash(page, params) {
    let s = "#" + page;
    for (const key in params) {
      let value = params[key];
      if (value === null || value === undefined || value === "" || key === "page") continue;
      if (TIMES.includes(key)) value = Math.floor(value[0] / 1000) + "-" + Math.floor(value[1] / 1000);
      s += ";" + key + "=" + encodeURIComponent(value).replace(/%2F/g, "/").replace(/%3A/g, ":");
    }
    return s;
  }

  // --- Stacks ---

  function frameKind(name) {
    if (name === "[kernel]") return "kernel";
    if (name.startsWith("[unknown]")) return "unknown";
    return "user";
  }

  // buildFlameTree folds the stacks of /flame into a tree: all → one node per process,
  // "comm (pid)" → its frames, root first. value is the energy of a node with everything it
  // calls, self the energy of the stacks that end there.
  function buildFlameTree(stacks) {
    const all = { name: "all", kind: "root", value: 0, self: 0, children: new Map() };
    for (const s of stacks) {
      const e = s.energy_j;
      if (!(e > 0)) continue;
      all.value += e;
      let node = child(all, s.comm + " (" + s.pid + ")", "process");
      node.value += e;
      for (const f of s.frames) {
        node = child(node, f, frameKind(f));
        node.value += e;
      }
      node.self += e;
    }
    return all;
  }

  function child(node, name, kind) {
    let c = node.children.get(name);
    if (!c) node.children.set(name, c = { name: name, kind: kind, value: 0, self: 0, children: new Map() });
    return c;
  }

  // findPath walks names from the root, as far as they are there: what somebody zoomed into
  // can be gone in the next answer.
  function findPath(tree, path) {
    let node = tree;
    const got = [];
    for (const name of path || []) {
      const c = node.children.get(name);
      if (!c) break;
      node = c;
      got.push(name);
    }
    return { node: node, path: got };
  }

  function matches(name, q) {
    return !!q && name.toLowerCase().includes(q.toLowerCase());
  }

  // searchFlame adds up the energy of all stacks that have a frame with q in its name, each
  // stack once, and says how many different functions that are.
  function searchFlame(stacks, q) {
    const names = new Set();
    let hit = 0, all = 0;
    for (const s of stacks) {
      all += s.energy_j;
      const found = s.frames.filter(function (f) { return matches(f, q); });
      if (found.length) hit += s.energy_j;
      found.forEach(function (f) { names.add(f); });
    }
    return { j: hit, share: all > 0 ? hit / all : 0, functions: names.size };
  }

  // callersOf adds up, over all stacks with fn in them, the energy per function that calls it.
  // Each caller counts once per stack.
  function callersOf(stacks, fn) {
    const by = new Map();
    for (const s of stacks) {
      const up = new Set();
      s.frames.forEach(function (f, i) { if (f === fn && i > 0 && s.frames[i - 1] !== fn) up.add(s.frames[i - 1]); });
      up.forEach(function (name) { by.set(name, (by.get(name) || 0) + s.energy_j); });
    }
    return Array.from(by, function (e) { return { name: e[0], j: e[1] }; }).sort(function (a, b) { return b.j - a.j || (a.name < b.name ? -1 : 1); });
  }

  // --- What the agent says about itself ---

  // trouble is a short warning for the header, or "" if the reading is fine.
  function trouble(health, down) {
    if (down) return "No answer from the agent";
    if (!health) return "";
    if (health.broken) return "The parts don't add up to the total";
    if (health.stalled) return "No new reading";
    if (health.last_error) return "The last reading failed";
    const s = health.sampler;
    if (s && s.cpu_samples > 0 && s.dropped > 0.01 * s.cpu_samples) return "Samples were lost";
    return "";
  }

  // --- On Campus's status (/staff-room/status.json), an optional extra ---

  // campus reads the status. Its label "Energy-redundant (all cores)" is just "All cores" here,
  // as in the Staff Room: what is wrong with it stands next to it.
  function campus(text) {
    return JSON.parse(text, function (key, value) {
      const m = typeof value === "string" && /^Energy-redundant \((.+)\)$/.exec(value);
      return m ? m[1].charAt(0).toUpperCase() + m[1].slice(1) : value;
    });
  }

  // After a failed question the page waits a while before the next one: a missing On Campus
  // would log an error every second.
  const OC_RETRY_MS = 10000;

  function ocRetryAt(now, ok) {
    return ok ? 0 : now + OC_RETRY_MS;
  }

  function ocDue(now, retryAt) {
    return now >= retryAt;
  }

  // swaps lists the version switches, oldest first, with the name of the feature.
  function swaps(oc) {
    if (!oc || !oc.swaps) return [];
    const label = {};
    for (const s of oc.slots || []) label[s.name] = s.label;
    return oc.swaps.map(function (w) { return Object.assign({ feature: label[w.slot] || w.slot }, w); });
  }

  // versionOf finds the feature and the version that a function belongs to.
  function versionOf(oc, fn) {
    for (const s of (oc && oc.slots) || []) {
      const v = s.variants.find(function (v) { return v.func === fn || (v.helpers || []).includes(fn); });
      if (v) return { slot: s, version: v };
    }
    return null;
  }

  // raceOf says how much less energy per request the last race found for another version of
  // this function: {to: "Optimized", pct: 92}, or null.
  function raceOf(oc, fn) {
    const last = oc && oc.compare && oc.compare.last, mine = versionOf(oc, fn);
    if (!last || !mine || last.slot !== mine.slot.name || !(last.saving_pct > 0) || last.winner === mine.version.label) return null;
    if (!last.phases.some(function (p) { return p.variant.name === mine.version.name; })) return null;
    return { to: last.winner, pct: less(last.saving_pct), slot: mine.slot.name };
  }

  // betterOf is the version to use instead of a feature's active one: the efficient version
  // that the active one is built on ("Optimized, plus …"), else the first efficient one. An
  // energy-redundant version can also go back to the baseline. null if nothing is better.
  function betterOf(slot) {
    const a = slot.active;
    if (!a || a.kind === "efficient") return null;
    const of = function (kind) { return slot.variants.filter(function (v) { return v.name !== a.name && v.kind === kind; }); };
    const good = of("efficient"), base = of("baseline");
    return good.concat(base).find(function (v) { return (a.about || "").startsWith(v.label + ","); }) || good[0] || (a.kind === "redundant" && base[0]) || null;
  }

  // advise explains in plain words what a feature's active version does and what to do about
  // it. It knows two things: On Campus's own description of the version, and its watts.
  function advise(slot) {
    const a = slot.active, better = betterOf(slot);
    if (a.kind === "efficient") return { verdict: "Nothing to do", why: a.about, better: null };
    const why = a.kind === "redundant" ?
      (a.about + " The answer is right, but the processor keeps working on something that nobody uses" + (a.helpers && a.helpers.length ? ", in the background (" + a.helpers.map(shortName).join(", ") + ")." : ".")) :
      a.about + (better ? " It does more work for each request than it has to." : "");
    return { verdict: better ? "Switch to " + better.label : "Nothing better is built in", why: why, better: better };
  }

  const L = {
    less, fmtJ, fmtWeight, fmtMs, shortName, ending, sortRows, PAGES, parseHash, makeHash, frameKind, buildFlameTree, findPath, matches, searchFlame, callersOf,
    trouble, campus, OC_RETRY_MS, ocRetryAt, ocDue, swaps, versionOf, raceOf, betterOf, advise,
  };
  if (typeof module !== "undefined" && module.exports) module.exports = L;
  else root.EcoLogic = L;
})(typeof window !== "undefined" ? window : globalThis);
