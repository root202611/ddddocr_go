# DeepTutor OCR Synthetic Qualification

- Overall passed: **true**
- Created UTC: 2026-12-07T09:43:30.539772+00:00
- Schema version: 1
- Manifest SHA-256: 922c869b8b8db17e7c195649facd0a51e57421e760b482dc1f28695f4a4018d7
- Python process succeeded: true; Python qualification passed: true
- Go native replay passed: true

This is synthetic qualification only. It does not implement or validate production Go OCR/PDF algorithms, an API, NAS deployment, or target-machine behavior. Native Go replay validates only captured real det/rec tensors against Python references on this machine.

## Resource Hashes

| Resource | Path | SHA-256 |
| --- | --- | --- |
| det | D:\GoP\ocr_api\models\document\ch_PP-OCRv5_mobile_det.onnx | 4d97c44a20d30a81aad087d6a396b08f786c4635742afc391f6621f5c6ae78ae |
| keys | D:\GoP\ocr_api\models\document\ppocrv5_dict.txt | d1979e9f794c464c0d2e0b70a7fe14dd978e9dc644c0e71f14158cdf8342af1b |
| rec | D:\GoP\ocr_api\models\document\ch_PP-OCRv5_rec_mobile_infer.onnx | 5825fc7ebf84ae7a412be049820b4d86d77620f204a041697b0494669b1742c5 |

## Environment And Runtimes

Python package/runtime metadata below describes the reference process, not the Go deployment DLL.

```json
{
  "platform": "Windows-10-10.0.19044-SP0",
  "processor": "Intel64 Family 6 Model 140 Stepping 1, GenuineIntel",
  "cpu_physical_cores": 4,
  "cpu_logical_cores": 8,
  "memory_bytes": 34008727552,
  "python": "3.8.10 (tags/v3.8.10:3d8993a, May  3 2021, 11:48:03) [MSC v.1928 64 bit (AMD64)]",
  "packages": {
    "rapidocr": "3.4.2",
    "onnxruntime": "1.19.2",
    "onnx": "1.17.0",
    "numpy": "1.24.4",
    "Pillow": "10.4.0",
    "psutil": "6.1.0",
    "omegaconf": "2.3.0",
    "pyclipper": "1.3.0.post5",
    "Shapely": "2.0.7"
  }
}
```

Go: go1.25.0 (windows/amd64), onnxruntime_go v1.28.0; native CPU replay intra-op=2, inter-op=1.

- Native runtime version: 1.25.0
- Native DLL path: D:\GoP\ocr_api\onnxruntime.dll
- Native DLL SHA-256: 581b3c87f7944a3cdeeaa3dd048e3f4261aa4dc777a57ea154674ece1d04c575

## Native Replay

Probe model SHA-256 hashes are checked independently against the frozen --config and Python resource records. Exact output shapes and little-endian float32 data are compared using abs(a-b) <= atol + rtol*abs(Python), with atol/rtol <= 0.001; non-finite values are rejected.

| Probe | Output Shape | Elapsed ms | Max Abs Diff | Passed | Error |
| --- | --- | ---: | ---: | --- | --- |
| det | [1 1 736 2624] | 702.508 | 5.36441803e-07 | true |  |
| rec | [3 92 18385] | 174.493 | 0 | true |  |

Go independently checks manifest identity, ordered case/page coverage, expected faults, NFC/no-newline Unicode edit distances, nearest-line reading order, method flags, and summary counts before accepting the Python quality results below. Any discrepancy is listed under Failures.

## Quality Summary

Thresholds: overall CER <=5%; every page CER <=10%. Reading order and fault cases must pass.

| Metric | Result |
| --- | --- |
| Quality passed | true |
| Characters / edits | 1727 / 12 |
| Overall CER | 0.6948% |
| Maximum page CER | 6.6667% |
| Reading order passed | true |
| Fault cases passed | true |
| Image / PDF cases | 11 / 7 |
| Python elapsed ms | 26193.455 |

### Memory (Python Runner)

```json
{
  "before": {
    "rss": 47075328,
    "vms": 271060992,
    "private": 271060992,
    "peak_wset": 88969216
  },
  "after": {
    "rss": 130818048,
    "vms": 341983232,
    "private": 341983232,
    "peak_wset": 497328128
  }
}
```

## Cases And Reading Order

| Case | Kind / Category | Path | Passed | Elapsed ms | Error | Expected Error |
| --- | --- | --- | --- | ---: | --- | --- |
| clear_chinese | image / clear_chinese | images/clear_chinese.png | true | 1838.328 |  |  |
| english_spaces | image / english_spaces | images/english_spaces.png | true | 1515.408 |  |  |
| mixed | image / mixed_lines | images/mixed.png | true | 1407.335 |  |  |
| punctuation | image / punctuation | images/punctuation.png | true | 1486.300 |  |  |
| grayscale | image / grayscale | images/grayscale.png | true | 1450.144 |  |  |
| jpeg | image / jpeg | images/classroom.jpg | true | 1406.071 |  |  |
| transparent | image / transparent | images/transparent.png | true | 1422.857 |  |  |
| slight_skew | image / slight_skew | images/slight_skew.png | true | 1616.184 |  |  |
| exif_orientation | image / exif_orientation | images/exif_orientation.jpg | true | 1519.454 |  |  |
| simhei | image / alternate_chinese_font | images/simhei.png | true | 1674.499 |  |  |
| light_contrast | image / light_contrast | images/light_contrast.png | true | 1439.681 |  |  |
| native_text | pdf / native_text | pdfs/native_text.pdf | true | 195.431 |  |  |
| scanned | pdf / scanned | pdfs/scanned.pdf | true | 1810.853 |  |  |
| same_page_mixed | pdf / same_page_mixed | pdfs/same_page_mixed.pdf | true | 2078.434 |  |  |
| mixed_pages | pdf / mixed_pages | pdfs/mixed_pages.pdf | true | 1899.988 |  |  |
| blank_page | pdf / blank_page | pdfs/blank_page.pdf | true | 1965.550 |  |  |
| encrypted | pdf / encrypted | pdfs/encrypted.pdf | true | 47.412 | {&#34;code&#34;:&#34;encrypted&#34;,&#34;detail&#34;:&#34;pdfinfo failed with exit code 1&#34;} | encrypted |
| corrupt | pdf / corrupt | pdfs/corrupt.pdf | true | 35.956 | {&#34;code&#34;:&#34;corrupt&#34;,&#34;detail&#34;:&#34;pdfinfo failed with exit code 1&#34;} | corrupt |

| Case | Page | Method | CER | Edits / Characters | Order Passed | Passed |
| --- | ---: | --- | ---: | --- | --- | --- |
| clear_chinese | 1 | ocr | 0.0000% | 0 / 56 | true | true |
| english_spaces | 1 | ocr | 0.0000% | 0 / 145 | true | true |
| mixed | 1 | ocr | 3.7975% | 3 / 79 | true | true |
| punctuation | 1 | ocr | 6.6667% | 6 / 90 | true | true |
| grayscale | 1 | ocr | 0.0000% | 0 / 82 | true | true |
| jpeg | 1 | ocr | 0.0000% | 0 / 85 | true | true |
| transparent | 1 | ocr | 0.0000% | 0 / 90 | true | true |
| slight_skew | 1 | ocr | 0.0000% | 0 / 86 | true | true |
| exif_orientation | 1 | ocr | 0.0000% | 0 / 82 | true | true |
| simhei | 1 | ocr | 1.1628% | 1 / 86 | true | true |
| light_contrast | 1 | ocr | 0.0000% | 0 / 84 | true | true |
| native_text | 1 | text_layer | 0.0000% | 0 / 93 | true | true |
| native_text | 2 | text_layer | 0.0000% | 0 / 88 | true | true |
| scanned | 1 | ocr | 0.0000% | 0 / 56 | true | true |
| same_page_mixed | 1 | ocr | 1.3793% | 2 / 145 | true | true |
| mixed_pages | 1 | text_layer | 0.0000% | 0 / 88 | true | true |
| mixed_pages | 2 | ocr | 0.0000% | 0 / 145 | true | true |
| blank_page | 1 | text_layer | 0.0000% | 0 / 91 | true | true |
| blank_page | 2 | text_layer | 0.0000% | 0 / 0 | true | true |
| blank_page | 3 | ocr | 0.0000% | 0 / 56 | true | true |

## OCR Configuration

```json
{
  "threads": 2,
  "det_limit_side_len": 736,
  "det_limit_type": "min",
  "det_threshold": 0.3,
  "box_threshold": 0.5,
  "unclip_ratio": 1.6,
  "dilation": true,
  "recognition_height": 48,
  "recognition_min_width": 320,
  "recognition_batch_size": 6,
  "pdf_dpi": 200,
  "blank_dark_fraction": 1e-05
}
```

## PDF Backend Metadata

```json
{
  "versions": {
    "pdfinfo": "pdfinfo version 26.09.0\r\nCopyright 2005-2026 The Poppler Developers - http://poppler.freedesktop.org\r\nCopyright 1996-2011, 2022 Glyph & Cog, LLC",
    "pdftotext": "pdftotext version 26.09.0\r\nCopyright 2005-2026 The Poppler Developers - http://poppler.freedesktop.org\r\nCopyright 1996-2011, 2022 Glyph & Cog, LLC",
    "pdftoppm": "pdftoppm version 26.09.0\r\nCopyright 2005-2026 The Poppler Developers - http://poppler.freedesktop.org\r\nCopyright 1996-2011, 2022 Glyph & Cog, LLC",
    "pdfimages": "pdfimages version 26.09.0\r\nCopyright 2005-2026 The Poppler Developers - http://poppler.freedesktop.org\r\nCopyright 1996-2011, 2022 Glyph & Cog, LLC"
  },
  "paths": {
    "pdfinfo": "D:\\GoP\\ocr_api\\tools\\poppler\\Library\\bin\\pdfinfo.exe",
    "pdftotext": "D:\\GoP\\ocr_api\\tools\\poppler\\Library\\bin\\pdftotext.exe",
    "pdftoppm": "D:\\GoP\\ocr_api\\tools\\poppler\\Library\\bin\\pdftoppm.exe",
    "pdfimages": "D:\\GoP\\ocr_api\\tools\\poppler\\Library\\bin\\pdfimages.exe"
  },
  "sha256": {
    "pdfinfo": "0824a83354a331469be7d0c2ab3691af46bef6ed89799cbdc5fb532dc4886c72",
    "pdftotext": "eedb0417a5a70eae7901151cb1a8902d7890187c4bd0535ca54e2c3924584db5",
    "pdftoppm": "0c7853d56bc7a0679417b2f84d58608c1c381c4ec712b07c8e4e29d36582f67e",
    "pdfimages": "be80837821a99cbfcbb2f3fcf4f81d575993bfd09ea96db4837067a204a23088"
  }
}
```

## Failures

None.
