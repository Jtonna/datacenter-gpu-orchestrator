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
    names: { asked: false, groups: null, benchmarks: null, err: '' },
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

// ---- Not startable picker ----

/**
 * notStartablePicker(st, value, onChange, refresh, key, label)
 * Renders a checkbox list of benchmark/group names for the bench_not_startable
 * setting. Reads GET /api/bench/groups and GET /api/bench/benchmarks once per
 * visit, then draws checkboxes in groups-first order.
 */
export function notStartablePicker(st, value, onChange, refresh, key, label) {
  const chosen = new Set(Array.isArray(value) ? value : []);

  // Ensure GET /api/bench/groups
  if (!st.names.asked || !st.names.groups) {
    st.names.asked = true;
    st.names.groups = null;
    st.names.benchmarks = null;
    st.names.err = '';
    fetch(BASE + '/groups', { credentials: 'same-origin' })
      .then(r => r.ok ? r.json().catch(() => null) : r.json().catch(() => ({})))
      .then(body => {
        if (body && Array.isArray(body.groups)) {
          st.names.groups = body.groups;
        } else if (body && Array.isArray(body.suites)) {
          // older servers: suites
          st.names.groups = body.suites;
        }
        // fetch benchmarks in parallel after groups resolve
        if (!st.names.benchmarks) {
          fetch(BASE + '/benchmarks', { credentials: 'same-origin' })
            .then(r => r.ok ? r.json().catch(() => null) : r.json().catch(() => ({})))
            .then(body => {
              if (body && Array.isArray(body.benchmarks)) {
                st.names.benchmarks = body.benchmarks;
              }
              refresh();
            })
            .catch(e => { st.names.err = e.message; refresh(); });
        }
        refresh();
      })
      .catch(e => { st.names.err = e.message; refresh(); });
  } else if (!st.names.benchmarks) {
    // groups resolved but not benchmarks yet
    st.names.benchmarks = null;
    fetch(BASE + '/benchmarks', { credentials: 'same-origin' })
      .then(r => r.ok ? r.json().catch(() => null) : r.json().catch(() => ({})))
      .then(body => {
        if (body && Array.isArray(body.benchmarks)) {
          st.names.benchmarks = body.benchmarks;
        }
        refresh();
      })
      .catch(e => { st.names.err = e.message; refresh(); });
  }

  const groups = st.names.groups || [];
  const benchmarks = st.names.benchmarks || [];
  const groupIds = new Set(groups.map(g => g.id));
  const benchIds = new Set(benchmarks.map(b => b.id));

  // Build the list: groups, then benchmarks, then any value id that is in neither
  const list = [];
  for (const g of groups) {
    list.push({ id: g.id, name: g.name, type: 'group' });
  }
  for (const b of benchmarks) {
    list.push({ id: b.id, name: b.name, type: 'benchmark' });
  }
  // any id in value that doesn't exist yet
  const seen = new Set([...groupIds, ...benchIds]);
  for (const id of value) {
    if (!seen.has(id)) {
      list.push({ id: id, name: id, type: 'notfound' });
      seen.add(id);
    }
  }

  // Skeleton while loading
  if (!st.names.groups && !st.names.benchmarks) {
    return h('div.setp-checks', { 'data-pick-list': '', role: 'group', 'aria-label': label, key: key },
      skeleton(2));
  }

  // Error
  if (st.names.err) {
    const message = st.names.err;
    return h('div.setp-checks', { 'data-pick-list': '', role: 'group', 'aria-label': label, key: key },
      banner('err', ['The benchmarks could not be read: ', message]));
  }

  // No groups and no benchmarks
  if (groups.length === 0 && benchmarks.length === 0) {
    return h('div.setp-checks', { 'data-pick-list': '', role: 'group', 'aria-label': label, key: key },
      h('p.mut', 'There is no benchmark or group yet.'));
  }

  // Draw checkboxes
  const items = list.map(entry => {
    const isChecked = chosen.has(entry.id);
    let mutSpan;
    if (entry.type === 'group') {
      mutSpan = h('span.mut', ' · group · ', h('span.mono', entry.id));
    } else if (entry.type === 'benchmark') {
      mutSpan = h('span.mut', ' · benchmark · ', h('span.mono', entry.id));
    } else {
      mutSpan = h('span.mut', ' · not found');
    }
    return h('label.check',
      h('input.cb', { type: 'checkbox', 'data-id': entry.id, checked: isChecked, 'aria-label': entry.name,
        onclick(e) {
          if (chosen.has(entry.id)) {
            chosen.delete(entry.id);
          } else {
            chosen.add(entry.id);
          }
          const result = [];
          for (const e2 of list) {
            if (chosen.has(e2.id)) result.push(e2.id);
          }
          onChange(result);
        } }),
      h('span', entry.name),
      mutSpan);
  });

  return h('div.setp-checks', { 'data-pick-list': '', role: 'group', 'aria-label': label, key: key }, items);
}
