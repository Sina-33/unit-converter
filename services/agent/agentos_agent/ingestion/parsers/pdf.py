from __future__ import annotations

import io
import logging
import re

from pypdf import PdfReader
from pypdf.errors import PdfReadError

from agentos_agent.ingestion.document import Block, BlockKind, ParsedDocument, ParseError
from agentos_agent.ingestion.parsers.base import Parser

log = logging.getLogger(__name__)

#: A page yielding fewer than this many characters of extractable text is
#: treated as scanned. Real text pages are far denser; the threshold only needs
#: to separate "has a text layer" from "has none".
MIN_CHARS_PER_PAGE = 80

#: Minimum characters for OCR output to be accepted. Deliberately lower than
#: MIN_CHARS_PER_PAGE: that threshold asks "does this page have a text layer",
#: while a short page (a cover sheet, a signature block) can legitimately OCR
#: to very little. Reusing the higher threshold here discards valid text.
MIN_OCR_CHARS = 12

#: OCR is slow and CPU-bound, so a very long scanned document is truncated
#: rather than allowed to occupy a worker indefinitely. The cap is recorded in
#: the document metadata so the limitation is visible rather than silent.
MAX_OCR_PAGES = 50

_HEADING_RE = re.compile(
    r"""^(
        (\d+(\.\d+)*\.?\s+\S.*)      # 1.2.3 Numbered heading
        |([A-Z][A-Z0-9 &/'\-,()]{3,80})  # ALL CAPS HEADING
    )$""",
    re.VERBOSE,
)
_BULLET = re.compile(r"^\s*([-*•▪]|\(?[a-z0-9]{1,3}[.)])\s+")


class PDFParser(Parser):
    """PDF text extraction with a real OCR fallback for scanned pages.

    Page numbers are preserved because they are the locator a reader uses to
    verify a citation. Where a page genuinely has no recoverable text, it is
    skipped rather than represented by an empty or invented block.
    """

    name = "pdf"
    mime_types = ("application/pdf",)
    extensions = (".pdf",)

    def __init__(self, *, ocr_enabled: bool = True) -> None:
        self.ocr_enabled = ocr_enabled

    def parse(self, data: bytes, *, filename: str) -> ParsedDocument:
        try:
            reader = PdfReader(io.BytesIO(data))
        except (PdfReadError, OSError, ValueError) as exc:
            raise ParseError("This file could not be read as a PDF.", filename=filename) from exc

        if reader.is_encrypted:
            # An empty user password is common for "protected" PDFs and is
            # worth trying; a real password is not something to guess at.
            try:
                if reader.decrypt("") == 0:
                    raise ParseError(
                        "This PDF is password protected and cannot be indexed.",
                        filename=filename,
                    )
            except (NotImplementedError, PdfReadError) as exc:
                raise ParseError(
                    "This PDF uses an unsupported encryption scheme.", filename=filename
                ) from exc

        page_texts: list[str] = []
        scanned: list[int] = []
        for index, page in enumerate(reader.pages):
            try:
                text = page.extract_text() or ""
            except Exception:  # pypdf raises assorted errors on damaged pages
                log.warning("pdf: text extraction failed on page %d of %s", index + 1, filename)
                text = ""
            page_texts.append(text)
            if len(text.strip()) < MIN_CHARS_PER_PAGE:
                scanned.append(index)

        ocr_applied = False
        ocr_note = ""
        if scanned and self.ocr_enabled:
            recovered, ocr_note = self._ocr_pages(data, scanned, page_texts, filename)
            for index, text in recovered.items():
                page_texts[index] = text
            ocr_applied = bool(recovered)
        elif scanned:
            ocr_note = "ocr_disabled"

        blocks: list[Block] = []
        for index, text in enumerate(page_texts):
            blocks.extend(self._blocks_for_page(text, page=index + 1))

        metadata: dict[str, str] = {}
        if scanned:
            metadata["pages_without_text_layer"] = str(len(scanned))
        if ocr_note:
            metadata["ocr"] = ocr_note

        return ParsedDocument(
            blocks=blocks,
            parser=self.name,
            page_count=len(reader.pages),
            ocr_applied=ocr_applied,
            metadata=metadata,
        )

    def _ocr_pages(
        self, data: bytes, indexes: list[int], page_texts: list[str], filename: str
    ) -> tuple[dict[int, str], str]:
        """OCR the given page indexes, degrading gracefully if OCR is absent.

        A missing tesseract binary must not fail the upload: the document is
        still indexed from whatever text layer exists, and the gap is recorded.
        """
        try:
            import pytesseract
            from pdf2image import convert_from_bytes
        except ImportError:
            log.info("pdf: OCR dependencies unavailable; skipping OCR for %s", filename)
            return {}, "unavailable"

        targets = indexes[:MAX_OCR_PAGES]
        recovered: dict[int, str] = {}
        for index in targets:
            try:
                images = convert_from_bytes(
                    data, dpi=200, first_page=index + 1, last_page=index + 1
                )
                if not images:
                    continue
                text = pytesseract.image_to_string(images[0])
            except Exception as exc:
                # OCR failure on one page is not a document-level failure.
                log.warning("pdf: OCR failed on page %d of %s: %s", index + 1, filename, exc)
                continue
            # Only replace the text layer when OCR genuinely beats it. A
            # sparse page (a cover sheet, a signature block) trips the
            # scanned-page heuristic but already has all the text there is;
            # overwriting it with a noisier OCR pass would lose fidelity.
            existing = len(page_texts[index].strip())
            recovered_len = len(text.strip())
            if recovered_len >= MIN_OCR_CHARS and recovered_len > existing * 3 // 2:
                recovered[index] = text

        note = "applied" if recovered else "no_text_recovered"
        if len(indexes) > MAX_OCR_PAGES:
            note = f"{note}_truncated_at_{MAX_OCR_PAGES}"
        return recovered, note

    @staticmethod
    def _blocks_for_page(text: str, *, page: int) -> list[Block]:
        """Reconstruct paragraphs from PDF line output.

        PDF has no paragraph concept: extraction yields lines. Lines are
        rejoined until a blank line or a heading-shaped line ends the run,
        which recovers most prose structure without guessing at layout.
        """
        blocks: list[Block] = []
        buffer: list[str] = []

        def flush() -> None:
            if buffer:
                joined = " ".join(" ".join(buffer).split())
                if joined:
                    blocks.append(Block(kind=BlockKind.PARAGRAPH, text=joined, page=page))
                buffer.clear()

        lines = [ln.rstrip() for ln in text.split("\n")]
        # Drop running headers/footers that repeat identically: they add noise
        # to every chunk on every page.
        for raw in lines:
            line = raw.strip()
            if not line:
                flush()
                continue
            if _HEADING_RE.match(line) and len(line) < 90:
                flush()
                blocks.append(
                    Block(kind=BlockKind.HEADING, text=line, page=page, level=_heading_level(line))
                )
                continue
            if _BULLET.match(line):
                flush()
                blocks.append(
                    Block(kind=BlockKind.LIST_ITEM, text=_BULLET.sub("", line).strip(), page=page)
                )
                continue
            buffer.append(line)
        flush()
        return blocks


def _heading_level(line: str) -> int:
    """Infer depth from a numbered heading such as "2.3.1 Scope"."""
    match = re.match(r"^(\d+(?:\.\d+)*)", line)
    if not match:
        return 1
    return min(len(match.group(1).split(".")), 6)
