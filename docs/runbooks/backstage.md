# Runbook: Backstage on the homelab (and what changes at the company)

Backstage is the developer portal in front of Agent Onboarding (spec:
Backstage section; ticket 11 built it, ticket 08 adds the templates). It is
deployed the way the company's instance will be, so this runbook doubles as
the plan for upgrading the company's old Backstage.

| What | Where |
|---|---|
| App (Backstage 1.57.0, new backend + frontend systems) | `src/backstage/` |
| Image | `ghcr.io/rkandru/backstage-agents@sha256:…` (private), built by `scripts/backstage-image.sh` |
| Chart (company defaults) / homelab values | `deploy/backstage/chart/`, `deploy/backstage/values-homelab.yaml` |
| Argo CD Application | talos-homelab `apps/backstage.yaml` (branch `feat/agent-onboarding`) |
| Namespace | `backstage` (Pod Security `restricted`) |
| Secrets | OpenBao `secret/platform/backstage/{auth,oidc,postgres,ghcr-pull,github-app,argocd}` through ESO store `platform-secrets` |
| Keycloak | realm `platform`: client `backstage`, groups `devops`, `team-platform`, `team-demo` (`deploy/keycloak/realm-platform.yaml`) |
| Scripts | `scripts/backstage-{secrets,realm-apply,ghcr-pull,image,github-app-wizard,github-app-test,argocd-token}.sh` |

**Rule for every step:** no script prints a secret, and none takes one as an
argument. They pass values to OpenBao on `kubectl exec` stdin (as
`scripts/lib/openbao.sh` does) and to `curl` as a config file on stdin.

## What runs

- `Deployment/backstage`: 2 replicas (stateless), `PodDisruptionBudget`
  `minAvailable: 1`, rolling update with `maxUnavailable: 0`, topology spread
  by node (best effort: on the homelab both replicas land on the one worker),
  a 10 s `preStop` sleep so the Gateway stops routing before shutdown.
  Probes: `/.backstage/health/v1/liveness` (startup + liveness) and
  `/.backstage/health/v1/readiness`.
- Pod hardening: `runAsNonRoot` (uid 1000), `readOnlyRootFilesystem` with an
  emptyDir on `/tmp` (the only writable path: scaffolder workspaces), all
  capabilities dropped, `allowPrivilegeEscalation: false`, seccomp
  `RuntimeDefault`, `automountServiceAccountToken: false` on the
  ServiceAccount and the pod, no RoleBinding anywhere, `enableServiceLinks:
  false`.
- `StatefulSet/backstage-postgres`: Postgres 18 (alpine, digest-pinned), the
  same hardening (uid 70), a 2 GiB `local-path` volume. Role `backstage`
  (no superuser, no CREATEDB) owns database `backstage`; each plugin gets a
  schema (`pluginDivisionMode: schema`), which is also what a managed
  Postgres at the company gives one application user.
- `HTTPRoute/backstage` on Gateway `agentgateway-system/platform`, host
  `backstage.localhost`.
- Cilium: `default-deny` for every pod in `backstage`; Backstage accepts only
  the Gateway's proxy pods on 7007 and may reach only DNS, Keycloak (8080),
  its Postgres (5432), the Argo CD API server (8080) and `api.github.com` /
  `github.com` (443, by FQDN); Postgres accepts only Backstage and has no
  egress. Two small policies in other namespaces open the other ends:
  `agentgateway-system/gateway-to-backstage` (proxy egress) and
  `keycloak/backstage-to-keycloak` (Keycloak ingress). Cilium policies add
  up, so these do not change what those namespaces already allow.

### Plugins (and what is deliberately absent)

Backend (`packages/backend/src/index.ts`): catalog (+ Keycloak org, GitHub
discovery, scaffolder entity model, logs), scaffolder, auth (OIDC only),
permission (platform policy), search (Postgres, catalog collator), user
settings, a GET-only Argo CD backend. **Not installed:** the proxy, TechDocs
(runs mkdocs/docker), the Kubernetes plugin (needs a ServiceAccount token),
MCP actions, notifications/signals, the guest provider (dev builds only).

Scaffolder actions: the built-ins (`fetch:*`, `debug:*`, `catalog:*`,
`fs:*`; none runs a shell or code) plus `github:actions:dispatch`. No
`publish:*`, no `github:repo:*`, no PR creation. The permission policy
additionally lets a template execute only the action ids in
`ALLOWED_ACTIONS` (`modules/permission/policy.ts`).

### Who may do what (permission policy)

`modules/permission/policy.ts`, deny by default:

| Who | May |
|---|---|
| Members of `permission.platform.adminGroups` (`group:default/devops`) | everything |
| Hooks in `modules/permission/extensions.ts` | decide which `github:actions:dispatch` a user may run (see *Agent front door* below; first decision wins) |
| Anyone signed in | read the catalog and locations, refresh/validate an entity, read template parameters/steps, create a task, read/cancel **their own** tasks, execute `ALLOWED_ACTIONS` |
| Anyone signed in | **not**: register or delete locations/entities, template editor/dry-run, other users' tasks, any permission the policy does not name |

### Login

- Provider `oidc` (`modules/auth/`): Keycloak on the homelab, corporate SSO at
  the company. One sign-in resolver: the IdP's `preferred_username` must be a
  User entity in the catalog. `dangerouslyAllowSignInWithoutUserInCatalog`
  is never set; a person Keycloak knows but the catalog does not is refused.
- Users and groups come from Keycloak (`@backstage-community/plugin-catalog-backend-module-keycloak`,
  every 15 minutes) through the `backstage` client's service account
  (realm-management `view-users`, `query-users`, `query-groups` only).
  `modules/catalog/keycloakOrg.ts` ingests **only users who belong to at
  least one group**: a Keycloak user with no team is "unknown" to Backstage.
- The homelab's issuer split (docs/PLATFORM-BUILD-NOTES.md step 9):
  Keycloak's issuer is `http://localhost:8081` (a browser port-forward); the
  pods reach it at `keycloak-keycloakx-http.keycloak.svc`. `backchannelBaseUrl`
  in the provider config sends the token/userinfo/JWKS calls there while the
  browser goes to `localhost:8081`. At the company: unset.

### Config layering

The image starts `start.sh`, which passes `app-config.yaml` +
`app-config.production.yaml` (in the image) + `/etc/backstage/app-config.deploy.yaml`
(ConfigMap from the chart: URLs, hostnames, admin groups) and, **only if
`GITHUB_APP_ID` is set**, `app-config.github-app.yaml` (GitHub integration
and agent discovery). Secrets are only environment variables from
ExternalSecrets.

## First deploy (fresh cluster)

OpenBao and ESO must be up (docs/runbooks/openbao.md), and Keycloak's realm
applied.

```sh
scripts/backstage-secrets.sh          # auth, oidc, postgres -> OpenBao; oidc also -> keycloak-realm-secrets
scripts/backstage-realm-apply.sh      # only while realm-platform.yaml is unmerged (see below)
scripts/backstage-ghcr-pull.sh        # GHCR read:packages token -> OpenBao (the image is private)
kubectl apply -f <talos-homelab>/apps/backstage.yaml
kubectl -n backstage get externalsecret,pods     # backstage-github-app / backstage-argocd stay
                                                 # SecretSyncedError until their human steps
```

`backstage-realm-apply.sh` runs the branch's realm file through the same
keycloak-config-cli image as the `keycloak-config` Application's hook Job,
once, as a Job labelled like it. Needed only until talos-homelab and this
repo's branch are merged: the `keycloak-config` Application syncs
`deploy/keycloak` from `main`, which has no `backstage` client yet. Caveat:
if that Application syncs from `main` in the meantime, keycloak-config-cli
removes the client and groups it created; re-run the script.

**Before merging to `main`:** `keycloak-realm-secrets` must have key
`BACKSTAGE_CLIENT_SECRET` (`backstage-secrets.sh` adds it), or the realm
import aborts on the unresolved variable.

## Opening it in a browser (homelab)

Two port-forwards, on exactly these local ports (the OIDC redirect URI and
Keycloak's issuer are pinned to them):

```sh
kubectl -n keycloak            port-forward svc/keycloak-keycloakx-http 8081:80
kubectl -n agentgateway-system port-forward svc/platform               7007:8080
open http://backstage.localhost:7007/
```

`*.localhost` resolves to loopback in browsers and curl, and the Gateway
routes by that hostname. Sign in with a Keycloak user that is in a group
(e.g. `alice`, `bob`, or the test user `backstage-dev`, password in
`~/.secrets/backstage-test-users.json`).

## Secrets

| OpenBao path | Properties | Made by | Used as |
|---|---|---|---|
| `platform/backstage/auth` | `sessionSecret` | `backstage-secrets.sh` | `AUTH_SESSION_SECRET` (login session cookie) |
| `platform/backstage/oidc` | `clientSecret` | `backstage-secrets.sh` (+ Keycloak side) | `OIDC_CLIENT_SECRET` (login and org sync) |
| `platform/backstage/postgres` | `password`, `superuserPassword` | `backstage-secrets.sh` | Backstage gets `password` only; the Postgres pod gets both |
| `platform/backstage/ghcr-pull` | `username`, `token` | `backstage-ghcr-pull.sh` (you) | dockerconfigjson pull secret `ghcr-pull` |
| `platform/backstage/github-app` | `appId`, `clientId`, `clientSecret`, `privateKey`, `webhookSecret`, `slug` | `backstage-github-app-wizard.sh` (you) | `GITHUB_APP_*` |
| `platform/backstage/argocd` | `token` | `backstage-argocd-token.sh` (you, after the Argo CD PR) | `ARGOCD_TOKEN` |

Backend-to-backend auth needs no static key: the new backend system signs
plugin tokens with keys it generates and keeps in its database (shared by
both replicas, rotated automatically), and user tokens likewise.

Rotation: `scripts/backstage-secrets.sh --rotate` writes new auth, oidc and
postgres values; then `scripts/backstage-realm-apply.sh` (Keycloak gets the
new client secret), and for Postgres, which reads passwords only at initdb:

```sh
kubectl -n backstage exec -i backstage-postgres-0 -- sh -c \
  'psql -U postgres -v pw="$BACKSTAGE_PASSWORD" -c "ALTER ROLE backstage PASSWORD :'"'"'pw'"'"'"'
# after ESO refreshed the Secret (force: kubectl -n backstage annotate externalsecret backstage-postgres-superuser force-sync=$(date +%s) --overwrite)
kubectl -n backstage rollout restart statefulset/backstage-postgres deployment/backstage
```

## GitHub App `backstage-agents` (human step)

```sh
scripts/backstage-github-app-wizard.sh
```

Opens GitHub's App-manifest page pre-filled (contents read, actions write,
metadata read, no webhook, private), stores the credentials in OpenBao,
asks you to install it on `rkandru/agentic-devops` only, then runs
`scripts/backstage-github-app-test.sh`: it must list only `agentic-devops`,
read a file, list workflows, and be **refused** creating a branch, writing a
file, opening a PR and reading another repo. Finally it restarts Backstage,
which then loads `app-config.github-app.yaml` and discovers
`agents/<team>/<agent>/catalog-info.yaml` on branch `feat/agent-onboarding`
(homelab; `main` at the company) every 10 minutes. Re-run the test any time:
`scripts/backstage-github-app-test.sh`.

## Argo CD plugin (human step)

The read-only Argo CD account is an `argocd` Application change (talos-homelab
PR "Read-only Argo CD account for Backstage": `accounts.backstage: apiKey`
and `role:backstage-readonly` = `get` on applications in project `agents`).
After it is merged and synced:

```sh
scripts/backstage-argocd-token.sh     # mints a 90-day token, proves it is read-only, stores it, restarts Backstage
```

Until then the Argo CD tab on an entity shows an error instead of data. The
Backstage side is read-only independently: `modules/argocd/readOnly.ts`
answers 405 to anything but GET.

## Building the image

```sh
scripts/backstage-image.sh            # prints ghcr.io/rkandru/backstage-agents@sha256:...
```

Multi-stage (`src/backstage/Dockerfile`): build (yarn install --immutable,
tsc, backend bundle), production `node_modules`, then a runtime stage on
`node:24-trixie-slim` (digest-pinned) without npm/corepack/yarn, files owned
by root, running as uid 1000. Built for `linux/amd64` and `linux/arm64`,
pushed with an SBOM and provenance attestation
(`docker buildx imagetools inspect <ref> --format '{{ json .SBOM }}'`), then
scanned by Trivy (`aquasec/trivy`, pinned). The script fails on any CRITICAL
not listed in `src/backstage/security/trivyignore.yaml` (each entry: why,
who, expiry) and also writes a CycloneDX SBOM to
`src/backstage/security/sbom.cdx.json`. Put the digest in
`deploy/backstage/values-homelab.yaml` `image.digest`, commit, push; Argo CD
rolls it out with no downtime.

## Upgrading

### This instance (routine)

1. `cd src/backstage && yarn backstage-cli versions:bump` (updates
   `backstage.json` and every `@backstage/*` package together; Renovate
   leaves those alone on purpose). Community and Roadie plugins and other
   npm packages come as weekly grouped Renovate PRs with a 3-day age gate
   (`src/backstage/renovate.json`, extended from the root `renovate.json`).
2. Read the release notes' breaking changes; diff
   `@backstage/plugin-auth-backend-module-oidc-provider`'s
   `dist/authenticator.cjs.js` against `modules/auth/splitOidcAuthenticator.ts`
   (whose `initialize` is a copy plus the issuer split).
3. `yarn tsc`, `scripts/backstage-image.sh`, update the digest, push.
   Database migrations run on start; replicas roll one at a time.

### The company's old instance → this shape

The company's Backstage predates the new backend system. In order, each step
deployable on its own:

1. **Pin and record** the current release (`backstage.json`) and plugin
   list; take a database backup.
2. **Bump to the last release before the target** in steps the release
   notes allow (`yarn backstage-cli versions:bump --release <x>`), fixing
   breaking changes per release.
3. **Backend to the new backend system**: replace
   `packages/backend/src/index.ts` + `plugins/*.ts` (`createRouter`,
   `PluginEnvironment`, `useHotMemoize`) with `createBackend()` and
   `backend.add(import('<plugin>'))` per plugin, as in this repo. Custom
   backend code becomes `createBackendModule`s (auth providers → auth
   module, catalog processors/providers → catalog module, permission policy
   → `policyExtensionPoint`, scaffolder actions →
   `scaffolderActionsExtensionPoint`). Legacy `backend.auth.keys` static
   secrets are no longer needed for service-to-service auth.
4. **Auth**: replace any `dangerouslyAllowSignInWithoutUserInCatalog` /
   custom resolver that invents users with a catalog-only resolver; remove the
   guest provider from production config and backend.
5. **Permissions**: turn on `permission.enabled` with this policy (deny by
   default) after the catalog's org data is complete, or users lose access.
6. **Frontend**: the new frontend system is optional for the upgrade; this
   repo uses it (`createApp` from `@backstage/frontend-defaults`), and
   ticket 08's field extensions are written for it. Legacy plugins can be
   wrapped with `convertLegacyPlugin` in the meantime.
7. Rebuild the image with this Dockerfile shape (non-root, read-only root),
   deploy with this chart and the company values (below).

## What changes at the company

Same: the app, image, chart, policy, scripts' shape, ExternalSecret paths and
the store name `platform-secrets`. Different (chart values unless noted):

| | Homelab | Company |
|---|---|---|
| SSO | Keycloak realm `platform`, client `backstage` | corporate SSO (OIDC). `oidc.metadataUrl` = its discovery URL, `oidc.backchannelBaseUrl` empty. Users/groups: the corporate directory's provider (e.g. Microsoft Graph or LDAP org module) instead of the Keycloak one, keeping the "only members of a team group" rule; `permission.adminGroups` = the DevOps group's entity ref |
| Hostname / TLS | `http://backstage.localhost:7007`, port-forward to the Gateway's HTTP listener | `baseUrl`/`hostname` = the real `https://` name; `gateway.sectionName: https` on a Gateway listener with that certificate (TLS ends at the Gateway); `upgrade-insecure-requests` can go back to its default |
| Database | in-cluster Postgres StatefulSet, 1 replica, local disk | managed HA Postgres: `database.inCluster: false`, `database.host`, `database.sslMode: verify-full`; the `backstage` role and database created by the DBA (no superuser, no CREATEDB) |
| Secrets | OpenBao, ESO store `platform-secrets` | Vault behind the same store name and paths; no change to the chart |
| Image pull | GHCR pull secret `ghcr-pull` from OpenBao | the company registry (mirror), usually node-level credentials: `image.pullSecret: ""` |
| Replicas | 2 on one worker node (spread is best effort) | 2+ across zones (`replicas`, and the spread becomes effective) |
| Network | Cilium default-deny, egress FQDNs `api.github.com`, `github.com` | same; plus the corporate SSO's FQDN in `egressFQDNs` if it is outside the cluster (and `keycloak.namespace: ""`) |
| GitHub | App `backstage-agents` on `rkandru/agentic-devops` | an App in the company org, installed on the agents repo only; `github.org`, `github.repositoryPattern`, `github.branch: main` |
| Argo CD | `https://argocd-server.argocd.svc` with its self-signed cert as `argocd.caCert` | the company Argo CD URL; `argocd.caCert` empty if its certificate chains to a trusted CA |
| Audit | JSON logs on stdout (auditor service: `isAuditEvent: true`, user ref, plugin) | shipped to the company's log store / SIEM |

## Audit and logs

The new backend's auditor service is on by default: catalog, scaffolder,
auth and permission write audit events (who, what, outcome) as JSON log
lines with `"isAuditEvent":true`; scaffolder task logs are stored per task in
the database and also logged. Read them with
`kubectl -n backstage logs deploy/backstage | grep isAuditEvent`. They reach
Loki once the cluster ships pod logs; today the `monitoring` Application ships
metrics only (the same gap as OpenBao's audit log, ticket 06).

## Resources

Requests per Backstage replica 100m CPU / 384 MiB (limit 768 MiB, V8 heap
512 MiB), Postgres 50m / 96 MiB (limit 256 MiB). See ticket 11 for measured
usage.

## Troubleshooting

- **Login loops or "redirect_uri invalid"**: both port-forwards must be on
  8081 and 7007 and the URL must be `http://backstage.localhost:7007`.
- **"Failed to sign-in, unable to resolve user identity"**: the user has no
  User entity: not in any Keycloak group, or the org sync has not run yet
  (every 15 min; `kubectl -n backstage logs deploy/backstage | grep Keycloak`).
- **Pods `ImagePullBackOff`**: `kubectl -n backstage get externalsecret ghcr-pull`;
  run `scripts/backstage-ghcr-pull.sh`.
- **No agents in the catalog**: the GitHub App is not set up
  (`GITHUB_APP_ID unset` in the log) or the branch filter is wrong.

## Agent front door (ticket 08)

Templates *New agent*, *Edit agent* and *Decommission agent*
(`backstage/templates/*-agent.yaml`). Each has exactly one step,
`github:actions:dispatch` of `.github/workflows/agent-pr.yaml` on
`feat/agent-onboarding` (inputs: [agent-pr-workflow.md](agent-pr-workflow.md)),
with `requester: ${{ user.ref }}`. They write no files; the Agent PR Workflow
writes `agents/**` and opens the PR. The task's output links to the run
(`returnWorkflowRunDetails`) and to a PR search on the body marker
`agent-pr:agents/<team>/<agent>`.

### Where the data comes from

| What | How | Code |
|---|---|---|
| Templates | catalog location `backstage/templates/*-agent.yaml` on `${GITHUB_BRANCH}`, `rules: [{allow: [Template]}]` | `app-config.github-app.yaml` |
| Catalog MCP servers, external services, runtimes, skills | the same repo's `catalog/mcp/*.yaml`, `catalog/external/*.yaml`, `catalog/runtimes/*.yaml`, `catalog/skills.yaml`, each location `allow: [Resource]`. A catalog **parser** turns the `platform.agentic/v1` files into `Resource` entities: `resource:<server>` (`spec.type: mcp-server`, `spec.tools[{name, access}]`), `resource:<service>` (`external-service`, `spec.access`), `resource:runtime-<name>` (`agent-runtime`), `resource:skill-<name>` (`agent-skill`, `spec.versions`). Credentials are not copied. Only files at those paths are converted | `modules/catalog/agentCatalog*.ts` |
| Agents | GitHub discovery of `agents/*/*/catalog-info.yaml` (generated by `agentspec catalog-info`). A processor sets `spec.owner` to `group:default/team-<team>` from the `platform.agentic/team` label (the file says `group:<team>`); `dependsOn` links the agent to its MCP servers and external services | same |
| The live Agent Spec, prompt and blob SHA | `GET /api/agent-onboarding/agents/:team/:agent` (signed-in users): reads `agent.yaml` and its prompt file at `agentPlatform.branch` through the GitHub App (contents read). `baseSha` = the blob SHA the workflow compares `base_sha` with. Also returns `canManage` | `plugins/agentOnboarding/plugin.ts` |

Decision: Resources in the catalog rather than a picker backend route, so
the pickers use the permission-checked catalog API and agents get real
`dependsOn` relations. The one backend route exists because the Edit button
needs the file's blob SHA and prompt text, which the catalog does not hold.

Config (`app-config.yaml`, overridden in `app-config.production.yaml`):

```yaml
agentPlatform:
  repoUrl: https://github.com/${GITHUB_ORG}/agentic-devops
  branch: ${GITHUB_BRANCH}          # dispatch ref, PR base branch, the branch the route reads
  workflowId: agent-pr.yaml
  teamGroupPrefix: team-            # team <t> = group:default/team-<t>
  catalogOwner: group:default/devops
```

The templates hard-code the repo, `agent-pr.yaml` and `feat/agent-onboarding`.
**When `feat/agent-onboarding` merges:** change `feat/agent-onboarding` to
`main` in the three templates and set `github.branch: main` in
`deploy/backstage/values-homelab.yaml`; `templates.test.ts` fails if the
templates and `app-config.yaml` disagree.

### Who may run what

`modules/permission/extensions.ts` decides `scaffolder.action.execute` on the
rendered step input, so neither the form nor a crafted API request can get
around it. For anyone signed in (DevOps are allowed everything earlier):

- `github:actions:dispatch` only with `repoUrl`, `workflowId`,
  `branchOrTagName` and `workflowInputs.base_branch` = `agentPlatform`, and
  `workflowInputs.requester` = the user's own entity ref;
- and `op = create` (anyone), or `team` = one of the user's teams
  (`group:default/team-<team>` in their ownership refs) for update/delete;
- otherwise only `fetch:*`, `catalog:fetch`, `debug:log`.

The agent card shows Edit and Decommission only when the route says
`canManage` (same function, `agentPlatform/config.ts`). The Agent PR
Workflow (`AGENT_PR_DISPATCHERS`, `base_sha`) and CODEOWNERS check again.
Tests: `packages/backend/src/modules/permission/extensions.test.ts` runs the
rule through the scaffolder's own condition rules.

### Frontend

`packages/app/src/modules/agentOnboarding/`:

- field extensions `AgentTeamPicker`, `AgentRuntimePicker`,
  `AgentToolsPicker` (MCP server, then a tool multi-picker with read/write
  chips), `AgentExternalServicePicker` (read/write), `AgentSkillPicker`
  (central skill + version; git skills already in a spec are kept),
  `AgentSpecReview` (the last page: the exact `spec_json` as YAML);
- an entity card on `ai-agent` Components: owner, runtime, model, tools with
  read/write, external services, skills, budget, Edit/Decommission. Argo CD
  health is the Argo CD plugin's own overview card and tab on the same page
  (an error or empty table until the `backstage` Argo CD account token is in
  OpenBao, talos-homelab PR #3);
- *Edit agent* opens `/create/templates/default/edit-agent?formData=<json>`:
  the scaffolder (1.57) reads `formData` from the query string, so no custom
  page is needed. `formData` carries the spec fields, the prompt and
  `base_sha`. Sending an unchanged spec back reproduces `agent.yaml` byte for
  byte, so the PR shows only what changed.

`modules/signals`: a no-op `signalApiRef`. The signals plugin is not
installed, but the user-settings storage API needs it; without this every
entity page crashed.

Form fields carry the Agent Spec schema's constraints;
`packages/backend/src/templates.test.ts` fails when a template drifts from
`schemas/agent-spec.schema.json` or from the workflow's input contract.

### Local development

```sh
docker run -d --name bs-pg -p 5432:5432 -e POSTGRES_PASSWORD=postgres -e POSTGRES_DB=backstage postgres:18-alpine
# app-config.local.yaml (git-ignored, never in production):
#   auth: {providers: {guest: {userEntityRef: user:default/<you>, ownershipEntityRefs: [user:default/<you>, group:default/team-demo]}}}
#   catalog.locations: type file, targets ../../backstage/templates/*-agent.yaml, ../../catalog/..., ../../agents/*/*/catalog-info.yaml, plus a Users/Groups file
#   argocd: {appLocatorMethods: [{type: config, instances: [{name: local, url: https://argocd.invalid, token: none}]}]}
#   agentPlatform: {devLocalRepoDir: ../..}   # read agent.yaml from disk instead of GitHub; ignored when NODE_ENV=production
yarn start
```

Without a GitHub token a submitted form fails at the dispatch ("No token
available for host github.com") after the permission check. Use the
template editor's dry-run (DevOps only) to see the exact dispatch input.

### Seeing it on the homelab

Needs, in this order: the GHCR pull secret (`scripts/backstage-ghcr-pull.sh`),
the GitHub App (`scripts/backstage-github-app-wizard.sh`), and for real PRs
the Agent PR Workflow's own App plus `AGENT_PR_DISPATCHERS` containing
`backstage-agents[bot]` ([agent-pr-workflow.md](agent-pr-workflow.md)).
Then open Backstage (above), sign in as `backstage-dev` (team-demo):
*Create* lists the three templates; *Catalog → hello (demo)* shows the agent
card with Edit and Decommission. A member of another team (e.g. a test user
in `team-platform`) sees the card without the buttons. `backstage-outsider`
is in no group, so it cannot sign in at all (ticket 11).

