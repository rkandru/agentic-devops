/*
 * A no-op signal API. The signals plugin is deliberately not installed
 * (packages/backend/src/index.ts: no notifications/signals), but the
 * user-settings storage API (core.storage, used e.g. by the entity page's
 * star button) depends on plugin.signal.service; without a factory every
 * entity page crashed with "No API factory available for dependency
 * apiRef{plugin.signal.service}". Settings are then synced on reload
 * instead of pushed live.
 */
import {
  ApiBlueprint,
  createApiFactory,
  createFrontendModule,
} from '@backstage/frontend-plugin-api';
import { signalApiRef } from '@backstage/plugin-signals-react';

const noopSignalApi = ApiBlueprint.make({
  name: 'signals-noop',
  params: defineParams =>
    defineParams(
      createApiFactory({
        api: signalApiRef,
        deps: {},
        factory: () => ({
          subscribe: () => ({ unsubscribe: () => {} }),
        }),
      }),
    ),
});

export const signalsModule = createFrontendModule({
  pluginId: 'app',
  extensions: [noopSignalApi],
});
