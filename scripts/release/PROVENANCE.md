# Windows Package Provenance

This is an internal technical package for windows/amd64, not a declaration of
complete redistribution rights, license compliance, clean-machine qualification,
or NAS acceptance. SHA-256 identifies bytes; it does not grant rights. The
package builder must fail on missing, changed, unsafe, or conflicting allowlisted
assets. It must never discover assets by recursively copying the repository.

## Package Boundary

`scripts/release/assets.json` is the source-to-package allowlist. Every entry has
a complete SHA-256 and byte length. It excludes itself (no self-hash cycle).
The builder separately copies release templates, including this file, and puts
their actual hashes in the package manifest. This file is therefore intentionally
not in the allowlist. New notices map from `scripts/release/licenses/` to
`licenses/`; original Poppler paths remain under `tools/poppler/`.

Only common_old.onnx, its charset, onnxruntime.dll, and the selected PP-OCRv5
detector, recognizer, and dictionary are included. PP-OCRv4, other legacy models,
source checkout diagnostics, private fixtures, OCR text, machine validation
reports, existing service executables, ZIP/conda archives, and local history are
excluded. Complete original Poppler distribution data and recovered notice trees
are retained, including two empty recipe files; an empty file has the standard
SHA-256 e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855.

## ONNX Runtime 1.25.0: Exact Official Binary Match

The four VC DLLs directly imported by this exact ORT binary (MSVCP140.dll,
MSVCP140_1.dll, VCRUNTIME140.dll, VCRUNTIME140_1.dll) are also placed alongside
ocr_api.exe. They are byte-identical copies of the already hash-pinned Poppler
distribution's 14.51.36247.0 runtime, with its existing notice trees retained.
Application-local lookup avoids relying on an older System32 runtime found
before PATH. The module paths are checked in the actual owned service process
during package smoke. This does not claim a clean-machine or public
redistribution-rights qualification.

Official CPU release:
https://github.com/microsoft/onnxruntime/releases/download/v1.25.0/onnxruntime-win-x64-1.25.0.zip

- Archive SHA-256: da753f762bf2400e7191ec594086b186a7051d5af8dc886f6e2020c2403df738
  (downloaded and verified against the GitHub release asset digest).
- The enclosed `lib/onnxruntime.dll` is byte-identical to the repository DLL:
  14677528 bytes, SHA-256
  581b3c87f7944a3cdeeaa3dd048e3f4261aa4dc777a57ea154674ece1d04c575.
- Official v1.25.0 tag and archive GIT_COMMIT_ID both resolve to
  7a71bc575b189cdedea7fa2c0f87389f870bd10e.
- PE file/product version: 1.25.20260417.4.7a71bc5. Archive VERSION_NUMBER
  and the existing actual native inference reports identify runtime 1.25.0.
- `licenses/onnxruntime-1.25.0/` preserves the unmodified archive LICENSE,
  ThirdPartyNotices.txt, GIT_COMMIT_ID, and VERSION_NUMBER. No other version's
  notices were substituted. The original release archive is not shipped.

Official release metadata:
https://api.github.com/repos/microsoft/onnxruntime/releases/tags/v1.25.0

## Legacy Model and Charset

The local common_old.onnx (13606198 bytes, SHA-256
b1d5e1344954355b10b40632062b8a9def06bcc33229fb667274662bf31dcf3f)
was compared with and exactly matches:
https://raw.githubusercontent.com/sml2h3/ddddocr/cc3351e026342ed71b77f3c1f30299ca03d2a029/ddddocr/common_old.onnx

The upstream repository's current model differs; this package uses the explicit
historical commit above, not an assertion of equality to current master.

The charset JSON SHA-256 is
9359f328328c7bc3a1018be2e5f442e8e755d2e92cf91231815768101765b404.
All 8210 strings, including the blank and original order, exactly equal the old
model branch's Python charset literal in that commit's `ddddocr/__init__.py`.
This was checked with Python AST literal parsing, not by executing upstream code.
The upstream Python file SHA-256 is
b05e6fff54caf427d6b3eb59fda2ad57b1bb771cc0ab2caef93e9be7c5a57b4a.

Upstream source:
https://raw.githubusercontent.com/sml2h3/ddddocr/cc3351e026342ed71b77f3c1f30299ca03d2a029/ddddocr/__init__.py

`licenses/ddddocr-cc3351e0/LICENSE` is the original Apache-2.0 license at
that commit. The local JSON is a format conversion of the old charset literal;
this provenance records that change and does not claim byte equality to a
nonexistent upstream JSON. Exact source matching and a repository license do
not independently establish training-data rights, all model contributor rights,
or permission for every product use. These remain redistribution review items.

## Selected Document Models

The PP-OCRv5 mobile detector, recognizer, and dictionary use the exact hashes
and versioned ModelScope URLs recorded in the assets components. They match
the original resource catalog, not a new model conversion. The catalog source is:
https://github.com/RapidAI/RapidOCR/blob/v3.4.2/python/rapidocr/default_models.yaml

The original RapidOCR v3.4.2 LICENSE and PaddleOCR v3.0.0 LICENSE are preserved.
The versioned ModelScope model card is also preserved; it declares Apache
License 2.0. PaddleOCR v3.0.0 is an upstream license reference, not a claim
that this exact ONNX conversion was exported from that tag. The historical
conversion/build recipe and independent training-data rights were not audited.
Repository/model-card license declarations are evidence, not a blanket warranty.

## Go and Module Notices

`licenses/SOURCES.json` records each staged notice's relative provenance path,
source URL, SHA-256 and byte length. Module sources use the existing module cache
after `go mod verify` reported all modules verified; each module's go.sum digest
is retained. The ledger covers all 32 direct/indirect modules explicitly required
by go.mod, including the 21 modules used by the default Windows server dependency
graph. Other graph-only test dependencies are not asserted to be linked.
Nested Sonic notices, QUIC asset notices, MongoDB third-party notices and
available PATENTS files are retained conservatively.

Go 1.25.0 LICENSE and PATENTS are copied byte-for-byte from the selected GOROOT,
with notices from src/vendor and crypto/internal/boring preserved conservatively.
This GOROOT has no standalone COPYRIGHT file; LICENSE begins with the Go Authors'
copyright statement. No COPYRIGHT file was fabricated. URLs use the fixed
go1.25.0 tag. No absolute machine paths are needed to build the package.
Changes in Go version, module versions, build tags, CGO toolchain, or linked
code require regenerating/reviewing these notices and package validation.
The application's own distribution license must be decided by its owner; these
third-party notices do not invent one.

## Poppler Distribution and Historical Catalog Mismatch

All 561 entries of `scripts/documentcheck/poppler-distribution.json` are
verified and retained at their original `tools/poppler/` paths. The actual
inventory SHA-256 is
a97c3eabc33d3f0e5f0f9524748a633bd57d840434cf556a3221ae8eb6751057.
The old resources.json instead pins
a9594a9f815b26240a01e887f982ea77c51e212127311c4fcb730577b8d8091d,
which is the existing `tools/poppler/distribution-hashes.json` byte hash.
Both inventories' entries agree. The historical catalog and inventories remain
unchanged; the new release allowlist pins their actual source bytes explicitly.
The original resource catalog is provenance only and is not shipped as a runtime
configuration or a validation report.

Release ZIP source:
https://github.com/oschwartz10612/poppler-windows/releases/download/v26.09.0-0/Release-26.09.0-0.zip

Its catalog SHA-256 is
7a6f256a0ddf7536182246a5733331bf4677cbcc34f4663774947ad34556c8d0.
The release ZIP is not shipped. Four independent resource-catalog hashes were
also checked against the installed tools:

| Tool | SHA-256 |
| --- | --- |
| pdfinfo.exe | 0824a83354a331469be7d0c2ab3691af46bef6ed89799cbdc5fb532dc4886c72 |
| pdftotext.exe | eedb0417a5a70eae7901151cb1a8902d7890187c4bd0535ca54e2c3924584db5 |
| pdftoppm.exe | 0c7853d56bc7a0679417b2f84d58608c1c381c4ec712b07c8e4e29d36582f67e |
| pdfimages.exe | be80837821a99cbfcbb2f3fcf4f81d575993bfd09ea96db4837067a204a23088 |

Preserved provenance includes both inventories, the 143-binary PE/import
inventory, conda-notices.json (34 matched packages, no unresolved records),
freetype-shared-notices.json, wrapper LICENSE, release metadata, packaging source,
and all 505 files in notices/. Upstream conda recipes, source URLs, recorded
archive hashes, build information and patches remain under their original paths.
These upstream package metadata files are provenance, not local machine reports.
Freetype sibling-package notices and UCRT's recipe LICENSE.txt are retained.
Poppler encoding data retains its original Adobe and GPL notices; it is not all
MIT. The wrapper MIT license does not override bundled component licenses.

## Unresolved External Redistribution Gates

1. Poppler is GPL-2.0-or-later. Existing recipes identify upstream source
   https://poppler.freedesktop.org/poppler-26.09.0.tar.xz and recorded recipe hash
   8059eadb6805340768f138c465b57f8164c92b4a0773c37ef031ea6c0d987b2e.
   This is recipe metadata, not a newly downloaded/verified source archive.
   The package does NOT include complete corresponding source archives for
   Poppler and all GPL/LGPL dependencies, nor a separately approved source offer
   or equivalent fulfillment mechanism. Recipes, patches and URLs alone are
   not asserted to satisfy every corresponding-source obligation. External
   binary redistribution remains blocked pending an approved compliance plan.
2. Review LGPL/MPL alternatives, relinking/source duties, Microsoft's UCRT/VC
   redistribution terms, and the actual notices. Graphite2's package metadata
   says LGPL-2.0-or-later, while its COPYING states LGPL-2.1-or-later with
   alternatives; do not resolve this by silently changing either record.
3. Confirm model/charset and training-data redistribution rights and the
   application owner's license. Exact hashes and upstream license declarations
   do not remove this review requirement.
4. This is a packaging asset set only. Builder failure behavior, resulting
   manifest verification, startup, clean Windows dependency qualification and
   target/NAS acceptance must be demonstrated separately. No such acceptance
   is asserted by this provenance.
