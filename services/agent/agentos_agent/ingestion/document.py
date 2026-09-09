"""Structural document model shared by every parser.

Parsers do not return flat text. They return an ordered list of typed blocks
carrying the structure the chunker needs to avoid splitting a heading away from
the content it introduces, and the locators (page, heading path) that make a
citation resolvable back to the source.
"""

from __future__ import annotations

from dataclasses import dataclass, field
from enum import StrEnum


class BlockKind(StrEnum):
    HEADING = "heading"
    PARAGRAPH = "paragraph"
    LIST_ITEM = "list_item"
    TABLE = "table"
    CODE = "code"


@dataclass(slots=True)
class Block:
    """One structural unit of a document."""

    kind: BlockKind
    text: str
    #: 1-based page number, or None when the format has no pagination.
    #: It is left None rather than guessed: a fabricated page number in a
    #: citation is worse than an absent one.
    page: int | None = None
    #: Heading depth (1 = top level). Only meaningful for HEADING blocks.
    level: int | None = None

    def __post_init__(self) -> None:
        if self.kind is BlockKind.HEADING and self.level is None:
            self.level = 1


@dataclass(slots=True)
class ParsedDocument:
    """The result of parsing one document version."""

    blocks: list[Block]
    parser: str
    page_count: int | None = None
    ocr_applied: bool = False
    metadata: dict[str, str] = field(default_factory=dict)

    @property
    def text(self) -> str:
        return "\n\n".join(b.text for b in self.blocks)

    def pages(self) -> dict[int, str]:
        """Reassemble per-page text, used to populate document_pages."""
        out: dict[int, list[str]] = {}
        for b in self.blocks:
            if b.page is not None:
                out.setdefault(b.page, []).append(b.text)
        return {p: "\n\n".join(parts) for p, parts in sorted(out.items())}


class ParseError(Exception):
    """Raised when a document cannot be parsed. Carries a user-safe message."""

    def __init__(self, message: str, *, filename: str | None = None) -> None:
        super().__init__(message)
        self.filename = filename
