# Backstage for the agent platform

Created with `@backstage/create-app` 0.9.4 (Backstage 1.57.0, new backend and
frontend systems), then cut down to what the platform needs. Deployment,
secrets, login, upgrades and what changes at the company:
[`docs/runbooks/backstage.md`](../../docs/runbooks/backstage.md).

| Where | What |
|---|---|
| `packages/backend/src/index.ts` | the plugin list (and why nothing else) |
| `packages/backend/src/modules/auth/` | `oidc` provider with the homelab's issuer split, catalog-only sign-in resolver |
| `packages/backend/src/modules/permission/` | the platform policy; `extensions.ts` is where ticket 08 adds agent rules |
| `packages/backend/src/modules/catalog/keycloakOrg.ts` | Keycloak users/groups, only users in a group |
| `packages/backend/src/modules/scaffolder/actions.ts` | `github:actions:dispatch`, the only extra action |
| `packages/backend/src/modules/argocd/readOnly.ts` | Argo CD backend, GET only |
| `packages/app/src/modules/auth/` | sign-in page (OIDC only in production) |
| `app-config*.yaml`, `start.sh` | config layering; optional GitHub App config |
| `Dockerfile`, `security/trivyignore.yaml` | image (built by `scripts/backstage-image.sh`) and Trivy exceptions |

Local development: Node 24, a Postgres on localhost:5432 (`app-config.yaml`),
and an `app-config.local.yaml` with `auth: {providers: {guest: {}}}`; then
`yarn install && yarn start`.
