/*
 * Backend plugin `agent-onboarding` (ticket 08): one read-only route for the
 * agent entity page and the Edit button.
 *
 *   GET /api/agent-onboarding/agents/:team/:agent
 *     -> { team, agent, branch, path, baseSha, spec, prompt, promptFile,
 *          canManage, specUrl }
 *
 * It reads agents/<team>/<agent>/agent.yaml and its prompt file from the
 * repo at agentPlatform.branch with the GitHub integration (the
 * `backstage-agents` App: contents read only). `baseSha` is the file's git
 * blob SHA, exactly what the Agent PR Workflow compares `base_sha` with, so
 * a form opened from this data and submitted after someone else's change is
 * refused as stale. `canManage` uses the same rule as the permission policy
 * (agentPlatform/config.ts); it only decides whether the page shows Edit and
 * Decommission, the policy enforces it.
 *
 * Signed-in users only. Names are checked before they reach a URL; the only
 * paths read are agents/<team>/<agent>/agent.yaml and the prompt file it
 * names (a plain *.md file name in the same folder).
 */
import {
  coreServices,
  createBackendPlugin,
} from '@backstage/backend-plugin-api';
import { InputError, NotFoundError } from '@backstage/errors';
import {
  DefaultGithubCredentialsProvider,
  ScmIntegrations,
} from '@backstage/integration';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import express from 'express';
import Router from 'express-promise-router';
import { parse } from 'yaml';
import {
  AgentPlatformConfig,
  canManageAgent,
  NAME_PATTERN,
  readAgentPlatformConfig,
} from '../../modules/agentPlatform/config';

const PROMPT_FILE = /^[A-Za-z0-9_-][A-Za-z0-9_.-]*\.md$/;

export type RepoFile = { sha: string; text: string };
export type ReadRepoFile = (path: string) => Promise<RepoFile | undefined>;

export function githubFileReader(
  cfg: AgentPlatformConfig,
  integrations: ScmIntegrations,
): ReadRepoFile {
  const credentials =
    DefaultGithubCredentialsProvider.fromIntegrations(integrations);
  const apiBaseUrl =
    integrations.github.byHost('github.com')?.config.apiBaseUrl ??
    'https://api.github.com';
  return async path => {
    const { token } = await credentials.getCredentials({ url: cfg.repoUrl });
    const url = `${apiBaseUrl}/repos/${cfg.owner}/${
      cfg.repo
    }/contents/${path}?ref=${encodeURIComponent(cfg.branch)}`;
    const res = await fetch(url, {
      headers: {
        Accept: 'application/vnd.github+json',
        'X-GitHub-Api-Version': '2022-11-28',
        ...(token ? { Authorization: `Bearer ${token}` } : {}),
      },
    });
    if (res.status === 404) return undefined;
    if (!res.ok) throw new Error(`GitHub ${res.status} reading ${path}`);
    const body = (await res.json()) as {
      type?: string;
      sha?: string;
      content?: string;
    };
    if (body.type !== 'file' || !body.sha || typeof body.content !== 'string') {
      throw new Error(`${path} is not a file`);
    }
    return {
      sha: body.sha,
      text: Buffer.from(body.content, 'base64').toString('utf8'),
    };
  };
}

/**
 * Local development only (never when NODE_ENV=production): read a git
 * checkout on disk instead of GitHub (agentPlatform.devLocalRepoDir). The
 * SHA is computed like git's blob SHA.
 */
export function localFileReader(dir: string): ReadRepoFile {
  const root = path.resolve(dir);
  return async p => {
    const file = path.resolve(root, p);
    if (!file.startsWith(`${root}${path.sep}`) || !fs.existsSync(file)) {
      return undefined;
    }
    const sha = execFileSync('git', ['hash-object', file], {
      encoding: 'utf8',
    }).trim();
    return { sha, text: fs.readFileSync(file, 'utf8') };
  };
}

export async function readAgent(
  cfg: AgentPlatformConfig,
  read: ReadRepoFile,
  team: string,
  agent: string,
) {
  if (
    !NAME_PATTERN.test(team) ||
    !NAME_PATTERN.test(agent) ||
    `${team}-${agent}`.length > 63
  ) {
    throw new InputError('invalid team or agent name');
  }
  const dir = `agents/${team}/${agent}`;
  const specFile = await read(`${dir}/agent.yaml`);
  if (!specFile)
    throw new NotFoundError(`${dir}/agent.yaml not found on ${cfg.branch}`);
  const spec = parse(specFile.text);
  const promptFile = spec?.spec?.prompt ?? 'prompt.md';
  if (typeof promptFile !== 'string' || !PROMPT_FILE.test(promptFile)) {
    throw new InputError('spec.prompt is not a .md file name');
  }
  const prompt = await read(`${dir}/${promptFile}`);
  return {
    team,
    agent,
    branch: cfg.branch,
    path: `${dir}/agent.yaml`,
    baseSha: specFile.sha,
    spec,
    promptFile,
    prompt: prompt?.text ?? '',
    specUrl: `${cfg.repoUrl}/blob/${cfg.branch}/${dir}/agent.yaml`,
  };
}

export default createBackendPlugin({
  pluginId: 'agent-onboarding',
  register(reg) {
    reg.registerInit({
      deps: {
        config: coreServices.rootConfig,
        httpRouter: coreServices.httpRouter,
        httpAuth: coreServices.httpAuth,
        userInfo: coreServices.userInfo,
      },
      async init({ config, httpRouter, httpAuth, userInfo }) {
        const cfg = readAgentPlatformConfig(config);
        const devDir = config.getOptionalString(
          'agentPlatform.devLocalRepoDir',
        );
        const read =
          devDir && process.env.NODE_ENV !== 'production'
            ? localFileReader(devDir)
            : githubFileReader(cfg, ScmIntegrations.fromConfig(config));
        const router = Router();
        router.use(express.json());
        router.get('/agents/:team/:agent', async (req, res) => {
          const credentials = await httpAuth.credentials(req, {
            allow: ['user'],
          });
          const { ownershipEntityRefs } = await userInfo.getUserInfo(
            credentials,
          );
          const result = await readAgent(
            cfg,
            read,
            req.params.team,
            req.params.agent,
          );
          res.json({
            ...result,
            canManage: canManageAgent(cfg, ownershipEntityRefs, result.team),
          });
        });
        httpRouter.use(router);
      },
    });
  },
});
