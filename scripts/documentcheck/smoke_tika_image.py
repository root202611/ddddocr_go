"""Dev-only image subset of the DeepTutor v1.7.5 Tika wire protocol.

Run: python -B scripts/documentcheck/smoke_tika_image.py
Standard library only; uses existing local models/DLL and owned hidden servers.
Not a complete Tika implementation or a real NAS/DeepTutor acceptance test.
"""

import datetime
import hashlib
import http.client
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time
import urllib.parse

# Keep verification runs from leaving bytecode in the source tree.
sys.dont_write_bytecode = True
import smoke_image_api as helper


ROOT = Path(__file__).resolve().parents[2]
OUTPUT = ROOT / "docs/deeptutor-ocr-tika-image-smoke.json"
BUILD_ENV = dict(helper.BUILD_ENV)
VERSION = "4.0.0-ocr-api"
PLAIN = "text/plain; charset=utf-8"
MARKDOWN = "text/markdown; charset=utf-8"
FILENAME = "attachment; filename*=UTF-8''" + urllib.parse.quote("\u4e2d\u6587\u8bfe\u5802.png")


def response_record(response, started):
    raw = response.read()
    return {
        "http_status": response.status,
        "content_type": response.getheader("Content-Type"),
        "retry_after": response.getheader("Retry-After"),
        "body": raw.decode("utf-8", errors="strict"),
        "body_bytes": len(raw), "body_sha256": hashlib.sha256(raw).hexdigest(),
        "has_utf8_bom": raw.startswith(b"\xef\xbb\xbf"),
        "duration_ms": round((time.monotonic() - started) * 1000, 2),
    }


def connection(base):
    url = urllib.parse.urlsplit(base)
    return http.client.HTTPConnection(url.hostname, url.port, timeout=15)


def request(base, method, path, data=None, headers=None):
    # One request only, no proxy, redirects, or client-side retries.
    conn = connection(base)
    started = time.monotonic()
    try:
        conn.request(method, path, body=data, headers=headers or {})
        with conn.getresponse() as response:
            record = response_record(response, started)
        record["method"], record["path"] = method, path
        record["request_headers"] = headers or {}
        record["request_body_bytes"] = len(data) if data is not None else 0
        return record
    finally:
        conn.close()


def check(phase, name, condition):
    helper.check(phase, name, condition)


def plain_response(phase, name, response, status, media=PLAIN):
    phase["requests"][name] = response
    check(phase, name + " HTTP status", response["http_status"] == status)
    check(phase, name + " content type", response["content_type"] == media)
    check(phase, name + " no UTF-8 BOM", not response["has_utf8_bom"])
    text = response["body"]
    check(phase, name + " nonempty UTF-8 text", bool(text))
    try:
        json.loads(text)
    except json.JSONDecodeError:
        is_json = False
    else:
        is_json = True
    check(phase, name + " not a JSON envelope", not is_json)
    if status != 200:
        check(phase, name + " short error", len(text) < 512)
        lower = text.lower()
        check(phase, name + " no local paths or internal errors", not (
            re.search(r"[a-z]:[\\/]", lower) or "\\\\" in text or
            any(token in lower for token in (
                str(ROOT).lower(), "smoke-missing", ".onnx", "traceback", "goroutine",
                "panic:", "/users/", "/home/", "/tmp/", "onnxruntime.dll"))))
    return text


def version(phase, base, name, expected):
    text = plain_response(phase, name, request(base, "GET", "/version"), expected)
    if expected == 200:
        check(phase, name + " exact protocol version", text == VERSION)


def document(phase, base, name, image, filename):
    body, media = helper.multipart(image, filename)
    response = request(base, "POST", "/ocr/document", body, {"Content-Type": media})
    phase["requests"][name] = response
    check(phase, name + " HTTP 200", response["http_status"] == 200)
    parsed = json.loads(response["body"])
    check(phase, name + " JSON envelope", parsed.get("code") == 200 and isinstance(parsed.get("data"), dict))
    result = parsed["data"]
    check(phase, name + " nonempty markdown", isinstance(result.get("markdown"), str) and bool(result["markdown"]))
    return result["markdown"]


def tika_headers(media="application/octet-stream", disposition=None):
    headers = {"Content-Type": media, "Accept": "text/plain"}
    if disposition is not None:
        headers["Content-Disposition"] = disposition
    return headers


def shared_admission(phase, base, image, expected_markdown, held_path):
    """Hold a real upload in its read phase; never retry admission requests."""
    if held_path == "/tika":
        body, headers, held_method = image, tika_headers(disposition=FILENAME), "PUT"
        rejected_body, media = helper.multipart(image, "mixed.png")
        rejected_headers = {"Content-Type": media}
        rejected_path, rejected_method = "/ocr/document", "POST"
    else:
        body, media = helper.multipart(image, "mixed.png")
        headers, held_method = {"Content-Type": media}, "POST"
        rejected_body, rejected_headers = image, tika_headers()
        rejected_path, rejected_method = "/tika", "PUT"
    label = "held_" + held_path.strip("/").replace("/", "_")
    conn = connection(base)
    started = time.monotonic()
    try:
        conn.putrequest(held_method, held_path)
        for key, value in dict(headers, **{"Content-Length": str(len(body))}).items():
            conn.putheader(key, value)
        conn.endheaders()
        conn.send(body[:1])
        # A single bounded settling interval, not a retry/probe loop. The upload
        # cannot finish or release its admission while its remaining bytes wait.
        time.sleep(0.15)
        version(phase, base, label + "_version_while_busy", 200)
        rejected = request(base, rejected_method, rejected_path, rejected_body, rejected_headers)
        name = label + "_other_interface_busy"
        phase["requests"][name] = rejected
        check(phase, name + " HTTP 429", rejected["http_status"] == 429)
        retry = rejected["retry_after"]
        check(phase, name + " positive Retry-After", isinstance(retry, str) and retry.isdigit() and int(retry) > 0)
        if rejected_path == "/tika":
            plain_response(phase, name, rejected, 429)
        else:
            payload = json.loads(rejected["body"])
            check(phase, name + " legacy document error envelope", payload.get("code") == 429 and payload.get("data", "missing") is None)
        conn.send(body[1:])
        with conn.getresponse() as response:
            completed = response_record(response, started)
        phase["requests"][label + "_completed"] = completed
        check(phase, label + " pair is exactly one 200 and one 429", sorted([completed["http_status"], rejected["http_status"]]) == [200, 429])
        if held_path == "/tika":
            markdown = plain_response(phase, label + "_completed", completed, 200, MARKDOWN)
        else:
            payload = json.loads(completed["body"])
            check(phase, label + " completed envelope", payload.get("code") == 200)
            markdown = payload["data"]["markdown"]
        check(phase, label + " completed markdown unchanged", markdown == expected_markdown)
    finally:
        conn.close()


def run_phase(executable, env, temp, phase, fixtures, expected_legacy):
    with helper.server(executable, env, temp, phase) as (base, log_path):
        helper.envelope(phase, "health", phase["requests"]["health"], 200)
        legacy_body, media = helper.multipart(fixtures["legacy"], "captcha1.png")
        legacy = request(base, "POST", "/ocr", legacy_body, {"Content-Type": media})
        phase["requests"]["legacy_ocr"] = legacy
        check(phase, "legacy OCR HTTP 200", legacy["http_status"] == 200)
        payload = json.loads(legacy["body"])
        check(phase, "legacy OCR keeps MtJe string envelope", payload.get("code") == 200 and payload.get("data") == expected_legacy == "MtJe")
        enabled = phase["name"] == "enabled"
        version(phase, base, "version", 200 if enabled else 503)
        if not enabled:
            plain_response(phase, "tika_unavailable", request(base, "PUT", "/tika", fixtures["png"], tika_headers(disposition=FILENAME)), 503)
            body, media = helper.multipart(fixtures["png"], "mixed.png")
            response = request(base, "POST", "/ocr/document", body, {"Content-Type": media})
            phase["requests"]["document_unavailable"] = response
            check(phase, "document shares unavailable service", response["http_status"] == 503 and json.loads(response["body"]).get("code") == 503)
            if phase["name"] == "invalid_models":
                log = log_path.read_text(encoding="utf-8", errors="replace")
                check(phase, "bad model has concrete local diagnostic", "document OCR unavailable:" in log and "smoke-missing-det.onnx" in log)
            return
        markdowns = {}
        for kind, filename, media in (("png", "mixed.png", "image/png"), ("jpeg", "classroom.jpg", "image/jpeg")):
            image = fixtures[kind]
            expected = document(phase, base, "document_" + kind, image, filename)
            markdowns[kind] = expected
            cases = (
                ("octet_chinese", tika_headers(disposition=FILENAME)),
                ("mime_no_filename", tika_headers(media)),
                ("octet_no_filename", tika_headers()),
                ("disguised_extension", tika_headers(disposition='attachment; filename="pretend.pdf"')),
            )
            for suffix, headers in cases:
                name = "tika_" + kind + "_" + suffix
                actual = plain_response(phase, name, request(base, "PUT", "/tika", image, headers), 200, MARKDOWN)
                check(phase, name + " byte-exact document markdown", actual.encode("utf-8") == expected.encode("utf-8"))
        native_pdf = request(base, "PUT", "/tika", fixtures["pdf"], tika_headers(disposition='attachment; filename="pretend.png"'))
        native_markdown = plain_response(phase, "tika_native_pdf", native_pdf, 200, MARKDOWN)
        check(phase, "OCR-004 native PDF has both pages", "## Page 1" in native_markdown and "## Page 2" in native_markdown)
        for name, data, status, disposition in (
            ("empty", b"", 400, FILENAME),
            ("corrupt_png", b"\x89PNG\r\n\x1a\ntruncated", 422, FILENAME),
            ("gif", b"GIF89a\x01\x00\x01\x00\x00\x00\x00;", 415, 'attachment; filename="pretend.png"'),
        ):
            plain_response(phase, "tika_" + name, request(base, "PUT", "/tika", data, tika_headers(disposition=disposition)), status)
        for path in ("/tika", "/ocr/document"):
            shared_admission(phase, base, fixtures["png"], markdowns["png"], path)
        version(phase, base, "version_after_concurrency", 200)


def fresh_environment(temp):
    env = {key: value for key, value in os.environ.items() if not key.upper().startswith("OCR_")}
    env.update(BUILD_ENV)
    env.update(
        OCR_MODEL_PATH=str(ROOT / "common_old.onnx"),
        OCR_CHARSET_PATH=str(ROOT / "common_old.charset.json"),
        ORT_LIB_PATH=str(ROOT / "onnxruntime.dll"), GIN_MODE="release",
        OCR_PDF_BACKEND_PATH=str(ROOT / "tools/poppler"),
        TMP=str(temp), TEMP=str(temp), TMPDIR=str(temp), GOTMPDIR=str(temp),
    )
    return env


def main():
    report = {
        "schema_version": 1, "started_utc": datetime.datetime.now(datetime.timezone.utc).isoformat(),
        "source_commit": "51716c4", "source_commit_provenance": "reviewed OCR-003 base; Git not invoked",
        "source_scope": "working tree including OCR-004 native PDF and shared Version/Tika/image routes",
        "scope": "local owned cmd/server processes; PNG/JPEG Tika protocol subset only",
        "not_claimed": ["complete Apache Tika", "real NAS or DeepTutor integration acceptance", "scanned/mixed PDF support", "OCR corpus quality acceptance"],
        "protocol_reference": "supplied spec 3.3/3.4; DeepTutor v1.7.5 call shape",
        "build_env": BUILD_ENV, "client_retries": 0,
        "startup_health_polling_only": True, "all_passed": False, "phases": [],
    }
    try:
        catalog = json.loads((ROOT / "scripts/documentcheck/resources.json").read_text(encoding="utf-8"))
        model_paths = {key: str((ROOT / value["path"]).resolve()) for key, value in catalog["models"].items()}
        fixtures = {"png": (ROOT / "testdata/document/images/mixed.png").read_bytes(),
                    "jpeg": (ROOT / "testdata/document/images/classroom.jpg").read_bytes(),
                    "legacy": (ROOT / "captcha1.png").read_bytes(),
                    "pdf": (ROOT / "testdata/document/pdfs/native_text.pdf").read_bytes()}
        report["fixture_sha256"] = {name: hashlib.sha256(data).hexdigest() for name, data in fixtures.items()}
        baseline = json.loads((ROOT / "docs/deeptutor-ocr-legacy-baseline.json").read_text(encoding="utf-8"))
        expected_legacy = baseline["ocr_file"]["body"]["data"]
        temp_root = Path(os.environ["LOCALAPPDATA"]) / "Temp" if os.name == "nt" else Path(tempfile.gettempdir())
        if os.name == "nt" and temp_root.drive.lower() != "c:":
            raise RuntimeError("system temp must be on C: for the disk-constrained build")
        try:
            with tempfile.TemporaryDirectory(prefix="ocr-tika-image-smoke-", dir=temp_root) as directory:
                temp = Path(directory)
                executable = temp / ("server.exe" if os.name == "nt" else "server")
                report["build_output_drive"] = temp.drive
                result = subprocess.run(
                    ["go", "build", "-o", str(executable), "./cmd/server"], cwd=ROOT,
                    env=fresh_environment(temp), capture_output=True, text=True, timeout=120,
                    creationflags=helper.HIDDEN,
                )
                report["build_exit_code"] = result.returncode
                if result.returncode != 0:
                    raise RuntimeError("Go build failed: " + (result.stderr + result.stdout)[-4000:])
                report["binary_sha256"] = hashlib.sha256(executable.read_bytes()).hexdigest()
                for name in ("disabled", "invalid_models", "enabled"):
                    phase = {"name": name, "requests": {}, "passed": False, "ocr_environment_reset": True}
                    report["phases"].append(phase)
                    env = fresh_environment(temp)
                    env.update(OCR_DOCUMENT_ENABLED="false" if name == "disabled" else "true",
                               OCR_DET_MODEL_PATH=model_paths["det"], OCR_REC_MODEL_PATH=model_paths["rec"],
                               OCR_KEYS_PATH=model_paths["keys"])
                    if name == "invalid_models":
                        env.update(OCR_DET_MODEL_PATH=str(temp / "smoke-missing-det.onnx"),
                                   OCR_REC_MODEL_PATH=str(temp / "smoke-missing-rec.onnx"),
                                   OCR_KEYS_PATH=str(temp / "smoke-missing-keys.txt"))
                    try:
                        run_phase(executable, env, temp, phase, fixtures, expected_legacy)
                        phase["passed"] = phase.get("owned_process_stopped", False) and all(c["passed"] for c in phase["checks"])
                    except Exception as error:
                        phase["error"] = type(error).__name__ + ": " + str(error)
                    print(name + ": " + ("PASS" if phase["passed"] else "FAIL"), flush=True)
        finally:
            if "temp" in locals():
                report["temporary_directory_removed"] = not temp.exists()
        report["all_passed"] = len(report["phases"]) == 3 and all(p["passed"] for p in report["phases"]) and report.get("temporary_directory_removed", False)
    except Exception as error:
        report["error"] = type(error).__name__ + ": " + str(error)
    report["finished_utc"] = datetime.datetime.now(datetime.timezone.utc).isoformat()
    OUTPUT.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print("all_passed=" + str(report["all_passed"]) + "; report=" + str(OUTPUT))
    return 0 if report["all_passed"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
