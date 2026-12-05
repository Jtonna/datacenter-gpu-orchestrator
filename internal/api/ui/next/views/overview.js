// Overview: the home page (design: Main board, "Overview"). A header row
// (period switch, date stepper, Customize, View 24-hour report), then the
// Tokens panel and the Requests panel side by side, then the zones panel
// with each zone's availability hour by hour.
//
// The requests panel is titled "Requests" (the owner, 24 Nov: "Runs" means
// benchmark runs only; the design drew "Runs"). Benchmark runs keep their
// own pages under Benchmarks.
//
// Clicking a request's Zones toggle pins it: the zones that served it (or,
// for a queued one, the zones it waits for) are outlined in the zones panel,
// neighbours joined into one box, the others dimmed, and the first one is
// scrolled into view inside the list (Q6). Hovering a toggle shows another
// request's zones while the pointer is on it and drops the pin (the design's
// script). On load the first running request is pinned, as drawn.
//
// The period control (core/period.js; docs/design/overview-ranges.md): one
// bar of three steppers, All time and Custom. A stepper's label picks its
// rolling range (Last 24 hours, the default; Last 7 days; Last 30 days), the
// start on the left; its right arrow steps into the past through days
// (Today, Yesterday, Sat 28 Nov ...), weeks (This week, Last week, 16–22 Nov
// ...) or months (December, November ...), its left arrow back toward the
// rolling range. Custom shows its two days and Apply. No line repeats the
// range drawn, and no line says when history begins. At 700
// px and below a menu picks Day, Week, Month, All time or Custom, and only
// the stepper of the span picked is shown.
//
// On a past range the zones panel shows the current state in its first five
// columns and the range's last day in the strip (Q4); a range that holds now
// shows the last 24 hours. The page opens with the section menu closed
// (Q9; core/shell.js).
//
// Reads: GET /api/requests (data layer core/requests.js: a 2 s poll while
// the page is visible, to be replaced by a push topic), GET
// /api/requests/summary (the totals and the series of the period), GET
// /api/nodes/availability (the strips, once a minute), and the live status
// (zones). Writes nothing; Customize is kept in this browser.

import { h } from '../core/dom.js';
import { registerView, navigate, href } from '../core/router.js';
import { state, on } from '../core/store.js';
import * as api from '../core/api.js';
import { roleShare, runMachines, hostingOf, hostingWords, liveView, spanStepper, button, chips, dropButton, onDropChange, zoneStatus, colourKey, availStrip, availClass, availState, availLevel, tokensChart, tokensLegend,
  runsTable, runLegend, tickRuns, groupClass, dialog, toggle, skeleton } from '../core/ui.js';
import { num, gb, gbNum, dur, clock, dateTime, DASH } from '../core/format.js';
import { onCatalog, needCatalog } from '../core/catalog.js';
import { viewNodes } from '../core/status.js';
import { agentOf, notPlaceable } from '../core/nodeactions.js';
import { requestFeed, every, onLiveTimings, liveTimings, defaultUser } from '../core/requests.js';
import { DEFAULT_CHOICES, SPANS, MENU, menuOf, stepperOf, defaultRange, rangeOfQuery, periodOf, customDays, customError, bucketTitle, shortDay, ymd, addDays, foldLocal } from '../core/period.js';

// ---------- Customize (Q1): kept in this browser until the owner has a mockup for it ----------

const LAYOUT_KEY = 'potluck.overview.layout';
const PANELS = { tokens: 'Tokens', requests: 'Requests', zones: 'Zones' };
export function readLayout() {
  let v = null;
  try { v = JSON.parse(localStorage.getItem(LAYOUT_KEY) || 'null'); } catch { v = null; }
  const order = Array.isArray(v && v.order) ? v.order.filter(k => PANELS[k]) : [];
  for (const k of Object.keys(PANELS)) if (!order.includes(k)) order.push(k);
  const hidden = Array.isArray(v && v.hidden) ? v.hidden.filter(k => PANELS[k]) : [];
  // the default period: an old stored value (day, week, month) maps to its range; none is the last 24 hours
  return { order, hidden, period: defaultRange(v && v.period) };
}
function saveLayout(l) { try { localStorage.setItem(LAYOUT_KEY, JSON.stringify(l)); } catch { /* private mode: for this visit only */ } }

function customize(onSave) {
  const l = readLayout();
  const draw = box => {
    box.replaceChildren(...l.order.map((k, i) => h('div.cz-item', { key: k },
      toggle(!l.hidden.includes(k), on => { l.hidden = on ? l.hidden.filter(x => x !== k) : l.hidden.concat(k); }, 'Show ' + PANELS[k]),
      h('b', PANELS[k]),
      button('↑', () => { [l.order[i - 1], l.order[i]] = [l.order[i], l.order[i - 1]]; draw(box); }, 'sm', { 'aria-label': 'Move ' + PANELS[k] + ' up', disabled: i === 0 }),
      button('↓', () => { [l.order[i + 1], l.order[i]] = [l.order[i], l.order[i + 1]]; draw(box); }, 'sm', { 'aria-label': 'Move ' + PANELS[k] + ' down', disabled: i === l.order.length - 1 }))));
  };
  const box = h('div.cz-list');
  draw(box);
  const sel = h('select.select', { 'aria-label': 'Default period' }, DEFAULT_CHOICES.map(p => h('option', { value: p.id, selected: p.id === l.period }, p.label)));
  sel.addEventListener('change', () => { l.period = sel.value; });
  return dialog({
    title: 'Customize the Overview',
    body: h('div.col', { style: 'gap:14px' },
      h('p', 'Show, hide and order the three panels, and choose the period the page opens on. This is kept in this browser.'),
      box, h('div.field', h('label', 'Opens on'), sel)),
    actions: [{ label: 'Reset', value: 'reset' }, { label: 'Cancel', value: null }, { label: 'Save', kind: 'pri', value: 'save', autofocus: true }],
  }).then(v => {
    if (v === 'reset') { try { localStorage.removeItem(LAYOUT_KEY); } catch { /* nothing kept */ } onSave(); }
    if (v === 'save') { saveLayout(l); onSave(); }
  });
}

// ---------- zones: the state of each machine in the design's words ----------

const ASIDE = { preflight_failed: 'Load failed', agent_unreachable: 'Agent not reachable', worker_hung: 'Worker stopped answering', node_lost: 'Lost for a while' };
// "by you": the default user (setting default_user_name) stands for anyone using the site (no login)
const byWhom = actor => (!actor ? '' : actor === defaultUser() ? ' by you' : ' by ' + actor);
const tms = t => { const v = t ? Date.parse(t) : NaN; return Number.isNaN(v) ? null : v; };
const timeAt = (ms, title) => h('time', { datetime: new Date(ms).toISOString(), title: title || dateTime(ms) }, clock(ms, false));

// member(st, id) -> {inst, role, share} of the instance on node id, or null.
function member(st, id) {
  for (const inst of st.instances || []) {
    const m = (inst.nodes || []).find(x => x.id === id);
    if (m) return { inst, role: m.role || '', share: typeof m.share === 'number' ? m.share : null };
  }
  return null;
}

// zoneNodes(st) -> the machines drawn as zones: every view node but those an
// operator removed from the pool (the answers keep them, by their MAC and with
// no stats, until they are re-admitted; they are no zone).
export function zoneNodes(st) {
  return viewNodes(st).filter(n => n.state !== 'removed' && (agentOf(st, n) || {}).state !== 'removed');
}

// zoneOf(st, n, i) -> one zones row: its group (use, free, down, off: the
// pills), its square and status word, what it is doing, memory, temperature,
// chip, and its rank for "needs attention first".
export function zoneOf(st, n, i) {
  const a = agentOf(st, n) || {};
  const name = n.hostname || a.name || n.id;
  // the chip name when the machine reports one; until then the name of its
  // first device, as the Zones page shows it
  const dev = Array.isArray(a.devices) && a.devices[0] ? String(a.devices[0].description || a.devices[0].name || '') : '';
  const chip = a.chip || n.chip || dev;
  const mem = memOf(n);
  const temp = a.stats && typeof a.stats.headline_temp_c === 'number' ? a.stats.headline_temp_c : null;
  const base = { id: n.id, name, chip, mem, temp, idx: i, title: null };
  const mono = t => h('span.mono', t);
  const sep = h('span.mut', ' · ');
  const m = member(st, n.id);
  const inst = m ? m.inst : n.holder ? (st.instances || []).find(x => x.profile === n.holder) : null;
  const q = (st.quarantines || []).find(x => x.node === n.id);
  const nowMs = Date.now();
  // a zone that hosts (llama-server runs there) is Hosting, whatever keeps
  // it from being a worker; down still comes first (core/ui.js hostingOf)
  const ho = hostingOf(st, n);
  if (ho && n.online && !(n.health && n.health.state === 'hung') && !q && !(n.quarantined && n.quarantined !== '0001-01-01T00:00:00Z')) {
    const w = hostingWords(ho);
    const why = n.excluded || a.excluded ? 'not a worker (exclude_nodes)' : a.paused ? 'not accepting models' : '';
    return Object.assign(base, { group: 'use', square: ho.loading ? 'load' : 'use4', label: 'Hosting', rank: 2, title: w.title,
      doing: h('span', { 'data-hosting': '' }, mono(w.models), [w.memory, w.work, why].filter(Boolean).map(t => h('span.mut', ' · ' + t))) });
  }
  if (n.excluded || a.excluded) {
    const at = tms(a.excluded_at);
    return Object.assign(base, { group: 'off', square: 'off', label: 'Off', rank: 4,
      title: 'Excluded in the configuration' + (n.excluded_by || a.excluded_by ? ' (exclude_nodes: ' + (n.excluded_by || a.excluded_by) + ')' : '') + (at ? ', ' + dateTime(at) : ''),
      doing: h('span.mut', 'Switched off' + byWhom(a.excluded_actor)) });
  }
  if (!n.online) {
    const since = tms(n.missing_since);
    const seen = typeof a.last_seen_ago_s === 'number' ? nowMs - a.last_seen_ago_s * 1000 : since;
    return Object.assign(base, { group: 'down', square: 'down', label: 'Offline', rank: 1, mem: null, temp: null,
      doing: h('span.mut', since ? ['Gone for ', h('time', { title: seen ? 'Agent last seen ' + clock(seen) : dateTime(since) }, dur(Math.max(0, (nowMs - since) / 1000)))] : 'Not reporting') });
  }
  if (n.health && n.health.state === 'hung') return Object.assign(base, { group: 'down', square: 'down', label: 'Not answering', rank: 1, doing: h('span.mut', 'The worker stopped answering') });
  if (q || (n.quarantined && n.quarantined !== '0001-01-01T00:00:00Z')) {
    const until = tms(q && q.until) || tms(a.set_aside && a.set_aside.until);
    const reason = (q && q.reason) || (a.set_aside && a.set_aside.reason) || '';
    const msg = (q && q.message) || (a.set_aside && a.set_aside.message) || '';
    return Object.assign(base, { group: 'down', square: 'down', label: 'Set aside', rank: 0, title: msg || null,
      doing: h('span.mut', { title: msg || null }, (ASIDE[reason] || 'Set aside after a failed check') + (until ? ', back at ' : ''), until ? timeAt(until) : null) });
  }
  const paused = !!a.paused;
  if (inst && inst.state === 'starting') {
    const frac = inst.load && inst.load.progress != null ? inst.load.progress : inst.load_progress;
    return Object.assign(base, { group: 'use', square: 'load', label: 'Loading', rank: 2,
      doing: [frac != null ? `${num(frac * 100)}% loaded` : 'Loading', sep, mono(inst.profile)] });
  }
  if (inst || n.holder) {
    const prof = (inst && inst.profile) || n.holder;
    const role = m ? roleShare(m.role, m.share) || null : null;
    return Object.assign(base, { group: 'use', square: 'use4', label: 'In use', rank: 2,
      title: m && m.share > 0 ? 'Its share of the model: the split the load was given' : null,
      doing: [role ? [role, sep] : null, mono(prof), paused ? h('span.mut', ' · not accepting models') : null] });
  }
  if (paused) {
    return Object.assign(base, { group: 'off', square: 'off', label: 'Off', rank: 4, title: a.paused_at ? 'Paused ' + dateTime(tms(a.paused_at)) : null,
      doing: h('span.mut', 'Paused' + (byWhom(a.paused_actor) || ': takes no new model')) });
  }
  const np = notPlaceable(n, agentOf(st, n));
  if (np && !np.paused && np.code !== 'excluded') {
    const down = np.code === 'silent' || np.code === 'agent_unreachable';
    return Object.assign(base, { group: down ? 'down' : 'free', square: down ? 'down' : 'free', label: np.short, rank: down ? 1 : 3, title: np.text, doing: h('span.mut', 'Takes no new model') });
  }
  const freeAt = tms(n.free_at) || (n.settling ? tms(n.settle_until) : null);
  const next = n.claimed_by || a.next || '';
  if (freeAt && freeAt > nowMs) {
    return Object.assign(base, { group: 'free', square: 'free', label: `Free in ${num(Math.ceil((freeAt - nowMs) / 1000))} s`, rank: 3,
      title: 'Settling after an unload until ' + clock(freeAt),
      doing: next ? [h('span.mut', 'Next: '), mono(next)] : h('span.mut', 'Settling after an unload') });
  }
  if (next) return Object.assign(base, { group: 'free', square: 'free', label: 'Free', rank: 3, doing: [h('span.mut', 'Next: '), mono(next)] });
  return Object.assign(base, { group: 'free', square: 'free', label: 'Free', rank: 3, doing: h('span.mut', 'Nothing loaded') });
}

// memOf(n) -> {used, total} in MiB, or null when the machine reports nothing.
function memOf(n) {
  const total = n.total_mib || 0;
  if (!total) return null;
  const free = Math.min(Math.max(0, n.free_mib || 0), total);
  return { used: total - free, total };
}

const PILLS = [['use', 'in use'], ['free', 'free'], ['down', 'down'], ['off', 'off']];
const SORTS = [{ id: 'attention', label: 'needs attention first' }, { id: 'name', label: 'name' }, { id: 'memory', label: 'memory used' }, { id: 'temp', label: 'hottest first' }];
const MEMS = [{ id: '', label: 'any' }, { id: 'low', label: 'under 50% used' }, { id: 'mid', label: '50 to 80% used' }, { id: 'high', label: 'over 80% used' }];
const TEMPS = [{ id: '', label: 'any' }, { id: 'cool', label: 'under 60 °C' }, { id: 'warm', label: '60 to 75 °C' }, { id: 'hot', label: 'over 75 °C' }];
const memBand = m => (!m ? '' : m.used / m.total < 0.5 ? 'low' : m.used / m.total <= 0.8 ? 'mid' : 'high');
const tempBand = t => (t == null ? '' : t < 60 ? 'cool' : t <= 75 ? 'warm' : 'hot');
const SUMMARY_HOURS = 2000; // the most buckets one answer of GET /api/requests/summary has (usage.MaxBuckets)
const ROWS_SHOWN = 6; // the list is 204 px: six rows of 34, then it scrolls

// stripOf(series, z, day) -> the 24 cells of one zone and their words.
const STATE_WORD = { free: 'Free', in_use: 'In use', loading: 'Loading', down: 'Down', off: 'Switched off' };
// inUseWords(cell) -> the hover of an in-use hour, with the shade rule: the
// shade is busy_level, how full the model's slots were during the hour's use
// (in flight over parallel), not how much of the hour was used; so one short
// request on a one-slot model reads darkest.
const SHADE_RULE = "how full the model's slots were during that use, not how much of the hour was used";
function inUseWords(c) {
  const s = c.seconds && c.seconds.in_use > 0 ? c.seconds.in_use : 0;
  return 'In use' + (s ? ` for ${Math.max(1, Math.round(s / 60))} min` : '') + ` · busy ${availLevel(c)} of 4 (${SHADE_RULE})`;
}
function stripOf(series, z, current) {
  const ns = series && (series.nodes || []).find(x => x.id === z.id || x.name === z.name);
  const cells = (ns && ns.cells) || [];
  const out = cells.slice(-24).map(c => {
    const t = tms(c.start);
    const state = availState(c);
    const word = STATE_WORD[state];
    return { cls: availClass(c), title: (t ? bucketTitle(t, 'hour') + ' · ' : '') + (word ? (state === 'in_use' ? inUseWords(c) : word) : 'Nothing known') };
  });
  while (out.length < 24) out.unshift(null);
  const count = {};
  for (const c of cells.slice(-24)) { const k = availState(c); count[k] = (count[k] || 0) + 1; }
  const parts = Object.keys(STATE_WORD).filter(k => count[k]).map(k => `${STATE_WORD[k].toLowerCase()} ${count[k]} h`);
  const span = current ? 'last 24 hours' : 'that day';
  return { cells: out, label: `${z.name}, ${span}: ${parts.length ? parts.join(', ') : 'nothing known'}` };
}

// zonesOf(st, row) -> the view node ids of a request: the machines that
// served it; for a queued one the machines of its model's load, else those
// claimed for it.
export function zonesOf(st, r) {
  const nodes = viewNodes(st);
  const idOf = x => { const n = nodes.find(v => v.id === x.id || (x.name && v.hostname === x.name)); return n ? n.id : null; };
  let ids = (r.nodes || []).map(idOf).filter(Boolean);
  if (!ids.length && r.status === 'queued' && r.profile) {
    const inst = (st.instances || []).find(i => i.profile === r.profile && i.state === 'starting');
    if (inst) ids = (inst.nodes || []).map(x => x.id);
    if (!ids.length) ids = nodes.filter(n => n.claimed_by === r.profile).map(n => n.id);
    if (!ids.length) { const e = (st.queue || []).find(q => q.profile === r.profile); if (e) ids = (e.claim || []).slice(); }
  }
  return ids;
}

// ---------- the view ----------

registerView({
  id: 'overview', title: 'Overview',
  mount(el, route) {
    let r = route;
    let pin; // undefined until the first draw with a running request, then a request id or null
    let hov = null, sum = null, sumErr = '', avail = null, availErr = '', scrollTo = false, dead = false;
    let lastKey = '';
    const layout = () => readLayout();
    const per = () => {
      const oldest = (sum && (sum.oldest_ts || sum.history_begins_at)) || feed.data.historyBeginsAt || 0;
      const now = Date.now();
      return periodOf(rangeOfQuery(r.query, layout().period, now), now, oldest);
    };
    const setQuery = q => navigate('overview', [], Object.assign({}, r.query, q), true);

    // the request rows of the panel: live first, then the newest finished
    const feedParams = p => (p.current && p.period !== 'all' && p.from <= Date.now() ? { from: p.from, limit: 8 } : p.current ? { limit: 8 } : { from: p.from, to: p.to, limit: 8 });
    // the totals follow the requests that end (the feed's ended mark changes), at most every 2 s
    let lastEnded = null;
    const sumSoon = throttle(() => { const p = per(); if (p.current) readSummary(p); }, 2000);
    const feed = requestFeed(feedParams(periodOf(rangeOfQuery(r.query, readLayout().period, Date.now()), Date.now(), 0)), d => {
      if (lastEnded !== null && d.ended !== lastEnded) sumSoon();
      lastEnded = d.ended;
      view.refresh();
    });

    async function readSummary(p) {
      try {
        let s;
        if (p.step === 'hour') s = await api.get('/api/requests/summary', { from: p.from, to: p.to, step: 'hour' });
        else {
          // local days: hours summed into the viewer's days (core/period.js foldLocal), at most 2000 hours an answer
          const parts = [];
          for (let a = p.from; a < p.to; a += SUMMARY_HOURS * 3600000) parts.push(api.get('/api/requests/summary', { from: a, to: Math.min(p.to, a + SUMMARY_HOURS * 3600000), step: 'hour' }));
          s = foldLocal(p.buckets, p.to, await Promise.all(parts));
        }
        if (dead) return;
        sum = s; sumErr = '';
      } catch (e) { if (!dead) sumErr = (e && e.message) || 'the request failed'; }
      view.refresh();
    }
    async function readAvail(p) {
      const q = p.current ? {} : { from: p.stripDay, to: Math.min(Date.now(), addDays(p.stripDay, 1)), step: 'hour' };
      try {
        const s = await api.get('/api/nodes/availability', q);
        if (dead) return;
        avail = s; availErr = '';
      } catch (e) { if (!dead) availErr = (e && e.message) || 'the request failed'; }
      view.refresh();
    }
    // a new period: read again at once
    const sync = () => {
      const p = per();
      const key = p.period + '|' + p.from + '|' + p.to;
      if (key === lastKey) return;
      const first = !lastKey;
      lastKey = key;
      if (!first) { sum = null; avail = null; }
      feed.set(feedParams(p));
      readSummary(p);
      readAvail(p);
    };
    // the strips follow the live status: read again when a zone changes state
    // or a new hour begins (at most every 10 s); no timer of their own
    let zoneSig = '', hourAt = Math.floor(Date.now() / 3600000);
    const availSoon = throttle(() => { if (!document.hidden) readAvail(per()); }, 10000);
    const offStatus = on('status', () => {
      const st = state.status;
      const sig = zoneNodes(st).map(n => [n.id, n.online, n.holder, !!n.quarantined, n.excluded].join(':')).join('|');
      const hour = Math.floor(Date.now() / 3600000);
      if ((zoneSig && sig !== zoneSig) || hour !== hourAt) { availSoon(); if (hour !== hourAt) sumSoon(); }
      zoneSig = sig; hourAt = hour;
    });
    const ticker = every(100, () => tickRuns(el));
    const offTimings = onLiveTimings(() => view.refresh());
    const offDrop = onDropChange(() => view.refresh());

    const pick = id => { pin = pin === id ? null : id; hov = null; scrollTo = !!pin; view.refresh(); };
    const over = id => { hov = id; if (pin && pin !== id) pin = null; scrollTo = true; view.refresh(); };
    const out = () => { hov = null; view.refresh(); };

    // go(q): a new range in the address; the stored default is written as no period
    const go = q => setQuery(Object.assign({ period: '', from: '', to: '', date: '' }, q, { period: q.period === layout().period ? '' : q.period }));
    const pickRange = (p, id) => {
      // Custom starts from the days of the range drawn (a range that holds now gives one that ends today);
      // the rolling ranges and All time never carry a date (each holds its own days), so a range that
      // holds now shows the live requests whatever was looked at before
      if (id === 'custom') go(Object.assign({ period: 'custom' }, customDays(p)));
      else go({ period: SPANS[id] ? SPANS[id].rolling : id });
    };
    function header(p) {
      const now = Date.now();
      const today = ymd(now);
      const oldest = oldestOf();
      const plain = (id, label, title) => h('button', { type: 'button', class: p.control === id ? 'on' : '', 'aria-pressed': p.control === id ? 'true' : 'false', title, 'data-seg': id, onclick: () => pickRange(p, id) }, label);
      const steppers = Object.keys(SPANS).map(span => {
        const s = stepperOf(span, p, now);
        return spanStepper(Object.assign({}, s, {
          // the right arrow (older) stops at the first recorded day (when it is known) once the range reaches it
          olderDisabled: s.on && p.period === span && !!oldest && p.from <= oldest,
          newerDisabled: !s.newer,
          onOlder: () => go(s.older), onNewer: () => { if (s.newer) go(s.newer); }, onPick: () => go({ period: SPANS[span].rolling }) }));
      });
      return h('div.ov-head', { key: 'head' },
        h('div', { class: 'ov-per' + (menuOf(p.control) === 'all' || p.control === 'custom' ? ' nostep' : ''), role: 'group', 'aria-label': 'Period' },
          steppers, plain('all', 'All time', 'Everything recorded, day by day'), plain('custom', 'Custom', 'Pick a from-day and a to-day')),
        // at 700 px and below a menu picks the span; only its stepper is shown (app.css)
        h('select', { class: 'select ov-per-menu', key: 'per-menu', 'aria-label': 'Period', onchange() { pickRange(p, this.value); } },
          MENU.map(o => h('option', { value: o.id, selected: o.id === menuOf(p.control) }, o.label))),
        p.control === 'custom' ? customForm(p, today) : null,
        h('div.acts', button('Customize', () => customize(() => view.refresh())),
          button('View 24-hour report', () => navigate('report'), 'pri')));
    }
    // customForm(p, today): the custom range's two days (local, both included) and Apply; a range that
    // cannot be drawn says why. Kept by morph while it is edited; a new address draws it anew.
    function customForm(p, today) {
      const fi = h('input.input', { type: 'date', name: 'from', value: p.cFrom || '', max: today, 'aria-label': 'From day (included)' });
      const ti = h('input.input', { type: 'date', name: 'to', value: p.cTo || '', max: today, 'aria-label': 'To day (included)' });
      const msg = h('span.err', { role: 'alert' }, p.error ? `That range cannot be drawn: ${p.error} Showing the last 24 hours.` : '');
      const apply = e => {
        if (e && e.preventDefault) e.preventDefault();
        const why = customError(fi.value, ti.value, Date.now());
        if (why) { msg.textContent = why; return; }
        go({ period: 'custom', from: fi.value, to: ti.value });
      };
      return h('form.ov-custom', { key: 'custom|' + p.cFrom + '|' + p.cTo + '|' + p.error, 'data-keep': '', 'aria-label': 'Custom range', onsubmit: apply },
        h('label', h('span', 'From'), fi), h('label', h('span', 'To'), ti),
        h('button', { class: 'btn sm', type: 'submit', 'data-act': 'apply', onclick: apply }, 'Apply'), msg);
    }
    const oldestOf = () => (sum && (sum.oldest_ts || sum.history_begins_at)) || 0;

    // the quiet lines under the header: an address that cannot be drawn, the store is off, the feed is stale
    function notes(p) {
      const out_ = [];
      const off = (sum && sum.on === false) || feed.data.on === false;
      // an address that names no range (a bad date, a day not begun); Custom's form says its own
      if (p.error && p.control !== 'custom') out_.push(h('div.ov-note.warn', { key: 'range', role: 'status' }, `That address cannot be drawn: ${p.error} Showing the last 24 hours.`));
      // (no "history begins" line: the owner does not want it shown; the first record still stops the right arrows)
      if (off) out_.push(h('div.ov-note.warn', { key: 'off', role: 'status' }, 'The request log is off on this scheduler: requests are not recorded, so the totals and past requests are empty. Live requests still show.'));
      if (feed.data.error) out_.push(h('div.ov-note.warn', { key: 'stale', role: 'status' }, `The requests could not be read (${feed.data.error}).` + (feed.data.at ? ` Last updated ${clock(feed.data.at)}.` : '')));
      if (sumErr) out_.push(h('div.ov-note.warn', { key: 'sumerr' }, `The totals could not be read (${sumErr}).`));
      if (availErr) out_.push(h('div.ov-note.warn', { key: 'avaerr' }, `The availability could not be read (${availErr}).`));
      return out_;
    }

    function tokensPanel(p, solo) {
      const series = (sum && sum.series) || [];
      const byT = new Map(series.map(b => [b.t, b]));
      const nowMs = Date.now();
      const buckets = p.buckets.map((t, i) => {
        const b = byT.get(t) || null;
        const future = t > nowMs;
        return { in: b ? b.tokens_in : 0, out: b ? b.tokens_out : 0, label: p.labels[i],
          title: future ? null : `${p.titles[i]} · ${num(b ? b.tokens_in : 0)} in · ${num(b ? b.tokens_out : 0)} out` + (b && b.requests ? ` · ${num(b.requests)} requests` : '') };
      });
      const peak = (key, word) => {
        let best = null;
        buckets.forEach((b, i) => { if (b[key] > 0 && (!best || b[key] > best.v)) best = { v: b[key], i }; });
        return best ? `Tokens ${word} ${p.unit}, ${p.label.replace(' · ', ', ')}, peaking at ${num(best.v)} at ${p.titles[best.i].split('–')[0]}` : `Tokens ${word} ${p.unit}: none`;
      };
      const t = sum && sum.totals;
      const off = sum && sum.on === false;
      const empty = !sum ? (sumErr ? 'The totals could not be read.' : 'Reading the totals…') : off ? 'The request log is off.' : !t.requests ? 'No requests ' + p.words + '.' : null;
      return h('section', { key: 'tokens', class: 'panel ov-tok' + (solo ? ' solo' : ''), 'aria-label': 'Tokens' },
        h('div.wh', h('h2', 'Tokens'), tokensLegend(p.unit)),
        tokensChart({ tin: t ? t.tokens_in : null, tout: t ? t.tokens_out : null, buckets, ariaIn: peak('in', 'in'), ariaOut: peak('out', 'out'), empty }));
    }

    function requestsPanel(p, st, solo) {
      const rows = feed.data.rows || [];
      const t = sum && sum.totals;
      const lv = (sum && sum.live) || {};
      const total = t ? (t.requests || 0) + (p.current ? (lv.queued || 0) + (lv.running || 0) : 0) : null;
      const allLink = h('a', { href: href('requests', [], p.period === 'day' && p.current ? {} : { from: p.from, to: p.to }), 'data-all': '' }, total == null ? 'All' : 'All ' + num(total));
      // the pin starts on the first running request, as drawn
      if (pin === undefined) { const run = rows.find(x => x.status === 'running'); if (run) pin = String(run.id); }
      if (pin && !rows.some(x => String(x.id) === pin)) pin = null;
      const body = feed.data.loading && !rows.length ? skeleton(5)
        : runsTable({ rows, now: Date.now(), liveTimings: liveTimings(), pin: pin || null, onPick: pick, onOver: over, onOut: out,
          zonesTitle: x => { if ((x.nodes || []).length) return 'Show its zones: ' + runMachines(x.nodes); const ids = st ? zonesOf(st, x) : []; return ids.length ? 'Show its zones: ' + ids.map(id => nameOf(st, id)).join(', ') : 'No zone is known for it'; },
          empty: [h('b', 'No requests ' + p.words), feed.data.on === false ? 'The request log is off on this scheduler.' : 'Requests sent to the scheduler appear here as they arrive.'] });
      return h('section', { key: 'requests', class: 'panel ov-req' + (solo ? ' solo' : ''), 'aria-label': 'Requests' },
        h('div.wh', h('h2', 'Requests'), runLegend(allLink)),
        h('div.runs-box', body));
    }

    function zonesPanel(p, st) {
      if (!st) return h('section.panel.ov-zones', { key: 'zones', 'aria-label': 'Zones' }, h('div.zp-head', h('h2.sr', 'Zones')), skeleton(4));
      const all = zoneNodes(st).map((n, i) => zoneOf(st, n, i));
      const count = g => all.filter(z => z.group === g).length;
      const show = PILLS.some(([g]) => g === r.query.show) ? r.query.show : '';
      const sort = SORTS.some(s => s.id === r.query.sort) ? r.query.sort : 'attention';
      const chipsKnown = [...new Set(all.map(z => z.chip).filter(Boolean))].sort();
      const chip = chipsKnown.includes(r.query.chip) ? r.query.chip : '';
      const memF = MEMS.some(x => x.id === r.query.mem) ? r.query.mem : '';
      const tempF = TEMPS.some(x => x.id === r.query.temp) ? r.query.temp : '';
      let rows = all.filter(z => (!show || z.group === show) && (!chip || z.chip === chip) && (!memF || memBand(z.mem) === memF) && (!tempF || tempBand(z.temp) === tempF));
      const byName = (a, b) => String(a.name).localeCompare(String(b.name), undefined, { numeric: true });
      const cmp = {
        attention: (a, b) => a.rank - b.rank || a.idx - b.idx,
        name: byName,
        memory: (a, b) => ((b.mem ? b.mem.used / b.mem.total : -1) - (a.mem ? a.mem.used / a.mem.total : -1)) || byName(a, b),
        temp: (a, b) => ((b.temp ?? -999) - (a.temp ?? -999)) || byName(a, b),
      }[sort];
      rows = rows.slice().sort(cmp);
      // the highlight of the pinned or hovered request
      const act = hov || pin || null;
      const actRow = act ? (feed.data.rows || []).find(x => String(x.id) === act) : null;
      const ids = actRow ? zonesOf(st, actRow) : [];
      const hi = groupClass(ids, rows.map(z => z.id));
      const dim = ids.length > 0;
      const fs = (label, opts, cur, key) => dropButton(label, opts, cur, v => setQuery({ [key]: v === opts[0].id ? '' : v }), 'ov-' + key);
      const head = h('div.zp-head', { key: 'zhead' },
        h('div', h('h2.sr', 'Zones'),
          chips([{ id: '', label: 'ALL ZONES', cls: 'all' }].concat(PILLS.map(([g, w]) => ({ id: g, label: `${num(count(g))} ${w}` }))), show, id => setQuery({ show: id }), 'Show')),
        h('div', fs('Sort', SORTS, sort, 'sort'), fs('Chip', [{ id: '', label: 'any' }].concat(chipsKnown.map(c => ({ id: c, label: c }))), chip, 'chip'),
          fs('Memory', MEMS, memF, 'mem'), fs('Temperature', TEMPS, tempF, 'temp')));
      const dayEnd = !p.current;
      const axis = h('div.zr.axr', { key: 'axis' },
        h('span.lbl', 'Status'), h('span.lbl', 'Zone'), h('span.lbl', 'Doing'), h('span.lbl.r', 'Memory'), h('span.lbl.r', 'Temp'),
        h('span.lbl.strip-h', h('span', dayEnd ? shortDay(p.stripDay) + ' 00:00' : '24 h ago'),
          h('span', 'Availability, hour by hour'), h('span', dayEnd ? '24:00' : 'now')));
      const list = rows.map(z => {
        const s = stripOf(avail, z, p.current);
        const off = z.group === 'off';
        return h('div', { key: 'z-' + z.id, 'data-zone': z.id, class: 'zr' + (hi[z.id] ? ' ' + hi[z.id] : '') + (off ? ' isoff' : '') },
          h('span', zoneStatus(z.square, z.label, z.title)),
          h('span', h('span.zname', z.name), z.chip ? h('span.mut', ' | ' + z.chip) : null),
          h('span', z.doing),
          h('span', { class: 'mono r' + (off || !z.mem ? ' mut' : '') }, z.mem ? `${gbNum(z.mem.used)} / ${gb(z.mem.total)}` : DASH),
          h('span', { class: 'mono r' + (off || z.temp == null ? ' mut' : '') }, z.temp == null ? DASH : `${num(z.temp)} °C`),
          availStrip(s.cells, s.label));
      });
      const shown = Math.min(ROWS_SHOWN, rows.length);
      const filtered = show || chip || memF || tempF;
      return h('section.panel.ov-zones', { key: 'zones', 'aria-label': 'Zones' }, head,
        h('div.zp-body', h('div.zp-grid', axis,
          h('div', { class: 'zsc' + (dim ? ' dim' : ''), key: 'zsc' },
            list.length ? list : h('div.zempty', all.length ? 'No zone matches these filters.' : 'No zones are known yet. Machines join through their agent.')))),
        colourKey(`Showing ${num(shown)} of ${num(rows.length)}` + (rows.length > shown ? ' · scroll for more' : '') + (filtered && rows.length !== all.length ? ` (${num(all.length)} in all)` : '')));
    }

    // the Model column names runs from the catalog (runModel)
    const offCat = onCatalog(() => view.refresh());
    needCatalog({ live: false }); // names only: no live plans
    const view = liveView(el, () => {
      const st = state.status;
      const p = per();
      const l = layout();
      const vis = l.order.filter(k => !l.hidden.includes(k));
      const parts = [];
      for (let i = 0; i < vis.length; i++) {
        const k = vis[i];
        if (k === 'zones') { parts.push(zonesPanel(p, st)); continue; }
        // Tokens and Requests share a row when they follow each other, as drawn
        const nx = vis[i + 1];
        if (nx && nx !== 'zones') {
          parts.push(h('div.ov-row', { key: 'row-' + k }, [k, nx].map(x => (x === 'tokens' ? tokensPanel(p, false) : requestsPanel(p, st, false)))));
          i++;
        } else parts.push(h('div.ov-row', { key: 'row-' + k }, k === 'tokens' ? tokensPanel(p, true) : requestsPanel(p, st, true)));
      }
      return h('div.ov', header(p), notes(p), parts);
    }, ['status', 'tick', 'conn']);

    // after a draw: the first highlighted zone, scrolled into view inside its list (Q6)
    const afterDraw = () => {
      if (!scrollTo) return;
      scrollTo = false;
      const box = el.querySelector('.zsc');
      const first = box && box.querySelector('.zr.hi');
      if (!box || !first) return;
      const top = first.offsetTop - box.offsetTop;
      if (top < box.scrollTop || top + first.offsetHeight > box.scrollTop + box.clientHeight) box.scrollTop = Math.max(0, top);
    };
    const refresh = view.refresh;
    view.refresh = () => { refresh(); queueMicrotask(() => queueMicrotask(afterDraw)); };

    sync();
    return {
      update(nr) { r = nr; sync(); view.refresh(); },
      unmount() { dead = true; offCat(); feed.stop(); offStatus(); offTimings(); sumSoon.cancel(); availSoon.cancel(); ticker(); offDrop(); view.unmount(); },
    };
  },
});

// throttle(fn, ms) -> run(): fn at once, then at most once every ms (a call
// in between runs once at the end of the wait); run.cancel() drops it.
function throttle(fn, ms) {
  let last = 0, t = 0;
  const run = () => {
    const wait = last + ms - Date.now();
    if (wait <= 0) { last = Date.now(); fn(); return; }
    if (!t) t = setTimeout(() => { t = 0; last = Date.now(); fn(); }, wait);
  };
  run.cancel = () => { clearTimeout(t); t = 0; };
  return run;
}

function nameOf(st, id) { const n = viewNodes(st).find(x => x.id === id); return n ? n.hostname || n.id : id; }
