/*
 * Argo CD backend for the Argo CD entity tab (@roadiehq/backstage-plugin-argo-cd).
 *
 * Read-only twice over:
 *   1. This wrapper serves only GET; the upstream router's create/update/
 *      sync/delete routes answer 405 here and never reach Argo CD.
 *   2. The Argo CD token belongs to account `backstage`, whose Argo RBAC is
 *      `get` on applications in project `agents` only (talos-homelab
 *      argocd/values.yaml), so even a bug here cannot change anything.
 *
 * Config: argocd.appLocatorMethods (app-config.production.yaml); the token
 * comes from OpenBao platform/backstage/argocd through env ARGOCD_TOKEN.
 */
import {
  coreServices,
  createBackendPlugin,
} from '@backstage/backend-plugin-api';
import { ArgoService, createRouter } from '@roadiehq/backstage-plugin-argo-cd-backend';
import Router from 'express-promise-router';

export default createBackendPlugin({
  pluginId: 'argocd',
  register(env) {
    env.registerInit({
      deps: {
        http: coreServices.httpRouter,
        logger: coreServices.logger,
        config: coreServices.rootConfig,
      },
      async init({ http, logger, config }) {
        const argocdService = ArgoService.fromConfig({ config, logger });
        const router = Router();
        router.use((req, res, next) => {
          if (req.method !== 'GET' && req.method !== 'HEAD') {
            res.status(405).json({ error: 'The Argo CD plugin is read-only' });
            return;
          }
          next();
        });
        router.use(await createRouter({ logger, argocdService } as any));
        http.use(router);
      },
    });
  },
});
