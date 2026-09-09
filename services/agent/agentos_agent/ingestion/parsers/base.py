from __future__ import annotations

import os
from abc import ABC, abstractmethod

from agentos_agent.ingestion.document import ParsedDocument


class Parser(ABC):
    """Base class for format parsers."""

    #: MIME types this parser claims.
    mime_types: tuple[str, ...] = ()
    #: Lowercase extensions, including the dot.
    extensions: tuple[str, ...] = ()
    name: str = "parser"

    def handles(self, *, filename: str, mime_type: str) -> bool:
        if mime_type and mime_type.split(";")[0].strip().lower() in self.mime_types:
            return True
        return os.path.splitext(filename)[1].lower() in self.extensions

    @abstractmethod
    def parse(self, data: bytes, *, filename: str) -> ParsedDocument:
        """Parse raw bytes into a structured document."""


def decode_text(data: bytes) -> str:
    """Decode bytes to text, tolerating the encodings real uploads arrive in.

    Replacement characters are preferred over a hard failure: a mostly-readable
    document is more useful than a rejected one, and the alternative is telling
    a business user their file is invalid because of one stray byte.
    """
    for encoding in ("utf-8", "utf-8-sig", "cp1252", "latin-1"):
        try:
            return data.decode(encoding)
        except UnicodeDecodeError:
            continue
    return data.decode("utf-8", errors="replace")
