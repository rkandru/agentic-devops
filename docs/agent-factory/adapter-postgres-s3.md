# Postgres Store and S3 ArtifactStore

Back to [README](README.md). Column meanings: [run-lifecycle-and-store.md](run-lifecycle-and-store.md#postgres-runs-columns).

**Files covered:** `src/factory-dispatcher/postgres/store.go`, `src/factory-dispatcher/s3store/store.go`, `src/factory-dispatcher/s3store/store_test.go`.

## Postgres Store (`postgres/store.go`)

The Dispatcher has its own database `factory_dispatcher` (role `factory_dispatcher`) on the shared Postgres in namespace `agentic`, separate from kagent's. Created by `scripts/factory-dispatcher-deploy.sh` ([deploy-and-ops.md](deploy-and-ops.md)). Connection: `pgxpool` from `DATABASE_URL`.

### Schema management (`schema`, lines 20-50; `Open`, line 56)

There is no migration tool. At every startup `Open` runs the whole `schema` string in one `Exec`:

- `CREATE TABLE IF NOT EXISTS runs` / `submissions`
- `ALTER TABLE runs ADD COLUMN IF NOT EXISTS ...` for columns added later (`turn_started_at`, `ci_rounds`, `submission_id`, `summary`, `branch`, `finished_at`, `session_deleted_at`)
- `CREATE UNIQUE INDEX IF NOT EXISTS runs_token ON runs (token)`
- `DROP INDEX IF EXISTS runs_one_active_per_ticket` (old index) then `CREATE UNIQUE INDEX IF NOT EXISTS runs_one_unfinished_per_ticket ON runs (repo, ticket_number) WHERE state IN ('claimed','implementing','awaiting-ci')`

To add a column: append another `ALTER TABLE ... ADD COLUMN IF NOT EXISTS` line (with a default if `NOT NULL`), add it to `runColumns` and `scanRun` if the Dispatcher reads it. Dropping or renaming columns needs a manual step. Startup fails (`apply schema: ...`) if the database is unreachable.

### Methods and their SQL guards

State strings used in SQL: `claimed`, `implementing`, `awaiting-ci`; the "unfinished" set is those three.

| Method (line) | SQL effect | Guard / error |
|---|---|---|
| `CreateRun` (64) | `INSERT` with state `claimed` | unique violation (code 23505) from either index -> `dispatcher.ErrActiveRun` |
| `SetImplementing` (77) | `UPDATE ... SET session_id, turn_started_at, state = CASE WHEN state='claimed' THEN 'implementing' ELSE state END WHERE id` | the CASE means a Run that finished (or moved to awaiting-ci) meanwhile keeps its state but still gets the Session id; `RowsAffected != 1` -> `no run <id>` |
| `AwaitCI` (110) | state `awaiting-ci`, `submission_id`, `summary` `WHERE state IN ('claimed','implementing')` | else error `run <id> is unknown or not on a Turn` |
| `StartCIRound` (125) | state `implementing`, `ci_rounds+1`, `turn_started_at` `WHERE state='awaiting-ci'` | else `run <id> is unknown or not awaiting CI` |
| `ActiveRuns` (140) | `SELECT` unfinished, `ORDER BY created_at` | - |
| `LatestRun` (160) | newest by `created_at DESC, id DESC` for repo+ticket | no row -> `ErrUnknownRun` |
| `RunByToken` (171) | by `token` | no row -> `ErrUnknownRun` |
| `AddSubmission` (180) / `Submission` (188) | insert / select by `run_id` and `id` | no row -> `ErrUnknownSubmission` |
| `FinishRun` (200) | state, `finished_at` `WHERE id AND state IN (unfinished)` | else `run <id> is unknown or already finished` |
| `RunsToReap` (215) | terminal Runs with `session_id <> ''`, `session_deleted_at IS NULL`, `COALESCE(finished_at, created_at) < cutoff`, oldest first | Runs finished before `finished_at` existed count as finished at creation |
| `MarkSessionDeleted` (238) | `session_deleted_at = now()` | `RowsAffected != 1` -> error |

Why the guards: each transition is a conditional `UPDATE`, so concurrent callers (a tool call and a sweep) cannot both move a Run; the loser gets an error instead of corrupting state. `scanRun` (94) maps NULL `turn_started_at` to the zero time, which disables the active-time limit for that Run.

Pool settings, retries and SSL are defaults; the deploy script's URL uses `sslmode=disable` (in-cluster).

## S3 ArtifactStore (`s3store/store.go`)

| Item | Behaviour | Line |
|---|---|---|
| `Config` | `Bucket` (required), `Prefix`, `Region`, `Endpoint` (S3-compatible servers; also switches to path-style addressing), `AccessKeyID`/`SecretAccessKey` | 18-29 |
| `New` validation | bucket empty -> error `s3store: bucket is required`; exactly one of the two keys set -> `set both AccessKeyID and SecretAccessKey, or neither`; both empty means the AWS SDK default credential chain | 40-45 |
| prefix | a non-empty prefix gets a trailing `/` added | 46-49 |
| connection | `New` makes no request, so a wrong bucket or credentials show up on the first `Put` | 38 |
| `Put(key, data)` | `PutObject` at `prefix + key`; error `put <key>: ...` | 69-77 |
| `Get(key)` | `GetObject`, read all; error `get <key>: ...` (a missing key is an error, not `nil`) | 80-87 |

Effective key example: `factory-local/runs/rkandru/factory-sandbox/3/run-ab12cd34ef56/result.json`.

No retries beyond the SDK defaults, no per-call timeout (other than the caller's context), no overwrite protection (`finish` is meant to overwrite). Region matters: the live bucket is in `ap-southeast-2`, far from the homelab (writes slow; see [live-findings.md](live-findings.md)). The IAM user is limited to `factory-local/*` (`deploy/kagent-install/iam-policy.json`); lifecycle: `runs/` 180 days, `substrate/` 14 days.

### Tests (`s3store_test`, needs Docker; SeaweedFS container `chrislusf/seaweedfs:latest`, unpinned, via `dispatchertest.StartS3`)

| Test (line) | Checks |
|---|---|
| `TestPutWritesToTheConfiguredBucketAndPrefix` (75) | object lands at `prefix + key` |
| `TestGetReturnsWhatPutStoredAndFailsForAMissingKey` (106) | round trip; missing key errors |
| `TestPrefixWithoutATrailingSlashStillSeparatesTheKey` (123) | slash added |
| `TestHalfAPairOfKeysIsAConfigError` (141) | config validation |
