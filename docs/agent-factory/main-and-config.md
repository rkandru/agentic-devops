# Process wiring and configuration

Back to [README](README.md).

**Files covered:** `src/factory-dispatcher/cmd/factory-dispatcher/main.go`, `settings.go`, `settings_test.go`.

## What `main` does (`main.go:40-118`)

| # | Step | On failure | Line |
|---|---|---|---|
| 1 | `loadSettings(os.Getenv)`: read and validate env | prints all problems at once, process exits 1 (`log.Fatal`) | 41-44 |
| 2 | root context cancelled on SIGINT/SIGTERM | - | 45 |
| 3 | read the GitHub App key file (`GITHUB_APP_KEY_FILE`) | exit | 48-51 |
| 4 | `github.New{AppID, PrivateKeyPEM, CacheDir}`: parses the RSA key | exit (key not PEM/RSA) | 52-55 |
| 5 | `pgxpool.New(DATABASE_URL)`, `postgres.Open` (runs the schema; this is the first real connection) | exit | 56-64 |
| 6 | `s3store.New{...}` (no network call) | exit (bucket empty, half a key pair) | 65-71 |
| 7 | `kagent.New{Addr, Namespace, CallbackBase, Issuer, Wake}` (lazy gRPC connect). `Wake` calls `d.Wake()` once `d` exists | exit if a required field is empty (defaults prevent that) | 75-88 |
| 8 | `dispatcher.DefaultConfig()` then override `Repos`, `SweepInterval`, `MaxConcurrentRuns`, `SessionRetention` | - | 89-91 |
| 9 | `dispatcher.New(cfg, forge, runtime, artifacts, store, realClock{})` | - | 92 |
| 10 | HTTP mux: `/mcp` -> factory tools, `/push/` -> kagent callback handler, `/healthz` -> 200 | - | 94-97 |
| 11 | `go ListenAndServe` and `go d.Serve(ctx)` | an error from either ends the process | 98-104 |
| 12 | wait for server error, sweep-loop error, or signal; then `srv.Shutdown` with a 20 s timeout | exit status 0 for signal/normal close; non-zero for other errors | 106-117 |

Notes:
- `/healthz` always answers 200; it does not check Postgres, GitHub or kagent. Both probes in the manifest use it.
- On shutdown the in-flight sweep is cancelled through the context. Anything half-done is finished by the first sweep of the next process ([recovery table](dispatcher-sweep-and-claim.md#restart-and-crash-recovery)).
- The listener is plain HTTP on `LISTEN_ADDR`; there is no TLS or authentication on `/mcp` or `/push/` (callbacks are authenticated by JWT, tools by Run token).
- The Run Limits (`ActiveTime` 60 min, `CIRounds` 3) and the default Protected Paths keep their `DefaultConfig` values; there is no env var for them.

## Environment variables (`settings.go:41-110`)

Error text for every problem is collected, so one start attempt reports all of them.

| Variable | Required | Default | Validation / error | Used for |
|---|---|---|---|---|
| `FACTORY_REPOS` | yes | - | `owner/name=agent[,owner/name=agent]`; blank -> `FACTORY_REPOS is required, as owner/name=agent[,...]`; malformed entry -> `FACTORY_REPOS entry "x" is not owner/name=agent`. Whitespace around entries is trimmed | opted-in repos and their kagent Agent name |
| `GITHUB_APP_ID` | yes | - | missing -> `GITHUB_APP_ID is required`; non-number or <= 0 -> `GITHUB_APP_ID "x" is not a positive number` | App JWT `iss` |
| `GITHUB_APP_KEY_FILE` | yes | - | `GITHUB_APP_KEY_FILE is required`; file read in `main` | path of the App private key |
| `DATABASE_URL` | yes | - | `DATABASE_URL is required` | Postgres |
| `S3_BUCKET` | yes | - | `S3_BUCKET is required` | Run Artifacts |
| `S3_PREFIX` | no | `factory-local/` | trailing `/` added by the store | key prefix |
| `AWS_REGION` | no | empty (SDK default chain) | - | S3 region |
| `S3_ENDPOINT` | no | empty (AWS) | non-empty enables path-style addressing | S3-compatible server |
| `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY` | no | empty | both or neither (error at `s3store.New`) | static IAM keys |
| `LISTEN_ADDR` | no | `:8080` | - | HTTP listen address |
| `SWEEP_INTERVAL` | no | `60s` | Go duration; unparsable or <= 0 -> `SWEEP_INTERVAL "x" is not a positive duration` | sweep period |
| `MAX_CONCURRENT_RUNS` | no | `1` | integer >= 1, else `MAX_CONCURRENT_RUNS "x" is not a positive number` | cap on unfinished Runs |
| `SESSION_RETENTION` | no | `168h` | Go duration >= 0; negative/invalid -> `SESSION_RETENTION "x" is not a duration of zero or more (0 keeps Sessions for ever)` | Session reaper |
| `GIT_CACHE_DIR` | no | `/var/cache/factory` (also `ENV` in the Dockerfile) | - | bare clones for bundles |
| `KAGENT_ADDR` | no | `kagent-controller.kagent.svc.cluster.local:8083` | - | A2A/Session gRPC |
| `KAGENT_NAMESPACE` | no | `kagent` | - | namespace of the Coder Agents (tenant = `ns/agent`) |
| `KAGENT_ISSUER` | no | `http://kagent-controller.kagent.svc.cluster.local:8083` | must match the JWT `iss` kagent signs | push JWT issuer; JWKS URL derived as `<issuer>/.well-known/jwks.json` |
| `CALLBACK_BASE` | no | `http://factory-dispatcher.factory.svc.cluster.local:8080` | the URL kagent can reach this process at, no trailing slash needed | push callback URL base; **must equal** what kagent can resolve, and the JWT `aud` is checked against `<CALLBACK_BASE>/push/<sessionId>` |

What the deployed manifest sets (`deploy/factory-dispatcher/dispatcher.yaml:45-66`): `FACTORY_REPOS` (filled by the deploy script, default `rkandru/factory-sandbox=coder`), `MAX_CONCURRENT_RUNS=3`, `SESSION_RETENTION=168h`, `GITHUB_APP_ID` from Secret `factory-github-app`, `GITHUB_APP_KEY_FILE=/secrets/github-app/private-key.pem`, `DATABASE_URL` from Secret `factory-dispatcher-db`, and `AWS_REGION`, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `S3_BUCKET` from Secret `factory-s3` (`envFrom`). Everything else uses the defaults above.

`settings.go:83-89`: an invalid `SWEEP_INTERVAL` still assigns the parsed (zero) value, but the returned error stops the process before it matters.

## What happens with bad config

| Problem | Result |
|---|---|
| env var missing/invalid | process exits at start with every message; the pod crash-loops |
| key file missing or not RSA PEM | exit at start |
| Postgres unreachable or wrong password | exit at `postgres.Open` |
| bucket wrong/unreachable, wrong S3 keys | **no error at start**; the first artifact `Put` fails (Run stays active; a `submit_changes` fails with `store the bundle: ...`) |
| kagent unreachable | no error at start; sweeps log errors, Runs can't start (`StartSession` fails -> Hand-off `ready-for-human`) |
| `CALLBACK_BASE`/`KAGENT_ISSUER` wrong | callbacks refused (401, logged `refused: ...`) or never arrive; Runs still progress by polling, delayed up to one interval |
| repo removed from `FACTORY_REPOS` while a Run is active | the Run is handed off at the next recovery (`resumeClaim`) only if it had no Session yet; Runs with a Session continue but `completeHandOffs` and the Frontier ignore the repo |

## Tests (`settings_test.go`)

| Test (line) | Checks |
|---|---|
| `TestSettingsDefaultsAndRepos` (18) | two-repo parsing with spaces; retention a week; sweep 1 min; max runs 1; listen `:8080`; prefix `factory-local/` |
| `TestSettingsRejectBadInput` (34) | table: missing/bad app id, missing database, no repos, malformed repo, bad sweep, negative retention, zero concurrency each name the variable |

`main.go` itself has no tests; the wiring is exercised live.
