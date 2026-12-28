// sites.js: the thinking behind the page Sites (serve -requests): which page of which site uses
// the energy, where its block stands in the picture, and the words for it. No page and no
// network here; web/logic_test.js tests it. Every watt and joule of a page is an estimate.
(function (root) {
  "use strict";
  const node = typeof module !== "undefined" && module.exports;
  const F = root.EcoFlow || require("./flow.js"), W = root.EcoWords || require("./words.js"), D = root.EcoDraw || require("./draw.js");

  const by = function (key) { return function (x) { return x[key]; }; };
  const most = function (list, of) { return list.reduce(function (a, x) { return Math.max(a, of(x)); }, 0); };
  const clamp = function (x, a, b) { return Math.max(a, Math.min(b, x)); };

  // --- What the agent says ---

  const verb = function (method) { return method === "GET" ? "" : method + " "; }; // GET is the usual one

  // read turns an answer of /api/v1/requests into sites with their pages, in watts. The same page
  // can be in two programs, such as a proxy and the app behind it. Both count the same requests,
  // so their energy adds up and their requests don't.
  function read(answer) {
    const sec = F.secondsOf(answer.window), sites = new Map(), programs = new Map();
    for (const s of answer.servers) {
      const program = programs.get(s.comm) || { name: s.comm, comm: s.comm, service: s.service, w: 0, rest: 0, more: 0, few: 0, n: 0 };
      programs.set(s.comm, program);
      if (program.service !== s.service) program.service = ""; // the same program runs in several services
      program.w += s.energy_j / sec;
      program.rest += s.rest_j / sec; // for no page in particular
      program.more += s.more_j / sec; // for pages that the answer does not name, and how many those are
      program.few += s.count - s.pages.length;
      program.n += s.requests - F.sum(s.pages, by("requests"));
      for (const p of s.pages) {
        const host = p.host || "(no host)", key = p.method + " " + p.path, site = sites.get(host) || { name: host, pages: new Map() };
        const page = site.pages.get(key) || { key: key, site: host, method: p.method, path: p.path, name: verb(p.method) + p.path, w: 0, pm: 0, samples: 0, parts: new Map() };
        const part = page.parts.get(program) || { program: program, w: 0, n: 0 };
        if (p.energy_j > 0) page.pm = page.w ? F.both(page.pm, p.margin_j / sec) : p.margin_j / sec;
        page.w += p.energy_j / sec;
        page.samples += p.samples;
        part.w += p.energy_j / sec;
        part.n += p.requests;
        page.parts.set(program, part);
        site.pages.set(key, page);
        sites.set(host, site);
      }
    }
    const list = Array.from(sites.values()).map(function (s) {
      const all = Array.from(s.pages.values()).map(function (p) {
        const parts = Array.from(p.parts.values()).sort(function (a, b) { return b.w - a.w; }), n = most(parts, by("n"));
        return Object.assign(p, { parts: parts, n: n, rate: n / sec, each: n ? p.w * sec / n : 0 });
      });
      return { name: s.name, pages: all, w: F.sum(all, by("w")), rate: F.sum(all, by("rate")) };
    });
    const all = Array.from(programs.values()).sort(F.steady), few = most(all, by("few")), w = F.sum(all, by("more")), rate = most(all, by("n")) / sec;
    return { seconds: sec, intervals: answer.window.intervals, total: answer.window.package_j / sec, sites: list.sort(F.steady), programs: all, rest: F.sum(all, by("rest")),
      more: { few: few || 1, name: few ? W.count(few, "more page") : "More pages", w: w, rate: rate, each: rate ? w / rate : 0 } };
  }

  // pagesOf are the pages of all sites, or of one.
  function pagesOf(sites, only) {
    return sites.reduce(function (all, s) { return only && s.name !== only ? all : all.concat(s.pages); }, []);
  }

  // chosen is the page that the headline talks about: the one in the address (null if nobody
  // asked for that), or the one that uses the most. That one stays until another uses clearly more.
  function chosen(sites, route, last) {
    const all = pagesOf(sites, route.site), find = function (site, key) { return all.find(function (p) { return p.site === site && p.key === key; }) || null; };
    if (route.path) return find(route.site || route.of, route.path);
    const best = all.reduce(function (a, p) { return !a || p.w > a.w ? p : a; }, null), old = last && find(last.site, last.key);
    return old && old.w >= 0.85 * best.w ? old : best;
  }

  // --- Where the blocks stand ---

  const GAP = 28; // px between two sites
  const SMALL_PAGE = 0.01, SMALL_SITE = 0.05; // less than this part of all requests, and of their watts
  const NEEDLE = 4; // px: a page that is narrower is hardly ever asked for

  // together makes one block of all that would be too small to see. keep stays on its own. A page
  // that was asked for before this time still has energy, but no request and so no width. It goes
  // in there too.
  function together(list, keep, all, part, name) {
    const small = list.filter(function (x) { return x !== keep && (!x.rate || x.rate < part * all.rate && x.w < part * all.w); });
    if (small.length < 2 && small.every(by("rate"))) return list.slice();
    const w = F.sum(small, by("w")), rate = F.sum(small, by("rate"));
    return list.filter(function (x) { return !small.includes(x); }).concat(rate ? { few: small.length, name: W.count(small.length, name), site: small[0].site, w: w, rate: rate, each: w / rate } : []);
  }

  // dear puts the page first that costs the most. Two that cost about the same keep their order,
  // so that the picture does not jump every second.
  function dear(a, b) {
    const size = function (p) { return p.each > 0 ? Math.round(3 * Math.log2(p.each)) : -99; };
    return size(b) - size(a) || (a.name < b.name ? -1 : a.name > b.name ? 1 : 0);
  }

  // place puts the blocks side by side on a line at y1. A block is as wide as its page is asked
  // for and as high as one request costs, so its area is its watts. The site that uses the most
  // comes first, and in it the page that costs the most. So names have room above the blocks to
  // their right. KX and KY are the px of one request a second and of one joule.
  function place(d, only, x0, x1, y0, y1) {
    const sites = d.sites.filter(function (s) { return !only || s.name === only; }), high = y1 - y0;
    const all = { rate: F.sum(sites, by("rate")), w: F.sum(sites, by("w")) }, home = sites.find(function (s) { return d.page && s.name === d.page.site; });
    const groups = (only ? sites : together(sites, home, all, SMALL_SITE, "more site").concat(d.more.rate ? d.more : [])).map(function (s) {
      return { site: s, pages: (s.few ? [s] : together(s.pages, d.page, all, SMALL_PAGE, "more page")).filter(by("rate")).sort(dear) };
    }).filter(function (g) { return g.pages.length; });
    const pages = groups.flatMap(by("pages"));
    let KX = (x1 - x0 - GAP * (groups.length - 1)) / (F.sum(pages, by("rate")) || 1);
    // The page that costs the most is as high as the picture. But one that is hardly ever asked
    // for must not make the others flat, so it is cut off.
    let KY = high / (most(pages.filter(function (p) { return p.rate * KX >= NEEDLE; }), by("each")) || most(pages, by("each")) || 1);
    // No page covers more of the picture than its share of the processor's watts. So one that uses
    // almost nothing is small, also when it is the only one. Who picks a site wants to see it closer.
    const less = only ? 1 : Math.min(1, Math.sqrt((x1 - x0) * high / (KX * KY * d.total)));
    KX *= less;
    KY *= less;
    let x = x0;
    for (const g of groups) {
      g.x = x;
      g.blocks = g.pages.map(function (p) {
        const tall = p.each * KY, b = { p: p, group: g, on: p === d.page, x: x, y: y1 - Math.min(high, tall), w: p.rate * KX, h: Math.min(high, tall), cut: tall > 1.001 * high };
        x += b.w;
        return b;
      });
      x += GAP;
    }
    return { KX: KX, KY: KY, groups: groups };
  }

  // --- Where the names stand ---

  const LINE = 43; // px: a name and the numbers below it

  const plain = function (text, size) { return 1.2 * D.widthOf(text, size) + 2; }; // in the letters of a sentence, which are wider
  const meets = function (a, b, gap) { return a.x < b.x + b.w + gap && a.x + a.w + gap > b.x && a.y < b.y + b.h && a.y + a.h > b.y; };

  // title is the name of a block. It says the site if that does not stand below.
  function title(b) {
    const p = b.p, g = b.group;
    if (g.site.few) return p.name;
    if (p.few) return g.named ? (g.blocks.length === 1 ? W.count(p.few, "page") : p.name) : W.count(p.few, "page") + " of " + p.site;
    return g.named ? p.name + (p.key === "GET /" ? " (start page)" : "") : verb(p.method) + p.site + p.path;
  }

  // names says where the names stand. That of a site is below its blocks if there is room: named
  // says so, free is the room. That of a page is in its block if this is the chosen one and big
  // enough, or else above it. The biggest get their place first. A name that would cover another
  // one moves up, and a line leads down to its block. One without a place is left out, it is in
  // the list.
  function names(groups, width) {
    const end = width - 32, taken = [], out = [], blocks = groups.flatMap(by("blocks"));
    groups.forEach(function (g, i) {
      g.free = (i + 1 < groups.length ? groups[i + 1].x - GAP / 2 : end) - g.x;
      g.named = g.free >= Math.min(90, plain(g.site.name, 15));
    });
    blocks.slice().sort(function (a, b) { return b.on - a.on || b.p.w - a.p.w; }).forEach(function (b, i) {
      if (b.group.site.few && b.group.named || i > 9 && b.w < 90) return;
      const name = title(b), wide = function (size) { return Math.max(D.widthOf(name, size, b.on), plain(sum(b.p), 13)) + 4; };
      if (b.on && b.h > 84 && b.w > wide(18) + 26) return out.push({ b: b, name: name, inside: true, x: b.x + 14, y: b.y + (b.cut ? 24 : 12), w: wide(18) });
      const w = wide(15), at = { b: b, name: name, x: clamp(b.x + 8, 8, end - w), y: b.y - LINE, w: w, h: LINE - 1 };
      for (const q of blocks) if (at.x < q.x + q.w && at.x + w > q.x) at.y = Math.min(at.y, q.y - LINE); // above every block below it
      const other = function () { return taken.find(function (q) { return meets(at, q, 10); }); };
      for (let q = other(); q; q = other()) at.y = q.y - LINE;
      at.right = at.x < b.x + 8; // it had to move to the left, so it ends above its block
      if (at.y < b.y - LINE - 5) {
        const from = at.y + (at.right ? LINE - 1 : 6);
        at.lead = { x: b.x + Math.min(4, b.w / 2) - 1, y: from, w: 2, h: b.y - from };
      }
      if (at.y < 0 || at.lead && !b.on && taken.some(function (q) { return meets(at.lead, q, 2); })) return;
      taken.push(at);
      if (at.lead) taken.push(at.lead);
      out.push(at);
    });
    return out;
  }

  // --- Words ---

  // joules is the energy of one request, with so many digits that it fits the watts beside it.
  function joules(j, long) {
    const mj = 1000 * j, small = mj < 995;
    const n = small ? (mj < 0.995 ? mj.toPrecision(2) : mj.toFixed(mj < 9.95 ? 1 : 0)) : j.toFixed(j < 9.995 ? 2 : j < 99.95 ? 1 : 0);
    return n + (long ? (small ? " millijoules" : " joules") : small ? " mJ" : " J");
  }

  // often is a number of requests a second.
  function often(r) {
    return r >= 9.95 ? Math.round(r).toLocaleString("en") : String(Number(r < 0.95 ? r.toPrecision(2) : r.toFixed(1)));
  }

  const sum = function (p) { return joules(p.each) + " × " + often(p.rate) + " a second = " + W.watts(p.w) + " W"; };

  function asked(p) {
    const times = function (n) { return n === "1" ? "once" : n + " times"; };
    if (!p.n) return "nobody asked for it, but an earlier request still ran";
    return "it was asked for " + (p.rate < 0.95 ? times(String(p.n)) : times(often(p.rate)) + " a second");
  }

  // words are the headline, in two parts because the line may break between them, and the sentence
  // below it without its beginning, which is the time.
  function words(d, route, past) {
    const p = d.page;
    if (!p) { // the address names a page, but nobody asked for that one
      const cut = route.path.indexOf(" ");
      return { title: [verb(route.path.slice(0, cut)) + (route.site || route.of), route.path.slice(cut + 1) + " was not asked for"], sub: "people asked for other pages." };
    }
    const home = pagesOf(d.sites, p.site).find(function (x) { return x.key === "GET /"; }), visits = home && home !== p && home.each > 0 ? Math.round(p.each / home.each) : 0;
    return { title: [verb(p.method) + p.site, p.path + (past ? " used" : " uses") + " about " + W.watts(p.w) + " of " + W.watts(d.total) + " watts"],
      sub: asked(p) + "." + (p.each ? " One request " + (past ? "cost" : "costs") + " about " + joules(p.each, true) + (visits >= 3 ? ", as much as " + visits + " visits to the start page." : ".") : "") };
  }

  const E = { read, pagesOf, chosen, together, place, names, joules, often, sum, words };
  if (node) module.exports = E;
  else root.EcoSites = E;
})(typeof window !== "undefined" ? window : globalThis);
