# Agentic DevOps Platform

A self-hosted platform where AI agents do DevOps and engineering work on Kubernetes. Its centrepiece is the Agent Factory: tickets planned by a human are executed to a pull request by agents.

## Agent Factory

**Agent Factory**:
The system that takes Ready Tickets and turns each one into a reviewed-ready pull request without a human at the keyboard.
_Avoid_: Agent platform, remote harness, pipeline

**Ticket**:
One vertical slice of work, small enough to finish in a single fresh context window, recorded as an issue on the tracker with its Blocking Edges.
_Avoid_: Task, story, job

**Ready Ticket**:
A Ticket a human has labelled as fully specified for an agent (`ready-for-agent`), and whose blockers are all closed.
_Avoid_: Queued ticket, approved ticket

**Blocking Edge**:
A declared dependency saying one Ticket cannot start until another is closed.
_Avoid_: Dependency link, prerequisite

**Frontier**:
The set of Ready Tickets whose Blocking Edges are all satisfied, i.e. the Tickets the factory may start now.
_Avoid_: Backlog, queue

**Run**:
One attempt by the factory to execute one Ticket, from pickup to Hand-off or pull request. A Ticket can have several Runs over its life.
_Avoid_: Job, execution, task, session

**Turn**:
One instruction-and-response exchange within a Run. A Run starts with an implementation Turn and may continue with CI Rounds.
_Avoid_: Step, iteration, message

**CI Round**:
A Turn whose purpose is fixing a failed CI result on the Run's pull request.
_Avoid_: Retry, fix loop

**Run Limits**:
The bounds that end a Run regardless of progress: active time, number of CI Rounds, and spend.
_Avoid_: Quotas, timeouts

**Run Result**:
The structured outcome a Coder reports at the end of a Turn: done, needs-info, or blocked, with a summary and any questions.
_Avoid_: Output, final answer, status message

**Hand-off**:
The factory giving a Ticket back to a human, either to answer questions (`needs-info`) or to finish the work (`ready-for-human`).
_Avoid_: Escalation, failure

## Actors

**Dispatcher**:
The factory component that watches the tracker, chooses Tickets from the Frontier, drives Runs, and performs every write to the code host.
_Avoid_: Orchestrator, scheduler, controller, bot

**Coder**:
The agent that implements a Ticket inside a sandbox. It can read the repository but cannot write to the code host.
_Avoid_: Worker, coding bot, developer agent

**Specialist**:
A standalone agent with read access to one external system (Grafana, Jenkins, Artifactory) that the Dispatcher consults on a Run's behalf.
_Avoid_: Sub-agent, helper, tool agent

**Harness**:
The runtime that hosts a Coder's agent loop (Codex or Claude) together with the toolchain image it runs in.
_Avoid_: Runner, executor, engine

## Work products

**Submission**:
The set of commits a Coder hands to the Dispatcher for pushing; the Coder never pushes itself.
_Avoid_: Patch, push, PR

**Protected Path**:
A part of a repository a Submission may not touch, such as the factory's own deployment, so the factory cannot rewrite itself or its host.
_Avoid_: Forbidden file, locked path

**Factory Contract**:
A repository's opt-in declaration to the factory: its toolchain image, setup steps, checks, and Protected Paths. A repo without one is never worked on.
_Avoid_: Repo config, manifest

**Pilot Repo**:
The single repository the factory is first measured against before it is trusted more widely.
_Avoid_: Test repo, sandbox repo

**Run Artifacts**:
The durable audit record of a Run: transcript, Submission, Run Result, and CI evidence.
_Avoid_: Logs, outputs

**Snapshot**:
The suspended state of a Run's sandbox, kept only so a Run can resume; unlike Run Artifacts it is disposable.
_Avoid_: Backup, checkpoint, artifact

## Agent Onboarding

**Agent Spec**:
The platform-owned file (`agents/<team>/<agent>/agent.yaml`) in which a developer describes one agent: runtime, model, prompt, skills, allowed tools, external services and limits. The only file a developer writes to onboard an agent.
_Avoid_: Agent manifest, agent CRD, agent config

**Catalog**:
The DevOps-curated set of MCP servers (each tool tagged read or write), external services, runtimes and approved skill sources that an Agent Spec may refer to by name.
_Avoid_: Marketplace, registry, toolbox

**Risk Tier**:
The CI verdict on an agent pull request: `low-risk` (auto-merges) or `needs-platform-review` (needs a DevOps approval).
_Avoid_: Risk score, approval level

**Agent PR Workflow**:
The repo workflow that is the only automated writer of `agents/**`. Every front door (Backstage, the builder agent) dispatches it to create, update or delete an Agent Spec through a pull request.
_Avoid_: Scaffolder, PR bot
