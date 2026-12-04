// Benchmarks settings group extras:
//   - what the retention setting would trim now (GET /api/bench/removals/preview)
//   - the log of what it has trimmed (GET /api/bench/removals)
//   - the preview and the log are read-only: this module writes nothing.

import { h } from '../core/dom.js';
import { table, empty, banner, skeleton } from '../core/ui.js';
import { ago, plural, gb, num } from '../core/format.js';

const BASE = '/api/bench';

export function benchState() {
  return {
    prev: { days: null, got: null, err: '' },
    rem: { asked: false, got: null, err: '' },
    names: { asked: false, list: null, err: '' },
  };
}

// benchExtras(st, days, refresh) -> [preview, removals]
export function benchExtras(st, days, refresh) {
  // ---- preview ----
  if (!st.prev.asked || days !== st.prev.days) {
    st.prev.asked = true;
    st.prev.days = days;
    st.prev.got = null;
    st.prev.err = '';
    if (days > 0) {
      fetch(BASE + '/removals/preview?days=' + encodeURIComponent(days), { credentials: 'same-origin' })
        .then(r => r.ok ? r.json().catch(() => null) : r.json().catch(() => ({})))
        .then(body => {
          if (body && body.would_trim !== undefined) { st.prev.got = body; } else { st.prev.err = 'bad'; }
          refresh();
        })
        .catch(e => { st.prev.err = e.message; refresh(); });
    }
  }

  // ---- removals log ----
  if (!st.rem.asked) {
    st.rem.asked = true;
    st.rem.got = null;
    st.rem.err = '';
    fetch(BASE + '/removals?limit=50', { credentials: 'same-origin' })
      .then(r => r.ok ? r.json().catch(() => null) : r.json().catch(() => ({})))
      .then(body => {
        if (body && Array.isArray(body.removals)) { st.rem.got = body.removals; } else { st.rem.err = 'bad'; }
        refresh();
      })
      .catch(e => { st.rem.err = e.message; refresh(); });
  }

  const preview = _renderPreview(st, days);
  const removals = _renderRemovals(st);
  return [preview, removals];
}

// ---- preview: what the retention setting would trim now ----

function _renderPreview(st, days) {
  // days == 0: retention is off
  if (days === 0) {
    return h('section.setp-extra', { 'data-extra': 'trim' },
      h('h3.setp-sub', 'What retention would trim now'),
      h('p', { 'data-trim-off': '' }, 'Retention is off (0 days): nothing is trimmed.'));
  }

  // not read yet → skeleton
  if (!st.prev.asked || st.prev.got === null) {
    return h('section.setp-extra', { 'data-extra': 'trim' },
      h('h3.setp-sub', 'What retention would trim now'),
      skeleton(2));
  }

  // error
  if (st.prev.err) {
    return h('section.setp-extra', { 'data-extra': 'trim' },
      h('h3.setp-sub', 'What retention would trim now'),
      banner('err', ['The preview could not be read: ', st.prev.err]));
  }

  const body = st.prev.got;
  const count = body.count;
  const would_trim = body.would_trim || [];

  // no runs
  if (count === 0) {
    return h('section.setp-extra', { 'data-extra': 'trim' },
      h('h3.setp-sub', 'What retention would trim now'),
      empty('Nothing would be trimmed', 'No finished, unpinned run is older than ' + plural(days, 'day') + '.'));
  }

  // runs found
  let countText;
  if (count >= 500) {
    countText = 'At least 500 runs';
  } else {
    countText = plural(count, 'run');
  }
  countText += ' would be trimmed now (finished more than ' + plural(days, 'day') + ' ago, not pinned): their requests and transcripts go; the runs, their steps and their measurements stay.';

  return h('section.setp-extra', { 'data-extra': 'trim' },
    h('h3.setp-sub', 'What retention would trim now'),
    h('p', { 'data-trim-count': String(count) }, countText),
    table({
      columns: [
        { label: 'Run', render: r => (r.name || r.id) },
        { label: 'Kind', render: r => (r.kind === 'benchmark' ? 'Benchmark' : 'Group') },
        { label: 'Finished', render: r => ago(r.finished_at) },
      ],
      rows: would_trim,
      key: r => r.id,
    }));
}

// ---- removals log: what it has trimmed ----

function _renderRemovals(st) {
  if (st.rem.err) {
    return h('section.setp-extra', { 'data-extra': 'removals' },
      h('h3.setp-sub', 'Trimmed so far'),
      banner('err', ['The log of trimmed runs could not be read: ', st.rem.err]));
  }

  if (!st.rem.asked || !st.rem.got) {
    return h('section.setp-extra', { 'data-extra': 'removals' },
      h('h3.setp-sub', 'Trimmed so far'),
      skeleton(2));
  }

  const rows = st.rem.got;

  if (!rows.length) {
    return h('section.setp-extra', { 'data-extra': 'removals' },
      h('h3.setp-sub', 'Trimmed so far'),
      empty('Nothing was trimmed yet', 'A trimmed run is listed here with when, why and what it kept.'));
  }

  return h('section.setp-extra', { 'data-extra': 'removals' },
    h('h3.setp-sub', 'Trimmed so far'),
    table({
      columns: [
        { label: 'Run', render: r => (r.name || r.run_id) },
        { label: 'Trimmed', render: r => ago(r.removed_at) },
        { label: 'Why', render: r => r.reason },
        { label: 'By', render: r => r.actor },
        { label: 'Kept', render: r => plural(r.steps, 'step') + ', ' + plural(r.measurements, 'measurement') },
        { label: 'Files freed', render: r => h('span.r', gb(r.file_bytes / 1048576)) },
      ],
      rows,
      key: r => r.id,
    }));
}
