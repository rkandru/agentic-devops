/*
 * Agent Onboarding front door (ticket 08): the scaffolder field extensions
 * used by backstage/templates/*-agent.yaml, and the agent card on ai-agent
 * entity pages.
 */
import { createFrontendModule } from '@backstage/frontend-plugin-api';
import { EntityCardBlueprint } from '@backstage/plugin-catalog-react/alpha';
import {
  createFormField,
  FormFieldBlueprint,
} from '@backstage/plugin-scaffolder-react/alpha';

const field = (name: string, load: () => Promise<any>) =>
  FormFieldBlueprint.make({
    name,
    params: {
      field: async () => createFormField({ name, component: await load() }),
    },
  });

export const agentFieldsModule = createFrontendModule({
  pluginId: 'scaffolder',
  extensions: [
    field('AgentTeamPicker', () =>
      import('./fields').then(m => m.AgentTeamPicker),
    ),
    field('AgentRuntimePicker', () =>
      import('./fields').then(m => m.AgentRuntimePicker),
    ),
    field('AgentToolsPicker', () =>
      import('./fields').then(m => m.AgentToolsPicker),
    ),
    field('AgentExternalServicePicker', () =>
      import('./fields').then(m => m.AgentExternalServicePicker),
    ),
    field('AgentSkillPicker', () =>
      import('./fields').then(m => m.AgentSkillPicker),
    ),
    field('AgentSpecReview', () =>
      import('./fields').then(m => m.AgentSpecReview),
    ),
  ],
});

export const agentCardModule = createFrontendModule({
  pluginId: 'catalog',
  extensions: [
    EntityCardBlueprint.make({
      name: 'agent',
      params: {
        filter: entity =>
          entity.kind === 'Component' &&
          (entity.spec as any)?.type === 'ai-agent',
        loader: () => import('./AgentCard').then(m => <m.AgentCard />),
      },
    }),
  ],
});
