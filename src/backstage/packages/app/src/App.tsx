import { createApp } from '@backstage/frontend-defaults';
import catalogPlugin from '@backstage/plugin-catalog/alpha';
import { navModule } from './modules/nav';
import { homeModule } from './modules/home';
import { authModule } from './modules/auth';
import { agentCardModule, agentFieldsModule } from './modules/agentOnboarding';
import { signalsModule } from './modules/signals';

// Plugins in package.json are discovered (app.packages: all). Agent
// Onboarding (ticket 08) adds its scaffolder fields and the agent card.
export default createApp({
  features: [
    catalogPlugin,
    navModule,
    homeModule,
    authModule,
    agentFieldsModule,
    agentCardModule,
    signalsModule,
  ],
});
