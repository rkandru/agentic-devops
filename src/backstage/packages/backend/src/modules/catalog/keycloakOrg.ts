/*
 * Users and groups come from Keycloak (corporate SSO's directory at the
 * company) through @backstage-community/plugin-catalog-backend-module-keycloak.
 * Config: catalog.providers.keycloakOrg (app-config.production.yaml).
 *
 * Policy added here: a user is ingested only if they belong to at least one
 * group (a team, `devops`, ...). A realm user with no group therefore has no
 * User entity, and the sign-in resolver refuses them. This is the homelab's
 * "unknown user"; at the company it is anyone in the corporate directory who
 * is not in a team that uses the platform.
 */
import { createBackendModule } from '@backstage/backend-plugin-api';
import {
  keycloakTransformerExtensionPoint,
  sanitizeUserNameTransformer,
  UserTransformer,
} from '@backstage-community/plugin-catalog-backend-module-keycloak';

export const onlyGroupMembers: UserTransformer = async (
  entity,
  user,
  realm,
  groups,
) => {
  const sanitized = await sanitizeUserNameTransformer(entity, user, realm, groups);
  if (!sanitized?.spec.memberOf?.length) return undefined;
  return sanitized;
};

export default createBackendModule({
  pluginId: 'catalog',
  moduleId: 'keycloak-org-policy',
  register(reg) {
    reg.registerInit({
      deps: { keycloak: keycloakTransformerExtensionPoint },
      async init({ keycloak }) {
        keycloak.setUserTransformer(onlyGroupMembers);
      },
    });
  },
});
