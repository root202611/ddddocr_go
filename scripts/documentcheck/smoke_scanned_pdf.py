"""Dev-only OCR-005 black-box checks; run with python -B smoke_scanned_pdf.py.

Builds actual cmd/server in C: temp, uses existing models and Poppler, and stops
only its own hidden processes. No Git, downloads, fixture writes, or production
Python dependency. Imported older smoke scripts are helpers, never entrypoints.
"""

import base64
import datetime
import hashlib
import http.client
import json
import math
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time
import urllib.parse

sys.dont_write_bytecode = True
import smoke_image_api as helper
import smoke_native_pdf as native
import smoke_tika_image as tika

ROOT = Path(__file__).resolve().parents[2]
OUTPUT = ROOT / "docs/deeptutor-ocr-scanned-pdf-smoke.json"
PDF_CASES = ("native_text", "scanned", "same_page_mixed", "mixed_pages", "blank_page")
PHASES = ("disabled", "missing_pdf_backend", "enabled", "force_default")
REQUEST_TIMEOUT = 300
SERVER_TIMEOUT = 240
check = helper.check
attempt = native.attempt


def request(base, method, path, data=None, headers=None):
    """One bounded, direct loopback request, with no retry or redirect."""
    url = urllib.parse.urlsplit(base)
    conn = http.client.HTTPConnection(url.hostname, url.port, timeout=REQUEST_TIMEOUT)
    started = time.monotonic()
    try:
        conn.request(method, path, body=data, headers=headers or {})
        with conn.getresponse() as response:
            record = tika.response_record(response, started)
        record.update(method=method, path=path, request_headers=headers or {},
                      request_body_bytes=len(data) if data is not None else 0,
                      client_timeout_seconds=REQUEST_TIMEOUT)
        return record
    finally:
        conn.close()


def document(phase, base, name, data, filename, status=200, fields=None):
    body, media = helper.multipart(data, filename, fields)
    return native.json_response(phase, name, request(
        base, "POST", "/ocr/document", body, {"Content-Type": media}), status)


def raw_pdf(phase, base, name, data, status=200):
    return tika.plain_response(phase, name, request(
        base, "PUT", "/tika", data, tika.tika_headers("application/pdf", native.PDF_FILENAME)),
        status, tika.MARKDOWN if status == 200 else tika.PLAIN)


def compact(text):
    return re.sub(r"\s+", "", text)


def validate_pdf(phase, name, result, reference, boxes, force=False):
    check(phase, name + " result object", isinstance(result, dict))
    pages = result.get("pages")
    check(phase, name + " exact complete page count", isinstance(pages, list) and
          result.get("page_count") == len(pages) == len(reference))
    for index, (page, expected) in enumerate(zip(pages, reference), 1):
        label = name + " page " + str(index)
        expected_method = "ocr" if force and not expected["blank"] else expected["method"]
        check(phase, label + " ordered method", page.get("page") == index and page.get("method") == expected_method)
        height_points = 300 if "same_page_mixed" in name else 180
        width, height = math.ceil(640 * 200 / 72), math.ceil(height_points * 200 / 72)
        check(phase, label + " actual 200 DPI pixel dimensions", page.get("width") == width and page.get("height") == height)
        lines = page.get("lines")
        check(phase, label + " complete line count", isinstance(lines, list) and len(lines) == len(expected["lines"]))
        check(phase, label + " text equals ordered lines", isinstance(page.get("text"), str) and
              page["text"] == "\n".join(line.get("text", "") for line in lines))
        if expected["blank"]:
            check(phase, label + " blank retained empty text_layer", page["text"] == "" and lines == [] and page["method"] == "text_layer")
        if expected_method == "text_layer":
            check(phase, label + " exact native reference including English spaces", page["text"] == expected["text"])
        for number, line in enumerate(lines, 1):
            prefix = label + " line " + str(number)
            check(phase, prefix + " nonempty text", isinstance(line.get("text"), str) and bool(line["text"].strip()))
            check(phase, prefix + " exact keys", set(line) == ({"text", "score", "box"} if boxes else {"text", "score"}))
            if expected_method == "text_layer":
                check(phase, prefix + " explicit null native score", "score" in line and line["score"] is None)
                if boxes:
                    check(phase, prefix + " null native box", "box" in line and line["box"] is None)
            else:
                score = line.get("score")
                check(phase, prefix + " finite actual OCR score", type(score) in (int, float) and math.isfinite(score) and 0 <= score <= 1)
                if boxes:
                    box = line.get("box")
                    valid = isinstance(box, list) and len(box) == 4
                    if valid:
                        valid = all(isinstance(point, list) and len(point) == 2 and
                                    all(type(v) in (int, float) and math.isfinite(v) for v in point) and
                                    0 <= point[0] <= width and 0 <= point[1] <= height for point in box)
                    if valid:
                        valid = max(p[0] for p in box) > min(p[0] for p in box) and max(p[1] for p in box) > min(p[1] for p in box)
                    check(phase, prefix + " nondegenerate box in rendered DPI pixels", valid)
            if not boxes:
                check(phase, prefix + " box entirely omitted", "box" not in line)
        if "same_page_mixed" in name:
            # Distinct short markers check both visible blocks, once and in order;
            # this is deliberately not a full OCR CER/quality acceptance test.
            markers = ("\u5c0f\u7ec4\u5148\u6bd4\u8f83", "Readthenotes", "\u89c2\u5bdf\u65e5\u8bb0", "Weplantedthree", "\u4e0b\u5468\u518d\u6d4b\u91cf")
            text = compact(page["text"])
            for marker in markers:
                check(phase, label + " visible marker once: " + marker, text.count(marker) == 1)
            positions = [text.find(marker) for marker in markers]
            check(phase, label + " native and raster blocks in visible order without duplication", positions == sorted(positions))
    check(phase, name + " exact assembled text page order", result.get("text") == "\n\n".join(page["text"] for page in pages))
    check(phase, name + " one ordered Markdown heading per page", re.findall(r"(?m)^## Page (\d+)$", result.get("markdown", "")) == [str(i) for i in range(1, len(pages) + 1)])
    check(phase, name + " measured elapsed time", type(result.get("elapsed_ms")) is int and result["elapsed_ms"] >= 0)
    phase.setdefault("key_counts", {})[name] = {
        "result_keys": len(result), "page_keys": [len(page) for page in pages],
        "line_keys": [[len(line) for line in page["lines"]] for page in pages],
        "methods": [page["method"] for page in pages],
        "dimensions": [[page["width"], page["height"]] for page in pages],
        "native_null_scores": sum(line.get("score", "missing") is None for page in pages for line in page["lines"]),
        "ocr_numeric_scores": sum(type(line.get("score")) in (int, float) for page in pages for line in page["lines"]),
        "boxes_omitted": sum("box" not in line for page in pages for line in page["lines"]),
    }


def pdf_case(phase, base, fixtures, references, kind, boxes=True, force=False, compare_tika=True):
    name = kind + ("_force" if force else "_auto") + ("_boxes" if boxes else "_no_boxes")
    fields = {"return_boxes": str(boxes).lower()}
    if force:
        fields["ocr_mode"] = "force"
    result = document(phase, base, name, fixtures[kind], kind + ".pdf", fields=fields)
    validate_pdf(phase, name, result, references[kind], boxes, force)
    if compare_tika:
        markdown = raw_pdf(phase, base, name + "_tika", fixtures[kind])
        check(phase, name + " byte-exact Tika and JSON Markdown", markdown.encode("utf-8") == result["markdown"].encode("utf-8"))
    return result


def image_checks(phase, base, fixtures):
    native.image_checks(phase, base, fixtures)
    encoded = urllib.parse.urlencode({"image": base64.b64encode(fixtures["png"]).decode("ascii"), "return_boxes": "false"}).encode("ascii")
    result = native.json_response(phase, "png_base64", request(
        base, "POST", "/ocr/document", encoded, {"Content-Type": "application/x-www-form-urlencoded"}), 200)
    helper.validate_document(phase, "png_base64", result, boxes=False)
    file_result = json.loads(phase["requests"]["document_png"]["body"])["data"]
    check(phase, "PNG Base64 unchanged exact text scores and Markdown", result["text"] == file_result["text"] and
          result["markdown"] == file_result["markdown"] and
          [line["score"] for line in result["pages"][0]["lines"]] == [line["score"] for line in file_result["pages"][0]["lines"]])
    for path in ("/tika", "/ocr/document"):
        tika.shared_admission(phase, base, fixtures["png"], result["markdown"], path)


def error_checks(phase, base, fixtures):
    for kind in ("encrypted", "corrupt"):
        attempt(phase, kind + "_json", lambda kind=kind: document(phase, base, kind + "_json", fixtures[kind], kind + ".pdf", 422))
        attempt(phase, kind + "_tika", lambda kind=kind: raw_pdf(phase, base, kind + "_tika", fixtures[kind], 422))
    attempt(phase, "max_pages", lambda: document(phase, base, "max_pages", fixtures["native_text"], "native.pdf", 413, {"max_pages": "1"}))
    encoded = urllib.parse.urlencode({"image": base64.b64encode(fixtures["scanned"]).decode("ascii")}).encode("ascii")
    attempt(phase, "base64_pdf", lambda: native.json_response(phase, "base64_pdf", request(
        base, "POST", "/ocr/document", encoded, {"Content-Type": "application/x-www-form-urlencoded"}), 415))
    attempt(phase, "empty_json", lambda: native.json_response(phase, "empty_json", request(base, "POST", "/ocr/document", b""), 400))
    attempt(phase, "empty_tika", lambda: raw_pdf(phase, base, "empty_tika", b"", 400))


def run_phase(executable, env, temp, phase, fixtures, references, expected_legacy):
    with helper.server(executable, env, temp, phase) as (base, log_path):
        helper.envelope(phase, "health", phase["requests"]["health"], 200)

        def legacy():
            body, media = helper.multipart(fixtures["legacy"], "captcha1.png")
            result = native.json_response(phase, "legacy_ocr", request(base, "POST", "/ocr", body, {"Content-Type": media}), 200)
            check(phase, "old OCR unchanged MtJe string", result == expected_legacy == "MtJe")
        attempt(phase, "legacy", legacy)
        enabled = phase["name"] in ("enabled", "force_default")
        attempt(phase, "version", lambda: tika.version(phase, base, "version", 200 if enabled else 503))
        if not enabled:
            for kind in ("native_text", "scanned"):
                attempt(phase, kind + "_unavailable_json", lambda kind=kind: document(phase, base, kind + "_unavailable_json", fixtures[kind], kind + ".pdf", 503))
                attempt(phase, kind + "_unavailable_tika", lambda kind=kind: raw_pdf(phase, base, kind + "_unavailable_tika", fixtures[kind], 503))
            attempt(phase, "image_unavailable", lambda: document(phase, base, "image_unavailable", fixtures["png"], "mixed.png", 503))
            if phase["name"] == "missing_pdf_backend":
                log = log_path.read_text(encoding="utf-8", errors="replace")
                check(phase, "missing backend concrete startup cause", "document OCR unavailable:" in log and "smoke-missing-pdf-backend" in log)
            return
        if phase["name"] == "force_default":
            for kind in ("native_text", "mixed_pages", "blank_page"):
                def force_defaults(kind=kind):
                    auto = pdf_case(phase, base, fixtures, references, kind, compare_tika=False)
                    forced = pdf_case(phase, base, fixtures, references, kind, force=True, compare_tika=True)
                    check(phase, kind + " JSON omitted mode stays auto despite global force", [page["method"] for page in auto["pages"]] == [page["method"] for page in references[kind]])
                    check(phase, kind + " force actually changes native page methods", auto["pages"][0]["method"] == "text_layer" and forced["pages"][0]["method"] == "ocr")
                attempt(phase, kind + "_force_default", force_defaults)
            return
        for kind in PDF_CASES:
            for boxes in (True, False):
                attempt(phase, kind + "_" + str(boxes), lambda kind=kind, boxes=boxes: pdf_case(
                    phase, base, fixtures, references, kind, boxes, compare_tika=boxes))
        for kind in ("native_text", "mixed_pages", "blank_page"):
            attempt(phase, kind + "_force", lambda kind=kind: pdf_case(
                phase, base, fixtures, references, kind, force=True, compare_tika=False))
        error_checks(phase, base, fixtures)
        attempt(phase, "images_and_shared_admission", lambda: image_checks(phase, base, fixtures))
        attempt(phase, "version_after_errors", lambda: tika.version(phase, base, "version_after_errors", 200))


def load_fixtures(report):
    manifest_path = ROOT / "testdata/document/manifest.json"
    cases = {case["id"]: case for case in json.loads(manifest_path.read_text(encoding="utf-8"))["cases"]}
    fixtures = {}
    for kind in PDF_CASES + ("encrypted", "corrupt", "mixed", "jpeg"):
        case = cases[kind]
        data = (manifest_path.parent / case["path"]).read_bytes()
        if hashlib.sha256(data).hexdigest() != case["sha256"]:
            raise RuntimeError("fixture SHA-256 differs from manifest: " + kind)
        fixtures["png" if kind == "mixed" else kind] = data
    fixtures["legacy"] = (ROOT / "captcha1.png").read_bytes()
    report["fixture_sha256"] = {kind: hashlib.sha256(data).hexdigest() for kind, data in fixtures.items()}
    report["fixture_source"] = "existing project-authored fixtures, manifest SHA-256 verified; no fixture generation or edits"
    return fixtures, {kind: cases[kind]["pages"] for kind in PDF_CASES}


def main():
    report = {
        "schema_version": 1, "started_utc": datetime.datetime.now(datetime.timezone.utc).isoformat(),
        "source_commit": "37beb0c", "source_commit_provenance": "user-supplied approved OCR-004 base; Git not invoked",
        "source_scope": "working tree including parallel OCR-005 production/service/test changes",
        "scope": "actual local cmd/server scanned/mixed PDF JSON and Tika protocol black-box checks",
        "not_claimed": ["full corpus CER qualification", "NAS or real DeepTutor acceptance", "release packaging", "endurance testing"],
        "build_env": dict(helper.BUILD_ENV), "client_timeout_seconds": REQUEST_TIMEOUT,
        "script_sha256": hashlib.sha256(Path(__file__).read_bytes()).hexdigest(),
        "server_document_timeout_seconds": SERVER_TIMEOUT, "client_retries": 0,
        "startup_health_polling_only": True, "all_passed": False, "phases": [],
    }
    try:
        fixtures, references = load_fixtures(report)
        catalog = json.loads((ROOT / "scripts/documentcheck/resources.json").read_text(encoding="utf-8"))
        models = {key: str((ROOT / item["path"]).resolve()) for key, item in catalog["models"].items()}
        baseline = json.loads((ROOT / "docs/deeptutor-ocr-legacy-baseline.json").read_text(encoding="utf-8"))
        expected_legacy = baseline["ocr_file"]["body"]["data"]
        temp_root = Path(os.environ["LOCALAPPDATA"]) / "Temp" if os.name == "nt" else Path(tempfile.gettempdir())
        if os.name == "nt" and temp_root.drive.lower() != "c:":
            raise RuntimeError("build temp must be on C:")
        try:
            with tempfile.TemporaryDirectory(prefix="ocr-scanned-pdf-smoke-", dir=temp_root) as directory:
                temp = Path(directory)
                executable = temp / ("server.exe" if os.name == "nt" else "server")
                report["build_output_drive"] = temp.drive
                result = subprocess.run(["go", "build", "-o", str(executable), "./cmd/server"], cwd=ROOT,
                                        env=native.fresh_environment(temp), capture_output=True, text=True,
                                        timeout=120, creationflags=helper.HIDDEN)
                report["build_exit_code"] = result.returncode
                if result.returncode:
                    raise RuntimeError("Go build failed: " + (result.stderr + result.stdout)[-4000:])
                report["binary_sha256"] = hashlib.sha256(executable.read_bytes()).hexdigest()
                for name in PHASES:
                    phase = {"name": name, "requests": {}, "passed": False, "ocr_environment_reset": True}
                    report["phases"].append(phase)
                    env = native.fresh_environment(temp)
                    env.update(native.PDF_CONFIG)
                    env.update(OCR_DOCUMENT_TIMEOUT_SECONDS=str(SERVER_TIMEOUT),
                               OCR_DET_MODEL_PATH=models["det"], OCR_REC_MODEL_PATH=models["rec"], OCR_KEYS_PATH=models["keys"])
                    if name != "disabled":
                        env["OCR_DOCUMENT_ENABLED"] = "true"
                    if name == "missing_pdf_backend":
                        env["OCR_PDF_BACKEND_PATH"] = str(temp / "smoke-missing-pdf-backend")
                    if name == "force_default":
                        env["OCR_PDF_MODE"] = "force"
                    phase["pdf_config"] = {key: env[key] for key in native.PDF_CONFIG}
                    phase["document_enabled_environment"] = env.get("OCR_DOCUMENT_ENABLED")
                    try:
                        run_phase(executable, env, temp, phase, fixtures, references, expected_legacy)
                    except Exception as error:
                        phase.setdefault("failures", []).append({"case": "phase", "error": type(error).__name__ + ": " + str(error)})
                    phase["passed"] = phase.get("owned_process_stopped", False) and not phase.get("failures") and all(item["passed"] for item in phase.get("checks", []))
                    print(name + ": " + ("PASS" if phase["passed"] else "FAIL"), flush=True)
        finally:
            if "temp" in locals():
                report["temporary_directory_removed"] = not temp.exists()
        report["checks_total"] = sum(len(phase.get("checks", [])) for phase in report["phases"])
        report["checks_failed"] = sum(not item["passed"] for phase in report["phases"] for item in phase.get("checks", []))
        report["all_passed"] = len(report["phases"]) == len(PHASES) and all(phase["passed"] for phase in report["phases"]) and report.get("temporary_directory_removed", False)
    except Exception as error:
        report["error"] = type(error).__name__ + ": " + str(error)
    report["finished_utc"] = datetime.datetime.now(datetime.timezone.utc).isoformat()
    OUTPUT.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print("all_passed=" + str(report["all_passed"]) + "; report=" + str(OUTPUT))
    return 0 if report["all_passed"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
