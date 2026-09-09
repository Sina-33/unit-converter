from __future__ import annotations

import io

import docx
from docx.document import Document as DocxDocument
from docx.oxml.ns import qn
from docx.table import Table
from docx.text.paragraph import Paragraph

from agentos_agent.ingestion.document import Block, BlockKind, ParsedDocument, ParseError
from agentos_agent.ingestion.parsers.base import Parser


class DOCXParser(Parser):
    """Word documents, preserving heading levels, lists and tables.

    Body elements are walked in document order rather than reading paragraphs
    and tables separately, so a table stays where it belongs relative to the
    heading that introduces it.
    """

    name = "docx"
    mime_types = (
        "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
    )
    extensions = (".docx",)

    def parse(self, data: bytes, *, filename: str) -> ParsedDocument:
        try:
            document = docx.Document(io.BytesIO(data))
        except Exception as exc:  # python-docx raises a variety of types
            raise ParseError(
                "This file could not be read as a Word document.", filename=filename
            ) from exc

        blocks: list[Block] = []
        for element in self._iter_body(document):
            if isinstance(element, Paragraph):
                block = self._paragraph_block(element)
                if block is not None:
                    blocks.append(block)
            elif isinstance(element, Table):
                rendered = self._render_table(element)
                if rendered:
                    blocks.append(Block(kind=BlockKind.TABLE, text=rendered))

        # DOCX has no fixed pagination: page breaks depend on the renderer, so
        # no page numbers are recorded rather than inventing them.
        return ParsedDocument(blocks=blocks, parser=self.name)

    @staticmethod
    def _iter_body(document: DocxDocument):
        body = document.element.body
        for child in body.iterchildren():
            if child.tag == qn("w:p"):
                yield Paragraph(child, document)
            elif child.tag == qn("w:tbl"):
                yield Table(child, document)

    @staticmethod
    def _paragraph_block(p: Paragraph) -> Block | None:
        text = p.text.strip()
        if not text:
            return None
        style = (p.style.name or "").lower() if p.style is not None else ""
        if style.startswith("heading"):
            tail = style.replace("heading", "").strip()
            level = int(tail) if tail.isdigit() else 1
            return Block(kind=BlockKind.HEADING, text=text, level=level)
        if style.startswith("title"):
            return Block(kind=BlockKind.HEADING, text=text, level=1)
        if "list" in style:
            return Block(kind=BlockKind.LIST_ITEM, text=text)
        return Block(kind=BlockKind.PARAGRAPH, text=text)

    @staticmethod
    def _render_table(table: Table) -> str:
        lines: list[str] = []
        for row in table.rows:
            cells = [c.text.strip().replace("\n", " ") for c in row.cells]
            if any(cells):
                lines.append(" | ".join(cells))
        return "\n".join(lines)
