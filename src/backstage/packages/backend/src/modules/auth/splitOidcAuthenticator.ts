/*
 * OIDC sign-in with an optional "split horizon": the browser and the backend
 * reach the identity provider at different addresses.
 *
 * Why: on the homelab, Keycloak has no ingress. Browsers reach it through a
 * port-forward at http://localhost:8081, so that is its issuer and every URL
 * in its discovery document; the Backstage pods cannot reach localhost:8081.
 * (docs/PLATFORM-BUILD-NOTES.md step 9: every Keycloak client on this
 * platform needs this split.) With `backchannelBaseUrl` set, the endpoints
 * the BACKEND calls (token, userinfo, JWKS, revocation, introspection) are
 * rewritten to that base URL, while the authorization endpoint the BROWSER
 * is sent to, and the issuer the ID token is checked against, stay as
 * Keycloak advertises them.
 *
 * At the company the IdP has one real https hostname: leave
 * `backchannelBaseUrl` unset and this behaves exactly like the upstream
 * `oidc` provider (@backstage/plugin-auth-backend-module-oidc-provider).
 *
 * UPGRADES: `initialize` is a copy of the upstream oidcAuthenticator's, plus
 * the rewrite; start/authenticate/refresh/logout are upstream's, unchanged.
 * When bumping Backstage, diff upstream's dist/authenticator.cjs.js against
 * this file (docs/runbooks/backstage.md "Upgrading").
 */
import crypto from 'node:crypto';
import { Issuer, Strategy, custom, TokenSet, UserinfoResponse } from 'openid-client';
import {
  createOAuthAuthenticator,
  PassportOAuthAuthenticatorHelper,
} from '@backstage/plugin-auth-node';
import { oidcAuthenticator } from '@backstage/plugin-auth-backend-module-oidc-provider';

const BACKCHANNEL_ENDPOINTS = [
  'token_endpoint',
  'userinfo_endpoint',
  'jwks_uri',
  'revocation_endpoint',
  'introspection_endpoint',
] as const;

/** Rewrites `url` to `backchannelBaseUrl` when it lives under `issuerOrigin`. */
export function toBackchannel(
  url: string | undefined,
  issuerOrigin: string,
  backchannelBaseUrl: string,
): string | undefined {
  if (!url) return url;
  const u = new URL(url);
  if (u.origin !== issuerOrigin) return url;
  const b = new URL(backchannelBaseUrl);
  u.protocol = b.protocol;
  u.host = b.host;
  return u.toString();
}

const timeoutOptions = (timeout: number) => (_url: URL, options: any) => ({
  ...options,
  timeout,
});

export const splitOidcAuthenticator = createOAuthAuthenticator({
  ...oidcAuthenticator,
  initialize({ callbackUrl, config }) {
    const clientId = config.getString('clientId');
    const clientSecret = config.getString('clientSecret');
    const metadataUrl = config.getString('metadataUrl');
    const backchannelBaseUrl = config.getOptionalString('backchannelBaseUrl');
    const customCallbackUrl = config.getOptionalString('callbackUrl');
    const initializedPrompt = config.getOptionalString('prompt');
    const startUrlSearchParams =
      (config.getOptional('startUrlSearchParams') as Record<string, string>) ||
      {};
    const httpOptions = timeoutOptions(10_000);
    Issuer[custom.http_options] = httpOptions;

    const promise = Issuer.discover(metadataUrl).then(discovered => {
      let issuer = discovered;
      if (backchannelBaseUrl) {
        const issuerOrigin = new URL(discovered.metadata.issuer).origin;
        const metadata = { ...discovered.metadata };
        for (const key of BACKCHANNEL_ENDPOINTS) {
          const value = metadata[key] as string | undefined;
          if (value) {
            metadata[key] = toBackchannel(value, issuerOrigin, backchannelBaseUrl);
          }
        }
        issuer = new Issuer(metadata);
      }
      issuer[custom.http_options] = httpOptions;
      issuer.Client[custom.http_options] = httpOptions;
      const client = new issuer.Client({
        access_type: 'offline',
        client_id: clientId,
        client_secret: clientSecret,
        redirect_uris: [customCallbackUrl || callbackUrl],
        response_types: ['code'],
        token_endpoint_auth_method: 'client_secret_basic',
        id_token_signed_response_alg: 'RS256',
      });
      client[custom.http_options] = httpOptions;
      const strategy = new Strategy(
        { client, passReqToCallback: false },
        (
          tokenset: TokenSet,
          userinfo: UserinfoResponse,
          done: (err: any, user?: any, info?: any) => void,
        ) => {
          if (typeof done !== 'function') {
            throw new Error(
              'OIDC IdP must provide a userinfo_endpoint in the metadata response',
            );
          }
          done(
            undefined,
            { tokenset, userinfo },
            { refreshToken: tokenset.refresh_token },
          );
        },
      );
      const helper = PassportOAuthAuthenticatorHelper.from(strategy);
      return { helper, client, strategy };
    });
    // Same context shape as upstream, so its start/authenticate/refresh/
    // logout (spread above) work unchanged.
    return { initializedPrompt, promise, searchParams: startUrlSearchParams };
  },
  // Upstream's `start`, re-stated only to keep the nonce/prompt behaviour
  // visible next to the initialize it depends on.
  async start(input, ctx) {
    const { helper } = await ctx.promise;
    const options: Record<string, string> = {
      ...ctx.searchParams,
      scope: input.scope,
      state: input.state,
      nonce: crypto.randomBytes(16).toString('base64'),
    };
    const prompt = ctx.initializedPrompt || 'none';
    if (prompt !== 'auto') options.prompt = prompt;
    return helper.start(input, options);
  },
});
