// The Staff Room page (M2): one Preact app over /staff-room/api/. It polls the state
// once a second; every button posts one change and polls again at once. Pure helpers
// (formatting, rates, the race verdict) live in logic.js as window.SR.
import { html, render, useState, useEffect, useRef, useCallback } from "/static/vendor/htm-preact-3.1.1.module.js";

const SR = window.SR;
const HIST = 60; // points in each sparkline (one a second)
const POLL_MS = 1000;

// api GETs (no body) or POSTs JSON. A lost session goes back to the login page.
async function api(path, body) {
  const opts = body === undefined ? {} :
    { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) };
  const r = await fetch("/staff-room/api/" + path, opts);
  if (r.status === 401) {
    location.href = "/login?next=/staff-room";
    throw new Error("Logged out.");
  }
  const j = await r.json().catch(function () { return { error: "Odd answer from On Campus (" + r.status + ")." }; });
  if (!r.ok) throw new Error(j.error || r.statusText);
  return j;
}

// usePersisted is useState saved in localStorage.
function usePersisted(key, initial) {
  const [v, setV] = useState(function () {
    try { return localStorage.getItem(key) || initial; } catch (e) { return initial; }
  });
  const set = useCallback(function (x) {
    setV(x);
    try { localStorage.setItem(key, x); } catch (e) { /* private mode */ }
  }, [key]);
  return [v, set];
}

// Spark draws a history; marks is where the active version changed (index list).
function Spark({ values, cls, marks }) {
  if (!values || values.every(function (v) { return v == null; })) return html`<svg class="spark" viewBox="0 0 120 28" aria-hidden="true"></svg>`;
  const step = values.length > 1 ? 120 / (values.length - 1) : 0;
  return html`<svg class=${"spark " + (cls || "")} viewBox="0 0 120 28" preserveAspectRatio="none" aria-hidden="true">
    ${(marks || []).map(function (i) { return html`<line class="mark" x1=${i * step} x2=${i * step} y1="0" y2="28" />`; })}
    <path d=${SR.sparkPath(values, 120, 28)} /></svg>`;
}

// --- Top bar ---

function TopBar({ st, live, mode, setMode, theme, setTheme, act }) {
  const e = st.energy;
  const cores = live.cores;
  const le = st.live_energy;
  const t = st.traffic;
  const busy = st.busy !== "";
  return html`<header class="top">
    <a class="brand" href="/" title="Back to On Campus"><img src="/static/crest.svg" alt="" /><span>Staff Room</span></a>
    <dl class="readouts">
      <div title=${e.text + (e.url ? " (" + e.url + ")" : "")}><dt>EcoBPF</dt><dd class=${e.ok ? "ok" : "bad"}>${e.ok ? "ok" : "down"}</dd></div>
      <div title="CPU time On Campus used in the last second, built-in traffic included"><dt>CPU</dt>
        <dd>${cores != null ? cores.toFixed(1) : "—"}<small>/${st.cores}</small></dd></div>
      <div title="EcoBPF's estimate for the whole On Campus process, last 5 s"><dt>App</dt><dd>${SR.seen(le) ? SR.fmtW(le.app_w) : "—"}</dd></div>
      <div title="Requests a second from the built-in traffic"><dt>Load</dt>
        <dd>${t.running ? Math.round(t.req_per_s) + "/s" : "off"}${t.running ? html`<small class="who"> ${t.users} users</small>` : null}</dd></div>
      ${t.errors ? html`<div><dt>Errors</dt><dd class="bad">${SR.fmtInt(t.errors)}</dd></div>` : null}
    </dl>
    <span class="grow"></span>
    <${ScenarioMenu} st=${st} act=${act} />
    ${t.running
      ? html`<button class="btn" disabled=${st.busy === "race"} onClick=${function () { act("traffic", { action: "stop" }); }}>Stop</button>`
      : html`<button class="btn" disabled=${busy} onClick=${function () { act("traffic", { action: "start", users: t.users, rate: t.rate, mix: t.mix }); }}>Start</button>`}
    <button class=${"btn" + (mode === "advanced" ? " on" : "")} aria-pressed=${mode === "advanced"}
      title="Show the traffic mixer, knobs, data size and recent switches"
      onClick=${function () { setMode(mode === "advanced" ? "simple" : "advanced"); }}>Advanced</button>
    <button class="btn" title="Switch the theme" onClick=${function () { setTheme(theme === "dark" ? "light" : "dark"); }}>
      ${theme === "dark" ? "Light" : "Dark"}</button>
  </header>`;
}

// ScenarioMenu picks a scenario (traffic, knobs, report scope; never versions). Its
// value is the scenario that is running, or "by hand" after a manual change.
function ScenarioMenu({ st, act }) {
  const t = st.traffic;
  const cur = t.running ? (st.scenario || "_hand") : "";
  return html`<select class="scn-menu" aria-label="Scenario" value=${cur} disabled=${st.busy !== ""}
      title=${SR.scenarioTitle(st.scenarios.find(function (x) { return x.name === cur; }))}
      onChange=${function (e) { if (e.target.value && e.target.value !== "_hand") act("scenario", { name: e.target.value }); }}>
    <option value="" disabled>Scenario…</option>
    ${cur === "_hand" ? html`<option value="_hand" disabled>Set by hand</option>` : null}
    ${st.scenarios.map(function (sc) {
      return html`<option value=${sc.name} title=${SR.scenarioTitle(sc)}>${sc.label}</option>`;
    })}
  </select>`;
}

function BusyBanner({ st }) {
  if (st.busy === "reseed") {
    const r = st.reseed;
    return html`<div class="banner">
      <b>Reloading the data with ${SR.fmtInt(r.target)} students</b>
      <span class="bar"><i style=${"width:" + r.pct + "%"}></i></span>
      <span>${r.pct}% · ${Math.round(r.seconds)} s · traffic paused, pages answer "try again" meanwhile</span>
    </div>`;
  }
  if (st.busy === "race") {
    return html`<div class="banner race-on"><b>A race is running.</b><span>${SR.stageText(st.compare)}. Versions switch by themselves until it ends.</span></div>`;
  }
  if (st.reseed.error) return html`<div class="banner bad"><b>The last reload failed:</b> <span>${st.reseed.error}</span></div>`;
  return null;
}

// --- Features (the version switcher) ---

// FeatureRow is one feature: its versions as an inline switch, then its live numbers.
function FeatureRow({ slot, st, live, hist, advanced, showSource, pending, switchTo }) {
  const a = slot.active;
  const p = pending[slot.name]; // { variant, error } while a switch is on its way or just failed
  const shown = p && !p.error ? p.variant : a.name;
  const r = live.endpoints[slot.endpoint] || {};
  const h = hist[slot.endpoint] || {};
  const le = SR.seen(st.live_energy);
  const racing = st.busy === "race";
  return html`<tr>
    <th scope="row" title=${a.about}>${slot.label}
      ${advanced ? html`<code title=${(a.helpers || []).length ? "Also counts: " + a.helpers.map(SR.shortFunc).join(", ") : ""}>${SR.shortFunc(a.func)}</code>` : null}</th>
    <td class="sw">
      <div class="switch" role="radiogroup" aria-label=${slot.label + " version"}>
        ${slot.variants.map(function (v) {
          const on = v.name === shown;
          const k = SR.kind(v.kind);
          return html`<button role="radio" aria-checked=${on} class=${(on ? "on" : "") + (on && p && !p.error ? " wait" : "")}
            disabled=${racing} title=${k.label + ": " + v.about}
            onClick=${function () { if (!on) switchTo(slot, v.name); }}>
            ${SR.chipLabel(v.label)}<i class=${"kind " + k.cls}>${k.short}</i></button>`;
        })}
      </div>
      ${p && p.error ? html`<span class="row-err">${p.error}</span>` : null}
    </td>
    <td class="num">${SR.fmtRate(r.reqPerSec)}</td>
    <td class="num">${SR.fmtMs(r.msPerReq)}</td>
    <td class="num" title="EcoBPF's estimate for this version (its function and helpers), last 5 s">${le ? SR.fmtW(le.slots[slot.name]) : "—"}</td>
    <td class="trend"><${Spark} values=${h.ms} cls="ms" marks=${SR.changes(h.v)} /></td>
    <td><button class="link" onClick=${function () { showSource(slot, a); }}>Code</button></td>
  </tr>`;
}

function Features(props) {
  return html`<section class="block">
    <div class="head">
      <h2>Features</h2>
      <div class="legend">
        ${["efficient", "baseline", "redundant"].map(function (k) {
          const x = SR.kind(k);
          return html`<span title=${x.hint}><i class=${"kind " + x.cls}>${x.short}</i> ${x.label}</span>`;
        })}
      </div>
    </div>
    <table class="features">
      <thead><tr><th>Feature</th><th>Version</th><th class="num">Req/s</th><th class="num">ms / req</th>
        <th class="num" title="Estimate from EcoBPF">Power</th><th class="trend" title="Time per request, last 60 s">Trend, 60 s</th><th></th></tr></thead>
      <tbody>${props.st.slots.map(function (s) { return html`<${FeatureRow} key=${s.name} slot=${s} ...${props} />`; })}</tbody>
    </table>
  </section>`;
}

function SourceDrawer({ src, close }) {
  const [body, setBody] = useState(null);
  useEffect(function () {
    setBody(null);
    api("source?slot=" + encodeURIComponent(src.slot.name) + "&variant=" + encodeURIComponent(src.v.name))
      .then(setBody, function (e) { setBody({ source: e.message }); });
    function esc(ev) { if (ev.key === "Escape") close(); }
    addEventListener("keydown", esc);
    return function () { removeEventListener("keydown", esc); };
  }, [src.slot.name, src.v.name]);
  return html`<div class="drawer-back" onClick=${close}>
    <aside class="drawer" role="dialog" aria-label="Source code" onClick=${function (e) { e.stopPropagation(); }}>
      <div class="drawer-head">
        <div><h3>${src.slot.label}: ${src.v.label}</h3>
          <small>${body ? body.file : ""} · EcoBPF names it <code>${SR.shortFunc(src.v.func)}</code></small></div>
        <button class="icon" onClick=${close} title="Close (Esc)">✕</button>
      </div>
      <pre><code>${body ? body.source : "Loading…"}</code></pre>
    </aside>
  </div>`;
}

// --- Race ---

const LENGTHS = [{ label: "Quick", run: 10 }, { label: "Standard", run: 20 }, { label: "Long", run: 60 }];

function Race({ st, act, advanced }) {
  const slots = st.slots;
  const c = st.compare;
  const [slotName, setSlotName] = useState(slots[2] ? slots[2].name : slots[0].name);
  const slot = slots.find(function (s) { return s.name === slotName; }) || slots[0];
  const [a, setA] = useState("");
  const [b, setB] = useState("");
  const [run, setRun] = useState(st.limits.run);
  const [settle, setSettle] = useState(st.limits.settle);
  const [timing, setTiming] = useState({ settle: st.limits.settle, run: st.limits.run });

  // Default pair: the baseline against the first other version.
  const va = slot.variants.find(function (v) { return v.name === a; }) ? a : slot.variants[0].name;
  const vb = slot.variants.find(function (v) { return v.name === b && v.name !== va; }) ? b :
    (slot.variants.find(function (v) { return v.name !== va; }) || slot.variants[0]).name;

  const pair = SR.parsePair(c.pair);
  const shown = c.running ? pair : (c.last ? { slot: c.last.slot } : null);
  const shownSlot = shown && slots.find(function (s) { return s.name === shown.slot; });
  const prog = SR.raceProgress(c, timing.settle, timing.run);
  const last = c.last;
  const sendsNone = st.traffic.mix[slot.endpoint] === 0;

  function start() {
    setTiming({ settle: settle, run: run });
    act("race", { slot: slot.name, a: va, b: vb, settle: settle, run: run });
  }
  function label(s, name) {
    const v = s && s.variants.find(function (x) { return x.name === name; });
    return v ? v.label : name;
  }

  return html`<section class="block race">
    <div class="head">
      <div><h2>Race</h2><p>Two versions take turns under the same traffic. EcoBPF estimates the energy each one uses per request.</p></div>
    </div>
    <div class="race-form">
      <label>Feature
        <select value=${slot.name} disabled=${c.running} onChange=${function (e) { setSlotName(e.target.value); setA(""); setB(""); }}>
          ${slots.map(function (s) { return html`<option value=${s.name}>${s.label}</option>`; })}
        </select></label>
      <label>Version A
        <select value=${va} disabled=${c.running} onChange=${function (e) { setA(e.target.value); }}>
          ${slot.variants.map(function (v) { return html`<option value=${v.name}>${v.label}</option>`; })}
        </select></label>
      <span class="vs">vs</span>
      <label>Version B
        <select value=${vb} disabled=${c.running} onChange=${function (e) { setB(e.target.value); }}>
          ${slot.variants.filter(function (v) { return v.name !== va; }).map(function (v) { return html`<option value=${v.name}>${v.label}</option>`; })}
        </select></label>
      ${advanced
        ? html`<label>Warm-up (s)<input type="number" min="0" max=${st.limits.settle_max} value=${settle} disabled=${c.running}
                  onInput=${function (e) { setSettle(+e.target.value); }} /></label>
               <label>Each run (s)<input type="number" min=${st.limits.run_min} max=${st.limits.run_max} value=${run} disabled=${c.running}
                  onInput=${function (e) { setRun(+e.target.value); }} /></label>`
        : html`<div class="seg" role="group" aria-label="Length">
                 ${LENGTHS.map(function (l) {
                   return html`<button class=${run === l.run ? "on" : ""} disabled=${c.running} onClick=${function () { setRun(l.run); }}>${l.label} · ${l.run} s</button>`;
                 })}</div>`}
      ${c.running
        ? html`<button class="btn danger" onClick=${function () { act("race/cancel", {}); }}>Stop race</button>`
        : html`<button class="btn primary" disabled=${st.busy !== ""} onClick=${start}>Start race · about ${2 * (settle + run + 2)} s</button>`}
    </div>
    ${sendsNone && !c.running ? html`<p class="warn">The traffic sends no ${SR.nouns(slot.endpoint)} right now. Play a scenario that does, or give ${slot.endpoint} a share under Traffic (Advanced).</p>` : null}

    ${c.running && pair ? html`<div class="track">
      ${[["A", pair.a, prog.a, c.phase === 1], ["B", pair.b, prog.b, c.phase === 2]].map(function (x) {
        return html`<div class=${"runner" + (x[3] ? " now" : "")}>
          <span class="who">${x[0]}</span><span class="name">${label(shownSlot, x[1])}</span>
          <span class="lane-bar"><i style=${"width:" + Math.round(100 * x[2]) + "%"}></i></span>
        </div>`;
      })}
      <p class="stage">${SR.stageText(c)}</p>
    </div>` : null}

    ${!c.running && c.error ? html`<p class="warn">The last race stopped: ${c.error}.</p>` : null}
    ${!c.running && last ? html`<${RaceResult} last=${last} slot=${shownSlot} />` : null}
  </section>`;
}

function RaceResult({ last, slot }) {
  const ph = last.phases;
  const maxJ = Math.max(ph[0].j_per_request, ph[1].j_per_request);
  const maxMs = Math.max(ph[0].ms_per_request, ph[1].ms_per_request);
  const v = SR.verdict(last, slot ? slot.endpoint : "");
  const n = slot ? SR.noun(slot.endpoint) : "request";
  return html`<div class="result">
    <p class="verdict">${v ? html`<span class="trophy">◆</span> ${v}` : html`<span class="muted">${last.note}</span>`}</p>
    <div class="bars">
      <div class="bars-col"><h4>Energy per ${n} <small>(estimate)</small></h4>
        ${maxJ > 0 ? null : html`<p class="muted">No estimate: EcoBPF saw none of these functions during the race. That is expected with mock energy (a Mac); on the Victus the bars fill in.</p>`}
        ${maxJ <= 0 ? null : ph.map(function (p) {
          const win = last.winner === p.variant.label;
          return html`<div class=${"hbar " + SR.kind(p.variant.kind).cls + (win ? " win" : "")}>
            <span class="lbl" title=${p.variant.label}>${SR.chipLabel(p.variant.label)}</span>
            <span class="track"><i style=${"width:" + (maxJ > 0 ? (100 * p.j_per_request) / maxJ : 0) + "%"}></i></span>
            <span class="val">${SR.fmtJ(p.j_per_request)}</span></div>`;
        })}</div>
      <div class="bars-col"><h4>Time per ${n}</h4>
        ${ph.map(function (p) {
          return html`<div class=${"hbar ms " + SR.kind(p.variant.kind).cls}>
            <span class="lbl" title=${p.variant.label}>${SR.chipLabel(p.variant.label)}</span>
            <span class="track"><i style=${"width:" + (maxMs > 0 ? (100 * p.ms_per_request) / maxMs : 0) + "%"}></i></span>
            <span class="val">${SR.fmtMs(p.ms_per_request)}</span></div>`;
        })}</div>
    </div>
    <p class="fine">${slot ? slot.label : last.slot_label} · ${SR.fmtInt(ph[0].requests)} and ${SR.fmtInt(ph[1].requests)} ${slot ? SR.nouns(slot.endpoint) : "requests"} measured ·
      finished ${new Date(last.finished).toLocaleTimeString()}
      ${ph.filter(function (p) { return p.note; }).map(function (p) { return html`<br />${p.variant.label}: ${p.note}`; })}</p>
  </div>`;
}

// --- Advanced: traffic mixer, knobs, data size, swaps ---

function TrafficMixer({ st, act }) {
  const t = st.traffic;
  const [form, setForm] = useState(null); // null = follow the server
  const f = form || { users: t.users, rate: t.rate, mix: Object.assign({}, t.mix) };
  const share = SR.mixShare(f.mix);
  const busy = st.busy !== "";
  function set(k, v) { setForm(Object.assign({}, f, { [k]: v })); }
  function setMix(a, v) { setForm(Object.assign({}, f, { mix: Object.assign({}, f.mix, { [a]: v }) })); }
  function send(action) { act("traffic", Object.assign({ action: action }, f)).then(function (ok) { if (ok) setForm(null); }); }
  const stats = {};
  for (const a of t.actions) stats[a.action] = a;
  return html`<div class="panel">
    <h3>Traffic</h3>
    <div class="row2">
      <label>Fake users <b>${f.users}</b><input type="range" min="1" max=${st.limits.users_max} value=${f.users}
        onInput=${function (e) { set("users", +e.target.value); }} /></label>
      <label>Rate limit (requests/s, 0 = none)<input type="number" min="0" max=${st.limits.rate_max} value=${f.rate}
        onInput=${function (e) { set("rate", +e.target.value); }} /></label>
    </div>
    <table class="mix">
      <thead><tr><th>Action</th><th>Share</th><th></th><th>Now</th><th>Mean</th><th>p95</th><th>Errors</th></tr></thead>
      <tbody>${st.actions.map(function (a) {
        const s = stats[a];
        return html`<tr>
          <td>${a}</td>
          <td class="w"><input type="range" min="0" max="10" value=${f.mix[a]} onInput=${function (e) { setMix(a, +e.target.value); }} /></td>
          <td class="num">${Math.round(share[a])}%</td>
          <td class="num">${s ? SR.fmtRate(s.req_per_s) : "—"}</td>
          <td class="num">${s && s.requests ? SR.fmtMs(s.mean_ms) : "—"}</td>
          <td class="num">${s && s.requests ? SR.fmtMs(s.p95_ms) : "—"}</td>
          <td class="num" title=${s && s.last_error ? s.last_error : ""}>${s ? SR.fmtInt(s.errors) : "—"}</td>
        </tr>`;
      })}</tbody>
    </table>
    <div class="actions">
      <button class="btn primary" disabled=${busy} onClick=${function () { send(t.running ? "apply" : "start"); }}>${t.running ? "Apply" : "Start"}</button>
      ${!t.running ? html`<button class="btn" disabled=${busy} onClick=${function () { send("apply"); }}>Save without starting</button>` : null}
      ${form ? html`<button class="link" onClick=${function () { setForm(null); }}>Undo changes</button>` : null}
    </div>
  </div>`;
}

function Knobs({ st, act }) {
  const k = st.knobs, L = st.limits;
  const busy = st.busy !== "";
  return html`<div class="panel">
    <h3>Knobs</h3>
    <label>Password strength (bcrypt cost) <b>${k.cost}</b>
      <input type="range" min=${L.cost_min} max=${L.cost_max} value=${k.cost} disabled=${busy}
        onChange=${function (e) { act("knobs", { cost: +e.target.value }); }} />
      <small>Each step doubles the work of every login.</small></label>
    <label>Search results shown <b>${k.limit}</b>
      <input type="range" min="1" max=${L.limit_max} value=${k.limit} disabled=${busy}
        onChange=${function (e) { act("knobs", { limit: +e.target.value }); }} /></label>
    <div class="seg" role="group" aria-label="Reports">
      ${[["college", "College reports"], ["course", "Course reports"]].map(function (x) {
        return html`<button class=${k.scope === x[0] ? "on" : ""} disabled=${busy} onClick=${function () { act("knobs", { scope: x[0] }); }}>${x[1]}</button>`;
      })}
    </div>
  </div>`;
}

function DataSize({ st, act }) {
  return html`<div class="panel">
    <h3>Data size</h3>
    <p class="muted">On Campus holds ${SR.fmtInt(st.students)} students. A reload rebuilds every table; bigger data makes the wasteful versions hurt more.</p>
    <div class="seg" role="group" aria-label="Students">
      ${st.limits.sizes.map(function (n) {
        return html`<button class=${st.students === n ? "on" : ""} disabled=${st.busy !== "" || st.students === n}
          onClick=${function () { act("reseed", { students: n }); }}>${SR.fmtInt(n)}</button>`;
      })}
    </div>
    ${st.reseed.finished && !st.reseed.error ? html`<small class="muted">Last reload: ${SR.fmtInt(st.reseed.target)} students in ${st.reseed.seconds.toFixed(1)} s.</small>` : null}
  </div>`;
}

function Swaps({ st }) {
  const list = st.swaps.slice(-8).reverse();
  return html`<div class="panel">
    <h3>Recent switches</h3>
    ${list.length === 0 ? html`<p class="muted">No version switched yet.</p>` : html`<ul class="swaps">
      ${list.map(function (w) {
        return html`<li><time>${new Date(w.time).toLocaleTimeString()}</time> ${w.slot}: ${w.from} → <b>${w.to}</b>
          <small>${w.by === "compare" ? "race" : ""}</small></li>`;
      })}</ul>`}
  </div>`;
}

function Advanced(props) {
  return html`<section class="block">
    <div class="head"><div><h2>Advanced</h2><p>The built-in traffic, knobs and data behind the scenarios.</p></div></div>
    <div class="panels">
      <${TrafficMixer} ...${props} />
      <div class="stack"><${Knobs} ...${props} /><${DataSize} ...${props} /><${Swaps} ...${props} /></div>
    </div>
    <p class="fine">On Campus pid ${props.st.pid}. Every energy figure here is an estimate from EcoBPF; time per request is On Campus's own clock.</p>
  </section>`;
}

// --- App ---

function App() {
  const [st, setSt] = useState(null);
  const [err, setErr] = useState("");
  const [live, setLive] = useState({ endpoints: {}, cores: null });
  const [hist, setHist] = useState({});
  const [toast, setToast] = useState(null);
  const [src, setSrc] = useState(null);
  const [pending, setPending] = useState({});
  const [mode, setMode] = usePersisted("oncampus.staffroom.mode", "simple");
  const [theme, setTheme] = usePersisted("oncampus.staffroom.theme", "dark");
  const prev = useRef(null);
  const toastTimer = useRef(0);

  useEffect(function () { document.documentElement.dataset.theme = theme; }, [theme]);

  const seq = useRef({ sent: 0, shown: 0 });
  const poll = useCallback(async function () {
    // A poll that answers after a newer one would undo a switch on screen: drop it.
    const my = ++seq.current.sent;
    try {
      const s = await api("state");
      if (my < seq.current.shown) return;
      seq.current.shown = my;
      const cur = { t: performance.now(), hot: s.hot, cpu_s: s.cpu_s };
      const r = SR.rates(prev.current, cur);
      prev.current = cur;
      setSt(s);
      setLive(r);
      setErr("");
      setHist(function (h) {
        const n = { cores: SR.push(h.cores, r.cores, HIST) };
        for (const sl of s.slots) {
          const e = sl.endpoint, x = h[e] || {}, er = r.endpoints[e];
          n[e] = {
            ms: SR.push(x.ms, er ? er.msPerReq : null, HIST),
            v: SR.push(x.v, sl.active.name, HIST),
          };
        }
        return n;
      });
    } catch (e) {
      setErr(e.message === "Failed to fetch" ? "On Campus is not answering. Is it still running?" : e.message);
    }
  }, []);

  useEffect(function () {
    poll();
    const id = setInterval(function () { if (!document.hidden) poll(); }, POLL_MS);
    return function () { clearInterval(id); };
  }, [poll]);

  const say = useCallback(function (text, bad) {
    clearTimeout(toastTimer.current);
    setToast({ text: text, bad: !!bad });
    toastTimer.current = setTimeout(function () { setToast(null); }, bad ? 7000 : 4000);
  }, []);

  const act = useCallback(function (path, body) {
    // Resolves to true when the change was made (errors are shown in the toast).
    return api(path, body).then(function (j) { say(j.message); poll(); return true; },
      function (e) { say(e.message, true); poll(); return false; });
  }, [poll, say]);

  // switchTo shows the new version at once, then lets the server's answer confirm it
  // (and polls at once) or put the old one back with the reason on that row.
  const switchTo = useCallback(function (slot, variant) {
    setPending(function (p) { return Object.assign({}, p, { [slot.name]: { variant: variant } }); });
    function clear() { setPending(function (p) { const n = Object.assign({}, p); delete n[slot.name]; return n; }); }
    api("variant", { slot: slot.name, variant: variant }).then(function () { return poll(); }).then(clear, function (e) {
      setPending(function (p) { return Object.assign({}, p, { [slot.name]: { error: e.message } }); });
      poll();
      setTimeout(clear, 6000);
    });
  }, [poll]);

  if (!st) return html`<p class="boot">${err || "Loading the Staff Room…"}</p>`;
  const props = { st: st, live: live, hist: hist, act: act, advanced: mode === "advanced", pending: pending, switchTo: switchTo,
    showSource: function (slot, v) { setSrc({ slot: slot, v: v }); } };
  return html`
    <${TopBar} st=${st} live=${live} act=${act} mode=${mode} setMode=${setMode} theme=${theme} setTheme=${setTheme} />
    <main>
      ${err ? html`<div class="banner bad"><b>${err}</b></div>` : null}
      <${BusyBanner} st=${st} />
      <${Features} ...${props} />
      <${Race} ...${props} />
      ${mode === "advanced" ? html`<${Advanced} ...${props} />` : null}
    </main>
    ${src ? html`<${SourceDrawer} src=${src} close=${function () { setSrc(null); }} />` : null}
    ${toast ? html`<div class=${"toast" + (toast.bad ? " bad" : "")} role="status">${toast.text}</div>` : null}`;
}

render(html`<${App} />`, document.getElementById("app"));
