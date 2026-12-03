# The client of each request (design note)

Status: built on `work/request-client-label`. Written against `2e40b5f`; revised after the owner's review (the first version read a custom `X-Client-Label` header; that is gone).

## The problem

Every row of the request log says who sent the request only as `caller` (an agent key's name, else the default user, usually `anonymous`) and `source_addr`. Programs on one machine (a coding agent, a script, a person's own tools) all look the same.

## The rule: only what the standard request already carries

Potluck supports the OpenAI-compatible API as it is and adds nothing a client must learn. The request log's `client` is:

1. the body's `user` field, when it is a string of 1 to 64 characters, each a letter, a digit, `.`, `-`, `_`, `:` or `/` (after trimming spaces);
2. else the first product of the `User-Agent` header, lowercased: the text before the first `/`; when the version after the `/` begins with a letter (`OpenAI/Python 3.63.0`, `OpenAI/JS 7.59.0`, the official SDKs), product and version joined with `-`; it must pass the same character rule;
3. else nothing (no `client` key in the JSON).

`/upstream/...` passthrough rows use rule 2 only: their body is not read.

### What clients send (measured against a recording server)

| Client | `User-Agent` | `user` in the body | `client` |
|---|---|---|---|
| pi 1.7.0 | `pi/1.7.0 (win32; node/v26.13.1; x64)` | not sent | `pi` |
| openai-python 3.63.0 | `OpenAI/Python 3.63.0` | when the script passes `user=` | `openai-python`, or the `user` |
| openai-node 7.59.0 | `OpenAI/JS 7.59.0` | when passed | `openai-js`, or the `user` |
| curl 8.17 | `curl/8.17.0` | when in the JSON | `curl`, or the `user` |
| Go's net/http | `Go-http-client/1.1` | | `go-http-client` |
| a browser | `Mozilla/5.0 (...)` | | `mozilla` |

None of these sent `OpenAI-Organization` or `OpenAI-Project` (they carry account ids such as `org-...`, not a program's name, and only when configured); the SDKs' `X-Stainless-*` headers are not a standard. Neither is read.

### About `user`

The OpenAI reference describes `user` as a stable identifier of the caller's end user. For chat completions it is now marked deprecated in favour of `safety_identifier` and `prompt_cache_key`, but it is still accepted, and completions and embeddings keep it. Clients and SDKs still send it, so it is the standard place for a program to name itself. Potluck only reads it: the body goes to the model server byte for byte, `user` included (llama-server ignores the field as far as we know).

### Rules

- **Never authorisation, never scheduling.** The name is computed in `trackRequest` and handed only to the request recorder: it does not reach the scheduler, the proxy, access checks, audit entries, roll-ups or metrics.
- **Nothing added or removed on the way.** No header is dropped or added because of it; the body is not changed.
- **Never logged raw.** No log line prints it; its character set cannot break a log line, an HTML attribute or a query.
- **A hint, not an identity.** Any client may send any `user` or `User-Agent`. An agent key remains the way to know who a caller is (`caller`).

## Stored, listed, shown

- Column `client` on `client_requests` (nullable), added as step 2 of the `usage_ext_migrations` ledger (`request_client`). JSON `"client"`, left out when empty. Set when the request arrives, never changed; refused rows carry it too.
- `GET /api/requests?client=<prefix>`: the rows whose client starts with it (case-sensitive; `_` and `%` are literal). A prefix that breaks the character rule or exceeds 64 characters answers 400.
- The Requests page has a **Client** column after "Sent by": the name as a link that narrows the page to it (`#/requests?client=<name>`), cut at its end past 16 characters with the whole name on hover, "–" when unknown. The table scrolls inside its own box, never the page. With `?client=` the page head reads "Client starts with <prefix>" and offers "Show every request".

### Upgrades and rollback

A build that knows only one ext step and opens a file at step 2 keeps its request log off (`NewerSchemaError`; the file is kept). Rolling back past this change pauses request history until the newer build runs again.

## Code

| Part | Files | Tests |
|---|---|---|
| Store and filter | `internal/usage/requests.go`, `query.go`, `schema.go` | `internal/usage/client_store_test.go` (`TestClientStore_*`); `ctx_test.go` no longer assumes one ext step |
| The body's `user` | `internal/proxy/extract.go` (`Extracted.User`, read with the model; the body is unchanged) | covered by the API tests |
| The rule, the filter parameter | `internal/api/client.go`, `requests.go`, `api.go` (three calls) | `internal/api/client_api_test.go` (`TestClientAPI_*`) |
| The page | `internal/api/ui/next/views/requests.js`, `core/requests.js`, `app.css` | `internal/api/ui_next_requests_client_test.go` (`TestUIClient_ColumnAndFilter`, at 1536 and 390 px) |

## Not in this change

- Totals per client in the roll-ups or on the Overview.
- Reading `safety_identifier` or `prompt_cache_key` (they are for end users and caching, not for naming a program).
