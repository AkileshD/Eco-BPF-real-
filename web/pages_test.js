// Draws every page of the dashboard without a browser, from the answers of a running agent:
//   node pages_test.js http://127.0.0.1:7070
// go test ./cmd/ecobpf runs it with the made-up college server (-mock-workload campus). It
// finds what a test of single functions does not: a page that stops with an error, a text with
// "undefined" or "NaN" in it, a link that leads nowhere, a name beside the picture.
// On any other machine, with On Campus running: node pages_test.js http://127.0.0.1:7070 any
// checks the same without the words that only that server has, and prints what the pages say.
"use strict";
const assert = require("node:assert/strict"), fs = require("node:fs"), path = require("node:path"), vm = require("node:vm");

const agent = process.argv[2], any = process.argv[3] === "any", dir = path.join(__dirname, "static");
globalThis.window = globalThis;
for (const [, file] of fs.readFileSync(path.join(dir, "index.html"), "utf8").matchAll(/<script src="([^"]+)"/g)) {
  if (file !== "app.js" && file !== "theme.js") vm.runInThisContext(fs.readFileSync(path.join(dir, file), "utf8"), { filename: file });
}
const L = EcoLogic, F = EcoFlow, C = EcoCompare;

async function ask(question) {
  const res = await fetch(agent + "/api/v1" + question), body = await res.json();
  if (!res.ok) throw new Error(question + ": " + body.error);
  return body;
}

// campus is what On Campus says about itself, for a server that runs its slow search.
function campus(pid) {
  const pkg = "github.com/AkileshD/Eco-BPF-real-/demo/app/search.", now = Date.now(), iso = (t) => new Date(t).toISOString();
  const naive = { name: "naive", label: "Naive", kind: "redundant", about: "Reads every notice again.", func: pkg + "rankNaive", helpers: [pkg + "Tokenize"] };
  const good = { name: "optimized", label: "Optimized", kind: "efficient", about: "Looks words up in an index.", func: pkg + "rankOptimized", helpers: [] };
  const phase = (v, mj, ms) => ({ variant: v, requests: 800, req_per_s: 40, ms_per_request: ms, have_energy: true, energy_j: 0.8 * mj, j_per_request: mj / 1000, note: "" });
  return { app: "On Campus", pid: pid, comm: "oncampus", time: iso(now), slots: [{ name: "search", label: "Search ranking", endpoint: "GET /search", active: naive, variants: [naive, good] }],
    swaps: [{ time: iso(now - 3000), slot: "search", from: "Optimized", to: "Naive", func: naive.func, by: "staff-room" }],
    compare: { running: false, last: { slot: "search", slot_label: "Search ranking", started: iso(now - 90000), finished: iso(now - 50000), phases: [phase(naive, 35, 14), phase(good, 2.8, 1.2)], winner: "Optimized", saving_pct: 92, note: "" } } };
}

// results are files as ecobpf-lab and scripts/blame.py write them.
const lap = (mj) => ({ requests: 800, errors: 0, seconds: 20, energy_j: 0.8 * mj, j_per_request: mj / 1000, ms_mean: mj / 3 });
const race = { changed: ["demo/app/search/naive.go"], same_answers: true, differs: "", original: lap(35), patched: lap(3), runs: { original: [lap(34), lap(35), lap(36)], patched: [lap(3), lap(2.9), lap(3.2)] }, source: "mock" };
const blame = { agent: { source: "mock" }, commits: [], answer: [
  { commit: "aaa1111", subject: "Start", what: "start", before: null, after: null, functions: [] },
  { commit: "bbb2222", subject: "Read me", what: "same program", before: null, after: null, functions: [] },
  { commit: "ccc3333", subject: "Slower", what: "MORE", before: [0.02, 0.021, 0.022], after: [0.03, 0.031, 0.029], functions: [{ function: "a/b.f", caller: "a/b.g", kind: "", j: 0.01 }] }] };

// odd is what the answers of a rare machine look like: how changes them, by the name of each
// value. Nothing runs there, its counter stands still, or its programs have names that nobody
// expects.
const longest = { comm: 15, host: 63, path: 127, method: 7 }; // in bytes, the rest has no limit
const strange = ["", "<img src=x onerror=alert(1)>", "\u202Eevil", "constructor", "__proto__", "日本語のプログラム", "x".repeat(300), "a b;c=d%25&e#f", "/", "[unknown] libc.so.6+0x1", "std::map<int, std::less<int>>::operator[](int&&)"];
let next = 0;
const odd = {
  "nothing runs": (x) => Array.isArray(x) && x[0] && typeof x[0] === "object" ? [] : x,
  "no watts": (x, name) => /_j2?$|_w$|_curve$|^curve$|watts|variance/.test(name) && typeof x !== "object" ? 0 : x,
  "strange names": (x, name) => typeof x === "string" && /^(comm|name|function|label|caller|handler|service|file|host|path|method|node|cgroup)$/.test(name) ? strange[next++ % strange.length].slice(0, longest[name] || Infinity) : x,
};
function change(x, how, name) {
  if (Array.isArray(x)) return how(x.map((y) => change(y, how, name)), name);
  return x && typeof x === "object" ? Object.fromEntries(Object.entries(x).map(([key, y]) => [key, change(y, how, key)])) : how(x, name);
}

// know is what app.js tells a page (its v).
function know(hash, health, oc, width, files) {
  const r = L.parseHash(hash), past = r.at ? { from: r.at[0], to: r.at[1] } : null, iso = (t) => new Date(t).toISOString(), nothing = () => {};
  const link = (page, params) => L.makeHash(page, Object.assign({ comm: r.comm, service: r.service, pid: r.pid, at: r.at }, params));
  return { route: r, hash: hash, past: past, iso: iso, health: health, oc: oc, ocURL: "http://127.0.0.1:8080", mock: health.source === "mock", phone: width < 720, long: Math.min(300000, health.keep * health.interval_ms),
    window: past ? "from=" + iso(past.from) + "&to=" + iso(past.to) : "window=10s",
    filter: (r.pid ? "&pid=" + r.pid : "") + (r.comm ? "&comm=" + encodeURIComponent(r.comm) : "") + (r.service ? "&service=" + encodeURIComponent(r.service) : ""),
    memory: {}, link: link, to: (x, p) => F.to(link, x, p), redraw: nothing, save: nothing, saved: (key) => (files && files[key]) || "", refresh: nothing, go: nothing,
    swaps: () => L.swaps(oc), raceOf: (fn) => L.raceOf(oc, fn), slide: nothing, setOnCampus: nothing };
}

// title is the headline as a text. Some have places in them where the line may break.
const title = (p) => [p.title].flat(Infinity).filter((x) => typeof x !== "object").join("");

// hosting is an answer of /requests that the college server does not have: a machine with 14
// sites and 114 pages, long names, a page that is hardly ever asked for but very expensive, one
// that began before this time, and more pages than the answer lists.
function hosting() {
  const pages = [];
  for (let s = 0; s < 14; s++) for (let i = 0; i < 8; i++) pages.push({ method: i === 5 ? "POST" : "GET", host: "site" + s + (s % 3 ? ".example" : ".department-of-physics.university.example"), path: i ? "/pages/" + "long-".repeat(i) + i : "/", requests: Math.ceil(9000 / (1 + s * s) / (1 + i)), energy_j: 60 / (1 + s) / (1 + i), samples: 40, margin_j: 0.5 });
  pages.push({ method: "GET", host: "site2.example", path: "/export", requests: 1, energy_j: 30, samples: 300, margin_j: 2 }, { method: "GET", host: "site1.example", path: "/slow", requests: 0, energy_j: 5, samples: 50, margin_j: 1 });
  const sum = (key) => pages.reduce((a, p) => a + p[key], 0), now = Date.now();
  return { window: { from: new Date(now - 60000).toISOString(), to: new Date(now).toISOString(), package_j: 936, idle_j: 216, intervals: 60 },
    servers: [{ pid: 9, comm: "caddy", service: "caddy.service", energy_j: sum("energy_j") + 25, samples: 9999, margin_j: 3, requests: sum("requests") + 700, count: pages.length + 57, pages: pages, more_j: 5, rest_j: 20 }] };
}

// names checks the names in a picture: they end where the page does, none covers another one, and dark ones that belong on
// yellow stand on yellow, or nobody can read them in the dark theme. (On Compare the yellow is
// a curve, and only names that fit into it are there.)
function names(where, pic, room) {
  const yellow = [], all = [];
  for (const path of pic.kids[0].kids) if (path.attrs.class === "f-mark") for (const [, x, y, w, h] of path.attrs.d.matchAll(/M([\d.-]+) ([\d.-]+)h([\d.]+)v([\d.]+)h/g)) yellow.push({ x: +x, y: +y, w: +w, h: +h });
  for (const t of pic.kids.slice(1)) {
    const at = /^left:([\d.-]+)px;top:([\d.-]+)px;width:([\d.]+)px;height:([\d.]+)px.*padding-right:([\d.]+)px/.exec(t.attrs.style || "");
    if (at && /^band/.test(t.attrs.class)) all.push({ name: t.kids[0].kids[0].kids.join(""), class: t.attrs.class, x: +at[1], y: +at[2], w: +at[3], h: +at[4], end: +at[1] + +at[3] - at[5] });
  }
  if (room >= 720 && room < Infinity) for (const t of all) assert.ok(t.end <= room - 31, where + ": " + t.name + " ends " + (t.end - room + 32).toFixed(1) + " px beside the page's edge");
  all.forEach((a, i) => {
    for (const b of all.slice(i + 1)) assert.ok(a.x + a.w < b.x + 2 || b.x + b.w < a.x + 2 || a.y + a.h < b.y + 3 || b.y + b.h < a.y + 3, where + ": " + a.name + " and " + b.name + " cover each other");
    if (/onmark/.test(a.class) && !where.startsWith("#compare")) assert.ok(yellow.some((r) => r.x < a.x + 1 && r.y < a.y + 1 && r.x + r.w > a.x + a.w - 1 && r.y + r.h > a.y + Math.min(a.h, 34) - 2), where + ": " + a.name + " is not on yellow");
  });
  // The small texts, too: on the same line, none runs into the next one.
  const small = pic.kids.slice(1).filter((t) => /^t /.test(t.attrs.class || "")).map((t) => {
    const [, side, x, y] = /^(left|right):([\d.-]+)px;top:([\d.-]+)px/.exec(t.attrs.style), most = /max-width:(\d+)px/.exec(t.attrs.style), text = t.kids.flat(Infinity).join("");
    const w = Math.min(most ? +most[1] : Infinity, 6.2 * text.length); // about, in letters of 13 px
    return { text: text, x: side === "left" ? +x : pic.kids[0].attrs.width - x - w, y: +y, w: w };
  }).filter((t) => t.text);
  small.forEach((a, i) => {
    for (const b of small.slice(i + 1)) assert.ok(Math.abs(a.y - b.y) > 11 || a.x + a.w < b.x + 2 || b.x + b.w < a.x + 2, where + ": " + a.text + " runs into " + b.text);
  });
}

// look checks a drawn page: its texts, its links and where they are.
function look(where, p, width, height) {
  const texts = [title(p)];
  const walk = (x, room) => {
    if (typeof x !== "object") return texts.push(String(x));
    for (const [name, value] of Object.entries(x.attrs)) if (typeof value !== "function" && value !== undefined && value !== null) texts.push(name + "=" + value);
    const href = x.attrs.href, at = /^left:([\d.-]+)px.*;width:([\d.]+)px/.exec(x.attrs.style || "");
    if (href && href.startsWith("#")) assert.equal(L.makeHash(L.parseHash(href).page, L.parseHash(href)), href, where + ": this link would lead to another page");
    if (at) assert.ok(+at[1] >= -1 && +at[1] + +at[2] <= room + 1, where + ": beside the picture: " + JSON.stringify(x.attrs));
    if (x.attrs.class === "pic") names(where, x, room);
    const inside = x.attrs.class === "wide" ? Infinity : room; // "wide" can be moved sideways
    x.kids.forEach((k) => walk(k, inside));
  };
  const body = p.body ? [p.body(width, height)].flat(Infinity).filter(Boolean) : [];
  [p.sub, p.kinds && p.kinds.map((k) => k.name + " " + k.href)].flat(Infinity).concat(body).filter(Boolean).forEach((x) => walk(x, width));
  for (const t of texts) assert.doesNotMatch(t, /undefined|NaN|Infinity|\[object|measured/, where + ": " + t);
  assert.ok(p.bare || p.title && p.sub, where + " has no words");
  return texts.join("\n");
}

// slideShow checks what somebody in the last row has to be able to read: no long title runs into
// the buttons at the top right, and what the slide is about has its name, however little it uses.
async function slideShow(health, oc) {
  const W = EcoWords, really = W.parts, known = {}, once = (q) => known[q] = known[q] || ask(q);
  for (const share of ["a third", "three quarters", "59%"]) for (const [width, height] of [[853, 480], [1024, 640], [1280, 720], [1440, 900], [1920, 1080]]) for (const less of [1, 100]) {
    W.parts = () => share;
    const v = know("#present", health, oc, width), page = EcoPages.present, d = await page.load(async (q) => change(await once(q), (x, name) => name === "energy_j" ? x / less : x), v);
    const names = ["Programs", W.program(d.s.program, oc), W.step(d.main, oc), W.step(d.main, oc)];
    for (let i = 0; i < 5; i++) {
      v.memory.slide = i;
      const kids = page.draw(d, v).body(width, height).kids.flat(Infinity), of = (c) => kids.find((x) => x.attrs && (x.tag === c || x.attrs.class === c));
      const style = (x, name) => +new RegExp("(?:^|;)" + name + ":([\\d.-]+)px").exec(x.attrs.style)[1], head = of("h1"), where = "slide " + (i + 1) + ", " + share + ", " + width + " px";
      const right = style(head, "left") + 0.47 * style(head, "font-size") * head.kids[0].length, buttons = width - style(of("slides"), "right") - 11 * style(of("slides"), "font-size") - 64;
      assert.ok(right < buttons || style(head, "top") + 0.14 * style(head, "font-size") > 24 + 1.6 * style(of("slides"), "font-size"), where + ": the title runs into the buttons");
      if (i < 4) assert.ok(kids.some((x) => x.tag === "p" && x.kids[0].kids && x.kids[0].kids[0] === names[i]), where + ", " + less + " times less: no " + names[i]);
    }
  }
  W.parts = really;
}

// allDay draws History for a day that is saved from its first minute on, with the unusual things
// at every time of it: none of the flags runs into another text.
async function allDay(health, oc) {
  const v = know("#history", health, oc, 1440), d = await EcoPages.history.load(ask, v), to = Date.parse(d.programs.to), from = Date.parse(d.programs.from), events = d.events, c = d.programs.curve;
  c.times = c.times.map((t, i) => v.iso(from + i * (to - from) / c.times.length));
  for (let half = 0; half < 48; half++) for (const width of [390, 768, 1024, 1440]) {
    d.events = events.map((e) => { const at = from + (e.from - from + half * 1800000) % (to - from); return Object.assign({}, e, { from: at, to: at + e.to - e.from }); });
    look("#history at " + width + " px, " + half / 2 + " h later", EcoPages.history.draw(d, know("#history", health, oc, width)), width, 760);
  }
}

// words are the texts of a drawn page, without how they look.
function words(p, width, height) {
  const out = [];
  (function walk(x) {
    if (Array.isArray(x)) x.forEach(walk);
    else if (x && typeof x === "object") x.kids.forEach(walk);
    else if (x || x === 0) out.push(String(x));
  })([p.sub, p.body ? p.body(width, height) : null]);
  return "\n" + title(p) + "\n  " + out.join(" | ").slice(0, 1500);
}

(async () => {
  const health = await ask("/health"), flow = await ask("/flow?window=10s"), server = flow.programs.find((p) => p.comm === "oncampus");
  const oc = campus(server.pids[0]), s = F.subject(F.read(flow).programs, { comm: "oncampus" }), fn = L.makeHash("", { fn: s.fn.name }).slice(1), now = Math.floor(Date.now() / 1000);
  const files = { "ecobpf.lab": JSON.stringify(C.readFile(JSON.stringify(race)).data), "ecobpf.blame": JSON.stringify(C.readFile(JSON.stringify(blame)).data) };
  const who = L.makeHash("", { comm: server.comm, service: server.service }).slice(1);
  const yesterday = "at=" + (now - 90000) + "-" + (now - 90000 + Math.min(60, health.keep * health.interval_ms / 1000)); // no longer than the agent adds up
  const pages = {
    "#now": /watts/, "#now;comm=postgres": /postgres/, "#now;comm=nothing": /uses nothing right now/, ["#now;" + yesterday]: /./, ["#whatif" + fn + who]: /less energy/, "#whatif;fn=gone": /gone/,
    ["#outside" + who]: /On Campus/, "#present": /right now/, ["#function" + fn + who]: /./, "#function;fn=gone": /gone/, "#functions": /burn/, "#functions;pid=903": /postgres/, "#stacks": /./, ["#stacks" + who]: /oncampus/,
    "#history": /new program/, "#programs": /new here/, "#compare": /./, ["#compare;a=" + (now - 4) + "-" + (now - 3) + ";b=" + (now - 2) + "-" + (now - 1)]: /./, "#compare;kind=versions": /92% less energy/, "#compare;kind=commits": /blame/, "#sure": /estimate/,
    "#sites": /campus\.example.* uses about .*One request costs about/s, "#sites;kind=list": /For no page in particular/, "#sites;site=docs.campus.example": /docs\.campus\.example\/timetable\/\{id\} uses/, "#sites;of=campus.example;path=POST%20/login": /POST campus\.example\/login uses/,
    "#sites;comm=caddy": /W in caddy$/m, "#sites;of=campus.example;path=GET%20/gone": /\/gone was not asked for/, "#sites;comm=postgres": /nobody asked for a page of this one/, ["#sites;at=" + (now - 2) + "-" + (now + 2)]: / used about/, ["#sites;" + yesterday]: /Nothing is known about requests/,
  };
  let n = 0;
  for (const [hash, own] of Object.entries(pages)) {
    const says = any ? /./ : own;
    for (const width of [390, 1024, 1440]) {
      const v = know(hash, health, oc, width), page = EcoPages[v.route.page], d = await page.load(ask, v), height = width < 720 ? 700 : 760, where = hash + " at " + width + " px";
      assert.match(look(where, page.draw(d, v), width, height), says, where);
      if (any && width === 1440) console.log(hash + words(page.draw(d, v), width, height) + "\n");
      if (page.slides) for (let i = 1; i < v.memory.slides; i++) look(where + ", slide " + (v.memory.slide = i), page.draw(d, v), width, height);
      if (v.memory.open !== undefined || v.route.page === "programs") { // an open program
        v.memory.open = "oncampus\n" + (d.day.programs.find((p) => p.comm === "oncampus") || { file: "" }).file;
        assert.match(look(where + ", open", page.draw(await page.load(ask, v), v), width, height), /Process/, where);
      }
      for (const [kind, words] of [["versions", /The patch needs 91% less/], ["commits", /43% more expensive/]]) if (v.route.kind === kind) assert.match(look(where + ", with a file", page.draw(d, know(hash, health, oc, width, files)), width, height), words);
      n++;
    }
    // Without On Campus, and without a history, the same pages say so.
    const alone = know(hash, Object.assign({}, health, { history: null }), null, 1440), page = EcoPages[alone.route.page];
    look(hash + " alone", page.draw(await page.load(ask, alone), alone), 1440, 760);
    look(hash + ", agent gone", EcoPages.down.draw(await page.load(ask, alone), Object.assign(alone, { since: Date.now() - 60000 })), 1440, 760);
    n += 2;
  }
  for (const [name, how] of Object.entries(odd)) for (const hash of Object.keys(pages)) for (const width of [390, 1440]) {
    const v = know(hash, change(health, how), change(oc, how), width), page = EcoPages[v.route.page], where = hash + " at " + width + " px, " + name;
    look(where, page.draw(await page.load(async (q) => change(await ask(q), how), v), v), width, width < 720 ? 700 : 760);
    n++;
  }
  // What if, with every position of the slider; and the way to something small.
  for (const hash of ["#whatif" + who, "#whatif;comm=postgres", "#whatif;comm=caddy", "#outside" + who, "#outside;comm=caddy"].concat(server.steps.filter((x) => x.kind === "request").map((x) => L.makeHash("now", { comm: server.comm, service: server.service, step: x.name })))) {
    for (const width of [390, 960, 1090, 1440, 1920]) for (const cut of hash.startsWith("#whatif") ? [0, 0.03, 0.2, 0.5, 0.8, 0.9, 0.97, 1] : [0]) {
      const v = know(hash, health, oc, width), page = EcoPages[v.route.page];
      v.memory.cut = cut;
      look(hash + " at " + width + " px, " + 100 * cut + "%", page.draw(await page.load(ask, v), v), width, width < 720 ? 700 : 640);
    }
    n++;
  }
  // Races of On Campus: both versions took turns, one was too cheap for the samples (a run below
  // 0 has only a limit), the runs overlap, nobody can tell, and one that is running.
  const turns = (winner, a, b, more) => {
    const c = Object.assign({}, oc.compare.last, { winner: winner, note: winner ? "" : "No winner: because." }), sides = [a, b];
    c.phases = c.phases.map((p, i) => Object.assign({}, p, { j_per_request: sides[i].reduce((sum, mj) => sum + Math.abs(mj), 0) / 1000 / sides[i].length, at_most: sides[i].every((mj) => mj < 0), runs: sides[i].map((mj) => ({ j_per_request: Math.abs(mj) / 1000, at_most: mj < 0 })) }));
    return Object.assign({ running: false, last: c }, more);
  };
  const long = turns("Standard", [74.6, 70.7, 77.1, 80.7], [98, 103, 104, 108]);
  long.last.phases.forEach((p, i) => p.variant = Object.assign({}, p.variant, { label: ["Standard", "Energy-redundant (count the class again, and all of the others)"][i] }));
  for (const [name, compare, says] of [["long names", L.campus(JSON.stringify(long)), /Standard needs 27% less energy.*Count the class again, and all of the others, 4 runs/s], ["turns", turns("Optimized", [39.4, 41.9, 40.5, 42.7], [2.9, 2.9, 3.1, 3]), /93% less energy.*every bar is one run.*39\.4.*3\.1.*No\. The worst run of Optimized/s],
    ["unseen", turns("Optimized", [39.4, 41.9, 40.5, 42.7], [-0.41, -0.42, -0.39, -0.4]), /at least 99% less.*<\u200a0\.(41|5).*Each bar is the most/s], ["overlap", turns("", [40, 42, 39, 41], [40, 38, 41, 39]), /No clear winner between Naive and Optimized.*Maybe/s],
    ["too few", turns("", [40, 42], [-30, -31]), /Which version needs less energy.*No winner: because/s], ["running", { running: true, phase: 3, phases: 8, variant: "Optimized", last: null }, /A race is running.*Optimized, run 3 of 8/s]]) {
    for (const width of [375, 390, 768, 1024, 1440, 1920]) {
      const v = know("#compare;kind=versions", health, Object.assign({}, oc, { compare: compare }), width), page = EcoPages.compare;
      assert.match(look("a race, " + name + ", at " + width + " px", page.draw(await page.load(ask, v), v), width, width < 720 ? 700 : 760), says, name);
    }
    n++;
  }
  // Sites on other machines, and an agent that does not look at requests.
  const big = hosting(), few = { window: big.window, servers: [Object.assign({}, big.servers[0], { pages: big.servers[0].pages.slice(0, 1) })] }, none = { window: big.window, servers: [] };
  for (const [name, answer, side, list] of [["a hosting machine", big, /57 more pages/, /57 more pages.*For no page in particular/s], ["one page", few, /start page/, /site0/], ["nobody", none, /Nobody asked/, /Nobody asked/], ["no requests", null, /serve -requests/, /serve -requests/]]) {
    for (const width of [390, 740, 1024, 1440, 1920]) for (const [hash, says] of [["#sites", side], ["#sites;kind=list", list]]) {
      const v = know(hash, Object.assign({}, health, { requests: !!answer }), null, width), d = await EcoPages.sites.load(async () => answer, v);
      const says2 = look(name + ", " + hash + " at " + width + " px", EcoPages.sites.draw(d, v), width, 700);
      if (width >= 760) assert.match(says2, says, name + ", " + hash + " at " + width + " px");
      n++;
    }
  }
  await slideShow(health, oc);
  await allDay(health, oc);
  look("refused", EcoPages.down.refused("no", know("#now;at=1-2", health, oc, 1440)), 1440, 760);
  console.log("pages_test.js: " + n + " pages ok");
})().catch((e) => {
  console.error(e.stack);
  process.exit(1);
});
