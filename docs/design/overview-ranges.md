# Overview: the period control's ranges

The owner, 1 Dec 2026, on the seven-button bar of build 98: "we can make it
so we have <changing button> where changing button says Last 24 Hours and
has a forward and back arrow left and right to let us change to yesterday,
the day before etc and click through dynamically. this way we can drop the
dedicated today and yesterday button, and then we can keep 1 week (but make
it last 7 days) and arrow button for the last week or current week, and then
do the same for the month or all time etc. i want it much easier to use and
much easier visually to understand".

The same day, on build 99 (whose back arrow was on the left): "the order
feels off. last 24 hours should be default, today should be to the right,
then yesterday etc. last seven days is default and this week should be to
the right etc. theres also some text saying "Showing thing to thing" for the
date we dont need to display and theres also a not line for saying when
history begins which we also dont need to display / show." So the arrows
were turned round, and neither line is shown any more.

Earlier rounds: build 97 had twelve buttons (each of the last days by
weekday), rejected; build 98 had seven (Last 24 hours, Today, Yesterday,
1 week, 1 month, All time, Custom), replaced by the control below.

Code: `internal/api/ui/next/core/period.js` (no DOM),
`internal/api/ui/next/views/overview.js`, `spanStepper` in
`internal/api/ui/next/core/ui.js`, `.ov-per` in `app.css`. Tests:
`internal/api/ui_overview_ranges_test.go` (the page on a fake DOM, and the
pure functions under node), `ui_overview_test.go`, `ui_timezone_test.go`,
and in a real headless Chrome `ui_overview_header_layout_test.go`.

## The control

One bar, in this order:

    [ ‹  Last 24 hours  › ][ ‹  Last 7 days  › ][ ‹  Last 30 days  › ][ All time ][ Custom ]

- Each of the first three is one stepper: a left arrow, a label, a right
  arrow. Clicking the label picks the stepper's rolling range (the window
  ending now), which is the start. The right arrow goes further into the
  past, one calendar unit a click; the left arrow comes back toward the
  rolling range and is disabled there.
  - Day: Last 24 hours › Today › Yesterday › "Sat 28 Nov" › "Fri 27 Nov" ...
  - Week: Last 7 days › This week › Last week › "16–22 Nov" › "9–15 Nov" ...
    (a week of two months "26 Oct – 1 Nov").
  - Month: Last 30 days › "December" (this month) › "November" ...
  - A date not in the current year carries its year ("Wed 31 Dec 2025",
    "29 Dec 2025 – 4 Jan 2026", "December 2025").
  - The right arrow has no limit but the data: once the first recorded day
    is known (the summary's `oldest_ts`), it is disabled on the unit that
    holds it.
- Only the pressed stepper looks pressed (dark, as a whole). An unpressed
  stepper shows its rolling label; its right arrow is live and presses it
  and steps in one click (to Today, This week or this month).
- The labels have a least width (104 px) so the bar does not jump as they
  change; a long one (a week across the year) widens its stepper.
- The arrows are buttons (`data-step` older on the right, newer on the
  left) with names: right "Earlier day" / "Earlier week" / "Earlier month";
  left "Later day" / "Later week" / "Later month", and on the current unit
  "Back to the last 24 hours" (7 days, 30 days). The label carries
  `aria-pressed` and `data-seg` (day, week, month); All time and Custom are
  plain buttons (`data-seg` all, custom). Everything is reachable by
  keyboard, in the order left arrow, label, right arrow.
- No text repeats the range drawn (build 99's "Showing ... to ..." line is
  gone); the stepper's label names it, and a calendar label's hover gives
  its exact bounds ("Mon 16 Nov to Sun 22 Nov 2026"). The same words still
  name the chart for screen readers.
- No line says when history begins (build 99 and earlier printed "History
  begins at ...: nothing was recorded before it." under the header); the
  first record is still read, to stop the right arrows.
- Custom is as before: its two days and Apply after the bar.

Weeks start on Monday (as the old dated week links did). Every boundary is
a local midnight of the viewer's browser, so a 23 or 25-hour day is 23 or
25 hourly buckets, and a week across a clock change is seven local days.

### Narrow screens (700 px and below)

A native menu (`select.ov-per-menu`, label "Period") with Day, Week, Month,
All time, Custom, followed by the pressed stepper alone (the other two
steppers and the two buttons are hidden). Picking Day, Week or Month in the
menu opens that span's rolling range; its stepper then steps (right into
the past, left back). With All
time or Custom picked, no stepper shows.

## The ranges

"Holds now" means the range shows the live (queued and running) requests,
adds them to the "All N" count, refreshes its totals as requests end, and
the zones strip shows the last 24 hours.

| Range | Address | Bounds | Buckets and axis | Holds now |
|---|---|---|---|---|
| Last 24 hours (default) | no `period`, or `period=24h` | 24 whole local hours ending with the current (partial) one | 24 hourly; labels every 6 h, the last "now" | yes |
| A day | `period=day&date=YYYY-MM-DD` | that day 00:00 to 24:00 | hourly (23 or 25 on a clock-change day); labels 00, 06, 12, 18 | when it is today |
| Last 7 days | `period=7d` | 7 × 24 hours ending with the current hour | daily: a partial first day, whole days, the last "Today" | yes |
| A week | `period=week&date=<its Monday>` | Monday 00:00 to the next Monday 00:00 | 7 daily; weekday labels; later days of this week are empty | when it is this week |
| Last 30 days | `period=30d` | 30 × 24 hours ending with the current hour | daily, 31 buckets, a label every 7th, the last "Today" | yes |
| A month | `period=month&date=YYYY-MM` | the 1st 00:00 to the 1st of the next month | daily (28 to 31); a label every 7th day from the 1st | when it is this month |
| All time | `period=all` | from the day of the first record to the end of today | daily; month starts (quarters past 120 days) | yes |
| Custom | `period=custom&from=YYYY-MM-DD&to=YYYY-MM-DD` | from-day 00:00 to the end of the to-day | one day: hourly; up to 8 days: weekdays; up to 62: every 7th; longer: months. At most 366 days | when the to-day is today |

The empty states name the range: "No requests today", "yesterday", "on
this day", "this week", "in that week", "this month", "in that month", "in
the last 7 days", "in this range", "yet".

Rules for Custom (unchanged): both days required, real dates, neither in
the future, from <= to, at most 366 days. A custom range that breaks a rule
is not drawn: the page shows the last 24 hours, the Custom button stays
pressed and the form says why.

An address that names a day, week or month that cannot be drawn is not
drawn either: the page shows the last 24 hours (the day stepper pressed)
and a warning line under the header says why:

- not a date: `"2026-02-30" is not a day: write it YYYY-MM-DD.` (a month
  reads `YYYY-MM`; a week or a month also reads any of its days, as older
  links wrote them);
- in the future: `The day 2026-12-05 is in the future.` (a week or month
  is in the future when it begins after today).

The ranges are computed in the browser, not on the server: the bounds are
local midnights of the viewer's zone, which the server does not know. The
server is only asked for millisecond bounds (below), which it already
checks.

Clicking Custom starts from the days of the range on screen (to today at
most): from the last 24 hours that is yesterday to today, from a past week
that week. Picking a rolling range or All time (a stepper's label, its
left arrow off the current unit, the menu) drops any date from the
address, so a range that holds now is always drawn with the live requests,
whatever was looked at before (an earlier bug: after a month view, the day
view hid the running requests).

## Data asked per range (no server change)

- Summary (`GET /api/requests/summary`): always `step=hour` over the range's
  bounds. Hourly ranges draw the answer as is; daily ranges fold the hours
  into the buckets locally (`foldLocal`). Ranges longer than 2,000 hours are
  asked in pieces of 2,000.
- Requests panel (`GET /api/requests`): a range that holds now asks
  `from` + `limit=8` (live rows included); a past range `from`, `to`,
  `limit=8`.
- Availability strip (`GET /api/nodes/availability`): a range that holds now
  asks the server's default (the last 24 hours); a past range asks its last
  local day, hour by hour.

## The address

`#/overview?period=<id>` with `date` for a day, week or month and
`from`/`to` for Custom. The stored default is written as no `period` at
all. The arrows always write a dated address, so a link to "Today" opened
tomorrow shows that same day (its stepper then says "Yesterday").

Older links keep working:

| Old link | Opens |
|---|---|
| `period=today` (build 98) | `day`, the day the link is opened |
| `period=yesterday` (build 98) | `day`, the day before the day the link is opened |
| `period=d2` ... `d6` (build 97's weekday buttons) | `day`, 2 to 6 days before the day the link is opened |
| `date=D` alone | `day&date=D` |
| `period=day` (no date) | `day`, today |
| `period=day&date=D` | the same (it is the new form) |
| `period=week` (no date) | `7d` |
| `period=week&date=D` (any day of the week) | `week`, that week (Monday to Sunday); this week is now drawn as This week, not as the last 7 days |
| `period=month` (no date) | `30d` |
| `period=month&date=YYYY-MM-DD` | `month`, that month; this month is now drawn as itself, not as the last 30 days |
| `period=7d`, `30d`, `24h`, `all`, `custom&from&to` | the same |
| an unknown `period` | the stored default |

Build 98 drew an older single day (from the stepper or a `d2`..`d6` link) as
a custom single day; such `custom&from=D&to=D` links still open as Custom.

## The stored default (Customize)

"Opens on" offers Last 24 hours, Today, Yesterday, Last 7 days, Last 30
days, All time (Today and Yesterday are relative to the day the page
opens). Custom is not offered: it has no days of its own. A stored `custom`
opens on the last 24 hours; a stored `day`, `week` or `month` (older pages)
opens on Today, Last 7 days or Last 30 days; a stored `d2` ... `d6` (build
97) opens on the last 24 hours. Nothing stored: Last 24 hours.

## What is checked, and what is not

The pure functions (every address form, old links, bad and future dates,
month ends, a leap February, a week across the year and across the end of
summer time, each stepper's label and steps) run under node in Los Angeles
time. The page tests draw it on a fake DOM: text, attributes, the address
after each click and the requests sent, including that a range that holds
now asks for the live requests after a past one. `TestUIOverviewHeaderLayout`
measures the header in headless Chrome on the fixture server:

| Range shown | One row (bar, buttons) |
|---|---|
| Last 24 hours, a day | from a 1280 px window |
| Custom with its form | from 1536 px |

The whole bar is shown and inside the header from 701 to 1280 px; at 700,
600 and 390 px the menu shows with only the pressed stepper (none for
Custom); nothing scrolls sideways at those widths. (At 320 px the page
already scrolls sideways by a few pixels because of the rail and the chart
axis, on any range; not part of this control.)

Not checked by anything but a person looking:

- how the pressed stepper and the disabled arrows look;
- the focus ring on the arrows inside the bar;
- how the wrapped rows look between 701 and 1280 px;
- the custom form's date inputs and Apply;
- screen-reader output of the bar and the menu.
