"""Model Context Protocol integration.

MCP is how AgentOS takes on tools it does not ship: a workspace configures a
server, its tools are discovered at runtime and registered alongside the
built-ins, and from the agent's perspective they are ordinary tools.

Two properties matter for a multi-tenant platform. Discovery failure is
survivable — an unreachable MCP server must not prevent a mission from running
with the tools that are available. And MCP tools inherit the same registry
machinery as built-ins, so they carry a permission key, a timeout and audit
metadata rather than bypassing the controls that apply to everything else.
"""

from __future__ import annotations

import logging
from dataclasses import dataclass, field
from typing import Any, Literal

from agentos_agent.tools.registry import ToolRegistry, ToolSpec

log = logging.getLogger(__name__)

#: MCP tools are third-party code reached over a network; the default timeout
#: is tighter than for built-ins, and a server can raise it explicitly.
DEFAULT_MCP_TIMEOUT = 20.0


@dataclass(frozen=True, slots=True)
class MCPServerConfig:
    """One configured MCP server.

    Mirrors the `mcp_servers` configuration the Go control plane stores per
    workspace, so a workspace admin can add a server without a deployment.
    """

    name: str
    transport: Literal["stdio", "streamable_http", "sse"] = "streamable_http"
    url: str | None = None
    command: str | None = None
    args: list[str] = field(default_factory=list)
    env: dict[str, str] = field(default_factory=dict)
    headers: dict[str, str] = field(default_factory=dict)
    #: Permission key required for every tool from this server. Tools arriving
    #: from a third party are permissioned as a group by default.
    permission: str | None = "mcp"
    timeout_seconds: float = DEFAULT_MCP_TIMEOUT
    #: Optional allowlist. When set, only these tool names are registered,
    #: so a server adding a tool later cannot silently widen an agent's reach.
    allowed_tools: tuple[str, ...] = ()

    def to_client_config(self) -> dict[str, Any]:
        if self.transport == "stdio":
            if not self.command:
                raise ValueError(f"MCP server {self.name!r} uses stdio but has no command")
            config: dict[str, Any] = {
                "transport": "stdio",
                "command": self.command,
                "args": list(self.args),
            }
            if self.env:
                config["env"] = dict(self.env)
            return config

        if not self.url:
            raise ValueError(f"MCP server {self.name!r} has no url")
        config = {"transport": self.transport, "url": self.url}
        if self.headers:
            config["headers"] = dict(self.headers)
        return config


class MCPToolLoader:
    """Discovers MCP tools and registers them."""

    def __init__(self, servers: list[MCPServerConfig]) -> None:
        self._servers = servers

    async def load(self, registry: ToolRegistry) -> list[str]:
        """Discover and register tools, returning the names registered.

        Each server is loaded independently so one broken server does not cost
        the mission the tools from the others.
        """
        if not self._servers:
            return []

        from langchain_mcp_adapters.client import MultiServerMCPClient

        registered: list[str] = []
        for server in self._servers:
            try:
                client = MultiServerMCPClient({server.name: server.to_client_config()})
                tools = await client.get_tools(server_name=server.name)
            except Exception as exc:
                # Degrade, do not fail: the mission proceeds with fewer tools.
                log.warning("MCP server %r unavailable, skipping: %s", server.name, exc)
                continue

            for tool in tools:
                if server.allowed_tools and tool.name not in server.allowed_tools:
                    continue
                # Namespaced so two servers exposing "search" cannot collide,
                # and so the audit trail says which server ran a call.
                qualified = f"mcp__{server.name}__{tool.name}"
                tool.name = qualified
                spec = ToolSpec(
                    name=qualified,
                    description=(
                        tool.description
                        or f"Tool {tool.name} from MCP server {server.name}"
                    ),
                    permission=server.permission,
                    timeout_seconds=server.timeout_seconds,
                    audited=True,
                    network=server.transport != "stdio",
                    source=f"mcp:{server.name}",
                    tags=("mcp",),
                )
                try:
                    registry.register(spec, tool)
                except ValueError as exc:
                    log.warning("skipping MCP tool %s: %s", qualified, exc)
                    continue
                registered.append(qualified)

        log.info("registered %d MCP tools from %d servers", len(registered), len(self._servers))
        return registered


def servers_from_config(raw: list[dict[str, Any]] | None) -> list[MCPServerConfig]:
    """Build server configs from stored workspace configuration."""
    servers: list[MCPServerConfig] = []
    for entry in raw or []:
        try:
            servers.append(
                MCPServerConfig(
                    name=entry["name"],
                    transport=entry.get("transport", "streamable_http"),
                    url=entry.get("url"),
                    command=entry.get("command"),
                    args=list(entry.get("args") or []),
                    env=dict(entry.get("env") or {}),
                    headers=dict(entry.get("headers") or {}),
                    permission=entry.get("permission", "mcp"),
                    timeout_seconds=float(entry.get("timeout_seconds", DEFAULT_MCP_TIMEOUT)),
                    allowed_tools=tuple(entry.get("allowed_tools") or ()),
                )
            )
        except (KeyError, TypeError, ValueError) as exc:
            log.warning("ignoring malformed MCP server config: %s", exc)
    return servers


async def load_workspace_servers(pool, workspace_id) -> list[MCPServerConfig]:
    """Read a workspace's enabled MCP servers from the control plane's tables.

    The Go service owns writes to `mcp_servers` — authorization, validation and
    audit all live there. This is a read of the resulting configuration, scoped
    to one workspace in the WHERE clause, so a mission can never pick up another
    tenant's tool servers or their credentials.
    """
    from psycopg.rows import dict_row

    async with pool.connection() as conn:
        async with conn.cursor(row_factory=dict_row) as cur:
            await cur.execute(
                """
                SELECT id, name, transport, url, headers, allowed_tools, timeout_seconds
                FROM mcp_servers
                WHERE workspace_id = %s AND enabled
                ORDER BY name
                """,
                (workspace_id,),
            )
            rows = await cur.fetchall()

    return servers_from_config(
        [
            {
                "name": row["name"],
                "transport": row["transport"],
                "url": row["url"],
                "headers": row["headers"] or {},
                "allowed_tools": list(row["allowed_tools"] or []),
                "timeout_seconds": row["timeout_seconds"],
            }
            for row in rows
        ]
    )


async def probe_server(pool, workspace_id, server_id) -> tuple[str, str, list[dict[str, Any]]]:
    """Connect to one configured server and enumerate its tools.

    Returns (status, detail, tools). Used by the control plane's "test
    connection" action: discovery has to happen in the process that speaks MCP,
    and the result is recorded by the service that owns the configuration.
    """
    from psycopg.rows import dict_row

    async with pool.connection() as conn:
        async with conn.cursor(row_factory=dict_row) as cur:
            await cur.execute(
                """
                SELECT name, transport, url, headers, allowed_tools, timeout_seconds
                FROM mcp_servers WHERE id = %s AND workspace_id = %s
                """,
                (server_id, workspace_id),
            )
            row = await cur.fetchone()

    if row is None:
        return "not_found", "That integration does not exist in this workspace.", []

    config = servers_from_config(
        [
            {
                "name": row["name"],
                "transport": row["transport"],
                "url": row["url"],
                "headers": row["headers"] or {},
                "allowed_tools": list(row["allowed_tools"] or []),
                "timeout_seconds": row["timeout_seconds"],
            }
        ]
    )
    if not config:
        return "misconfigured", "The integration configuration is not usable.", []

    server = config[0]
    try:
        from langchain_mcp_adapters.client import MultiServerMCPClient

        client = MultiServerMCPClient({server.name: server.to_client_config()})
        tools = await client.get_tools(server_name=server.name)
    except Exception as exc:  # noqa: BLE001 - transport errors are provider-specific
        log.warning("MCP probe failed for %r: %s", server.name, exc)
        return "unreachable", f"{type(exc).__name__}: {exc}"[:300], []

    discovered = [
        {
            "name": tool.name,
            "description": (tool.description or "")[:1000],
            "input_schema": getattr(tool, "args_schema", None) and _schema_of(tool),
        }
        for tool in tools
        if not server.allowed_tools or tool.name in server.allowed_tools
    ]
    return "connected", "", discovered


def _schema_of(tool) -> dict[str, Any] | None:
    """Best-effort JSON schema for a discovered tool's arguments."""
    schema = getattr(tool, "args_schema", None)
    if schema is None:
        return None
    if isinstance(schema, dict):
        return schema
    for attribute in ("model_json_schema", "schema"):
        getter = getattr(schema, attribute, None)
        if callable(getter):
            try:
                return getter()
            except Exception:  # noqa: BLE001
                return None
    return None
