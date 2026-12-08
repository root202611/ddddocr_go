# OCR-001 Windows PDF Backend Evidence

Qualification date: 2026-12-07. Scope: the Python qualification helper and
downloaded Windows PDF CLI distribution only. This is not the parent OCR quality
report or a claim that the Go production adapter/release packaging is complete.

Stage update: the OCR-004 production Go native-text PDF adapter is documented in
[the native PDF guide](deeptutor-ocr-native-pdf-api.md). This OCR-001 evidence
remains a historical qualification snapshot; it is not the latest implementation
status or release/NAS acceptance.

## Selection and Sources

Selected single backend: Poppler Windows release **26.09.0-0**, upstream CLI
version **26.09.0**, x86-64. Production Go code can invoke the same four native
executables through argument arrays; Python/Pillow are qualification dependencies,
not requirements for a future Go adapter. No PDFium fallback or candidate matrix
was added.

The requested pinned version was available; no fallback was necessary. The
[primary GitHub release](https://github.com/oschwartz10612/poppler-windows/releases/tag/v26.09.0-0)
was checked through the web and its
[release API](https://api.github.com/repos/oschwartz10612/poppler-windows/releases/tags/v26.09.0-0).
The API reported publication `2026-09-15T15:51:10Z`, asset ID `566007129`,
43,709,956 bytes, and the digest below. The exact API response is retained locally
as `tools/poppler/release-api.json`.

Download URL discovered from `assets[].browser_download_url`, not guessed:

<https://github.com/oschwartz10612/poppler-windows/releases/download/v26.09.0-0/Release-26.09.0-0.zip>

| Artifact | Actual SHA-256 |
| --- | --- |
| Release-26.09.0-0.zip | `7a6f256a0ddf7536182246a5733331bf4677cbcc34f4663774947ad34556c8d0` |
| pdfinfo.exe | `0824a83354a331469be7d0c2ab3691af46bef6ed89799cbdc5fb532dc4886c72` |
| pdftotext.exe | `eedb0417a5a70eae7901151cb1a8902d7890187c4bd0535ca54e2c3924584db5` |
| pdftoppm.exe | `0c7853d56bc7a0679417b2f84d58608c1c381c4ec712b07c8e4e29d36582f67e` |
| pdfimages.exe | `be80837821a99cbfcbb2f3fcf4f81d575993bfd09ea96db4837067a204a23088` |
| conda poppler-26.09.0-h924501e_0.conda | `bb319f6881d91e175f90a9d33a25313e4cfddc15dd234521519985baf92fefcd` |

The ZIP's local SHA-256 matched GitHub's API digest. All four tools actually
returned `<tool> version 26.09.0`. Full banners, paths, and executable hashes are
recorded in `tools/poppler/version.json` and returned by `version()`.

The [packaging script at the release tag](https://raw.githubusercontent.com/oschwartz10612/poppler-windows/v26.09.0-0/package.sh)
copies the conda-forge Poppler `Library` tree and all DLLs from its resolved conda
environment. It separately downloads upstream poppler-data **0.4.12**. This is a
third-party Windows repackaging, not an upstream Poppler Windows build.

## Layout and API

The extracted `poppler-26.09.0/Library` and `poppler-26.09.0/share` trees were
moved intact under `tools/poppler`, matching the parent's configured tool path:

```text
tools/poppler/Library/bin/{pdfinfo,pdftotext,pdftoppm,pdfimages}.exe
tools/poppler/Library/bin/*.dll
tools/poppler/Library/{include,lib,share}/...
tools/poppler/share/poppler/{cMap,cidToUnicode,nameToUnicode,unicodeMap}/...
tools/poppler/share/poppler/{COPYING,COPYING.adobe,COPYING.gpl2}
tools/poppler/notices/<conda-package>/info/{licenses,recipe,...}
```

No DLL or poppler-data file was pruned. The original ZIP is also retained. Keep
both `Library` and sibling `share` trees when deploying; do not copy four EXEs
alone. The conda-forge
[Windows data-location patch](https://raw.githubusercontent.com/conda-forge/poppler-feedstock/13d784d77510e73d6066a75a79cd8e6040a6a261/recipe/windows-data.patch)
supports this relative layout. A data directory is not a font package: documents
without embedded fonts can still require licensed installed/substitute fonts.
The parent native fixtures embed CJK subsets, and their text and visible glyphs
were verified. This does not establish coverage of every unembedded CJK font.

```python
from pathlib import Path
from pdf_backend import PDFError, PopplerBackend

backend = PopplerBackend(Path("tools/poppler/Library/bin"))
provenance = backend.version()  # versions, paths, sha256, keyed by tool name
document = backend.inspect(Path("input.pdf"))
with backend.render(Path("input.pdf"), page=1, dpi=200) as image:
    image.save("page.png")
```

`PopplerBackend(tool_dir: Path)` also accepts the distribution root or `Library`.
Paths are resolved to native absolute paths. `PDFError(Exception).code` is one of
`encrypted`, `corrupt`, or `unavailable`.

`inspect()` returns all pages, in order:

```text
{'page_count': n, 'encrypted': False,
 'pages': [{'page': 1, 'width_points': w, 'height_points': h,
            'has_raster': bool, 'text': str}, ...]}
```

All encrypted inputs raise `PDFError('encrypted', ...)`, so successful results
always have `encrypted=False`. In particular, a PDF readable with an empty user
password is rejected by inspecting `pdfinfo`'s `Encrypted: yes` flag, not merely
by waiting for a password error. `render()` applies the same policy.

Commands, each with its own maximum 30-second deadline:

```text
pdfinfo.exe ABSOLUTE_PDF
pdfinfo.exe -f 1 -l PAGE_COUNT -box ABSOLUTE_PDF
pdfimages.exe -list ABSOLUTE_PDF
pdftotext.exe -f N -l N -raw -enc UTF-8 -eol unix ABSOLUTE_PDF -
pdftoppm.exe -singlefile -f N -l N -r DPI -cropbox -png ABSOLUTE_PDF ABSOLUTE_PREFIX
```

No shell is used, stdin is disabled, windows are hidden, and the process working
directory is the executable directory. Locale is set to C for metadata parsing.
The explicit Unix EOL option avoids Windows CRLF differences. Only the final
form-feed page delimiter is removed from extracted text; English spaces and
native line breaks are not stripped or collapsed. `-raw` avoids layout-generated
padding but follows PDF content-stream order, which is not a general reading-order
solution for arbitrary multi-column documents.

The page size is Poppler's CropBox-derived size in points before rotation;
`-cropbox` keeps rendering consistent. A 90/270-degree rotation swaps rendered
width and height. `pdfimages -list` detects per-page raster images and image
masks, including whitespace-indented headers/rows; it does not classify vector
art as raster and does not claim that any detected image contains text.

Password/encryption diagnostics or Poppler exit 3 map to `encrypted`. Exits
1/2/99 and malformed parsed metadata map to `corrupt`. Missing tools, loader/
launch failures, unexpected crash exits, and call deadlines map to `unavailable`.
This small qualification taxonomy also uses `corrupt` for invalid render
arguments and size-limit rejection; it is not a proposed HTTP status mapping.

Render preflight checks `ceil(width*dpi/72)*ceil(height*dpi/72) <= 25,000,000`.
PNG dimensions are checked again before pixel decoding. PNG output is limited
to 128 MiB, and each stdout/stderr spool to 32 MiB. File growth is checked while
the child runs (50 ms polling) and after exit; the output is checked again before
opening. These are polling/application bounds, not an OS disk quota: transient
overshoot between polls is possible. Production deployment still needs a bounded
temporary volume/job resources for a hard quota. The returned PIL image is a
loaded copy detached from the temporary PNG; the entire render directory is
removed on success or failure. Timed-out children are killed and reaped.

## License and Redistribution Caveats

The wrapper repository's MIT license does **not** replace Poppler's license or
the licenses of bundled dependencies. Hash-matched conda metadata identifies
Poppler as **GPL-2.0-or-later** and includes the GPLv2 text in
`notices/poppler-26.09.0-h924501e_0/info/licenses/COPYING`. The four EXEs and
`poppler.dll` match that package's `info/paths.json` SHA-256 values.

Conda package source:
<https://conda.anaconda.org/conda-forge/win-64/poppler-26.09.0-h924501e_0.conda>

Its embedded recipe fixes upstream source
<https://poppler.freedesktop.org/poppler-26.09.0.tar.xz> to
`8059eadb6805340768f138c465b57f8164c92b4a0773c37ef031ea6c0d987b2e`.
That is **recipe metadata**, not a claim of a locally downloaded source-tar hash.
The feedstock revision is `13d784d77510e73d6066a75a79cd8e6040a6a261`.

Upstream poppler-data's preserved `COPYING` identifies Adobe-licensed cMaps and
Glyph & Cog mapping data licensed under GPL version 2 or 3. The archive includes
the Adobe and GPLv2 texts; do not label all encoding data simply MIT or BSD.

Important packaging gap: the original Windows release ZIP did **not** contain
the conda `info/licenses` trees for Poppler or its dependency DLLs. The local
notice-recovery script retrieves original conda packages, validates their API
SHA-256, and retains notices/recipes only when package file hashes match the
bundled binaries. `tools/poppler/conda-notices.json` is the recovery inventory,
including dependency constraints and any unresolved package records;
`binary-inventory.json` records every bundled EXE/DLL SHA-256, PE version metadata,
and direct DLL imports. Matching a binary to a package is evidence for its
notice provenance, not proof of the original conda solver lock; identical DLLs
may occur in more than one package build. Never fabricate absent version fields.

Recovery result: **34 hash-matched conda packages, all 131 bundled DLLs covered,
zero unresolved DLLs**. All **561 original distribution files** were compared
byte-for-byte by SHA-256 against the ZIP after layout normalization; every file
matched. `distribution-hashes.json` records all 561 hashes, and
`binary-inventory.json` records all 143 EXE/DLL artifacts and their imports.
The binary inventory and conda notice records remain local under `tools/poppler`.
The 561-file distribution hash inventory is also copied into the tracked
`scripts/documentcheck/poppler-distribution.json`; its SHA-256 is pinned by
`resources.json`. `prepare_pdf.py` validates every file and smoke-tests all four
tools before claiming an existing installation is verified. The inventory does
not substitute for preserving dependency notices during release packaging.

The following are exact matched-package versions and declared license metadata;
full build IDs, package URLs, hashes, dependency constraints, and notice paths are
in `conda-notices.json`. License expressions are not interchangeable with a
review of the actual notices.

| Package | Version | Declared license |
| --- | --- | --- |
| poppler | 26.09.0 | GPL-2.0-or-later |
| bzip2 | 1.0.8 | bzip2-1.0.6 |
| cairo | 1.18.4 | LGPL-2.1-only or MPL-1.1 |
| expat / libexpat | 2.8.1 | MIT |
| fontconfig | 2.18.3 | MIT |
| graphite2 | 1.3.15 | LGPL-2.0-or-later; see notice discrepancy below |
| icu | 78.3 | MIT |
| krb5 | 1.22.2 | MIT |
| lcms2 | 2.19.1 | MIT |
| lerc | 4.2.0 | Apache-2.0 |
| libcurl | 8.22.0 | curl |
| libdeflate | 1.25 | MIT |
| libffi | 3.7.0 | MIT |
| libfreetype6 | 2.14.3 | GPL-2.0-only OR FTL |
| libglib | 2.90.0 | LGPL-2.1-or-later |
| libharfbuzz | 14.4.0 | MIT |
| libiconv | 1.18 | LGPL-2.1-only |
| libintl | 0.22.5 | LGPL-2.1-or-later |
| libjpeg-turbo | 3.2.0 | IJG AND BSD-3-Clause AND Zlib |
| liblzma | 5.8.3 | 0BSD |
| libpng | 1.6.58 | zlib-acknowledgement |
| libpsl | 0.23.1 | MIT |
| libssh2 | 1.11.1 | BSD-3-Clause |
| libtiff | 4.7.2 | HPND |
| libzlib | 1.3.2 | Zlib |
| openjpeg | 2.5.4 | BSD-2-Clause |
| openssl | 3.6.4 | Apache-2.0 |
| pcre2 | 10.47 | BSD-3-Clause |
| pixman | 0.46.4 | MIT |
| ucrt | 10.0.26100.0 | LicenseRef-MicrosoftWindowsSDK10 |
| vc14_runtime / vcomp14 | 14.51.36247 | LicenseRef-MicrosoftVisualCpp2015-2022Runtime |
| zstd | 1.5.7 | BSD-3-Clause |

Notice details requiring attention:

- Graphite2's actual `COPYING` says LGPL **2.1 or later**, with MPL/GPL
  alternatives; this differs from its conda `LGPL-2.0-or-later` field. Retain and
  review the actual notice, not only the metadata label.
- `libfreetype6` omits license texts in its split runtime output. Shared
  `docs/FTL.TXT` and `docs/GPLv2.TXT` were recovered from the sibling
  `freetype-2.14.3-h57928b3_2.conda`, from the same version/build number and
  parent feedstock recipe. Its actual SHA-256 is
  `32f7dd8ffe62fd485e9e6570e871f5be45af74c84fde62241a2417046a373efd`;
  `freetype-shared-notices.json` records the source and notice paths. This sibling
  package is notice provenance, not an additional bundled DLL provider.
- UCRT's Microsoft SDK license is in its original conda
  `info/recipe/LICENSE.txt`, not `info/licenses`. It is preserved. VC runtime
  license texts and third-party notices are retained as well. UCRT package
  version and PE file version need not be identical; the PE inventory records
  the latter separately.

Before external binary redistribution, retain the applicable copyright/license
notices, review the actual component license alternatives, and provide the
corresponding source/build/patch materials or another compliant source mechanism
for the chosen GPL version. LGPL/MPL dependencies and Microsoft runtimes require
their own compliance review and applicable notices/redistribution terms. A link
to a binary ZIP alone is not a complete source-compliance plan. Using subprocesses
does not justify an assertion that all project licensing is automatically cleared,
nor does this report assert that the independent Go service necessarily must
adopt a particular license. Distribution boundaries and compliance must be
reviewed for the actual product. The downloaded bundle is qualified technically
on this host, not certified as a legally complete release package.

## Verification

Host: Windows 10 Enterprise LTSC x64, version `10.0.19044`; Python `3.8.10`
x64; Pillow `10.4.0`; pypdf `5.9.0` for optional generated-PDF tests. Real parent
fixtures were read, never edited. No Git state, issue, report-main, runner,
resource configuration, or fixture files were changed by this helper task.

Test entry point:

```powershell
python -B -m unittest discover -s scripts/documentcheck -p test_pdf_backend.py -v
```

Final execution: **18 tests passed, zero failures/errors/skips, exit 0**.
The complete captured output is `tools/poppler/test-results.txt`.

The tests cover parser failures, per-page image masks, encrypted/corrupt/unavailable
mapping, real argument-array subprocesses and UTF-8, actual child timeout/reaping,
PNG bounds/cleanup/copy ownership, pixel preflight and postflight, and hashes.
Optional integration cases require the pinned tools, parent manifest, and pypdf;
a skipped integration test is not a qualification pass.

Actual fixture probe: all seven PDF cases inspected, nine unencrypted pages
rendered at 120 DPI, five native/blank page texts matched exactly (no whitespace
normalization except ignoring terminal LF in the test). Raster page patterns:
native `[False, False]`; scanned `[True]`; same-page mixed `[True]`; mixed-pages
`[False, True]`; blank-page `[False, False, True]`. Encrypted and corrupt fixtures
returned their expected codes. `tools/poppler/fixture-probe.json` records each
input hash, page metadata, native text, and render size. A native-page 120-DPI
preview was visually inspected: Chinese glyphs, English spaces, and line order
are visible and correct.

Additional actual probes: empty-user-password encryption rejected by both API
methods; variable page sizes, crop boxes, and 90-degree rotation rendered at the
expected size; all four version commands, native inspection, and a 200-DPI render
passed with `PATH` empty. That render was `1778 x 500`. No separate VC runtime or
Poppler install was needed on this host. This is not a clean-VM dependency test.

Remaining deployment work: validate on a clean target Windows x64 machine;
resolve any notice/source compliance gaps before redistribution; implement Go
context cancellation, document-level time/size/page limits, job resource quotas,
and release packaging in the parent tasks. Per-call 30-second bounds do not cap
the total time of a many-page `inspect()` operation. No NAS/DeepTutor integration
or OCR accuracy threshold is established by these PDF-only tests.
