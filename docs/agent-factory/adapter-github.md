# GitHub adapter (Forge)

Back to [README](README.md). Port definition: [run-lifecycle-and-store.md](run-lifecycle-and-store.md).

**Files covered** (`src/factory-dispatcher/github/`): `app.go`, `client.go`, `git.go`, `forge.go`, `forge_test.go`.

The Dispatcher acts as a **GitHub App** (`rkandru-agent-factory`), installed only on the opted-in repos. Permissions (ticket 02): Contents and Pull requests write, Issues write, Checks and Actions read, plus implicit Metadata read. It is the only writer to GitHub (ADR 0003).

## Authentication (`app.go`)

```mermaid
sequenceDiagram
  participant F as Forge call
  participant A as appAuth
  participant G as api.github.com
  F->>A: token(repo)
  alt cached and more than 5 min left
    A-->>F: cached installation token
  else
    A->>A: sign App JWT (RS256, iat now-1m, exp now+9m, iss appId)
    A->>G: GET /repos/repo/installation (Bearer App JWT)
    A->>G: POST /app/installations/id/access_tokens
    A-->>F: token (cached per repo until expiry)
  end
```

| Detail | Behaviour | Line |
|---|---|---|
| private key | PEM, PKCS#1 or PKCS#8 RSA; anything else is an error at startup | `app.go:49-66` |
| token cache | one installation token **per repo**; renewed when less than 5 min remain | 23,93 |
| lock | one mutex around the whole lookup including the two network calls, so a slow mint delays token lookups for other repos | 91-92 |
| failures | `find the App's installation on <repo>: ...` (App not installed there) or `mint an installation token for <repo>: ...` | 104,111 |

## HTTP client (`client.go`)

| Item | Behaviour | Line |
|---|---|---|
| headers | `Accept: application/vnd.github+json` (override for raw file reads), `X-GitHub-Api-Version: 2022-11-28`, `Authorization: Bearer <token>` | 59-64 |
| non-2xx | `*APIError{Method, Path, Status, Body}`, body cut at 512 bytes; `isNotFound` tests for 404 | 25-38,77-83 |
| pagination | `getAll` follows `Link: rel="next"` until none | 104-122 |
| timeout | 60 s per request (`newHTTPClient`) | 129 |
| retries / rate limits | none. A 403/429 is just an error and the sweep tries again next interval | - |

## Methods

| Port method | GitHub calls | Conditions / notes | Line |
|---|---|---|---|
| `ListTickets(repo, label)` | `GET /repos/{r}/issues?state=open&labels=<label>&sort=created&direction=asc&per_page=100` (paged); then per issue: comments (paged) and `dependencies/blocked_by` (paged) | issues that are pull requests are skipped (`pull_request` present). **Any error on any one issue aborts the whole list** (returns `nil, err`). | 149-171 |
| `GetTicket(repo, n)` | `GET /repos/{r}/issues/{n}` then the same comments and dependencies reads | open or closed (`Closed = state == "closed"`) | 174-180 |
| ticket assembly (`ticket`) | comments -> `Comment{Author: login, Body}`; labels -> names | **all comments**, including the Dispatcher's own | 98-146 |
| Blocking Edges | each `blocked_by` entry: `closed` -> dropped; `open` and `repository_url` ends with `/repos/<repo>` -> `BlockedBy` gets its number; `open` in another repo -> **error** `... is blocked by #N in another repository (...), which the factory does not support` | 132-145 |
| `ReplaceLabel(remove, add)` | `POST .../issues/{n}/labels {labels:[add]}` first, then `DELETE .../labels/{remove}` (404 ignored) | add before remove so a Ticket never has neither (the Dispatcher cancels a Run the first time it sees `agent-running` missing); the two calls are not atomic | 185-195 |
| `Comment` | `POST .../issues/{n}/comments` | | 198 |
| `DefaultBranchHead` | `GET /repos/{r}` for `default_branch`, then `BranchHead` | error if the branch is missing | 203-216 |
| `BranchHead(repo, branch)` | `GET /repos/{r}/git/ref/heads/{branch}` | 404 -> `ok=false`, no error | 229-243 |
| `ReadFile(repo, path)` | `GET /repos/{r}/contents/{path}` with `Accept: application/vnd.github.raw+json`, no `ref` (so the default branch, whatever its name) | 404 -> `ok=false` | 247-260 |
| `SubmissionPaths` | git (below): fetch bundle into a scratch ref, `git log --format= --name-only --no-renames -m -z <base>..<ref>` | NUL-separated paths; scratch ref deleted afterwards | 265-285 |
| `PushSubmission` | git: fetch bundle, `git push -q <remote> <sha>:refs/heads/<branch>` | **not forced**: existing branch must fast-forward; pushing the same commit twice is a no-op | 290-305 |
| `UpsertPullRequest` | see below | | 316-359 |
| `CheckRuns` | see below | | 377-424 |

### Pull requests (`UpsertPullRequest`)

| Condition | What happens | Line |
|---|---|---|
| `GET /repos/{r}/pulls?state=open&head=<owner>:<branch>` finds none | `GET /repos/{r}` for the default branch, then `POST /pulls` with title, body, head, base, `draft` as requested | 322-338 |
| one exists | `PATCH /pulls/{n}` with title and body (always), and if its `draft` differs from the request: GraphQL `markPullRequestReadyForReview` or `convertPullRequestToDraft` on its `node_id` (REST cannot change draft state) | 339-356 |
| GraphQL returns `errors` | error `github graphql: <first message>` | 361-374 |
| result | `Number` and `URL` filled in | 357-358 |

Only **open** PRs are matched: after a merge or close, the next Submission on that branch opens a new PR. The PR is "authored by the App" simply because the installation token creates it.

### Check runs (`CheckRuns`)

`GET /repos/{r}/commits/{sha}/check-runs?per_page=100` (paged). For each requested name, take the run with the **highest id** having that name:

| Latest run for the name | Result |
|---|---|
| none, or `status != completed` | `pending` |
| `completed` and conclusion `success`, `neutral` or `skipped` | `passed` |
| `completed`, any other conclusion (`failure`, `cancelled`, `timed_out`, `action_required`, ...) | `failed`, with `LogTail` |

`logTail`: `GET /repos/{r}/actions/jobs/{id}/logs` (for Actions the check run id is the job id); if that errors or is blank, falls back to the check's own `output.title/summary/text`; then keeps the last 16 KiB and trims whitespace. The Dispatcher trims to 4 KiB later ([ci-rounds-and-handoffs.md](ci-rounds-and-handoffs.md)).

## Git work (`git.go`)

Bundles are "thin" (`HEAD ^base`): applying one needs the base commit's objects. So the Forge keeps one **bare clone per repo** under `GIT_CACHE_DIR` (`/var/cache/factory`, an `emptyDir` in the pod) as `<owner>__<repo>.git`.

| Step (`withRepo`, `git.go:39-71`) | Detail |
|---|---|
| lock | one mutex per repo; two operations on the same repo run one at a time |
| init | `git init --bare` if the directory does not exist |
| credentials | installation token as `Authorization: Basic base64("x-access-token:<token>")` via `GIT_CONFIG_COUNT/KEY_0/VALUE_0=http.extraheader` in the environment, not on a command line |
| refresh | `git fetch -q --no-tags <remote> +refs/heads/*:refs/remotes/origin/*` before every use |
| `fetchBundle` | writes the bundle to a temp file, `git fetch -q --no-tags <file> HEAD:refs/submissions/<rand>`; error text `read the bundle (does it build on a commit of the repo?): ...` if prerequisites are missing; returns the ref and its SHA |

`PushSubmission` does not know the Run's base commit: it only needs the bundle's prerequisites to exist in the cache. A bundle built on some other commit of the repo (for example current `main`) would be accepted and pushed if it is a fast-forward of the branch or the branch does not exist yet.

The cache is lost on pod restart and rebuilt on first use (full fetch).

## Cost per sweep

Per sweep and repo: 1 list call + (2 reads per listed Ticket) for `ready-for-agent`; the same for each of the three Hand-off labels; 1 `GetTicket` (+2 reads) per unfinished Run and per blocker; check-run reads per `awaiting-ci` Run. The installation token is cached. There is no conditional-request caching or backoff, and tool calls add a `GetTicket` each. See [roadmap](roadmap.md) (rate limits).

## Tests (`forge_test.go`, no network; fake API server plus real local git remotes)

| Test (line) | Checks |
|---|---|
| `TestTicketsCarryOpenBlockingEdgesAndComments` (109) | open blocker kept, closed dropped, PRs skipped, comments carried; a blocker in another repo fails `GetTicket` |
| `TestGetTicketReturnsClosedTickets` (144) | `Closed` set |
| `TestReplaceLabelAddsBeforeRemoving` (155) | POST before DELETE; 404 on delete tolerated |
| `TestReadFileUsesTheDefaultBranch` (172) | no `ref` parameter; missing file is `ok=false` |
| `TestSubmissionPathsAndPush` (190) | renames show both ends; added-then-removed path still listed; push; repeat push no-op; bundle on unknown base refused |
| `TestUpsertPullRequestCreatesThenMarksReady` (249) | create draft on default branch; then GraphQL ready mutation |
| `TestCheckRuns` (292) | failed with log tail, passed, in-progress and unreported both pending |
| `TestInstallationTokenIsCachedAndAuthenticatesAsTheApp` (318) | one mint for three calls; JWT has three parts |

Not covered by tests: pagination across pages, GraphQL `convertPullRequestToDraft`, `DefaultBranchHead` error paths, the log fallback.
