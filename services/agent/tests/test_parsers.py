"""Parser tests, including real OCR on a genuinely scanned PDF."""

from __future__ import annotations

import io
import shutil

import pytest

from agentos_agent.ingestion.document import BlockKind, ParseError
from agentos_agent.ingestion.parsers import parse, parser_for, supported_extensions


def test_supported_formats_cover_the_documented_set():
    exts = set(supported_extensions())
    for required in (".pdf", ".docx", ".txt", ".md", ".csv"):
        assert required in exts


def test_parser_selection_prefers_mime_then_extension():
    assert parser_for("report.bin", "application/pdf").name == "pdf"
    assert parser_for("report.pdf", "").name == "pdf"
    # A wrong-but-plausible browser MIME type must not defeat selection.
    assert parser_for("notes.md", "application/octet-stream").name == "markdown"


def test_unsupported_format_raises_user_safe_error():
    with pytest.raises(ParseError) as exc:
        parse(b"\x00\x01", filename="archive.zip", mime_type="application/zip")
    assert "Unsupported file type" in str(exc.value)


def test_markdown_preserves_heading_hierarchy_and_tables():
    doc = parse(
        b"""# Security Policy

Northstar encrypts data at rest.

## Access Control

- MFA is mandatory
- Reviews run quarterly

| Control | Frequency |
|---|---|
| Access review | Quarterly |
""",
        filename="policy.md",
        mime_type="text/markdown",
    )
    headings = [(b.text, b.level) for b in doc.blocks if b.kind is BlockKind.HEADING]
    assert headings == [("Security Policy", 1), ("Access Control", 2)]

    lists = [b.text for b in doc.blocks if b.kind is BlockKind.LIST_ITEM]
    assert lists == ["MFA is mandatory", "Reviews run quarterly"]

    tables = [b for b in doc.blocks if b.kind is BlockKind.TABLE]
    assert len(tables) == 1
    # The header row must stay with its data or the rows become meaningless.
    assert "Control" in tables[0].text and "Quarterly" in tables[0].text


def test_markdown_code_fence_is_not_parsed_as_content():
    doc = parse(
        b"# T\n\n```\n# not a heading\n- not a list\n```\n\nAfter.\n",
        filename="a.md",
        mime_type="text/markdown",
    )
    kinds = [b.kind for b in doc.blocks]
    assert BlockKind.CODE in kinds
    assert [b.text for b in doc.blocks if b.kind is BlockKind.HEADING] == ["T"]


def test_csv_repeats_header_in_every_block():
    rows = "name,tier,uptime\n" + "".join(f"cust{i},enterprise,99.9\n" for i in range(60))
    doc = parse(rows.encode(), filename="customers.csv", mime_type="text/csv")
    tables = [b for b in doc.blocks if b.kind is BlockKind.TABLE]
    assert len(tables) == 3  # 60 rows at 25 per block
    for block in tables:
        assert block.text.startswith("name | tier | uptime")
    assert doc.metadata["rows"] == "60"


def test_csv_without_sniffable_dialect_still_parses():
    doc = parse(b"single_column\nvalue one\nvalue two\n", filename="x.csv", mime_type="text/csv")
    assert any(b.kind is BlockKind.TABLE for b in doc.blocks)


def test_text_decoding_survives_non_utf8_bytes():
    # cp1252 smart quotes are extremely common in business documents.
    doc = parse("Don’t split this.".encode("cp1252"), filename="a.txt", mime_type="text/plain")
    assert "split this" in doc.text


def _text_pdf(pages: list[str]) -> bytes:
    from reportlab.lib.pagesizes import LETTER
    from reportlab.pdfgen import canvas

    buffer = io.BytesIO()
    pdf = canvas.Canvas(buffer, pagesize=LETTER)
    for page in pages:
        y = 720
        for line in page.split("\n"):
            pdf.drawString(72, y, line)
            y -= 16
        pdf.showPage()
    pdf.save()
    return buffer.getvalue()


def test_pdf_preserves_page_numbers():
    data = _text_pdf(
        [
            "SERVICE LEVEL AGREEMENT\nNorthstar guarantees 99.9 percent uptime.",
            "2. SUPPORT\nCritical incidents receive a one hour response.",
        ]
    )
    doc = parse(data, filename="sla.pdf", mime_type="application/pdf")

    assert doc.page_count == 2
    assert doc.ocr_applied is False
    pages = {b.page for b in doc.blocks}
    assert pages == {1, 2}
    # A page number must be attributable, not guessed.
    uptime = [b for b in doc.blocks if "99.9" in b.text]
    assert uptime and uptime[0].page == 1

    headings = [b.text for b in doc.blocks if b.kind is BlockKind.HEADING]
    assert "SERVICE LEVEL AGREEMENT" in headings


def _scanned_pdf(text: str) -> bytes:
    """Render text to an image, then wrap it in a PDF: no text layer at all."""
    from PIL import Image, ImageDraw, ImageFont

    image = Image.new("RGB", (1700, 600), "white")
    draw = ImageDraw.Draw(image)
    try:
        font = ImageFont.truetype("/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf", 48)
    except OSError:  # pragma: no cover - depends on host fonts
        font = ImageFont.load_default()
    draw.text((60, 120), text, fill="black", font=font)
    buffer = io.BytesIO()
    image.save(buffer, format="PDF")
    return buffer.getvalue()


@pytest.mark.skipif(shutil.which("tesseract") is None, reason="tesseract not installed")
def test_scanned_pdf_recovers_text_through_ocr():
    data = _scanned_pdf("Northstar uptime commitment")

    # Establish the premise: this PDF really has no extractable text layer.
    from pypdf import PdfReader

    assert len((PdfReader(io.BytesIO(data)).pages[0].extract_text() or "").strip()) < 20

    doc = parse(data, filename="scan.pdf", mime_type="application/pdf")
    assert doc.ocr_applied is True
    assert doc.metadata["ocr"] == "applied"
    assert "uptime" in doc.text.lower()


def test_scanned_pdf_without_ocr_reports_the_gap_instead_of_inventing_text():
    from agentos_agent.ingestion.parsers.pdf import PDFParser

    data = _scanned_pdf("Northstar uptime commitment")
    doc = PDFParser(ocr_enabled=False).parse(data, filename="scan.pdf")

    assert doc.ocr_applied is False
    assert doc.metadata["ocr"] == "ocr_disabled"
    assert doc.metadata["pages_without_text_layer"] == "1"


def test_docx_preserves_headings_and_tables():
    import docx

    document = docx.Document()
    document.add_heading("Support Policy", level=1)
    document.add_paragraph("Northstar provides 24x7 support.")
    document.add_heading("Response Times", level=2)
    table = document.add_table(rows=2, cols=2)
    table.cell(0, 0).text = "Severity"
    table.cell(0, 1).text = "Response"
    table.cell(1, 0).text = "Critical"
    table.cell(1, 1).text = "1 hour"

    buffer = io.BytesIO()
    document.save(buffer)
    doc = parse(
        buffer.getvalue(),
        filename="support.docx",
        mime_type="application/vnd.openxmlformats-officedocument.wordprocessingml.document",
    )

    headings = [(b.text, b.level) for b in doc.blocks if b.kind is BlockKind.HEADING]
    assert ("Support Policy", 1) in headings
    assert ("Response Times", 2) in headings

    tables = [b for b in doc.blocks if b.kind is BlockKind.TABLE]
    assert tables and "Critical | 1 hour" in tables[0].text
    # DOCX pagination is renderer-dependent, so no page is claimed.
    assert all(b.page is None for b in doc.blocks)


def test_corrupt_docx_raises_user_safe_error():
    with pytest.raises(ParseError) as exc:
        parse(
            b"not a docx at all",
            filename="broken.docx",
            mime_type="application/vnd.openxmlformats-officedocument.wordprocessingml.document",
        )
    assert "Word document" in str(exc.value)
