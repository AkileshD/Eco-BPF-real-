// page-sites.js: which page of which site uses the energy (serve -requests). Every page is a
// block: as wide as it is asked for, and as high as one request costs. So its area is its watts.
(function (root) {
  "use strict";
  const L = root.EcoLogic, W = root.EcoWords, h = root.EcoView.h, Picture = root.EcoDraw.Picture, S = root.EcoStream, E = root.EcoSites;
  const pages = root.EcoPages, watt = S.watt, clamp = S.clamp;
  const px = function (x) { return x.toFixed(1) + "px"; };

  pages.sites = {
    load: async function (ask, v) {
      if (v.health && !v.health.requests) return { off: true };
      const m = v.memory, d = E.read(await ask("/requests?n=200&" + (v.past ? v.window : "window=" + (m.window || "1m")) + v.filter));
      d.page = m.last = E.chosen(d.sites, v.route, m.last);
      return d;
    },
    draw: function (d, v) {
      if (d.off) return off();
      if (!E.pagesOf(d.sites, v.route.site).length) return nothing(d, v);
      const t = E.words(d, v.route, v.past), list = v.route.kind === "list";
      const to = function (kind) { return v.link("sites", { site: v.route.site, of: v.route.of, path: v.route.path, kind: kind }); };
      return { title: [t.title[0], h("wbr"), t.title[1]], sub: when(v).concat(t.sub),
        kinds: [{ name: "Side by side", on: !list, href: to("") }, { name: "List", on: list, href: to("list") }],
        body: function (w, height) { return list ? table(d, v, w) : v.phone || w < 760 ? tall(d, v, w) : wide(d, v, w, height); } };
    },
  };

  // when starts a sentence with the time. It can be picked there.
  function when(v) {
    if (v.past) return ["From " + W.clock(v.past.from) + " to " + W.clock(v.past.to) + " "];
    return ["In the ", S.pick(v.memory.window || "1m", S.WINDOWS, function (x) { v.memory.window = x; v.refresh(); }, "Time"), " "];
  }

  // --- When there is nothing to draw ---

  function off() {
    return { title: "This agent does not look at requests", sub: "It can say which site and which page uses the energy, for web servers written in Go, such as Caddy.", body: function () {
      return h("div", { class: "help" }, h("h2", null, "Switch it on"), h("code", null, "sudo ecobpf serve -requests"),
        h("p", null, "The web servers need no change and no restart. EcoBPF sets a probe where they start to answer, and takes it away when it stops. Each request then takes some millionths of a second longer."),
        h("p", null, "Whoever can open this dashboard then sees which sites and pages are asked for. Numbers in an address become {id}, and nothing behind a question mark is ever read."));
    } };
  }

  function nothing(d, v) {
    const all = { at: null, comm: null, service: null, pid: null }, held = v.route.site || v.route.comm || v.route.pid;
    const now = { q: "What runs now?", a: "Follow the program that uses the most", href: v.link("now", all) };
    if (v.past && !d.intervals) {
      return { title: "Nothing is known about requests at that time", sub: v.health && v.health.history ? "The agent did not run then, or it did not look at requests." : "This agent saves no history, so it only knows the last minutes.", body: function () {
        return S.lines([{ q: "What ran then?", a: "The programs and functions of that time", href: v.link("now") }, now]);
      } };
    }
    return { title: "Nobody asked for a page", sub: when(v).concat(held ? "nobody asked for a page of this one." : "no web server that EcoBPF knows got a request."), body: function () {
      return S.lines([held && { q: "What about the others?", a: "All sites and pages", href: v.link("sites", { comm: null, service: null, pid: null }) },
        { q: "Which servers does it know?", a: "Those written in Go, such as Caddy. It can't tell the requests of others apart, such as nginx" }, now]);
    } };
  }

  // --- Side by side ---

  // skyline draws the blocks and the line over them. The chosen one is yellow, and never too
  // thin to be seen.
  function skyline(P, groups, y) {
    const line = [[0, y]];
    for (const g of groups) {
      line.push([g.x, y]);
      g.blocks.forEach(function (b, i) {
        P.rect(b.x, b.y, Math.max(b.on ? 3 : 0.5, b.w), b.h, b.on ? "mark" : "p2");
        if (i && !b.on && !g.blocks[i - 1].on) P.rect(b.x, b.y, 1, b.h, "bg");
        if (b.cut) P.rect(b.x - 1, b.y + 14, b.w + 2, 3, "bg");
        line.push([b.x, b.y], [b.x + b.w, b.y]);
        if (i === g.blocks.length - 1) line.push([b.x + b.w, y]);
      });
    }
    P.line(line.concat([[P.width, y]]), { w: 1.75 });
  }

  // wide is the picture with all names. What the blocks mean, and what else there is to say, is
  // in its free corner on the right. If there is none, the picture gets lower (low), and that
  // goes below it.
  function wide(d, v, w, height, low) {
    const P = new Picture(w, height), y = height - 66, g = E.place(d, v.route.site, 32, w - 32, 52, y), names = E.names(g.groups, w);
    const blocks = g.groups.flatMap(function (x) { return x.blocks; });
    skyline(P, g.groups, y);
    for (const x of g.groups) if (x.named) P.texts.push(below(x, y + 12, v));
    for (const n of names) {
      if (n.lead) P.line([[n.lead.x + 1, n.lead.y], [n.lead.x + 1, n.b.y]]);
      P.texts.push(h(n.b.on ? "div" : "a", { key: "n" + (n.b.p.site || "") + n.b.p.name, class: "block" + (n.inside ? " in" : n.right ? " right" : ""), href: n.b.on ? null : link(n.b.p, v), title: hint(n.b.p),
        style: "left:" + px(n.x) + ";top:" + px(n.y) + ";width:" + px(n.w) }, h("b", null, n.b.on && !n.inside ? h("span", { class: "hl" }, n.name) : n.name), h("small", null, E.sum(n.b.p))));
    }
    for (const b of blocks) { // every block is a link, also one without a name; for the keyboard there is the list
      P.texts.push(h("a", { key: "o" + (b.p.site || "") + b.p.name, class: "over", tabindex: -1, "aria-hidden": "true", title: hint(b.p), href: link(b.p, v), style: "left:" + px(b.x) + ";top:" + px(b.y) + ";width:" + px(Math.max(3, b.w)) + ";height:" + px(b.h) }));
    }
    const rows = facts(d, v), need = 116 + (w < 1200 ? 60 : 46) * rows.length;
    const free = blocks.concat(names).reduce(function (x, q) { return q.y < need ? Math.max(x, q.x + q.w + 28) : x; }, Math.round(0.508 * w));
    if (w - 32 - free > 430) {
      key(P, g, free, 0);
      P.texts.push(S.lines(rows, { style: "position:absolute;left:" + px(free) + ";right:32px;top:104px" }));
      return P.node();
    }
    if (!low) return wide(d, v, w, height - 116, true);
    const K = new Picture(w, 116);
    key(K, g, 32, 16);
    return [P.node(), K.node(), S.lines(rows)];
  }

  // below is the name of a site under its blocks, with as many words as there is room for.
  function below(g, y, v) {
    const s = g.site, all = [E.often(s.rate) + " requests a second, " + watt(s.w), E.often(s.rate) + " a second, " + watt(s.w), watt(s.w)];
    const says = all.find(function (t) { return 1.2 * root.EcoDraw.widthOf(t, 13) + 2 <= g.free; }) || all[2];
    return h(s.few ? "span" : "a", { key: "s" + s.name, class: "site", title: s.few ? null : s.name + "\n" + all[0], href: s.few ? null : v.link("sites", { site: v.route.site ? null : s.name }), style: "left:" + px(g.x) + ";top:" + px(y) + ";max-width:" + px(g.free) },
      h("b", null, s.name), h("small", null, says));
  }

  // link leads to a page, or to the list if a block is several of them.
  function link(p, v) {
    if (p.few) return v.link("sites", { kind: "list", site: p.site || v.route.site });
    return v.link("sites", { site: v.route.site, of: v.route.site ? null : p.site, path: p.key });
  }

  const hint = function (p) { return (p.few ? "" : p.site + "\n") + p.name + "\n" + E.sum(p) + (p.pm > 0 ? "\n" + W.between(p.w, p.pm) : ""); };

  // key is one block of a round size that explains all of them.
  function key(P, g, x, y) {
    const round = function (scale, least) { // 1, 2, 5, 10, …: the first one that is wide enough
      for (let e = -6; e < 7; e++) for (const m of [1, 2, 5]) if (m * Math.pow(10, e) * scale >= least) return m * Math.pow(10, e);
      return 1;
    };
    const r = round(g.KX, 52), j = round(g.KY, 30), w = Math.min(240, r * g.KX), high = Math.min(86, j * g.KY), left = x + 58, top = y + 2;
    P.rect(left, top, w, high, "p2").line([[left, top + high], [left, top], [left + w, top], [left + w, top + high]], { w: 1.75 });
    const short = function (text) { return text.replace(/(\.\d*?)0+ /, "$1 ").replace(". ", " "); }; // 0.2 mJ, not 0.20 mJ
    P.text(left - 8, top + high / 2 - 9, short(E.joules(j)), { right: true }).text(left, top + high + 4, E.often(r) + " a second").text(left + 9, top + high / 2 - 9, short(watt(r * j)), { cls: "ink" });
    P.texts.push(h("p", { class: "means", style: "left:" + px(left + Math.max(w, 76) + 22) + ";top:" + px(y - 2) }, "As wide as it is asked for,", h("br"), "as high as one request costs.", h("br"), "So the area is what it uses."));
  }

  function facts(d, v) {
    const p = d.page, first = p && p.parts[0], top = d.programs.reduce(function (a, b) { return b.rest > a.rest ? b : a; });
    return [
      p && { q: "Where is it burned?", a: p.parts.slice(0, 3).map(function (x) { return watt(x.w) + " in " + W.program(x.program, v.oc); }).join(", "), href: v.link("now", { comm: first.program.comm, service: first.program.service, pid: null }) },
      p && p.method === "GET" && p.rate >= 0.5 && { q: "What if half were cached?", a: "Up to " + watt(first.w / 2) + " less, a prediction" },
      d.rest > 0.01 && { q: "What is for no page?", a: watt(d.rest) + ", such as garbage collection", href: v.link("outside", { comm: top.comm, service: top.service, pid: null }) },
      p && { q: "How sure is this?", a: W.between(p.w, p.pm) + ", from " + W.count(p.samples, "sample"), href: v.link("sure") },
    ].filter(Boolean);
  }

  // --- For a phone ---

  function tall(d, v, w) {
    const P = new Picture(w, 204), only = v.route.site;
    skyline(P, E.place(d, only, 16, w - 16, 14, 190).groups, 190);
    return [P.node(), h("p", { class: "note" }, "As wide as it is asked for, as high as one request costs."), d.sites.filter(function (s) { return !only || s.name === only; }).map(function (s) {
      const all = s.pages.slice().sort(function (a, b) { return b.w - a.w; }), shown = v.memory.all ? all : all.slice(0, 8);
      return h("div", { class: "plain", key: s.name }, h("h2", null, h("span", null, s.name), h("i", null, watt(s.w))), shown.map(function (p) {
        return h("a", { key: p.key, href: link(p, v) }, h("b", null, h("span", { class: p === d.page ? "hl" : "" }, p.name)), h("i", null, watt(p.w)), h("small", null, p.n ? E.joules(p.each) + " × " + E.often(p.rate) + " a second" : "began earlier"));
      }), shown.length < all.length ? showAll(all.length, v) : null);
    }), S.lines(facts(d, v))];
  }

  const showAll = function (n, v) { return h("p", { class: "more" }, h("button", { onclick: function () { v.memory.all = true; v.redraw(); } }, "Show all " + n)); };

  // --- The list ---

  function table(d, v, w) {
    const m = v.memory, sort = m.sort || "w", text = sort === "name" || sort === "site", down = text ? !!m.up : !m.up;
    const all = L.sortRows(E.pagesOf(d.sites, v.route.site), sort, down, function (p) { return p.site + p.key; }), shown = m.all ? all : all.slice(0, 40);
    const bars = w > 1200 ? clamp(0.24 * w, 0, 420) : 0, K = (bars - 20) / all.reduce(function (a, p) { return Math.max(a, p.w); }, 0.01);
    const bar = function (x, colour) { return bars ? h("td", { class: "bars" }, h("svg", { width: bars, height: 14, "aria-hidden": "true" }, h("path", { class: "f-" + colour, d: "M0 0h" + clamp(x * K, 0.5, bars).toFixed(1) + "v14H0z" }))) : null; };
    const head = function (key, name, cls) {
      return h("th", { class: cls, "aria-sort": sort === key ? (down ? "descending" : "ascending") : null }, h("button", { onclick: function () { m.up = sort === key && !m.up; m.sort = key; v.redraw(); } }, name));
    };
    const rest = function (name, program, x) { // what belongs to no page of the list
      return x > 0.004 ? h("tr", { key: name + program.comm, class: "rest" }, h("td", null, name, h("small", null, "in " + W.program(program, v.oc))), h("td", { class: "prog" }, "in " + W.program(program, v.oc)), h("td", { class: "num" }), h("td", { class: "num wide" }), h("td", { class: "num" }, W.watts(x), h("small")), bar(x, "p1")) : null;
    };
    return [h("table", { class: "functions sites" }, h("thead", null, h("tr", null, head("name", "Page"), head("site", "Site", "prog"), head("each", "One request", "num"), head("rate", "Requests a second", "num wide"), head("w", "Watts", "num"), bars ? h("th", { class: "bars", style: "width:" + Math.round(bars + 16) + "px" }) : null)),
      h("tbody", null, shown.map(function (p) {
        return h("tr", { key: p.site + p.key }, h("td", null, h("a", { class: p === d.page ? "hl" : "", title: p.site + "\n" + p.name, href: v.link("sites", { site: v.route.site, of: v.route.site ? null : p.site, path: p.key, kind: "list" }) }, p.name), h("small", null, p.site)), h("td", { class: "prog" }, p.site),
          h("td", { class: "num" }, p.each ? E.joules(p.each) : "–"), h("td", { class: "num wide" }, E.often(p.rate)), h("td", { class: "num" }, W.watts(p.w), h("small", null, W.plusMinus(p.w, p.pm))), bar(p.w, p === d.page ? "mark" : "p3"));
      }), d.programs.map(function (s) { return [rest(s.few > 0 ? W.count(s.few, "more page") : "More pages", s, s.more), rest("For no page in particular", s, s.rest)]; }))),
      shown.length < all.length ? showAll(all.length, v) : null];
  }
})(window);
