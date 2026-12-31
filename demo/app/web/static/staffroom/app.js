// app.js: the Staff Room, a small Preact page over /staff-room/api/. It asks for the state
// once a second; every button sends one change and asks again at once. It has three pages:
// Versions, Traffic and Settings. Numbers and sentences are made in logic.js (window.SR).
import { html, render, useState, useEffect, useRef, useCallback } from "/static/vendor/htm-preact-3.1.1.module.js";

const SR = window.SR;
const PAGES = [["versions", "Versions"], ["traffic", "Traffic"], ["settings", "Settings"]];

// api asks (no body) or sends JSON. Without a login it goes to the login page.
async function api(path, body) {
  const opts = body === undefined ? {} : { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) };
  const r = await fetch("/staff-room/api/" + path, opts);
  if (r.status === 401) {
    location.href = "/login?next=/staff-room";
    throw new Error("Logged out.");
  }
  const j = await r.json().catch(function () { return { error: "On Campus gave an odd answer (" + r.status + ")." }; });
  if (!r.ok) throw new Error(j.error || r.statusText);
  return j;
}

const pageOf = function () { const p = location.hash.slice(1); return PAGES.some(function (x) { return x[0] === p; }) ? p : "versions"; };

// Pick is a list to choose from, in the middle of a sentence.
function Pick({ label, value, options, set, disabled }) {
  return html`<select aria-label=${label} value=${value} disabled=${disabled} onChange=${function (e) { set(e.target.value); }}>
    ${options.map(function (o) { return html`<option value=${o[0]} disabled=${!!o[2]}>${o[1]}</option>`; })}</select>`;
}

// Choice is a row of words, one of them chosen.
function Choice({ label, value, options, set, disabled }) {
  return html`<div class="choice" role="radiogroup" aria-label=${label}>${options.map(function (o) {
    const on = o[0] === value;
    return html`<button role="radio" aria-checked=${on} disabled=${disabled} title=${o[2]} onClick=${function () { if (!on) set(o[0]); }}>${o[1]}</button>`;
  })}</div>`;
}

// --- Header ---

function Header({ st, page, theme, setTheme }) {
  const e = st.energy, says = SR.eco(e);
  return html`<header>
    <a class="brand" href="/" title="Back to On Campus">On Campus</a><span>Staff Room</span>
    <nav>${PAGES.map(function (p) { return html`<a href=${"#" + p[0]} aria-current=${p[0] === page ? "page" : null}>${p[1]}</a>`; })}</nav>
    <span class="sp"></span>
    ${e.url ? html`<a href=${e.url.replace(/\/+$/, "") + "/"} target="_blank" rel="noopener" title="Open EcoBPF's dashboard">${says}</a>` : html`<span class="dim">${says}</span>`}
    <button onClick=${function () { setTheme(theme === "dark" ? "light" : "dark"); }}>${theme === "dark" ? "Light" : "Dark"}</button>
  </header>`;
}

// says is the headline of a page. What the whole server is busy with comes first.
function says(st, page, err) {
  if (err) return { title: "On Campus does not answer", sub: err };
  if (st.busy === "reseed") return { title: "Loading " + SR.int(st.reseed.target) + " students, " + st.reseed.pct + "% done", sub: "Traffic waits, and every page of On Campus says “try again” meanwhile." };
  if (st.busy === "race") return SR.racing(st.compare);
  if (st.reseed.error) return { title: "The data could not be loaded", sub: st.reseed.error };
  if (page === "traffic") return SR.traffic(st);
  if (page === "settings") return { title: SR.int(st.students) + " students, password strength " + st.knobs.cost, sub: "These settings change how much work one request is." };
  return SR.headline(st);
}

// --- Versions ---

const LANE = 90; // how high a row is

function Lane({ lanes, name, hot, K }) {
  const values = lanes.slots[name];
  if (!values || values.length < 2) return null;
  const p = SR.lane(lanes.times, values, lanes.at, 300, LANE, K), line = "M" + p.map(function (q) { return q.join(" "); }).join("L");
  return html`<svg viewBox=${"0 0 300 " + LANE} preserveAspectRatio="none" aria-hidden="true">
    <path class=${hot ? "mark" : "grey"} d=${line + "V" + LANE + "H" + p[0][0] + "z"} />${hot ? html`<path class="edge" d=${line} />` : null}</svg>`;
}

function Feature({ slot, st, live, lanes, K, hot, pending, switchTo, showSource }) {
  const p = pending[slot.name]; // {variant, error} while a switch is on its way, or just failed
  const shown = p && !p.error ? p.variant : slot.active.name, v = slot.variants.find(function (x) { return x.name === shown; }) || slot.active;
  const r = live.endpoints[slot.endpoint] || {}, le = SR.seen(st.live_energy);
  return html`<tr class=${hot ? "hot" : ""}>
    <th scope="row">${slot.label}</th>
    <td class="versions">
      <${Choice} label=${slot.label + ", version in use"} value=${shown} disabled=${st.busy === "race"} set=${function (name) { switchTo(slot, name); }}
        options=${slot.variants.map(function (x) { return [x.name, SR.version(x.label), x.about]; })} />
      <small>${p && p.error ? html`<b>${p.error}</b>` : v.about} <button class="link" onClick=${function () { showSource(slot, v); }}>Show its code</button></small>
    </td>
    <td class="num" data-name="Requests/s">${SR.rate(r.reqPerSec)}</td>
    <td class="num" data-name="Milliseconds">${SR.millis(r.msPerReq)}</td>
    <td class="num" data-name="Watts" title="EcoBPF's estimate for this version, in the last 5 seconds">${le ? SR.watts(le.slots[slot.name]) : "–"}</td>
    <td class="lane"><${Lane} lanes=${lanes} name=${slot.name} hot=${hot} K=${K} /></td>
  </tr>`;
}

function Versions(props) {
  const st = props.st, hot = SR.headline(st).hot, K = Math.min(13, (LANE - 8) / (SR.highest(props.lanes.slots) || 1)), drawn = props.lanes.times.length > 1;
  return html`
    <table class="features">
      <thead><tr><th>Feature</th><th>Version in use</th><th class="num">Requests/s</th><th class="num">Milliseconds</th><th class="num">Watts</th><th class="lane">${drawn ? "Last five minutes" : ""}</th></tr></thead>
      <tbody>${st.slots.map(function (s) { return html`<${Feature} key=${s.name} slot=${s} hot=${s.name === hot} K=${K} ...${props} />`; })}</tbody>
    </table>
    <${Race} ...${props} />
    <${TrafficLine} ...${props} />
    <div class="ctl"><b>All of On Campus</b><p>${SR.whole(st, props.live.cores)}</p></div>`;
}

function Race({ st, act }) {
  const slots = st.slots, c = st.compare, L = st.limits;
  const [name, setName] = useState((slots.find(function (s) { return s.name === "search"; }) || slots[0]).name);
  const [a, setA] = useState("");
  const [b, setB] = useState("");
  const [rounds, setRounds] = useState(1);
  const [run, setRun] = useState(L.run);
  const [settle, setSettle] = useState(L.settle);
  const slot = slots.find(function (s) { return s.name === name; });
  // At first the plain version against the first other one.
  const va = slot.variants.some(function (v) { return v.name === a; }) ? a : slot.variants[0].name;
  const others = slot.variants.filter(function (v) { return v.name !== va; }), vb = others.some(function (v) { return v.name === b; }) ? b : others[0].name;
  const words = function (list) { return list.map(function (v) { return [v.name, SR.version(v.label)]; }); };
  const seconds = function (list, now) { return Array.from(new Set(list.concat(now))).sort(function (x, y) { return x - y; }).map(function (s) { return [String(s), SR.count(s, "second")]; }); };

  if (c.running) {
    return html`<div class="ctl"><b>Race</b><div><p>${SR.rivals(c.pair, slots)}</p><div class="track" role="img" aria-label=${"Run " + c.phase + " of " + c.phases + ", " + Math.round(100 * c.done) + "% done"}>${SR.progress(c).map(function (p) { return html`<i><i style=${"width:" + 100 * p + "%"}></i></i>`; })}</div></div>
      <button class="do quiet" onClick=${function () { act("race/cancel", {}); }}>Stop the race</button></div>`;
  }
  const last = c.last, of = last && slots.find(function (s) { return s.name === last.slot; });
  const turns = [["1", "once"], ["2", "twice"], ["4", "4 times"]].filter(function (o) { return +o[0] <= L.rounds_max; });
  return html`<div class="ctl"><b>Race</b><div>
      <p><${Pick} label="Feature" value=${name} set=${function (x) { setName(x); setA(""); setB(""); }} options=${slots.map(function (s) { return [s.name, s.label]; })} />:${" "}
        <${Pick} label="First version" value=${va} set=${setA} options=${words(slot.variants)} /> against <${Pick} label="Second version" value=${vb} set=${setB} options=${words(others)} />,${" "}
        <${Pick} label="How often each version runs" value=${String(rounds)} set=${function (x) { setRounds(+x); }} options=${turns} /> for <${Pick} label="Length of a run" value=${String(run)} set=${function (x) { setRun(+x); }} options=${seconds([10, 20, 60], L.run)} /> each, after <${Pick} label="Time to warm up" value=${String(settle)} set=${function (x) { setSettle(+x); }} options=${seconds([0, 2, 5, 10, 30].filter(function (s) { return s <= L.settle_max; }), L.settle)} /> to warm up. That takes about ${SR.lasts(rounds, settle, run)}.</p>
      ${st.traffic.mix[slot.endpoint] === 0 ? html`<p class="dim">The traffic sends no ${SR.nouns(slot.endpoint)} now, so there would be nothing to compare. Pick a scenario that does.</p>` : null}
      ${c.error ? html`<p>${SR.broken(c.error)}</p>` : last ? html`<p class="dim">Last time, at ${new Date(last.finished).toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit" })}: ${SR.verdict(last, of ? of.endpoint : "")}${" "}
        ${last.phases.every(function (p) { return p.j_per_request > 0; }) && st.energy.url ? html`<a href=${st.energy.url.replace(/\/+$/, "") + "/#compare;kind=versions"} target="_blank" rel="noopener">Show it in EcoBPF</a>` : null}</p>` : null}
    </div>
    <button class="do" disabled=${st.busy !== ""} onClick=${function () { act("race", { slot: name, a: va, b: vb, rounds: rounds, settle: settle, run: run }); }}>Start the race</button></div>`;
}

// TrafficLine is the short form of the page Traffic.
function TrafficLine({ st, act }) {
  const t = st.traffic, now = t.running ? st.scenario || "hand" : "", busy = st.busy !== "";
  const options = [["", "No traffic", true]].concat(now === "hand" ? [["hand", "Your own mix", true]] : [], st.scenarios.map(function (s) { return [s.name, s.label]; }));
  return html`<div class="ctl"><b>Traffic</b><p><${Pick} label="Scenario" value=${now} disabled=${busy} options=${options} set=${function (x) { act("scenario", { name: x }); }} />${t.running ?
      ": " + SR.count(t.users, "visitor") + ", " + SR.int(t.req_per_s) + " requests a second" + (t.errors ? ", " + SR.count(t.errors, "error") : "") : ". Pick a scenario, or start the last mix again."}</p>
    ${t.running ? html`<button class="do quiet" disabled=${st.busy === "race"} onClick=${function () { act("traffic", { action: "stop" }); }}>Stop</button>` :
      html`<button class="do quiet" disabled=${busy} onClick=${function () { act("traffic", { action: "start", users: t.users, rate: t.rate, mix: t.mix }); }}>Start</button>`}</div>`;
}

function Source({ src, close }) {
  const [body, setBody] = useState(null);
  const button = useRef(null);
  useEffect(function () {
    setBody(null);
    api("source?slot=" + encodeURIComponent(src.slot.name) + "&variant=" + encodeURIComponent(src.v.name)).then(setBody, function (e) { setBody({ source: e.message }); });
    const back = document.activeElement, esc = function (e) { if (e.key === "Escape") close(); };
    button.current.focus();
    addEventListener("keydown", esc);
    return function () { removeEventListener("keydown", esc); if (back) back.focus(); };
  }, [src.slot.name, src.v.name]);
  return html`<div class="cover" onClick=${close}><aside role="dialog" aria-modal="true" aria-label="Code" onClick=${function (e) { e.stopPropagation(); }}>
    <button ref=${button} onClick=${close}>Close</button>
    <h2>${src.slot.label}: ${SR.version(src.v.label)}</h2>
    <p class="dim">${body && body.file ? body.file + ". " : ""}EcoBPF shows it as ${SR.shortFunc(src.v.func)}${(src.v.helpers || []).length ? ", and counts " + src.v.helpers.map(SR.shortFunc).join(", ") + " for it too" : ""}.</p>
    <pre tabindex="0">${body ? body.source : "…"}</pre>
  </aside></div>`;
}

// --- Traffic ---

function Traffic({ st, act }) {
  const t = st.traffic, busy = st.busy !== "", now = t.running ? st.scenario : "";
  return html`
    <table class="plain"><thead><tr><th>Scenario</th><th class="wide">What happens</th><th class="num">Visitors</th><th class="num">At most</th><th></th></tr></thead>
      <tbody>${st.scenarios.map(function (s) {
        const on = s.name === now;
        return html`<tr key=${s.name}><th scope="row"><span class=${on ? "hl" : ""}>${s.label}</span></th><td class="wide dim">${s.about}</td><td class="num">${s.users}</td><td class="num">${s.rate ? s.rate + "/s" : "no limit"}</td>
          <td class="num">${on ? html`<button class="link" disabled=${st.busy === "race"} onClick=${function () { act("traffic", { action: "stop" }); }}>Stop</button>` : html`<button class="link" disabled=${busy} onClick=${function () { act("scenario", { name: s.name }); }}>Start</button>`}</td></tr>`;
      })}</tbody></table>
    <${Mixer} st=${st} act=${act} />`;
}

// Mixer sets the traffic by hand. What is changed there counts once it is sent.
function Mixer({ st, act }) {
  const t = st.traffic, busy = st.busy !== "";
  const [form, setForm] = useState(null); // null = what the server has
  const f = form || { users: t.users, rate: t.rate, mix: t.mix }, share = SR.mixShare(f.mix), stats = {};
  const set = function (more) { setForm(Object.assign({}, f, more)); };
  const send = function (action) { act("traffic", Object.assign({ action: action }, f)).then(function (ok) { if (ok) setForm(null); }); };
  for (const a of t.actions) stats[a.action] = a;
  return html`<section><h2>By hand</h2>
    <div class="ctl"><b>Visitors</b><label><input type="range" min="1" max=${st.limits.users_max} value=${f.users} aria-label="Visitors at the same time" onInput=${function (e) { set({ users: +e.target.value }); }} /> ${f.users} at the same time</label></div>
    <div class="ctl"><b>Limit</b><label><input type="number" min="0" max=${st.limits.rate_max} value=${f.rate} aria-label="Requests a second at most" onInput=${function (e) { set({ rate: +e.target.value }); }} /> requests a second at most, 0 for no limit</label></div>
    <table class="plain mix"><thead><tr><th>They ask for</th><th>Share</th><th class="num"></th><th class="num">Requests/s</th><th class="num wide">Mean, ms</th><th class="num wide">95% below, ms</th><th class="num">Errors</th></tr></thead>
      <tbody>${st.actions.map(function (a) {
        const s = stats[a], name = SR.nouns(a);
        return html`<tr key=${a}><th scope="row">${name.charAt(0).toUpperCase() + name.slice(1)}</th>
          <td><input type="range" min="0" max="10" value=${f.mix[a]} aria-label=${"Share of " + name} onInput=${function (e) { set({ mix: Object.assign({}, f.mix, { [a]: +e.target.value }) }); }} /></td>
          <td class="num">${Math.round(share[a])}%</td><td class="num">${s ? SR.rate(s.req_per_s) : "–"}</td>
          <td class="num wide">${s && s.requests ? SR.millis(s.mean_ms) : "–"}</td><td class="num wide">${s && s.requests ? SR.millis(s.p95_ms) : "–"}</td><td class="num" title=${s && s.last_error || null}>${s ? SR.int(s.errors) : "–"}</td></tr>`;
      })}</tbody></table>
    <p class="buttons"><button class="do" disabled=${busy} onClick=${function () { send(t.running ? "apply" : "start"); }}>${t.running ? "Use this mix" : "Start"}</button>
      ${t.running ? null : html`<button class="do quiet" disabled=${busy} onClick=${function () { send("apply"); }}>Keep it for later</button>`}
      ${form ? html`<button class="link" onClick=${function () { setForm(null); }}>Undo my changes</button>` : null}</p></section>`;
}

// --- Settings ---

function Settings({ st, act }) {
  const k = st.knobs, L = st.limits, busy = st.busy !== "", swaps = st.swaps.slice(-10).reverse();
  const label = function (name) { const s = st.slots.find(function (x) { return x.name === name; }); return s ? s.label : name; };
  return html`
    <div class="ctl"><b>Password strength</b><label><input type="range" min=${L.cost_min} max=${L.cost_max} value=${k.cost} disabled=${busy} aria-label="Password strength" onChange=${function (e) { act("knobs", { cost: +e.target.value }); }} /> ${k.cost}. Each step doubles the work of every login.</label></div>
    <div class="ctl"><b>Search results</b><label><input type="range" min="1" max=${L.limit_max} value=${k.limit} disabled=${busy} aria-label="Search results on a page" onChange=${function (e) { act("knobs", { limit: +e.target.value }); }} /> ${k.limit} on a page.</label></div>
    <div class="ctl"><b>Reports</b><${Choice} label="Reports" value=${k.scope} disabled=${busy} set=${function (x) { act("knobs", { scope: x }); }} options=${[["college", "About the whole college"], ["course", "About one course"]]} /></div>
    <div class="ctl"><b>Students</b><div><${Choice} label="Students" value=${st.students} disabled=${busy} set=${function (n) { act("reseed", { students: n }); }} options=${L.sizes.map(function (n) { return [n, SR.int(n)]; })} />
      <p class="dim">Another number loads all data again, and traffic waits meanwhile.${st.reseed.finished && !st.reseed.error ? " The last time took " + st.reseed.seconds.toFixed(1) + " seconds." : ""}</p></div></div>
    <div class="ctl"><b>Switched lately</b>${swaps.length ? html`<div>${swaps.map(function (w) { return html`<p class="swap"><i>${new Date(w.time).toLocaleTimeString("en-GB")}</i>${label(w.slot)}: ${SR.version(w.to)} <span class="dim">instead of ${SR.version(w.from)}${w.by === "compare" ? ", by a race" : ""}</span></p>`; })}</div>` : html`<p class="dim">No version was switched since On Campus started.</p>`}</div>
    <div class="ctl"><b>Process</b><p class="dim">Number ${st.pid}. Times are from On Campus's own clock, watts are EcoBPF's estimates.</p></div>`;
}

// --- The page ---

function App() {
  const [st, setSt] = useState(null);
  const [err, setErr] = useState("");
  const [page, setPage] = useState(pageOf());
  const [live, setLive] = useState({ endpoints: {}, cores: null });
  const [lanes, setLanes] = useState({ times: [], slots: {}, at: 0 });
  const [note, setNote] = useState(null);
  const [src, setSrc] = useState(null);
  const [pending, setPending] = useState({});
  const [theme, setTheme] = useState(document.documentElement.dataset.theme);
  const prev = useRef(null), timer = useRef(0), seq = useRef({ sent: 0, shown: 0 });

  const poll = useCallback(async function () {
    const mine = ++seq.current.sent; // an answer that is older than the one on the screen doesn't count
    try {
      const s = await api("state");
      if (mine < seq.current.shown) return;
      seq.current.shown = mine;
      const now = { t: performance.now(), hot: s.hot, cpu_s: s.cpu_s };
      setLive(SR.rates(prev.current, now));
      prev.current = now;
      setSt(s);
      setErr("");
      if (mine % 2 === 1 && pageOf() === "versions") setLanes(Object.assign(await api("lanes"), { at: Date.now() }));
    } catch (e) {
      setErr(e instanceof TypeError ? "Is it still running? This page asks again every second." : e.message);
    }
  }, []);

  useEffect(function () {
    poll();
    const id = setInterval(function () { if (!document.hidden) poll(); }, 1000), go = function () { setPage(pageOf()); };
    addEventListener("hashchange", go);
    return function () { clearInterval(id); removeEventListener("hashchange", go); };
  }, [poll]);

  const paint = function (t) {
    document.documentElement.dataset.theme = t;
    try { localStorage.setItem("oncampus.staffroom.theme", t); } catch (e) { /* storage is blocked */ }
    setTheme(t);
  };

  const say = useCallback(function (text, long) {
    clearTimeout(timer.current);
    setNote(text);
    timer.current = setTimeout(function () { setNote(null); }, long ? 8000 : 4000);
  }, []);

  // act sends a change. It is true if the server made it; the reason why not is shown.
  const act = useCallback(function (path, body) {
    return api(path, body).then(function (j) { say(j.message); poll(); return true; }, function (e) { say(e.message, true); poll(); return false; });
  }, [poll, say]);

  // switchTo shows the new version at once. The server confirms it, or the old one comes back
  // with the reason.
  const switchTo = useCallback(function (slot, name) {
    const put = function (x) { setPending(function (p) { const n = Object.assign({}, p, { [slot.name]: x }); if (!x) delete n[slot.name]; return n; }); };
    put({ variant: name });
    api("variant", { slot: slot.name, variant: name }).then(poll).then(function () { put(null); }, function (e) {
      put({ error: e.message });
      poll();
      setTimeout(function () { put(null); }, 6000);
    });
  }, [poll]);

  if (!st) return html`<p class="boot">${err || "Opening the Staff Room…"}</p>`;
  const words = says(st, page, err), Page = { versions: Versions, traffic: Traffic, settings: Settings }[page];
  return html`
    <${Header} st=${st} page=${page} theme=${theme} setTheme=${paint} />
    <main><h1>${words.title}</h1><p class="sub">${words.sub}</p>
      <${Page} st=${st} live=${live} lanes=${lanes} act=${act} pending=${pending} switchTo=${switchTo} showSource=${function (slot, v) { setSrc({ slot: slot, v: v }); }} /></main>
    ${src ? html`<${Source} src=${src} close=${function () { setSrc(null); }} />` : null}
    <div class="note" role="status">${note ? html`<p>${note}</p>` : null}</div>`;
}

render(html`<${App} />`, document.getElementById("app"));
