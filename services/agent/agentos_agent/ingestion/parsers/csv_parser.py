from __future__ import annotations

import csv
import io

from agentos_agent.ingestion.document import Block, BlockKind, ParsedDocument
from agentos_agent.ingestion.parsers.base import Parser, decode_text

#: Rows per table block. A whole spreadsheet in one chunk would blow the
#: embedding budget; a single row per chunk loses the header. Grouping rows
#: under a repeated header keeps each block independently interpretable.
ROWS_PER_BLOCK = 25


class CSVParser(Parser):
    """Delimited data, emitted as header-bearing table blocks."""

    name = "csv"
    mime_types = ("text/csv", "application/csv", "text/tab-separated-values")
    extensions = (".csv", ".tsv")

    def parse(self, data: bytes, *, filename: str) -> ParsedDocument:
        text = decode_text(data)
        sample = text[:8192]
        try:
            dialect: type[csv.Dialect] | csv.Dialect = csv.Sniffer().sniff(
                sample, delimiters=",;\t|"
            )
        except csv.Error:
            # Sniffing fails on single-column or irregular files; comma is the
            # sane default and the file is still worth indexing.
            dialect = csv.excel

        rows = [r for r in csv.reader(io.StringIO(text), dialect) if any(c.strip() for c in r)]
        if not rows:
            return ParsedDocument(blocks=[], parser=self.name)

        header, body = rows[0], rows[1:]
        header_line = " | ".join(c.strip() for c in header)
        blocks: list[Block] = [
            Block(kind=BlockKind.HEADING, text=f"Columns: {header_line}", level=1)
        ]
        if not body:
            return ParsedDocument(blocks=blocks, parser=self.name)

        for start in range(0, len(body), ROWS_PER_BLOCK):
            group = body[start : start + ROWS_PER_BLOCK]
            lines = [header_line, "-" * len(header_line)]
            lines += [" | ".join(c.strip() for c in row) for row in group]
            blocks.append(Block(kind=BlockKind.TABLE, text="\n".join(lines)))

        return ParsedDocument(
            blocks=blocks,
            parser=self.name,
            metadata={"rows": str(len(body)), "columns": str(len(header))},
        )
