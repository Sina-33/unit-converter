"""A small, strict Markdown reader for report rendering.

This is not a general Markdown implementation and does not try to be. Report
bodies are model-authored and follow a narrow house style: headings, prose,
bullet and numbered lists, pipe tables, block quotes and fenced code. Parsing
exactly that into a typed block list means the PDF and DOCX writers share one
understanding of the document instead of each re-deriving structure from text.

Using a full Markdown-to-HTML library instead would buy nothing: neither
reportlab nor python-docx consumes HTML, so the HTML would have to be parsed
back into blocks anyway.
"""

from __future__ import annotations

import re
from dataclasses import dataclass, field
from typing import Literal

BlockKind = Literal["heading", "paragraph", "bullets", "numbers", "table", "quote", "code", "rule"]


@dataclass(slots=True)
class Block:
    kind: BlockKind
    #: Heading depth for "heading"; unused elsewhere.
    level: int = 0
    text: str = ""
    items: list[str] = field(default_factory=list)
    #: Table header cells followed by body rows.
    header: list[str] = field(default_factory=list)
    rows: list[list[str]] = field(default_factory=list)


_HEADING = re.compile(r"^(#{1,6})\s+(.*)$")
_BULLET = re.compile(r"^\s*[-*+]\s+(.*)$")
_NUMBER = re.compile(r"^\s*(\d{1,3})[.)]\s+(.*)$")
_QUOTE = re.compile(r"^>\s?(.*)$")
_RULE = re.compile(r"^\s*([-*_])(\s*\1){2,}\s*$")
_TABLE_DIVIDER = re.compile(r"^\s*\|?[\s:-]*-[\s:|-]*\|?\s*$")

#: Inline emphasis and code markers, stripped for renderers that cannot show
#: them. Links keep their label and drop the target, because a PDF footnote
#: pointing at a URL the reader cannot click adds noise, and the source
#: appendix carries the URLs.
_INLINE_PATTERNS = [
    (re.compile(r"\*\*(.+?)\*\*"), r"\1"),
    (re.compile(r"(?<!\*)\*(?!\*)(.+?)(?<!\*)\*(?!\*)"), r"\1"),
    (re.compile(r"__(.+?)__"), r"\1"),
    (re.compile(r"`(.+?)`"), r"\1"),
    (re.compile(r"\[([^\]]+)\]\(([^)]+)\)"), r"\1 (\2)"),
]


def strip_inline(text: str) -> str:
    """Remove inline Markdown markers, keeping the readable text."""
    for pattern, replacement in _INLINE_PATTERNS:
        text = pattern.sub(replacement, text)
    return text.strip()


def parse(markdown: str) -> list[Block]:
    """Parse a report body into blocks."""
    lines = markdown.replace("\r\n", "\n").replace("\r", "\n").split("\n")
    blocks: list[Block] = []
    buffer: list[str] = []

    def flush_paragraph() -> None:
        if buffer:
            blocks.append(Block(kind="paragraph", text=" ".join(buffer).strip()))
            buffer.clear()

    index = 0
    while index < len(lines):
        line = lines[index]
        stripped = line.strip()

        if not stripped:
            flush_paragraph()
            index += 1
            continue

        if stripped.startswith("```"):
            flush_paragraph()
            index += 1
            code: list[str] = []
            while index < len(lines) and not lines[index].strip().startswith("```"):
                code.append(lines[index])
                index += 1
            index += 1  # closing fence, or end of input
            blocks.append(Block(kind="code", text="\n".join(code)))
            continue

        if _RULE.match(stripped):
            flush_paragraph()
            blocks.append(Block(kind="rule"))
            index += 1
            continue

        heading = _HEADING.match(stripped)
        if heading:
            flush_paragraph()
            blocks.append(
                Block(kind="heading", level=len(heading.group(1)), text=strip_inline(heading.group(2)))
            )
            index += 1
            continue

        # A pipe table is only a table if the second line is a divider;
        # otherwise it is prose that happens to contain a pipe.
        if "|" in stripped and index + 1 < len(lines) and _TABLE_DIVIDER.match(lines[index + 1]):
            flush_paragraph()
            header = _split_row(stripped)
            index += 2
            rows: list[list[str]] = []
            while index < len(lines) and "|" in lines[index] and lines[index].strip():
                rows.append(_split_row(lines[index]))
                index += 1
            width = len(header)
            # Normalise ragged rows so every renderer can assume a rectangle.
            rows = [(row + [""] * width)[:width] for row in rows]
            blocks.append(Block(kind="table", header=header, rows=rows))
            continue

        bullet = _BULLET.match(line)
        if bullet:
            flush_paragraph()
            items = [strip_inline(bullet.group(1))]
            index += 1
            while index < len(lines):
                nxt = _BULLET.match(lines[index])
                if not nxt:
                    break
                items.append(strip_inline(nxt.group(1)))
                index += 1
            blocks.append(Block(kind="bullets", items=items))
            continue

        number = _NUMBER.match(line)
        if number:
            flush_paragraph()
            items = [strip_inline(number.group(2))]
            index += 1
            while index < len(lines):
                nxt = _NUMBER.match(lines[index])
                if not nxt:
                    break
                items.append(strip_inline(nxt.group(2)))
                index += 1
            blocks.append(Block(kind="numbers", items=items))
            continue

        quote = _QUOTE.match(stripped)
        if quote:
            flush_paragraph()
            quoted = [strip_inline(quote.group(1))]
            index += 1
            while index < len(lines):
                nxt = _QUOTE.match(lines[index].strip())
                if not nxt:
                    break
                quoted.append(strip_inline(nxt.group(1)))
                index += 1
            blocks.append(Block(kind="quote", text=" ".join(quoted).strip()))
            continue

        buffer.append(strip_inline(stripped))
        index += 1

    flush_paragraph()
    return blocks


def _split_row(line: str) -> list[str]:
    trimmed = line.strip()
    if trimmed.startswith("|"):
        trimmed = trimmed[1:]
    if trimmed.endswith("|"):
        trimmed = trimmed[:-1]
    return [strip_inline(cell.strip()) for cell in trimmed.split("|")]


def extract_tables(markdown: str) -> list[Block]:
    """Return only the tables, for CSV export."""
    return [block for block in parse(markdown) if block.kind == "table"]
