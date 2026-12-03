# The file-cache view after a scheduler restart (design note)

Status: implemented on this branch. Written against main `6e0b1da`.

## 0. Summary

The scheduler remembers, per node, the model file of the last load that became ready there
(`nodeState.lastFile`). That one fact is its whole view of what a node's page cache holds: it orders equal
nodes (a "warm" node first) and words the reload-from-cache line of a plan. It lives in memory only, so
after every scheduler restart each node shows "nothing loaded on this node since the scheduler started",
and no node counts as warm, although the nodes did not restart and still hold the files in their page
cache.

The change: the scheduler stores the fact per node, with the node's kernel boot id at the time, in the
learned-needs store it already has. After a restart a stored fact is used only while the node reports the
same boot id (it has not rebooted, so its page cache was not emptied by a reboot). A load that becomes
ready in the new run replaces it.

## 1. What happens today

- `internal/scheduler/state.go:387-390`: `nodeState.lastFile`, "" when none since the scheduler started.
- `internal/scheduler/lifecycle.go:319` (`healthy`): set to the profile's model file for every node of a
  load that became ready. Nothing else sets it; nothing stores it.
- Read in two places only:
  - `internal/scheduler/stable.go:47-50` `warmFor` -> `placer.Candidate.Warm`, which orders nodes
    WITHIN one class of equal nodes (`internal/placer/stable.go:22-34, 91-92`). Fit is decided on the
    exact budgets before any ordering: a set is a candidate only when it fits (`fitsSet`).
  - `internal/scheduler/reloadcache.go:252-257` (`reloadPlan`) -> `NodeReload.CacheLastFile`,
    `CacheOccupied`, `CacheNote` through `CacheFlag` (`reloadcache.go:120-131`). These are shown in plans
    (`/api/profiles` `reload_from_cache[]`, the model pages, benchmark step facts). They change no decision.
- There is no adoption of running loads at start: a launch the new scheduler does not hold is stopped
  (`internal/pool/pool.go` `checkOrphanLocked`). So after a restart no node has a ready load, and every
  `lastFile` is "" until a load becomes ready again.
- Live check (read-only `GET /api/profiles` on a running install): the note
  "nothing loaded on this node since the scheduler started; ..." appears for nodes that had no ready load
  since the last start, while other nodes name their last file.

## 2. Options considered

1. **The agent reports what its page cache holds per model file** (`internal/agent/filecache` can measure
   it with `mincore`). Exact, but a heartbeat change on every agent, a per-file scan of the share on every
   node, and an agent release; the agent package tests do not run on every development machine.
2. **The scheduler stores its own fact and re-checks it against the node's boot id** (chosen). Uses what
   exists: the learned-needs store (`internal/needstore`, one table per kind of row under its own
   migration ledger, written through the core's `needOps` outbox and `needWriter`), and the boot id the
   agents already send in every heartbeat (`boot_id`, kept by `internal/pool/pool.go` `heartbeat.BootID`).
   No agent change, no API change.

## 3. The change

1. `internal/needstore/lastfile.go` (new): table `needs_last_file (node PRIMARY KEY, file, boot_id, at)`
   under ledger `needs_lastfile_migrations`; `LastFile{Node, File, BootID, At}`, `PutLastFile`,
   `AllLastFile`. `Open` applies the ledger. Older releases never look at the table.
2. `core.Node.BootID`: the node's boot id from its agent's last heartbeat ("" when none), filled in
   `internal/pool/view.go` `nodeFromAgentLocked`.
3. Scheduler (`internal/scheduler/lastfile.go`, new, plus one-line hooks):
   - `restoreNeeds` also reads the stored rows into `schedCore.restoredLast`.
   - `healthy` records the file through `noteLastFile`, which sets `nodeState.lastFile`, drops the node's
     restored row, and (with a store) queues a write with the node's current boot id.
   - `lastFileOn(id)` is what `warmFor` and `reloadPlan` read: this run's fact, else the restored row when
     both boot ids are known and equal, else "".

The design was tried in a throwaway copy of this commit before it was written down: with it, the whole
`internal/scheduler`, `internal/needstore`, `internal/pool` and `internal/core` packages passed, and tests of
the restore (same boot, other boot, unknown boot, a live load replacing the restored fact, no change of any
profile's action) passed.

## 4. Why it is safe

- The fact only orders nodes inside a class of equal nodes that already fit, and words a display line.
  No accept, queue or refuse decision reads it, and no fit check does (`internal/placer/stable.go:31-34`).
  A wrong claim can at worst put a node first among equals or word the reload line as "this model".
- A claim is re-checked before use: the node must report the boot id it was stored under. A reboot (the
  usual way a page cache empties) makes it unused. An unknown boot id on either side makes it unused.
- A ready load in the new run always replaces the restored claim.
- A store that cannot be read only warns; the scheduler then starts as today.

## 5. Left out

- Exact per-file cache figures from the agent (option 1).
- A page-cache drop without a reboot (memory pressure, `POST /api/cache/evict` of a benchmark's cold step)
  is not seen, as today within one run.
- The scheduler machine's own node: its view entry carries no agent boot id, so its stored fact is not
  used after a restart.
- The wording of `CacheNoteUnknown` ("nothing loaded on this node since the scheduler started") stays: it
  is now shown when there is no fact from this run and no usable stored one.
- Rows of nodes that left are kept (one small row per node id) and never cleaned.
