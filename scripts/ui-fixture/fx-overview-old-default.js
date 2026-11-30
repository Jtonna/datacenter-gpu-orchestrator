// fx-overview-old-default.js: the Overview's Customize as an older page kept
// it, with the default period "week" (before the ranges of 30 Nov 2026).
// ui-exec loads it with "modules", before app.js; the page must open on
// 1 week (core/period.js defaultRange). It sends nothing to the server.
try { localStorage.setItem('potluck.overview.layout', JSON.stringify({ order: ['tokens', 'requests', 'zones'], hidden: [], period: 'week' })); } catch { /* no storage */ }
