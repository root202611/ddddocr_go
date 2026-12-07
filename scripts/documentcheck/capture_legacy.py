"""Capture current, unchanged server contracts on a dedicated loopback port."""

import argparse
import base64
import hashlib
import json
import os
import socket
import subprocess
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path


def request(url, data=None, content_type=None):
    headers = {} if content_type is None else {"Content-Type": content_type}
    req = urllib.request.Request(url, data=data, headers=headers)
    try:
        response = urllib.request.urlopen(req, timeout=10)
    except urllib.error.HTTPError as error:
        response = error
    with response:
        return {"http_status": response.code, "body": json.loads(response.read().decode("utf-8"))}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--exe", default=".cache/documentcheck/legacy-server.exe")
    parser.add_argument("--output", default="docs/deeptutor-ocr-legacy-baseline.json")
    args = parser.parse_args()
    root = Path(__file__).resolve().parents[2]
    executable = (root / args.exe).resolve()
    # Bind first so an already-running service can never be mistaken for ours.
    with socket.socket() as reservation:
        reservation.bind(("127.0.0.1", 0))
        port = reservation.getsockname()[1]
    env = dict(os.environ, OCR_ADDR="127.0.0.1:{}".format(port),
               OCR_MODEL_PATH=str(root / "common_old.onnx"),
               OCR_CHARSET_PATH=str(root / "common_old.charset.json"),
               ORT_LIB_PATH=str(root / "onnxruntime.dll"), GIN_MODE="release")
    base_url = "http://127.0.0.1:{}".format(port)
    logfile = root / ".cache/documentcheck/legacy-server.log"
    logfile.parent.mkdir(parents=True, exist_ok=True)
    with logfile.open("wb") as log:
        process = subprocess.Popen([str(executable)], cwd=str(root), env=env,
                                   stdin=subprocess.DEVNULL, stdout=log, stderr=log,
                                   creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0))
        try:
            expires = time.monotonic() + 20
            while True:
                if process.poll() is not None:
                    raise RuntimeError("baseline server exited; inspect " + str(logfile))
                try:
                    health = request(base_url + "/health")
                    break
                except (OSError, urllib.error.URLError):
                    if time.monotonic() >= expires:
                        raise RuntimeError("baseline server startup timed out")
                    time.sleep(0.1)
            image = (root / "captcha1.png").read_bytes()
            encoded = urllib.parse.urlencode({"image": base64.b64encode(image).decode("ascii")}).encode("ascii")
            urlencoded_result = request(base_url + "/ocr", encoded, "application/x-www-form-urlencoded")
            boundary = "ocr-001-baseline-boundary"
            encoded_multipart = ('--' + boundary + '\r\nContent-Disposition: form-data; name="image"\r\n\r\n').encode("ascii")
            encoded_multipart += base64.b64encode(image) + ("\r\n--" + boundary + "--\r\n").encode("ascii")
            encoded_result = request(base_url + "/ocr", encoded_multipart, "multipart/form-data; boundary=" + boundary)
            raw = ('--' + boundary + '\r\nContent-Disposition: form-data; name="file"; filename="captcha1.png"\r\nContent-Type: image/png\r\n\r\n').encode("ascii")
            raw += image + ("\r\n--" + boundary + "--\r\n").encode("ascii")
            file_result = request(base_url + "/ocr", raw, "multipart/form-data; boundary=" + boundary)
            missing = request(base_url + "/ocr", b"", "application/x-www-form-urlencoded")
            slide_missing = request(base_url + "/slide_match", b"", "application/x-www-form-urlencoded")
            slide_inputs = {name: (root / filename).read_bytes() for name, filename in
                            (("target_file", "jigsaw.png"), ("background_file", "original.png"))}
            slide_raw = b""
            for name, payload in slide_inputs.items():
                slide_raw += ('--' + boundary + '\r\nContent-Disposition: form-data; name="' + name + '"; filename="' + name + '.png"\r\nContent-Type: image/png\r\n\r\n').encode("ascii") + payload + b"\r\n"
            slide_raw += ('--' + boundary + '\r\nContent-Disposition: form-data; name="simple_target"\r\n\r\ntrue\r\n--' + boundary + '--\r\n').encode("ascii")
            slide_result = request(base_url + "/slide_match", slide_raw, "multipart/form-data; boundary=" + boundary)
            if encoded_result != file_result or file_result["http_status"] != 200 or file_result["body"]["code"] != 200 or not isinstance(file_result["body"]["data"], str):
                raise RuntimeError("legacy OCR success contracts differ")
            if health["http_status"] != 200 or missing["http_status"] != 400 or slide_missing["http_status"] != 400:
                raise RuntimeError("legacy status baseline differs")
            if slide_result["http_status"] != 200 or slide_result["body"]["code"] != 200 or not isinstance(slide_result["body"]["data"], dict):
                raise RuntimeError("legacy slider success baseline failed")
            result = {"scope": "unchanged current server baseline, not a document OCR test",
                      "source_commit": subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=str(root), text=True).strip(),
                      "fixture_sha256": hashlib.sha256(image).hexdigest(),
                      "binary_sha256": hashlib.sha256(executable.read_bytes()).hexdigest(),
                      "health": health, "ocr_file": file_result, "ocr_base64": encoded_result,
                      "ocr_base64_urlencoded": urlencoded_result,
                      "ocr_missing": missing, "slide_missing": slide_missing, "slide_success": slide_result,
                      "slide_fixture_sha256": {name: hashlib.sha256(data).hexdigest() for name, data in slide_inputs.items()}}
            output = root / args.output
            output.parent.mkdir(parents=True, exist_ok=True)
            output.write_text(json.dumps(result, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
            print("Legacy baseline captured: " + str(output))
        finally:
            process.terminate()
            try:
                process.wait(timeout=5)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait()


if __name__ == "__main__":
    main()
