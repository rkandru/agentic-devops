# Agentic DevOps Platform — Framework & Architecture Research

**Prepared for:** DevOps engineer building an agentic AI platform (Phase 1: K8s alert triage from Grafana Cloud → Slack, on a Talos homelab, portable to production).
**Date:** July 2026.
**Scope:** Decision-ready recommendations on framework, orchestration, Slack integration, tool layer/MCP, model layer, evals, observability, RAG, deployment, and plugin architecture. Opinionated by design.

---

## 1. Executive Summary — the decisions

**Bottom line:** Your instinct on **LangGraph is correct** for this platform, and your reference architecture is fundamentally sound. Build it. The two things to change: (1) simplify the queue/ledger for phase 1 (don't build a distributed event bus for one alert stream — use Postgres), and (2) treat MCP as the tool contract but wrap it in your own thin policy gateway rather than trusting MCP servers to enforce authZ. Below is the recommended stack, each with a one-line "why" and the runner-up.

| Concern | Recommendation | Why (one line) | Runner-up |
|---|---|---|---|
| **Alert-triage brain (build-vs-buy)** | **Adopt HolmesGPT as the K8s investigator; wrap it behind your orchestrator** | Purpose-built CNCF SRE agent already implements the entire phase-1 investigation loop (Grafana/Loki/Prometheus/K8s toolsets, LiteLLM, read-only+RBAC, runbooks). Don't rebuild it — orchestrate it. See §4.5. | Build the triage agent from scratch in LangGraph |
| **Orchestration framework** | **LangGraph (OSS, self-hosted)** | Only framework where "what happens when step 7 fails / needs approval" is a first-class primitive (durable checkpoints + `interrupt()`). Holmes fills the *triage node*; LangGraph is still the platform envelope. | Claude Agent SDK (simpler, but weaker on durable multi-agent state) |
| **Runtime deployment** | **Self-hosted LangGraph OSS** as your own FastAPI/worker service; skip LangGraph Platform initially | MIT-licensed, no per-node billing, runs anywhere; Platform is a convenience you can adopt later | LangGraph Platform (managed) |
| **Model layer (provider-agnostic)** | **LiteLLM proxy** (in-cluster) + `init_chat_model` in app | Single OpenAI-compatible endpoint in your network; swap Anthropic/OpenAI/Bedrock/local without app changes; central cost/rate control | LangChain provider packages directly (fewer moving parts, less central control) |
| **Slack integration** | **Bolt for Python in Socket Mode**, listening to the alert channel *and* (better) the **Grafana webhook**, not channel-scraping | Socket Mode needs **no public ingress** — decisive for a homelab; webhook trigger gives structured payloads, thread reply via `chat.postMessage thread_ts` | Events API (needs public HTTPS ingress you don't have) |
| **Alert trigger** | **Grafana webhook contact point → your service** as source of truth; Slack thread as the *output* surface | Structured labels/annotations beat parsing Slack text; you still reply in-thread | Read messages from Slack channel (fragile parsing) |
| **Tool layer** | **MCP servers behind a thin governed gateway** you own; start **read-only** | Reuse `grafana/mcp-grafana`, `grafana/loki-mcp`, `containers/kubernetes-mcp-server`, GitHub MCP; enforce RBAC/approvals in *your* gateway, not the servers | Native LangGraph tools (fine for phase 1, less portable/reusable) |
| **Evals** | **DeepEval** (pytest-native, in CI) for regression + **Langfuse datasets** for trajectory/online evals | Eval-as-a-test-job matches a GitOps/CI culture; Langfuse gives you online scoring for free once tracing is in | LangSmith (best if you also buy LangSmith for obs) |
| **Observability/tracing** | **Langfuse self-hosted** as OTel GenAI backend; optionally fan traces to **Tempo** via OTLP | Purpose-built LLM/agent trace UI you can run in-cluster; speaks OpenTelemetry so it coexists with your Grafana Cloud stack | LangSmith (SaaS, best DX, but another vendor + data leaves network) |
| **RAG (runbooks)** | **pgvector** in the same Postgres you already run; add reranking before you add a vector DB | Lowest-friction, transactional, one datastore; a small runbook corpus does not justify Qdrant | Qdrant (only once you outgrow ~a few million vectors / need in-graph filtering) |
| **Queue / ledger** | **Postgres `SELECT … FOR UPDATE SKIP LOCKED`** inbound ledger for phase 1; **NATS JetStream** when you need real fan-out | You already have Postgres (checkpoints, RAG, ledger in one DB); avoids standing up a broker for one low-rate stream | NATS JetStream (the right *scale-up* answer, not the phase-1 answer) |
| **Deployment** | **GitOps via ArgoCD** (you already run it) + **worker + api split** | Matches your existing Talos/ArgoCD flow; Kustomize overlays double as your future "onboarding" use case's own substrate | Single monolith pod (fine to start, split later) |
| **Secrets** | **Sealed Secrets or SOPS+age** for the homelab now; **External Secrets Operator** when you port to work (Vault/cloud SM) | Homelab has no central secret store; ESO shines only when a backing store exists | ESO from day one (over-engineered for homelab) |

**The single most important architectural point:** keep the **agent runtime provider-neutral and stateless-per-request but durable-per-conversation** (LangGraph checkpoint keyed by Slack `thread_ts`), and put *all* side-effecting power behind one policy/approval chokepoint. Everything else is swappable.

---

## 2. Critical review of your reference architecture

Your sketch (channel adapters → normalized `MessageEnvelope` → event queue/inbound ledger → LangGraph router → policy/approval → governed tool gateway/MCP → response dispatcher) is **a good production design and maps almost 1:1 onto how mature teams build this in 2026.** Specific critique:

**Keep as-is (these are right):**
- **Normalized `MessageEnvelope`.** This is the correct seam. It's what lets Slack, GitHub, and Web all fan into one runtime and lets you unit-test the agent without Slack. Keep `tenant_id`, `conversation_id`, `thread_id`, identity, `auth_context`, and `trace` — they are exactly the fields you need for multi-tenancy, checkpoint keys, RBAC, and observability later. This is your most valuable design decision; don't dilute it.
- **Policy + approval as a distinct layer.** Correct and non-negotiable for the write-action phase. LangGraph's `interrupt()` is the native mechanism (see §4) — your approval layer should *emit* an interrupt, not reinvent pausing.
- **Governed tool gateway.** Right instinct. MCP does **not** give you authZ/audit for free — the gateway is where read-only scoping, per-tenant RBAC, and audit events live.
- **Response dispatcher separate from adapters.** Good — inbound and outbound Slack concerns differ (outbound needs Block Kit, thread_ts, retries).

**Change / de-risk for phase 1:**
- **"Event queue/inbound ledger" is over-specified for phase 1.** You do not need Kafka/NATS to handle one Grafana alert stream at homelab rates. Implement the ledger as a **Postgres table with `SKIP LOCKED`** (ACK-fast, dedupe on event ID, retry, dead-letter columns). It gives you every property you listed (dedupe, retry, DLQ) with zero new infrastructure, and collapses cleanly into the same Postgres holding checkpoints + pgvector. Swap in NATS JetStream only when you have multiple high-rate sources or need multi-consumer fan-out. Designing the ledger behind an interface means this swap is one adapter.
- **"LangGraph Router (provider-neutral)" — clarify the layering.** Provider-neutrality belongs in the *model layer* (LiteLLM / `init_chat_model`), not the router. Keep the router about *graph topology and routing to sub-agents*, and let the model client be injected. Otherwise you'll leak provider concerns into orchestration.
- **Checkpoint key.** You said "checkpointing by normalized key" — make that key explicitly `f"{source}:{tenant_id}:{thread_id}"`. For Slack that's the `thread_ts`. This is what makes "resume the same investigation when a follow-up lands in the thread" work.
- **Missing pieces to add now:** (1) an **idempotency/dedupe** guarantee at the ledger (Grafana can resend; Slack retries) — dedupe on Grafana alert fingerprint + `thread_ts`; (2) **observability wiring from day one** (Langfuse/OTel), not as an afterthought — retrofitting tracing is painful; (3) an **eval harness** seam so every real alert can become a fixture.

**One philosophical caution:** don't let the elegance of the full diagram delay a working phase-1 loop. The whole read-only triage path (webhook → runtime → MCP read tools → Slack thread reply) can ship as a single service. Build the seams (envelope, tool gateway interface, model client interface) but implement the simplest thing behind each.

---

## 3. Framework deep dive: LangGraph (and why it wins here)

**Current state (July 2026):** LangGraph is at the 1.x line (1.1.x stable, 1.2.x on PyPI), MIT-licensed, and the most production-battle-tested agent framework (used by Klarna, Uber, LinkedIn, JPMorgan, Replit, etc.; ~126k GitHub stars). The library (`langgraph`) is fully independent of the paid **LangGraph Platform** — you get durable execution, checkpointing, HITL, and multi-agent for free, self-hosted. [1][2][7]

**Why it fits your architecture specifically:**
- **Durable execution / checkpointing is the differentiator.** `StateGraph` compiles to a graph whose entire state is serialized after *each node* to a checkpointer. `langgraph-checkpoint` ships SQLite/Postgres/in-memory adapters; use the **Postgres checkpointer** in-cluster. This is what makes "the alert investigation survives a pod restart" and "resume from step 7" real, not aspirational. No other framework treats crash-recovery and time-travel as first-class. [1][5]
- **Human-in-the-loop = your approval layer, natively.** Two primitives: `interrupt(payload)` suspends the graph at a node and surfaces a payload (post it to Slack as a Block Kit approval message), and `Command(resume=value)` resumes injecting the human's decision. `interrupt_before` pauses before a named node. This is exactly your "destructive-action approval" gate — the graph literally parks in Postgres until someone clicks Approve in Slack, then resumes. [interrupts confirmed across [8] multiple 2026 sources]
- **Multi-agent = your plugin/agent-registry story.** Supervisor and swarm patterns are built by nesting **subgraphs** under a coordinator. Each future agent (alert-triage, PR-review, onboarding, issue-actor) is a subgraph with its own tools/model; the supervisor routes by envelope `source`/intent. Adding an agent = register one subgraph, not re-plumb the runtime (see §11). [multi-agent sources]
- **Streaming & background jobs.** `astream()` supports token/step streaming (useful for "thinking…" Slack updates); long investigations run as background workers checkpointing progress.

**LangGraph Platform vs self-hosted — recommendation: self-host the OSS library.** Platform pricing is seat + per-node-execution + standby-minute (Developer tier free to 100k node execs/mo, then \$0.001/node; Plus adds \$39/user/mo LangSmith + standby charges). For a homelab and a cost-controlled port to work, **run the OSS graph inside your own FastAPI + worker service** and get durability from the Postgres checkpointer. Adopt Platform only if you later want its managed task queue, cron, and horizontal scaling without building them. [LangGraph pricing source]

---

## 4. Alternatives — honest comparison

The 2026 field narrows to five that ship real production workloads: **LangGraph, Claude Agent SDK, OpenAI Agents SDK, Pydantic AI, CrewAI.** [morphllm, channel.tel, uvik]

- **Claude Agent SDK** — *the strongest runner-up, and genuinely tempting for your exact use case.* It packages the "deep agent" harness (the machinery behind Claude Code): built-in bash/file tools, first-class **MCP client**, **subagents** (child agents with own context/model/tools), and optional **human-in-the-loop checkpoints**. It is **not locked to Anthropic** — works via Bedrock/Vertex/Azure. For a DevOps agent that mostly *reads telemetry and reasons*, this could ship faster than LangGraph with less boilerplate. **Why it's the runner-up, not the pick:** its state/durability model is session-based, not a durable checkpointed state machine, so "resume investigation X after a crash, keyed by Slack thread, with an approval parked for 3 hours" and complex multi-agent routing are weaker than LangGraph's. Also note the June 15 2026 change: SDK usage on Claude subscription plans draws from a *separate monthly Agent SDK credit* (\$20 Pro / \$100 Max5x / \$200 Max20x) — for a platform you'll run on API keys/Bedrock anyway, but worth knowing. **Use it if** you want the fastest path to a read-only triage bot and are willing to standardize on the Anthropic harness. [Claude Agent SDK sources]
- **OpenAI Agents SDK** — small, clean primitives (agents, handoffs, guardrails, sessions), **provider-agnostic via LiteLLM** (100+ models), built-in tracing. Good, but its durability/HITL story is lighter than LangGraph and its tracing pulls you toward OpenAI's ecosystem. **Use it if** your team prefers minimalism over graph control. [morphllm]
- **Pydantic AI (V2, stable June 2026)** — best-in-class for **type-safe, validated** agent I/O with a harness-first redesign. Excellent as the *node-level* agent implementation, but you'd still pair it with LangGraph/CrewAI for orchestration. **Consider using Pydantic AI models/outputs inside LangGraph nodes.** [open-techstack, morphllm]
- **CrewAI** — role-based multi-agent, fastest to prototype, weakest on durable state/control. **Use for demos, not this platform.**
- **Plain-code orchestration + MCP** — always an option and the lowest-magic path. Viable for phase 1's linear triage, but you'll reinvent checkpointing, HITL, and multi-agent routing the moment phase 3 (write actions, approvals) lands — which is the whole point of your platform. Don't.

**Verdict:** **LangGraph.** It's the only choice whose native primitives (durable checkpoints, `interrupt()`, subgraph supervisors) *are* the hard parts of your reference architecture, so you write orchestration policy instead of orchestration plumbing. Keep the door open to embedding **Pydantic AI** for typed node outputs and to lifting **Claude Agent SDK** patterns if you standardize on Anthropic.

---

## 4.5 HolmesGPT — build-vs-buy for the triage slice (read this before building the phase-1 agent)

**This is the most consequential find for phase 1.** HolmesGPT (Robusta.dev, with major Microsoft contributions; **CNCF Sandbox since Oct 2025**) is an open-source AI agent *purpose-built for exactly your phase-1 use case*: take a K8s alert, run an agentic investigation loop across live observability data (Prometheus/Grafana/Loki/Datadog/Kubernetes), find the root cause, and post the analysis to Slack. It is not a competitor to your platform — it's a candidate implementation of your platform's *first agent*. Evaluating it well changes the phase-1 build, not the architecture. [H1][H2][H3]

**What it is, concretely:**
- **Interfaces:** a CLI (`holmes ask` / `holmes investigate`), a **FastAPI REST server** (`POST /api/chat`, SSE streaming), a **Python library**, and a **Helm chart** for K8s. The REST/library surface is what makes it embeddable (see option b). [H4][H5]
- **Provider-agnostic via LiteLLM — same layer you already chose.** Holmes uses **LiteLLM under the hood** for provider abstraction (OpenAI, Anthropic, Azure, Bedrock, Gemini, Vertex, Ollama/local). This is a strong alignment: run your in-cluster LiteLLM proxy and point Holmes at it, so Holmes and your other agents share one governed model gateway, budgets, and provider-swap. [H1][H4][H6]
- **Extensibility — 50+ built-in toolsets + custom toolsets + MCP both directions.** You can add custom toolsets (YAML-defined commands or scripts) for proprietary tooling, **expose Holmes tools as an MCP server**, and **have Holmes consume MCP servers**. This composes cleanly with the governed MCP gateway in §6. [H2][H7]
- **Read-only by default, respects cluster RBAC** — matches your phase-1 safety posture exactly. Write actions exist only via an *opt-in* "Kubernetes Remediation" MCP toolset (scaling, rollbacks, resource edits) — narrow, and not a general write-orchestration/approval engine. [H3]
- **Runbooks as a first-class concept.** You codify investigation procedures for known alert patterns; when a matching alert arrives, Holmes follows the runbook alongside its own reasoning. This is a *better* runbook story than the deterministic-lookup approach in §10 for the triage agent — borrow it regardless of build-vs-buy. It also integrates Confluence/Slab/web for docs. [H2]
- **Context-scaling engineering you'd otherwise build yourself:** server-side filtering, JSON tree traversal, tool-output transformers, per-tool memory limits, streaming large outputs to disk, output budgeting. This is the unglamorous work of not blowing the context window on huge log/metric dumps — real value you get for free. [H1]
- **Evals:** the project ships its own investigation-quality eval/benchmark suite — a pattern (and possibly fixtures) you can borrow for your §8 golden set. [H4]
- **Slack:** here's the catch. **Rich Slack threading is a Robusta feature, not core Holmes.** Robusta posts the alert to Slack, routes by namespace to channels, and stitches Holmes's findings into the thread. Core open-source Holmes gives you the *investigation*; the polished Slack-thread UX is Robusta's platform layer (SaaS or self-hosted Robusta). If you adopt Holmes-as-is with Robusta you get threading fast but couple to Robusta's routing model; if you call Holmes's API from your own Bolt app you own the threading and the envelope. [H1]

**Does it satisfy the long-term needs, or only the triage slice? — Only the triage slice, and that's fine.** Holmes is an *SRE investigator*, not a general agent platform. It does **not** give you: a multi-channel normalized envelope, a plugin registry of heterogeneous agents (PR-review, onboarding, issue-actor), GitOps write workflows (Kustomize-overlay PRs), PR review, approval-gated write orchestration with durable pause/resume, or multi-tenant RBAC/governance across agents. Those are precisely what your LangGraph + gateway + policy platform provides. So Holmes maps to **one node** of your phase-1 graph (the "gather evidence + hypothesize root cause" work), not the platform.

**The three options, assessed:**

- **(a) Adopt HolmesGPT as-is for phase 1.** *Fastest path to value — days, not weeks.* Deploy the Helm chart, wire Prometheus/Grafana/Loki/K8s toolsets (read-only), and use Robusta for the Slack thread. **Pro:** you get a working, well-engineered alert→Slack investigator almost immediately, and validate whether AI triage is even useful on your alerts before investing in a platform. **Con:** the Slack/UX/governance is Robusta-shaped, not your envelope; you're not building toward the multi-agent platform yet; swapping later means re-owning the Slack surface. **Verdict: an excellent *spike / phase-0*** — do this first to derisk, even if you don't keep the wiring.
- **(b) Run HolmesGPT as a callable sub-investigator inside your LangGraph orchestration.** Your Bolt app + webhook receiver + envelope + ledger drive the flow; the alert-triage subgraph calls **Holmes's REST API (`/api/chat`) or Python library** as its investigation node (or exposes Holmes's toolsets via MCP through your gateway). LangGraph owns checkpointing, threading (your Bolt app posts to `thread_ts`), approvals, multi-agent routing, and governance; Holmes owns the K8s investigation intelligence. **Pro:** you delete the single largest chunk of phase-1 build (the investigation toolset + agentic loop + context engineering) *while keeping your entire platform architecture and long-term roadmap intact.* Shared LiteLLM, shared MCP gateway, shared observability. **Con:** you run and version another service; you must map Holmes's output into your envelope/trace. **Verdict: the recommended durable answer.**
- **(c) Build custom, borrow Holmes's toolset/runbook patterns.** Reimplement the investigation node yourself, borrowing Holmes's toolset catalog, runbook format, and context-budgeting ideas. **Only justified if** Holmes's investigation quality is insufficient on your alerts, its API integration proves too heavy, or you need tight control the API doesn't expose. **Verdict: don't, initially** — it forfeits Holmes's biggest value (the mature investigation loop) for control you probably don't need yet.

**Recommendation: (a) then (b).** Run HolmesGPT **as-is as a phase-0 spike** this week to prove value on your real alerts and learn what good triage looks like. Then build the LangGraph platform envelope around it and **demote Holmes to the triage sub-investigator (option b)** — called via its REST API, sharing your LiteLLM proxy and MCP gateway, with *your* Bolt app owning Slack threading and *your* policy layer owning any future writes. This buys you time-to-value now and the full platform later, and it means the "build the triage agent" line item in phase 1 largely becomes "integrate and govern Holmes." **Critically: adopting Holmes does not change any other recommendation in this report** — envelope, ledger, LiteLLM, MCP gateway, policy/approval, dispatcher, evals, observability, and the agent registry all stand; Holmes just fills the investigation node and lets you reuse its runbook pattern and eval approach.

**One caution:** keep the seam clean. Call Holmes behind your own `Investigator` interface (REST today) so that if the project's direction, licensing, or the Robusta coupling ever becomes a problem, swapping to option (c) is one adapter — the same discipline applied to the queue and model layers.

---

## 5. Slack integration

**Transport: Bolt for Python in Socket Mode — this is decided by your homelab.** Socket Mode uses an **outbound WebSocket**, so your cluster needs **no public HTTPS ingress and no exposed Request URL** — the single biggest practical constraint for a homelab behind NAT. The Events API would force you to expose an ingress + TLS + URL verification. Bolt has had Socket Mode since 1.2.0 and it's the recommended path for exactly this "behind a firewall" case. [Socket Mode docs, Bolt] *(Caveat: Socket Mode is a single logical connection per app; for HA you run limited replicas and Slack load-balances — fine at your scale. If you ever need many-replica horizontal scale, that's a reason to move to Events API + ingress, i.e., the work-port-later scenario.)*

**Trigger — use the Grafana webhook as the real input, Slack as the output surface.** You have two ways to know an alert fired:
1. **Read the message from the Slack channel** (Grafana already posts there). Fragile: you're parsing rendered text/Block Kit back into structured data, racing Slack's delivery, and coupling to message format.
2. **Receive the Grafana webhook directly** (add a second contact point: a *webhook* pointing at your service, alongside the existing Slack contact point). You get the **structured payload** — `status` (firing/resolved), `alerts[]` with `labels` (alertname, namespace, severity, instance) and `annotations` (summary, description, runbook_url, dashboard URL). [Grafana alerting sources]

**Recommendation: (2).** Let Grafana notify *both* Slack (for humans) and your service (webhook). Your service correlates the webhook to the Slack message and **replies in the same thread** via `chat.postMessage` with `thread_ts`. To get `thread_ts` reliably, either have your service post the *initial* alert message itself (so it owns the `ts`), or match on alert fingerprint. Since Socket Mode gives you no inbound webhook endpoint, run a tiny **FastAPI webhook receiver** alongside the Bolt Socket-Mode app in the same pod — the receiver is the "Grafana channel adapter," Bolt handles interactive approvals (button clicks) and follow-up messages.

**Formatting: Block Kit.** Post analysis as a threaded reply using sections + context blocks; render approval gates as an `actions` block with Approve/Deny buttons whose `action_id` maps back to a parked LangGraph `interrupt`. Use the Block Kit skill to validate layouts.

---

## 6. Tool layer / MCP

**State of MCP in 2026:** MCP is the de-facto tool contract, and the servers you need already exist and are maintained:
- **`grafana/mcp-grafana`** — query Mimir metrics & Loki logs, search/manage dashboards, manage alert rules, Incident/Sift, deeplinks. Crucially ships a **`--disable-write` read-only mode** — run it with a **read-only service account** for phase 1. Deployable to K8s via Helm; supports Secret-as-volume hot-reload. [grafana/mcp-grafana]
- **`grafana/loki-mcp`** — dedicated Loki log querying (use if you want logs isolated from the Grafana server). [loki-mcp]
- **`containers/kubernetes-mcp-server`** — K8s/OpenShift resource access; scope it read-only (get/list, describe, logs, events) for triage. [kubernetes-mcp-server]
- **GitHub MCP** — for the phase-3 PR/issue use cases; gate writes behind approvals.

**Governed gateway pattern (2026 consensus):** an MCP gateway sits between agents and servers as the **single governed entry point** — centralizing authN, authZ, audit, and traffic management. **Do not rely on individual MCP servers for RBAC/audit.** Build a thin gateway (or adopt one) that: (a) presents a curated tool catalog per tenant/role, (b) enforces read-only vs write scoping, (c) emits an audit event per tool call (into your ledger + traces), (d) injects per-tenant credentials so the agent never holds raw secrets. [MCP gateway sources]

**MCP vs native LangGraph tools:** For phase 1, native LangGraph tools calling the Grafana/Loki/K8s clients directly are simpler and lower-latency. **But choose MCP** because it makes tools **reusable across agents and portable to work**, and matches your "governed tool gateway" seam. Compromise: wrap MCP servers as LangGraph tools via the MCP adapter, so nodes see normal tools while the transport is MCP behind your gateway.

**Read-only scoping is your primary safety control in phase 1.** Two independent layers: (1) MCP server `--disable-write` + read-only service accounts/RBAC in the cluster and Grafana, and (2) your gateway's allowlist. Defense in depth — the cluster RBAC is the backstop if the gateway has a bug.

---

## 7. Provider-agnostic model layer

**Recommendation: LiteLLM proxy in-cluster, with LangChain `init_chat_model` (or `ChatLiteLLM`) in the app.** LiteLLM is an OSS AI gateway exposing **one OpenAI-compatible endpoint** that fans out to 100+ providers (Anthropic, OpenAI, Bedrock, Azure, Vertex, vLLM/local) in native format, with **fallback chains, six routing modes (incl. lowest-cost/latency), cost tracking, rate limits, and guardrails**. Deploy it as a K8s pod (it wants Postgres + Redis). Your app then targets `http://litellm.svc/...` and swaps models via config — no code change to move Anthropic→Bedrock→local. This centralizes the exact controls a multi-tenant platform needs (per-tenant keys, budgets, audit). [LiteLLM sources]

**Runner-up: LangChain provider packages directly via `init_chat_model`** (e.g., `init_chat_model("anthropic:claude-…")`). Fewer moving parts (no proxy to run), and still swappable in code. **Choose this only if** you don't yet need central cost/rate/tenant control — but you will, so LiteLLM earns its keep early. **Avoid OpenRouter** as the primary layer: it's a managed edge service (data leaves your network, platform fee), which conflicts with your self-hosted/portable-to-regulated-work goal. Keep it as an optional *upstream* behind LiteLLM for model breadth if ever needed. [OpenRouter vs LiteLLM sources]

**How they compose:** app uses LangChain chat model interface (clean provider-neutral abstraction in code) → pointed at LiteLLM base_url (central control + provider swap in infra). Best of both.

---

## 8. Evals

**Recommendation: DeepEval as the CI regression harness + Langfuse datasets for trajectory/online eval.**
- **DeepEval** is pytest-native with the largest open metric library — it fits a GitOps team whose "CI is the system of record." Turn **every real alert into a fixture**: capture (alert payload → expected diagnosis/root-cause label/appropriate tool calls), assert on trajectory (did it query the right metric/log?), tool-use correctness, and final-answer quality (LLM-as-judge for the analysis). Run in CI on every change to prompts/graph. [DeepEval, morphllm evals]
- **Langfuse** gives you **online evals** and dataset management once tracing is in place (§9) — score real production runs, build regression sets from traces with one click, and catch drift. [Langfuse]

**Runner-up: LangSmith** — best if you also adopt it for observability (one system for prod traces + evals + datasets, native LangGraph trajectory evals). The tradeoff is SaaS + another vendor + data leaving your network. Since you're self-hosting for a homelab and eyeing regulated work, **DeepEval+Langfuse (both self-hostable) win on data residency**; revisit LangSmith if DX cost outweighs that.

**Also note:** Promptfoo (now part of OpenAI) is strong for YAML-driven single-prompt evals and is a fine lightweight addition for prompt-level gates. Inspect AI / OpenAI Evals are the OSS standards if you want framework-neutral eval definitions.

**Practical eval loop:** (1) golden set of ~20–50 real alerts with labeled root causes; (2) DeepEval trajectory + answer metrics as a CI gate (block deploy on regression); (3) Langfuse online scoring on live runs; (4) feed low-scoring live traces back into the golden set. This is your "evals" hard-requirement, satisfied.

---

## 9. Observability

**Recommendation: Langfuse (self-hosted) as your agent-trace backend, speaking OpenTelemetry, coexisting with Grafana Cloud.**
- **Langfuse self-hosted** is purpose-built for LLM/agent traces (nested spans per node/tool/model call, token/cost, latency, and attached eval scores) and runs in your cluster — data stays on your network. It can act as an **OTel backend** on its `/api/public/otel` OTLP endpoint, so you instrument with vendor-neutral **OpenTelemetry GenAI semantic conventions** and aren't locked in. [Langfuse OTel]
- **OpenTelemetry GenAI semantic conventions** are the emerging standard (still largely *experimental* as of March 2026, but the direction everyone — incl. Datadog/New Relic/Dynatrace — is converging on). Instrument to these now; it future-proofs the port to work. [OTel GenAI sources]
- **Can traces go to Tempo?** Yes — because you emit OTLP, you can **fan the same traces to Grafana Tempo** (your existing stack) *and* Langfuse. Tempo gives you trace↔metrics↔logs correlation in the Grafana UI you already use; Langfuse gives the LLM-specific trace UI + eval scoring Tempo lacks. Run both: OTel Collector → (Tempo for infra correlation) + (Langfuse for agent semantics). [OTel/Tempo source]

**Runner-up: LangSmith** — best-in-class DX and native LangGraph trace fidelity, but SaaS and off-network. Fine for early dev; the self-hosted Langfuse+Tempo combo is the portable, data-resident answer.

**Why this matters to you specifically:** your platform's traces *are* debugging data for an SRE audience already fluent in Grafana. Sending agent traces to Tempo means an on-call can pivot from an alert to the agent's reasoning trace in the same pane. That's a real, differentiated win — most teams silo agent traces in a separate SaaS.

---

## 10. RAG (runbooks)

**Recommendation: pgvector in your existing Postgres. Don't stand up a vector DB yet — and question whether you need RAG at all for phase 1.**
- For a **small runbook corpus** (dozens–hundreds of docs), **pgvector** is the lowest-friction path: embeddings + documents + transactional consistency + SQL metadata filtering in the same Postgres already holding your checkpoints, ledger, and LiteLLM state. One datastore to run and back up. [pgvector vs Qdrant sources]
- **Retrieval quality is dominated by embedding model + chunking + reranking, not the DB.** So invest there (add a reranker) before considering Qdrant. [pgvector sources]
- **Qdrant (runner-up)** only earns its place at large scale (tens of millions of vectors), heavy filtered search, or when pgvector's post-filtering misses results under aggressive metadata filters. Not your situation.

**When is RAG even needed vs stuffing context?** For a *small, stable* runbook set, **just put the relevant runbook(s) in context** — selected by the alert's `alertname`/`namespace` labels via a simple lookup (even a dict or a `WHERE alertname = …` query), not semantic search. RAG earns its complexity when the corpus is large, changes often, or the mapping from alert→doc isn't deterministic. **Phase-1 recommendation:** deterministic runbook lookup by alert labels + inline context; introduce pgvector semantic RAG in **phase 1.5** as the corpus grows and covers internal design docs/postmortems where keyword mapping breaks down. This is the pragmatic sequencing your brief hinted at.

---

## 11. Deployment shape & plugin architecture

**Service topology (K8s, GitOps):**
- **Split into `api` + `worker`.** `api` pod: Bolt Socket-Mode client + FastAPI Grafana-webhook receiver (fast ACK, writes to the Postgres ledger). `worker` pod(s): pull from the ledger (`SKIP LOCKED`), run the LangGraph graph, call MCP tools, post to Slack. This separates fast-ACK ingestion from slow LLM work and lets you scale workers independently. A single pod is acceptable to *start*; design the ledger seam so the split is trivial.
- **Datastore: one Postgres** for checkpoints + ledger + pgvector + LiteLLM. Add Redis only when LiteLLM routing/rate-limits need it or for NATS-scale fan-out later.
- **Queue: Postgres `SKIP LOCKED` now, NATS JetStream later.** `SKIP LOCKED` is proven for low/moderate rates and keeps everything in one DB; its known failure mode (subscribers falling behind at high publish rates) won't hit a homelab alert stream. NATS JetStream (persistence, dedup, ~820k msg/s, 3.2ms p99, K8s-native) is the *scale-up* answer when you have many sources/consumers. Design the ledger behind an interface so this is one adapter swap. [queue sources]
- **GitOps via ArgoCD** (you already run it on Talos): deploy the app as a Kustomize base + per-env overlays (`homelab`, later `work`). This is *literally* the same mechanism as your future "onboard a team by editing Kustomize overlays" use case — dogfood it.
- **Secrets:** homelab → **Sealed Secrets or SOPS+age** (GitOps-native, works offline, no external store). Work/prod → **External Secrets Operator** backed by Vault/cloud SM. ESO only pays off when a central secret store exists; don't force it in the homelab. [secrets sources]

**Plugin-style agent registry (your "add agents with minimal changes" requirement):**
- **One directory per agent** (`agents/alert_triage/`, `agents/pr_review/`, `agents/onboarding/`), each exporting: a `build_graph()` (its LangGraph subgraph), a declarative **capability manifest** (name, which envelope `source`/intents it handles, required tools/MCP scopes, model tier, approval policy), and its eval fixtures.
- **A registry** discovers agents (entry-points or a config file) and the **supervisor graph routes** the normalized envelope to the right subgraph by intent/source. Adding an agent = drop a directory + register it; **no change to the runtime, gateway, or dispatcher.** Config-driven graph assembly (à la the AgentControl/registry patterns emerging in 2026) keeps topology in config, not code. [registry sources]
- This directly satisfies "scalable, repeatable, new agents with minimal changes, plugin-style" and reuses the tool gateway, model layer, evals, and observability for every new agent for free.

---

## 12. Proposed Phase-1 minimal architecture

**Goal:** Grafana alert → agent troubleshoots against Grafana Cloud (Mimir/Loki) + cluster (read-only) → posts analysis in the same Slack thread. Read-only, single tenant, no approvals yet.

**Components (all in-cluster on Talos, deployed by ArgoCD):**
1. **Grafana webhook contact point** → **FastAPI receiver** (in `api` pod). Validates, dedupes on alert fingerprint, writes a job to the **Postgres ledger**. ACKs immediately.
2. **Bolt Socket-Mode app** (in `api` pod) — posts the initial alert message to Slack (owns `thread_ts`), and later handles interactive events (buttons) in phase 3.
3. **Postgres** — ledger (`SKIP LOCKED`) + LangGraph checkpoints + (phase 1.5) pgvector runbooks.
4. **Worker** — pulls job, builds the **alert-triage LangGraph subgraph**, keyed by `thread_ts`. Nodes: *classify alert → select runbook → **investigate** → format Block Kit → post threaded reply.* **The "investigate" node calls HolmesGPT** (REST `/api/chat` or Python lib) rather than a hand-built evidence-gathering loop — Holmes runs the Grafana/Loki/K8s read-only investigation and returns a root-cause hypothesis (see §4.5). Your worker owns orchestration, threading, tracing, and (later) approvals; Holmes owns the investigation. Runbooks live in Holmes's runbook format.
5. **HolmesGPT** (Helm-deployed, read-only toolsets + cluster RBAC) — the K8s investigation brain, pointed at the same LiteLLM proxy. Its toolsets can also be surfaced through the MCP gateway.
6. **LiteLLM proxy** — provider-neutral model calls shared by the worker *and* Holmes (start on Claude via API/Bedrock; swappable).
7. **MCP tool gateway** (thin) → `grafana/mcp-grafana` (`--disable-write`), `grafana/loki-mcp`, `kubernetes-mcp-server` (read-only RBAC), plus Holmes-exposed toolsets. Every call audited to the ledger + traced. *(For phase 1 you may lean mostly on Holmes's own toolsets and add the standalone MCP servers as the platform's non-triage agents arrive.)*
8. **Langfuse (self-hosted)** + **OTel Collector** → traces to Langfuse *and* Tempo. Every run traced (wrap the Holmes call as a span so its investigation shows in the trace).
9. **DeepEval** golden set in CI (grows from real alerts; borrow Holmes's eval patterns).

**Data flow:** `Grafana alert → webhook receiver → Postgres ledger (ACK) → worker picks up → LangGraph graph (checkpointed by thread_ts) → investigate node calls HolmesGPT (read-only Grafana/Loki/K8s via LiteLLM) → root-cause hypothesis → Block Kit analysis → Slack chat.postMessage(thread_ts) → run traced to Langfuse+Tempo.`

**Explicitly deferred to later phases:** approvals/`interrupt()`, write tools, multi-tenancy/RBAC enforcement, NATS, semantic RAG, multi-agent supervisor. But every seam (envelope, ledger interface, tool gateway, model client, agent registry) is built so these slot in without rework.

---

## 13. Phased roadmap

**Phase 0 — HolmesGPT spike (this week, derisk before building).**
Deploy HolmesGPT as-is (Helm chart, read-only Grafana/Loki/K8s toolsets, pointed at Anthropic or your LiteLLM) and let it investigate real alerts — using Robusta for the Slack thread to get there fastest. Goal: prove AI triage is genuinely useful on *your* alerts and learn what a good investigation/runbook looks like, before committing to the platform build. Low cost, high signal. Capture good/bad investigations as the seed of your eval set. (See §4.5 option a.)

**Phase 1 — Read-only alert triage on your platform envelope (ship this first).**
Build the LangGraph platform envelope and **wrap HolmesGPT as the investigation node** (§4.5 option b): Socket-Mode Slack + Grafana webhook trigger, Postgres ledger+checkpoints, your Bolt app owning the thread, LiteLLM (shared with Holmes), Langfuse+Tempo tracing, runbooks in Holmes's format. Standalone MCP read-tools behind the gateway optional here (Holmes covers most triage tools). Success metric: your platform posts a useful root-cause hypothesis in-thread for the top N recurring alerts, with full tracing/governance you own. Grow the golden eval set (borrowing Holmes's eval patterns).

**Phase 1.5 — RAG + eval hardening.**
Add pgvector runbook/postmortem RAG with reranking (once label-based lookup stops covering cases). Formalize DeepEval CI gate (block deploy on trajectory/answer regression) + Langfuse online scoring. Add the agent registry + capability manifests (even with one agent) to lock in the plugin seam. Harden dedupe/idempotency and dead-letter handling.

**Phase 2 — Multi-agent + multi-tenancy groundwork.**
Introduce the **supervisor graph** and a second read-only agent (e.g., a "PR-review" or "issue-triage" reader). Add tenant_id enforcement in the gateway (per-tenant tool catalogs, credentials, budgets in LiteLLM). Split `api`/`worker` if not already. This proves the "new agent with minimal changes" requirement.

**Phase 3 — Write actions & GitOps automation (approvals mandatory).**
Turn on write tools behind the **policy + approval layer** using LangGraph `interrupt()` → Slack Block Kit Approve/Deny → `Command(resume=…)`. First write use case: **onboarding via Kustomize overlay PRs** (GitHub MCP), then PR review and acting on issues. Enforce environment checks (never auto-write to prod without approval), full audit events, and RBAC. Consider NATS JetStream if source/consumer fan-out has grown. Consider LangGraph Platform if you want managed scaling/cron.

---

## Sources

1. LangGraph GitHub — https://github.com/langchain-ai/langgraph
2. LangGraph (LangChain product page) — https://www.langchain.com/langgraph
3. StateGraph reference — https://reference.langchain.com/python/langgraph/graph/state/StateGraph
4. langgraph on PyPI — https://pypi.org/project/langgraph/
5. LangGraph State: Checkpoints, Threads, Recovery — https://eastondev.com/blog/en/posts/ai/20260424-langgraph-agent-architecture/
6. LangGraph overview docs — https://docs.langchain.com/oss/python/langgraph/overview
7. LangGraph review 2026 — https://toolbrain.net/blog/langgraph-review-2026/
8. Human-in-the-Loop LangGraph (2026 production approach) — https://growwstacks.com/blog/human-in-the-loop-ai-agents-langgraph
9. LangGraph subgraphs & HITL — https://shafiqulai.github.io/blogs/blog_13.html
10. AI Agent Frameworks 2026 (8 SDKs + Claude Agent SDK) — https://www.morphllm.com/ai-agent-framework
11. AI Agent Frameworks: Which Ones Ship — https://www.channel.tel/blog/ai-agent-frameworks-compared-2026-what-ships
12. Agentic AI Frameworks 2026 (production) — https://uvik.net/blog/agentic-ai-frameworks/
13. LangGraph vs OpenAI Agents SDK vs PydanticAI 2026 — https://open-techstack.com/blog/langgraph-vs-openai-agents-sdk-vs-pydanticai-2026/
14. Claude Agent SDK production guide 2026 — https://aiworkflowlab.dev/article/how-to-build-production-ai-agents-claude-agent-sdk-custom-tools-hooks-subagents
15. Claude Agent SDK (Let's Data Science) — https://letsdatascience.com/blog/claude-agent-sdk-tutorial
16. Bolt for Python — https://github.com/slackapi/bolt-python
17. Using Socket Mode — https://docs.slack.dev/apis/events-api/using-socket-mode/
18. Socket Mode API — https://api.slack.com/apis/socket-mode
19. Slack Events API — https://api.slack.com/events-api
20. grafana/mcp-grafana — https://github.com/grafana/mcp-grafana
21. grafana/loki-mcp — https://github.com/grafana/loki-mcp
22. containers/kubernetes-mcp-server — https://github.com/containers/kubernetes-mcp-server
23. Best MCP Gateways for Production 2026 — https://www.getmaxim.ai/articles/best-mcp-gateways-for-production-systems-in-2026/
24. MCP Architecture with Grafana (observability blueprint 2026) — https://markaicode.com/architecture/mcp-architecture-with-grafana/
25. Grafana Cloud MCP servers docs — https://grafana.com/docs/grafana-cloud/machine-learning/assistant/configure/mcp-servers/
26. LiteLLM GitHub — https://github.com/BerriAI/litellm
27. LiteLLM vs OpenRouter (2026) — https://www.truefoundry.com/blog/litellm-vs-openrouter
28. OpenRouter vs LiteLLM (OpenRouter blog) — https://openrouter.ai/blog/insights/openrouter-vs-litellm/
29. LangChain models docs (init_chat_model) — https://docs.langchain.com/oss/python/langchain/models
30. Agent Eval Frameworks 2026 (7 compared) — https://www.morphllm.com/ai-agent-evaluation-frameworks
31. Agent Evaluation 2026: DeepEval, Promptfoo, LangSmith — https://technspire.com/sv/blog/agent-evaluation-2026-deepeval-promptfoo-langsmith
32. Top 5 Agent Evaluation Frameworks (MLflow) — https://mlflow.org/top-5-agent-evaluation-frameworks/
33. Langfuse OpenTelemetry integration — https://langfuse.com/integrations/native/opentelemetry
34. OpenTelemetry GenAI semantic conventions (2026) — https://veraexmachina.com/tech/opentelemetry-genai-agent-observability-production/
35. Langfuse AI agent observability — https://langfuse.com/blog/2024-07-ai-agent-observability-with-langfuse
36. pgvector vs Qdrant 2026 — https://open-techstack.com/blog/pgvector-vs-qdrant-2026/
37. Vector DBs compared (production) — https://www.kalviumlabs.ai/blog/vector-databases-compared-pgvector-pinecone-qdrant-weaviate/
38. Kafka vs Redis Streams vs NATS 2026 — https://dev.to/young_gao/real-time-event-streaming-kafka-vs-redis-streams-vs-nats-in-2026-34o1
39. NATS JetStream on Kubernetes — https://oneuptime.com/blog/post/2026-02-09-nats-jetstream-event-driven-kubernetes/view
40. PostgreSQL queues (PgQ / SKIP LOCKED) — https://posetteconf.com/2026/talks/postgresql-queues-done-right-with-pgq/
41. Grafana Slack contact point docs — https://github.com/grafana/grafana/blob/main/docs/sources/alerting/configure-notifications/manage-contact-points/integrations/configure-slack.md
42. Grafana alerting contact points (2026) — https://oneuptime.com/blog/post/2026-02-02-grafana-alerting-contact-points/view
43. ArgoCD + External Secrets Operator — https://oneuptime.com/blog/post/2026-02-26-argocd-external-secrets-operator/view
44. GitOps secret management with SOPS (Red Hat) — https://www.redhat.com/en/blog/a-guide-to-gitops-and-secret-management-with-argocd-operator-and-sops
45. LangGraph multi-agent with AgentControl (config-driven) — https://launchdarkly.com/docs/tutorials/agents-langgraph
46. Production multi-agent LangGraph (message bus, shared state) — https://www.marktechpost.com/2026/03/01/how-to-design-a-production-grade-multi-agent-communication-system-using-langgraph-structured-message-bus-acp-logging-and-persistent-shared-state-architecture/
47. LangGraph pricing 2026 — https://aitooltier.com/pricing/langgraph

**HolmesGPT (§4.5):**
- H1. HolmesGPT: Agentic troubleshooting for the cloud native era (CNCF) — https://www.cncf.io/blog/2026/01/07/holmesgpt-agentic-troubleshooting-built-for-the-cloud-native-era/
- H2. HolmesGPT custom toolsets & runbooks (docs) — https://holmesgpt.dev/dev/data-sources/custom-toolsets/
- H3. HolmesGPT GitHub (read-only/RBAC, remediation MCP, integrations) — https://github.com/HolmesGPT/holmesgpt
- H4. HolmesGPT HTTP API reference — https://github.com/HolmesGPT/holmesgpt/blob/master/docs/reference/http-api.md
- H5. HolmesGPT DeepWiki (interfaces, architecture) — https://deepwiki.com/HolmesGPT/holmesgpt
- H6. LiteLLM ⇄ HolmesGPT integration — https://docs.litellm.ai/docs/projects/HolmesGPT
- H7. Auto-diagnosing K8s alerts with HolmesGPT + CNCF tools — https://www.cncf.io/blog/2026/04/21/auto-diagnosing-kubernetes-alerts-with-holmesgpt-and-cncf-tools/
