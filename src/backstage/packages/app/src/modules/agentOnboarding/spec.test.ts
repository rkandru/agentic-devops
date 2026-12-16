import { toAgentCatalog } from './catalog';
import {
  AgentDocument,
  buildAgentSpec,
  formDataFromAgent,
  templateUrl,
} from './spec';

const full = {
  description: 'Summarises failed builds',
  runtime: 'kagent',
  model: {
    provider: 'anthropic',
    name: 'claude-sonnet-5-5',
    keyRef: 'agents/demo/anthropic',
  },
  prompt: 'system.md',
  skills: [
    { central: { name: 'diagnosing-bugs', version: 'v1.0' } },
    {
      git: {
        url: 'https://github.com/org/skills',
        commit: 'a'.repeat(40),
        path: 'jenkins',
      },
    },
  ],
  tools: [
    { server: 'grafana-mcp', allow: ['query_prometheus', 'list_datasources'] },
  ],
  externalServices: ['github-api-read'],
  limits: { monthlyBudgetUsd: 20 },
  smoke: { prompt: 'List the tools you can use.' },
};

const doc = (spec: Record<string, unknown>): AgentDocument => ({
  team: 'demo',
  agent: 'hello',
  branch: 'feat/agent-onboarding',
  path: 'agents/demo/hello/agent.yaml',
  baseSha: 'b'.repeat(40),
  spec: {
    apiVersion: 'platform.agentic/v1',
    kind: 'Agent',
    metadata: { name: 'hello', team: 'demo' },
    spec,
  },
  promptFile: String(spec.prompt ?? 'prompt.md'),
  prompt: 'You are helpful.\n',
  canManage: true,
  specUrl:
    'https://github.com/rkandru/agentic-devops/blob/feat/agent-onboarding/agents/demo/hello/agent.yaml',
});

describe('Edit pre-fill round trip', () => {
  it('reproduces every field of a full Agent Spec unchanged', () => {
    const fd = formDataFromAgent(doc(full));
    expect(fd.base_sha).toBe('b'.repeat(40));
    expect(fd.prompt).toBe('You are helpful.\n');
    expect(buildAgentSpec(fd)).toEqual({ spec: full });
  });

  it('reproduces the minimal demo/hello spec without adding empty fields', () => {
    const hello = {
      description: 'Fixture agent',
      runtime: 'kagent',
      prompt: 'prompt.md',
      limits: { monthlyBudgetUsd: 5 },
      smoke: { prompt: 'Say hello in one short sentence.' },
    };
    expect(buildAgentSpec(formDataFromAgent(doc(hello)))).toEqual({
      spec: hello,
    });
  });

  it('changing one field changes only that field', () => {
    const fd = formDataFromAgent(doc(full));
    fd.tools = [{ server: 'grafana-mcp', allow: ['query_prometheus'] }];
    const { spec } = buildAgentSpec(fd);
    expect(spec).toEqual({
      ...full,
      tools: [{ server: 'grafana-mcp', allow: ['query_prometheus'] }],
    });
  });
});

describe('New agent', () => {
  it('leaves out empty rows, the model when off, and spec.prompt (the workflow defaults it)', () => {
    expect(
      buildAgentSpec({
        team: 'demo',
        agent: 'x',
        description: ' Reads dashboards ',
        runtime: 'kagent',
        prompt: 'p',
        tools: [{ server: 'grafana-mcp', allow: [] }, { allow: ['x'] }],
        externalServices: [],
        skills: [{ central: { name: '', version: '' } }],
        useTeamKey: false,
        modelProvider: 'openai',
      }),
    ).toEqual({ spec: { description: 'Reads dashboards', runtime: 'kagent' } });
  });
});

it('builds the pre-filled template URL', () => {
  const url = templateUrl('edit-agent', { team: 'demo', agent: 'hello' });
  expect(url.startsWith('/create/templates/default/edit-agent?formData=')).toBe(
    true,
  );
  expect(JSON.parse(decodeURIComponent(url.split('formData=')[1]))).toEqual({
    team: 'demo',
    agent: 'hello',
  });
});

it('reads the Catalog Resources for the pickers', () => {
  const c = toAgentCatalog([
    {
      apiVersion: 'backstage.io/v1alpha1',
      kind: 'Resource',
      metadata: { name: 'grafana-mcp' },
      spec: {
        type: 'mcp-server',
        catalogName: 'grafana-mcp',
        tools: [{ name: 'q', access: 'read' }],
      },
    },
    {
      apiVersion: 'backstage.io/v1alpha1',
      kind: 'Resource',
      metadata: { name: 'runtime-kagent' },
      spec: { type: 'agent-runtime', catalogName: 'kagent' },
    },
    {
      apiVersion: 'backstage.io/v1alpha1',
      kind: 'Resource',
      metadata: { name: 'db' },
      spec: { type: 'database' },
    },
  ]);
  expect(c.mcpServers).toEqual([
    {
      name: 'grafana-mcp',
      description: undefined,
      tools: [{ name: 'q', access: 'read' }],
    },
  ]);
  expect(c.runtimes.map(r => r.name)).toEqual(['kagent']);
  expect(c.externalServices).toEqual([]);
});
