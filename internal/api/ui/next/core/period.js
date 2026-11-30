// The ranges of the Overview in the viewer's local time (the owner, 30 Nov:
// "the default view to be last 24 hours, and then named days including today
// and yesterday named, 1 week, 1 month, custom"): where one starts and ends,
// its step, its heading, the labels of its chart axis, and how the address
// names it. Design notes: docs/design/overview-ranges.md. No DOM.
//
// Ranges (the period control, in this order):
//   24h        the last 24 hours: 24 local hours ending with the current one
//   today      the calendar day so far          yesterday   the day before
//              (each with its weekday); an older day is a custom single day
//   7d, 30d    the last 7 / 30 days, ending now (rolling, daily buckets)
//   all        All time
//   custom     ?from=YYYY-MM-DD&to=YYYY-MM-DD: local days, inclusive

const WD = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'];
const WEEKDAY = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'];
const MON = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
const H = 3600000;

// NAMED[k]: the range of the day k days before today. Build 97 also named
// the five days before (d2 .. d6, by weekday); the owner removed that row on
// review (1 Dec), and their links open as a custom single day (OLD_NAMED).
export const NAMED = ['today', 'yesterday'];
const OLD_NAMED = { d2: 2, d3: 3, d4: 4, d5: 5, d6: 6 };
const ROLLING = { '24h': { hours: 24, name: 'Last 24 hours', words: 'in the last 24 hours' },
  '7d': { hours: 7 * 24, name: 'Last 7 days', words: 'in the last 7 days' },
  '30d': { hours: 30 * 24, name: 'Last 30 days', words: 'in the last 30 days' } };
export const RANGES = ['24h', ...NAMED, '7d', '30d', 'all', 'custom'];
export const isRange = id => RANGES.includes(id);
export const DEFAULT_RANGE = '24h';
// the longest custom range, in days (366 days of hours is five summary answers)
export const MAX_CUSTOM_DAYS = 366;

// The choices of the stored default (Customize): every range but Custom,
// which needs its days (a stored "custom" opens on the last 24 hours).
export const DEFAULT_CHOICES = [{ id: '24h', label: 'Last 24 hours' }, { id: 'today', label: 'Today' }, { id: 'yesterday', label: 'Yesterday' }]
  .concat([{ id: '7d', label: '1 week' }, { id: '30d', label: '1 month' }, { id: 'all', label: 'All time' }]);

const p2 = n => String(n).padStart(2, '0');
// ymd(ms) -> "2026-11-17" (local).
export function ymd(ms) { const d = new Date(ms); return `${d.getFullYear()}-${p2(d.getMonth() + 1)}-${p2(d.getDate())}`; }
// parseYmd("2026-11-17") -> local midnight (ms), or null (also for a day that does not exist).
export function parseYmd(s) {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(String(s || ''));
  if (!m) return null;
  const d = new Date(+m[1], +m[2] - 1, +m[3]);
  if (Number.isNaN(d.getTime()) || d.getMonth() !== +m[2] - 1 || d.getDate() !== +m[3]) return null;
  return d.getTime();
}
export function startOfDay(ms) { const d = new Date(ms); d.setHours(0, 0, 0, 0); return d.getTime(); }
function startOfHour(ms) { const d = new Date(ms); d.setMinutes(0, 0, 0); return d.getTime(); }
export function addDays(ms, n) { const d = new Date(ms); d.setDate(d.getDate() + n); return d.getTime(); }
function startOfWeek(ms) { const d = new Date(startOfDay(ms)); return addDays(d.getTime(), -((d.getDay() + 6) % 7)); }
function startOfMonth(ms) { const d = new Date(startOfDay(ms)); d.setDate(1); return d.getTime(); }
function endOfMonth(ms) { const d = new Date(startOfMonth(ms)); d.setMonth(d.getMonth() + 1); d.setDate(0); return d.getTime(); }
// days(a, b) -> the local days from a to b, both included (a, b: midnights)
const days = (a, b) => Math.round((b - a) / 86400000) + 1;
export const dayName = ms => { const d = new Date(ms); return `${WD[d.getDay()]} ${d.getDate()} ${MON[d.getMonth()]} ${d.getFullYear()}`; };
export const shortDay = ms => { const d = new Date(ms); return `${WD[d.getDay()]} ${d.getDate()} ${MON[d.getMonth()]}`; };
const hm = ms => { const d = new Date(ms); return `${p2(d.getHours())}:${p2(d.getMinutes())}`; };
// spanName(a, b) -> "21–28 Nov 2026" or "26 Oct – 1 Nov 2026" (a, b: local days)
function spanName(a, b) {
  const x = new Date(a), y = new Date(b);
  if (x.getFullYear() !== y.getFullYear()) return `${x.getDate()} ${MON[x.getMonth()]} ${x.getFullYear()} – ${y.getDate()} ${MON[y.getMonth()]} ${y.getFullYear()}`;
  return x.getMonth() === y.getMonth() ? `${x.getDate()}–${y.getDate()} ${MON[y.getMonth()]} ${y.getFullYear()}`
    : `${x.getDate()} ${MON[x.getMonth()]} – ${y.getDate()} ${MON[y.getMonth()]} ${y.getFullYear()}`;
}

// rangeOptions(now) -> the period control's options, in order: [{id, label,
// title}]: seven, in this order. Today and Yesterday carry their weekday
// ("Today (Monday)") and their date on hover.
export function rangeOptions(now) {
  const today = startOfDay(now);
  const out = [{ id: '24h', label: 'Last 24 hours', title: 'The last 24 hours, hour by hour, up to now' }];
  NAMED.forEach((id, k) => {
    const d = addDays(today, -k);
    const wd = WEEKDAY[new Date(d).getDay()];
    out.push({ id, label: k === 0 ? `Today (${wd})` : `Yesterday (${wd})`, title: dayName(d) });
  });
  return out.concat([{ id: '7d', label: '1 week', title: 'The last 7 days, day by day, up to now' },
    { id: '30d', label: '1 month', title: 'The last 30 days, day by day, up to now' },
    { id: 'all', label: 'All time', title: 'Everything recorded, day by day' },
    { id: 'custom', label: 'Custom', title: 'Pick a from-day and a to-day' }]);
}

// defaultRange(stored) -> the range the page opens on: the stored default
// (Customize), an old stored value mapped (day: today, week: 7d, month: 30d),
// else the last 24 hours (also for a stored "custom", which has no days, and
// a stored d2 .. d6 of build 97).
export function defaultRange(stored) {
  const old = { day: 'today', week: '7d', month: '30d' };
  if (old[stored]) return old[stored];
  return isRange(stored) && stored !== 'custom' ? stored : DEFAULT_RANGE;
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

// daySel(day, now) -> the address of one local day (ms or YYYY-MM-DD): Today
// or Yesterday when it is one of them, else a custom single day.
export function daySel(day, now) {
  const t = typeof day === 'number' ? startOfDay(day) : parseYmd(day);
  const today = startOfDay(now);
  const d = Math.min(t == null ? today : t, today);
  const k = NAMED.findIndex((_, i) => addDays(today, -i) === d);
  return k >= 0 ? { period: NAMED[k], from: '', to: '' } : { period: 'custom', from: ymd(d), to: ymd(d) };
}

// rangeOfQuery(query, stored, now) -> {id, from, to, error, want}: the range
// an address names. The old links map to the nearest range: d2 .. d6 (build
// 97) is a custom single day 2 to 6 days before today; ?period=day (or
// ?date= alone) is Today, with a past date a custom day; week and month are
// 1 week and 1 month, with a past date a custom range of that calendar week
// (Monday to Sunday) or month; one that holds today is the rolling range.
// No period is the stored default. A custom range that cannot be drawn is
// the last 24 hours with the reason (error) and want: 'custom'.
export function rangeOfQuery(query, stored, now) {
  const q = query || {};
  const today = startOfDay(now);
  let id = q.period || (q.date ? 'day' : '');
  // build 97's d2 .. d6: the day that many days before the day the link is opened
  if (OLD_NAMED[id]) { const d = ymd(addDays(today, -OLD_NAMED[id])); return { id: 'custom', from: d, to: d }; }
  if (id === 'day' || id === 'week' || id === 'month') {
    const date = parseYmd(q.date);
    const rolling = { day: 'today', week: '7d', month: '30d' }[id];
    if (date == null) return { id: rolling };
    const a = id === 'day' ? date : id === 'week' ? startOfWeek(date) : startOfMonth(date);
    const b = id === 'day' ? date : id === 'week' ? addDays(a, 6) : endOfMonth(date);
    if (b >= today) return { id: rolling };
    return { id: 'custom', from: ymd(a), to: ymd(b) };
  }
  if (!isRange(id)) id = defaultRange(stored);
  if (id === 'custom') {
    const error = customError(q.from, q.to, now);
    if (error) return { id: DEFAULT_RANGE, want: 'custom', from: q.from || '', to: q.to || '', error };
    return { id, from: q.from, to: q.to };
  }
  return { id };
}

// periodOf(sel, now, oldest) -> the range drawn, from a rangeOfQuery answer:
// {period (its id), control (the option pressed), from, to, step ('hour' |
// 'day'), label (the heading), unit ('per hour' | 'per day'), words (the
// empty state: "No requests <words>"), current (it holds now), buckets
// (their starts), labels (one axis label per bucket), titles (one hover per
// bucket), day (the local day of a one-day range, else null), date
// (YYYY-MM-DD of that day), prev, next (the days before and after it),
// fromDay, toDay (YYYY-MM-DD: the local days it covers, to today at most),
// stripDay (the local day the availability strip shows: today when current,
// else the range's last day), error, cFrom, cTo (the custom form's days)}.
// oldest is the first time anything was recorded (All time starts on its day).
export function periodOf(sel, now, oldest) {
  const s = sel || { id: DEFAULT_RANGE };
  const id = isRange(s.id) && !(s.id === 'custom' && customError(s.from, s.to, now)) ? s.id : DEFAULT_RANGE;
  const today = startOfDay(now);
  let from, to, step, label, words, day = null;
  if (ROLLING[id]) {
    // whole local hours: the current (partial) hour is the last bucket
    to = startOfHour(now) + H;
    from = to - ROLLING[id].hours * H;
    step = id === '24h' ? 'hour' : 'day';
    label = `${ROLLING[id].name} · since ${shortDay(from)} ${hm(from)}`;
    words = ROLLING[id].words;
  } else if (NAMED.includes(id)) {
    day = addDays(today, -NAMED.indexOf(id));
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
    label = 'All time';
    words = 'yet';
  }
  if (day != null) {
    from = day; to = addDays(day, 1); step = 'hour';
    const yest = addDays(today, -1);
    label = dayName(day) + (day === today ? ' · today' : day === yest ? ' · yesterday' : '');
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
    // a custom range: weekdays up to 8 days, a label a week up to 62; All time and longer ranges: months
    if (id === 'custom' && n <= 8) return WD[d.getDay()];
    if (id === 'custom' && n <= 62) return i % 7 === 0 ? `${d.getDate()} ${MON[d.getMonth()]}` : '';
    if (n > 120) return d.getDate() === 1 && d.getMonth() % 3 === 0 ? `${MON[d.getMonth()]} ${String(d.getFullYear()).slice(2)}` : '';
    return d.getDate() === 1 || i === 0 ? `${d.getDate()} ${MON[d.getMonth()]}` : '';
  });
  const titles = buckets.map((t, i) => {
    if (step === 'hour') return (id === '24h' ? WD[new Date(t).getDay()] + ' ' : '') + bucketTitle(t, 'hour');
    if (t !== startOfDay(t)) return `${shortDay(t)}, from ${hm(t)}`;
    if (i === n - 1 && current) return `${shortDay(t)}, so far`;
    return shortDay(t);
  });
  const lastDay = startOfDay(Math.min(to - 1, now));
  const err = s.error || (s.id === 'custom' && id !== 'custom' ? customError(s.from, s.to, now) : '');
  return { period: id, control: s.want || (err ? 'custom' : id), from, to, step, label, unit: step === 'hour' ? 'per hour' : 'per day', words, current,
    buckets, labels, titles, day, date: day == null ? null : ymd(day),
    prev: day == null ? null : ymd(addDays(day, -1)), next: day == null || day >= today ? null : ymd(addDays(day, 1)),
    fromDay: ymd(startOfDay(from)), toDay: ymd(lastDay), stripDay: current ? today : startOfDay(to - 1),
    error: err, cFrom: id === 'custom' ? s.from : s.from || ymd(startOfDay(from)), cTo: id === 'custom' ? s.to : s.to || ymd(lastDay) };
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
