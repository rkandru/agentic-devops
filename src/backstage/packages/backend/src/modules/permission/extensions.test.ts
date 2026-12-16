/*
 * The agent dispatch rule, evaluated the way the scaffolder evaluates it:
 * the conditional decision from the hook, applied to a rendered action input
 * with Backstage's own scaffolder action rules (HAS_ACTION_ID,
 * HAS_STRING_PROPERTY) through createConditionAuthorizer.
 */
import path from 'node:path';
import { ConfigReader } from '@backstage/config';
import { AuthorizeResult } from '@backstage/plugin-permission-common';
import { createConditionAuthorizer } from '@backstage/plugin-permission-node';
import {
  actionExecutePermission,
  taskCreatePermission,
} from '@backstage/plugin-scaffolder-common/alpha';
import { readAgentPlatformConfig } from '../agentPlatform/config';
import { agentDispatchHook } from './extensions';
import { PlatformPermissionPolicy } from './policy';

// The upstream rule implementations (not exported; same file the scaffolder uses).
// eslint-disable-next-line @typescript-eslint/no-require-imports
const rules = require(path.join(
  path.dirname(
    require.resolve('@backstage/plugin-scaffolder-backend/package.json'),
  ),
  'dist/service/rules.cjs.js',
));
const authorize = createConditionAuthorizer(
  Object.values(rules.scaffolderActionRules) as any[],
);

const config = new ConfigReader({
  agentPlatform: {
    repoUrl: 'https://github.com/rkandru/agentic-devops',
    branch: 'feat/agent-onboarding',
  },
  permission: { platform: { adminGroups: ['group:default/devops'] } },
});
const cfg = readAgentPlatformConfig(config);
const hook = agentDispatchHook(cfg);

const dev = {
  userEntityRef: 'user:default/backstage-dev',
  ownershipEntityRefs: [
    'user:default/backstage-dev',
    'group:default/team-demo',
  ],
};
const outsider = {
  userEntityRef: 'user:default/backstage-outsider',
  ownershipEntityRefs: ['user:default/backstage-outsider'],
};

function dispatch(
  inputs: Record<string, string>,
  overrides: Record<string, unknown> = {},
) {
  return {
    action: 'github:actions:dispatch',
    input: {
      repoUrl: 'github.com?repo=agentic-devops&owner=rkandru',
      workflowId: 'agent-pr.yaml',
      branchOrTagName: 'feat/agent-onboarding',
      returnWorkflowRunDetails: true,
      workflowInputs: {
        base_branch: 'feat/agent-onboarding',
        dry_run: 'false',
        ...inputs,
      },
      ...overrides,
    },
  };
}

async function allowed(
  info: typeof dev,
  resource: { action: string; input: any },
) {
  const decision = await hook(
    { permission: actionExecutePermission },
    {} as any,
    info,
  );
  expect(decision?.result).toBe(AuthorizeResult.CONDITIONAL);
  return authorize(decision as any, resource);
}

describe('agent dispatch rule', () => {
  const me = (u: typeof dev) => ({ requester: u.userEntityRef });

  it('lets anyone signed in create, for any team', async () => {
    expect(
      await allowed(
        outsider,
        dispatch({ op: 'create', team: 'demo', agent: 'x', ...me(outsider) }),
      ),
    ).toBe(true);
    expect(
      await allowed(
        dev,
        dispatch({ op: 'create', team: 'platform', agent: 'x', ...me(dev) }),
      ),
    ).toBe(true);
  });

  it('lets the owning team update and delete', async () => {
    expect(
      await allowed(
        dev,
        dispatch({ op: 'update', team: 'demo', agent: 'hello', ...me(dev) }),
      ),
    ).toBe(true);
    expect(
      await allowed(
        dev,
        dispatch({ op: 'delete', team: 'demo', agent: 'hello', ...me(dev) }),
      ),
    ).toBe(true);
  });

  it('refuses update and delete by another team or nobody', async () => {
    expect(
      await allowed(
        dev,
        dispatch({ op: 'update', team: 'platform', agent: 'a', ...me(dev) }),
      ),
    ).toBe(false);
    expect(
      await allowed(
        dev,
        dispatch({ op: 'delete', team: 'platform', agent: 'a', ...me(dev) }),
      ),
    ).toBe(false);
    expect(
      await allowed(
        outsider,
        dispatch({
          op: 'update',
          team: 'demo',
          agent: 'hello',
          ...me(outsider),
        }),
      ),
    ).toBe(false);
    expect(
      await allowed(
        outsider,
        dispatch({
          op: 'delete',
          team: 'demo',
          agent: 'hello',
          ...me(outsider),
        }),
      ),
    ).toBe(false);
  });

  it('refuses a crafted request: someone else as requester', async () => {
    expect(
      await allowed(
        outsider,
        dispatch({
          op: 'create',
          team: 'demo',
          agent: 'x',
          requester: dev.userEntityRef,
        }),
      ),
    ).toBe(false);
  });

  it('refuses another workflow, ref, base branch or repo', async () => {
    const ok = { op: 'create', team: 'demo', agent: 'x', ...me(dev) };
    expect(
      await allowed(dev, dispatch(ok, { workflowId: 'agents-ci.yaml' })),
    ).toBe(false);
    expect(await allowed(dev, dispatch(ok, { branchOrTagName: 'evil' }))).toBe(
      false,
    );
    expect(await allowed(dev, dispatch({ ...ok, base_branch: 'main' }))).toBe(
      false,
    );
    expect(
      await allowed(
        dev,
        dispatch(ok, { repoUrl: 'github.com?repo=other&owner=rkandru' }),
      ),
    ).toBe(false);
  });

  it('refuses a team name that only looks like one of mine', async () => {
    expect(
      await allowed(
        dev,
        dispatch({ op: 'update', team: 'DEMO', agent: 'hello', ...me(dev) }),
      ),
    ).toBe(false);
  });

  it('allows only the non-executing built-ins besides the dispatch', async () => {
    expect(await allowed(dev, { action: 'debug:log', input: {} })).toBe(true);
    expect(await allowed(dev, { action: 'fetch:plain', input: {} })).toBe(true);
    expect(await allowed(dev, { action: 'publish:github', input: {} })).toBe(
      false,
    );
    expect(await allowed(dev, { action: 'fs:delete', input: {} })).toBe(false);
  });

  it('passes on other permissions', async () => {
    expect(
      await hook({ permission: taskCreatePermission }, {} as any, dev),
    ).toBeUndefined();
  });
});

describe('platform policy with the agent hook', () => {
  const policyFor = (info: typeof dev) =>
    new PlatformPermissionPolicy(['group:default/devops'], [hook], {
      getUserInfo: async () => info,
    } as any);

  it("lets DevOps do anything, including another team's edit", async () => {
    const devops = {
      userEntityRef: 'user:default/ops',
      ownershipEntityRefs: ['user:default/ops', 'group:default/devops'],
    };
    const d = await policyFor(devops).handle(
      { permission: actionExecutePermission },
      { credentials: {} } as any,
    );
    expect(d.result).toBe(AuthorizeResult.ALLOW);
  });

  it("routes a team member's action check through the hook", async () => {
    const d = await policyFor(dev).handle(
      { permission: actionExecutePermission },
      { credentials: {} } as any,
    );
    expect(d.result).toBe(AuthorizeResult.CONDITIONAL);
    expect(
      authorize(
        d as any,
        dispatch({
          op: 'update',
          team: 'platform',
          agent: 'a',
          requester: dev.userEntityRef,
        }),
      ),
    ).toBe(false);
  });
});
