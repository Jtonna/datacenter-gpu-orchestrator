# Overview: the period control's ranges

The owner, 30 Nov 2026: "we want the default view to be last 24 hours, and
then named days including today and yesterday named (today <day name>, and
yesterday <day name>, 1 week, 1 month, custom)". Earlier: "the actual prior
day as a name, then the day before it etc so we can click between them".

Code: `internal/api/ui/next/core/period.js` (no DOM) and
`internal/api/ui/next/views/overview.js`. Tests:
`internal/api/ui_overview_ranges_test.go`, `ui_overview_test.go`,
`ui_timezone_test.go`.

## The ranges

All in the viewer's local time. "Holds now" means the range shows the live
(queued and running) requests, adds them to the "All N" count, refreshes its
totals as requests end, and the zones strip shows the last 24 hours.

| Control (in order) | `period=` | Bounds | Buckets and axis | Heading | Holds now |
|---|---|---|---|---|---|
| Last 24 hours (default) | `24h` | 24 whole local hours ending with the current (partial) one | 24 hourly; labels every 6 h from the first ("16", "22", ...), the last is "now"; hover "Sun 16:00–17:00" | "Last 24 hours · since Sun 29 Nov 16:00" | yes |
| Today (Monday) | `today` | today 00:00 to 24:00 | 24 hourly (23 or 25 on a clock-change day); labels 00, 06, 12, 18 | "Mon 30 Nov 2026 · today" | yes |
| Yesterday (Sunday) | `yesterday` | that local day | as Today | "Sun 29 Nov 2026 · yesterday" | no |
| Saturday ... Tuesday | `d2` ... `d6` | the day 2 to 6 days ago; its date on hover | as Today | "Sat 28 Nov 2026" | no |
| 1 week | `7d` | 7 × 24 hours ending with the current hour | daily: the first bucket is the partial day from the start hour (hover "Mon 23 Nov, from 16:00"), then whole local days, the last is today so far (label "Today", hover "Mon 30 Nov, so far"); other labels are weekdays | "Last 7 days · since Mon 23 Nov 16:00" | yes |
| 1 month | `30d` | 30 × 24 hours ending with the current hour | daily, 31 buckets, first and last partial as for 1 week; labels "31 Oct", then every 7th bucket, the last "Today" | "Last 30 days · since Sat 31 Oct 16:00" | yes |
| All time | `all` | from the day of the first record to today | daily; labels as before (month starts; quarters past 120 days) | none (the button says it) | yes |
| Custom | `custom&from=YYYY-MM-DD&to=YYYY-MM-DD` | from-day 00:00 to the end of the to-day, both included | one day: hourly, with the stepper; up to 8 days: weekday labels; up to 62: a label every 7 days; longer: month starts. At most 366 days | "10–14 Nov 2026", "28–30 Nov 2026 · to today", or a single day's name | when the to-day is today |

Rules for Custom: both days required, real dates, neither in the future,
from <= to, at most 366 days (8,784 hours: five summary answers of 2,000
hours). A custom range that breaks a rule is not drawn: the page shows the
last 24 hours, the Custom button stays pressed and the form says why ("That
range cannot be drawn: The from-day is after the to-day. Showing the last 24
hours."). Apply with bad days keeps the address and shows the reason.

Clicking Custom starts from the days of the range on screen (to today at
most): from the last 24 hours it is yesterday to today, from a past named day
that day. So a switch from a range that holds now lands on one that holds
now, and a past day is carried over only while looking at the past. The
named days, the rolling ranges and All time carry no date.

## Data asked per range (no server change)

- Summary (`GET /api/requests/summary`): always `step=hour` over the range's
  bounds. Hourly ranges draw the answer as is; daily ranges fold the hours
  into the buckets locally (`foldLocal`: each hour into the last bucket that
  starts at or before it, which handles the partial first day and 23/25-hour
  days). Ranges longer than 2,000 hours are asked in pieces of 2,000.
- Requests panel (`GET /api/requests`): a range that holds now asks
  `from` + `limit=8` (live rows included); a past range `from`, `to`, `limit=8`.
- Availability strip (`GET /api/nodes/availability`): a range that holds now
  asks the server's default (the last 24 hours); a past range asks its last
  local day, hour by hour.

Nothing needed a new endpoint.

## The date stepper and the narrow screen

The stepper stays for one-day ranges (named days and a custom single day): a
day back or forward, and its calendar button picks a day. A day within the
last seven lands on its named range (`yesterday`, `d4`, ...), an older one is
a custom single day; Next is disabled on today. Multi-day ranges show their
heading as plain text in the stepper's place.

The control is the existing segmented switch (`aria-pressed` on each button,
the weekday names carry their date as `title`). Below 1100 px (the
Overview's existing breakpoint, where its panels stack) it is replaced by a
native menu (`select.ov-per-menu`, label "Period") with the same choices, so
it works with the keyboard and on a phone.

## The address

`#/overview?period=<id>` with `from`/`to` for Custom. The stored default is
written as no `period` at all; the named days are relative to today (a link
to `d3` opens the day 3 days before the day it is opened; for a fixed date
use Custom, whose heading names the date).

Older links keep working:

| Old link | Opens |
|---|---|
| `period=day` (no date, or today's date) | `today` |
| `period=day&date=D` (D in the past), or `date=D` alone | `custom&from=D&to=D` |
| `period=week` (no date, or a week that holds today) | `7d` |
| `period=week&date=D` (a past week) | `custom`, Monday to Sunday of that week |
| `period=month` (no date, or this month) | `30d` |
| `period=month&date=D` (a past month) | `custom`, the first to the last day of that month |
| `period=all` | `all` |
| an unknown `period` | the stored default |

## The stored default (Customize)

"Opens on" offers Last 24 hours, Today, Yesterday, 2 to 6 days ago, 1 week,
1 month, All time. Custom is not offered: it has no days of its own, so as
a default it could only open on the last 24 hours. A stored `custom` opens on
the last 24 hours; a stored `day`, `week` or `month` (older pages) opens on
Today, 1 week or 1 month. Nothing stored: Last 24 hours.

## Not verified without a browser

The tests draw the page on a fake DOM: they check text, attributes, the
address and the requests sent, not the look. Unverified:

- whether the twelve-option switch fits on one line beside the heading at
  common desktop widths (the header wraps; the switch itself does not);
- the menu replacing the switch below 1100 px, and its width;
- the custom form's two date inputs and Apply beside the heading (spacing,
  wrapping, the browser's own date picker) and the error text's colour;
- the stepper's calendar picker on a named day;
- screen-reader output of the switch and the menu.
