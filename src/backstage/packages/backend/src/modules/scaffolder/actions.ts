/*
 * Scaffolder actions beyond the built-ins. Only `github:actions:dispatch`:
 * templates (ticket 08) dispatch the Agent PR Workflow, which is the only
 * thing that writes agents/** and opens pull requests. The GitHub module's
 * other actions (publish:github, github:repo:push, PR creation, ...) are
 * deliberately NOT registered, so a template cannot write to GitHub even if
 * someone adds one; the GitHub App also has no contents:write.
 *
 * The scaffolder's built-in actions (fetch:*, debug:*, catalog:*, fs:*) run
 * no shell and no code; the permission policy additionally allows only the
 * action ids in permission/policy.ts ALLOWED_ACTIONS.
 */
import {
  coreServices,
  createBackendModule,
} from '@backstage/backend-plugin-api';
import { ScmIntegrations } from '@backstage/integration';
import { scaffolderActionsExtensionPoint } from '@backstage/plugin-scaffolder-node';
import { createGithubActionsDispatchAction } from '@backstage/plugin-scaffolder-backend-module-github';

export default createBackendModule({
  pluginId: 'scaffolder',
  moduleId: 'agent-platform-actions',
  register(reg) {
    reg.registerInit({
      deps: {
        scaffolder: scaffolderActionsExtensionPoint,
        config: coreServices.rootConfig,
      },
      async init({ scaffolder, config }) {
        const integrations = ScmIntegrations.fromConfig(config);
        scaffolder.addActions(createGithubActionsDispatchAction({ integrations }));
      },
    });
  },
});
