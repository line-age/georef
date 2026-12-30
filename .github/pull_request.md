# feat(image-service): implement IIIF image service (#1)

## Summary

Implements the full IIIF image service described in issue #1. The service takes
scanned maps in (JPEG or TIFF) and puts IIIF images and georeference annotations
out — entirely self-hosted, with no runtime dependency on allmaps.org.

This PR adds everything from the initial scaffold to a production-ready service:
upload pipeline, conversion worker, IIIF proxy, GitHub OAuth, S3 storage, per-sheet
visibility with a management UI, login/logout UI, and the full supporting
infrastructure (CI, Dockerfile, Helm chart, migrations, OpenAPI spec, and
documentation).

---

## What was built

### Upload pipeline

A single `POST /sheets` endpoint accepts JPEG or TIFF scans up to 1 GB (default).
The server streams the upload directly to storage in one pass, computing the
SHA-256 checksum and byte count without buffering the file in memory. The sheet
is inserted with `status = 'processing'` and the client receives `202 Accepted`
with a stable IIIF base URL and manifest URL immediately — before conversion
starts. An optional `public` field (default `true`) sets the sheet's initial
visibility.

Key commits:
- `49796d8` — sheet CRUD and IIIF proxy endpoints
- `c703840` — `OriginalScanPath` added to `Store` interface
- `9b006f8` — TIFF content-type detection via magic bytes (not file extension)
- `897e773` — `public` field in upload form and API

### Conversion worker

A separate worker process polls Postgres using `SELECT … FOR UPDATE SKIP LOCKED`,
so the `sheets` table is the job queue with no additional infrastructure. The
worker streams the original scan to a local temp file (required because vips
cannot read `s3://` URIs), runs `vips tiffsave --tile --pyramid`, then streams
the result to storage. Conversion time is logged as `convert_ms` on every
successful job.

Key commits:
- `b9a3f2d` — worker package
- `38bd077` — bounded retry; `MAX_CONVERSION_RETRIES` wired end-to-end
- `ea914e9` — S3 fix: stream through `OpenOriginalScan` to a local temp file
  before calling vips (vips cannot read `s3://` paths directly)

### IIIF proxy and status routing

Every IIIF request (`/iiif/{id}/info.json`, tiles, manifest) goes through a
status check before anything reaches the image server:

| Sheet state | Response |
|---|---|
| Unknown ID | `404 Not Found` |
| Deleted | `410 Gone` (ID never reused) |
| `processing` | `503 Service Unavailable` + `Retry-After` |
| `failed` | `404 Not Found` |
| `ready`, `public=false`, no auth | `401 Unauthorized` |
| `ready`, accessible | Streamed from Cantaloupe |

The `info.json` proxy rewrites both `@id` (Image API v2) and `id` (v3) from
Cantaloupe's internal address to the public URL. Tile responses are streamed
without buffering. A TTL cache (default 5 s) covers the status lookup so a
viewer panning across dozens of tiles does not hit Postgres on every request.
The cache is invalidated immediately on delete so `410` is returned as soon as
the delete completes, not after the TTL elapses.

`Cache-Control` is `private` when `IIIF_AUTH_REQUIRED=true` or when the sheet
is private (`public=false`); otherwise `public`.

Key commits:
- `da9c756` — streaming reverse proxy
- `4c8193b` — IIIF Presentation v3 manifest builder
- `2fe211c` — TTL cache for sheet status lookups
- `8d59a47` — cache invalidation on delete; `@id`/`id` v2/v3 rewrite; private sheet 401
- `897e773` — per-sheet `Cache-Control` based on `public` column
- `62d20e1` — drain non-200 upstream bodies; validate canvas dimensions from info.json

### GitHub OAuth and team-gate middleware

Write endpoints and the management page require a GitHub session in an allowed
team (`GITHUB_ALLOWED_TEAMS`). The OAuth flow uses CSRF-safe state nonces stored
in a signed cookie session. Team membership is checked once at login via the
GitHub teams API (paginated); subsequent requests check only the session flag.
`SESSION_MAX_AGE` is enforced at both the browser cookie level and in the signed
session data, so a client cannot extend a session by reissuing the cookie.

An `IIIF_AUTH_REQUIRED` switch gates IIIF reads globally. When on, every IIIF
request must present either a GitHub session or an `Authorization: Bearer
<API_TOKEN>` header. Per-sheet private sheets (`public=false`) enforce
the same credential check even when `IIIF_AUTH_REQUIRED=false`. The service
credential is accepted for read access only — it cannot upload or delete sheets.
The token comparison uses `crypto/subtle.ConstantTimeCompare` to prevent timing
attacks.

`AUTH_REQUIRED` and `IIIF_AUTH_REQUIRED` are independent flags. See `docs/auth.md`
for the full matrix of combinations. Set `AUTH_REQUIRED=false` to bypass all auth
middleware without removing GitHub config — useful for local testing.

Auth middleware naming follows the principle of self-documenting identifiers:
- `RequireLogin` — rejects API requests without a valid session (401 JSON)
- `RequireLoginRedirect` — redirects browser page requests to `/auth/login?next=<path>`
- `RequireIIIFAuth` — gates IIIF endpoints; passthrough when `IIIF_AUTH_REQUIRED=false`
- `IsLoggedIn(r)` — returns true if the request carries a valid session
- `IIIFAuthEnabled()` — reports whether global IIIF auth is on

After a successful login the user is redirected to the page they came from via
a `next` query param stored in the session during the OAuth flow.

Key commits:
- `c57670c` — GitHub OAuth and team-gate middleware
- `ea914e9` — `RequireIIIFAuth` and service credential
- `70b1028` — `AUTH_REQUIRED` toggle
- `8d59a47` — `SESSION_MAX_AGE` enforced at both cookie and signed-session level
- `a2572f0` — auth API rename; rs/cors integration; `RequireLoginRedirect`; next-param redirect

### Per-sheet visibility

Sheets default to public. The uploader can set `public=false` at upload time via
the form or API. Visibility can be toggled at any time via `PATCH /sheets/{id}`.

- `public` is a `BOOLEAN NOT NULL DEFAULT TRUE` column on the `sheets` table
  (migration `004`).
- `POST /sheets` multipart form: optional `public` field — empty or omitted →
  `true`; explicit `false` → false.
- `PATCH /sheets/{id}`: all fields are pointer types — omit any field to leave it
  unchanged; set it to update. `public` can be toggled without sending title or
  any other field.
- `GET /sheets`, `GET /sheets/{id}`: `public` field is included in every
  `sheetResponse`.

Key commits:
- `897e773` — full implementation: migration, queries, model, API, IIIF gating
- `2d0a87a` — PATCH reimplemented with pointer fields for true partial update

### Sheet management page

`GET /manage` (requires write session, redirects to login otherwise) lists all
non-deleted sheets in a table: title, status badge, public/private badge, manifest
link, created date, and a toggle button. The toggle calls `PATCH /sheets/{id}`
inline — no page reload; the badge and button label update in place. Pagination
via `?limit=&offset=` query params.

Key commits:
- `897e773` — management page handler, template, and route
- `22e3331` — shared nav bar on upload and manage pages

### CORS

IIIF endpoints include CORS headers so browser-based IIIF viewers (Allmaps
Editor, Universal Viewer, Mirador) can fetch manifests, `info.json`, and tiles
cross-origin. The allowed origins are configured via `CORS_ALLOWED_ORIGINS`
(default: `*`). When specific origins are listed, the matching `Origin` is
echoed back and `Vary: Origin` is added so CDNs key their cache correctly.
Preflight `OPTIONS` requests are handled before any auth middleware.

Note: `CORS_ALLOWED_ORIGINS=*` disables credentialed requests (CORS spec
forbids `Allow-Credentials: true` with a wildcard). Cross-origin viewers cannot
authenticate, so private sheets return `401` for all cross-origin requests when
`*` is set. Use an explicit allowlist to serve private sheets cross-origin.

Key commits:
- `8d59a47` — configurable CORS via `CORS_ALLOWED_ORIGINS`
- `2c4ce8c` — replace hand-rolled CORS middleware with `github.com/rs/cors`

### Upload form with progress and login UI

A minimal browser upload form at `GET /` renders via Go's `html/template`. It
uses `XMLHttpRequest` (not `fetch`) so it can listen to `upload.progress` events
and show a live progress bar during upload. After upload it polls
`GET /sheets/{id}` every 3 seconds until the sheet reaches `ready` or `failed`.
A visibility selector (Public / Private) is included in the form. All API data
rendered into HTML is passed through an `escapeHTML()` helper to prevent XSS.

When auth is enabled and the user is not logged in, the upload form is hidden
and replaced by a login prompt. Both pages show a Login / Logout link in the nav.

Key commits:
- `576ad5f` — web upload form
- `70b1028` — XHR progress bar
- `8d59a47` — XSS fix via `escapeHTML()` DOM round-trip helper
- `897e773` — visibility selector in upload form
- `2f8ec31` — login prompt, login/logout nav links

### Interactive API docs

A Swagger UI page at `GET /docs` lets you browse and try every endpoint in the
browser without any extra tooling. The raw OpenAPI spec is at
`GET /docs/openapi.yaml`. The spec is embedded in the binary at build time so
there are no external files to deploy.

Key commits:
- `02db723` — Swagger UI served at `/docs`; spec embedded with `//go:embed`
- `4affb51` — OpenAPI tags to separate Web, Auth, Sheets, and IIIF endpoints

### IIIF version handling

The service uses two independent IIIF specs that version separately:

- **Presentation API v3** — the manifest format. Fixed at v3 because Allmaps
  requires it. Changing this needs a code edit.
- **Image API v2 (default)** — tiles and `info.json`, served by Cantaloupe.
  Controlled by the `IIIF_IMAGE_API_VERSION` config. Can be switched to v3
  without any code change.

Key commits:
- `183cb83` — version-correct JSON tags in the manifest service descriptor
- `8d59a47` — rewrite both `@id` (v2) and `id` (v3) in `info.json` proxy

### S3 storage backend

A switchable storage backend (`STORAGE_BACKEND=filesystem` or `s3`). The S3
backend uses `aws-sdk-go-v2` with `feature/s3/manager` for streaming uploads and
`UsePathStyle=true` for MinIO compatibility. Credentials come from the standard
AWS credential chain. A MinIO testcontainer integration test covers all `Store`
interface methods.

Key commits:
- `ea914e9` — S3 storage backend and integration test

### Infrastructure

- **CI** (`5d7427f`) — lint (`golangci-lint v2`), unit tests, and Docker image
  build on every push
- **Dockerfile** (`8da8560`) — multi-stage build; server and worker as separate
  targets; `entrypoint.sh` runs migrations before the server starts
- **Helm chart** (`6165946`) — `deploy/chart/` with server, worker, Cantaloupe,
  ingress, and persistent volume templates
- **Migrations** (`175c5bf`) — four up migrations plus `.down.sql` rollback files
  for all; `001` creates `sheets`, `002` adds `retry_count`, `003` fixes the
  claimable index, `004` adds the `public` visibility column

---

## Bug fixes

Issues identified in review cycles and resolved:

1. **IIIF cache not invalidated on delete** — deleted sheets were served from
   the TTL cache for up to 5 s. The cache entry is now evicted immediately on
   `DELETE /sheets/{id}`.
2. **Missing `Cache-Control` on manifest** — `serveManifest` was not setting the
   header present on tile and `info.json` responses.
3. **DB credentials not URL-encoded in `entrypoint.sh`** — special characters in
   passwords broke the postgres DSN.
4. **CORS missing from IIIF routes** — browser viewers were blocked by missing
   `Access-Control-Allow-Origin`. Added configurable CORS middleware.
5. **`MaxBytesReader` blocked files at the size limit** — the reader limited the
   whole multipart body, including boundary bytes and form fields. `MULTIPART_FORM_OVERHEAD`
   raised from 1024 to 8192 bytes to cover real-world multipart boundaries.
6. **OAuth secrets not validated at startup** — missing `SESSION_KEY` or
   `GITHUB_CLIENT_SECRET` caused silent failures at callback time.
7. **`SESSION_MAX_AGE` only applied to cookie, not signed session** — added
   `cookieStore.MaxAge(sessionMaxAge)` to enforce the limit in the session data.
8. **`info.json` identifier rewrite only handled Image API v2** — the proxy now
   rewrites whichever key (`@id` or `id`) Cantaloupe returns.
9. **Non-200 upstream bodies not drained** — HTTP/1.1 connections were torn down
   instead of returned to the pool on error responses. Added `io.Copy(io.Discard)`
   before returning errors in both `proxyRequest` and `FetchDimensions`.
10. **`FetchDimensions` accepted 0×0 canvas** — a corrupt pyramid TIFF or
    misconfigured image server returning 0 width/height now returns an error
    rather than producing an invalid manifest.
11. **Cache writes accumulated at TTL=0** — `Update` and `SoftDelete` wrote to
    the cache map even when caching was disabled, accumulating entries that were
    never evicted. Both now skip the cache write when `ttl==0`.
12. **Delete tombstone missing sheet ID** — the in-memory tombstone stored only
    `Status: deleted` with no ID, making audit logging impossible. ID is now
    preserved.
13. **XSS in upload form** — API data injected via `innerHTML` without escaping.
    Fixed with an `escapeHTML()` helper using a DOM `textContent` round-trip.
14. **`ProcessNext` commit error caused tight retry loop** — `return true, err`
    on a commit failure caused the worker to treat the job as processed, skipping
    the sheet forever. Fixed to `return false, err`.
15. **Shared cache pointer race** — `GetByID` returned the pointer from the cache
    directly; concurrent mutations could modify the cached value. Now returns a
    shallow copy.

---

## Configuration

All tuneable values are environment variables with documented defaults. See
`.env.example` for the full reference. Key variables:

| Variable | Default | Purpose |
|---|---|---|
| `AUTH_REQUIRED` | `true` | Set `false` to bypass auth without removing GitHub config |
| `GITHUB_CLIENT_ID` | — | Omit to disable auth entirely |
| `GITHUB_ALLOWED_TEAMS` | — | Comma-separated `org/team` slugs |
| `IIIF_AUTH_REQUIRED` | `false` | Gate all IIIF reads globally behind a session (independent of `AUTH_REQUIRED`) |
| `API_TOKEN` | — | Bearer token for server-side IIIF callers (read access only) |
| `CORS_ALLOWED_ORIGINS` | `*` | Comma-separated origins for IIIF CORS headers |
| `STORAGE_BACKEND` | `filesystem` | `filesystem` or `s3` |
| `MAX_UPLOAD_SIZE` | `1073741824` | 1 GB |
| `MULTIPART_FORM_OVERHEAD` | `8192` | Extra bytes above `MAX_UPLOAD_SIZE` for multipart boundary and fields |
| `MAX_CONVERSION_RETRIES` | `3` | Worker retry budget per sheet |
| `IIIF_STATUS_CACHE_TTL` | `5s` | Status lookup cache lifetime |
| `RETRY_AFTER_SECONDS` | `5` | Value of the `Retry-After` header on 503 |

---

## Documentation

| Doc | What it covers |
|---|---|
| `docs/auth.md` | OAuth flow, session design, `RequireLogin`, `RequireIIIFAuth`, `AUTH_REQUIRED` vs `IIIF_AUTH_REQUIRED` matrix, per-sheet visibility auth, setup guide |
| `docs/flows.md` | Upload, worker, retry, auth, and form flows with Mermaid diagrams; login-redirect and next-param behaviour |
| `docs/iiif-serving.md` | Status routing, proxy, manifest build, `Cache-Control` (global and per-sheet), CORS including wildcard/private-sheet incompatibility |
| `docs/image-service.md` | Architecture overview and design rationale |
| `docs/test-plan.md` | Manual end-to-end test plan covering all 12 test areas |
| `docs/openapi.yaml` | Full OpenAPI 3.1 spec for all endpoints |

---

## Key invariants maintained

1. A sheet's IIIF URL never changes after upload.
2. The original scan is never modified — the worker writes a separate pyramidal TIFF.
3. A deleted sheet ID is never reused — deleted sheets return `410`, not `404`.
4. Only `ready` sheets reach the image server.
5. The image server is internal only — no `ports:` mapping in docker-compose.
6. `info.json` always shows the public URL — the proxy rewrites the internal `@id`/`id`.
7. No environment values in this repo — credentials and deployment config live outside.

---

🤖 Generated with [Claude Code](https://claude.com/claude-code)
