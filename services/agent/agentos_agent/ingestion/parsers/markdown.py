from __future__ import annotations

import re

from agentos_agent.ingestion.document import Block, BlockKind, ParsedDocument
from agentos_agent.ingestion.parsers.base import Parser, decode_text

_ATX = re.compile(r"^(#{1,6})\s+(.*)$")
_SETEXT = re.compile(r"^(=+|-+)\s*$")
_BULLET = re.compile(r"^\s*([-*+]|\d+[.)])\s+")
_FENCE = re.compile(r"^\s*(```|~~~)")
_TABLE_ROW = re.compile(r"^\s*\|.*\|\s*$")


class MarkdownParser(Parser):
    """Markdown, preserving heading levels, lists, tables and code fences.

    Headings matter more than the prose here: they become the heading path on
    every chunk, which is what lets a citation say which section it came from.
    """

    name = "markdown"
    mime_types = ("text/markdown", "text/x-markdown")
    extensions = (".md", ".markdown", ".mdown")

    def parse(self, data: bytes, *, filename: str) -> ParsedDocument:
        lines = decode_text(data).replace("\r\n", "\n").replace("\r", "\n").split("\n")
        blocks: list[Block] = []
        paragraph: list[str] = []
        table: list[str] = []

        def flush_paragraph() -> None:
            if paragraph:
                blocks.append(
                    Block(kind=BlockKind.PARAGRAPH, text=" ".join(" ".join(paragraph).split()))
                )
                paragraph.clear()

        def flush_table() -> None:
            if table:
                # Tables are kept whole: splitting one from its header row
                # produces rows that cannot be interpreted in isolation.
                blocks.append(Block(kind=BlockKind.TABLE, text="\n".join(table)))
                table.clear()

        i = 0
        while i < len(lines):
            line = lines[i]

            if _FENCE.match(line):
                flush_paragraph()
                flush_table()
                fence = _FENCE.match(line).group(1)
                body: list[str] = []
                i += 1
                while i < len(lines) and not lines[i].lstrip().startswith(fence):
                    body.append(lines[i])
                    i += 1
                blocks.append(Block(kind=BlockKind.CODE, text="\n".join(body)))
                i += 1
                continue

            if _TABLE_ROW.match(line):
                flush_paragraph()
                table.append(line.strip())
                i += 1
                continue
            flush_table()

            if atx := _ATX.match(line):
                flush_paragraph()
                blocks.append(
                    Block(
                        kind=BlockKind.HEADING,
                        text=atx.group(2).strip().rstrip("#").strip(),
                        level=len(atx.group(1)),
                    )
                )
                i += 1
                continue

            # Setext heading: the underline applies to the line above it.
            if (
                _SETEXT.match(line)
                and paragraph
                and len(paragraph) == 1
                and paragraph[0].strip()
            ):
                text = paragraph.pop().strip()
                blocks.append(
                    Block(
                        kind=BlockKind.HEADING,
                        text=text,
                        level=1 if line.strip().startswith("=") else 2,
                    )
                )
                i += 1
                continue

            if _BULLET.match(line):
                flush_paragraph()
                blocks.append(
                    Block(kind=BlockKind.LIST_ITEM, text=_BULLET.sub("", line).strip())
                )
                i += 1
                continue

            if not line.strip():
                flush_paragraph()
            else:
                paragraph.append(line.strip())
            i += 1

        flush_paragraph()
        flush_table()
        return ParsedDocument(blocks=blocks, parser=self.name)
