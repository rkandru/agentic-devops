import { createApp } from '@backstage/frontend-defaults';
import catalogPlugin from '@backstage/plugin-catalog/alpha';
import { navModule } from './modules/nav';
import { homeModule } from './modules/home';
import { authModule } from './modules/auth';

// Plugins in package.json are discovered (app.packages: all). Ticket 08 adds
// its scaffolder field extensions as another module here.
export default createApp({
  features: [catalogPlugin, navModule, homeModule, authModule],
});
