// Benchmarks · Compare two runs side by side (board Bench-Compare,
// #/benchmarks/runs/compare/<a>/<b>): draws GET /api/bench/compare?a=<a>&b=<b>
// as the environment (table.cmp-tbl, same or differs), one card per benchmark
// use (each figure in run A, run B and the difference), and the uses that are
// only in one run.

import { h } from '../../core/dom.js';
import { href } from '../../core/router.js';
import * as api from '../../core/api.js';
import { empty, skeleton, banner, backLink, pageHead } from '../../core/ui.js';
import { num, mib, gb, dur, DASH } from '../../core/format.js';

const V = {
  load_s: 'Load time', load_bytes: 'Bytes sent', load_mb_s: 'Load rate',
  memory_mib: 'Memory', node_bytes: 'Bytes received', node_memory_mib: 'Memory on the zone',
  lowest_available_load_mib: 'Lowest free memory while loading', lowest_available_mib: 'Lowest free memory',
  ttft_ms: 'First token', decode_tps: 'Generation', prefill_tps: 'Prompt',
  wall_ms: 'Total time', prompt_tokens: 'Prompt tokens', reused_tokens: 'Reused tokens',
  completion_tokens: 'Tokens generated', held_s: 'Held', concurrent_wall_s: 'All answers',
  wait_ms: 'Wait', errors: 'Errors', unload_s: 'Unload',
};
// The key words for the env table (scheduler_version → "Release", …).
const ENV_W = {
  scheduler_version: 'Release', config_revision: 'Config revision',
  llama_binary: 'llama-server build', workers: 'Workers',
};
const PHASE_W = { step: 'Whole step' };

function envKeyWord(e) {
  const raw = e.key || '';
  // rpc_server_version <node> → "rpc-server on <node>"
  const m = /^rpc_server_version (.+)$/.exec(raw);
  if (m) return 'rpc-server on ' + m[1];
  return ENV_W[raw] || raw.replace(/_/g, ' ');
}
function phaseWord(ph) {
  return PHASE_W[ph] || (ph ? ph.charAt(0).toUpperCase() + ph.slice(1).replace(/_/g, ' ') : 'Whole step');
}
function metricWord(m) { return V[m] || m.replace(/_/g, ' '); }

// unicode minus for positive signs
const MINUS = '\u2212';
function fmt(v, unit) {
  if (v == null) return 'not measured';
  const n = num(v, unit === 'ms' ? 0 : 1);
  const s = n.replace('-', MINUS);
  // prepend + for positive values in diff column
  const show = v > 0 ? '+' + s : s;
  if (unit === 's') return show + ' s';
  if (unit === 'tok/s') return show + ' tok/s';
  if (unit === 'ms') return show + ' ms';
  if (unit === 'MiB') return gb(v);
  if (unit === 'MiB' || unit === 'mib') return gb(v);
  if (unit === 'B' || unit === 'bytes') return show + ' B';
  if (unit === 'tok') return show + ' tokens';
  return show + ' ' + unit;
}
function fmtV(v, unit) {
  return fmt(v, unit);
}

function pctText(v) {
  if (v == null) return DASH;
  const s = Math.abs(v) < 10 ? num(Math.abs(v), 1) : num(Math.abs(v), 0);
  return (v > 0 ? '+' : v < 0 ? '−' : '') + s + '%';
}

// compareData() -> { key: '', got: null, err: '', status: 0 }
export function compareData() {
  return { key: '', got: null, err: '', status: 0 };
}

// loadCompare(cd, a, b): reads once per pair (key a + '/' + b) with
// api.get('/api/bench/compare', { a, b }); keeps e.message and e.status on
// error; returns true when it read.
export async function loadCompare(cd, a, b) {
  const key = String(a) + '/' + String(b);
  if (cd.key === key) return false;
  cd.key = key;
  try {
    const r = await api.get('/api/bench/compare', { a, b });
    if (cd.key !== key) return false;
    cd.got = r; cd.err = ''; cd.status = 0;
  } catch (e) {
    cd.err = e.message || String(e);
    cd.status = e.status || 0;
    cd.got = null;
  }
  return true;
}

// comparePage(cd, a, b) -> the page's nodes
export function comparePage(cd, a, b) {
  const la = 'Run ' + a, lb = 'Run ' + b;

  // error 404
  if (cd.status === 404) {
    return [
      backLink('Runs', href('benchmarks', ['runs'])),
      pageHead(la + ' and ' + lb.toLowerCase()),
      h('section.card', empty('There is no such run', 'One of the two runs may have been removed.')),
    ];
  }
  // general error
  if (cd.err) {
    return [
      backLink('Runs', href('benchmarks', ['runs'])),
      pageHead(la + ' and ' + lb.toLowerCase()),
      h('section.card', banner('err', ['The runs could not be compared: ', cd.err])),
    ];
  }
  // not read yet
  if (cd.got == null) {
    return [
      backLink('Runs', href('benchmarks', ['runs'])),
      pageHead(la + ' and ' + lb.toLowerCase()),
      h('section.card', skeleton(6)),
    ];
  }

  const d = cd.got;
  const envs = d.env || [];
  const rows = d.rows || [];
  const onlyA = d.only_a || [];
  const onlyB = d.only_b || [];

  // -- Environment card --
  const diffN = envs.filter(e => e.a != null && e.b != null && String(e.a) !== String(e.b)).length;
  const envHead = ['' , la, lb];
  const envRows = envs.map(e => {
    const aVal = e.a != null ? e.a : DASH;
    const bVal = e.b != null ? e.b : DASH;
    const same_ = !(e.a != null && e.b != null && String(e.a) !== String(e.b));
    return h('tr', { key: e.key, 'data-key': e.key, 'data-diff': same_ ? 'same' : 'diff' },
      h('td', envKeyWord(e)),
      h('td', { 'data-who': la }, aVal),
      h('td', { 'data-who': lb }, bVal));
  });
  const envCount = diffN === 1 ? '1 fact differs' : (diffN ? diffN + ' facts differ' : 'The environment is the same');
  const envCard = h('section.card', { 'aria-label': 'Environment' },
    h('div.ch', h('h2', 'Environment'), h('span.grow')),
    h('span.mut', { 'data-diff-count': String(diffN) }, envCount),
    h('table.tbl.cmp-tbl', { 'data-compare': 'env' },
      h('thead', h('tr', h('th', ''), h('th', { scope: 'col' }, la), h('th', { scope: 'col' }, lb))),
      h('tbody', envRows)));

  // -- Group consecutive rows by (use, profile, node_count) --
  const groups = [];
  let cur = null;
  for (const r of rows) {
    const k = r.use + '/' + r.profile + '/' + (r.node_count ?? '');
    if (!cur || cur.key !== k) { cur = { key: k, use: r.use, profile: r.profile, node_count: r.node_count, rows: [] }; groups.push(cur); }
    cur.rows.push(r);
  }

  // -- Use cards --
  const useCards = groups.map(g => {
    const profile = g.profile || '';
    const zones = g.node_count != null ? (g.node_count === 1 ? '1 zone' : num(g.node_count) + ' zones') : '';
    const sub = profile + (zones ? ' · ' + zones : '');
    const h2 = h('h2', g.use);
    const subSpan = sub ? h('span.mut', ' · ' + sub) : null;

    const headRow = ['Figure', la, lb, 'Difference'];

    const bodyRows = g.rows.map(r => {
      const ph = r.phase || '';
      const phW = phaseWord(ph);
      const mW = metricWord(r.metric);
      const label = phW + ' · ' + mW;
      const node_ = r.node || '';
      const nodePart = node_ ? h('span.mut', ' on ' + node_) : null;

      const aV = r.a != null ? fmtV(r.a, r.unit) : DASH;
      const bV = r.b != null ? fmtV(r.b, r.unit) : DASH;
      let diffV = 'not measured', pctV = '';
      if (r.diff != null && r.pct != null) {
        diffV = fmtV(r.diff, r.unit);
        pctV = pctText(r.pct);
      } else {
        diffV = 'not measured';
        pctV = '';
      }

      const cells = [
        h('td', label, nodePart),
        h('td', { 'data-who': la, 'data-side': 'a' }, aV),
        h('td', { 'data-who': lb, 'data-side': 'b' }, bV),
        h('td', { 'data-who': 'Difference', 'data-side': 'diff' }, diffV, pctV ? [' (' + pctV + ')'] : null),
      ];

      return h('tr', { key: r.metric + '-' + (r.phase_idx ?? ''), 'data-metric': r.metric, 'data-phase': ph, ...(node_ ? { 'data-node': node_ } : {}) }, cells);
    });

    return h('section.card', { 'data-use': g.use },
      h2, subSpan,
      h('table.tbl.cmp-tbl', { 'data-compare': 'use' },
        h('thead', h('tr', headRow.map(t => h('th', { scope: 'col' }, t)))),
        h('tbody', bodyRows)));
  });

  // -- Only-in-one-run section --
  const oneSideRows = [];
  for (const o of onlyA) {
    const prof = o.profile || '';
    const zn = o.node_count != null ? (o.node_count === 1 ? '1 zone' : num(o.node_count) + ' zones') : '';
    oneSideRows.push(h('div.bl', { 'data-only': 'a', 'data-use': o.use },
      o.use + ' · ' + prof + (zn ? ' · ' + zn : null),
      'only in run ' + a));
  }
  for (const o of onlyB) {
    const prof = o.profile || '';
    const zn = o.node_count != null ? (o.node_count === 1 ? '1 zone' : num(o.node_count) + ' zones') : '';
    oneSideRows.push(h('div.bl', { 'data-only': 'b', 'data-use': o.use },
      o.use + ' · ' + prof + (zn ? ' · ' + zn : null),
      'only in run ' + b));
  }
  const oneSideCard = oneSideRows.length ? h('section.card', { 'aria-label': 'Only in one run' },
    h('h2', 'Only in one run'), oneSideRows) : null;

  // -- Nothing to compare --
  if (!groups.length && !oneSideCard) {
    return [
      backLink('Runs', href('benchmarks', ['runs'])),
      pageHead(la + ' and ' + lb.toLowerCase()),
      envCard, h('section.card', empty('Nothing to compare', '')),
    ];
  }

  return [
    backLink('Runs', href('benchmarks', ['runs'])),
    pageHead(la + ' and ' + lb.toLowerCase()),
    envCard,
    ...useCards,
    oneSideCard,
  ];
}
