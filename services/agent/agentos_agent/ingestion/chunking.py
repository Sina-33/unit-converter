"""Structure-aware chunking.

Fixed-size splitting is what makes naive RAG retrieve unusable fragments: a
heading separated from its clause, a table row without its header, a sentence
cut mid-clause. This chunker walks the parsed block structure instead, and
falls back to sentence-aware splitting only inside a single oversized block.

Guarantees:
  * A heading is never emitted without the content beneath it.
  * A table block is never split away from its header row.
  * Every chunk carries its heading path and page range, so a citation can name
    the section and page it came from.
  * Overlap is applied between prose chunks only, since repeating a table
    header into unrelated rows would corrupt the data.
"""

from __future__ import annotations

import re
from dataclasses import dataclass, field

from agentos_agent.ingestion.document import Block, BlockKind, ParsedDocument


@dataclass(frozen=True, slots=True)
class ChunkingConfig:
    """Chunk sizing, in tokens.

    The defaults target 800-1200 tokens with ~120 tokens of overlap: large
    enough that a chunk answers a question on its own, small enough that
    several fit in a sub-agent's context alongside the task.
    """

    target_tokens: int = 1000
    max_tokens: int = 1200
    min_tokens: int = 120
    overlap_tokens: int = 120

    def __post_init__(self) -> None:
        if not 0 < self.target_tokens <= self.max_tokens:
            raise ValueError("target_tokens must be positive and <= max_tokens")
        if self.overlap_tokens >= self.target_tokens:
            raise ValueError("overlap_tokens must be smaller than target_tokens")


@dataclass(slots=True)
class Chunk:
    """One indexable unit, with everything needed to cite it."""

    index: int
    content: str
    token_count: int
    heading_path: list[str] = field(default_factory=list)
    page_start: int | None = None
    page_end: int | None = None
    kind: str = "prose"

    @property
    def section(self) -> str | None:
        return self.heading_path[-1] if self.heading_path else None


#: Token estimation without a model-specific tokenizer. Chunk sizing only needs
#: to be consistent and roughly right; the true count is recorded at embedding
#: time by the provider that actually tokenizes.
_WORD_RE = re.compile(r"\S+")


def estimate_tokens(text: str) -> int:
    """Approximate token count.

    English text runs about 1.3 tokens per whitespace word for common prose and
    higher for punctuation-dense or tabular text, so the word count is scaled
    and a character-based floor guards against long unbroken strings.
    """
    words = len(_WORD_RE.findall(text))
    return max(words * 4 // 3, len(text) // 6)


_SENTENCE_RE = re.compile(r"(?<=[.!?])\s+(?=[A-Z(\"'\[])")


def _split_sentences(text: str) -> list[str]:
    parts = [p.strip() for p in _SENTENCE_RE.split(text) if p.strip()]
    return parts or ([text] if text.strip() else [])


class Chunker:
    """Groups parsed blocks into chunks that respect document structure."""

    def __init__(self, config: ChunkingConfig | None = None) -> None:
        self.config = config or ChunkingConfig()

    def chunk(self, document: ParsedDocument) -> list[Chunk]:
        chunks: list[Chunk] = []
        heading_path: list[str] = []
        # Pending headings are held back until content arrives beneath them, so
        # a heading is always emitted with the text it introduces.
        pending_headings: list[Block] = []
        buffer: list[Block] = []

        def buffer_tokens() -> int:
            return estimate_tokens(_render(pending_headings + buffer))

        def flush(*, carry_overlap: bool = True) -> None:
            nonlocal buffer, pending_headings
            if not buffer:
                return
            blocks = pending_headings + buffer
            chunks.extend(
                self._emit(blocks, heading_path=list(heading_path), start_index=len(chunks))
            )
            tail = self._overlap_blocks(buffer) if carry_overlap else []
            buffer = list(tail)
            pending_headings = []

        for block in document.blocks:
            if block.kind is BlockKind.HEADING:
                # A new heading closes the section above it.
                flush(carry_overlap=False)
                level = block.level or 1
                del heading_path[level - 1 :]
                heading_path.append(block.text)
                pending_headings = [block]
                continue

            if block.kind is BlockKind.TABLE:
                # Tables are atomic. Emit whatever prose is buffered, then the
                # table on its own so its header stays attached to its rows.
                flush(carry_overlap=False)
                table_blocks = [*pending_headings, block]
                chunks.extend(
                    self._emit(
                        table_blocks,
                        heading_path=list(heading_path),
                        start_index=len(chunks),
                        kind="table",
                    )
                )
                pending_headings = []
                continue

            block_tokens = estimate_tokens(block.text)
            if block_tokens > self.config.max_tokens:
                flush(carry_overlap=False)
                for piece in self._split_oversized(block):
                    chunks.extend(
                        self._emit(
                            [*pending_headings, piece],
                            heading_path=list(heading_path),
                            start_index=len(chunks),
                        )
                    )
                pending_headings = []
                continue

            buffer.append(block)
            if buffer_tokens() >= self.config.target_tokens:
                flush()

        flush(carry_overlap=False)
        return self._merge_undersized(chunks)

    def _emit(
        self,
        blocks: list[Block],
        *,
        heading_path: list[str],
        start_index: int,
        kind: str = "prose",
    ) -> list[Chunk]:
        text = _render(blocks)
        if not text.strip():
            return []
        pages = [b.page for b in blocks if b.page is not None]
        return [
            Chunk(
                index=start_index,
                content=text,
                token_count=estimate_tokens(text),
                heading_path=heading_path,
                page_start=min(pages) if pages else None,
                page_end=max(pages) if pages else None,
                kind=kind,
            )
        ]

    def _overlap_blocks(self, blocks: list[Block]) -> list[Block]:
        """Take trailing blocks worth roughly overlap_tokens.

        Overlap is what stops a fact that straddles a boundary from being
        unretrievable from either side.
        """
        if self.config.overlap_tokens <= 0:
            return []
        out: list[Block] = []
        total = 0
        for block in reversed(blocks):
            if block.kind is BlockKind.TABLE:
                break
            tokens = estimate_tokens(block.text)
            if total + tokens > self.config.overlap_tokens and out:
                break
            out.insert(0, block)
            total += tokens
        return out

    def _split_oversized(self, block: Block) -> list[Block]:
        """Split a single over-long block on sentence boundaries."""
        sentences = _split_sentences(block.text)
        pieces: list[Block] = []
        current: list[str] = []
        current_tokens = 0

        for sentence in sentences:
            tokens = estimate_tokens(sentence)
            if current and current_tokens + tokens > self.config.target_tokens:
                pieces.append(Block(kind=block.kind, text=" ".join(current), page=block.page))
                # Carry the last sentence forward so the boundary overlaps.
                if self.config.overlap_tokens > 0 and current:
                    tail = current[-1]
                    current, current_tokens = [tail], estimate_tokens(tail)
                else:
                    current, current_tokens = [], 0
            if tokens > self.config.max_tokens:
                # A single sentence longer than a whole chunk (minified data,
                # an unbroken token stream) is cut on a word boundary.
                for hard_piece in _hard_split(sentence, self.config.max_tokens):
                    pieces.append(Block(kind=block.kind, text=hard_piece, page=block.page))
                continue
            current.append(sentence)
            current_tokens += tokens

        if current:
            pieces.append(Block(kind=block.kind, text=" ".join(current), page=block.page))
        return pieces

    def _merge_undersized(self, chunks: list[Chunk]) -> list[Chunk]:
        """Fold a too-small trailing chunk into its predecessor.

        A stub chunk ("Appendix A") retrieves poorly and pollutes ranking, but
        only merge within the same section so provenance stays accurate.
        """
        merged: list[Chunk] = []
        for chunk in chunks:
            if (
                merged
                and chunk.token_count < self.config.min_tokens
                and chunk.kind == "prose"
                and merged[-1].kind == "prose"
                and merged[-1].heading_path == chunk.heading_path
                and merged[-1].token_count + chunk.token_count <= self.config.max_tokens
            ):
                previous = merged[-1]
                content = f"{previous.content}\n\n{chunk.content}"
                merged[-1] = Chunk(
                    index=previous.index,
                    content=content,
                    token_count=estimate_tokens(content),
                    heading_path=previous.heading_path,
                    page_start=_min_opt(previous.page_start, chunk.page_start),
                    page_end=_max_opt(previous.page_end, chunk.page_end),
                    kind=previous.kind,
                )
                continue
            merged.append(chunk)

        # Renumber so chunk_index is contiguous, which the unique constraint on
        # (document_version_id, chunk_index) relies on.
        for position, chunk in enumerate(merged):
            chunk.index = position
        return merged


def _render(blocks: list[Block]) -> str:
    lines: list[str] = []
    for block in blocks:
        if block.kind is BlockKind.HEADING:
            lines.append(f"{'#' * (block.level or 1)} {block.text}")
        elif block.kind is BlockKind.LIST_ITEM:
            lines.append(f"- {block.text}")
        else:
            lines.append(block.text)
    return "\n\n".join(lines).strip()


def _hard_split(text: str, max_tokens: int) -> list[str]:
    words = text.split()
    if not words:
        return []
    per_piece = max(1, max_tokens * 3 // 4)
    return [" ".join(words[i : i + per_piece]) for i in range(0, len(words), per_piece)]


def _min_opt(a: int | None, b: int | None) -> int | None:
    values = [v for v in (a, b) if v is not None]
    return min(values) if values else None


def _max_opt(a: int | None, b: int | None) -> int | None:
    values = [v for v in (a, b) if v is not None]
    return max(values) if values else None
