# Overview: the period control's ranges

The owner, 30 Nov 2026: "we want the default view to be last 24 hours, and
then named days including today and yesterday named (today <day name>, and
yesterday <day name>, 1 week, 1 month, custom)". Earlier: "the actual prior
day as a name, then the day before it etc so we can click between them".

Build 97 drew that as twelve buttons: the five days before yesterday each
by weekday (`d2` ... `d6`) between Yesterday and 1 week. The owner rejected
the row on review (1 Dec 2026): "this status bar is bad. we only want 24
hours, today (monday), yesterday (day), week, month, all time and custom as
options." The weekday row is removed; the control has the seven choices
below, and an older day is reached with the stepper or Custom.

Code: `internal/api/ui/next/core/period.js` (no DOM) and
`internal/api/ui/next/views/overview.js`. Tests:
`internal/api/ui_overview_ranges_test.go`, `ui_overview_test.go`,
`ui_timezone_test.go`, and in a real headless Chrome
`ui_overview_header_layout_test.go`.

## The ranges

All in the viewer's local time. "Holds now" means the range shows the live
(queued and running) requests, adds them to the "All N" count, refreshes its
totals as requests end, and the zones strip shows the last 24 hours.

| Control (in order) | `period=` | Bounds | Buckets and axis | Heading | Holds now |
|---|---|---|---|---|---|
| Last 24 hours (default) | `24h` | 24 whole local hours ending with the current (partial) one | 24 hourly; labels every 6 h from the first ("16", "22", ...), the last is "now"; hover "Sun 16:00–17:00" | "Last 24 hours · since Sun 29 Nov 16:00" | yes |
| Today (Monday) | `today` | today 00:00 to 24:00 | 24 hourly (23 or 25 on a clock-change day); labels 00, 06, 12, 18 | "Mon 30 Nov 2026 · today" | yes |
| Yesterday (Sunday) | `yesterday` | that local day | as Today | "Sun 29 Nov 2026 · yesterday" | no |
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
most): from the last 24 hours it is yesterday to today, from Yesterday or an
older day that day. So a switch from a range that holds now lands on one that holds
now, and a past day is carried over only while looking at the past. Today,
Yesterday, the rolling ranges and All time carry no date.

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

The stepper stays for one-day ranges (Today, Yesterday and a custom single
day): a day back or forward, and its calendar button picks a day. Stepping
or picking onto today or yesterday lands on Today or Yesterday (that button
pressed, no form); any older day is a custom single day: Custom pressed, the
form showing that day as from and to, the heading the day's name ("Sat 28
Nov 2026", no "yesterday"). Next is disabled on today. Multi-day ranges show
their heading as plain text in the stepper's place.

The control is the existing segmented switch (`aria-pressed` on each button;
Today and Yesterday carry their date as `title`). The header keeps
its existing wrap: the period control, the heading (or stepper, or Custom's
form) and the Customize / "View 24-hour report" buttons share one row when
they fit, and otherwise the buttons go to the right of the next row.
Measured in headless Chrome on the fixture server, with the section menu
closed as the Overview opens:

| Range shown | One row from | Below that |
|---|---|---|
| Last 24 hours (heading text; the 1 week and 1 month headings are about as long, not measured) | 1280 px window | the buttons wrap |
| Today, Yesterday, a single day (stepper) | 1366 px (at 1280 it is 12 px short) | the buttons wrap |
| Custom with its form | 1536 px | the form, then the buttons, wrap |

All time has no heading, so it needs less room than Last 24 hours (not measured separately).

The seven buttons are about 665 px wide and fit their row down to a 700 px
window, so the switch is replaced by a native menu (`select.ov-per-menu`,
label "Period", the same seven choices) only at the page's phone breakpoint,
700 px and below (Build 97 switched at 1100 px, when twelve buttons did not
fit). The spacing and type of the switch are unchanged; no widths are fixed.

## The address

`#/overview?period=<id>` with `from`/`to` for Custom. The stored default is
written as no `period` at all; `today` and `yesterday` are relative to the
day a link is opened (for a fixed date use Custom, whose heading names it).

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
| `period=d2` ... `d6` (build 97's weekday buttons) | `custom`, the single day 2 to 6 days before the day the link is opened (as a dated `period=day` link) |
| an unknown `period` | the stored default |

## The stored default (Customize)

"Opens on" offers Last 24 hours, Today, Yesterday, 1 week, 1 month, All
time. Custom is not offered: it has no days of its own, so as
a default it could only open on the last 24 hours. A stored `custom` opens on
the last 24 hours; a stored `day`, `week` or `month` (older pages) opens on
Today, 1 week or 1 month; a stored `d2` ... `d6` (build 97) opens on the last
24 hours. Nothing stored: Last 24 hours.

## What is checked, and what is not

Most tests draw the page on a fake DOM: text, attributes, the address and the
requests sent. `TestUIOverviewHeaderLayout` measures the header in headless
Chrome: one row at the widths in the table above, the switch shown and inside
the header from 701 to 1280 px, the menu at 700 px and below, nothing past
the window. Still not checked by anything but a person looking:

- how the wrapped rows look (the buttons alone on the right of a second row);
- the custom form's date inputs and Apply (spacing, the browser's own date
  picker) and the error text's colour;
- the stepper's calendar picker;
- screen-reader output of the switch and the menu.
