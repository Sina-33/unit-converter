"""Mission execution context.

Every tool call needs to know which tenant it is acting for and what that
mission is permitted to do. That context is passed through LangGraph's runtime
context rather than closed over per-mission, so one compiled agent graph serves
every mission without any risk of a tool capturing the wrong workspace.

Nothing in this object is derived from model output. The workspace, the
document scope and the permission flags come from the Go control plane, which
authorized them against the caller's membership. An agent cannot widen its own
permissions, and neither can a document it reads.
"""

from __future__ import annotations

from dataclasses import dataclass, field
from uuid import UUID


@dataclass(frozen=True, slots=True)
class MissionContext:
    """Immutable per-mission execution context."""

    mission_id: UUID
    organization_id: UUID
    workspace_id: UUID
    thread_id: str
    #: Restricts retrieval to specific documents when the user selected some.
    document_ids: tuple[UUID, ...] = ()
    #: Server-side policy from the workspace and the mission request.
    allow_external_research: bool = False
    require_approval_for_external: bool = True
    max_retrieval_rounds: int = 6
    granted_tools: frozenset[str] = field(default_factory=frozenset)

    def may_use(self, tool_name: str) -> bool:
        """Tool-level authorization.

        An empty grant set means "workspace defaults", not "everything":
        callers pass the resolved set, and unlisted tools are refused.
        """
        return tool_name in self.granted_tools

    def document_id_list(self) -> list[UUID] | None:
        return list(self.document_ids) or None


class ToolPermissionError(Exception):
    """Raised when a tool is invoked outside its granted permissions.

    Surfaced to the model as a tool error so it can adapt, rather than
    crashing the mission.
    """
