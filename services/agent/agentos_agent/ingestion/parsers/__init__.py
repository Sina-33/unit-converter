"""Format parsers.

The registry maps MIME types (and, as a fallback, file extensions) to parsers.
Adding a format means adding a module and one registry entry; nothing else in
the ingestion pipeline changes.
"""

from __future__ import annotations

from agentos_agent.ingestion.document import ParsedDocument, ParseError
from agentos_agent.ingestion.parsers.base import Parser
from agentos_agent.ingestion.parsers.csv_parser import CSVParser
from agentos_agent.ingestion.parsers.docx_parser import DOCXParser
from agentos_agent.ingestion.parsers.markdown import MarkdownParser
from agentos_agent.ingestion.parsers.pdf import PDFParser
from agentos_agent.ingestion.parsers.text import TextParser

_PARSERS: tuple[Parser, ...] = (
    PDFParser(),
    DOCXParser(),
    MarkdownParser(),
    CSVParser(),
    TextParser(),
)


def parser_for(filename: str, mime_type: str) -> Parser:
    """Select a parser, preferring the declared MIME type over the extension.

    A browser-supplied MIME type is a hint, not a guarantee, so the extension
    acts as a fallback rather than the primary signal.
    """
    for p in _PARSERS:
        if p.handles(filename=filename, mime_type=mime_type):
            return p
    raise ParseError(
        f"Unsupported file type: {mime_type or 'unknown'} ({filename})",
        filename=filename,
    )


def parse(data: bytes, *, filename: str, mime_type: str) -> ParsedDocument:
    return parser_for(filename, mime_type).parse(data, filename=filename)


def supported_extensions() -> list[str]:
    exts: list[str] = []
    for p in _PARSERS:
        exts.extend(p.extensions)
    return sorted(set(exts))


__all__ = ["ParseError", "Parser", "parse", "parser_for", "supported_extensions"]
