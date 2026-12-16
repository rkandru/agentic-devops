/*
 * The platform's permission policy. DENY unless a rule below allows it.
 *
 *   DevOps (any group in permission.platform.adminGroups) ... everything
 *   hooks in extensions.ts (ticket 08's agent rules) .......... first decision wins
 *     (they decide actionExecute: which github:actions:dispatch a user may run)
 *   anyone signed in .......................................... read the catalog,
 *                                                                refresh an entity,
 *                                                                run templates,
 *                                                                see and cancel their OWN tasks,
 *                                                                execute only ALLOWED_ACTIONS
 *   everything else (register/delete locations or entities,
 *   template editor and dry-run, other people's tasks,
 *   any permission this file does not know) .................. DENY
 *
 * The catalog is fed only from git (GitHub discovery) and Keycloak, so nobody
 * but DevOps registers or deletes entities by hand.
 */
import { UserInfoService } from '@backstage/backend-plugin-api';
import { Config } from '@backstage/config';
import {
  AuthorizeResult,
  isPermission,
  PolicyDecision,
} from '@backstage/plugin-permission-common';
import {
  PermissionPolicy,
  PolicyQuery,
  PolicyQueryUser,
} from '@backstage/plugin-permission-node';
import {
  catalogEntityReadPermission,
  catalogEntityRefreshPermission,
  catalogEntityValidatePermission,
  catalogLocationReadPermission,
} from '@backstage/plugin-catalog-common/alpha';
import {
  actionExecutePermission,
  taskCancelPermission,
  taskCreatePermission,
  taskReadPermission,
  templateParameterReadPermission,
  templateStepReadPermission,
} from '@backstage/plugin-scaffolder-common/alpha';
import {
  createScaffolderActionConditionalDecision,
  createScaffolderTaskConditionalDecision,
  scaffolderActionConditions,
  scaffolderTaskConditions,
} from '@backstage/plugin-scaffolder-backend/alpha';
import { PolicyHook } from './extensions';

/** Scaffolder actions a template may run. None executes shell or code. */
export const ALLOWED_ACTIONS = [
  'github:actions:dispatch',
  'fetch:plain',
  'fetch:plain:file',
  'fetch:template',
  'fetch:template:file',
  'catalog:fetch',
  'debug:log',
];

const allow: PolicyDecision = { result: AuthorizeResult.ALLOW };
const deny: PolicyDecision = { result: AuthorizeResult.DENY };

export class PlatformPermissionPolicy implements PermissionPolicy {
  constructor(
    private readonly adminGroups: string[],
    private readonly hooks: PolicyHook[],
    private readonly userInfo: UserInfoService,
  ) {}

  static fromConfig(config: Config, hooks: PolicyHook[], userInfo: UserInfoService) {
    return new PlatformPermissionPolicy(
      config.getOptionalStringArray('permission.platform.adminGroups') ?? [],
      hooks,
      userInfo,
    );
  }

  async handle(
    request: PolicyQuery,
    user?: PolicyQueryUser,
  ): Promise<PolicyDecision> {
    if (!user) return deny;
    const info = await this.userInfo.getUserInfo(user.credentials);
    const { userEntityRef, ownershipEntityRefs: owned } = info;
    if (this.adminGroups.some(g => owned.includes(g))) return allow;

    for (const hook of this.hooks) {
      const decision = await hook(request, user, info);
      if (decision) return decision;
    }

    const p = request.permission;
    if (
      isPermission(p, catalogEntityReadPermission) ||
      isPermission(p, catalogLocationReadPermission) ||
      isPermission(p, catalogEntityRefreshPermission) ||
      isPermission(p, catalogEntityValidatePermission) ||
      isPermission(p, templateParameterReadPermission) ||
      isPermission(p, templateStepReadPermission) ||
      isPermission(p, taskCreatePermission)
    ) {
      return allow;
    }
    if (isPermission(p, taskReadPermission) || isPermission(p, taskCancelPermission)) {
      return createScaffolderTaskConditionalDecision(
        p,
        scaffolderTaskConditions.isTaskOwner({
          createdBy: [userEntityRef],
        }),
      );
    }
    if (isPermission(p, actionExecutePermission)) {
      const [first, ...rest] = ALLOWED_ACTIONS.map(actionId =>
        scaffolderActionConditions.hasActionId({ actionId }),
      );
      return createScaffolderActionConditionalDecision(p, {
        anyOf: [first, ...rest],
      });
    }
    return deny;
  }
}
