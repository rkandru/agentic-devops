/*
 * The platform Catalog, read from the Backstage catalog: the backend's
 * agent-platform-catalog module ingests catalog/mcp, catalog/external,
 * catalog/runtimes and catalog/skills.yaml as Resource entities
 * (packages/backend/src/modules/catalog/agentCatalogEntities.ts).
 */
import { Entity } from '@backstage/catalog-model';
import { useApi } from '@backstage/frontend-plugin-api';
import { catalogApiRef } from '@backstage/plugin-catalog-react';
import { useEffect, useState } from 'react';

export type Access = 'read' | 'write';
export type McpServer = {
  name: string;
  description?: string;
  tools: { name: string; access: Access }[];
};
export type ExternalService = {
  name: string;
  description?: string;
  access: Access;
};
export type Runtime = {
  name: string;
  description?: string;
  requiresReview: boolean;
};
export type Skill = {
  name: string;
  description?: string;
  versions: { version: string; oci?: string; commit?: string }[];
};
export type AgentCatalog = {
  mcpServers: McpServer[];
  externalServices: ExternalService[];
  runtimes: Runtime[];
  skills: Skill[];
};

const byName = <T extends { name: string }>(a: T, b: T) =>
  a.name.localeCompare(b.name);

export function toAgentCatalog(entities: Entity[]): AgentCatalog {
  const c: AgentCatalog = {
    mcpServers: [],
    externalServices: [],
    runtimes: [],
    skills: [],
  };
  for (const e of entities) {
    const s = (e.spec ?? {}) as Record<string, any>;
    const name = String(s.catalogName ?? e.metadata.name);
    const description = e.metadata.description;
    switch (s.type) {
      case 'mcp-server':
        c.mcpServers.push({ name, description, tools: s.tools ?? [] });
        break;
      case 'external-service':
        c.externalServices.push({ name, description, access: s.access });
        break;
      case 'agent-runtime':
        c.runtimes.push({
          name,
          description,
          requiresReview: !!s.requiresReview,
        });
        break;
      case 'agent-skill':
        c.skills.push({ name, description, versions: s.versions ?? [] });
        break;
      default:
    }
  }
  c.mcpServers.sort(byName);
  c.externalServices.sort(byName);
  c.runtimes.sort(byName);
  c.skills.sort(byName);
  return c;
}

export function useAgentCatalog(): {
  catalog?: AgentCatalog;
  error?: Error;
} {
  const catalogApi = useApi(catalogApiRef);
  const [state, setState] = useState<{ catalog?: AgentCatalog; error?: Error }>(
    {},
  );
  useEffect(() => {
    let live = true;
    catalogApi
      .getEntities({
        filter: {
          kind: 'Resource',
          'spec.type': [
            'mcp-server',
            'external-service',
            'agent-runtime',
            'agent-skill',
          ],
        },
      })
      .then(r => live && setState({ catalog: toAgentCatalog(r.items) }))
      .catch(error => live && setState({ error }));
    return () => {
      live = false;
    };
  }, [catalogApi]);
  return state;
}

/** Team groups (group:default/<prefix><team>) from the catalog. */
export function useTeams(prefix: string): { teams?: string[]; error?: Error } {
  const catalogApi = useApi(catalogApiRef);
  const [state, setState] = useState<{ teams?: string[]; error?: Error }>({});
  useEffect(() => {
    let live = true;
    catalogApi
      .getEntities({
        filter: { kind: 'Group' },
        fields: ['metadata.name', 'metadata.namespace'],
      })
      .then(
        r =>
          live &&
          setState({
            teams: r.items
              .filter(
                g =>
                  (g.metadata.namespace ?? 'default') === 'default' &&
                  g.metadata.name.startsWith(prefix),
              )
              .map(g => g.metadata.name.slice(prefix.length))
              .filter(t => /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/.test(t))
              .sort(),
          }),
      )
      .catch(error => live && setState({ error }));
    return () => {
      live = false;
    };
  }, [catalogApi, prefix]);
  return state;
}
