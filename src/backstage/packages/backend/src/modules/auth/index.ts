/*
 * Auth provider `oidc` (Keycloak on the homelab, corporate SSO at the
 * company), with ONE sign-in resolver: the IdP's `preferred_username` must
 * name a User entity already in the catalog (ingested from the org by the
 * Keycloak provider, catalog/keycloakOrg.ts). Anyone else is refused; there is
 * no fallback that signs in a user the catalog does not know
 * (`dangerouslyAllowSignInWithoutUserInCatalog` is never set), and the guest
 * provider is not installed in production (index.ts).
 */
import { createBackendModule } from '@backstage/backend-plugin-api';
import {
  authProvidersExtensionPoint,
  createOAuthProviderFactory,
  createSignInResolverFactory,
  OAuthAuthenticatorResult,
} from '@backstage/plugin-auth-node';
import { splitOidcAuthenticator } from './splitOidcAuthenticator';

type OidcResult = OAuthAuthenticatorResult<{
  userinfo: { preferred_username?: string };
}>;


export const preferredUsernameMatchingUserEntityName =
  createSignInResolverFactory<OidcResult>({
    create() {
      return async (info, ctx) => {
        const username = info.result.fullProfile.userinfo.preferred_username;
        if (!username) {
          throw new Error('The identity provider sent no preferred_username');
        }
        // Throws NotFoundError when no User entity has this name: sign-in refused.
        return ctx.signInWithCatalogUser({ entityRef: { name: username } });
      };
    },
  });

export default createBackendModule({
  pluginId: 'auth',
  moduleId: 'oidc-split-provider',
  register(reg) {
    reg.registerInit({
      deps: { providers: authProvidersExtensionPoint },
      async init({ providers }) {
        providers.registerProvider({
          providerId: 'oidc',
          factory: createOAuthProviderFactory({
            authenticator: splitOidcAuthenticator as any,
            signInResolverFactories: { preferredUsernameMatchingUserEntityName },
          }),
        });
      },
    });
  },
});
