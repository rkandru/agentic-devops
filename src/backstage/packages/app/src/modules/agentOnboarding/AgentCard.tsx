/*
 * The agent card on an ai-agent Component's overview (ticket 08): owner,
 * runtime, model, tools with read/write (from the Catalog Resources),
 * external services, skills and budget, read from the live Agent Spec, plus
 * the Edit and Decommission buttons for the owning team and DevOps. Argo CD
 * health is the Argo CD plugin's own card next to it.
 */
import { useEffect, useState } from 'react';
import {
  Box,
  Button,
  Chip,
  Table,
  TableBody,
  TableCell,
  TableRow,
  Typography,
} from '@material-ui/core';
import {
  InfoCard,
  Link,
  Progress,
  WarningPanel,
} from '@backstage/core-components';
import {
  discoveryApiRef,
  fetchApiRef,
  useApi,
} from '@backstage/frontend-plugin-api';
import { EntityRefLink, useEntity } from '@backstage/plugin-catalog-react';
import { useAgentCatalog } from './catalog';
import { AgentDocument, formDataFromAgent, templateUrl } from './spec';

function useAgentDocument(team?: string, agent?: string) {
  const discovery = useApi(discoveryApiRef);
  const { fetch } = useApi(fetchApiRef);
  const [state, setState] = useState<{ doc?: AgentDocument; error?: Error }>(
    {},
  );
  useEffect(() => {
    if (!team || !agent) {
      setState({
        error: new Error(
          'the entity has no platform.agentic/team or /agent label',
        ),
      });
      return undefined;
    }
    let live = true;
    (async () => {
      const base = await discovery.getBaseUrl('agent-onboarding');
      const res = await fetch(
        `${base}/agents/${encodeURIComponent(team)}/${encodeURIComponent(
          agent,
        )}`,
      );
      if (!res.ok) throw new Error(`${res.status} ${await res.text()}`);
      return (await res.json()) as AgentDocument;
    })()
      .then(doc => live && setState({ doc }))
      .catch(error => live && setState({ error }));
    return () => {
      live = false;
    };
  }, [discovery, fetch, team, agent]);
  return state;
}

const access = (a?: string) => (
  <Chip
    size="small"
    label={a ?? 'not in Catalog'}
    color={a === 'read' ? 'primary' : 'secondary'}
    variant={a === 'read' ? 'outlined' : 'default'}
  />
);

export function AgentCard() {
  const { entity } = useEntity();
  const labels = entity.metadata.labels ?? {};
  const { doc, error } = useAgentDocument(
    labels['platform.agentic/team'],
    labels['platform.agentic/agent'],
  );
  const { catalog } = useAgentCatalog();
  const owner = (entity.spec as any)?.owner as string | undefined;

  if (error) {
    return (
      <InfoCard title="Agent">
        <WarningPanel
          title="Could not read the Agent Spec"
          message={error.message}
        />
      </InfoCard>
    );
  }
  if (!doc) return <Progress />;
  const s = doc.spec?.spec ?? {};
  const row = (k: string, v: React.ReactNode) => (
    <TableRow key={k}>
      <TableCell style={{ width: 160, verticalAlign: 'top' }}>
        <Typography variant="subtitle2">{k}</Typography>
      </TableCell>
      <TableCell>{v}</TableCell>
    </TableRow>
  );
  const tools = (s.tools ?? []) as { server: string; allow: string[] }[];
  const ext = (s.externalServices ?? []) as string[];
  const skills = (s.skills ?? []) as any[];

  return (
    <InfoCard
      title="Agent"
      subheader={
        <Link to={doc.specUrl}>
          {doc.path} ({doc.branch})
        </Link>
      }
    >
      <Table size="small">
        <TableBody>
          {row(
            'Owner',
            owner ? (
              <EntityRefLink entityRef={owner} defaultKind="group" />
            ) : (
              '-'
            ),
          )}
          {row('Runtime', s.runtime)}
          {row(
            'Model',
            s.model
              ? `${s.model.provider}/${s.model.name} (key ${s.model.keyRef})`
              : 'platform default',
          )}
          {row(
            'Tools',
            tools.length === 0
              ? 'none'
              : tools.map(t => {
                  const server = catalog?.mcpServers.find(
                    m => m.name === t.server,
                  );
                  return (
                    <Box key={t.server} marginBottom={1}>
                      <Typography variant="body2">
                        <EntityRefLink
                          entityRef={`resource:default/${t.server}`}
                          title={t.server}
                        />
                      </Typography>
                      {t.allow.map(name => (
                        <Box
                          key={name}
                          display="flex"
                          alignItems="center"
                          marginLeft={2}
                        >
                          <Typography
                            variant="body2"
                            style={{ marginRight: 8 }}
                          >
                            {name}
                          </Typography>
                          {access(
                            server?.tools.find(x => x.name === name)?.access,
                          )}
                        </Box>
                      ))}
                    </Box>
                  );
                }),
          )}
          {row(
            'External services',
            ext.length === 0
              ? 'none'
              : ext.map(n => (
                  <Box key={n} display="flex" alignItems="center">
                    <Typography variant="body2" style={{ marginRight: 8 }}>
                      {n}
                    </Typography>
                    {access(
                      catalog?.externalServices.find(x => x.name === n)?.access,
                    )}
                  </Box>
                )),
          )}
          {row(
            'Skills',
            skills.length === 0
              ? 'none'
              : skills.map((k, i) => (
                  <Typography key={i} variant="body2">
                    {k.central
                      ? `${k.central.name} ${k.central.version} (central)`
                      : `${k.git?.url}${
                          k.git?.path ? `/${k.git.path}` : ''
                        } @ ${String(k.git?.commit).slice(0, 12)} (git)`}
                  </Typography>
                )),
          )}
          {row(
            'Monthly budget',
            typeof s.limits?.monthlyBudgetUsd === 'number'
              ? `$${s.limits.monthlyBudgetUsd}`
              : 'default cap',
          )}
        </TableBody>
      </Table>
      {doc.canManage && (
        <Box display="flex" marginTop={2} style={{ gap: 8 }}>
          <Button
            variant="contained"
            color="primary"
            href={templateUrl(
              'edit-agent',
              formDataFromAgent(doc) as Record<string, unknown>,
            )}
          >
            Edit agent
          </Button>
          <Button
            variant="outlined"
            color="secondary"
            href={templateUrl('decommission-agent', {
              team: doc.team,
              agent: doc.agent,
              base_sha: doc.baseSha,
            })}
          >
            Decommission agent
          </Button>
        </Box>
      )}
    </InfoCard>
  );
}
