/*
 * Catalog module for Agent Onboarding (ticket 08):
 *   - an entity data parser that reads the platform Catalog files
 *     (platform.agentic/v1) as Resource entities (agentCatalogEntities.ts)
 *     and hands every other file to Backstage's default YAML parser;
 *   - a processor that sets an ai-agent Component's owner to its team's
 *     group (group:default/team-<team>).
 *
 * The Catalog files are read from the locations in app-config
 * (catalog.locations, `rules: [{allow: [Resource]}]`): the same repo and
 * branch as the agents, through the GitHub integration. Nobody can register
 * another location (permission policy).
 */
import {
  coreServices,
  createBackendModule,
} from '@backstage/backend-plugin-api';
import { Entity } from '@backstage/catalog-model';
import {
  CatalogProcessor,
  CatalogProcessorParser,
  catalogProcessingExtensionPoint,
  parseEntityYaml,
  processingResult,
} from '@backstage/plugin-catalog-node';
import { catalogModelExtensionPoint } from '@backstage/plugin-catalog-node/alpha';
import { parseAllDocuments } from 'yaml';
import { readAgentPlatformConfig } from '../agentPlatform/config';
import {
  isCatalogFile,
  isPlatformDocument,
  normalizeAgentOwner,
  toResources,
} from './agentCatalogEntities';

export function createAgentCatalogParser(
  owner: string,
): CatalogProcessorParser {
  return async function* agentCatalogParser({ data, location }) {
    let docs: unknown[];
    try {
      docs = parseAllDocuments(data.toString('utf8')).map(d => d.toJSON());
    } catch {
      // Let the default parser report the YAML error the usual way.
      yield* parseEntityYaml(data, location);
      return;
    }
    if (!docs.some(isPlatformDocument)) {
      yield* parseEntityYaml(data, location);
      return;
    }
    for (const doc of docs) {
      if (!isPlatformDocument(doc)) {
        yield processingResult.generalError(
          location,
          'a platform.agentic/v1 Catalog file must contain only Catalog documents',
        );
        continue;
      }
      if (!isCatalogFile(String(doc.kind), location.target)) continue;
      try {
        const sourceUrl = location.type === 'url' ? location.target : undefined;
        for (const entity of toResources(doc, { owner, sourceUrl })) {
          yield processingResult.entity(location, entity);
        }
      } catch (e) {
        yield processingResult.generalError(
          location,
          String((e as Error).message),
        );
      }
    }
  };
}

export class AgentOwnerProcessor implements CatalogProcessor {
  constructor(private readonly teamGroupPrefix: string) {}
  getProcessorName() {
    return 'AgentOwnerProcessor';
  }
  async preProcessEntity(entity: Entity): Promise<Entity> {
    return normalizeAgentOwner(entity, this.teamGroupPrefix);
  }
}

export default createBackendModule({
  pluginId: 'catalog',
  moduleId: 'agent-platform-catalog',
  register(reg) {
    reg.registerInit({
      deps: {
        model: catalogModelExtensionPoint,
        processing: catalogProcessingExtensionPoint,
        config: coreServices.rootConfig,
      },
      async init({ model, processing, config }) {
        const cfg = readAgentPlatformConfig(config);
        model.setEntityDataParser(createAgentCatalogParser(cfg.catalogOwner));
        processing.addProcessor(new AgentOwnerProcessor(cfg.teamGroupPrefix));
      },
    });
  },
});
