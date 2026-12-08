"""Dev-only, standard-library black-box smoke test; no server Python dependency.

Run from any directory: python scripts/documentcheck/smoke_image_api.py
Uses existing local models/DLL; never downloads resources or invokes Git.
"""

import base64
import concurrent.futures
import contextlib
import datetime
import hashlib
import json
import math
import os
from pathlib import Path
import socket
import subprocess
import tempfile
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid


ROOT = Path(__file__).resolve().parents[2]
OUTPUT = ROOT / "docs/deeptutor-ocr-image-api-smoke.json"
HIDDEN = getattr(subprocess, "CREATE_NO_WINDOW", 0)
BUILD_ENV = {
    "GOTOOLCHAIN": "auto", "GOSUMDB": "sum.golang.org", "CGO_ENABLED": "1",
    "GOFLAGS": "-buildvcs=false -ldflags=-linkmode=internal",
}


def check(phase, name, condition):
    phase.setdefault("checks", []).append({"name": name, "passed": bool(condition)})
    if not condition:
        raise RuntimeError(name)


def multipart(data, filename, fields=None):
    boundary = "smoke-" + uuid.uuid4().hex
    parts = [
        ("--" + boundary + '\r\nContent-Disposition: form-data; name="file"; '
         'filename="' + filename + '"\r\nContent-Type: application/octet-stream\r\n\r\n').encode(),
        data, b"\r\n",
    ]
    for key, value in (fields or {}).items():
        parts.append(("--" + boundary + '\r\nContent-Disposition: form-data; name="'
                      + key + '"\r\n\r\n' + value + "\r\n").encode())
    parts.append(("--" + boundary + "--\r\n").encode())
    return b"".join(parts), "multipart/form-data; boundary=" + boundary


def request(base, path, data=None, content_type=None, timeout=10):
    headers = {} if content_type is None else {"Content-Type": content_type}
    req = urllib.request.Request(base + path, data=data, headers=headers)
    # Ignore workstation proxy settings for these owned loopback processes.
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    started = time.monotonic()
    try:
        response = opener.open(req, timeout=timeout)
    except urllib.error.HTTPError as error:
        response = error
    with response:
        text = response.read().decode("utf-8")
        try:
            body = json.loads(text)
        except json.JSONDecodeError:
            body = text
        return {"http_status": response.code, "body": body,
                "retry_after": response.headers.get("Retry-After"),
                "duration_ms": round((time.monotonic() - started) * 1000, 2)}


@contextlib.contextmanager
def server(executable, env, temp, phase):
    with socket.socket() as reservation:
        reservation.bind(("127.0.0.1", 0))
        port = reservation.getsockname()[1]
    base = "http://127.0.0.1:" + str(port)
    env = dict(env, OCR_ADDR="127.0.0.1:" + str(port))
    log_path = temp / (phase["name"] + ".log")
    with log_path.open("wb") as log:
        process = subprocess.Popen(
            [str(executable)], cwd=ROOT, env=env, stdin=subprocess.DEVNULL,
            stdout=log, stderr=log, creationflags=HIDDEN,
        )
        phase["pid"] = process.pid
        phase["loopback_port"] = port
        try:
            deadline = time.monotonic() + 30
            while True:
                if process.poll() is not None:
                    raise RuntimeError("owned server exited before readiness")
                try:
                    health = request(base, "/health", timeout=1)
                    if health["http_status"] == 200 and process.poll() is None:
                        phase["alive_at_readiness"] = True
                        phase["requests"]["health"] = health
                        break
                except (OSError, urllib.error.URLError):
                    pass
                if time.monotonic() >= deadline:
                    raise RuntimeError("owned server health startup exceeded 30 seconds")
                time.sleep(0.1)
            yield base, log_path
            check(phase, "owned process still alive after requests", process.poll() is None)
        finally:
            if process.poll() is None:
                process.terminate()
                try:
                    process.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait(timeout=5)
            phase["owned_process_stopped"] = process.poll() is not None
            phase["process_exit_code"] = process.returncode
            # Keep diagnostic causes, never whole logs or uploaded/encoded payloads.
            lines = log_path.read_text(encoding="utf-8", errors="replace").splitlines()
            phase["startup_causes"] = [line for line in lines if "document OCR unavailable:" in line]
            phase["document_ready_logged"] = any("document OCR ready:" in line for line in lines)


def envelope(phase, name, response, status):
    phase["requests"][name] = response
    body = response["body"]
    check(phase, name + " HTTP status", response["http_status"] == status)
    check(phase, name + " envelope code", isinstance(body, dict) and body.get("code") == status)
    check(phase, name + " envelope message", isinstance(body.get("message"), str) and bool(body["message"]))
    if status != 200:
        check(phase, name + " error data null", "data" in body and body["data"] is None)
    return body.get("data")


def validate_document(phase, name, data, boxes):
    check(phase, name + " result object", isinstance(data, dict))
    pages = data.get("pages")
    check(phase, name + " single image page", data.get("page_count") == 1 and isinstance(pages, list) and len(pages) == 1)
    page = pages[0]
    lines = page.get("lines")
    check(phase, name + " three recognized lines", isinstance(lines, list) and len(lines) == 3)
    check(phase, name + " page metadata", page.get("page") == 1 and page.get("method") == "ocr" and page.get("width", 0) > 0 and page.get("height", 0) > 0)
    for index, line in enumerate(lines):
        prefix = name + " line " + str(index)
        score = line.get("score")
        check(phase, prefix + " real score", type(score) in (int, float) and math.isfinite(score) and 0 <= score <= 1)
        check(phase, prefix + " text", isinstance(line.get("text"), str) and bool(line["text"]))
        if boxes:
            box = line.get("box")
            valid = isinstance(box, list) and len(box) == 4
            if valid:
                valid = all(isinstance(point, list) and len(point) == 2 and
                            all(type(v) in (int, float) and math.isfinite(v) for v in point) and
                            0 <= point[0] <= page["width"] and 0 <= point[1] <= page["height"] for point in box)
            check(phase, prefix + " original image coordinates", valid)
        else:
            check(phase, prefix + " box omitted", "box" not in line)
    check(phase, name + " preserves multiline text", data.get("text") == page.get("text") == "\n".join(line["text"] for line in lines))
    check(phase, name + " markdown", isinstance(data.get("markdown"), str) and bool(data["markdown"]))
    phase.setdefault("key_counts", {})[name] = {
        "result": len(data), "page": len(page), "lines": len(lines),
        "line_keys": [len(line) for line in lines],
        "scores": sum("score" in line for line in lines),
        "boxes": sum("box" in line for line in lines),
    }


def run_phase(executable, env, temp, phase, image_body, legacy_body, pdf_body, expected_legacy, image):
    with server(executable, env, temp, phase) as (base, log_path):
        envelope(phase, "health", phase["requests"]["health"], 200)
        legacy = envelope(phase, "legacy_captcha", request(base, "/ocr", *legacy_body), 200)
        check(phase, "legacy remains baseline string", isinstance(legacy, str) and legacy == expected_legacy)
        if phase["name"] != "enabled":
            envelope(phase, "document", request(base, "/ocr/document", *image_body), 503)
            if phase["name"] == "invalid_models":
                log = log_path.read_text(encoding="utf-8", errors="replace")
                check(phase, "startup log includes concrete model failure cause",
                      any("document OCR unavailable:" in line and "smoke-missing-det.onnx" in line for line in log.splitlines()))
            return
        file_result = envelope(phase, "document_file", request(base, "/ocr/document", *image_body), 200)
        validate_document(phase, "document_file", file_result, boxes=True)
        encoded = urllib.parse.urlencode({"image": base64.b64encode(image).decode("ascii"), "return_boxes": "false"}).encode()
        base64_result = envelope(phase, "document_base64", request(base, "/ocr/document", encoded, "application/x-www-form-urlencoded"), 200)
        validate_document(phase, "document_base64", base64_result, boxes=False)
        check(phase, "file and Base64 same text", file_result["text"] == base64_result["text"])
        check(phase, "file and Base64 same scores", [line["score"] for line in file_result["pages"][0]["lines"]] == [line["score"] for line in base64_result["pages"][0]["lines"]])
        native_pdf = envelope(phase, "pdf", request(base, "/ocr/document", *pdf_body), 200)
        check(phase, "OCR-004 native PDF pages", native_pdf.get("page_count") == 2 and all(page.get("method") == "text_layer" for page in native_pdf.get("pages", [])))
        for path in ("/version", "/tika"):
            response = request(base, path)
            phase["requests"][path] = response
            if path == "/version":
                check(phase, "OCR-003 version route is ready", response["http_status"] == 200 and response["body"] == "4.0.0-ocr-api")
            else:
                check(phase, "GET /tika remains unsupported (PUT only)", response["http_status"] == 404)
        barrier = threading.Barrier(3)

        def simultaneous_upload():
            barrier.wait(timeout=10)
            return request(base, "/ocr/document", *image_body)

        with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
            futures = [pool.submit(simultaneous_upload) for _ in range(2)]
            barrier.wait(timeout=10)
            responses = [future.result(timeout=12) for future in futures]
        phase["requests"]["concurrent_uploads"] = responses
        check(phase, "default concurrency one returns 200 and 429", sorted(r["http_status"] for r in responses) == [200, 429])
        for index, response in enumerate(responses):
            status = response["http_status"]
            data = envelope(phase, "concurrent_" + str(index), response, status)
            if status == 429:
                retry = response["retry_after"]
                check(phase, "busy Retry-After positive seconds", isinstance(retry, str) and retry.isdigit() and int(retry) > 0)
            else:
                validate_document(phase, "concurrent_" + str(index), data, boxes=True)
                check(phase, "concurrent OCR same text", data["text"] == file_result["text"])


def main():
    report = {
        "schema_version": 1, "started_utc": datetime.datetime.now(datetime.timezone.utc).isoformat(),
        "source_commit": "51716c4", "source_commit_provenance": "reviewed OCR-003 base; Git not invoked",
        "source_scope": "working tree including OCR-004 native PDF and shared image service",
        "scope": "local owned cmd/server processes, existing native ONNX models; dev Python driver only",
        "build_env": BUILD_ENV, "all_passed": False, "phases": [],
    }
    try:
        catalog = json.loads((ROOT / "scripts/documentcheck/resources.json").read_text(encoding="utf-8"))
        model_paths = {key: str((ROOT / value["path"]).resolve()) for key, value in catalog["models"].items()}
        image = (ROOT / "testdata/document/images/mixed.png").read_bytes()
        image_body = multipart(image, "mixed.png", {"return_boxes": "true"})
        legacy_body = multipart((ROOT / "captcha1.png").read_bytes(), "captcha1.png")
        pdf_body = multipart((ROOT / "testdata/document/pdfs/native_text.pdf").read_bytes(), "native_text.pdf")
        baseline = json.loads((ROOT / "docs/deeptutor-ocr-legacy-baseline.json").read_text(encoding="utf-8"))
        expected_legacy = baseline["ocr_file"]["body"]["data"]
        env = {key: value for key, value in os.environ.items() if not key.startswith("OCR_")}
        env.update(BUILD_ENV)
        env.update(OCR_MODEL_PATH=str(ROOT / "common_old.onnx"), OCR_CHARSET_PATH=str(ROOT / "common_old.charset.json"),
                   ORT_LIB_PATH=str(ROOT / "onnxruntime.dll"), OCR_PDF_BACKEND_PATH=str(ROOT / "tools/poppler"), GIN_MODE="release")
        report["fixture_sha256"] = hashlib.sha256(image).hexdigest()
        report["model_paths"] = model_paths
        temp_root = Path(os.environ["LOCALAPPDATA"]) / "Temp" if os.name == "nt" else Path(tempfile.gettempdir())
        if os.name == "nt" and temp_root.drive.lower() != "c:":
            raise RuntimeError("system temp must be on C: for the disk-constrained build")
        with tempfile.TemporaryDirectory(prefix="ocr-image-api-smoke-", dir=temp_root) as directory:
            temp = Path(directory)
            executable = temp / ("server.exe" if os.name == "nt" else "server")
            env.update(TMP=directory, TEMP=directory, TMPDIR=directory, GOTMPDIR=directory)
            report["build_output_drive"] = temp.drive
            command = ["go", "build", "-o", str(executable), "./cmd/server"]
            result = subprocess.run(command, cwd=ROOT, env=env, capture_output=True, text=True,
                                    timeout=120, creationflags=HIDDEN)
            report["build_exit_code"] = result.returncode
            if result.returncode != 0:
                raise RuntimeError("Go build failed: " + (result.stderr + result.stdout)[-4000:])
            report["binary_sha256"] = hashlib.sha256(executable.read_bytes()).hexdigest()
            for name in ("disabled", "invalid_models", "enabled"):
                phase = {"name": name, "requests": {}, "passed": False}
                report["phases"].append(phase)
                overrides = {
                    "OCR_DOCUMENT_ENABLED": "false" if name == "disabled" else "true",
                    "OCR_DET_MODEL_PATH": model_paths["det"], "OCR_REC_MODEL_PATH": model_paths["rec"],
                    "OCR_KEYS_PATH": model_paths["keys"],
                }
                if name == "invalid_models":
                    overrides["OCR_DET_MODEL_PATH"] = str(temp / "smoke-missing-det.onnx")
                    overrides["OCR_REC_MODEL_PATH"] = str(temp / "smoke-missing-rec.onnx")
                    overrides["OCR_KEYS_PATH"] = str(temp / "smoke-missing-keys.txt")
                try:
                    run_phase(executable, dict(env, **overrides), temp, phase,
                              image_body, legacy_body, pdf_body, expected_legacy, image)
                    phase["passed"] = phase.get("owned_process_stopped", False) and all(c["passed"] for c in phase["checks"])
                except Exception as error:
                    phase["error"] = str(error)
                print(name + ": " + ("PASS" if phase["passed"] else "FAIL"), flush=True)
        report["temporary_directory_removed"] = not temp.exists()
        report["all_passed"] = len(report["phases"]) == 3 and all(p["passed"] for p in report["phases"]) and report["temporary_directory_removed"]
    except Exception as error:
        report["error"] = str(error)
    report["finished_utc"] = datetime.datetime.now(datetime.timezone.utc).isoformat()
    OUTPUT.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print("all_passed=" + str(report["all_passed"]) + "; report=" + str(OUTPUT))
    return 0 if report["all_passed"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
