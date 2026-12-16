/*
 * Agent Onboarding (ticket 08): the facts the permission hook, the catalog
 * module and the agent-onboarding route share. One place, so the rule
 * "Edit and Decommission only for the owning team and DevOps" is computed
 * the same way for the entity page's buttons and for the scaffolder action.
 *
 *   agentPlatform:
 *     repoUrl: https://github.com/<org>/agentic-devops   # the repo with agents/** and the workflow
 *     branch: feat/agent-onboarding     # dispatch ref AND the PRs' base branch (main after the merge)
 *     workflowId: agent-pr.yaml         # the Agent PR Workflow
 *     teamGroupPrefix: team-            # team <t> is owned by group:default/<prefix><t>
 *     catalogOwner: group:default/devops  # owner of the Catalog Resources
 */
import { Config } from '@backstage/config';

/** A team or agent name, as the Agent PR Workflow accepts it. */
export const NAME_PATTERN = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;

export type AgentPlatformConfig = {
  owner: string;
  repo: string;
  repoUrl: string;
  /** `repoUrl` as the scaffolder's github actions write it. */
  scaffolderRepoUrl: string;
  branch: string;
  workflowId: string;
  teamGroupPrefix: string;
  catalogOwner: string;
  adminGroups: string[];
};

export function readAgentPlatformConfig(config: Config): AgentPlatformConfig {
  const c = config.getOptionalConfig('agentPlatform');
  const repoUrl = (
    c?.getOptionalString('repoUrl') ??
    'https://github.com/rkandru/agentic-devops'
  ).replace(/\/+$/, '');
  const m = repoUrl.match(/^https:\/\/github\.com\/([^/]+)\/([^/]+)$/);
  if (!m) {
    throw new Error(
      `agentPlatform.repoUrl must be https://github.com/<owner>/<repo>, got ${repoUrl}`,
    );
  }
  const [, owner, repo] = m;
  return {
    owner,
    repo,
    repoUrl,
    scaffolderRepoUrl: `github.com?repo=${repo}&owner=${owner}`,
    branch: c?.getOptionalString('branch') ?? 'main',
    workflowId: c?.getOptionalString('workflowId') ?? 'agent-pr.yaml',
    teamGroupPrefix: c?.getOptionalString('teamGroupPrefix') ?? 'team-',
    catalogOwner:
      c?.getOptionalString('catalogOwner') ?? 'group:default/devops',
    adminGroups:
      config.getOptionalStringArray('permission.platform.adminGroups') ?? [],
  };
}

/** The group entity ref that owns a team's agents. */
export function teamGroupRef(cfg: AgentPlatformConfig, team: string): string {
  return `group:default/${cfg.teamGroupPrefix}${team}`;
}

/** The teams a user belongs to, from their ownership refs. */
export function teamsOf(
  cfg: AgentPlatformConfig,
  ownershipEntityRefs: string[],
): string[] {
  const prefix = `group:default/${cfg.teamGroupPrefix}`;
  return ownershipEntityRefs
    .filter(r => r.startsWith(prefix))
    .map(r => r.slice(prefix.length))
    .filter(t => NAME_PATTERN.test(t));
}

export function isAdmin(
  cfg: AgentPlatformConfig,
  ownershipEntityRefs: string[],
): boolean {
  return cfg.adminGroups.some(g => ownershipEntityRefs.includes(g));
}

/** May this user edit or decommission the team's agents? */
export function canManageAgent(
  cfg: AgentPlatformConfig,
  ownershipEntityRefs: string[],
  team: string,
): boolean {
  return (
    isAdmin(cfg, ownershipEntityRefs) ||
    ownershipEntityRefs.includes(teamGroupRef(cfg, team))
  );
}
