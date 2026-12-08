"""Dev-only OCR-004 black-box checks against actual, owned cmd/server processes.

Run: python -B scripts/documentcheck/smoke_native_pdf.py
No downloads, Git, production Python dependency, or on-disk generated fixtures.
Only existing local models and the qualified native Poppler backend are used.
"""

import base64
import datetime
import hashlib
import importlib.util
import io
import json
import math
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import urllib.parse

sys.dont_write_bytecode = True
import smoke_image_api as helper
import smoke_tika_image as tika


ROOT = Path(__file__).resolve().parents[2]
OUTPUT = ROOT / "docs/deeptutor-ocr-native-pdf-smoke.json"
BUILD_ENV = dict(helper.BUILD_ENV)
PDF_CONFIG = {"OCR_PDF_BACKEND_PATH": str(ROOT / "tools/poppler"),
              "OCR_PDF_DPI": "200", "OCR_PDF_MODE": "auto",
              "OCR_MAX_TEMP_BYTES": str(256 << 20)}
PDF_FILENAME = "attachment; filename*=UTF-8''" + urllib.parse.quote("\u4e2d\u6587\u8bfe\u5802.pdf")


def check(phase, name, condition):
    helper.check(phase, name, condition)


def attempt(phase, label, function):
    """Keep independent failures visible; never resend a failed HTTP request."""
    try:
        function()
    except Exception as error:
        phase.setdefault("failures", []).append({"case": label, "error": type(error).__name__ + ": " + str(error)})


def canonical(text):
    # Permit exactly one terminal LF, not general whitespace/space normalization.
    return text[:-1] if text.endswith("\n") else text


def ascii_blank_middle_pdf():
    """Create a proper-xref, uncompressed three-page PDF entirely in memory."""
    objects = [b"<< /Type /Catalog /Pages 2 0 R >>",
               b"<< /Type /Pages /Kids [4 0 R 6 0 R 8 0 R] /Count 3 >>",
               b"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"]
    for page, text in enumerate(("Hello one", "", "Hello three")):
        content_id = 5 + page * 2
        objects.append(("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 640 180] "
                        "/Resources << /Font << /F1 3 0 R >> >> /Contents "
                        + str(content_id) + " 0 R >>").encode("ascii"))
        stream = ("BT /F1 18 Tf 30 120 Td (" + text + ") Tj ET\n").encode("ascii") if text else b""
        objects.append(b"<< /Length " + str(len(stream)).encode("ascii") + b" >>\nstream\n" + stream + b"endstream")
    output = bytearray(b"%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
    offsets = [0]
    for number, obj in enumerate(objects, 1):
        offsets.append(len(output))
        output.extend(str(number).encode("ascii") + b" 0 obj\n" + obj + b"\nendobj\n")
    xref = len(output)
    output.extend(("xref\n0 " + str(len(offsets)) + "\n0000000000 65535 f \n").encode("ascii"))
    for offset in offsets[1:]:
        output.extend((f"{offset:010d} 00000 n \n").encode("ascii"))
    output.extend(("trailer\n<< /Size " + str(len(offsets)) + " /Root 1 0 R >>\nstartxref\n"
                   + str(xref) + "\n%%EOF\n").encode("ascii"))
    return bytes(output)


def fresh_environment(temp):
    env = {key: value for key, value in os.environ.items() if not key.upper().startswith("OCR_")}
    env.update(BUILD_ENV)
    env.update(OCR_MODEL_PATH=str(ROOT / "common_old.onnx"),
               OCR_CHARSET_PATH=str(ROOT / "common_old.charset.json"),
               ORT_LIB_PATH=str(ROOT / "onnxruntime.dll"), GIN_MODE="release",
               TMP=str(temp), TEMP=str(temp), TMPDIR=str(temp), GOTMPDIR=str(temp))
    return env


def json_response(phase, name, response, status):
    phase["requests"][name] = response
    check(phase, name + " HTTP status", response["http_status"] == status)
    check(phase, name + " JSON media type", response["content_type"] == "application/json; charset=utf-8")
    payload = json.loads(response["body"])
    check(phase, name + " envelope code", isinstance(payload, dict) and payload.get("code") == status)
    check(phase, name + " nonempty message", isinstance(payload.get("message"), str) and bool(payload["message"]))
    if status != 200:
        check(phase, name + " entire document fails, no partial data", "data" in payload and payload["data"] is None)
        message = payload["message"]
        check(phase, name + " safe short diagnostic", len(message) < 512 and not any(
            value in message.lower() for value in (str(ROOT).lower(), "smoke-missing", ".onnx", "panic:", "goroutine", "c:\\", "d:\\")))
    return payload.get("data")


def document(phase, base, name, data, filename, status=200, fields=None):
    body, media = helper.multipart(data, filename, fields)
    response = tika.request(base, "POST", "/ocr/document", body, {"Content-Type": media})
    return json_response(phase, name, response, status)


def raw_pdf(phase, base, name, data, status=200, disposition=PDF_FILENAME):
    return tika.plain_response(phase, name, tika.request(
        base, "PUT", "/tika", data, tika.tika_headers("application/pdf", disposition)),
        status, tika.MARKDOWN if status == 200 else tika.PLAIN)


def validate_native(phase, name, result, references, boxes):
    check(phase, name + " result object", isinstance(result, dict))
    pages = result.get("pages")
    check(phase, name + " complete page count", result.get("page_count") == len(references)
          and isinstance(pages, list) and len(pages) == len(references))
    expected_texts = [canonical(page["text"]) for page in references]
    expected_markdown = []
    for number, (page, reference) in enumerate(zip(pages, references), 1):
        label = name + " page " + str(number)
        check(phase, label + " ordered number", page.get("page") == number)
        check(phase, label + " native method", page.get("method") == "text_layer")
        check(phase, label + " 200 DPI dimensions ceil(points*dpi/72)",
              page.get("width") == math.ceil(640 * 200 / 72) == 1778 and
              page.get("height") == math.ceil(180 * 200 / 72) == 500)
        check(phase, label + " exact reference text, only terminal LF allowed",
              isinstance(page.get("text"), str) and canonical(page["text"]) == expected_texts[number - 1])
        lines = page.get("lines")
        check(phase, label + " reference line count", isinstance(lines, list) and len(lines) == len(reference["lines"]))
        for index, (line, text) in enumerate(zip(lines, reference["lines"])):
            prefix = label + " line " + str(index + 1)
            check(phase, prefix + " exact text including English spaces", line.get("text") == text)
            check(phase, prefix + " explicit null score", "score" in line and line["score"] is None)
            check(phase, prefix + " null box" if boxes else prefix + " box omitted",
                  ("box" in line and line["box"] is None) if boxes else "box" not in line)
            check(phase, prefix + " exact line keys", set(line) == ({"text", "score", "box"} if boxes else {"text", "score"}))
        if not reference["lines"]:
            check(phase, label + " truly empty preserved page", page["text"] == "" and lines == [])
        expected_markdown.append("## Page " + str(number) + ("\n\n" + expected_texts[number - 1] if expected_texts[number - 1] else ""))
    check(phase, name + " exact text in page order separated by blank line",
          isinstance(result.get("text"), str) and canonical(result["text"]) == "\n\n".join(expected_texts))
    check(phase, name + " exact Markdown headings, text and spaces",
          isinstance(result.get("markdown"), str) and canonical(result["markdown"]) == "\n\n".join(expected_markdown))
    check(phase, name + " valid measured elapsed time", type(result.get("elapsed_ms")) is int and result["elapsed_ms"] >= 0)
    phase.setdefault("key_counts", {})[name] = {
        "result": len(result), "pages": len(pages), "page_keys": [len(page) for page in pages],
        "line_keys": [[len(line) for line in page["lines"]] for page in pages],
        "scores_null": sum(line.get("score", "missing") is None for page in pages for line in page["lines"]),
        "boxes_null": sum("box" in line and line["box"] is None for page in pages for line in page["lines"]),
        "boxes_omitted": sum("box" not in line for page in pages for line in page["lines"]),
    }


def successful_pdf(phase, base, name, data, references, boxes):
    result = document(phase, base, name, data, "native_text.pdf", fields={"return_boxes": str(boxes).lower()})
    validate_native(phase, name, result, references, boxes)
    markdown = raw_pdf(phase, base, name + "_tika_rfc5987_chinese", data)
    check(phase, name + " Tika byte-exact JSON Markdown", markdown.encode("utf-8") == result["markdown"].encode("utf-8"))


def image_checks(phase, base, fixtures):
    for kind, filename in (("png", "mixed.png"), ("jpeg", "classroom.jpg")):
        result = document(phase, base, "document_" + kind, fixtures[kind], filename,
                          fields={"return_boxes": "true"})
        helper.validate_document(phase, "document_" + kind, result, boxes=True)
        markdown = tika.plain_response(phase, "tika_" + kind, tika.request(
            base, "PUT", "/tika", fixtures[kind], tika.tika_headers()), 200, tika.MARKDOWN)
        check(phase, kind + " unchanged image JSON/Tika Markdown", markdown == result["markdown"])


def unavailable_checks(phase, base, fixtures, log_path):
    document(phase, base, "native_document_unavailable", fixtures["native_text"], "native.pdf", 503)
    raw_pdf(phase, base, "native_tika_unavailable", fixtures["native_text"], 503)
    document(phase, base, "image_document_unavailable", fixtures["png"], "mixed.png", 503)
    if phase["name"] != "disabled":
        log = log_path.read_text(encoding="utf-8", errors="replace")
        cause = "smoke-missing-pdf-backend" if phase["name"] == "missing_pdf_backend" else "OCR_PDF_DPI"
        check(phase, "startup records concrete PDF failure cause", "document OCR unavailable:" in log and cause in log)


def enabled_checks(phase, base, fixtures, native_reference):
    for boxes in (True, False):
        name = "native_boxes_" + str(boxes).lower()
        attempt(phase, name, lambda name=name, boxes=boxes: successful_pdf(
            phase, base, name, fixtures["native_text"], native_reference, boxes))
    blank_reference = [{"text": text, "lines": [text] if text else []}
                       for text in ("Hello one", "", "Hello three")]
    attempt(phase, "ascii_blank_middle", lambda: successful_pdf(
        phase, base, "ascii_blank_middle", fixtures["ascii_blank_middle"], blank_reference, True))
    methods = {"scanned": ["ocr"], "same_page_mixed": ["ocr"],
               "mixed_pages": ["text_layer", "ocr"], "blank_page": ["text_layer", "text_layer", "ocr"]}
    def scanned_regression(name):
        result = document(phase, base, name + "_json", fixtures[name], name + ".pdf", 200)
        check(phase, name + " current OCR-005 strategy", [page["method"] for page in result["pages"]] == methods[name])
        markdown = raw_pdf(phase, base, name + "_tika", fixtures[name], 200)
        check(phase, name + " JSON/Tika Markdown parity", markdown == result["markdown"])
    for name in methods:
        attempt(phase, name, lambda name=name: scanned_regression(name))
    for name in ("encrypted", "corrupt", "empty_password_encrypted"):
        if name not in fixtures:
            continue
        attempt(phase, name + "_json", lambda name=name: document(phase, base, name + "_json", fixtures[name], name + ".pdf", 422))
        attempt(phase, name + "_tika", lambda name=name: raw_pdf(phase, base, name + "_tika", fixtures[name], 422))
    attempt(phase, "max_pages_one", lambda: document(phase, base, "max_pages_one", fixtures["native_text"], "native.pdf", 413, {"max_pages": "1"}))
    def force_regression():
        result = document(phase, base, "force_pdf", fixtures["native_text"], "native.pdf", 200, {"ocr_mode": "force"})
        check(phase, "OCR-005 force renders both native pages", [page["method"] for page in result["pages"]] == ["ocr", "ocr"])
    attempt(phase, "force_pdf", force_regression)

    def base64_pdf():
        encoded = urllib.parse.urlencode({"image": base64.b64encode(fixtures["native_text"]).decode("ascii")}).encode("ascii")
        json_response(phase, "base64_image_field_rejects_pdf", tika.request(
            base, "POST", "/ocr/document", encoded, {"Content-Type": "application/x-www-form-urlencoded"}), 415)
    attempt(phase, "base64_pdf", base64_pdf)
    attempt(phase, "images_unchanged", lambda: image_checks(phase, base, fixtures))
    attempt(phase, "version_after_errors", lambda: tika.version(phase, base, "version_after_errors", 200))


def run_phase(executable, env, temp, phase, fixtures, expected_legacy, native_reference):
    with helper.server(executable, env, temp, phase) as (base, log_path):
        helper.envelope(phase, "health", phase["requests"]["health"], 200)

        def legacy():
            body, media = helper.multipart(fixtures["legacy"], "captcha1.png")
            data = json_response(phase, "legacy_ocr", tika.request(base, "POST", "/ocr", body, {"Content-Type": media}), 200)
            check(phase, "old OCR unchanged MtJe baseline", isinstance(data, str) and data == expected_legacy == "MtJe")
        attempt(phase, "legacy_ocr", legacy)
        enabled = phase["name"] == "enabled"
        attempt(phase, "version", lambda: tika.version(phase, base, "version", 200 if enabled else 503))
        if enabled:
            enabled_checks(phase, base, fixtures, native_reference)
        else:
            attempt(phase, "unavailable", lambda: unavailable_checks(phase, base, fixtures, log_path))


def load_fixtures(report):
    manifest = json.loads((ROOT / "testdata/document/manifest.json").read_text(encoding="utf-8"))
    cases = {case["id"]: case for case in manifest["cases"]}
    fixtures = {}
    for name in ("native_text", "scanned", "same_page_mixed", "mixed_pages", "blank_page", "encrypted", "corrupt", "mixed", "jpeg"):
        data = (ROOT / "testdata/document" / cases[name]["path"]).read_bytes()
        if hashlib.sha256(data).hexdigest() != cases[name]["sha256"]:
            raise RuntimeError("fixture hash differs from manifest: " + name)
        fixtures["png" if name == "mixed" else name] = data
    fixtures["legacy"] = (ROOT / "captcha1.png").read_bytes()
    fixtures["ascii_blank_middle"] = ascii_blank_middle_pdf()
    report["generated_pdf"] = {"source": "stdlib in-memory proper xref, no fixture write",
                               "page_texts": ["Hello one", "", "Hello three"], "page_points": [640, 180]}
    report["empty_password_encrypted"] = {"status": "skipped", "reason": "optional preinstalled dev-only pypdf unavailable"}
    if importlib.util.find_spec("pypdf") is not None:
        from pypdf import PdfReader, PdfWriter
        reader = PdfReader(io.BytesIO(fixtures["ascii_blank_middle"]))
        writer = PdfWriter()
        for page in reader.pages:
            writer.add_page(page)
        writer.encrypt(user_password="", owner_password="smoke-owner-only", algorithm="RC4-128")
        output = io.BytesIO()
        writer.write(output)
        fixtures["empty_password_encrypted"] = output.getvalue()
        report["empty_password_encrypted"] = {"status": "included", "source": "preinstalled dev-only pypdf, in-memory"}
    report["fixture_sha256"] = {name: hashlib.sha256(data).hexdigest() for name, data in fixtures.items()}
    return fixtures, cases["native_text"]["pages"]


def main():
    report = {
        "schema_version": 1, "started_utc": datetime.datetime.now(datetime.timezone.utc).isoformat(),
        "source_commit": "37beb0c", "source_commit_provenance": "reviewed OCR-004 base; Git not invoked",
        "source_scope": "working tree including OCR-005 per-page scanned/mixed PDF OCR",
        "scope": "actual local cmd/server native-text PDF JSON and Tika protocol checks",
        "not_claimed": ["full PDF acceptance", "NAS or real DeepTutor acceptance", "OCR corpus quality", "clean-machine release packaging"],
        "build_env": BUILD_ENV, "pdf_config": PDF_CONFIG, "client_retries": 0,
        "startup_health_polling_only": True, "all_passed": False, "phases": [],
    }
    try:
        fixtures, native_reference = load_fixtures(report)
        catalog = json.loads((ROOT / "scripts/documentcheck/resources.json").read_text(encoding="utf-8"))
        models = {key: str((ROOT / value["path"]).resolve()) for key, value in catalog["models"].items()}
        baseline = json.loads((ROOT / "docs/deeptutor-ocr-legacy-baseline.json").read_text(encoding="utf-8"))
        expected_legacy = baseline["ocr_file"]["body"]["data"]
        temp_root = Path(os.environ["LOCALAPPDATA"]) / "Temp" if os.name == "nt" else Path(tempfile.gettempdir())
        if os.name == "nt" and temp_root.drive.lower() != "c:":
            raise RuntimeError("system temp must be on C: for the disk-constrained build")
        try:
            with tempfile.TemporaryDirectory(prefix="ocr-native-pdf-smoke-", dir=temp_root) as directory:
                temp = Path(directory)
                executable = temp / ("server.exe" if os.name == "nt" else "server")
                report["build_output_drive"] = temp.drive
                result = subprocess.run(["go", "build", "-o", str(executable), "./cmd/server"],
                                        cwd=ROOT, env=fresh_environment(temp), capture_output=True, text=True,
                                        timeout=120, creationflags=helper.HIDDEN)
                report["build_exit_code"] = result.returncode
                if result.returncode:
                    raise RuntimeError("Go build failed: " + (result.stderr + result.stdout)[-4000:])
                report["binary_sha256"] = hashlib.sha256(executable.read_bytes()).hexdigest()
                for name in ("disabled", "missing_pdf_backend", "enabled", "invalid_pdf_dpi"):
                    phase = {"name": name, "requests": {}, "passed": False, "ocr_environment_reset": True}
                    report["phases"].append(phase)
                    env = fresh_environment(temp)
                    env.update(PDF_CONFIG)
                    env.update(OCR_DOCUMENT_ENABLED="false" if name == "disabled" else "true",
                               OCR_DET_MODEL_PATH=models["det"], OCR_REC_MODEL_PATH=models["rec"], OCR_KEYS_PATH=models["keys"])
                    if name == "missing_pdf_backend":
                        env["OCR_PDF_BACKEND_PATH"] = str(temp / "smoke-missing-pdf-backend")
                    if name == "invalid_pdf_dpi":
                        env["OCR_PDF_DPI"] = "99"
                    phase["pdf_config"] = {key: env[key] for key in PDF_CONFIG}
                    try:
                        run_phase(executable, env, temp, phase, fixtures, expected_legacy, native_reference)
                    except Exception as error:
                        phase.setdefault("failures", []).append({"case": "phase", "error": type(error).__name__ + ": " + str(error)})
                    phase["passed"] = phase.get("owned_process_stopped", False) and not phase.get("failures") and all(c["passed"] for c in phase.get("checks", []))
                    print(name + ": " + ("PASS" if phase["passed"] else "FAIL"), flush=True)
        finally:
            if "temp" in locals():
                report["temporary_directory_removed"] = not temp.exists()
        report["checks_total"] = sum(len(phase.get("checks", [])) for phase in report["phases"])
        report["checks_failed"] = sum(not check["passed"] for phase in report["phases"] for check in phase.get("checks", []))
        report["all_passed"] = len(report["phases"]) == 4 and all(phase["passed"] for phase in report["phases"]) and report.get("temporary_directory_removed", False)
    except Exception as error:
        report["error"] = type(error).__name__ + ": " + str(error)
    report["finished_utc"] = datetime.datetime.now(datetime.timezone.utc).isoformat()
    OUTPUT.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print("all_passed=" + str(report["all_passed"]) + "; report=" + str(OUTPUT))
    return 0 if report["all_passed"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
