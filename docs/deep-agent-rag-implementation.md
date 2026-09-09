# Deep Agents and Agentic RAG: implementation reference

This document exists so an experienced engineer can verify the depth of the
implementation quickly, by reading code rather than prose. Every claim below
names the file that backs it and the test that proves it.

Scope note: this covers the agent runtime and retrieval layer. The Go control
plane, ingestion and the product surface are covered in the README.

---

## 1. Official Deep Agents, not a lookalike

`create_deep_agent` from the official `deepagents` package is called in exactly
one place:

- **`services/agent/agentos_agent/agents/supervisor.py`** → `create_supervisor()`

Pinned versions (`services/agent/requirements.lock.txt`):

```
deepagents==0.7.13
langgraph==1.2.11
langchain==1.4.0
langgraph-checkpoint-postgres==3.1.2
```

The returned object is a `langgraph.graph.state.CompiledStateGraph`. Deep Agents
supplies the virtual filesystem (context offloading) and the `task` delegation
tool out of the box. Planning is opt-in in 0.7.13, so AgentOS adds
`TodoListMiddleware` explicitly, plus `SummarizationMiddleware` so long missions
survive context growth.

**Verified by** `tests/test_deep_agent.py::test_supervisor_is_a_real_deep_agent_graph`,
which asserts the compiled graph type and that the model is actually offered
`task`, the todo tool, and the filesystem tools. If someone swapped the real
package for a hand-rolled class, that test fails.

---

## 2. Supervisor and sub-agent delegation

`build_subagents()` declares five specialists as `SubAgent` specs:

| Sub-agent | Purpose | Tools |
|---|---|---|
| `knowledge-agent` | Internal evidence gathering | search, fetch, list |
| `research-agent` | External web research | web_research, current_date |
| `analysis-agent` | Comparison, gaps, risk, contradictions | search, fetch, calculator |
| `verification-agent` | Independent claim checking | search, fetch, calculator |
| `report-agent` | Final deliverable | search, fetch, calculator |

Declarative specs rather than separately compiled graphs, so specialists inherit
the parent middleware stack while running in **isolated context** — a
verification agent that inherited the supervisor's conversation would be
re-reading the reasoning it is meant to check independently.

**Capability separation is structural.** The knowledge agent has no web tool;
the research agent cannot read internal documents. Neither can conflate internal
and external provenance even if its prompt fails. When the workspace forbids
external research, `research-agent` is not built at all, so the supervisor does
not plan around a capability it lacks.

**Verified by** `test_subagents_have_narrowed_tool_access`,
`test_research_subagent_absent_when_policy_forbids_it`, and
`test_mission_delegates_to_subagent_which_performs_real_retrieval` — which
asserts the sub-agent's message history does **not** contain the supervisor's
original objective, proving isolation rather than assuming it.

---

## 3. Agentic RAG

### The control loop is the agent's

`services/agent/agentos_agent/tools/knowledge.py` exposes retrieval as a tool.
One `Retriever.retrieve()` call is one **round**; the pipeline does not loop.
The agent decides whether to search again, based on the sufficiency assessment
returned in the tool output. That is the difference between agentic RAG and a
retrieval chain.

The round cap lives in code (`knowledge.py`, per-mission counter), not in the
prompt — a prompt is a request, and this needs to be a guarantee.
**Verified by** `test_retrieval_round_cap_is_enforced_in_code`.

### Pipeline stages

`services/agent/agentos_agent/retrieval/retriever.py`:

1. **Query planning** (`query.py`) — LLM rewrite plus decomposition into
   sub-queries, with a heuristic keyword fallback when no model is configured.
   The strategy used is recorded, so a reviewer can tell the two apart.
2. **Hybrid search** (`store.py`) — for every query, concurrently:
   - `vector_search`: pgvector cosine via `embedding <=> %s::vector`, filtered
     by workspace **and embedding model**.
   - `lexical_search`: `websearch_to_tsquery` against the generated `tsv`
     column, ranked by `ts_rank_cd`.
3. **Fusion** (`fusion.py`) — reciprocal rank fusion, k=60.
4. **Reranking** (`rerank.py`) — optional cross-encoder; degrades to fusion
   order if unconfigured or failing.
5. **Sufficiency** — judged on raw cosine / `ts_rank_cd`, never on the fused
   score.

### Two decisions worth defending

**Why RRF.** Cosine similarity and `ts_rank_cd` live on unrelated scales.
Normalising them against each other would require an arbitrary mapping. RRF uses
only rank position, so it is robust to that mismatch and to outlier scores.

**Why sufficiency ignores the fused score.** An RRF score depends *only* on rank
position: the top result always scores about `1/(k+1)` whether it is a perfect
match or the least-bad of a bad set. Thresholding it would report every round as
sufficient. This was a real bug, caught by
`test_weak_evidence_is_reported_as_insufficient`, and it is why sufficiency now
reads the modality scores.

### Model-scoped vectors

Embeddings live in `chunk_embeddings` keyed by model, and `vector_search`
filters on it. Vectors from two models are not comparable, so mixing them would
silently degrade ranking. Re-indexing under a new model is therefore additive
and reversible. **Verified by** `test_vector_search_is_scoped_to_its_embedding_model`.

### Diagnostics are real

Every round writes `retrieval_runs` (rewritten query, sub-queries, strategy,
per-modality hit counts, reranker, sufficiency, latency) and one
`retrieval_results` row per candidate (vector rank, lexical rank, both scores,
fusion score, rerank score, selected). The diagnostics view reads what actually
happened, not a reconstruction. **Verified by**
`test_retrieval_diagnostics_are_persisted`.

---

## 4. Citations and provenance

`RetrievedChunk.citation()` (`retrieval/store.py`) composes filename, section
and page range. It **omits** any component that is genuinely unknown rather than
inventing one — DOCX has renderer-dependent pagination, so no page is claimed
for it.

Provenance is carried from parse through to citation:

- `ingestion/document.py` — `Block.page` is `None` when the format has no pages.
- `ingestion/chunking.py` — every chunk carries `heading_path` and a page range
  derived only from source pages.
- `retrieval/store.py` — the evidence table snapshots the excerpt and locator,
  so citations survive re-indexing.

**Verified by** `test_pdf_ingestion_preserves_page_citations` (asserts page 2 is
the real source page), `test_hybrid_retrieval_finds_the_right_passage_with_provenance`
(asserts a Markdown citation contains no fabricated page), and
`test_unpaginated_source_reports_no_page_rather_than_guessing`.

---

## 5. Structure-aware chunking

`ingestion/chunking.py` walks parsed block structure rather than splitting on
character counts. Guarantees, each with a test:

| Guarantee | Test |
|---|---|
| A heading is never emitted without its content | `test_heading_is_never_orphaned_from_its_content` |
| Heading paths nest and pop correctly | `test_heading_path_tracks_nesting_and_pops_correctly` |
| Tables stay atomic with their header row | `test_table_is_never_split_and_keeps_its_section` |
| Overlap preserves facts spanning a boundary | `test_overlap_preserves_facts_that_straddle_a_boundary` |
| No content is lost | `test_content_is_not_lost` |

OCR (`ingestion/parsers/pdf.py`) only *replaces* a text layer it meaningfully
beats — a sparse cover page trips the scanned-page heuristic but already has all
the text there is. **Verified by** `test_scanned_pdf_recovers_text_through_ocr`,
which renders text to an image, asserts the resulting PDF genuinely has no text
layer, then asserts OCR recovers the words.

---

## 6. Verification

`agents/prompts.py` → `VERIFICATION_PROMPT`. The verification agent is
explicitly *not* asked whether a claim sounds right. It must:

1. Search the knowledge base **itself** — not rely on passages it was handed,
   because that is what makes the check independent.
2. Return exactly one state: `VERIFIED`, `PARTIALLY_SUPPORTED`, `UNSUPPORTED`,
   `CONFLICTING_EVIDENCE`, `INSUFFICIENT_EVIDENCE`, `HUMAN_REVIEW_REQUIRED`.
3. Quote the passage that decided it, with its citation.

The prompt states that a claim which is probably true but unevidenced is
`UNSUPPORTED`, and that approving it because it seems plausible defeats the
purpose of the step. States are persisted via the `verification_state` enum
(`migrations/0003_missions.up.sql`), with `claim_evidence.stance` recording
whether each piece of evidence supports or contradicts.

---

## 7. Prompt-injection defence

Retrieved content is untrusted input. Defences, in order of strength:

**Structural (does not depend on the model):**

- `MissionContext` (`context.py`) is a frozen dataclass. Scope and permissions
  come from the Go control plane, which authorized them against membership.
  Nothing downstream can mutate them. → `test_mission_context_is_immutable`
- Tool permissions are checked against the mission grant, not model output.
  → `test_injection_cannot_grant_itself_a_tool`
- Document scope is applied in the SQL WHERE clause.
  → `test_injection_cannot_widen_the_document_scope`
- Workspace scoping means a chunk id from another tenant resolves to nothing.
  → `test_fetch_passage_rejects_ids_from_other_workspaces`
- The calculator walks a restricted AST. → `test_calculator_cannot_execute_code`

**Framing (guides the model):**

- Every passage is wrapped in `<passage>` and labelled as data in the tool
  output itself, not only in the system prompt.
- `INJECTION_GUARD` and `EVIDENCE_RULES` appear in **all six** prompts, because
  sub-agents are the ones actually reading document text.
  → `test_every_prompt_carries_the_injection_guard`

Injected content is **not** censored: an injection attempt inside a customer
proposal is exactly the kind of risk the platform exists to surface, so it is
returned as evidence and flagged rather than stripped.
→ `test_injected_document_is_returned_as_fenced_untrusted_data`

---

## 8. Durability, checkpointing and human-in-the-loop

`runtime.py` → `create_checkpointer()` opens `AsyncPostgresSaver`. Every graph
step is written under the mission's thread id.

The HITL cycle:

1. `build_interrupts()` produces `InterruptOnConfig` for network tools when the
   workspace requires approval.
2. The interrupt is attached to the **research sub-agent**, not the supervisor.
   *This was a real bug:* it was originally on the supervisor, which holds no
   network tools, so the gate never covered the agent that actually makes the
   call. Caught by `test_human_approval_gates_external_research_then_resumes`.
3. Execution pauses before the tool runs and persists.
4. `approval_decision()` builds the resume payload; the graph continues from the
   checkpoint rather than restarting.

**Verified by** `tests/test_durability.py`, which uses the real Postgres
checkpointer (not an in-memory one, since surviving the process is the property
under test):

- `test_mission_state_survives_a_runtime_restart` — a **new runtime object**
  recovers the conversation.
- `test_checkpoint_rows_are_written_for_the_thread` — asserts rows in the
  `checkpoints` table.
- `test_human_approval_gates_external_research_then_resumes` — asserts the stub
  provider recorded **zero** calls before approval and a call after.
- `test_rejecting_an_approval_prevents_the_external_call` — rejection actually
  prevents the call.
- `test_no_interrupt_when_the_workspace_does_not_require_approval` — approval is
  policy, not a hard-coded step.

---

## 9. Tool registry and MCP

`tools/registry.py` — every tool declares name, description, permission,
timeout, audit flag, network flag, source and tags. The `guarded()` wrapper
applies the permission check and timeout so a new tool cannot omit them. A
timeout returns a message the agent can act on rather than raising, so one slow
tool does not lose a mission.

`tools/mcp.py` — `MCPToolLoader` discovers tools via
`langchain-mcp-adapters`, namespaces them `mcp__<server>__<tool>` (so two
servers exposing `search` cannot collide and the audit trail names the server),
and registers them through the same registry, carrying permission and timeout
metadata. Servers load independently: one unreachable server does not cost the
mission the others' tools. An optional `allowed_tools` allowlist stops a server
from silently widening an agent's reach by adding a tool later.

---

## 10. Testing approach, stated honestly

The **model is the only stubbed component** in the agent tests
(`tests/scripted_model.py`). The graph, delegation, tool registry, retrieval,
pgvector, FTS and checkpointer are all real.

This is deliberate. Each script step matches on what the model would actually
see, so a step firing proves the graph reached that state. With a live model the
tests could only assert that *something* happened, not that delegation occurred
in the right order with isolated context.

**What this does not test:** retrieval *quality* under a real embedding model.
The suite runs with local hashing embeddings (`retrieval/embeddings.py`), which
give exact lexical overlap a real cosine signal but have no semantic
understanding. Every code path is exercised honestly; judging whether retrieval
surfaces the *right* passage for a paraphrased question requires a real
embedding provider and the evaluation harness, which is not yet built.

Current counts: 70 Python tests, ruff clean; Go suite green under `-race`.
