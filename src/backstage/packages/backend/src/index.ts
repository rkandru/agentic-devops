/*
 * Backstage backend for the agent platform (new backend system).
 *
 * Installed on purpose, and nothing else: catalog (GitHub discovery of
 * agents/<team>/<agent>/catalog-info.yaml, Keycloak org), scaffolder (built-in
 * non-executing actions plus github:actions:dispatch only), auth (OIDC only),
 * permissions (platform policy), search (Postgres), user settings, a
 * read-only Argo CD backend. No proxy, no TechDocs, no Kubernetes plugin,
 * no MCP actions: each would be an extra way out of the pod or an extra
 * credential. Runbook: docs/runbooks/backstage.md.
 */
import { createBackend } from '@backstage/backend-defaults';

const backend = createBackend();

backend.add(import('@backstage/plugin-app-backend'));

// auth: OIDC (Keycloak / corporate SSO). The guest provider only exists in
// local development; it is never added when NODE_ENV=production (the image).
backend.add(import('@backstage/plugin-auth-backend'));
backend.add(import('./modules/auth'));
if (process.env.NODE_ENV !== 'production') {
  backend.add(import('@backstage/plugin-auth-backend-module-guest-provider'));
}

// catalog
backend.add(import('@backstage/plugin-catalog-backend'));
backend.add(import('@backstage/plugin-catalog-backend-module-scaffolder-entity-model'));
backend.add(import('@backstage/plugin-catalog-backend-module-logs'));
backend.add(import('@backstage-community/plugin-catalog-backend-module-keycloak'));
backend.add(import('./modules/catalog/keycloakOrg'));
// Agent Onboarding: the platform Catalog as Resources, agent owners as
// team groups (ticket 08).
backend.add(import('./modules/catalog/agentCatalog'));
// GitHub discovery needs the GitHub App; without it (catalog.providers.github
// absent) the module registers nothing.
backend.add(import('@backstage/plugin-catalog-backend-module-github'));

// scaffolder
backend.add(import('@backstage/plugin-scaffolder-backend'));
backend.add(import('./modules/scaffolder/actions'));

// permissions
backend.add(import('@backstage/plugin-permission-backend'));
backend.add(import('./modules/permission'));

// search
backend.add(import('@backstage/plugin-search-backend'));
backend.add(import('@backstage/plugin-search-backend-module-pg'));
backend.add(import('@backstage/plugin-search-backend-module-catalog'));

backend.add(import('@backstage/plugin-user-settings-backend'));

// Agent Onboarding: the agent page's read-only Agent Spec route (ticket 08).
backend.add(import('./plugins/agentOnboarding/plugin'));

// Argo CD, read-only
backend.add(import('./modules/argocd/readOnly'));

backend.start();
