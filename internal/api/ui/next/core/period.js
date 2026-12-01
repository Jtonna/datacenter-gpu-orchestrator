// The ranges of the Overview in the viewer's local time: where one starts and
// ends, its step, the words that name it, the labels of its chart axis, how
// the address names it, and the three steppers of the period control (the
// owner, 1 Dec: "a changing button that says Last 24 hours and has a forward
// and back arrow ... to change to yesterday, the day before etc"). Design
// notes: docs/design/overview-ranges.md. No DOM.
//
// Ranges (?period=):
//   24h, 7d, 30d   the last 24 hours / 7 days / 30 days, ending now (rolling)
//   day            ?date=YYYY-MM-DD: one local day
//   week           ?date=YYYY-MM-DD: a calendar week, Monday to Sunday (the
//                  date is its Monday; any day of the week is read as its week)
//   month          ?date=YYYY-MM: a calendar month (YYYY-MM-DD is read as its month)
//   all            All time
//   custom         ?from=YYYY-MM-DD&to=YYYY-MM-DD: local days, inclusive
// Older links: today, yesterday and build 97's d2 .. d6 are a dated day.
//
// The control: three steppers (day, week, month), All time, Custom. A
// stepper's label picks its rolling range, the start on the left; its right
// arrow steps from there into the past (Today, Yesterday, older days; This
// week, Last week, older weeks; this month by name, older months), its left
// arrow back toward the rolling range, where it stops.

const WD = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'];
const MON = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
const MONTH = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December'];
const H = 3600000;

const ROLLING = { '24h': { hours: 24, name: 'Last 24 hours', words: 'in the last 24 hours', title: 'The last 24 hours, hour by hour, up to now' },
  '7d': { hours: 7 * 24, name: 'Last 7 days', words: 'in the last 7 days', title: 'The last 7 days, day by day, up to now' },
  '30d': { hours: 30 * 24, name: 'Last 30 days', words: 'in the last 30 days', title: 'The last 30 days, day by day, up to now' } };
// SPANS: the three steppers, each with its rolling range and its calendar unit
export const SPANS = { day: { rolling: '24h', unit: 'day', menu: 'Day' }, week: { rolling: '7d', unit: 'week', menu: 'Week' }, month: { rolling: '30d', unit: 'month', menu: 'Month' } };
const SPAN_OF = { '24h': 'day', '7d': 'week', '30d': 'month', day: 'day', week: 'week', month: 'month' };
// spanOf(id) -> the stepper a range belongs to ('day' | 'week' | 'month'), or null
export const spanOf = id => SPAN_OF[id] || null;
// days back of the old named-day links: today, yesterday, build 97's d2 .. d6
const BACK = { today: 0, yesterday: 1, d2: 2, d3: 3, d4: 4, d5: 5, d6: 6 };
export const RANGES = ['24h', '7d', '30d', 'day', 'week', 'month', 'all', 'custom'];
export const isRange = id => RANGES.includes(id);
export const DEFAULT_RANGE = '24h';
// the longest custom range, in days (366 days of hours is five summary answers)
export const MAX_CUSTOM_DAYS = 366;
// MENU: the period menu of a narrow screen (a span, then its stepper below)
export const MENU = [{ id: 'day', label: 'Day' }, { id: 'week', label: 'Week' }, { id: 'month', label: 'Month' }, { id: 'all', label: 'All time' }, { id: 'custom', label: 'Custom' }];
// menuOf(control) -> the menu entry of the range pressed
export const menuOf = control => spanOf(control) || control;

// The choices of the stored default (Customize). Custom is not one: it needs
// its days (a stored "custom" opens on the last 24 hours). Today and
// Yesterday are relative to the day the page opens.
export const DEFAULT_CHOICES = [{ id: '24h', label: 'Last 24 hours' }, { id: 'today', label: 'Today' }, { id: 'yesterday', label: 'Yesterday' },
  { id: '7d', label: 'Last 7 days' }, { id: '30d', label: 'Last 30 days' }, { id: 'all', label: 'All time' }];

const p2 = n => String(n).padStart(2, '0');
// ymd(ms) -> "2026-11-17" (local).
export function ymd(ms) { const d = new Date(ms); return `${d.getFullYear()}-${p2(d.getMonth() + 1)}-${p2(d.getDate())}`; }
// parseYmd("2026-11-17") -> local midnight (ms), or null (also for a day that does not exist).
export function parseYmd(s) {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(String(s || ''));
  if (!m) return null;
  const d = new Date(+m[1], +m[2] - 1, +m[3]);
  // (a year below 100 would be read as 19xx: refused by the year check)
  if (Number.isNaN(d.getTime()) || d.getFullYear() !== +m[1] || d.getMonth() !== +m[2] - 1 || d.getDate() !== +m[3]) return null;
  return d.getTime();
}
export function startOfDay(ms) { const d = new Date(ms); d.setHours(0, 0, 0, 0); return d.getTime(); }
function startOfHour(ms) { const d = new Date(ms); d.setMinutes(0, 0, 0); return d.getTime(); }
export function addDays(ms, n) { const d = new Date(ms); d.setDate(d.getDate() + n); return d.getTime(); }
// weeks start on Monday
function startOfWeek(ms) { const d = new Date(startOfDay(ms)); return addDays(d.getTime(), -((d.getDay() + 6) % 7)); }
function startOfMonth(ms) { const d = new Date(startOfDay(ms)); d.setDate(1); return d.getTime(); }
function addMonths(ms, n) { const d = new Date(startOfMonth(ms)); d.setMonth(d.getMonth() + n); return d.getTime(); }
// days(a, b) -> the local days from a to b, both included (a, b: midnights)
const days = (a, b) => Math.round((b - a) / 86400000) + 1;
export const dayName = ms => { const d = new Date(ms); return `${WD[d.getDay()]} ${d.getDate()} ${MON[d.getMonth()]} ${d.getFullYear()}`; };
export const shortDay = ms => { const d = new Date(ms); return `${WD[d.getDay()]} ${d.getDate()} ${MON[d.getMonth()]}`; };
const hm = ms => { const d = new Date(ms); return `${p2(d.getHours())}:${p2(d.getMinutes())}`; };
const yearOf = ms => new Date(ms).getFullYear();
// spanName(a, b) -> "21–28 Nov 2026" or "26 Oct – 1 Nov 2026" (a, b: local days)
function spanName(a, b) {
  const x = new Date(a), y = new Date(b);
  if (x.getFullYear() !== y.getFullYear()) return `${x.getDate()} ${MON[x.getMonth()]} ${x.getFullYear()} – ${y.getDate()} ${MON[y.getMonth()]} ${y.getFullYear()}`;
  return x.getMonth() === y.getMonth() ? `${x.getDate()}–${y.getDate()} ${MON[y.getMonth()]} ${y.getFullYear()}`
    : `${x.getDate()} ${MON[x.getMonth()]} – ${y.getDate()} ${MON[y.getMonth()]} ${y.getFullYear()}`;
}

// ---------- the calendar units of the steppers ----------

// unitStart(unit, ms) -> the start of the day, week or month that holds ms
const unitStart = (unit, ms) => (unit === 'day' ? startOfDay(ms) : unit === 'week' ? startOfWeek(ms) : startOfMonth(ms));
// unitAdd(unit, a, n) -> the start of the unit n units after the one starting at a
const unitAdd = (unit, a, n) => (unit === 'day' ? addDays(a, n) : unit === 'week' ? addDays(a, 7 * n) : addMonths(a, n));
// unitDate(unit, a) -> the address date of a unit: YYYY-MM-DD, or YYYY-MM for a month
const unitDate = (unit, a) => (unit === 'month' ? ymd(a).slice(0, 7) : ymd(a));
// unitParse(unit, s) -> the start of the unit an address date names, or null
// (a month also reads YYYY-MM; a week reads any of its days)
function unitParse(unit, s) {
  const t = unit === 'month' && /^\d{4}-\d{2}$/.test(String(s || '')) ? parseYmd(s + '-01') : parseYmd(s);
  return t == null ? null : unitStart(unit, t);
}
const DATE_FORM = { day: 'YYYY-MM-DD', week: 'YYYY-MM-DD', month: 'YYYY-MM' };

// unitName(unit, a, now) -> a stepper's label for the unit starting at a:
// "Today", "Yesterday", "Sat 28 Nov"; "This week", "Last week", "16–22 Nov";
// "December", "November". The year is added when it is not this year.
export function unitName(unit, a, now) {
  const cur = unitStart(unit, now);
  const yr = t => (yearOf(t) === yearOf(now) ? '' : ' ' + yearOf(t));
  if (unit === 'day') {
    if (a === cur) return 'Today';
    if (a === addDays(cur, -1)) return 'Yesterday';
    return shortDay(a) + yr(a);
  }
  if (unit === 'week') {
    if (a === cur) return 'This week';
    if (a === addDays(cur, -7)) return 'Last week';
    const b = addDays(a, 6), x = new Date(a), y = new Date(b);
    if (yearOf(a) !== yearOf(b)) return `${x.getDate()} ${MON[x.getMonth()]} ${yearOf(a)} – ${y.getDate()} ${MON[y.getMonth()]} ${yearOf(b)}`;
    return (x.getMonth() === y.getMonth() ? `${x.getDate()}–` : `${x.getDate()} ${MON[x.getMonth()]} – `) + `${y.getDate()} ${MON[y.getMonth()]}` + yr(b);
  }
  return MONTH[new Date(a).getMonth()] + yr(a);
}

// unitWords(unit, a) -> the exact range of a unit in words: "Sat 28 Nov 2026,
// 00:00 to 24:00", "Mon 16 Nov to Sun 22 Nov 2026", "1 Nov to 30 Nov 2026".
function unitWords(unit, a) {
  if (unit === 'day') return `${dayName(a)}, 00:00 to 24:00`;
  const b = addDays(unitAdd(unit, a, 1), -1);
  const same = yearOf(a) === yearOf(b);
  if (unit === 'week') return `${same ? shortDay(a) : dayName(a)} to ${dayName(b)}`;
  const x = new Date(a), y = new Date(b);
  return `${x.getDate()} ${MON[x.getMonth()]} to ${y.getDate()} ${MON[y.getMonth()]} ${y.getFullYear()}`;
}

// defaultRange(stored) -> the range id the page opens on: the stored default
// (Customize; one of DEFAULT_CHOICES), an old stored value mapped (day:
// today, week: 7d, month: 30d), else the last 24 hours (also for a stored
// "custom", which has no days, and a stored d2 .. d6 of build 97).
export function defaultRange(stored) {
  const old = { day: 'today', week: '7d', month: '30d' };
  if (old[stored]) return old[stored];
  return DEFAULT_CHOICES.some(c => c.id === stored) ? stored : DEFAULT_RANGE;
}

// customError(from, to, now) -> why from..to cannot be drawn, or ''.
export function customError(from, to, now) {
  if (!from || !to) return 'Pick a from-day and a to-day.';
  const a = parseYmd(from), b = parseYmd(to);
  if (a == null || b == null) return 'A day is written YYYY-MM-DD.';
  const today = startOfDay(now);
  if (a > today) return 'The from-day is in the future.';
  if (b > today) return 'The to-day is in the future.';
  if (a > b) return 'The from-day is after the to-day.';
  if (days(a, b) > MAX_CUSTOM_DAYS) return `A custom range is at most ${MAX_CUSTOM_DAYS} days.`;
  return '';
}

// rangeOfQuery(query, stored, now) -> {id, date, from, to, error, want}: the
// range an address names. day, week and month carry their date (the start
// of the unit: YYYY-MM-DD, a month YYYY-MM); with no date a day is today, a
// week or month the rolling 7d or 30d (as older links meant). today,
// yesterday and d2 .. d6 are the day that many days before the day the link
// is opened; ?date= alone is a day. No (or an unknown) period is the stored
// default. An address that cannot be drawn (a date that is no date, a unit
// that has not begun, a custom range that breaks a rule) is the last 24
// hours with the reason (error); a custom one also with want: 'custom'.
export function rangeOfQuery(query, stored, now) {
  const q = query || {};
  const today = startOfDay(now);
  const id = q.period || (q.date ? 'day' : '');
  if (BACK[id] != null) return { id: 'day', date: ymd(addDays(today, -BACK[id])) };
  if (SPANS[id]) {
    if (!q.date) return id === 'day' ? { id, date: ymd(today) } : { id: SPANS[id].rolling };
    const a = unitParse(id, q.date);
    if (a == null) return { id: DEFAULT_RANGE, error: `"${q.date}" is not a ${id}: write it ${DATE_FORM[id]}.` };
    if (a > today) return { id: DEFAULT_RANGE, error: `The ${id} ${q.date} is in the future.` };
    return { id, date: unitDate(id, a) };
  }
  if (!isRange(id)) return rangeOfQuery({ period: defaultRange(stored) }, '', now);
  if (id === 'custom') {
    const error = customError(q.from, q.to, now);
    if (error) return { id: DEFAULT_RANGE, want: 'custom', from: q.from || '', to: q.to || '', error };
    return { id, from: q.from, to: q.to };
  }
  return { id };
}

// periodOf(sel, now, oldest) -> the range drawn, from a rangeOfQuery answer:
// {period (its id), control (the choice pressed), at (the start of a day,
// week or month, else null), from, to, step ('hour' | 'day'), label (the
// exact range in words), unit ('per hour' | 'per day'), words (the empty
// state: "No requests <words>"), current (it holds now), buckets (their
// starts), labels (one axis label per bucket), titles (one hover per
// bucket), day (the local day of a one-day range, else null), fromDay, toDay
// (YYYY-MM-DD: the local days it covers, to today at most), stripDay (the
// local day the availability strip shows: today when current, else the
// range's last day), error, cFrom, cTo (the custom form's days)}.
// oldest is the first time anything was recorded (All time starts on its day).
export function periodOf(sel, now, oldest) {
  const s = sel || { id: DEFAULT_RANGE };
  const id = isRange(s.id) && !(s.id === 'custom' && customError(s.from, s.to, now)) ? s.id : DEFAULT_RANGE;
  const today = startOfDay(now);
  let from, to, step, label, words, day = null, at = null;
  if (ROLLING[id]) {
    // whole local hours: the current (partial) hour is the last bucket
    to = startOfHour(now) + H;
    from = to - ROLLING[id].hours * H;
    step = id === '24h' ? 'hour' : 'day';
    label = `${shortDay(from)} ${hm(from)} to now`;
    words = ROLLING[id].words;
  } else if (SPANS[id]) {
    // a unit that has not begun is the current one (rangeOfQuery refuses it first)
    at = unitParse(id, s.date);
    if (at == null || at > today) at = unitStart(id, now);
    if (id === 'day') day = at;
    else {
      from = at; to = unitAdd(id, at, 1); step = 'day';
      label = unitWords(id, at);
      words = from <= now && now < to ? `this ${id}` : `in that ${id}`;
    }
  } else if (id === 'custom') {
    const a = parseYmd(s.from), b = parseYmd(s.to);
    if (a === b) day = a;
    else {
      from = a; to = addDays(b, 1); step = 'day';
      label = spanName(a, b) + (b === today ? ' · to today' : '');
      words = 'in this range';
    }
  } else {
    from = startOfDay(oldest && oldest < now ? oldest : now); to = addDays(today, 1); step = 'day';
    label = `${dayName(from)}, 00:00 to now`;
    words = 'yet';
  }
  if (day != null) {
    from = day; to = addDays(day, 1); step = 'hour';
    const yest = addDays(today, -1);
    label = id === 'custom' ? dayName(day) + (day === today ? ' · today' : day === yest ? ' · yesterday' : '') : unitWords('day', day);
    words = day === today ? 'today' : day === yest ? 'yesterday' : 'on this day';
  }
  const current = from <= now && now < to;

  // the buckets: hours, or local days (a rolling range's first day starts at
  // its first hour, so it may be partial; its last is today so far)
  const buckets = [];
  if (step === 'hour') for (let t = from; t < to; t += H) buckets.push(t);
  else for (let t = from; t < to && buckets.length <= 2000; t = addDays(startOfDay(t), 1)) buckets.push(t);
  const n = buckets.length;
  const labels = buckets.map((t, i) => {
    const d = new Date(t);
    if (step === 'hour') {
      if (id === '24h') return i === n - 1 ? 'now' : i % 6 === 0 ? p2(d.getHours()) : '';
      return d.getHours() % 6 === 0 ? p2(d.getHours()) : '';
    }
    if (id === '7d') return i === n - 1 ? 'Today' : WD[d.getDay()];
    if (id === '30d') return i === n - 1 ? 'Today' : i % 7 === 0 && n - 1 - i >= 4 ? `${d.getDate()} ${MON[d.getMonth()]}` : '';
    // a week or a custom range: weekdays up to 8 days; a month or a custom range up to 62 days: a label a
    // week; All time and longer ranges: months
    const days_ = id === 'custom' || id === 'week' || id === 'month';
    if (days_ && n <= 8) return WD[d.getDay()];
    if (days_ && n <= 62) return i % 7 === 0 ? `${d.getDate()} ${MON[d.getMonth()]}` : '';
    if (n > 120) return d.getDate() === 1 && d.getMonth() % 3 === 0 ? `${MON[d.getMonth()]} ${String(d.getFullYear()).slice(2)}` : '';
    return d.getDate() === 1 || i === 0 ? `${d.getDate()} ${MON[d.getMonth()]}` : '';
  });
  const titles = buckets.map(t => {
    if (step === 'hour') return (id === '24h' ? WD[new Date(t).getDay()] + ' ' : '') + bucketTitle(t, 'hour');
    if (t !== startOfDay(t)) return `${shortDay(t)}, from ${hm(t)}`;
    if (current && t === today) return `${shortDay(t)}, so far`;
    return shortDay(t);
  });
  const lastDay = startOfDay(Math.min(to - 1, now));
  const err = s.error || (s.id === 'custom' && id !== 'custom' ? customError(s.from, s.to, now) : '');
  return { period: id, control: s.want || (err && s.id === 'custom' ? 'custom' : id), at, from, to, step, label, unit: step === 'hour' ? 'per hour' : 'per day', words, current,
    buckets, labels, titles, day,
    fromDay: ymd(startOfDay(from)), toDay: ymd(lastDay), stripDay: current ? today : startOfDay(to - 1),
    error: err, cFrom: id === 'custom' ? s.from : s.from || ymd(startOfDay(from)), cTo: id === 'custom' ? s.to : s.to || ymd(lastDay) };
}

// stepperOf(span, p, now) -> one stepper of the control for the range drawn
// (p, from periodOf). The rolling range is the start, on the left; the right
// arrow goes further into the past (Last 24 hours, Today, Yesterday, ...),
// the left arrow back toward the rolling range. {on (it is the one pressed),
// label, title, older, newer (the address of a step into the past and back:
// {period, date}; newer is null at the rolling range), olderLabel,
// newerLabel ("Earlier day", "Later day", "Back to the last 24 hours")}.
// An unpressed stepper shows its rolling range; its right arrow goes to the
// current day, week or month.
export function stepperOf(span, p, now) {
  const S = SPANS[span];
  const on = spanOf(p.control) === span;
  const at = on && p.period === span ? p.at : null; // null: the rolling range
  const cur = unitStart(span, now);
  const q = a => (a == null ? { period: S.rolling } : { period: span, date: unitDate(span, a) });
  const R = ROLLING[S.rolling];
  return { span, on,
    label: at == null ? R.name : unitName(span, at, now),
    title: at == null ? R.title : p.label,
    older: q(at == null ? cur : unitAdd(span, at, -1)),
    newer: at == null ? null : q(at >= cur ? null : unitAdd(span, at, 1)),
    olderLabel: `Earlier ${span}`, newerLabel: at != null && at >= cur ? `Back to the ${R.name.toLowerCase()}` : `Later ${span}` };
}

// customDays(p) -> {from, to}: the days a click on Custom starts
// from: the days the range drawn covers (to today at most), at most
// MAX_CUSTOM_DAYS of them (All time keeps its last ones).
export function customDays(p) {
  const b = parseYmd(p.toDay);
  const a = Math.max(parseYmd(p.fromDay), addDays(b, -(MAX_CUSTOM_DAYS - 1)));
  return { from: ymd(a), to: ymd(b) };
}

// bucketTitle(t, step) -> "10:00–11:00" or "Tue 17 Nov".
export function bucketTitle(t, step) {
  const d = new Date(t);
  if (step === 'hour') { const e = new Date(t + H); return `${p2(d.getHours())}:00–${p2(e.getHours())}:00`; }
  return shortDay(t);
}

// The counts of a summary bucket (GET /api/requests/summary) that add up.
const COUNTS = ['requests', 'done', 'failed', 'refused', 'cancelled', 'tokens_in', 'tokens_reused', 'tokens_out', 'wait_ms', 'duration_ms'];

// foldLocal(buckets, to, answers) -> one summary whose series has a bucket per
// local day (buckets: their starts, from periodOf) from hourly answers of
// GET /api/requests/summary (step=hour; several when the period is longer
// than one answer may be). Each hour goes to the last bucket that starts at
// or before it, so a 23 or 25 hour day (daylight saving) gets exactly its
// hours, and a rolling range's partial first day its hours. The server's
// day step makes fixed 24-hour buckets, and older than the hourly roll-ups it
// answers UTC days; so the page asks for hours and folds them here. Rates
// (prefill_tps, decode_tps) cannot be summed: they stay only when there is
// one answer.
export function foldLocal(buckets, to, answers) {
  const zero = t => { const b = { t, prefill_tps: null, decode_tps: null }; for (const k of COUNTS) b[k] = 0; return b; };
  const series = buckets.map(zero);
  const totals = zero(0);
  delete totals.t;
  for (const a of answers) {
    for (const h of (a && a.series) || []) {
      if (!(h.t >= buckets[0] && h.t < to)) continue;
      let i = buckets.length - 1;
      while (i > 0 && buckets[i] > h.t) i--;
      for (const k of COUNTS) series[i][k] += h[k] || 0;
    }
    for (const k of COUNTS) totals[k] += (a && a.totals && a.totals[k]) || 0;
  }
  const last = answers[answers.length - 1] || {};
  if (answers.length === 1 && last.totals) { totals.prefill_tps = last.totals.prefill_tps ?? null; totals.decode_tps = last.totals.decode_tps ?? null; }
  return Object.assign({}, last, { from: buckets[0], to, step: 'day', totals, series });
}
