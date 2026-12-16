/*
 * The platform Catalog (catalog/mcp, catalog/external, catalog/runtimes,
 * catalog/skills.yaml; contracts.md) as Backstage Resource entities, so the
 * scaffolder pickers and the agent page read it through the catalog API
 * (permission-checked, no extra backend route) and agents get dependsOn
 * relations to the MCP servers and external services they use.
 *
 *   McpServer <name>        -> resource:default/<name>          spec.type mcp-server,
 *                                                                spec.tools [{name, access}]
 *   ExternalService <name>  -> resource:default/<name>          spec.type external-service, spec.access
 *   Runtime <name>          -> resource:default/runtime-<name>  spec.type agent-runtime (the Harness name)
 *   SkillIndex skill <name> -> resource:default/skill-<name>    spec.type agent-skill,
 *                                                                spec.versions [{version, oci, commit}]
 *
 * spec.catalogName is always the name an Agent Spec uses. Credentials are
 * never copied (only whether one exists).
 *
 * Only files at those Catalog paths are converted (`isCatalogFile`); a
 * platform.agentic/v1 document anywhere else, or of another kind (Teams,
 * Policy, SkillSources, Agent), yields nothing.
 */
import { Entity } from '@backstage/catalog-model';

export const MCP_SERVER = 'mcp-server';
export const EXTERNAL_SERVICE = 'external-service';
export const AGENT_RUNTIME = 'agent-runtime';
export const AGENT_SKILL = 'agent-skill';

const API_VERSION = 'platform.agentic/v1';
const NAME = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;
const FILE = '[A-Za-z0-9_.-]+\\.ya?ml';
const PATHS: Record<string, RegExp> = {
  McpServer: new RegExp(`/catalog/mcp/${FILE}$`),
  ExternalService: new RegExp(`/catalog/external/${FILE}$`),
  Runtime: new RegExp(`/catalog/runtimes/${FILE}$`),
  SkillIndex: /\/catalog\/skills\.yaml$/,
};

export function isPlatformDocument(doc: unknown): doc is Record<string, any> {
  return (
    typeof doc === 'object' &&
    doc !== null &&
    (doc as Record<string, unknown>).apiVersion === API_VERSION
  );
}

/** Is `target` (a location URL or file path) a Catalog file of this kind? */
export function isCatalogFile(kind: string, target: string): boolean {
  const re = PATHS[kind];
  // URLs may carry a query (?ref=); compare the path only.
  return !!re && re.test(target.split('?')[0].replace(/\\/g, '/'));
}

type Options = { owner: string; sourceUrl?: string };

function str(v: unknown): string | undefined {
  return typeof v === 'string' && v.trim() !== '' ? v : undefined;
}

function name(v: unknown, what: string): string {
  if (typeof v !== 'string' || !NAME.test(v) || v.length > 63) {
    throw new Error(`${what}: invalid name ${JSON.stringify(v)}`);
  }
  return v;
}

function resource(
  entityName: string,
  catalogName: string,
  type: string,
  description: string | undefined,
  o: Options,
  spec: Record<string, unknown>,
): Entity {
  return {
    apiVersion: 'backstage.io/v1alpha1',
    kind: 'Resource',
    metadata: {
      name: entityName,
      title: catalogName,
      ...(description ? { description } : {}),
      annotations: o.sourceUrl
        ? { 'backstage.io/source-location': `url:${o.sourceUrl}` }
        : {},
      tags: [type],
    },
    spec: { type, owner: o.owner, catalogName, ...spec },
  };
}

/** Converts one platform.agentic/v1 document to Resource entities. */
export function toResources(doc: Record<string, any>, o: Options): Entity[] {
  const spec = doc.spec ?? {};
  switch (doc.kind) {
    case 'McpServer': {
      const n = name(doc.metadata?.name, 'McpServer');
      const tools = (Array.isArray(spec.tools) ? spec.tools : []).map(
        (t: any) => {
          if (!str(t?.name) || !['read', 'write'].includes(t?.access)) {
            throw new Error(
              `McpServer ${n}: every tool needs a name and access read|write`,
            );
          }
          return { name: t.name as string, access: t.access as string };
        },
      );
      return [
        resource(n, n, MCP_SERVER, str(spec.description), o, {
          tools,
          ...(str(spec.url) ? { url: spec.url } : {}),
          hasCredential: !!spec.credential,
        }),
      ];
    }
    case 'ExternalService': {
      const n = name(doc.metadata?.name, 'ExternalService');
      if (!['read', 'write'].includes(spec.access)) {
        throw new Error(`ExternalService ${n}: access must be read or write`);
      }
      return [
        resource(n, n, EXTERNAL_SERVICE, str(spec.description), o, {
          access: spec.access,
          ...(str(spec.origin) ? { origin: spec.origin } : {}),
        }),
      ];
    }
    case 'Runtime': {
      const n = name(doc.metadata?.name, 'Runtime');
      return [
        resource(`runtime-${n}`, n, AGENT_RUNTIME, str(spec.description), o, {
          harnessType: str(spec.harnessType) ?? n,
          requiresReview: spec.requiresReview === true,
        }),
      ];
    }
    case 'SkillIndex': {
      const skills = doc.skills ?? {};
      return Object.keys(skills)
        .sort()
        .map(skill => {
          const n = name(skill, 'SkillIndex skill');
          const versions = Object.keys(skills[skill] ?? {})
            .filter(v => /^v[0-9]+\.[0-9]+$/.test(v))
            .sort((a, b) => {
              const [am, an] = a.slice(1).split('.').map(Number);
              const [bm, bn] = b.slice(1).split('.').map(Number);
              return bm - am || bn - an; // newest first
            })
            .map(v => ({
              version: v,
              ...(str(skills[skill][v]?.oci)
                ? { oci: skills[skill][v].oci }
                : {}),
              ...(str(skills[skill][v]?.commit)
                ? { commit: skills[skill][v].commit }
                : {}),
            }));
          return resource(`skill-${n}`, n, AGENT_SKILL, undefined, o, {
            versions,
          });
        });
    }
    default:
      return [];
  }
}

/**
 * An agent's catalog-info.yaml (generated by agentspec, ticket 03) names its
 * owner `group:<team>`. In Backstage the team is the group
 * `group:default/<teamGroupPrefix><team>` (Keycloak / corporate SSO), so the
 * owner is rewritten from the `platform.agentic/team` label. Ownership then
 * matches the permission rule and the owner link resolves.
 */
export function normalizeAgentOwner(
  entity: Entity,
  teamGroupPrefix: string,
): Entity {
  const team = entity.metadata.labels?.['platform.agentic/team'];
  if (
    entity.kind !== 'Component' ||
    (entity.spec as any)?.type !== 'ai-agent' ||
    !team ||
    !NAME.test(team)
  ) {
    return entity;
  }
  return {
    ...entity,
    spec: { ...entity.spec, owner: `group:default/${teamGroupPrefix}${team}` },
  };
}
