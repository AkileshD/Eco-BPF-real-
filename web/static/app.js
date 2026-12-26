// app.js: runs the dashboard: which page is open, asking the agent once a second, and the
// header. The pages are in page-*.js. Each one has
//   load(ask, v)  gets its data from /api/v1 with ask("/flow?…")
//   draw(d, v)    describes the page: {title, sub, kinds, body: function (width, height)}
// v is what they may know about the rest of the dashboard (see view below).
(function () {
  "use strict";
  const L = EcoLogic, W = EcoWords, h = EcoView.h, patch = EcoView.patch, pages = EcoPages;
  const API = "/api/v1";
  const ABOUT = ["function", "whatif", "outside"]; // these are about one program, that is no filter
  const PHONE = 720; // below this width everything is in one column
  const MENU = 1080; // and below this one the header has a menu
  const $ = function (id) { return document.getElementById(id); };

  const state = {
    route: L.parseHash(location.hash),
    shown: null, // {route, page, data}: what is on the screen
    memory: {}, // what a page remembers between two answers, such as the place of a handle
    health: null, healthAt: 0,
    down: null, // {since, tries, why} while the agent does not answer
    good: 0, // when it last answered
    seq: { last: 0, at: 0 }, // its newest interval, and since when
    brokenAt: 0, // when parts last did not add up
    oc: null, ocPID: 0, ocComm: "", ocRetryAt: 0, // On Campus's own status, if it runs
    due: 0, busy: false, menu: false,
  };

  function saved(key, fallback) {
    try {
      return localStorage.getItem(key) || fallback;
    } catch (e) {
      return fallback;
    }
  }

  function save(key, value) {
    try {
      localStorage.setItem(key, value);
    } catch (e) {
      // Storage blocked (private mode): it counts until the page is closed.
    }
  }

  // --- Asking ---

  // ask gets one answer from the agent. A question that it refuses is an Error with
  // refused set, no answer at all is any other Error.
  async function ask(path) {
    const res = await fetch(API + path, { cache: "no-store" });
    const body = await res.json();
    if (!res.ok) throw Object.assign(new Error(body.error || "status " + res.status), { refused: true });
    if (body.window && body.window.invariant_ok === false) state.brokenAt = Date.now(); // the parts are not the whole
    return body;
  }

  // onCampus reads the status of the demo college server, which knows the names of its
  // features and when somebody switched a version. It is optional: without it the dashboard
  // shows everything that the agent knows.
  async function onCampus() {
    if (!L.ocDue(Date.now(), state.ocRetryAt)) return;
    try {
      const res = await fetch(v().ocURL + "/staff-room/status.json", { cache: "no-store" });
      state.oc = await res.json();
      state.ocRetryAt = 0;
      if (state.ocPID !== state.oc.pid) { // which program is it for the agent?
        const p = (await ask("/processes?window=1m")).processes.find(function (p) { return p.pid === state.oc.pid; });
        state.ocComm = p ? p.comm : "";
        if (p) state.ocPID = p.pid;
      }
    } catch (e) {
      state.oc = null;
      state.ocRetryAt = L.ocRetryAt(Date.now(), false);
    }
  }

  // tick asks for what the open page needs, and draws it.
  async function tick() {
    if (document.hidden || state.busy) return;
    state.busy = true;
    const route = state.route, page = pages[route.page];
    const due = Date.now() >= state.due, check = Date.now() - state.healthAt > 4000;
    if (due || check || state.down) {
      try {
        if (check || state.down) {
          const now = await ask("/health");
          if (now.last_seq !== state.seq.last) state.seq = { last: now.last_seq, at: Date.now() };
          now.stalled = now.status === "ok" && Date.now() - state.seq.at > Math.max(5000, 3 * now.interval_ms);
          now.broken = Date.now() - state.brokenAt < 10000;
          state.health = now;
          state.healthAt = Date.now();
        }
        if (due) {
          await onCampus();
          const data = await page.load(ask, v());
          if (route === state.route) {
            state.shown = { route: route, page: page, data: data, problem: "" };
            state.due = Date.now() + 1000 * (page.every || 1) - 100;
          }
        }
        state.down = null;
        state.good = Date.now();
      } catch (e) {
        if (e.refused) state.shown = { route: route, page: page, data: null, problem: e.message };
        else if (e instanceof TypeError || e instanceof SyntaxError) state.down = { since: state.good, tries: state.down ? state.down.tries + 1 : 1 };
        else {
          state.busy = false;
          throw e; // a mistake in this page: the console should show it
        }
      }
    }
    state.busy = false;
    if (route !== state.route) return tick();
    draw();
  }

  // --- What the pages know ---

  function v() {
    const r = state.route, past = r.at ? { from: r.at[0], to: r.at[1] } : null, iso = function (t) { return new Date(t).toISOString(); };
    const health = state.health, oc = state.oc && Object.assign({ comm: state.ocComm }, state.oc);
    return {
      route: r, hash: location.hash, past: past, iso: iso, health: health, oc: oc, ocURL: saved("ecobpf.oncampus", "http://127.0.0.1:8080").replace(/\/+$/, ""),
      mock: !!health && health.source === "mock", dark: document.documentElement.dataset.theme === "dark", phone: document.documentElement.clientWidth < PHONE,
      long: health ? Math.min(300000, health.keep * health.interval_ms) : 300000, // how far the memory of the agent goes back
      window: past ? "from=" + iso(past.from) + "&to=" + iso(past.to) : "window=10s",
      filter: (r.pid ? "&pid=" + r.pid : "") + (r.comm ? "&comm=" + encodeURIComponent(r.comm) : "") + (r.service ? "&service=" + encodeURIComponent(r.service) : ""),
      memory: state.memory[r.page] = state.memory[r.page] || {},
      link: link, to: to, redraw: draw, save: save, saved: saved,
      refresh: function () {
        state.due = 0;
        tick();
      },
      go: function (hash) { location.hash = hash; },
      swaps: function () { return L.swaps(oc); },
      raceOf: function (fn) { return L.raceOf(oc, fn); },
      slide: slide,
      setOnCampus: function (url) {
        save("ecobpf.oncampus", url);
        state.ocRetryAt = 0;
        state.due = 0;
        tick();
      },
    };
  }

  // link is the address of a page. What is filtered now, and the time that is shown, stay as
  // they are unless params says something else.
  function link(page, params) {
    const r = state.route, filter = ABOUT.includes(r.page) ? {} : { comm: r.comm, service: r.service, pid: r.pid };
    return L.makeHash(page, Object.assign(filter, { at: r.at }, params));
  }

  // to is the page that says more about a piece of the energy flow.
  function to(x, program) {
    const here = program ? { comm: program.comm, service: program.service, pid: null } : {};
    const all = function (more) { return Object.assign({}, here, more); };
    switch (x.kind) {
      case "program": return link("now", { comm: x.comm, service: x.service, pid: null });
      case "request": return link("now", all({ step: x.name }));
      case "outside": return link("outside", here);
      case "other": return program ? link("outside", here) : null;
      case "function": return x.name.startsWith("[") ? link("stacks", here) : link("function", all({ fn: x.name }));
      case "rest": return x.of.kind === "program" ? link("functions", here) : link("function", all({ fn: x.of.name }));
      default: return link("functions", here);
    }
  }

  // --- Drawing ---

  const NAV = [["now", "Now"], ["history", "History"], ["compare", "Compare"], ["programs", "Programs"], ["stacks", "Stacks"]];

  function draw() {
    const view = v(), s = state.shown, main = $("page");
    const lost = state.down && state.down.tries >= 3;
    let p;
    if (lost) p = pages.down.draw(s && s.data, Object.assign(view, { since: state.down.since }));
    else if (!s) return drawTop(view, false);
    else if (s.problem) p = pages.down.refused(s.problem, view);
    else p = s.page.draw(s.data, view);
    const full = !!p.bare;
    document.body.classList.toggle("full", full);
    drawTop(view, full);
    patch(main, h("main", null,
      full ? null : h("div", { class: "words" }, h("h1", null, p.title), p.kinds ? h("nav", { class: "kinds" }, p.kinds.map(function (k) { return h("a", { href: k.href, "aria-current": k.on && "page" }, k.name); })) : null, h("p", { class: "sub" }, p.sub), p.find ? search(p.find) : null),
      h("div", { class: "body", id: "body" })).kids.map(function (k) { return k.attrs.id === "body" ? Object.assign(k, { kids: [], keep: true }) : k; }));
    const box = $("body"), top = full ? 0 : box.getBoundingClientRect().top + window.scrollY;
    patch(box, h("div", null, p.body ? p.body(document.documentElement.clientWidth, Math.max(full ? 300 : 440, window.innerHeight - top)) : null).kids);
    if (state.find && document.querySelector("input[type=search]")) {
      document.querySelector("input[type=search]").focus();
      state.find = false;
    }
    document.title = (NAV.find(function (n) { return n[0] === (s ? s.page.nav || s.route.page : "now"); }) || ["", W.request(state.route.page)])[1] + " · " + (view.health ? view.health.node + " · " : "") + "EcoBPF";
  }

  // search is the field that Functions and Stacks have.
  function search(f) {
    return h("label", { class: "find" }, h("input", { type: "search", placeholder: f.hint, "aria-label": f.hint, value: f.value, autocomplete: "off", spellcheck: "false", oninput: function (e) { f.set(e.target.value); } }), h("span", { "aria-live": "polite" }, f.said));
  }

  function drawTop(view, hidden) {
    const r = view.route, here = state.shown && state.shown.page.nav || r.page, hl = view.health, dark = document.documentElement.dataset.theme === "dark";
    const nav = NAV.map(function (n) { return h("a", { href: link(n[0]), "aria-current": n[0] === here && "page" }, n[1]); });
    const trouble = L.trouble(hl, state.down);
    const more = [
      h("a", { class: "est" + (trouble ? " bad" : ""), href: link("sure"), key: "est" }, trouble || (view.mock ? "Mock watts, and an estimated split" : "The split is an estimate")),
      h("a", { href: link("functions", { find: 1 }), key: "find" }, "Find a function", h("kbd", null, "/")),
      h("a", { href: link("present"), key: "present" }, "Present"),
      h("button", { onclick: theme, key: "theme" }, dark ? "Light" : "Dark"),
    ];
    const held = [
      (r.comm || r.pid) && !ABOUT.includes(r.page) ? h("span", { class: "held", key: "who" }, (r.page === "now" ? "following " : "only ") + (r.comm ? W.program({ comm: r.comm }, view.oc) : "process " + r.pid),
        h("a", { href: link(r.page, { comm: null, service: null, pid: null }) }, r.page === "now" ? "follow the biggest" : "show all")) : null,
      view.past ? h("span", { class: "held", key: "at" }, W.clock(view.past.from) + " to " + W.clock(view.past.to), h("a", { href: link(r.page, { at: null }) }, "back to now")) : null,
    ];
    // What is held stands in the header, or in a line of its own if there is too little room.
    const width = document.documentElement.clientWidth, tight = held.filter(Boolean).length > 1 || width < 1400, tidy = held.some(Boolean) && !tight || width < 1280 && width >= MENU;
    $("top").hidden = hidden;
    patch($("top"), h("div", null,
      h("a", { class: "brand", href: L.makeHash("now", {}) }, "EcoBPF"), tidy ? null : h("span", { class: "node" }, hl ? hl.node : ""), held.some(Boolean) && tight ? h("i", { class: "break", key: "break" }) : null, held,
      width < MENU ? [h("span", { class: "sp" }), h("button", { "aria-expanded": state.menu ? "true" : "false", onclick: function () { state.menu = !state.menu; draw(); }, key: "menu" }, state.menu ? "Close" : "Menu"),
        state.menu ? h("nav", { class: "menu", key: "nav" }, nav, more) : null] :
        [h("nav", { key: "nav" }, nav), h("span", { class: "sp" }), more]).kids);
  }

  function theme() {
    const next = document.documentElement.dataset.theme === "dark" ? "light" : "dark";
    document.documentElement.dataset.theme = next;
    save("ecobpf.theme", next);
    draw();
  }

  function slide(by) {
    const m = state.memory.present = state.memory.present || {};
    m.slide = Math.max(0, Math.min((m.slides || 1) - 1, (m.slide || 0) + by));
    draw();
  }

  // --- What the user does ---

  function open() {
    const from = state.route.page;
    state.route = L.parseHash(location.hash);
    state.menu = false;
    state.due = 0;
    state.find = !!state.route.find; // the address asks for the search field
    if (state.route.page !== from) {
      window.scrollTo(0, 0);
      $("page").focus({ preventScroll: true });
    }
    tick();
  }

  document.addEventListener("keydown", function (e) {
    const typing = /^(INPUT|SELECT|TEXTAREA)$/.test(e.target.tagName) && e.target.type !== "range";
    if (e.metaKey || e.ctrlKey || e.altKey) return;
    if (e.key === "Escape") {
      if (typing) e.target.blur();
      else if (state.route.page === "present" || state.route.page === "whatif" || state.route.page === "function") location.hash = link("now");
      return;
    }
    if (typing) return;
    if (state.route.page === "present" && /^(ArrowRight|PageDown| |Enter)$/.test(e.key) && e.target.tagName !== "A" && e.target.tagName !== "BUTTON") slide(1);
    else if (state.route.page === "present" && /^(ArrowLeft|PageUp|Backspace)$/.test(e.key)) slide(-1);
    else if (/^[1-6]$/.test(e.key)) location.hash = link(["now", "history", "compare", "programs", "stacks", "functions"][e.key - 1]);
    else if (e.key === "p") location.hash = link("present");
    else if (e.key === "/") {
      const box = document.querySelector("input[type=search]");
      if (box && state.shown.route.page === state.route.page) box.focus(); // not the field of the page before
      else location.hash = link("functions", { find: 1 });
    } else return;
    e.preventDefault();
  });

  window.addEventListener("hashchange", open);
  window.addEventListener("resize", draw);
  document.addEventListener("visibilitychange", tick);
  setInterval(tick, 1000);
  tick();
})();
