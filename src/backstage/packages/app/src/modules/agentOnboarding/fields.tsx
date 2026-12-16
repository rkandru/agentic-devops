/*
 * Scaffolder field extensions for the agent templates (ticket 08). Every
 * list comes from the platform Catalog through the catalog API, so a form
 * can only ask for what the platform supports. The Agent PR Workflow and CI
 * validate everything again; these fields are convenience, not a gate.
 *
 *   AgentTeamPicker            team name from the team groups (group:default/team-<team>)
 *   AgentRuntimePicker         catalog/runtimes
 *   AgentToolsPicker           an MCP server picker, then a tool multi-picker showing read/write
 *   AgentExternalServicePicker catalog/external, showing read/write
 *   AgentSkillPicker           central skills and their versions (catalog/skills.yaml);
 *                              git skills already in a spec are kept as they are
 *   AgentSpecReview            the Agent Spec the form will submit (spec_json), as YAML
 */
import { useEffect, useMemo } from 'react';
import {
  Box,
  Button,
  Chip,
  FormControl,
  FormHelperText,
  IconButton,
  InputLabel,
  MenuItem,
  Select,
  TextField,
  Typography,
} from '@material-ui/core';
import Autocomplete from '@material-ui/lab/Autocomplete';
import DeleteIcon from '@material-ui/icons/Delete';
import { Progress, WarningPanel } from '@backstage/core-components';
import type { FieldExtensionComponentProps } from '@backstage/plugin-scaffolder-react';
import { stringify } from 'yaml';
import { Access, useAgentCatalog, useTeams } from './catalog';
import { AgentFormData, buildAgentSpec, SkillItem, ToolItem } from './spec';

function AccessChip({ access }: { access?: Access }) {
  return (
    <Chip
      size="small"
      label={access ?? 'unknown'}
      color={access === 'read' ? 'primary' : 'secondary'}
      variant={access === 'read' ? 'outlined' : 'default'}
      style={{ marginLeft: 8 }}
    />
  );
}

function CatalogState({ error }: { error?: Error }) {
  return error ? (
    <WarningPanel
      title="Could not read the platform Catalog"
      message={error.message}
    />
  ) : (
    <Progress />
  );
}

const isLocked = (p: {
  disabled?: boolean;
  readonly?: boolean;
  uiSchema?: any;
}) => !!(p.disabled || p.readonly || p.uiSchema?.['ui:readonly']);

export const AgentTeamPicker = (
  props: FieldExtensionComponentProps<string, { groupPrefix?: string }>,
) => {
  const { formData, onChange, schema, rawErrors, required, uiSchema } = props;
  const prefix = uiSchema?.['ui:options']?.groupPrefix ?? 'team-';
  const { teams, error } = useTeams(prefix);
  if (!teams) return <CatalogState error={error} />;
  const options =
    formData && !teams.includes(formData) ? [formData, ...teams] : teams;
  return (
    <FormControl
      fullWidth
      margin="normal"
      required={required}
      error={!!rawErrors?.length}
    >
      <InputLabel>{schema.title ?? 'Team'}</InputLabel>
      <Select
        value={formData ?? ''}
        disabled={isLocked(props)}
        onChange={e => onChange(e.target.value as string)}
      >
        {options.map(t => (
          <MenuItem key={t} value={t}>
            {t}
          </MenuItem>
        ))}
      </Select>
      <FormHelperText>{schema.description}</FormHelperText>
    </FormControl>
  );
};

export const AgentRuntimePicker = (
  props: FieldExtensionComponentProps<string>,
) => {
  const { formData, onChange, schema, rawErrors, required } = props;
  const { catalog, error } = useAgentCatalog();
  if (!catalog) return <CatalogState error={error} />;
  const selected = catalog.runtimes.find(r => r.name === formData);
  return (
    <FormControl
      fullWidth
      margin="normal"
      required={required}
      error={!!rawErrors?.length}
    >
      <InputLabel>{schema.title ?? 'Runtime'}</InputLabel>
      <Select
        value={formData ?? ''}
        disabled={isLocked(props)}
        onChange={e => onChange(e.target.value as string)}
      >
        {catalog.runtimes.map(r => (
          <MenuItem key={r.name} value={r.name}>
            {r.name}
            {r.requiresReview ? ' (needs platform review)' : ''}
          </MenuItem>
        ))}
      </Select>
      <FormHelperText>
        {selected?.description ?? schema.description}
      </FormHelperText>
    </FormControl>
  );
};

export const AgentToolsPicker = (
  props: FieldExtensionComponentProps<ToolItem[]>,
) => {
  const { formData, onChange, schema } = props;
  const { catalog, error } = useAgentCatalog();
  const rows = formData ?? [];
  if (!catalog) return <CatalogState error={error} />;
  const set = (i: number, row: ToolItem) =>
    onChange(rows.map((r, j) => (j === i ? row : r)));
  const anyWrite = rows.some(r => {
    const server = catalog.mcpServers.find(s => s.name === r.server);
    return (r.allow ?? []).some(
      t => server?.tools.find(x => x.name === t)?.access !== 'read',
    );
  });
  return (
    <Box marginY={2}>
      <Typography variant="h6">{schema.title ?? 'MCP tools'}</Typography>
      <Typography variant="body2" color="textSecondary">
        {schema.description}
      </Typography>
      {rows.map((row, i) => {
        const server = catalog.mcpServers.find(s => s.name === row.server);
        const used = rows.filter((_, j) => j !== i).map(r => r.server);
        return (
          <Box key={i} display="flex" alignItems="flex-start" marginTop={2}>
            <FormControl style={{ minWidth: 220, marginRight: 16 }}>
              <InputLabel>MCP server</InputLabel>
              <Select
                value={row.server ?? ''}
                onChange={e =>
                  set(i, { server: e.target.value as string, allow: [] })
                }
              >
                {catalog.mcpServers
                  .filter(s => s.name === row.server || !used.includes(s.name))
                  .map(s => (
                    <MenuItem key={s.name} value={s.name}>
                      {s.name}
                    </MenuItem>
                  ))}
              </Select>
              <FormHelperText>{server?.description}</FormHelperText>
            </FormControl>
            <Box flexGrow={1}>
              <Autocomplete
                multiple
                disableCloseOnSelect
                disabled={!server}
                options={(server?.tools ?? []).map(t => t.name)}
                value={row.allow ?? []}
                onChange={(_, v) => set(i, { ...row, allow: v as string[] })}
                renderOption={name => (
                  <>
                    {name}
                    <AccessChip
                      access={server?.tools.find(t => t.name === name)?.access}
                    />
                  </>
                )}
                renderTags={(value, getTagProps) =>
                  value.map((name, index) => {
                    const access = server?.tools.find(
                      t => t.name === name,
                    )?.access;
                    return (
                      <Chip
                        {...getTagProps({ index })}
                        key={name}
                        size="small"
                        label={`${name} (${access ?? 'not in Catalog'})`}
                        color={access === 'read' ? 'default' : 'secondary'}
                      />
                    );
                  })
                }
                renderInput={params => (
                  <TextField
                    {...params}
                    label="Tools (explicit; there is no 'all tools')"
                  />
                )}
              />
            </Box>
            <IconButton
              aria-label="Remove"
              onClick={() => onChange(rows.filter((_, j) => j !== i))}
            >
              <DeleteIcon />
            </IconButton>
          </Box>
        );
      })}
      <Box marginTop={2}>
        <Button
          variant="outlined"
          disabled={rows.length >= catalog.mcpServers.length}
          onClick={() => onChange([...rows, { allow: [] }])}
        >
          Add MCP server
        </Button>
      </Box>
      {anyWrite && (
        <FormHelperText>
          A write tool makes the pull request needs-platform-review: DevOps
          approves it.
        </FormHelperText>
      )}
    </Box>
  );
};

export const AgentExternalServicePicker = (
  props: FieldExtensionComponentProps<string[]>,
) => {
  const { formData, onChange, schema } = props;
  const { catalog, error } = useAgentCatalog();
  if (!catalog) return <CatalogState error={error} />;
  const access = (n: string) =>
    catalog.externalServices.find(s => s.name === n)?.access;
  return (
    <Box marginY={2}>
      <Autocomplete
        multiple
        options={catalog.externalServices.map(s => s.name)}
        value={formData ?? []}
        onChange={(_, v) => onChange(v as string[])}
        renderOption={n => (
          <>
            {n}
            <AccessChip access={access(n)} />
          </>
        )}
        renderTags={(value, getTagProps) =>
          value.map((n, index) => (
            <Chip
              {...getTagProps({ index })}
              key={n}
              size="small"
              label={`${n} (${access(n) ?? 'not in Catalog'})`}
              color={access(n) === 'read' ? 'default' : 'secondary'}
            />
          ))
        }
        renderInput={params => (
          <TextField
            {...params}
            label={schema.title ?? 'External services'}
            helperText={schema.description}
          />
        )}
      />
    </Box>
  );
};

export const AgentSkillPicker = (
  props: FieldExtensionComponentProps<SkillItem[]>,
) => {
  const { formData, onChange, schema } = props;
  const { catalog, error } = useAgentCatalog();
  const items = formData ?? [];
  if (!catalog) return <CatalogState error={error} />;
  const central = items.filter(
    (s): s is { central: { name: string; version: string } } => 'central' in s,
  );
  const git = items.filter(s => 'git' in s);
  const setCentral = (next: typeof central) => onChange([...next, ...git]);
  return (
    <Box marginY={2}>
      <Typography variant="h6">{schema.title ?? 'Skills'}</Typography>
      <Typography variant="body2" color="textSecondary">
        {schema.description}
      </Typography>
      {central.map((item, i) => {
        const skill = catalog.skills.find(s => s.name === item.central.name);
        const used = central.filter((_, j) => j !== i).map(c => c.central.name);
        return (
          <Box key={i} display="flex" alignItems="flex-end" marginTop={2}>
            <FormControl style={{ minWidth: 220, marginRight: 16 }}>
              <InputLabel>Skill</InputLabel>
              <Select
                value={item.central.name ?? ''}
                onChange={e => {
                  const s = catalog.skills.find(x => x.name === e.target.value);
                  setCentral(
                    central.map((c, j) =>
                      j === i
                        ? {
                            central: {
                              name: String(e.target.value),
                              version: s?.versions[0]?.version ?? '',
                            },
                          }
                        : c,
                    ),
                  );
                }}
              >
                {catalog.skills
                  .filter(
                    s => s.name === item.central.name || !used.includes(s.name),
                  )
                  .map(s => (
                    <MenuItem key={s.name} value={s.name}>
                      {s.name}
                    </MenuItem>
                  ))}
              </Select>
            </FormControl>
            <FormControl style={{ minWidth: 120, marginRight: 16 }}>
              <InputLabel>Version</InputLabel>
              <Select
                value={item.central.version ?? ''}
                onChange={e =>
                  setCentral(
                    central.map((c, j) =>
                      j === i
                        ? {
                            central: {
                              ...c.central,
                              version: String(e.target.value),
                            },
                          }
                        : c,
                    ),
                  )
                }
              >
                {(skill?.versions ?? []).map(v => (
                  <MenuItem key={v.version} value={v.version}>
                    {v.version}
                  </MenuItem>
                ))}
              </Select>
            </FormControl>
            <IconButton
              aria-label="Remove"
              onClick={() => setCentral(central.filter((_, j) => j !== i))}
            >
              <DeleteIcon />
            </IconButton>
          </Box>
        );
      })}
      <Box marginTop={2}>
        <Button
          variant="outlined"
          disabled={central.length >= catalog.skills.length}
          onClick={() => {
            const next = catalog.skills.find(
              s => !central.some(c => c.central.name === s.name),
            );
            if (next) {
              setCentral([
                ...central,
                {
                  central: {
                    name: next.name,
                    version: next.versions[0]?.version ?? '',
                  },
                },
              ]);
            }
          }}
        >
          Add skill
        </Button>
      </Box>
      {git.length > 0 && (
        <FormHelperText>
          Kept unchanged (external git skills, edit them in agent.yaml):{' '}
          {git
            .map(g =>
              'git' in g ? `${g.git.url}@${g.git.commit.slice(0, 8)}` : '',
            )
            .join(', ')}
        </FormHelperText>
      )}
    </Box>
  );
};

export const AgentSpecReview = (
  props: FieldExtensionComponentProps<string>,
) => {
  const { formData, onChange, formContext, schema } = props;
  const all = (formContext?.formData ?? {}) as AgentFormData;
  const spec = useMemo(() => buildAgentSpec(all), [all]);
  const json = JSON.stringify(spec);
  useEffect(() => {
    if (formData !== json) onChange(json);
  }, [formData, json, onChange]);
  return (
    <Box marginY={2}>
      <Typography variant="h6">{schema.title ?? 'Agent Spec'}</Typography>
      <Typography variant="body2" color="textSecondary">
        agents/{all.team ?? '<team>'}/{all.agent ?? '<agent>'}/agent.yaml will
        contain (the workflow adds apiVersion, kind and metadata):
      </Typography>
      <pre style={{ overflowX: 'auto' }}>{stringify(spec)}</pre>
    </Box>
  );
};
