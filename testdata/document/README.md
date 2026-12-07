# OCR-001 Synthetic Document Fixtures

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
| Python | 3.8.10 |
| Pillow | 10.4.0 |
| PyMuPDF | 1.24.11 |
| pypdfium2 (verification/provenance only) | 4.30.1 |
| PDFium | 133.0.6899.0 |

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
| Main image font, Microsoft Yahei TTC face 0 | `C:/WINDOWS/Fonts/msyh.ttc` | `d79c55e68b1131eea0cc1c47be4f572d964f28c682e143db2ad09c1e4cb07a3f` |
| Alternate image font, SimHei | `C:/WINDOWS/Fonts/simhei.ttf` | `9b1959db3b3abeb7efdaec26edf7dfe871a6039de8d614af7248575207be629e` |
| Embedded PDF font, `Droid Sans Fallback Regular` | PyMuPDF built-in `fitz.Font("cjk").buffer` | `ee38813ea00c3e32add4268fff7fff9e39417b4913cb13be2415164a47807cc2` |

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
`manifest.json`. Each page's `text` is exactly `"\n".join(lines)`; `lines` preserves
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
