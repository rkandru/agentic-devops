/*
 * EXTENSION POINT for rules that depend on templates and agents (ticket 08).
 *
 * The platform policy (policy.ts) consults every hook below, in order, after
 * the DevOps check and before its own defaults. The first hook that returns
 * a decision wins; return `undefined` to pass. Ticket 08 adds here:
 *   - Edit agent / Decommission agent: only members of the agent's owning
 *     team (e.g. by template tag with scaffolderTemplateConditions.hasTag,
 *     plus a check of the `requester` against the agent's owner in the
 *     Agent PR Workflow, which enforces the same rule again).
 *   - anything else about templates (who may see which template).
 * DevOps (permission.platform.adminGroups) are allowed everything before
 * these hooks run.
 */
import { PolicyDecision } from '@backstage/plugin-permission-common';
import {
  PolicyQuery,
  PolicyQueryUser,
} from '@backstage/plugin-permission-node';

export type PolicyHook = (
  request: PolicyQuery,
  user: PolicyQueryUser,
) => Promise<PolicyDecision | undefined>;

export const policyHooks: PolicyHook[] = [
  // ticket 08: agent template rules go here.
];
