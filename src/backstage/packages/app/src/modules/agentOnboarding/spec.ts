/*
 * The agent templates' form data <-> the Agent Spec
 * (schemas/agent-spec.schema.json). Pure functions, unit-tested.
 *
 * The form is flat (one page per topic); `buildAgentSpec` turns it into the
 * `spec_json` input of the Agent PR Workflow: `{"spec": {...}}` with empty
 * optional fields left out, so an Edit that changes one field produces a PR
 * that changes only that field (the workflow keeps every unchanged key's
 * place, comments and style). The workflow fills apiVersion, kind,
 * metadata.name/team and, on create, spec.prompt.
 *
 * `formDataFromAgent` is the reverse, for the Edit button.
 */

export type SkillItem =
  | { central: { name: string; version: string } }
  | { git: { url: string; commit: string; path?: string } };

export type ToolItem = { server?: string; allow?: string[] };

export type AgentFormData = {
  team?: string;
  agent?: string;
  base_sha?: string;
  /** The existing spec.prompt file name (Edit only). */
  promptFile?: string;
  description?: string;
  runtime?: string;
  prompt?: string;
  tools?: ToolItem[];
  externalServices?: string[];
  skills?: SkillItem[];
  useTeamKey?: boolean;
  modelProvider?: string;
  modelName?: string;
  modelKeyRef?: string;
  monthlyBudgetUsd?: number;
  smokePrompt?: string;
  spec_json?: string;
};

const nonEmpty = (s: unknown): s is string =>
  typeof s === 'string' && s.trim() !== '';

export function buildAgentSpec(fd: AgentFormData): {
  spec: Record<string, unknown>;
} {
  const spec: Record<string, unknown> = {};
  if (nonEmpty(fd.description)) spec.description = fd.description.trim();
  if (nonEmpty(fd.runtime)) spec.runtime = fd.runtime;
  if (fd.useTeamKey) {
    spec.model = {
      provider: fd.modelProvider,
      name: fd.modelName,
      keyRef: fd.modelKeyRef,
    };
  }
  if (nonEmpty(fd.promptFile)) spec.prompt = fd.promptFile;
  const skills = (fd.skills ?? []).filter(
    s =>
      ('central' in s &&
        nonEmpty(s.central?.name) &&
        nonEmpty(s.central?.version)) ||
      ('git' in s && nonEmpty(s.git?.url)),
  );
  if (skills.length) spec.skills = skills;
  const tools = (fd.tools ?? [])
    .filter(t => nonEmpty(t.server) && (t.allow ?? []).length > 0)
    .map(t => ({ server: t.server, allow: t.allow }));
  if (tools.length) spec.tools = tools;
  const ext = (fd.externalServices ?? []).filter(nonEmpty);
  if (ext.length) spec.externalServices = ext;
  if (typeof fd.monthlyBudgetUsd === 'number') {
    spec.limits = { monthlyBudgetUsd: fd.monthlyBudgetUsd };
  }
  if (nonEmpty(fd.smokePrompt)) spec.smoke = { prompt: fd.smokePrompt };
  return { spec };
}

/** What GET /api/agent-onboarding/agents/:team/:agent returns. */
export type AgentDocument = {
  team: string;
  agent: string;
  branch: string;
  path: string;
  baseSha: string;
  spec: { spec?: Record<string, any> } & Record<string, any>;
  promptFile: string;
  prompt: string;
  canManage: boolean;
  specUrl: string;
};

export function formDataFromAgent(doc: AgentDocument): AgentFormData {
  const s = doc.spec?.spec ?? {};
  const fd: AgentFormData = {
    team: doc.team,
    agent: doc.agent,
    base_sha: doc.baseSha,
    promptFile: s.prompt ?? doc.promptFile,
    description: s.description,
    runtime: s.runtime,
    prompt: doc.prompt,
    tools: s.tools ?? [],
    externalServices: s.externalServices ?? [],
    skills: s.skills ?? [],
    useTeamKey: !!s.model,
  };
  if (s.model) {
    fd.modelProvider = s.model.provider;
    fd.modelName = s.model.name;
    fd.modelKeyRef = s.model.keyRef;
  }
  if (typeof s.limits?.monthlyBudgetUsd === 'number') {
    fd.monthlyBudgetUsd = s.limits.monthlyBudgetUsd;
  }
  if (nonEmpty(s.smoke?.prompt)) fd.smokePrompt = s.smoke.prompt;
  return fd;
}

/** The scaffolder URL that opens a template with the form pre-filled. */
export function templateUrl(
  template: string,
  formData: Record<string, unknown>,
): string {
  return `/create/templates/default/${template}?formData=${encodeURIComponent(
    JSON.stringify(formData),
  )}`;
}
