/*
 * The platform Catalog files in this repo, read as Backstage entities by the
 * parser the catalog uses, and the agent owner rewrite.
 */
import fs from 'node:fs';
import path from 'node:path';
import { Entity } from '@backstage/catalog-model';
import { CatalogProcessorResult } from '@backstage/plugin-catalog-node';
import { createAgentCatalogParser } from './agentCatalog';
import { normalizeAgentOwner } from './agentCatalogEntities';

const repo = path.resolve(__dirname, '../../../../../../..');
const blob =
  'https://github.com/rkandru/agentic-devops/blob/feat/agent-onboarding';
const parser = createAgentCatalogParser('group:default/devops');

async function parse(target: string, data: Buffer | string) {
  const out: CatalogProcessorResult[] = [];
  for await (const r of parser({
    data: Buffer.from(data),
    location: { type: 'url', target },
  })) {
    out.push(r);
  }
  return out;
}
const entities = (rs: CatalogProcessorResult[]) =>
  rs.filter(r => r.type === 'entity').map(r => (r as any).entity as Entity);
const file = (p: string) => fs.readFileSync(path.join(repo, p));

describe('agent catalog parser', () => {
  it('reads an MCP server with its tools and access, without the credential', async () => {
    const [e] = entities(
      await parse(
        `${blob}/catalog/mcp/grafana-mcp.yaml`,
        file('catalog/mcp/grafana-mcp.yaml'),
      ),
    );
    expect(e.kind).toBe('Resource');
    expect(e.metadata.name).toBe('grafana-mcp');
    expect(e.spec).toMatchObject({
      type: 'mcp-server',
      owner: 'group:default/devops',
      catalogName: 'grafana-mcp',
      hasCredential: true,
    });
    const tools = (e.spec as any).tools;
    expect(tools).toContainEqual({ name: 'query_prometheus', access: 'read' });
    expect(JSON.stringify(e)).not.toContain('secretPath');
  });

  it('reads external services, runtimes and skills', async () => {
    const [ext] = entities(
      await parse(
        `${blob}/catalog/external/github-api-read.yaml`,
        file('catalog/external/github-api-read.yaml'),
      ),
    );
    expect(ext.spec).toMatchObject({
      type: 'external-service',
      access: 'read',
      catalogName: 'github-api-read',
    });
    const [rt] = entities(
      await parse(
        `${blob}/catalog/runtimes/kagent.yaml`,
        file('catalog/runtimes/kagent.yaml'),
      ),
    );
    expect(rt.metadata.name).toBe('runtime-kagent');
    expect(rt.spec).toMatchObject({
      type: 'agent-runtime',
      catalogName: 'kagent',
      requiresReview: false,
    });
    const skills = entities(
      await parse(`${blob}/catalog/skills.yaml`, file('catalog/skills.yaml')),
    );
    expect(skills.map(s => s.metadata.name)).toContain('skill-diagnosing-bugs');
    const v = (skills[0].spec as any).versions[0];
    expect(v.version).toMatch(/^v\d+\.\d+$/);
    expect(v.oci).toMatch(/@sha256:[0-9a-f]{64}$/);
  });

  it('converts nothing outside the Catalog paths', async () => {
    const mcp = file('catalog/mcp/grafana-mcp.yaml');
    expect(
      await parse(`${blob}/agents/demo/hello/catalog-info.yaml`, mcp),
    ).toEqual([]);
    expect(
      await parse(`${blob}/catalog/external/grafana-mcp.yaml`, mcp),
    ).toEqual([]);
    expect(
      await parse(`${blob}/catalog/teams.yaml`, file('catalog/teams.yaml')),
    ).toEqual([]);
  });

  it('refuses a bad tool access and a mixed file', async () => {
    const bad =
      'apiVersion: platform.agentic/v1\nkind: McpServer\nmetadata: {name: x}\nspec:\n  tools: [{name: t, access: admin}]\n';
    const [r] = await parse(`${blob}/catalog/mcp/x.yaml`, bad);
    expect(r.type).toBe('error');
    const mixed = `${bad.replace(
      'admin',
      'read',
    )}---\napiVersion: backstage.io/v1alpha1\nkind: User\nmetadata: {name: u}\nspec: {}\n`;
    const rs = await parse(`${blob}/catalog/mcp/x.yaml`, mixed);
    expect(rs.map(x => x.type)).toEqual(['entity', 'error']);
  });

  it('passes ordinary catalog files to the default parser', async () => {
    const [e] = entities(
      await parse(
        `${blob}/agents/demo/hello/catalog-info.yaml`,
        file('agents/demo/hello/catalog-info.yaml'),
      ),
    );
    expect(e.kind).toBe('Component');
    expect((e.spec as any).dependsOn ?? []).toEqual([]);
  });

  it('sets an agent owner to its team group', async () => {
    const [e] = entities(
      await parse(
        `${blob}/agents/demo/hello/catalog-info.yaml`,
        file('agents/demo/hello/catalog-info.yaml'),
      ),
    );
    expect((normalizeAgentOwner(e, 'team-').spec as any).owner).toBe(
      'group:default/team-demo',
    );
    const other = { ...e, spec: { ...e.spec, type: 'service' } };
    expect(normalizeAgentOwner(other, 'team-')).toBe(other);
  });
});
