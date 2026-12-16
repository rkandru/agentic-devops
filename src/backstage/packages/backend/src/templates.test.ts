/*
 * The agent templates (backstage/templates/*-agent.yaml) against
 *   - schemas/agent-spec.schema.json: every form field that ends up in the
 *     Agent Spec has the schema's constraints (pattern, lengths, enum, ...),
 *     and every spec field is in the form;
 *   - the Agent PR Workflow's input contract (.github/workflows/agent-pr.yaml,
 *     docs/runbooks/agent-pr-workflow.md): one github:actions:dispatch step,
 *     the inputs each op needs, requester = the signed-in user;
 *   - app-config agentPlatform: the repo, workflow and branch the permission
 *     policy allows.
 */
import fs from 'node:fs';
import path from 'node:path';
import { parse } from 'yaml';

const repo = path.resolve(__dirname, '../../../../..');
const load = (p: string) => parse(fs.readFileSync(path.join(repo, p), 'utf8'));
const schema = load('schemas/agent-spec.schema.json');
const workflow = load('.github/workflows/agent-pr.yaml');
const appConfig = load('src/backstage/app-config.yaml');

function resolve(node: any): any {
  if (node?.$ref) {
    const name = node.$ref.replace('#/$defs/', '');
    return { ...schema.$defs[name], ...node, $ref: undefined };
  }
  return node;
}
function schemaAt(p: string): any {
  let node: any = schema;
  for (const key of p.split('.')) node = resolve(node).properties[key];
  return resolve(node);
}

/** form field -> Agent Spec path */
const FIELD_TO_SPEC: Record<string, string> = {
  team: 'metadata.team',
  agent: 'metadata.name',
  description: 'spec.description',
  runtime: 'spec.runtime',
  promptFile: 'spec.prompt',
  tools: 'spec.tools',
  externalServices: 'spec.externalServices',
  modelProvider: 'spec.model.provider',
  modelName: 'spec.model.name',
  modelKeyRef: 'spec.model.keyRef',
  monthlyBudgetUsd: 'spec.limits.monthlyBudgetUsd',
  smokePrompt: 'spec.smoke.prompt',
};
const CONSTRAINTS = [
  'type',
  'pattern',
  'minLength',
  'maxLength',
  'enum',
  'minimum',
  'maxItems',
  'minItems',
  'uniqueItems',
];

function formFields(template: any): Record<string, any> {
  const out: Record<string, any> = {};
  for (const page of template.spec.parameters) {
    Object.assign(out, page.properties ?? {});
    for (const dep of Object.values<any>(page.dependencies ?? {})) {
      for (const alt of dep.oneOf ?? [])
        Object.assign(out, alt.properties ?? {});
    }
  }
  return out;
}

function pick(node: any) {
  return Object.fromEntries(
    CONSTRAINTS.filter(k => node?.[k] !== undefined).map(k => [k, node[k]]),
  );
}

const OP_INPUTS: Record<string, string[]> = {
  create: [
    'op',
    'team',
    'agent',
    'spec_json',
    'prompt',
    'requester',
    'base_branch',
    'dry_run',
  ],
  update: [
    'op',
    'team',
    'agent',
    'base_sha',
    'spec_json',
    'prompt',
    'requester',
    'base_branch',
    'dry_run',
  ],
  delete: [
    'op',
    'team',
    'agent',
    'base_sha',
    'requester',
    'base_branch',
    'dry_run',
  ],
};
const templates: [string, string][] = [
  ['new-agent', 'create'],
  ['edit-agent', 'update'],
  ['decommission-agent', 'delete'],
];

describe.each(templates)('%s', (name, op) => {
  const t = load(`backstage/templates/${name}.yaml`);
  const fields = formFields(t);

  it('has exactly one step, the dispatch of the Agent PR Workflow, and writes no files', () => {
    expect(t.spec.steps).toHaveLength(1);
    const [step] = t.spec.steps;
    expect(step.action).toBe('github:actions:dispatch');
    const ap = appConfig.agentPlatform;
    const [, owner, repoName] = ap.repoUrl.match(
      /github\.com\/([^/]+)\/([^/]+)$/,
    );
    expect(step.input.repoUrl).toBe(
      `github.com?repo=${repoName}&owner=${owner}`,
    );
    expect(step.input.workflowId).toBe(ap.workflowId);
    expect(step.input.branchOrTagName).toBe(ap.branch);
    expect(step.input.workflowInputs.base_branch).toBe(ap.branch);
  });

  it(`sends the ${op} inputs of the contract, requester = the signed-in user`, () => {
    const inputs = t.spec.steps[0].input.workflowInputs;
    expect(Object.keys(inputs).sort()).toEqual([...OP_INPUTS[op]].sort());
    expect(inputs.op).toBe(op);
    expect(inputs.requester).toBe('${{ user.entityRef }}');
    const declared = Object.keys(workflow.on.workflow_dispatch.inputs);
    for (const k of Object.keys(inputs)) expect(declared).toContain(k);
    for (const k of Object.keys(inputs).filter(
      k => !['op', 'requester', 'base_branch', 'dry_run'].includes(k),
    )) {
      expect(inputs[k]).toBe(`\${{ parameters.${k} }}`);
      expect(fields[k]).toBeDefined();
    }
  });

  it('form fields carry the Agent Spec schema constraints', () => {
    for (const [field, specPath] of Object.entries(FIELD_TO_SPEC)) {
      if (!fields[field]) continue;
      const want = pick(schemaAt(specPath));
      const got = pick(fields[field]);
      expect({ field, ...got }).toEqual({
        field,
        ...want,
        ...(want.type ? {} : { type: got.type }),
      });
    }
    if (fields.tools) {
      const items = schemaAt('spec.tools').items;
      expect(pick(fields.tools.items.properties.server)).toEqual(
        pick(resolve(items.properties.server)),
      );
      expect(pick(fields.tools.items.properties.allow)).toEqual(
        pick(items.properties.allow),
      );
      expect(fields.tools.items.required).toEqual(items.required);
    }
    if (fields.externalServices) {
      expect(pick(fields.externalServices.items)).toEqual(
        pick(resolve(schemaAt('spec.externalServices').items)),
      );
    }
    if (fields.skills)
      expect(fields.skills.maxItems).toBe(schemaAt('spec.skills').maxItems);
  });
});

it('the New and Edit forms cover every Agent Spec field', () => {
  for (const name of ['new-agent', 'edit-agent']) {
    const fields = formFields(load(`backstage/templates/${name}.yaml`));
    const covered = new Set(
      Object.values(FIELD_TO_SPEC).filter(
        (_, i) => fields[Object.keys(FIELD_TO_SPEC)[i]],
      ),
    );
    covered.add('spec.prompt'); // the prompt text; the file name defaults to prompt.md
    covered.add('spec.skills');
    for (const key of Object.keys(schema.properties.spec.properties)) {
      expect(
        [...covered].some(
          c => c === `spec.${key}` || c.startsWith(`spec.${key}.`),
        ),
      ).toBe(true);
    }
  }
});
