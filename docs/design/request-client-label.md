# A client label on each request (design note)

Status: planned for build. The tests are committed with this note; the code is not written yet. Written against `2e40b5f`.

## The problem

Every row of the request log (`GET /api/requests`, the Requests page) says who sent the request only as `caller` (an agent key's name, else the default user, usually `anonymous`) and `source_addr`. A program that sends many requests for different jobs from one machine (an agent runner, a batch script, a test harness) shows up as many identical rows: nobody can tell which job, step or tool sent which request, nor tell that program's traffic from a person's on the same machine.

## What exists today

| Piece | Where | What it gives |
|---|---|---|
| `caller`, `caller_kind` | `internal/api/requests.go` `trackRequest`; `internal/api/agents.go` `IdentifyAgent` | The name of the agent key the request carried (`Authorization: Bearer <key>` or `X-Agent-Key`), else the default user. One key per program tells programs apart, but a key is an access grant, not a per-job tag, and it is fixed for the program's life. |
| `source_addr` | `internal/api/requests.go` `callerOf` | The client's address. Same for every program on one machine. |
| `bench_run` | header `X-Bench-Run`, `internal/api/api.go` `benchRunHeader` | The closest pattern: a client header, checked (1 to 64 characters of letters, digits, `.`, `-`, `_`; anything else ignored), stored on the row, filterable (`?bench=yes|no`). But it is not only a tag: the scheduler uses it to tag and cancel a benchmark's own loads, and it switches off the live-timings rewrite. It must not be reused as a general label. |
| `X-Actor`, `X-Comment`, `X-Source` | `internal/audit/audit.go`, `internal/proxy/forward.go` `PotluckHeaders` | Audit headers for changes made through the API. Not read for `/v1` requests. Never passed on to the model server. |
| OpenAI `user` body field, `User-Agent` | not read | Nothing. |
| The Requests page | `internal/api/ui/next/views/requests.js` | A "Sent by" column showing `caller` (address on hover); no filter by caller in the page. The API has `?caller=` (exact match). |

## The design

A client may send one header:

```
X-Client-Label: <label>
```

- **Value.** After trimming spaces: 1 to 128 characters, each a letter, a digit, `.`, `-`, `_`, `:` or `/`. Anything else (too long, a space, any other character, non-ASCII) is ignored: the request is served exactly as without the header and logged without a label. No error is returned, as for `X-Bench-Run`.
- **Meaning.** Free text chosen by the client, for people reading the log. A hierarchy such as `tool/job/step/worker` works well with the prefix filter below. Potluck gives it no meaning.
- **Stored.** On the request row as `client_label` (a nullable column added through the `usage_ext_migrations` ledger, step 2, `request_client_label`). In the JSON of `GET /api/requests`, `GET /api/requests/{id}` and the requests topic as `"client_label"`, left out when empty. It is set when the request arrives and never changes. Refused requests (an unknown model, a full queue) and `/upstream/...` inference requests carry it too.
- **Filter.** `GET /api/requests?client=<prefix>` lists the rows whose label starts with `<prefix>` (case-sensitive; every character literal, so `_` and `%` are not wildcards). The prefix must itself be a valid label, else 400. Empty means no filter.
- **Page.** The "Sent by" cell shows the label under the caller (shortened like the caller, whole on hover). `#/requests?client=<prefix>` narrows the page to that prefix; its head says "Client label starts with <prefix>" and offers "Show every request".

### Rules

1. **Never authorisation, never scheduling.** The label is read in one place (`trackRequest`) and handed only to the request recorder. It is not given to the scheduler, the proxy, access checks, audit entries, roll-ups or metrics. It cannot change which model or zone serves a request, its queue position, its limits, or whether it is allowed.
2. **Never passed on.** `X-Client-Label` joins `PotluckHeaders` in `internal/proxy/forward.go`, so the model server never sees it, and the request body is never changed because of it.
3. **Never logged raw.** No log line is added for it. Its character set (no spaces, quotes, `=`, control characters or newlines) means it cannot break a log line, an HTML attribute or a query even where it is printed.
4. **Generic.** No caller is special. Any client may set any label; two clients may use the same one. It is a hint for readers, not an identity: an agent key remains the way to know who a caller really is.

### Upgrades and rollback

The column is added with the same mechanism as `ctx`: an older build never names it. One effect to know: a build that knows only one ext step and opens a file at step 2 treats it as written by a newer scheduler and keeps its request log off (the file is kept as it is; see `NewerSchemaError` in `internal/usage/schema.go`). Rolling back past this change therefore pauses request history until the newer build runs again. Builds before the ext ledger (which know `usage_migrations` only) are not affected.

## Work

| # | Part | Files | Tests (committed) |
|---|---|---|---|
| 1 | Store and filter the label in the request log | `internal/usage/requests.go`, `internal/usage/query.go`, `internal/usage/schema.go` | `internal/usage/clientlabel_store_test.go` (`TestClientLabelStore_*`); `internal/usage/ctx_test.go` was made independent of the number of ext steps |
| 2 | Read the header, the `client` parameter, never forward it | new `internal/api/clientlabel.go`, `internal/api/requests.go`, `internal/proxy/forward.go` | `internal/api/clientlabel_api_test.go` (`TestClientLabelAPI_*`) |
| 3 | Show and filter it on the Requests page | `internal/api/ui/next/views/requests.js`, `internal/api/ui/next/core/requests.js` | `internal/api/ui_next_requests_client_label_test.go` (`TestUIClientLabel_*`) |

Part 2 needs part 1. Part 3 needs neither to pass its test (it draws rows from a fake answer) but is only useful with them.

## Not in this change

- A label column in the summary roll-ups, or totals per label.
- Reading the OpenAI `user` body field as a label (it would need the body parsed for a field the proxy does not otherwise read; a header costs nothing).
- A per-label view on the Overview.
