from __future__ import annotations

import re

from agentos_agent.ingestion.document import Block, BlockKind, ParsedDocument
from agentos_agent.ingestion.parsers.base import Parser, decode_text

_BULLET = re.compile(r"^\s*([-*•]|\d+[.)])\s+")


class TextParser(Parser):
    """Plain text. Blank lines delimit paragraphs; bullets are detected."""

    name = "text"
    mime_types = ("text/plain",)
    extensions = (".txt", ".text", ".log")

    def parse(self, data: bytes, *, filename: str) -> ParsedDocument:
        text = decode_text(data).replace("\r\n", "\n").replace("\r", "\n")
        blocks: list[Block] = []
        for raw in re.split(r"\n\s*\n", text):
            chunk = raw.strip()
            if not chunk:
                continue
            # A run of bullet lines becomes one list item per line so the
            # chunker can keep related items together without merging them.
            if all(_BULLET.match(line) for line in chunk.split("\n") if line.strip()):
                for line in chunk.split("\n"):
                    if line.strip():
                        blocks.append(
                            Block(kind=BlockKind.LIST_ITEM, text=_BULLET.sub("", line).strip())
                        )
            else:
                blocks.append(Block(kind=BlockKind.PARAGRAPH, text=" ".join(chunk.split())))
        return ParsedDocument(blocks=blocks, parser=self.name)
