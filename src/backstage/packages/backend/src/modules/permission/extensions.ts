/*
 * Agent rules (ticket 08), consulted by the platform policy (policy.ts) after
 * the DevOps check and before its own defaults. The first hook that returns
 * a decision wins; `undefined` passes. DevOps
 * (permission.platform.adminGroups) are allowed everything before these run.
 *
 * Who may run which agent template is decided where it cannot be bypassed:
 * on the scaffolder ACTION, with the template's rendered input. A template,
 * its parameters and the form are all client-controlled; the action input is
 * what would be sent to GitHub. For anyone signed in, the only allowed
 * `github:actions:dispatch` is:
 *
 *   repoUrl          = agentPlatform.repoUrl (github.com?repo=..&owner=..)
 *   workflowId       = agentPlatform.workflowId (agent-pr.yaml)
 *   branchOrTagName  = agentPlatform.branch     (no workflow from another ref)
 *   workflowInputs.base_branch = agentPlatform.branch
 *   workflowInputs.requester   = the signed-in user's entity ref
 *   and either workflowInputs.op = create        (anyone signed in creates)
 *   or workflowInputs.team = one of the user's teams (group:default/team-<team>)
 *
 * So a member of another team who crafts an Edit or Decommission request is
 * refused here, then again by the Agent PR Workflow (dispatcher allowlist,
 * base_sha) and CODEOWNERS. The entity page hides the buttons using the same
 * function (agentPlatform/config.ts canManageAgent).
 */
import { BackstageUserInfo } from '@backstage/backend-plugin-api';
import { Config } from '@backstage/config';
import {
  isPermission,
  PolicyDecision,
} from '@backstage/plugin-permission-common';
import {
  PolicyQuery,
  PolicyQueryUser,
} from '@backstage/plugin-permission-node';
import { actionExecutePermission } from '@backstage/plugin-scaffolder-common/alpha';
import {
  createScaffolderActionConditionalDecision,
  scaffolderActionConditions as cond,
} from '@backstage/plugin-scaffolder-backend/alpha';
import {
  AgentPlatformConfig,
  readAgentPlatformConfig,
  teamsOf,
} from '../agentPlatform/config';

export type PolicyHook = (
  request: PolicyQuery,
  user: PolicyQueryUser,
  info: BackstageUserInfo,
) => Promise<PolicyDecision | undefined>;

/** Scaffolder actions other than the dispatch that templates may run (none executes code). */
export const NON_DISPATCH_ACTIONS = [
  'fetch:plain',
  'fetch:plain:file',
  'fetch:template',
  'fetch:template:file',
  'catalog:fetch',
  'debug:log',
];

export function agentDispatchHook(cfg: AgentPlatformConfig): PolicyHook {
  return async (request, _user, info) => {
    const p = request.permission;
    if (!isPermission(p, actionExecutePermission)) return undefined;
    const input = (key: string, value: string) =>
      cond.hasStringProperty({ key, value });
    const teams = teamsOf(cfg, info.ownershipEntityRefs);
    return createScaffolderActionConditionalDecision(p, {
      anyOf: [
        cond.hasActionId({ actionId: NON_DISPATCH_ACTIONS[0] }),
        ...NON_DISPATCH_ACTIONS.slice(1).map(actionId =>
          cond.hasActionId({ actionId }),
        ),
        {
          allOf: [
            cond.hasActionId({ actionId: 'github:actions:dispatch' }),
            input('repoUrl', cfg.scaffolderRepoUrl),
            input('workflowId', cfg.workflowId),
            input('branchOrTagName', cfg.branch),
            input('workflowInputs.base_branch', cfg.branch),
            input('workflowInputs.requester', info.userEntityRef),
            {
              anyOf: [
                input('workflowInputs.op', 'create') as ReturnType<
                  typeof input
                >,
                ...teams.map(team => input('workflowInputs.team', team)),
              ],
            },
          ],
        },
      ],
    });
  };
}

export function createPolicyHooks(config: Config): PolicyHook[] {
  return [agentDispatchHook(readAgentPlatformConfig(config))];
}
