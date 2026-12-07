#!/usr/bin/env python3
"""Create and verify project-authored document fixtures (Python 3.8+)."""

import argparse
from contextlib import closing
import hashlib
import json
import os
import platform
from pathlib import Path

import fitz
import PIL
from PIL import Image, ImageDraw, ImageFont, ImageOps


ROOT = Path(__file__).resolve().parents[2]
DESTINATION = ROOT / "testdata" / "document"
ORIGIN = "project-authored synthetic fixtures"
FONT_DIRECTORY = Path(os.environ.get("WINDIR", "C:/Windows")) / "Fonts"
IMAGE_SIZE = (1280, 360)
PDF_DATE = "D:20240101000000+00'00'"

# These references are authored before rendering, never derived from OCR output.
IMAGE_CASES = [
    ("clear_chinese", "clear_chinese.png", "clear_chinese", [
        "清晨的阳光照进教室，窗边的绿叶轻轻摇动。",
        "同学们把昨天读过的故事写在卡片上。",
        "分享时先听别人说完，再提出自己的问题。",
    ]),
    ("english_spaces", "english_spaces.png", "english_spaces", [
        "A quiet library gives every reader room to think.",
        "Keep a short note about the book you read today.",
        "Share one useful idea with a friend after class.",
    ]),
    ("mixed", "mixed.png", "mixed_lines", [
        "观察日记 Field notes: 今天的天空格外明亮。",
        "We planted three seeds, 然后给花盆浇了水。",
        "下周再测量高度，并写下每一天的变化。",
    ]),
    ("punctuation", "punctuation.png", "punctuation", [
        "老师问：“这片叶子为什么会变黄？”",
        'Read "Small Gardens", then ask: What changed?',
        "记录：温度 21.5 C；湿度 60%；样本（甲、乙）。",
    ]),
    ("grayscale", "grayscale.png", "grayscale", [
        "雨后的石板路映着天空，远处传来鸟鸣。",
        "A small stream runs beside the village school.",
        "我们画出水流的方向，并标注桥的位置。",
    ]),
    ("jpeg", "classroom.jpg", "jpeg", [
        "午后的阅读角很安静，每个人都在认真翻书。",
        "The story begins with a walk through the woods.",
        "读完这一页，请用自己的话描述主人公。",
    ]),
    ("transparent", "transparent.png", "transparent", [
        "地图上的细线连接着村庄、河流和山谷。",
        "Follow the river east until you reach the old bridge.",
        "出发前检查路线，回来后整理沿途的见闻。",
    ]),
    ("slight_skew", "slight_skew.png", "slight_skew", [
        "今天的小实验用到了清水、食盐和两个杯子。",
        "Stir slowly and watch the salt dissolve in water.",
        "比较前后的变化，不要急着写下结论。",
    ]),
    ("exif_orientation", "exif_orientation.jpg", "exif_orientation", [
        "周末的自然课从校园里的一棵老树开始。",
        "Look up and count the branches above the path.",
        "照片转正后，仍应从上到下阅读这三行。",
    ]),
    ("simhei", "simhei.png", "alternate_chinese_font", [
        "傍晚的操场渐渐安静，值日生收好运动器材。",
        "Our team checks the list before leaving school.",
        "把借来的书放回原处，是一种良好的习惯。",
    ]),
    ("light_contrast", "light_contrast.png", "light_contrast", [
        "冬天的早晨，玻璃上凝着一层薄薄的水汽。",
        "Warm air meets the cold window and forms drops.",
        "用干净的布擦去水滴，看看窗外的景色。",
    ]),
]

NATIVE_FIRST = [
    "校园的小花园里，几株薄荷正在长出新叶。",
    "Students measure each plant before the morning lesson.",
    "把日期和高度写在同一张表格中，便于比较。",
]
NATIVE_SECOND = [
    "阅读地图时，先找到方向标和比例尺。",
    "The blue line marks a river near the science museum.",
    "沿着河岸向东走，过桥后就能看见图书馆。",
]
MIXED_NATIVE = [
    "小组先比较两份记录，再讨论观察到的差异。",
    "Read the notes before answering each question.",
]
BLANK_INTRO = [
    "这份练习在两页内容之间保留了一张空白页。",
    "Use the empty page for a drawing after the lesson.",
    "空白不表示文件结束，后面还有一页阅读材料。",
]
ENCRYPTED_LINES = [
    "这是一份用于验证密码错误处理的教学文件。",
    "A password is required before reading this page.",
]


def sha256(data):
    return hashlib.sha256(data).hexdigest()


def reference(lines, method="ocr"):
    return {"text": "\n".join(lines), "lines": list(lines),
            "method": method, "blank": not lines}


def draw_lines(lines, font_path, size=36, transparent=False, foreground=24):
    """Use generous fixed spacing and reject overflow rather than clipping text."""
    mode = "RGBA" if transparent else "RGB"
    background = (255, 255, 255, 0) if transparent else (255, 255, 255)
    fill = (foreground, foreground, foreground, 255) if transparent else (foreground,) * 3
    image = Image.new(mode, IMAGE_SIZE, background)
    draw = ImageDraw.Draw(image)
    font = ImageFont.truetype(str(font_path), size=size, layout_engine=ImageFont.Layout.BASIC)
    for index, line in enumerate(lines):
        position = (64, 56 + index * 90)
        box = draw.textbbox(position, line, font=font, anchor="lt")
        assert box[0] >= 48 and box[2] <= IMAGE_SIZE[0] - 48, (line, box)
        assert box[1] >= 40 and box[3] <= IMAGE_SIZE[1] - 40, (line, box)
        draw.text(position, line, font=font, fill=fill, anchor="lt")
    return image


def add_native(document, lines, cjk_font, height=180):
    page = document.new_page(width=640, height=height)
    page.insert_font(fontname="fixturecjk", fontbuffer=cjk_font.buffer)
    for index, line in enumerate(lines):
        assert cjk_font.text_length(line, fontsize=18) <= 576, line
        page.insert_text((32, 44 + index * 45), line, fontsize=18,
                         fontname="fixturecjk", color=(0.07, 0.07, 0.07))
    return page


def add_scan(document, image_path):
    page = document.new_page(width=640, height=180)
    page.insert_image(page.rect, filename=str(image_path))
    return page


def save_pdf(document, path, identifier, encrypted=False):
    document.set_metadata({
        "title": identifier,
        "author": "OCR-001 project-authored synthetic fixtures",
        "subject": "Original neutral educational prose; no personal data",
        "creator": "scripts/documentcheck/generate_fixtures.py",
        "producer": "OCR-001 synthetic fixture generator",
        "creationDate": PDF_DATE,
        "modDate": PDF_DATE,
    })
    document.subset_fonts()
    stable_id = sha256((ORIGIN + ":" + identifier).encode("utf-8"))[:32]
    document.xref_set_key(-1, "ID", "[<{}><{}>]".format(stable_id, stable_id))
    options = {"garbage": 4, "deflate": True, "no_new_id": True}
    if encrypted:
        # MuPDF replaces IDs and generates random encryption material in this case.
        options.update(encryption=fitz.PDF_ENCRYPT_AES_256,
                       owner_pw="fixture-owner-only", user_pw="fixture-reader-only")
    path.write_bytes(document.tobytes(**options))
    document.close()


def generate(destination):
    primary_font = FONT_DIRECTORY / "msyh.ttc"
    alternate_font = FONT_DIRECTORY / "simhei.ttf"
    for path in (primary_font, alternate_font):
        if not path.is_file():
            raise SystemExit("Required local Windows font is missing: " + str(path))
    images = destination / "images"
    pdfs = destination / "pdfs"
    images.mkdir(parents=True, exist_ok=True)
    pdfs.mkdir(parents=True, exist_ok=True)
    cases = []

    def record(identifier, path, kind, category, pages, error=""):
        cases.append({"id": identifier, "path": path.relative_to(destination).as_posix(),
                      "kind": kind, "category": category,
                      "sha256": sha256(path.read_bytes()), "expect_error": error,
                      "pages": pages})

    for identifier, filename, category, lines in IMAGE_CASES:
        font = alternate_font if identifier == "simhei" else primary_font
        image = draw_lines(lines, font, size=38 if identifier == "simhei" else 36,
                           transparent=category == "transparent",
                           foreground=88 if category == "light_contrast" else 24)
        if category == "grayscale":
            image = image.convert("L")
        elif category == "slight_skew":
            image = image.rotate(2.2, resample=Image.Resampling.BICUBIC,
                                 expand=True, fillcolor="white")
        elif category == "exif_orientation":
            image = image.transpose(Image.Transpose.ROTATE_90)
        path = images / filename
        if path.suffix == ".jpg":
            options = {"quality": 86, "subsampling": 0, "optimize": False,
                       "progressive": False}
            if category == "exif_orientation":
                exif = Image.Exif()
                exif[274] = 6  # Stored counterclockwise; the viewer rotates clockwise.
                options["exif"] = exif.tobytes()
            image.save(path, **options)
        else:
            image.save(path, compress_level=9, optimize=False)
        record(identifier, path, "image", category, [reference(lines)])

    cjk_font = fitz.Font("cjk")
    document = fitz.open()
    add_native(document, NATIVE_FIRST, cjk_font)
    add_native(document, NATIVE_SECOND, cjk_font)
    path = pdfs / "native_text.pdf"
    save_pdf(document, path, "native_text")
    record("native_text", path, "pdf", "native_text", [
        reference(NATIVE_FIRST, "text_layer"), reference(NATIVE_SECOND, "text_layer")])

    chinese_lines = IMAGE_CASES[0][3]
    english_lines = IMAGE_CASES[1][3]
    mixed_lines = IMAGE_CASES[2][3]
    document = fitz.open()
    add_scan(document, images / "clear_chinese.png")
    path = pdfs / "scanned.pdf"
    save_pdf(document, path, "scanned")
    record("scanned", path, "pdf", "scanned", [reference(chinese_lines)])

    document = fitz.open()
    page = add_native(document, MIXED_NATIVE, cjk_font, height=300)
    page.insert_image(fitz.Rect(0, 108, 640, 288), filename=str(images / "mixed.png"))
    path = pdfs / "same_page_mixed.pdf"
    save_pdf(document, path, "same_page_mixed")
    record("same_page_mixed", path, "pdf", "same_page_mixed",
           [reference(MIXED_NATIVE + mixed_lines)])

    document = fitz.open()
    add_native(document, NATIVE_SECOND, cjk_font)
    add_scan(document, images / "english_spaces.png")
    path = pdfs / "mixed_pages.pdf"
    save_pdf(document, path, "mixed_pages")
    record("mixed_pages", path, "pdf", "mixed_pages", [
        reference(NATIVE_SECOND, "text_layer"), reference(english_lines)])

    document = fitz.open()
    add_native(document, BLANK_INTRO, cjk_font)
    document.new_page(width=640, height=180)
    add_scan(document, images / "clear_chinese.png")
    path = pdfs / "blank_page.pdf"
    save_pdf(document, path, "blank_page")
    record("blank_page", path, "pdf", "blank_page", [
        reference(BLANK_INTRO, "text_layer"), reference([], "text_layer"),
        reference(chinese_lines)])

    document = fitz.open()
    add_native(document, ENCRYPTED_LINES, cjk_font)
    path = pdfs / "encrypted.pdf"
    save_pdf(document, path, "encrypted", encrypted=True)
    record("encrypted", path, "pdf", "encrypted", [], error="encrypted")

    path = pdfs / "corrupt.pdf"
    path.write_bytes(b"%PDF-1.7\n% Deliberately corrupt OCR-001 fixture.\n"
                     b"This is not a PDF object, xref table, or trailer.\n%%EOF\n")
    record("corrupt", path, "pdf", "corrupt", [], error="corrupt")

    manifest = {"schema_version": 1, "origin": ORIGIN, "cases": cases}
    (destination / "manifest.json").write_bytes(
        (json.dumps(manifest, ensure_ascii=False, indent=2) + "\n").encode("utf-8"))
    write_readme(destination, primary_font, alternate_font, cjk_font)
    print("Generated {} cases in {}".format(len(cases), destination))


def write_readme(destination, primary_font, alternate_font, cjk_font):
    try:
        import pypdfium2.version as pdfium_version
        pdfium_binding = str(pdfium_version.PYPDFIUM_INFO)
        pdfium_engine = str(pdfium_version.PDFIUM_INFO)
    except ImportError:
        pdfium_binding = pdfium_engine = "not installed (needed for --verify only)"

    content = """# OCR-001 Synthetic Document Fixtures

Origin: project-authored synthetic fixtures. All Chinese and English prose is
original, neutral educational text. References are literal source strings in the
generator, authored before rendering; they are not OCR output. No sample is
excluded or rewritten based on recognition accuracy.

## Generate and Verify

Run from the repository root on Windows:

```powershell
python scripts/documentcheck/generate_fixtures.py
python scripts/documentcheck/generate_fixtures.py --verify
```

Generation writes only this directory. It does not modify release dependencies,
the runner, the PDF probe, Git state, or configuration. Run without Python `-O`
so layout and verification assertions remain enabled. The generator rejects text
that would overflow its canvas instead of silently clipping or wrapping it.

Generation environment (not release requirements):

| Component | Version |
| --- | --- |
| Python | {python} |
| Pillow | {pillow} |
| PyMuPDF | {pymupdf} |
| pypdfium2 (verification/provenance only) | {pdfium} |
| PDFium | {pdfium_engine} |

Generation needs Pillow and PyMuPDF. Verification also needs pypdfium2. NumPy is
not used by this generator. PyMuPDF is an AGPL/commercial-licensed, generation
and fixture-validation tool here, NOT a release/runtime OCR dependency. No
dependency or license change to the released application is made by this work.

## Fonts and Reproducibility

Images use fonts already bundled with the local Windows OS, not downloaded or
copied into this repository. No standalone font files are distributed. The
generator reads these local paths:

| Use | Local source | SHA-256 |
| --- | --- | --- |
| Main image font, Microsoft Yahei TTC face 0 | `{primary}` | `{primary_hash}` |
| Alternate image font, SimHei | `{alternate}` | `{alternate_hash}` |
| Embedded PDF font, `{cjk_name}` | PyMuPDF built-in `fitz.Font("cjk").buffer` | `{cjk_hash}` |

PDFs embed subsets of the built-in CJK font, not the Windows fonts. Both
PyMuPDF and PDFium must extract native references exactly, including ASCII
spaces, punctuation, Chinese, and line order. Only engine-added final newlines
and PDFium CRLF line endings are removed in validation; spaces are not changed.

Image sizes are 1280 x 360 before transforms; fonts are 36 px (SimHei 38 px),
with 64 px horizontal inset and 90 px line pitch. Layout is a single column.
The rotated image expands its canvas to avoid clipped corners. PDF pages are
640 x 180 points except the 640 x 300 same-page mixed fixture. Image resources
are inserted directly without adding an invisible OCR layer.

No OCR calls, wall-clock timestamps, external content, or application-level
randomness is used. PDF creation/modification dates are fixed at 2024-01-01 UTC,
and unencrypted PDF trailer IDs are derived from the case ID. Font subsets,
compression, JPEG quality (86), subsampling (0), and PNG compression level (9)
are fixed. All images and unencrypted PDFs reproduce byte-for-byte with the
same fonts, Python, and dependency builds; other builds can change
rasterization/compression/font subsets.

The sole byte-reproducibility exception is `encrypted.pdf`: MuPDF's AES-256
writer generates random security material and replaces the supplied trailer
IDs even with `no_new_id=True`. Its text and metadata dates remain fixed, but
its bytes and corresponding manifest SHA-256 change on regeneration. Every
manifest SHA-256 is computed from the exact generated file bytes, including
this fault case. Rerunning generation refreshes hashes and provenance.

## Cases and Scoring Contract

There are 11 image fixtures and 7 PDF fixtures (18 cases). Paths are relative to
`manifest.json`. Each page's `text` is exactly `"\\n".join(lines)`; `lines` preserves
the original reading order. English spaces and punctuation are intentional.

| Case/path | Purpose |
| --- | --- |
| `images/clear_chinese.png` | Clear Chinese prose |
| `images/english_spaces.png` | Pure English with ordinary word spaces |
| `images/mixed.png` | Chinese and English within/across lines; stable plan path |
| `images/punctuation.png` | Chinese/English punctuation, quotes, decimals, percent |
| `images/grayscale.png` | True Pillow `L` grayscale |
| `images/classroom.jpg` | JPEG with Chinese and English |
| `images/transparent.png` | RGBA PNG, transparent white background, opaque dark text |
| `images/slight_skew.png` | Counterclockwise 2.2-degree skew, expanded white canvas |
| `images/exif_orientation.jpg` | Stored 90 degrees counterclockwise, EXIF orientation 6 |
| `images/simhei.png` | Alternate Chinese OS font |
| `images/light_contrast.png` | Gray text (88/255) on white |
| `pdfs/native_text.pdf` | Two native text pages, `text_layer` |
| `pdfs/scanned.pdf` | One raster-only page, `ocr` |
| `pdfs/same_page_mixed.pdf` | Native block above raster block on ONE page, `ocr` |
| `pdfs/mixed_pages.pdf` | Native page followed by raster-only page |
| `pdfs/blank_page.pdf` | Native page, truly blank page, raster-only page |
| `pdfs/encrypted.pdf` | Password-required fault, `expect_error=encrypted` |
| `pdfs/corrupt.pdf` | Intentionally invalid PDF fault, `expect_error=corrupt` |

For the same-page mixed PDF, OCR the WHOLE page and return each line ONCE;
never append native text to whole-page OCR output. Its reference contains both
blocks in top-to-bottom order, and its method is `ocr`. Mixed-page PDF methods
are selected per page. The valid blank page has `text=""`, `lines=[]`,
`blank=true`, and `method=text_layer`; it must remain in page order.

The EXIF JPEG reference is the upright, orientation-corrected text, not its
stored pixel rotation. Compose transparent PNGs onto white before OCR. The
skew, JPEG, punctuation, and contrast cases remain in the scored corpus even
if recognition is imperfect. Do not tune references to a particular engine.

Encrypted and corrupt PDFs have `pages=[]` and are error-handling cases ONLY:
exclude them from CER/line-accuracy denominators, never silently drop them as
successes. The encrypted file's test-only user password is `fixture-reader-only`
and owner password is `fixture-owner-only`; normal evaluation supplies neither.

The verifier checks the exact manifest schema, counts, unique IDs/paths,
SHA-256 hashes, image decoding/modes/EXIF, all PDF page counts, reference line
order, native extraction with BOTH PyMuPDF and PDFium, blank-page rendering,
presence of raster resources, and password/corrupt rejection in both engines.
It does NOT compute OCR outputs or use an OCR model to create reference text.
""".format(
        python=platform.python_version(), pillow=PIL.__version__, pymupdf=fitz.VersionBind,
        pdfium=pdfium_binding, pdfium_engine=pdfium_engine,
        primary=primary_font.as_posix(), alternate=alternate_font.as_posix(),
        primary_hash=sha256(primary_font.read_bytes()),
        alternate_hash=sha256(alternate_font.read_bytes()),
        cjk_name=cjk_font.name, cjk_hash=sha256(cjk_font.buffer))
    (destination / "README.md").write_bytes(content.encode("utf-8"))


def verify(destination):
    """Check references, bytes, image decoding, and both PDF engines, not OCR."""
    import pypdfium2 as pdfium

    manifest_path = destination / "manifest.json"
    assert manifest_path.is_file(), "Missing manifest.json; generate fixtures first"
    manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
    assert set(manifest) == {"schema_version", "origin", "cases"}
    assert manifest["schema_version"] == 1
    assert manifest["origin"] == ORIGIN
    cases = manifest["cases"]
    assert sum(c["kind"] == "image" for c in cases) >= 10
    assert sum(c["kind"] == "pdf" for c in cases) >= 6
    assert "images/mixed.png" in {c["path"] for c in cases}
    ids, paths = set(), set()
    native_pages = scanned_pages = blank_pages = fault_cases = 0
    for case in cases:
        assert set(case) == {
            "id", "path", "kind", "category", "sha256", "expect_error", "pages"
        }, case["id"]
        assert case["id"] not in ids and case["path"] not in paths
        ids.add(case["id"])
        paths.add(case["path"])
        relative = Path(case["path"])
        assert not relative.is_absolute() and ".." not in relative.parts
        assert case["kind"] in {"image", "pdf"}
        assert case["expect_error"] in {"", "encrypted", "corrupt"}
        path = destination / relative
        assert sha256(path.read_bytes()) == case["sha256"], path
        for page in case["pages"]:
            assert set(page) == {"text", "lines", "method", "blank"}
            assert page["text"] == "\n".join(page["lines"]), case["id"]
            assert page["method"] in {"ocr", "text_layer"}
            assert isinstance(page["blank"], bool)
            if page["blank"]:
                assert page == {
                    "text": "", "lines": [], "method": "text_layer", "blank": True
                }
            else:
                assert page["lines"] and all(page["lines"]), case["id"]
        if case["kind"] == "image":
            assert not case["expect_error"] and len(case["pages"]) == 1
            assert case["pages"][0]["method"] == "ocr"
            with Image.open(path) as image:
                image.load()
                assert image.width <= 1400
                oriented = ImageOps.exif_transpose(image)
                assert oriented.width <= 1400
                assert oriented.width > oriented.height
                if case["category"] == "transparent":
                    assert image.mode == "RGBA"
                    assert image.getextrema()[3] == (0, 255)
                if case["category"] == "grayscale":
                    assert image.mode == "L"
                if case["category"] == "exif_orientation":
                    assert image.getexif().get(274) == 6
                    assert image.height > image.width
            continue
        if case["expect_error"]:
            assert case["pages"] == [], "Fault cases must not contribute to CER"
            fault_cases += 1
            if case["expect_error"] == "encrypted":
                with fitz.open(str(path)) as document:
                    assert document.needs_pass
                    assert document.authenticate("fixture-reader-only")
                    assert len(document) == 1
                    assert document[0].get_text().splitlines() == ENCRYPTED_LINES
                    assert document.metadata["creationDate"] == PDF_DATE
                    assert document.metadata["modDate"] == PDF_DATE
                try:
                    unexpected = pdfium.PdfDocument(str(path))
                except pdfium.PdfiumError:
                    pass
                else:
                    unexpected.close()
                    raise AssertionError("PDFium opened encrypted PDF without password")
                with closing(pdfium.PdfDocument(
                        str(path), password="fixture-reader-only")) as unlocked:
                    assert len(unlocked) == 1
                    with closing(unlocked[0]) as unlocked_page:
                        with closing(unlocked_page.get_textpage()) as text_page:
                            assert text_page.get_text_bounded().splitlines() == ENCRYPTED_LINES
            else:
                for open_pdf in (lambda: fitz.open(str(path)),
                                 lambda: pdfium.PdfDocument(str(path))):
                    try:
                        document = open_pdf()
                    except (RuntimeError, pdfium.PdfiumError):
                        pass
                    else:
                        document.close()
                        raise AssertionError("A PDF engine accepted the corrupt fixture")
            continue
        assert case["pages"], case["id"]
        with fitz.open(str(path)) as document, closing(pdfium.PdfDocument(str(path))) as other:
            assert len(document) == len(other) == len(case["pages"])
            assert document.metadata["creationDate"] == PDF_DATE
            assert document.metadata["modDate"] == PDF_DATE
            for index, reference in enumerate(case["pages"]):
                page = document[index]
                text = page.get_text("text")
                text = text[:-1] if text.endswith("\n") else text
                with closing(other[index]) as other_page:
                    with closing(other_page.get_textpage()) as text_page:
                        other_text = text_page.get_text_bounded().replace("\r\n", "\n")
                    bitmap = other_page.render(scale=1)
                    try:
                        rendered = bitmap.to_pil()
                        rendered.load()
                        extrema = rendered.convert("L").getextrema()
                        assert (extrema == (255, 255)) == reference["blank"]
                    finally:
                        bitmap.close()
                if reference["method"] == "text_layer":
                    assert text == other_text == reference["text"], (
                        case["id"], index, repr(text), repr(other_text),
                        repr(reference["text"])
                    )
                    assert not page.get_images(), (case["id"], index)
                    native_pages += 1
                    blank_pages += int(reference["blank"])
                else:
                    assert page.get_images(), (case["id"], index)
                    if case["category"] == "same_page_mixed":
                        assert text and text != reference["text"]
                        assert reference["text"].startswith(text + "\n")
                        assert other_text == text
                    else:
                        assert text == other_text == "", (case["id"], index)
                    scanned_pages += 1
    assert fault_cases >= 2 and blank_pages >= 1
    print("Verified {} images, {} PDFs; {} native/blank pages, {} OCR pages, "
          "{} blank page(s), {} fault cases; exact SHA-256 and dual-engine "
          "native extraction, all image decodes and PDFium renders.".format(
              sum(c["kind"] == "image" for c in cases),
              sum(c["kind"] == "pdf" for c in cases), native_pages,
              scanned_pages, blank_pages, fault_cases))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--verify", action="store_true", help="Validate existing assets only")
    args = parser.parse_args()
    if args.verify:
        verify(DESTINATION)
    else:
        generate(DESTINATION)


if __name__ == "__main__":
    main()
