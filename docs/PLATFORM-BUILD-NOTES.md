# Platform Build — Notes (running log)

Detailed per-step log for the build described in *Two Agents on a Hardened kagent
Platform*. Same format as [PHASE0-NOTES.md](./PHASE0-NOTES.md): decisions first,
then dated steps with the reasoning that produced them. Talos-repo procedures
live in `../talos` (MONITORING.md / NOTES.md are authoritative for
cluster/monitoring).

Companion research: the six pillar reports under [reports/](./reports/) and the
consolidated [platform-readiness.md](./reports/platform-readiness/platform-readiness.md).

## Goal

Stand up identity → gateway → runtime (Keycloak → agentgateway → kagent) on the
Talos homelab, then run **two agents that differ in exactly the way the research
argues about**:

| Agent | Path | What it demonstrates |
|---|---|---|
| `holmes-investigator` | kagent `type: BYO` — a container the platform did not write, serving A2A on :8080 | The BYOA contract, and that control-plane escalation from a BYO container needs **no prompt injection and no LLM** |
| `grafana-analyst` | kagent `type: Declarative` — prompt + MCP tools, no image at all | The no-code path, which `do-you-need-kagent.md` §5 calls kagent's only irreplaceable capability |

Running both on one hardened platform turns the kagent-vs-plain-contract
argument into evidence.

## Decisions (2026-08-31)

- **No LiteLLM.** User decision: agents hold the Anthropic API key directly.
  Removes the CVSS-9.9 upgrade blocker (B1) from scope, and removes ~21 minors
  of Prisma migration risk. **Cost:** no per-agent dollar budgets and no spend
  ledger — `byok-inference.md` §1 is explicit that nothing else in OSS replaces
  that. Backstop is a provider-side spend cap on the Anthropic Console
  workspace, which must be set before the first agent runs.
- **Holmes gets an A2A shim.** HolmesGPT does not speak A2A (verified: its API
  is `/api/chat`, `/api/model`, `/api/admin/*`, `/healthz`, `/readyz` — no agent
  card, no A2A endpoint). kagent's BYO contract is verbatim *"serve the agent
  over the A2A protocol on port 8080"*. A shim is mandatory, not polish.
- **mcp-grafana self-hosted in-cluster**, not Grafana Cloud's hosted `/mcp`.
  Keeps the tool surface inside the cluster where agentgateway can apply
  per-tool CEL authorization to it — the only tool-level authz anywhere in this
  stack.
- **Hardened from the first apply.** Keycloak and agentgateway land before
  kagent, per `platform-readiness.md` §4's dependency order. No agent ever runs
  unauthenticated.
- **Keycloak via the codecentric `keycloakx` chart, not the Operator.**
  `keycloak.md` §9 recommends the Operator, but its own open question 5 says
  *"pick after trying both in lab"*. For a 2-node lab under ArgoCD the plain
  chart avoids CRD health-check and sync-wave races (`keycloak#24526`) with no
  lost capability. Recorded as resolving that open question, not overriding it.

---

## Steps taken

### 2026-08-31 — Wave 0: repair the existing state

Nothing new gets deployed on top of a foundation that was quietly broken. Three
pre-existing problems, found by inspecting the live cluster rather than the
manifests.

#### 1. LiteLLM had never started — removed

`kubectl describe` on the LiteLLM pod:

```
Warning  Failed  2m6s (x35981 over 32d)  kubelet
  Error: secret "anthropic-api-key" not found
```

**35,981 failed container creations over 32 days.** The `anthropic-api-key`
Secret was listed as an open item in PHASE0-NOTES.md and never created, so
LiteLLM never ran once — meaning the phase-0 LLM path has never worked
end-to-end, and Holmes has been running this whole time with the placeholder
`HOLMES_LLM_KEY` written in PHASE0-NOTES step 11.

Deleted `deploy/manifests/litellm.yaml` outright rather than leaving it broken.
Reason beyond the user's "ignore litellm": a permanently `Degraded` ArgoCD app
destroys the health signal from every subsequent sync in this build. If
everything is always slightly red, nothing is legibly red. Its
`CiliumNetworkPolicy` went with it.

`scripts/mint-holmes-key.sh` is now dead code — kept for now because it is the
reference implementation of budgeted key minting, and is the thing to restore
first if spend control comes back. Noted in open items.

#### 2. The Holmes network policy matched no pods — fixed

`deploy/manifests/netpol-agentic.yaml` selected the Holmes pod with:

```yaml
endpointSelector:
  matchLabels:
    app.kubernetes.io/name: holmes    # ← matches nothing
```

but the chart labels the pod `app=holmes`:

```
$ kubectl get pods -n agentic --show-labels
holmes-holmes-7994f7bfcd-kmr4f   1/1   Running   32d   app=holmes,pod-template-hash=...
```

**A CiliumNetworkPolicy whose `endpointSelector` matches nothing is not a strict
policy — it is no policy at all.** Cilium's default-deny is per-endpoint and only
engages for endpoints some policy actually selects. So Holmes has had
unrestricted egress for 32 days, while the manifest claimed a default-deny
allowlist and the security posture in PLAN.md §"Security" claimed it as a
phase-1 control.

The same typo appeared in the LiteLLM policy's `fromEndpoints`, so the ingress
allow for Holmes→LiteLLM would never have matched either. That one is moot now.

Fixed the selector to `app: holmes` and added a comment block making label
correctness an explicit, re-checkable invariant — this class of bug is silent in
both `kubectl get cnp` and ArgoCD, which both report a policy that matches
nothing as perfectly healthy. Verification is `kubectl get cep -n agentic`,
which shows policy enforcement state per endpoint.

This mattered enough to fix first because Holmes is about to receive a real
Anthropic key and direct internet egress.

#### 3. Network policy rewritten for the post-LiteLLM topology

New shape of `netpol-agentic.yaml`:

- **Holmes egress** — added `api.anthropic.com:443` (it now calls Anthropic
  directly, with no proxy in between), plus the in-cluster `grafana-mcp` server
  on :8000 for Wave 3. Kept K8s API, DNS, and the two Grafana Cloud FQDNs.
- **Holmes ingress** — added the `kagent` namespace, because the A2A shim will
  call `/api/chat` from an agent pod there.
- **Postgres ingress** — previously admitted *only* LiteLLM. Widened to the
  `keycloak` and `kagent` namespaces plus the bootstrap Job. Without this,
  Keycloak and kagent both fail in the confusing way: DNS resolves, the connect
  hangs, and the logs blame the database rather than the network.

#### 4. Per-component databases via a bootstrap Job

Keycloak and kagent each need their own database in the shared Postgres. The
obvious approaches both fail here:

- `POSTGRES_DB` env var — only honoured by `initdb`, i.e. only on an **empty**
  `PGDATA`. This volume was initialized 2026-07-29 and holds live data.
- `/docker-entrypoint-initdb.d/*.sql` — same restriction, same reason.

Both are silently inert on an existing cluster: the container starts fine and
simply never runs them, so the failure surfaces later as Keycloak reporting it
cannot reach its database. Added `deploy/manifests/postgres-bootstrap.yaml`
instead — an ArgoCD `Sync`-hook Job that connects and issues the DDL.

Design points worth keeping:

- **Idempotent by construction.** Every `CREATE` is guarded by a `SELECT 1 FROM
  pg_roles/pg_database` check, so the hook re-running on every sync is a no-op.
  Role passwords are re-applied with `ALTER ROLE` so rotating the Secret and
  re-syncing is sufficient to rotate the credential.
- **`CREATE DATABASE` gets its own `psql -c`** — it cannot run inside a
  transaction block, so it cannot be folded into the `DO $$ ... $$` used for
  roles.
- **Passwords are passed as psql variables** (`-v pw="$PW"` → `:'pw'`), so psql
  does the quoting. Interpolating them into SQL text from the shell would break
  on any password containing a quote.
- **It waits for Postgres** (`pg_isready` loop, 30×2s) because a Job created in
  the same sync can start before the StatefulSet is ready.

The superuser this connects as is named `litellm` — a fossil of the removed
proxy, since it was the `POSTGRES_USER` the volume was initialized with.
Renaming means re-initializing, which is not worth it. Called out in the
manifest so nobody reads it as LiteLLM still being involved.

Requires a new imperative Secret `platform-db-credentials` with
`KEYCLOAK_DB_PASSWORD` and `KAGENT_DB_PASSWORD` (see Open items).

Also gave the Job's pod its own `CiliumNetworkPolicy`. Not because it is
dangerous, but because of the invariant established in step 2: an endpoint that
no policy selects has *unrestricted* egress. Leaving a pod holding database
superuser credentials unselected would reintroduce the same gap, in a worse
place.

#### 5. Gateway API CRDs — the undocumented prerequisite

agentgateway's Kubernetes distribution *is* a Gateway API implementation, so it
will not install without the upstream CRDs. The cluster had none — and the
symptom is worth recording because it is distinguishable from "none installed
yet":

```
$ kubectl get gatewayclass
error: the server doesn't have a resource type "gatewayclass"
```

An error, not an empty list. **None of the six pillar reports mention this
prerequisite**, including the agentgateway evaluation that specifies the install
in detail — a good example of the gap between a component evaluation and a build
plan.

Added `apps/gateway-api-crds.yaml` to the talos repo. Decisions inside it:

- **Version pinned to Gateway API v1.6.1.** agentgateway v1.5.x supports Gateway
  API **1.4 – 1.6** on Kubernetes **1.32 – 1.37** (this cluster is 1.36). v1.6.1
  is the latest patched release inside that window. The constraint is written
  into the manifest header so a future upgrade of either side has the bound in
  front of it. Note the collision: Gateway API v1.6.1 and agentgateway v1.5.0
  are unrelated projects with adjacent-looking version numbers.
- **Synced from the upstream repo at a tag, not vendored** — deliberately unlike
  local-path-provisioner, which *is* vendored. The difference: local-path needed
  a local PSA-related change, whereas this is ~1 MB of generated CRDs used
  unmodified. Vendoring would add review noise and a manual refresh step for
  nothing.
- **`ServerSideApply=true` is mandatory, not stylistic.** Gateway API CRD schemas
  exceed the 262144-byte limit on the `last-applied-configuration` annotation
  that client-side apply writes, so a normal sync fails with
  `metadata.annotations: Too long`.
- **`sync-wave: "-10"`** so the CRDs land before anything that defines a
  `Gateway` or `HTTPRoute` against them.

The standard channel at v1.6.1 turned out to cover GatewayClass, Gateway,
HTTPRoute, GRPCRoute, ReferenceGrant, ListenerSet, TCPRoute, TLSRoute, UDPRoute
and BackendTLSPolicy — so the experimental channel is not needed. (ListenerSet
and TCPRoute were experimental in earlier releases; the agentgateway report's
architecture section still describes them that way.)

#### 6. Holmes repointed at Anthropic

`apps/holmes.yaml` in the talos repo: `modelList.claude-sonnet-5` changed from
the LiteLLM proxy to `anthropic/claude-sonnet-5` with `api_key:
"envRef:ANTHROPIC_API_KEY"`, replacing `envRef:HOLMES_LLM_KEY`.

Recorded the trade-off in the manifest rather than only here, because that is
where someone will be standing when they wonder where the budget went: this path
now has no budget ceiling, no rate limit and no spend ledger. The only remaining
control is the provider-side workspace cap.

`scripts/mint-holmes-key.sh` is now dead code. Kept, not deleted — it is the
reference implementation of budgeted key minting and the first thing to restore
if spend control comes back.

### 2026-08-31 — Wave 1: Keycloak (identity first)

Identity comes first because everything downstream authorizes against its
claims. Four things in this wave were not obvious from the pillar report.

#### 7. Chart selection and version

`codecentric/keycloakx` **7.3.0**, which ships appVersion **26.7.2** — precisely
the version `keycloak.md` evaluated. That release (2026-08-19) fixed
**CVE-2026-18963**, an unauthenticated account takeover through the
reset-credentials flow, CVSS 9.1, patched upstream the day after disclosure.

Chose the chart over the official Operator. `keycloak.md` §9 recommends the
Operator, but its own open question 5 says *"pick after trying both in lab"* —
so this resolves that question rather than overriding the recommendation. The
reasoning: under ArgoCD the Operator adds CRD health-check and sync-wave races
(`keycloak#24526`, where the realm-import Job races the server CR) and buys
nothing here, because realm content has to be managed by keycloak-config-cli
either way. Bitnami was never a candidate — its free catalog ended 2025-08-28
and Keycloak is not in the surviving "secure images" set.

#### 8. Two chart defaults that would have broken integrations silently

Found by rendering the chart rather than trusting the values table.

**`http.relativePath` defaults to `/auth`.** The chart keeps this for backwards
compatibility with Keycloak <17. Left alone, every OIDC endpoint sits under
`/auth` and the issuer becomes `…/auth/realms/platform`, which disagrees with
every integration doc written for modern Keycloak — ArgoCD, agentgateway and
oauth2-proxy all assume no prefix. `keycloak.md` §5 even notes "Keycloak ≥17
issuer URLs have no `/auth` prefix" without mentioning that this chart
reintroduces it. Set explicitly to `/`.

**`command` is not defaulted.** The rendered StatefulSet gave the Keycloak
container no `command` and no `args` — only the dbchecker init container had
one. The image entrypoint is `kc.sh`, which without a subcommand prints help and
exits. The chart README's own example sets it explicitly, so this is expected
usage rather than a chart bug. Set to `kc.sh start --http-port=8080`.

Also confirmed from the render: `KC_CACHE_STACK=jdbc-ping` (the Keycloak 26.1+
default — no multicast, no headless-service gymnastics), and probes hitting
`/health/*` on the separate management port 9000.

#### 9. Issuer vs reachability — the lab decision that will bite at DC

`KC_HOSTNAME` determines what Keycloak writes into the `iss` claim and its
discovery document. The lab has no ingress, so humans reach Keycloak by
port-forward on `localhost:8081` while in-cluster components reach it by Service
DNS. **Both cannot be the hostname**, and getting this wrong produces the classic
symptom: login works, then token validation fails at the gateway with an issuer
mismatch, or JWKS fetch fails because the gateway cannot resolve `localhost`.

Resolved by exploiting the fact that agentgateway's JWT policy takes `issuer` (a
string match on the claim) and `jwks` (a URL it fetches) as **independent**
fields:

```
KC_HOSTNAME = http://localhost:8081          → iss: http://localhost:8081/realms/platform
agentgateway issuer = http://localhost:8081/realms/platform     (match the claim)
agentgateway jwks   = http://keycloak-keycloakx-http.keycloak.svc…/certs   (reach the server)
```

So browser login and redirects keep working while the gateway still validates
signatures. `KC_HOSTNAME_STRICT=false` is required for this and is a lab-only
concession — at DC this collapses to one real hostname behind TLS and strict
goes back to its default of true. Recorded in the manifest, not just here.

#### 10. Realm design — two claims the entire authz layer depends on

`deploy/keycloak/realm-platform.yaml`. Single realm `platform`, teams as groups.
This is **forced, not preferred**: Standard Token Exchange is internal-internal,
same-realm only, so realm-per-team would break the agentgateway exchange flow
this platform is built around.

Two client scopes exist because Keycloak does not emit either claim by default,
and in both cases the failure is silent-and-misleading rather than loud:

- **`groups`** (`oidc-group-membership-mapper`, `full.path: false`). Every CEL
  policy in this platform reads `jwt.groups`. Without this scope the claim is
  absent, every rule evaluates false, and the gateway denies everything — which
  presents as a broken gateway, not as a missing mapper.
- **`agentgateway-audience`** (`oidc-audience-mapper`). Needed twice over:
  agentgateway rejects tokens that do not name it in `aud`, and Keycloak's token
  exchange requires the exchanging client to appear in the subject token's `aud`
  (`keycloak.md` §2). Missing it fails the exchange with an unhelpful
  `invalid_client`.

The group names `kagent-admin` and `kagent-reader` are load-bearing strings —
the Wave 4 CEL policy matches on them literally, so renaming one here silently
converts that policy into deny-everything.

Three clients: `agentgateway` (confidential — public clients cannot perform
token exchange), `kagent-ui` (for the oauth2-proxy sidecar), and `platform-cli`
(public, password grant, **verification only** — it exists to mint tokens for
the claim inspection and the 403 test).

Two users: `alice` in `kagent-admin`, `bob` in `kagent-reader`. **Bob exists
specifically to prove the negative.** A test that only ever uses an admin cannot
distinguish "authorization worked" from "everything is permitted" — which is
exactly the failure mode kagent's `NoopAuthorizer` produces.

#### 11. Realm applied by keycloak-config-cli, not KeycloakRealmImport

Pinned `adorsys/keycloak-config-cli:6.5.1-26` as an ArgoCD `Sync`-hook Job.

The Operator's `KeycloakRealmImport` CR is **create-only**: it imports once and
then ignores every later change to the CR (`keycloak#24526`), so day-2 realm
edits silently do nothing. config-cli genuinely reconciles — diffs desired
against live and applies the difference, including deletions
(`IMPORT_MANAGED_GROUP=full`).

Version skew to watch: the `-26` build targets Keycloak 26.1 while the server is
26.7.2. Same major and the admin REST API is stable across minors, but this is
the first pair to check if a realm apply starts failing after a Keycloak upgrade.

`KEYCLOAK_AVAILABILITYCHECK_ENABLED=true` (300s) handles ordering, because the
server and the realm are two independent ArgoCD Applications and sync waves do
not order across Applications.

Client secrets and user passwords are injected by config-cli variable
substitution (`$(env:VAR)`) from the `keycloak-realm-secrets` Secret, so nothing
credential-shaped is committed.

#### 12. Realm delivered via kustomize configMapGenerator

`deploy/keycloak/kustomization.yaml` — ArgoCD auto-detects kustomize when this
file is present. Used for one purpose: turning `realm-platform.yaml` into a
ConfigMap without pasting it inside a manifest, so the realm stays a standalone
file that can be diffed and read on its own.

Useful side effect: the generated name carries a content hash, and kustomize
rewrites the Job's `volumes[].configMap.name` to match (verified in the built
output). So editing the realm changes the ConfigMap name, which changes the Job
spec, which — combined with `hook-delete-policy: BeforeHookCreation` — makes the
edit actually re-trigger the apply. Without the hook the Job would be immutable
and the change would never run.

#### 13. Secrets bootstrap

`scripts/bootstrap-secrets.sh` — idempotent and **non-destructive**: every secret
is created only if absent. That property matters more than it looks. A script
that regenerates the database password on each run would silently break a
running Keycloak, since `postgres-bootstrap` would `ALTER ROLE` underneath it.
Rotation is therefore explicit: delete the specific secret, re-run, re-sync.

Creates `platform-db-credentials` (mirrored into `keycloak` and `kagent`, since
Secrets are namespace-scoped), `keycloak-admin`, `keycloak-realm-secrets`, and —
if the key file exists — `kagent-anthropic` plus an `ANTHROPIC_API_KEY` patch
into the existing `holmes-env`.

The Anthropic key is read from `~/.secrets/anthropic-api-key`, never passed as
an argument or environment variable where it would land in shell history or the
process table. **That file is still missing** — it is the same open item from
PHASE0-NOTES that has been outstanding since 2026-07-29 and is the direct cause
of LiteLLM never having started. The script warns and exits cleanly rather than
creating a half-configured secret.

---

## Open items

- [ ] **`~/.secrets/anthropic-api-key` does not exist.** Blocks Holmes and both
      agents from calling a model. `printf '%s' 'sk-ant-...' > ~/.secrets/anthropic-api-key`
      then re-run `scripts/bootstrap-secrets.sh`.
- [ ] **Set a spend cap on the Anthropic Console workspace** that issues that
      key, before any agent runs. With LiteLLM gone this is the only spend
      control in the system.
- [x] ~~**BLOCKER: cluster capacity (step 17).**~~ RESOLVED 2026-08-31 — see step 19.
- [x] ~~`keycloak` auto-sync paused / scaled to 0 during the step-17 recovery.~~
      Restored 2026-08-31 once the node was stable; Keycloak is running and the
      realm is applied (step 18).
- [ ] `scripts/mint-holmes-key.sh` is dead code while LiteLLM is gone. Kept as
      the reference implementation for budgeted key minting.
- [ ] Rotations still pending from PHASE0-NOTES: Grafana Cloud metrics write
      token; ArgoCD repo creds → fine-grained PATs.

### 2026-08-31 — Wave 0/1 applied to the cluster

Pushed both repos (`agentic-devops` 8bc2db4, `talos-homelab` 902af90). ArgoCD
auto-sync with `prune: true` means the push *is* the deploy.

Note on the push: `origin/main` had moved — PR #2 merged the research branch
server-side while this work was in progress — so local `main` had the same
research content linearly plus the build commit, and the two had diverged. Since
the build commit touches only build files and the research was already upstream,
the fix was a reset to `origin/main` and a cherry-pick of the one commit, not a
merge.

Result: `gateway-api-crds` Healthy, `keycloak` and `keycloak-config` created and
syncing, and **LiteLLM fully pruned** — Deployment, Service, ConfigMap and its
CiliumNetworkPolicy all removed, confirmed in the sync result.

#### 14. Bug found by deploying: `psql -c` does not interpolate variables

The bootstrap Job crash-looped immediately:

```
creating role keycloak
ERROR:  syntax error at or near ":"
LINE 1: CREATE ROLE keycloak LOGIN PASSWORD :'pw'
```

The script used `psql -v pw="$pw" -c "CREATE ROLE … PASSWORD :'pw'"`. **psql only
performs `:'var'` interpolation while lexing input from stdin or a file.** With
`-c`, the argument is sent to the server verbatim, so the server receives a
literal `:` and rejects it. This is easy to get wrong because `-v` is accepted
without complaint — the variable is set, it is simply never consulted.

Verified both directions against the running Postgres rather than assuming
twice:

```
$ printf "SELECT :'pw';\n" | psql -v pw="p@ss'quote" -tA
p@ss'quote                     # interpolated, and the embedded quote is safe

$ psql -v pw="x" -tAc "SELECT :'pw'"
ERROR:  syntax error at or near ":"
```

Fixed by piping the statement instead of passing `-c`. This keeps the original
security property — psql does the quoting, so a password containing a quote
cannot break out of the SQL — which is why the answer is not "just interpolate
it in the shell".

Worth recording as a category, not just an incident: the manifest passed
`kubectl apply --dry-run=client`, `helm template`, and `kubectl kustomize`
cleanly. None of those execute anything. Shell embedded in a manifest is the
part of a GitOps repo that static validation cannot reach.

#### 15. A failing Sync hook wedged the Application (and blocked its own fix)

The psql bug above produced a second, larger problem worth recording separately,
because it is a property of the design rather than of that one typo.

`postgres-bootstrap` is an ArgoCD **Sync hook**, so it gates the entire `agentic`
Application: ArgoCD will not begin a sync at a newer revision while a hook from
the previous sync is still outstanding. The sequence:

1. Sync at `8bc2db4` starts; the hook Job crash-loops.
2. The fix is pushed as `3d50135`. ArgoCD reports `sync=Synced revision=3d50135`
   — but that only means *manifests match*. The **operation** was still
   `phase=Running revision=8bc2db4`.
3. So the Job that kept getting recreated was built from the **old** revision.
   Confirmed by reading the live object rather than trusting the app status:

```
$ kubectl -n agentic get job postgres-bootstrap -o jsonpath='{…args[0]}' | grep ROLE
    psql -v pw="$pw" -c "CREATE ROLE $name LOGIN PASSWORD :'pw'"   # the OLD command
```

**A self-inflicted mistake worth recording**: the first recovery attempt was a
loop that deleted the Job every 10s to force a re-run. That made things strictly
worse — each delete removed the Job just before ArgoCD could observe it reach a
terminal `Failed` state, so the operation could never conclude and the deadlock
was held open by the very thing meant to clear it. The lesson is general: when a
controller is waiting to observe a terminal state, repeatedly destroying the
thing it is watching prevents progress rather than causing it.

Recovery, in the order that finally worked:

1. Stop interfering (kill the delete loop).
2. `kubectl -n argocd patch app agentic --type merge -p '{"status":{"operationState":{"phase":"Terminating"}}}'`
   — moved it to `Terminating`, where it then **stuck with an empty
   `finishedAt`**.
3. Restart the application controller (`rollout restart
   statefulset/argocd-application-controller`). Did not help — the stuck state
   is persisted in the Application object, not in controller memory.
4. Clear it outright: `--type merge -p '{"status":{"operationState":null}}'`.
5. Trigger a fresh sync by writing `.operation` with the current revision.

Then the hook ran green:

```
creating role keycloak / creating role kagent
creating database keycloak / creating database kagent
bootstrap complete
keycloak
kagent
```

**Mitigation applied** (`backoffLimit: 2`, `activeDeadlineSeconds: 180`): a
broken hook now blocks the app for ~2 minutes instead of ~6+. It does not remove
the class of problem — a Sync hook that cannot succeed will always gate the sync
carrying its fix — but it bounds it. The real defence is that shell inside a
manifest gets tested against a live dependency before it ships, because
`--dry-run`, `helm template` and `kustomize build` all pass on code that cannot
run.

#### 16. Holmes `envRef:` fails closed at startup

With the model repointed to Anthropic, the new Holmes pod crash-looped:

```
ValueError: ENV var replacement ANTHROPIC_API_KEY does not exist
```

Holmes resolves `envRef:` **eagerly at startup**, not lazily at first model call.
So a missing key is a hard boot failure rather than a runtime error on first use.

This is good behaviour — fail closed, loudly — and it is also why the Deployment
rollout simply stalls with the 33-day-old pod still `Running` instead of causing
an outage. Holmes stays frozen at its previous (also non-functional) config until
the key exists.

**This is now the single blocking item for the whole build.** Everything through
Wave 1 is deployable and deployed without it; nothing that calls a model works
until it is present.

#### 17. BLOCKER — the cluster is ~3x smaller than the plan assumed

Deploying Keycloak took the worker node **NotReady**:

```
$ kubectl get nodes
homelab-worker-1   NotReady   <none>   53d   v1.36.2

Conditions: Ready=Unknown  "Kubelet stopped posting node status."
```

Not a Keycloak fault. The kubelet was starved.

**The measurement that explains everything:**

```
$ docker stats --no-stream
homelab-worker-1        2.477GiB / 2.5GiB   99.07%   CPU 181%
homelab-controlplane-1  1.769GiB / 2GiB     88.44%

$ grep memory talos/scripts/cluster-up.sh
  --memory-controlplanes 2.0GiB
  --memory-workers 2.5GiB

$ docker info --format '{{.MemTotal}}'   →  8.2 GB   (Docker Desktop VM)
$ sysctl hw.memsize                      →  16 GB    (the Mac)
```

**The trap:** each Talos node reports **~7.4Gi allocatable** — the VM's memory,
not its own container limit. Two nodes therefore advertise ~14.8Gi of schedulable
memory on a cluster whose containers are capped at **4.5GiB combined**. The
Kubernetes scheduler cannot see the cgroup ceiling it is really working against,
so it cheerfully places pods until the kubelet itself is squeezed out.

The worker was already showing `memory requests 3884Mi (52%)` against a node that
only has 2.5GiB in reality — over-committed by ~1.5x *before* Keycloak. Keycloak
requests 1280Mi (over half the worker's true capacity) with a 1792Mi limit and a
JVM sized to 70% of it. That was the tipping point.

**This invalidates the capacity line in the build plan**, which read: *"New
requests ≈ 2.3Gi (Keycloak 1.25Gi dominates) against ~14.7Gi allocatable, 28%
currently used on the worker. Fits."* The 14.7Gi came from `kubectl get nodes`
and was wrong by roughly 3x. Node-reported allocatable is not trustworthy on
`talosctl cluster create --docker`; `docker stats` is.

**Recovery performed** (non-destructive, no state lost):

1. Paused the `keycloak` Application's auto-sync and scaled its StatefulSet to 0,
   so the node would not be starved again the moment it came back.
2. `docker restart homelab-worker-1` — the container was still `Up`; only the
   kubelet inside had wedged.
3. Both nodes `Ready`; ArgoCD reconciled the stale `Unknown` pods.

**Remaining headroom, with Keycloak at zero replicas:**

| | limit | in use | free |
|---|---|---|---|
| worker | 2.5GiB | 2.161GiB (86%) | ~0.34GiB |
| control plane | 2.0GiB | 1.795GiB (90%) | ~0.21GiB |

**What the rest of the build needs** (requests; real usage runs higher):
Keycloak 1280Mi · kagent controller+UI+tools ~512Mi · agentgateway ~320Mi ·
mcp-grafana ~128Mi · oauth2-proxy ~64Mi · Holmes A2A shim ~128Mi ·
grafana-analyst ~256Mi ≈ **2.7Gi more than exists**.

The remaining waves cannot proceed on a 4.5GiB cluster. This needs a decision
before Wave 2 — see Open items.


#### 18. Wave 1 gate PASSED — Keycloak is up and the realm is verified

Correction to step 17's framing: **Keycloak itself was never broken.** It reached
`1/1 Running` as soon as the database existed; what followed was the node being
starved out from under it. Once the worker recovered, Keycloak came back on its
own and the realm import — with the comment-substitution bug fixed — ran clean:

```
Importing file 'file:/config/realm-platform.yaml'
keycloak-config-cli ran in 00:03.826.
job/keycloak-realm-config   Complete   1/1
```

The gate defined in the build plan was *"obtain a token via the password grant
and confirm the groups claim and the agentgateway audience are both present"*.
Result, for `bob` via the `platform-cli` client:

```
iss      = http://localhost:8081/realms/platform
aud      = ['agentgateway', 'account']
groups   = ['kagent-reader']
azp      = platform-cli
username = bob
```

All three load-bearing pieces are confirmed working:

- **`groups` claim present and unprefixed** (`kagent-reader`, not
  `/kagent-reader`) — `full.path: false` did what it was supposed to. Every CEL
  policy in Wave 4 matches on this string.
- **`agentgateway` in `aud`** — the audience mapper works, so the gateway will
  accept these tokens and Keycloak's token exchange has the audience it requires.
- **The issuer/reachability split works.** The discovery document advertises
  `http://localhost:8081/realms/platform` and tokens carry that as `iss`, while
  the server is reachable in-cluster by Service DNS for JWKS. This was the
  riskiest design decision in Wave 1 (step 9) and it holds.

**Wave 1 is complete.** The remaining blocker is purely capacity (step 17):
Keycloak *fits*, but it leaves the worker at ~92% with nothing left for
agentgateway, kagent, mcp-grafana, or the agents.

### 2026-08-31 — Wave 2: agentgateway, and M7 resolved

#### 19. Capacity fixed in place, no state lost

Chose option 1 from step 17's open item. `docker update` changes a running
container's cgroup limit without recreating it:

```
docker update --memory 4.5g --memory-swap 4.5g homelab-worker-1
docker update --memory 2.5g --memory-swap 2.5g homelab-controlplane-1
```

| | before | after |
|---|---|---|
| worker | 2.477GiB / 2.5GiB — 99% | 2.034GiB / 4.5GiB — **45%** |
| control plane | 1.769GiB / 2GiB — 88% | 1.828GiB / 2.5GiB — **73%** |

7GiB of 8.2GB VM, ~1.2GB left for Docker itself. Mirrored into
`talos/scripts/cluster-up.sh` with a sizing note, because a live `docker update`
is invisible to the script and the next `cluster-up.sh` would silently revert it.

The note records the trap itself, not just the number: node-reported
`allocatable` is the VM's memory, not the container limit, so the scheduler
cannot see the ceiling. **`docker stats` is the source of truth; `kubectl` is
not.** The failure signature is worth memorising — the node goes `NotReady` with
*"Kubelet stopped posting node status"* rather than any pod being OOMKilled,
because the kubelet is what gets squeezed.

#### 20. M7 RESOLVED — Cilium and agentgateway coexist

This was the research's top-ranked unknown ("zero documented evidence either
way", `platform-readiness.md` §6.1) and the item everything downstream depended
on. It has three parts; all three now have answers.

**(a) GatewayClass contention — none.** Checked *before* installing:

```
$ kubectl -n kube-system get cm cilium-config -o jsonpath='{.data.enable-gateway-api}'
    (empty — unset)
$ grep -i gateway talos/cilium/values.yaml   → no match
$ kubectl get gatewayclass                   → No resources found
```

Cilium only registers a GatewayClass when `gatewayAPI.enabled=true`. It is off
and not referenced in the Helm values, so agentgateway creates the only
GatewayClass and the two controllers never see each other's resources.

**(b) xDS under default-deny — works.** Tested in the order that makes the
result mean something: install with **no** network policy, verify healthy, then
apply default-deny, then **delete the proxy pod** so it must re-establish the
xDS stream from scratch under the policy. It came back `1/1` and the Gateway
stayed `PROGRAMMED=True`.

Pod readiness alone would have been weak evidence, since a proxy with an empty
config can still report Ready — the exact silent failure the research warned
about. So the gate is a real request:

```
$ curl http://<gateway>/realms/platform/.well-known/openid-configuration
  issuer   = http://localhost:8081/realms/platform
  HTTP=200

$ curl http://<gateway>/admin/master/console/     # not in the route's PathPrefix
  HTTP=404
```

200 through the proxy to a backend **in another namespace** under default-deny,
and a 404 on an unrouted path proving the match is real rather than a catch-all.

**(c) Egress holes — correct as written.** Ports came from the rendered chart
rather than guesswork: **9978** xDS gRPC, 9093 health, 9092 metrics.

**Consequence:** the composition the research called the most consequential
finding — agentgateway's CEL authorization standing in for kagent's
`NoopAuthorizer` — is now known to be reachable on this stack. Waves 3-5 are
unblocked.

#### 21. Two schema facts the reports got wrong or left illustrative

- **API group is `agentgateway.dev`, not `gateway.agentgateway.dev`.** The
  worked example in `sre-agent-production-example.md` uses the latter and
  honestly flags its `AgentgatewayPolicy` schema as illustrative. Confirmed with
  `kubectl explain` against the installed v1.5.0 CRDs. Every manifest in
  `deploy/agentgateway/` is validated with `--dry-run=server`, which checks
  against real CRD schemas, rather than `--dry-run=client`, which does not.
- **`resources` is top-level in the agentgateway chart, not under `controller`.**
  Nesting it — the obvious guess, and what the neighbouring `controller.*` keys
  invite — is **silently ignored**, because Helm does not error on unrecognised
  values. Caught by rendering and grepping the Deployment, not by reading docs.

#### 22. A consequence of step 9 that Wave 4 must not forget

The discovery document served through the gateway advertises:

```
jwks_uri = http://localhost:8081/realms/platform/protocol/openid-connect/certs
```

That is correct for browsers and **unreachable from inside the cluster**. So the
`AgentgatewayPolicy` JWT config must set `jwks` to the in-cluster Service URL
**explicitly** and must not be allowed to discover it from the issuer. This is
the flip side of the issuer/reachability split chosen in step 9 — it works
precisely because agentgateway takes `issuer` and `jwks` as independent fields,
but only if both are set by hand.

### 2026-08-31 — Wave 3: mcp-grafana

#### 23. Three mandatory flags the chart sets none of

`grafana-community/grafana-mcp` 0.22.0 (app 1.3.0) exposes a container port
named `mcp-http` on 8000 and defaults its Service to 8000 — which reads as "HTTP
server, ready to go". It is not. Three flags are required and the chart supplies
none of them; each fails **silently**, leaving a pod that runs happily while
nothing can reach it:

| flag | default | what the default does |
|---|---|---|
| `-t streamable-http` | **stdio** | never opens a socket at all |
| `--address=0.0.0.0:8000` | `localhost:8000` | binds pod-loopback; unreachable from any other pod |
| `--allowed-hosts=*` | loopback Host values | rejects `grafana-mcp.agentic.svc…:8000` on the **Host header**, and rejects httpGet probes, which send `Host: <pod-ip>` |

`*` is defensible specifically here: Host filtering exists to stop DNS rebinding
against browser-reachable servers, and this pod is reachable only from labelled
sources under Cilium default-deny. The network policy is the real control.

Also set `disableWrite: true` — a genuine second control, since the MCP server
refuses write operations independent of the Grafana token's own permissions and
independent of whatever an agent's prompt says.

#### 24. The server asked for caller authentication, so it got some

First start logged, at ERROR:

> *SECURITY: serving on a non-loopback address with NO caller authentication.
> Anyone who can reach this address can invoke MCP tools and use any Grafana
> credentials the server is configured with. **This will become a startup error
> in a future release**: set --server-auth-token.*

Worth acting on rather than noting: Cilium restricts reachability but that is one
layer, and upstream states it intends to hard-fail. Added
`MCP_GRAFANA_SERVER_TOKEN` from a generated secret. Now:

```
level=INFO msg="Caller authentication enabled: requests must present a valid bearer token"
level=INFO msg="Starting Grafana MCP server using StreamableHTTP transport" address=0.0.0.0:8000 endpointPath=/mcp
```

The secret holds two tokens pointing in opposite directions, which is easy to
conflate: `GRAFANA_SA_TOKEN` is what the server presents **to** Grafana Cloud;
`MCP_SERVER_TOKEN` is what callers must present **to** the server.

### 2026-08-31 — Wave 4: kagent

#### 25. Ten sample agents, enabled by default

The kagent chart ships ten Declarative agents enabled out of the box — k8s,
kgateway, istio, promql, observability, argo-rollouts, helm, and three cilium
agents — plus its own grafana-mcp and a querydoc service. Each agent becomes its
own Deployment on the heavier `python` ADK runtime. Within a minute of the first
sync:

```
$ kubectl -n kagent get agents
argo-rollouts-conversion-agent   Declarative   python
cilium-debug-agent               Declarative   python
... 10 total, all ContainerCreating
```

Sixteen pods in one namespace, on the worker that step 17 had just rescued. Git
was already updated to disable them, but ArgoCD's sync loop is slower than pods
schedule, so the CRs were deleted directly to stop the bleeding — safe, because
the desired state in git already said they should be gone. Pod count 16 → 4,
worker 72.9% → 69.6%.

They are not only a capacity problem. This build exists to compare **exactly
two** agents, one BYO and one Declarative; ten unrelated agents with broad
toolsets make both the memory budget and the security story harder to reason
about, and each is a real agent with real tools.

Also disabled the bundled `grafana-mcp`: it points at an in-cluster
`grafana.kagent:3000` that does not exist here, and two Grafana tool surfaces
would make "which one is authorized?" ambiguous — the opposite of the point.

#### 26. Keeping the database password out of git

kagent takes its connection string as either `database.postgres.url` (a plain
values string — would commit the password) or `urlFile` (a path). Used the
latter with a mounted Secret via `controller.volumes` / `volumeMounts`, and
disabled `database.postgres.bundled` — the chart's bundled Postgres ships
hardcoded `kagent`/`kagent` credentials and is marked dev-only upstream.

Verified it actually used the shared instance rather than falling back:

```
$ psql -d kagent -c "SELECT count(*) FROM information_schema.tables WHERE table_schema='public'"
13
```

#### 27. Pinning the agent pod label instead of discovering it

`kagent-runtime.md` open question 2 asks *"what is the exact agent pod label for
the Cilium endpoint selector?"* — the selector for the L7 policy that is the
only control on the east-west escalation path.

Rather than discover it and depend on an upstream convention, `controller.agentDeployment.podLabels`
stamps `kagent.dev/agent-pod: "true"` on **every** agent pod. The Wave 5 policy
selects on that. A load-bearing security control should not rest on a label
upstream is free to rename — and per step 2, a policy whose selector matches
nothing is not a strict policy, it is no policy at all.

**Wave 4 status:** controller, UI, kmcp and tools all `1/1`; tool server
registered with **124 tools**. Still outstanding for this wave: oauth2-proxy →
Keycloak, and the `HTTPRoute` + `AgentgatewayPolicy` that put CEL authorization
in front of kagent's management API.

### 2026-08-31 — Wave 4 (cont.): the authorization layer, proven

#### 28. THE headline result — the line kagent cannot draw

`deploy/kagent/httproute-kagent.yaml` puts an `AgentgatewayPolicy` in front of
kagent's management API. Tested with real Keycloak tokens for two real users:

```
no token       GET    /api/agents          -> 401   (JwtAuth)
garbage token  GET    /api/agents          -> 401   (JwtAuth, "token header is malformed")
bob (reader)   DELETE /api/agents/kagent/. -> 403   (Authorization)  <-- THE RESULT
```

**Bob authenticates successfully and is still refused the mutation.** That is
precisely the check `NoopAuthorizer.Check()` cannot perform — it returns nil
unconditionally in every auth mode, so on kagent alone an authenticated reader
can delete a production agent. The research's central claim (agentgateway's CEL
authorization works on plain HTTP routes, not just MCP, and can therefore
substitute for kagent's missing authorizer) is now **demonstrated on this
stack**, not merely argued.

This is also why the realm defines `bob` at all (step 10): a test that only ever
uses an admin cannot distinguish "authorization worked" from "everything is
permitted".

#### 29. JWKS is fetched by the CONTROL PLANE, not the proxy

Every valid token initially failed with:

```
authentication failure: token uses the unknown key "QE7dUJ4rnSJ4n4tHK6K3aCwDZTM84TOYf73KJ7wUXQw"
```

which reads like a wrong issuer or wrong realm. It was neither — that `kid` was
present in the realm's JWKS, confirmed by decoding the token header and fetching
the endpoint directly. The real error appeared only in the **controller** log:

```
component=jwks_store  error fetching jwks
  dial tcp 10.101.95.202:80: i/o timeout   retry_attempt=14
```

**agentgateway resolves JWKS in the control plane and ships the keys to proxies
over xDS.** The Cilium policy allowed *proxy* → Keycloak but the controller's
egress permitted only kube-apiserver and DNS, so the fetch was silently dropped
and the proxies were left with an empty key set.

Two things worth carrying forward:

- **`i/o timeout` rather than `connection refused` is the signature of a policy
  drop.** Refused means something answered; timeout means nothing did.
- **Look at the component that owns the work, not the one that reports the
  error.** The proxy's message was a truthful description of its own state and a
  completely misleading description of the cause.

#### 30. `endpoint=` distinguishes a gateway denial from a backend denial

After the JWKS fix, requests the gateway had *allowed* still returned 401, which
looked like the fix had not worked. The access log settles it in one field:

```
DELETE ... http.status=403 reason=Authorization                        <- no endpoint: gateway denied
GET    ... http.status=401 endpoint=10.244.0.91:8083                   <- forwarded; KAGENT returned 401
```

`endpoint=` is present only when the request was actually proxied to a backend.
Without noticing it, a gateway 401 and a backend 401 are indistinguishable from
the client side. Added `preserveToken: true` so the validated bearer token is
forwarded rather than consumed.

#### 31. `trusted-proxy` does NOT fall back to admin — a real hardening

Probing kagent directly, bypassing the gateway entirely:

```
$ curl -s -o /dev/null -w '%{http_code}' http://kagent-controller:8083/api/agents
401
$ curl -H 'X-User-Id: alice' ... /api/agents
401
```

This refines the research's framing in a way that matters. The
`admin@kagent.dev` fallback — and the `X-User-Id` header trick — belong to
**`unsecure` mode**. Under `auth.mode: trusted-proxy`, kagent rejects
unauthenticated callers outright at the *authentication* layer.

So the escalation chain from an agent pod is blocked twice over here: by the L7
CiliumNetworkPolicy (path-level, and the only control that would survive
`unsecure`), and by kagent's own authentication. The authorization gap
(`NoopAuthorizer`) is real and remains the reason the gateway policy exists —
but "any caller reaching :8083 is admin" is specific to the default mode, not to
kagent in every configuration.

**Still outstanding for Wave 4:** kagent does not yet accept the forwarded
Keycloak JWT (`bob GET` is allowed by the gateway and then 401s at kagent), so
the oauth2-proxy sidecar that `trusted-proxy` is designed to sit behind is still
required. The gateway-side authorization is complete and verified regardless —
that is the layer the security argument rests on.

### 2026-09-01 — Closing the oauth2-proxy gap

#### 32. Why kagent's `/api/*` refuses everyone, and what that actually means

Probing the controller directly, bypassing the gateway entirely:

```
/health            noauth=200   withJWT=200
/api/agents        noauth=401   withJWT=401
/api/modelconfigs  noauth=401   withJWT=401
/api/toolservers   noauth=401   withJWT=401
```

The `/api/*` requests never appear in the controller's request log at all — only
`/health` does — so they are rejected by middleware ahead of the logging handler.

Reading `go/core/internal/httpserver/auth/proxy_authn.go` at v0.9.12, the
`ProxyAuthenticator` should accept our token: it cuts the `Bearer ` prefix,
parses the payload **without validating it** ("oauth2-proxy or k8s service
account already validated"), and takes `sub` for the direct-user branch. Our
token satisfies every one of those. So the rejection is happening somewhere
earlier in the v2 controller's wiring than this authenticator.

**The security reading is the important part, and it is favourable.** In
`trusted-proxy` mode kagent's management API is *closed to everyone*, with or
without a token — not "open to everyone", which is the `unsecure` default the
research describes. This is a usability gap, not a security gap. The surface
that `NoopAuthorizer` fails to authorize is, in this configuration, one that
authentication never lets you reach in the first place.

#### 33. oauth2-proxy, and the issuer/reachability split a third time

The path kagent actually designs for is the **UI behind oauth2-proxy** — the
chart's subchart has `upstream: http://kagent-ui:8080`, not the controller API.
Enabled it against Keycloak.

This needed **OIDC discovery turned off**. Discovery pulls every endpoint from
the issuer's well-known document, which advertises `localhost:8081` — reachable
by the human's browser and by nothing inside the cluster. So each endpoint is
pinned on the side that has to reach it:

| arg | value | reachable by |
|---|---|---|
| `login-url` | `http://localhost:8081/...auth` | the browser |
| `redeem-url` | `http://keycloak-keycloakx-http.keycloak.svc...` | the pod |
| `oidc-jwks-url` | `http://keycloak-keycloakx-http.keycloak.svc...` | the pod |
| `oidc-issuer-url` | `http://localhost:8081/realms/platform` | nothing — it is only compared against `iss` |

That is the same split as step 9 (Keycloak) and step 22 (the gateway), now for
the third component. **It is the defining constraint of running an IdP behind a
port-forward**, and every component that talks to Keycloak has needed an
explicit answer to it.

`cookie-secure: false` because the lab is plain HTTP; a secure cookie would
never be returned and the login loop would never terminate. Back to `true`
behind TLS at DC.

Verified working:

```
[oauthproxy.go:161] Skipping JWT tokens from configured OIDC issuer: "http://localhost:8081/realms/platform"
[oauthproxy.go:171] OAuthProxy configured for OpenID Connect Client ID: kagent-ui
[proxy.go:89]       mapping path "/" => upstream "http://kagent-ui:8080"

GET /oauth2/start -> 302
  Location: http://localhost:8081/realms/platform/protocol/openid-connect/auth
            ?client_id=kagent-ui
            &redirect_uri=http%3A%2F%2Flocalhost%3A8001%2Foauth2%2Fcallback
            &scope=openid+profile+email+groups

GET /health -> 200   (skip-auth route reaches the upstream)
```

The redirect target, client, scopes and `redirect_uri` all match the realm.

**One result worth reading correctly rather than as a failure.** Presenting
alice's bearer token to oauth2-proxy returns 403, despite `skip-jwt-bearer-tokens`
being on. That is **correct**: the token was minted by the `platform-cli` client
with `aud: [agentgateway, account]`, and oauth2-proxy verifies the audience
matches its own client (`kagent-ui`). A token issued for a different audience
*should* be refused — accepting it would be the bug. The genuine path mints the
token for `kagent-ui` during the browser login.

**Remaining verification is interactive** and cannot be driven headlessly:

```
kubectl -n keycloak port-forward svc/keycloak-keycloakx-http 8081:80 &
kubectl -n kagent   port-forward svc/kagent-oauth2-proxy    8001:4180 &
open http://localhost:8001/          # log in as alice or bob
```

Both port-forwards are required, on exactly those local ports — the issuer, the
registered `redirect_uri`, and the login URL are all pinned to `localhost:8081`
and `localhost:8001`.

### 2026-09-01 — Wave 5: the A2A shim

#### 34. Why the shim is a separate container, not a sidecar in Holmes

`src/holmes-a2a/` — the only application code in this build.

HolmesGPT does not speak A2A (step 1). kagent's BYO contract is verbatim *"serve
the agent over the A2A protocol on port 8080"*. So Holmes cannot be a kagent BYO
agent without translation.

The shim calls the **existing** Holmes Service over the network rather than
being packaged with it. Two reasons, and the second is the important one:

1. The hardened Holmes Helm release stays untouched.
2. From kagent's point of view this is then a **genuine third-party container** —
   arbitrary code the platform did not write, holding `KAGENT_URL` and network
   reach to the controller. That is exactly the case the platform's controls
   need to survive, and packaging it inside a trusted component would quietly
   weaken the test.

#### 35. Evaluated and rejected: the a2a-sdk

The obvious choice was `a2a-sdk` (the reference Python implementation).
Rejected after inspecting it:

```
$ pip install a2a-sdk==1.1.2 && python -c "import a2a.server.apps"
ModuleNotFoundError: No module named 'a2a.server.apps'
```

`a2a.server.apps` — where `A2AStarletteApplication` lives in every tutorial —
does not exist in 1.1.2. The module layout moved between 1.0 and 1.1, and the
package splits its server across optional extras (`fastapi`, `http-server`,
`all`) that did not restore it either.

This shim needs exactly three things, all of which the A2A spec pins precisely:
an agent card, `message/send`, and `tasks/get`. Implementing them directly
against the wire format removes a dependency that churns faster than the shim
will. Final dependency set: `fastapi`, `uvicorn`, `httpx`.

Contract confirmed from kagent's own BYO sample
(`python/samples/langgraph/currency` @ v0.9.12): `ENV PORT=8080`, `EXPOSE 8080`,
and a `/health` endpoint used by its Docker healthcheck.

#### 36. Deliberate robustness choices in the shim

Each of these is a guess about how the thing will break, written down:

- **Holmes response field.** Holmes has moved the answer between keys across
  versions, so the shim accepts `analysis` / `response` / `result` / `answer` /
  `content` and falls back to the raw body. Pinning one key would break on a
  Holmes upgrade with a confusing empty answer.
- **Pre-0.3 message parts.** A2A 0.3 parts carry `kind: "text"`; older clients
  omit it. The shim accepts both, since kagent's A2A version is not pinned
  anywhere in its docs.
- **Non-text parts are ignored, not rejected.** Holmes takes a prompt string.
  Refusing an entire request because a client attached a file is worse than
  answering the part that can be answered.
- **`tasks/get` returns TaskNotFound (-32001).** Every investigation is answered
  synchronously as a Message, so no Task is ever created. Inventing a completed
  task would be a lie a client could act on.
- **Non-root, no build toolchain** in the image; `python:3.12-slim`, UID 10001.

#### 37. Local tests — all passing, before anything was deployed

Run against a stub Holmes rather than the cluster, so the protocol handling is
tested in isolation from Holmes, the network policies, and the model key:

| test | expected | result |
|---|---|---|
| `GET /health` | 200 `{"status":"ok"}` | PASS |
| `GET /.well-known/agent-card.json` | valid card, protocolVersion 0.3.0, skill `investigate` | PASS |
| `message/send` with a text part | A2A Message result, `contextId` preserved | PASS |
| Holmes receives `{"ask": ..., "stream": false}` | stub echoed both | PASS |
| `message/send` with no text part | `-32602` Invalid params | PASS |
| unknown method | `-32601` Method not found | PASS |
| `tasks/get` | `-32001` Task not found | PASS |
| malformed JSON body | `-32700` Parse error | PASS |
| pre-0.3 part with no `kind` | answered normally | PASS |

Testing the protocol against a stub first is what made the rest cheap: any
failure after deployment is now a networking, policy or Holmes problem, never a
protocol one.

#### 38. BLOCKED — no route to get the image into the cluster

Image builds cleanly:

```
docker build --platform linux/arm64 -t holmes-a2a-shim:0.1.0 .
  -> holmes-a2a-shim:0.1.0   272MB
```

(`--platform linux/arm64` because the cluster is Talos-in-Docker on Apple
Silicon; an amd64 image would be pulled and then fail to exec.)

Getting it onto the nodes is the problem. Three routes evaluated:

1. **`docker exec` + `ctr images import` into the node containers** — impossible.
   Talos has no shell by design: `exec: "sh": executable file not found in $PATH`.
   It is an API-driven OS, so there is nothing to exec into.
2. **A local registry on the Docker network + `talosctl image pull`** — the
   subcommand exists, but Talos's containerd would need registry configuration
   to trust a plain-HTTP registry, which means a machine-config patch. Too
   invasive for a lab convenience.
3. **Push to `ghcr.io`** — the plan's approach, and **blocked on a token scope**:

```
$ gh auth status
  Token scopes: 'gist', 'read:org', 'repo', 'workflow'      <-- no write:packages
```

Unblocking is one interactive command (it opens a browser, so it cannot be run
non-interactively here):

```sh
gh auth refresh -h github.com -s write:packages
```

Decision recorded: push the package **private** and use an `imagePullSecret`,
rather than making it public. The plan said public to avoid the pull secret, but
a pull secret is a small amount of config and publishing a container image is an
outward-facing act that does not need to happen for a lab to work.

---

# Reference: commands and scripts

Everything in this build is either a GitOps manifest (applied by ArgoCD) or one
of the scripts below. Nothing is configured by hand in a UI.

## `scripts/bootstrap-secrets.sh`

The one imperative step. Creates the credentials that must not live in git, then
gets out of the way.

```sh
./scripts/bootstrap-secrets.sh
```

| what it creates | namespace | contents |
|---|---|---|
| `platform-db-credentials` | `agentic`, mirrored to `keycloak`, `kagent` | `KEYCLOAK_DB_PASSWORD`, `KAGENT_DB_PASSWORD` |
| `keycloak-admin` | `keycloak` | bootstrap admin username/password |
| `keycloak-realm-secrets` | `keycloak` | client secrets + alice/bob passwords, substituted into the realm at apply time |
| `kagent-db-url` | `kagent` | full Postgres connection string, mounted as a file |
| `grafana-mcp-token` | `agentic` | `GRAFANA_SA_TOKEN` (outbound to Grafana) + `MCP_SERVER_TOKEN` (inbound caller auth) |
| `grafana-mcp-caller` | `kagent` | the same caller token pre-formatted as `Bearer …` |
| `kagent-oauth2-proxy` | `kagent` | oauth2-proxy client id/secret/cookie secret |
| `kagent-anthropic` | `kagent` | `ANTHROPIC_API_KEY` |
| `holmes-env` (patched) | `agentic` | adds `ANTHROPIC_API_KEY` alongside the existing Grafana token |

Three properties worth knowing before running it:

- **Idempotent and non-destructive.** Every secret is created only if absent.
  This matters more than it sounds: a script that regenerated the database
  password each run would silently break a running Keycloak, because
  `postgres-bootstrap` would `ALTER ROLE` underneath it.
- **Rotation is therefore explicit** — delete the specific secret, re-run, then
  re-sync so `postgres-bootstrap` and `keycloak-config-cli` pick the new value up.
- **The Anthropic key is read from a file**, never an argument or environment
  variable, so it cannot land in shell history or the process table.

```sh
printf '%s' 'sk-ant-...' > ~/.secrets/anthropic-api-key
./scripts/bootstrap-secrets.sh          # picks it up; safe to re-run
```

## Cluster sizing (`talos/scripts/cluster-up.sh`)

Node memory is a **hard Docker limit**, and Kubernetes cannot see it (step 17).
To resize a running cluster without recreating it or losing state:

```sh
docker update --memory 4.5g --memory-swap 4.5g homelab-worker-1
docker update --memory 2.5g --memory-swap 2.5g homelab-controlplane-1
```

`--memory-swap` must be set equal to `--memory`, otherwise the container keeps
its old (smaller) swap ceiling and the change does not take full effect. The
same values are mirrored in `cluster-up.sh`; a live `docker update` is invisible
to that script, so skipping the mirror means the next `cluster-up.sh` silently
reverts it.

**Check real usage with `docker stats`, never `kubectl`:**

```sh
docker stats --no-stream --format "{{.Name}} {{.MemUsage}} {{.MemPerc}}"
```

## Verifying what is actually enforced

```sh
# Does a network policy actually SELECT anything? A policy that matches no pod
# is not a strict policy — it is no policy at all.
kubectl get pods -n <ns> --show-labels
kubectl get cep  -n <ns>          # CiliumEndpoint: per-endpoint enforcement state

# Validate manifests against REAL CRD schemas, not just YAML shape.
kubectl apply --dry-run=server -f <file>     # checks against installed CRDs
kubectl apply --dry-run=client -f <file>     # does NOT — shape only

# Render a Helm chart before trusting a values key exists. Helm does not error
# on unrecognised values, so a mis-nested key is silently ignored.
helm template <rel> <chart> --repo <url> --version <v> -f values.yaml
```

## Reaching the platform (no ingress in the lab)

```sh
kubectl -n keycloak            port-forward svc/keycloak-keycloakx-http 8081:80
kubectl -n agentgateway-system port-forward svc/platform               18080:8080
kubectl -n kagent              port-forward svc/kagent-oauth2-proxy     8001:4180
kubectl -n kagent              port-forward svc/kagent-controller       18083:8083
kubectl -n agentic             port-forward svc/grafana-mcp             8000:8000
```

**The local ports are not arbitrary.** Keycloak's issuer, the registered
`redirect_uri`, and oauth2-proxy's `login-url` are all pinned to
`localhost:8081` and `localhost:8001`. Using different ports breaks the login
flow with an issuer or redirect-URI mismatch.

## Minting a test token

```sh
curl -s -X POST http://127.0.0.1:8081/realms/platform/protocol/openid-connect/token \
  -d client_id=platform-cli -d username=bob -d password="$BOB_PW" \
  -d grant_type=password | python3 -c 'import json,sys;print(json.load(sys.stdin)["access_token"])'
```

`platform-cli` is a public client that exists **only** for verification. `alice`
is in `kagent-admin`, `bob` in `kagent-reader` — bob exists specifically to prove
the negative, since a test that only uses an admin cannot distinguish
"authorization worked" from "everything is permitted".

## Reading the gateway's access log

The single most useful debugging field in this build:

```sh
kubectl -n agentgateway-system logs -l gateway.networking.k8s.io/gateway-name=platform | grep api/agents
```

- `reason=JwtAuth` / `reason=Authorization` — **the gateway** rejected it.
- `endpoint=10.244.0.91:8083` present — the request was **forwarded**; any error
  came from the backend. Without this field a gateway 401 and a backend 401 are
  indistinguishable from the client side.

JWKS failures do **not** appear here. agentgateway fetches JWKS in the *control
plane*, so look there instead:

```sh
kubectl -n agentgateway-system logs deploy/agentgateway | grep jwks
```

---

# Summary: what was evaluated, and what was decided

| area | options considered | decision | why |
|---|---|---|---|
| Model access | LiteLLM proxy (deployed) vs direct Anthropic | **Direct** (user decision) | Removes the CVSS-9.9 upgrade blocker and a 21-minor Prisma migration from scope. **Cost:** no budgets, no spend ledger — provider-side workspace cap is now the only ceiling |
| Keycloak install | official Operator vs codecentric `keycloakx` vs Bitnami | **keycloakx 7.3.0** | Operator adds CRD-health and sync-wave races under ArgoCD (`keycloak#24526`) for no gain here; realm content needs config-cli either way. Bitnami's free catalog ended 2025-08-28 |
| Realm layout | realm-per-team vs single realm + groups | **Single realm** | Forced, not preferred: Standard Token Exchange is same-realm only, so realm-per-team would break the gateway exchange flow the platform is built around |
| Realm management | Operator `KeycloakRealmImport` vs keycloak-config-cli | **config-cli** | The CR is create-only and ignores day-2 edits; config-cli genuinely reconciles, including deletions |
| Gateway | agentgateway vs Envoy AI Gateway vs LiteLLM's own | **agentgateway v1.5.0** | Its CEL authorization applies to plain HTTP routes, which is what substitutes for kagent's missing authorizer. Others do not have that combination |
| Gateway API CRDs | vendor into repo vs sync from upstream tag | **Sync from tag v1.6.1** | ~1 MB of generated CRDs used unmodified; vendoring adds review noise and a manual refresh step. (local-path-provisioner *is* vendored — it needed local changes) |
| Grafana MCP | Grafana Cloud hosted `/mcp` vs self-hosted | **Self-hosted** | Keeps the tool surface inside the cluster where agentgateway can apply per-tool CEL authz, and keeps the egress allowlist narrow |
| kagent DB | chart's bundled Postgres vs shared instance | **Shared Postgres 17.5** | Bundled ships hardcoded `kagent`/`kagent` and is marked dev-only upstream |
| kagent DB credential | `database.postgres.url` vs `urlFile` | **`urlFile` + mounted Secret** | `url` is a plain values string and would commit the password |
| kagent sample agents | keep vs disable | **Disable all ten** | 16 pods would re-starve the node, and ten unrelated agents with broad toolsets obscure the two-agent comparison this build exists for |
| Agent pod label | discover upstream's vs pin our own | **Pin `kagent.dev/agent-pod=true`** | The L7 policy selector is load-bearing; it must not depend on a label upstream can rename |
| A2A implementation | `a2a-sdk` vs implement the wire format | **Implement directly** | `a2a.server.apps` does not exist in 1.1.2 — the layout moved between minors. Three spec-pinned endpoints are not worth a dependency that churns faster than the shim |
| Shim packaging | sidecar inside Holmes vs separate container | **Separate** | Keeps Holmes untouched, and makes the shim a genuine third-party BYO image — the case the controls must survive |
| Container registry | ghcr public vs ghcr private + pull secret | **Private + pull secret** | A pull secret is a small amount of config; publishing an image is outward-facing and unnecessary for a lab |
| SPIFFE/SPIRE | deploy vs defer | **Defer** | No adoption trigger has fired; `spiffe-spire.md` §12 says do not deploy |
| Tempo / LLM traces | deploy now vs defer | **Defer** | Keeps the build finishable; the redaction contract depends on trace shapes not yet observed |

# Summary: challenges and how they were resolved

| # | challenge | root cause | resolution |
|---|---|---|---|
| 2 | Holmes had unrestricted egress for 32 days while the manifest claimed an allowlist | Policy selected `app.kubernetes.io/name: holmes`; pod is `app=holmes`. A selector matching nothing = **no policy at all** | Fixed selector; documented the invariant; re-checked every later selector against running pods |
| 1 | LiteLLM never started — 35,981 failed creations over 32 days | `anthropic-api-key` Secret never created | Removed LiteLLM entirely; a permanently Degraded app destroys the health signal for everything else |
| 4 | New databases could not be created | `POSTGRES_DB` and initdb hooks only run on an **empty** volume; this one was initialized 2026-07-29 | Idempotent Sync-hook Job issuing the DDL |
| 14 | Bootstrap Job crash-looped: `syntax error at or near ":"` | `psql -c` does **not** interpolate `:'var'` — only stdin/file input does. `-v` is accepted silently | Pipe the statement instead of `-c`; verified both directions against the live DB |
| 15 | ArgoCD wedged; the fix could not deploy | A failing Sync hook gates the app, so the sync carrying the fix was blocked. **My own retry loop made it worse** by deleting the Job before ArgoCD could observe a terminal state | Stop interfering → terminate op → clear `operationState` → re-trigger. Added `backoffLimit: 2` + `activeDeadlineSeconds: 180` |
| 17 | Worker node went `NotReady` — "Kubelet stopped posting node status" | Nodes report the **Docker VM's** memory as allocatable, not their own container limit. Two nodes advertised ~14.8Gi on a 4.5GiB cluster | `docker update` to 4.5g/2.5g live, no restart, no state loss. **My plan's capacity math was wrong by 3x** because it trusted `kubectl` |
| 8 | Keycloak would have served OIDC under `/auth` | Chart defaults `http.relativePath` to the pre-17 path | Set to `/` explicitly — caught by rendering, not by reading the values table |
| 8 | Keycloak container would have exited immediately | Chart does not default `command`; `kc.sh` with no subcommand prints help | Set `kc.sh start --http-port=8080` per the chart's own README |
| 9 | Issuer vs reachability: browser needs `localhost:8081`, pods need Service DNS | No ingress in the lab | Exploit that `issuer` and `jwks` are independent fields. **Needed three times** — Keycloak, gateway, oauth2-proxy |
| — | Keycloak realm import aborted: `Cannot resolve variable 'env:VAR'` | config-cli substitutes over **raw file text before YAML parsing**, so it sees comments. A comment documenting the syntax broke the import | Rewrote the comment in prose; added the caveat as a warning |
| 23 | grafana-mcp ran but nothing could reach it | Chart sets **none** of three required flags: transport defaults to stdio, address to pod-loopback, allowed-hosts to loopback | Set all three; `*` for hosts is safe behind Cilium default-deny |
| 24 | grafana-mcp logged a SECURITY error on every start | Serving non-loopback with no caller auth; upstream says this will become a startup error | Added `MCP_GRAFANA_SERVER_TOKEN` + a caller secret |
| 25 | 16 pods appeared and threatened the node again | Chart enables ten sample agents by default, each a Deployment | Disabled in git; deleted CRs directly because the sync loop is slower than pods schedule |
| 29 | Every valid JWT rejected: "token uses the unknown key" | agentgateway fetches JWKS in the **control plane**, not the proxy. My policy allowed proxy→Keycloak only, so the fetch was silently dropped | Added controller egress. `i/o timeout` ≠ `connection refused` — the former is a policy drop |
| 30 | Requests the gateway allowed still 401'd | Gateway consumes the bearer token after validating | `preserveToken: true`. The tell was `endpoint=` in the access log |
| — | Nearly repeated the step-2 bug on the most security-critical rule | Drafted the L7 policy with `app: kagent`, which does not exist | Caught by checking running pods; `name` alone was also wrong (UI shares it) |
| 32 | kagent `/api/*` refuses everyone, token or not | Rejected by middleware ahead of the logged handler; earlier in the v2 wiring than `ProxyAuthenticator` | Unresolved, but **the security reading is favourable**: closed to all, not open to all. UI path via oauth2-proxy is the supported route |
| 38 | Cannot get the shim image into the cluster | Talos has no shell (`exec: "sh": not found`); gh token lacks `write:packages` | **BLOCKED** — needs `gh auth refresh -h github.com -s write:packages` |

# Summary: tests run and results

| # | test | result |
|---|---|---|
| 1 | Wave 0 — `agentic` app Healthy after LiteLLM prune (4 resources removed) | PASS |
| 2 | Keycloak claims: `groups` present and unprefixed, `agentgateway` in `aud` | **PASS** |
| 3 | Databases `keycloak` + `kagent` created by bootstrap Job | PASS |
| 4 | kagent used the shared Postgres (13 tables), not the bundled one | PASS |
| 5 | GatewayClass `agentgateway` Accepted; no Cilium contention | **PASS** |
| 6 | xDS survives default-deny — proxy deleted, re-established, Gateway stayed PROGRAMMED | **PASS** |
| 7 | Real traffic through gateway to a backend in another namespace | **PASS** (200) |
| 8 | Negative control: unrouted path is not proxied | **PASS** (404) |
| 9 | grafana-mcp: StreamableHTTP on 0.0.0.0:8000, endpoint `/mcp` | PASS |
| 10 | grafana-mcp: caller authentication enabled | PASS |
| 11 | kagent registered `grafana-mcp` RemoteMCPServer; tool server 124 tools | PASS |
| 12 | **Authorization: bob (reader) DELETE `/api/agents` → 403 `reason=Authorization`** | **PASS — the headline result** |
| 13 | No token → 401 `reason=JwtAuth` | PASS |
| 14 | Garbage token → 401 "token header is malformed" | PASS |
| 15 | kagent direct probe: `/api/*` 401 with and without token; `/health` 200 | PASS (documents behaviour) |
| 16 | oauth2-proxy `/oauth2/start` → correct Keycloak URL, client, scopes, redirect_uri | PASS |
| 17 | oauth2-proxy skip-auth route reaches upstream | PASS (200) |
| 18 | oauth2-proxy rejects a token whose `aud` is not `kagent-ui` | PASS (correct rejection) |
| 19–27 | A2A shim: 9 local protocol tests against a stub Holmes | **ALL PASS** |
| — | Interactive browser login through oauth2-proxy | NOT RUN — requires a human |
| — | Escalation test: agent pod → `POST /api/agents` blocked by L7 policy | NOT RUN — no agent pod exists yet |
| — | End-to-end investigation via A2A | NOT RUN — blocked on image + Anthropic key |

# Current state

**Deployed and healthy:** Gateway API CRDs v1.6.1 · Keycloak 26.7.2 + realm ·
agentgateway v1.5.0 + platform Gateway + CEL authz · grafana-mcp 1.3.0 with
caller auth · kagent v0.9.12 (controller, UI, tools, kmcp) + oauth2-proxy ·
Postgres with three databases · Cilium default-deny across five namespaces.

**Degraded:** Holmes — `ANTHROPIC_API_KEY` missing; `envRef:` resolves eagerly,
so it is a hard boot failure. The 33-day-old pod still runs, so the rollout is
blocked rather than down.

**Capacity:** worker 66% of 4.5GiB · control plane 86% of 2.5GiB.

# What remains

1. **`~/.secrets/anthropic-api-key`** — gates every agent answering anything.
2. **`gh auth refresh -h github.com -s write:packages`** — gates the shim image,
   and therefore the BYO agent.
3. Push the shim image (private) + `imagePullSecret`.
4. The two `Agent` CRs — `holmes-investigator` (BYO) and `grafana-analyst`
   (Declarative).
5. Kyverno — **not installed**; it is the only control on the `kubectl apply`
   path that the gateway never sees.
6. The verification checklist: escalation test from both agent types, egress
   allowlist test, `kubectl auth can-i --list` on both ServiceAccounts.
