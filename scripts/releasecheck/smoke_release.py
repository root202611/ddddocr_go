"""Dev-only, stdlib OCR007 package smoke. No production Python dependency.

Run python -B scripts/releasecheck/smoke_release.py; --self-test tests guards.
All generated packages, faults and processes are owned under one C: temp root.
"""

import contextlib
import ctypes
from ctypes import wintypes as w
import datetime
import hashlib
import json
import os
import platform
from pathlib import Path
import re
import shutil
import socket
import subprocess
import sys
import tempfile
import time
import unittest
from unittest import mock
import uuid

sys.dont_write_bytecode = True
ROOT = Path(__file__).resolve().parents[2]
OUTPUT = ROOT / "docs/deeptutor-ocr-release-validation.json"
APP_VC = ("msvcp140.dll", "msvcp140_1.dll", "vcruntime140.dll", "vcruntime140_1.dll")
sys.path.insert(0, str(ROOT / "scripts/documentcheck"))
import smoke_image_api as helper
import smoke_native_pdf as native
import smoke_scanned_pdf as scanned


def safe_relative(value):
    if not value or value.startswith("/") or re.search(r'[\\:\x00-\x1f<>"|?*]', value):
        raise ValueError(value)
    for part in value.split("/"):
        if not part or part in (".", "..") or part.rstrip(" .") != part or re.match(r"^(CON|PRN|AUX|NUL|CONIN\$|CONOUT\$|COM[0-9]|LPT[0-9])(\.|$)", part, re.I):
            raise ValueError(value)
    return value


def owned_target(root, target):
    root, target = Path(root).resolve(), Path(target).resolve()
    if target == root or root not in target.parents:
        raise ValueError("not an owned child directory")
    return target


def compact_payload(raw):
    result = {"bytes": len(raw), "sha256": hashlib.sha256(raw).hexdigest()}
    try:
        body = json.loads(raw)
        data = body.get("data")
        result["code"] = body.get("code")
        if isinstance(data, dict) and "pages" in data:
            result.update(page_count=data.get("page_count"), methods=[p.get("method") for p in data["pages"]])
    except (ValueError, AttributeError):
        pass
    return result


def decode_console(raw):
    try:
        return raw.decode("utf-8")
    except UnicodeDecodeError:
        return raw.decode("mbcs" if os.name == "nt" else "utf-8", errors="replace")


def source_hashes():
    files = [ROOT / "build.bat", ROOT / "go.mod", ROOT / "go.sum", ROOT / "docs/deeptutor-ocr-operations.md"]
    for folder, pattern in (("cmd/releasepack", "*.go"), ("internal/releasepack", "*.go"), ("scripts/release", "*")):
        files.extend(p for p in (ROOT / folder).glob(pattern) if p.is_file() and not p.name.endswith("_test.go"))
    return {p.relative_to(ROOT).as_posix(): hashlib.sha256(p.read_bytes()).hexdigest() for p in sorted(set(files))}


class BasicLimits(ctypes.Structure):
    _fields_ = [("user", ctypes.c_longlong), ("job", ctypes.c_longlong), ("flags", w.DWORD),
                ("minws", ctypes.c_size_t), ("maxws", ctypes.c_size_t), ("active", w.DWORD),
                ("affinity", ctypes.c_size_t), ("priority", w.DWORD), ("schedule", w.DWORD)]


class JobLimits(ctypes.Structure):
    _fields_ = [("basic", BasicLimits), ("io", ctypes.c_ulonglong * 6), ("memory", ctypes.c_size_t * 4)]


class Accounting(ctypes.Structure):
    _fields_ = [("times", ctypes.c_longlong * 4), ("faults", w.DWORD), ("total", w.DWORD),
                ("active", w.DWORD), ("terminated", w.DWORD)]


class ThreadEntry(ctypes.Structure):
    _fields_ = [("size", w.DWORD), ("usage", w.DWORD), ("tid", w.DWORD), ("pid", w.DWORD),
                ("base", w.LONG), ("delta", w.LONG), ("flags", w.DWORD)]


class OwnedJob:
    def __init__(self):
        self.k = ctypes.WinDLL("kernel32", use_last_error=True)
        signatures = {
            "CreateJobObjectW": ([ctypes.c_void_p, w.LPCWSTR], w.HANDLE),
            "SetInformationJobObject": ([w.HANDLE, ctypes.c_int, ctypes.c_void_p, w.DWORD], w.BOOL),
            "AssignProcessToJobObject": ([w.HANDLE, w.HANDLE], w.BOOL),
            "TerminateJobObject": ([w.HANDLE, w.UINT], w.BOOL),
            "QueryInformationJobObject": ([w.HANDLE, ctypes.c_int, ctypes.c_void_p, w.DWORD, ctypes.c_void_p], w.BOOL),
            "CloseHandle": ([w.HANDLE], w.BOOL),
            "CreateToolhelp32Snapshot": ([w.DWORD, w.DWORD], w.HANDLE),
            "Thread32First": ([w.HANDLE, ctypes.POINTER(ThreadEntry)], w.BOOL),
            "Thread32Next": ([w.HANDLE, ctypes.POINTER(ThreadEntry)], w.BOOL),
            "OpenThread": ([w.DWORD, w.BOOL, w.DWORD], w.HANDLE),
            "ResumeThread": ([w.HANDLE], w.DWORD),
        }
        for name, (args, returns) in signatures.items():
            fn = getattr(self.k, name)
            fn.argtypes, fn.restype = args, returns
        self.handle = self.k.CreateJobObjectW(None, None)
        limits = JobLimits()
        limits.basic.flags = 0x2000
        if not self.handle:
            raise ctypes.WinError(ctypes.get_last_error())
        if not self.k.SetInformationJobObject(self.handle, 9, ctypes.byref(limits), ctypes.sizeof(limits)):
            code = ctypes.get_last_error()
            self.k.CloseHandle(self.handle)
            raise ctypes.WinError(code)

    def assign_resume(self, proc):
        if not self.k.AssignProcessToJobObject(self.handle, w.HANDLE(int(proc._handle))):
            raise ctypes.WinError(ctypes.get_last_error())
        snapshot = self.k.CreateToolhelp32Snapshot(4, 0)
        if snapshot == ctypes.c_void_p(-1).value:
            raise ctypes.WinError(ctypes.get_last_error())
        try:
            entry = ThreadEntry()
            entry.size = ctypes.sizeof(entry)
            more = self.k.Thread32First(snapshot, ctypes.byref(entry))
            while more:
                if entry.pid == proc.pid:
                    thread = self.k.OpenThread(2, False, entry.tid)
                    if not thread:
                        raise ctypes.WinError(ctypes.get_last_error())
                    try:
                        if self.k.ResumeThread(thread) == 0xffffffff:
                            raise ctypes.WinError(ctypes.get_last_error())
                    finally:
                        self.k.CloseHandle(thread)
                    return
                more = self.k.Thread32Next(snapshot, ctypes.byref(entry))
            raise RuntimeError("owned suspended process primary thread missing")
        finally:
            self.k.CloseHandle(snapshot)

    def close(self):
        try:
            if not self.k.TerminateJobObject(self.handle, 1):
                raise ctypes.WinError(ctypes.get_last_error())
            deadline = time.monotonic() + 10
            while True:
                info = Accounting()
                if not self.k.QueryInformationJobObject(self.handle, 1, ctypes.byref(info), ctypes.sizeof(info), None):
                    raise ctypes.WinError(ctypes.get_last_error())
                if info.active == 0:
                    return True
                if time.monotonic() >= deadline:
                    raise RuntimeError("owned process Job still active")
                time.sleep(.01)
        finally:
            self.k.CloseHandle(self.handle)


def stop_owned(job, proc, phase):
    try:
        phase["job_active_zero_after_stop"] = job.close()
    finally:
        if proc is not None:
            # Assignment can fail while the root is still suspended and outside
            # the Job. Always reap this exact Popen object as a second guard.
            if proc.poll() is None:
                proc.kill()
            proc.wait(timeout=5)
            phase["owned_root_stopped"] = proc.poll() is not None


def command(args, cwd, timeout=120, env=None):
    env = env if env is not None else dict(os.environ, **helper.BUILD_ENV)
    phase, proc, output = {}, None, b""
    job = OwnedJob()
    try:
        proc = subprocess.Popen(args, cwd=cwd, env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                                creationflags=subprocess.CREATE_NO_WINDOW | 4)
        job.assign_resume(proc)
        output, _ = proc.communicate(timeout=timeout)
        result = {"exit_code": proc.returncode, "output": decode_console(output)[-5000:]}
    finally:
        # Kill the whole Job before draining pipes: descendants can inherit them.
        stop_owned(job, proc, phase)
        if proc is not None:
            proc.communicate(timeout=5)
    result.update(phase)
    return result


def preflight(package):
    return command(["powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File",
                    str(package / "start.ps1"), "-CheckOnly"], package.parent)


def check(condition, message):
    if not condition:
        raise AssertionError(message)


def loaded_app_vc(job, package):
    """Read DLL locations only from this Job's live service process."""
    kernel, psapi = job.k, ctypes.WinDLL("psapi", use_last_error=True)
    kernel.OpenProcess.argtypes, kernel.OpenProcess.restype = [w.DWORD,w.BOOL,w.DWORD], w.HANDLE
    kernel.QueryFullProcessImageNameW.argtypes, kernel.QueryFullProcessImageNameW.restype = [w.HANDLE,w.DWORD,w.LPWSTR,ctypes.POINTER(w.DWORD)], w.BOOL
    psapi.EnumProcessModulesEx.argtypes, psapi.EnumProcessModulesEx.restype = [w.HANDLE,ctypes.c_void_p,w.DWORD,ctypes.POINTER(w.DWORD),w.DWORD], w.BOOL
    psapi.GetModuleFileNameExW.argtypes, psapi.GetModuleFileNameExW.restype = [w.HANDLE,w.HANDLE,w.LPWSTR,w.DWORD], w.DWORD
    pids = ctypes.create_string_buffer(8192)
    if not kernel.QueryInformationJobObject(job.handle,3,pids,len(pids),None):
        raise ctypes.WinError(ctypes.get_last_error())
    count = ctypes.c_uint32.from_buffer(pids,4).value
    ids = ctypes.cast(ctypes.byref(pids,8),ctypes.POINTER(ctypes.c_size_t))
    for index in range(count):
        handle = kernel.OpenProcess(0x410,False,ids[index])
        if not handle:
            continue
        try:
            image = ctypes.create_unicode_buffer(32768)
            size = w.DWORD(len(image))
            if not kernel.QueryFullProcessImageNameW(handle,0,image,ctypes.byref(size)) or Path(image.value).name.lower() != "ocr_api.exe":
                continue
            modules = (w.HANDLE * 1024)()
            needed = w.DWORD()
            if not psapi.EnumProcessModulesEx(handle,modules,ctypes.sizeof(modules),ctypes.byref(needed),3):
                raise ctypes.WinError(ctypes.get_last_error())
            check(needed.value <= ctypes.sizeof(modules), "module list overflow")
            found = {}
            for module in modules[:needed.value//ctypes.sizeof(w.HANDLE)]:
                name = ctypes.create_unicode_buffer(32768)
                if not psapi.GetModuleFileNameExW(handle,module,name,len(name)):
                    raise ctypes.WinError(ctypes.get_last_error())
                leaf = Path(name.value).name.lower()
                if leaf in APP_VC:
                    check(os.path.samefile(name.value,package / leaf), "VC runtime loaded outside package: " + leaf)
                    found[leaf] = {"loaded_from":name.value,"sha256":hashlib.sha256((package/leaf).read_bytes()).hexdigest()}
            check(set(found)==set(APP_VC), "service did not load all four app-local VC runtimes")
            return found
        finally:
            kernel.CloseHandle(handle)
    raise AssertionError("owned service missing from Job module inspection")


@contextlib.contextmanager
def server(package, mode, temp, phase, direct=False, broken_pdf=False):
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    (package / "ocr.config.psd1").write_text("@{ OCR_ADDR = '127.0.0.1:" + str(port) + "' }", encoding="ascii")
    env = native.fresh_environment(temp)
    env["OCR_ADDR"] = "127.0.0.1:" + str(port)
    if direct:
        args, cwd = [str(package / "ocr_api.exe")], package
        env.update(ORT_LIB_PATH=str(package / "onnxruntime.dll"))
        if broken_pdf:
            env.update(OCR_DOCUMENT_ENABLED="true", OCR_DET_MODEL_PATH=str(package / "models/document/ch_PP-OCRv5_mobile_det.onnx"),
                       OCR_REC_MODEL_PATH=str(package / "models/document/ch_PP-OCRv5_rec_mobile_infer.onnx"),
                       OCR_KEYS_PATH=str(package / "models/document/ppocrv5_dict.txt"), OCR_PDF_BACKEND_PATH=str(temp / "missing-pdf"))
    else:
        args, cwd = ["powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", str(package / "start.ps1"), "-Mode", mode], temp
        env.update(OCR_MODEL_PATH="C:\\invalid-inherited.onnx", OCR_DOCUMENT_ENABLED="false")
    phase.update(mode=mode, pid=None, direct=direct, launched_from_unrelated_cwd=not direct, startup_seconds=None)
    log_path = temp / (phase["name"] + ".log")
    job = OwnedJob()
    proc = None
    started = time.monotonic()
    try:
        with log_path.open("wb") as log:
            proc = subprocess.Popen(args, cwd=cwd, env=env, stdin=subprocess.DEVNULL, stdout=log, stderr=log,
                                    creationflags=subprocess.CREATE_NO_WINDOW | 4)
            phase["pid"] = proc.pid
            job.assign_resume(proc)
            base = "http://127.0.0.1:" + str(port)
            while True:
                if proc.poll() is not None:
                    raise RuntimeError("owned package exited before ready: " + log_path.read_text(encoding="utf-8", errors="replace")[-3000:])
                try:
                    health = scanned.request(base, "GET", "/health")
                    if health["http_status"] == 200:
                        break
                except OSError:
                    pass
                if time.monotonic() - started > 45:
                    raise RuntimeError("owned package readiness timeout")
                time.sleep(.1)
            phase["startup_seconds"] = round(time.monotonic() - started, 3)
            phase["app_local_vc_loaded"] = loaded_app_vc(job,package)
            print(phase["name"] + " READY", flush=True)
            yield base
    finally:
        stop_owned(job, proc, phase)
        if log_path.exists():
            lines = log_path.read_text(encoding="utf-8", errors="replace").splitlines()
            phase["startup_diagnostics"] = [line for line in lines if "unavailable:" in line or "init runtime failed" in line]


def request(phase, base, name, method, route, data=None, headers=None, status=200):
    response = scanned.request(base, method, route, data, headers)
    check(response["http_status"] == status, name + ": wrong HTTP " + str(response["http_status"]))
    phase.setdefault("requests", {})[name] = dict(compact_payload(response["body"].encode("utf-8")), http_status=response["http_status"], content_type=response["content_type"])
    return response


def legacy_checks(phase, base, fixtures):
    r = request(phase, base, "health", "GET", "/health")
    check(json.loads(r["body"])["code"] == 200, "health envelope")
    body, media = helper.multipart(fixtures["legacy"], "captcha1.png")
    r = request(phase, base, "old_ocr", "POST", "/ocr", body, {"Content-Type": media})
    check(json.loads(r["body"])["data"] == "MtJe", "legacy OCR changed")
    boundary = "slide-" + uuid.uuid4().hex
    parts = []
    for field, file in (("target_file", "jigsaw.png"), ("background_file", "original.png")):
        parts.extend([('--' + boundary + '\r\nContent-Disposition: form-data; name="' + field + '"; filename="' + file + '"\r\n\r\n').encode(), (ROOT / file).read_bytes(), b"\r\n"])
    parts.append(('--' + boundary + '\r\nContent-Disposition: form-data; name="simple_target"\r\n\r\ntrue\r\n--' + boundary + '--\r\n').encode())
    r = request(phase, base, "slide", "POST", "/slide_match", b"".join(parts), {"Content-Type": "multipart/form-data; boundary=" + boundary})
    body = json.loads(r["body"])
    check(body["code"] == 200 and isinstance(body["data"], dict), "slide contract")


def main():
    report = {"schema_version": 1, "source_commit": "d45a0c7", "source_scope": "OCR007 working tree; local development Windows only",
              "started_utc": datetime.datetime.now(datetime.timezone.utc).isoformat(), "all_passed": False,
              "clean_win10_tested": False, "missing_vc_environment_tested": False, "nas_tested": False,
              "public_redistribution_cleared": False, "document_http_retries": 0, "phases": [], "faults": {}}
    temp = None
    try:
        report["script_sha256"] = hashlib.sha256(Path(__file__).read_bytes()).hexdigest()
        import winreg
        vc = {"installed": None, "version": None, "source": "Windows x64 VC runtime registry, not a clean-machine test"}
        try:
            with winreg.OpenKey(winreg.HKEY_LOCAL_MACHINE, r"SOFTWARE\Microsoft\VisualStudio\14.0\VC\Runtimes\x64") as key:
                vc["installed"] = winreg.QueryValueEx(key,"Installed")[0]
                vc["version"] = winreg.QueryValueEx(key,"Version")[0]
        except OSError:
            vc["query"] = "not found or inaccessible; no installed-runtime claim"
        report["host"] = {"os": platform.platform(), "architecture": platform.machine(), "python_bits": ctypes.sizeof(ctypes.c_void_p)*8,
                          "windows_build": sys.getwindowsversion().build, "python": sys.version, "vc_x64_registry": vc}
        report["source_sha256_before"] = source_hashes()
        if OUTPUT.exists():
            previous = json.loads(OUTPUT.read_text(encoding="utf-8"))
            report["previous_run"] = {"finished_utc": previous.get("finished_utc"), "all_passed": previous.get("all_passed"), "error": previous.get("error")}
        fixtures, references = scanned.load_fixtures(report)
        with tempfile.TemporaryDirectory(prefix="ocr007-smoke-", dir=Path(os.environ["LOCALAPPDATA"]) / "Temp") as directory:
            temp = Path(directory)
            package = owned_target(temp, temp / "package space 中文")
            report["build"] = command(["cmd.exe", "/d", "/c", str(ROOT / "build.bat"), str(package)], ROOT, 180)
            check(report["build"]["exit_code"] == 0, "actual build.bat failed: " + report["build"]["output"])
            print("ACTUAL BUILD PASS", flush=True)
            raw = (package / "manifest.json").read_bytes()
            manifest = json.loads(raw)
            report["manifest_sha256"] = hashlib.sha256(raw).hexdigest()
            report["manifest_file_count"] = len(manifest["files"])
            report["manifest_go_version"] = manifest["go_version"]
            names = set()
            for entry in manifest["files"]:
                name = safe_relative(entry["path"])
                check(name.lower() not in names, "duplicate manifest path")
                names.add(name.lower())
                data = (package / name).read_bytes()
                check(len(data) == entry["bytes"] and hashlib.sha256(data).hexdigest() == entry["sha256"], "package hash mismatch")
            check(not any(name.startswith(("testdata/", ".git/", ".claude/")) or name.endswith((".log", ".zip", ".onnx.tmp")) for name in names), "private/build data packaged")
            report["all_manifest_hashes_verified"] = True
            report["preflight"] = preflight(package)
            check(report["preflight"]["exit_code"] == 0, "preflight failed")
            for mode in ("Document", "Legacy", "RawDefault", "BrokenPDF"):
                phase = {"name": mode, "requests": {}}
                report["phases"].append(phase)
                with server(package, mode, temp, phase, direct=mode in ("RawDefault", "BrokenPDF"), broken_pdf=mode == "BrokenPDF") as base:
                    legacy_checks(phase, base, fixtures)
                    enabled = mode == "Document"
                    r = request(phase, base, "version", "GET", "/version", status=200 if enabled else 503)
                    if enabled:
                        check(r["body"] == "4.0.0-ocr-api", "version mismatch")
                        checks = {"checks": [], "requests": {}}
                        for kind in ("png", "jpeg", "native_text", "scanned", "same_page_mixed", "mixed_pages", "blank_page"):
                            data = fixtures[kind]
                            body, media = helper.multipart(data, kind + "_中文.bin", {"return_boxes": "true"})
                            r = request(phase, base, kind + "_json", "POST", "/ocr/document", body, {"Content-Type": media})
                            result = json.loads(r["body"])["data"]
                            if kind in ("png", "jpeg"):
                                helper.validate_document(checks, kind, result, True)
                            else:
                                scanned.validate_pdf(checks, kind, result, references[kind], True)
                            r = request(phase, base, kind + "_tika", "PUT", "/tika", data, {"Content-Type": "application/octet-stream"})
                            check(r["body"] == result["markdown"], "JSON/Tika mismatch: " + kind)
                        phase["document_assertions"] = len(checks["checks"])
                        for kind in ("encrypted", "corrupt"):
                            key = next((name for name in fixtures if kind in name), None)
                            if key:
                                request(phase, base, key, "PUT", "/tika", fixtures[key], {}, 422)
                    else:
                        request(phase, base, "tika_disabled", "PUT", "/tika", fixtures["png"], {}, 503)
                        body, media = helper.multipart(fixtures["png"], "image.png")
                        request(phase, base, "document_disabled", "POST", "/ocr/document", body, {"Content-Type": media}, 503)
                phase["passed"] = phase["job_active_zero_after_stop"] and phase["owned_root_stopped"]
                print(mode + " PASS", flush=True)
            fault = owned_target(temp, temp / "fault-package")
            shutil.copytree(package, fault)
            candidates = ["onnxruntime.dll", "msvcp140.dll", "models/document/ch_PP-OCRv5_rec_mobile_infer.onnx", "models/document/ppocrv5_dict.txt",
                          "tools/poppler/Library/bin/pdfinfo.exe", next(name for name in names if name.startswith("tools/poppler/library/bin/") and name.endswith(".dll"))]
            for name in candidates:
                target = fault / name
                original = target.read_bytes()
                try:
                    target.unlink()
                    result = preflight(fault)
                    report["faults"]["missing_" + name] = result
                    check(result["exit_code"] != 0 and "[ERROR]" in result["output"], "missing file accepted: " + name)
                    target.write_bytes(b"changed")
                    result = preflight(fault)
                    report["faults"]["corrupt_" + name] = result
                    check(result["exit_code"] != 0, "corrupt file accepted: " + name)
                finally:
                    target.write_bytes(original)
            # Deliberately bypass preflight only for actual native loader failure.
            (fault / "onnxruntime.dll").write_bytes(b"invalid PE DLL")
            env = native.fresh_environment(temp)
            env["ORT_LIB_PATH"] = str(fault / "onnxruntime.dll")
            failed = command([str(fault / "ocr_api.exe")], fault, timeout=30, env=env)
            report["faults"]["native_invalid_dll"] = failed
            check(failed["exit_code"] != 0 and "init runtime failed" in failed["output"], "native DLL error not diagnosed")
            # Exercise the actual batch failure path in a tiny owned source copy.
            mini = owned_target(temp, temp / "source space 中文")
            sources = ["build.bat","cmd/releasepack/main.go","scripts/release/assets.json"]
            sources += [file.relative_to(ROOT).as_posix() for file in (ROOT/"internal/releasepack").glob("*.go") if not file.name.endswith("_test.go")]
            for rel in sources:
                target = mini / rel
                target.parent.mkdir(parents=True, exist_ok=True)
                shutil.copyfile(ROOT / rel, target)
            (mini / "go.mod").write_text("module ocr_api\n\ngo 1.25.0\n", encoding="ascii")
            batch = '"' + os.environ["COMSPEC"] + '" /d /s /c ""' + str(mini / "build.bat") + '" "' + str(temp / "must-not-publish") + '""'
            result = command(batch, temp)
            report["faults"]["actual_batch_missing_assets"] = result
            check(result["exit_code"] != 0 and "[ERROR]" in result["output"] and "[OK]" not in result["output"] and not (temp / "must-not-publish").exists(), "batch missing-assets false success")
            with (mini / "cmd/releasepack/main.go").open("a", encoding="ascii") as stream:
                stream.write("\nthis is invalid Go\n")
            result = command(batch, temp)
            report["faults"]["actual_batch_compile_error"] = result
            check(result["exit_code"] != 0 and ("syntax error" in result["output"] or "expected" in result["output"]) and "[OK]" not in result["output"], "compiler failure hidden")
            report["source_sha256_after"] = source_hashes()
            report["sources_unchanged_during_run"] = report["source_sha256_before"] == report["source_sha256_after"]
            report["script_unchanged_during_run"] = report["script_sha256"] == hashlib.sha256(Path(__file__).read_bytes()).hexdigest()
            report["all_passed"] = all(phase["passed"] for phase in report["phases"]) and report["sources_unchanged_during_run"] and report["script_unchanged_during_run"]
    except Exception as error:
        report["error"] = type(error).__name__ + ": " + str(error)
    finally:
        report["owned_temp_removed"] = temp is not None and not temp.exists()
        report["all_passed"] = report["all_passed"] and report["owned_temp_removed"]
        report["finished_utc"] = datetime.datetime.now(datetime.timezone.utc).isoformat()
        OUTPUT.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print("all_passed=" + str(report["all_passed"]), flush=True)
    return 0 if report["all_passed"] else 1


class GuardTests(unittest.TestCase):
    def test_manifest_paths(self):
        for value in ("../x", "C:/x", "a\\b", "/x", "a//b", "a/CON.txt", "x.", ""):
            with self.subTest(value=value), self.assertRaises(ValueError):
                safe_relative(value)
        self.assertEqual(safe_relative("models/document/model.onnx"), "models/document/model.onnx")

    def test_owned_cleanup(self):
        from pathlib import Path
        root = Path("C:/owned")
        self.assertEqual(owned_target(root, root / "copy"), (root / "copy").resolve())
        for value in (root, root.parent, root.parent / "unowned"):
            with self.assertRaises(ValueError):
                owned_target(root, value)

    def test_compact_payload(self):
        sample = compact_payload(b'{"code":200,"data":{"text":"secret OCR","pages":[{"text":"secret OCR","method":"ocr","lines":[{"text":"secret OCR","score":0.9}]}]}}')
        self.assertNotIn("secret OCR", str(sample))
        self.assertEqual(sample["methods"], ["ocr"])

    @unittest.skipUnless(os.name == "nt", "Windows owned process regression")
    def test_failed_job_assignment_stops_suspended_root(self):
        real = subprocess.Popen([sys.executable, "-B", "-c", "pass"], creationflags=subprocess.CREATE_NO_WINDOW | 4)
        try:
            class FailedJob:
                def assign_resume(self, proc):
                    raise ctypes.WinError(5)
                def close(self):
                    return True
            with tempfile.TemporaryDirectory(prefix="ocr007-job-regression-") as directory:
                root = Path(directory)
                package = root / "package"
                package.mkdir()
                phase = {"name": "assignment_failure"}
                with mock.patch(__name__ + ".OwnedJob", FailedJob), mock.patch.object(subprocess, "Popen", return_value=real):
                    with self.assertRaises(OSError):
                        with server(package, "Document", root, phase):
                            self.fail("failed assignment started work")
                self.assertIsNotNone(real.poll(), "suspended owned process survived")
                self.assertTrue(phase["owned_root_stopped"])
        finally:
            if real.poll() is None:
                real.kill()
            real.wait(timeout=5)

    @unittest.skipUnless(os.name == "nt", "Windows Job initialization regression")
    def test_failed_job_configuration_closes_created_handle(self):
        closed = []
        class Function:
            def __init__(self, run): self.run = run
            def __call__(self, *args): return self.run(*args)
        class Kernel:
            def __getattr__(self, name):
                if name == "CreateJobObjectW": return Function(lambda *args: 123)
                if name == "SetInformationJobObject":
                    def fail(*args): ctypes.set_last_error(5); return 0
                    return Function(fail)
                if name == "CloseHandle": return Function(lambda handle: closed.append(handle) or ctypes.set_last_error(87) or 1)
                return Function(lambda *args: 1)
        with mock.patch.object(ctypes, "WinDLL", return_value=Kernel()):
            with self.assertRaises(OSError) as failure: OwnedJob()
        self.assertEqual(failure.exception.winerror, 5)
        self.assertEqual(closed, [123])

    @unittest.skipUnless(os.name == "nt", "Windows timeout tree regression")
    def test_command_timeout_stops_owned_descendant(self):
        with tempfile.TemporaryDirectory(prefix="ocr007-timeout-regression-") as directory:
            pidfile = Path(directory) / "child.pid"
            program = "import subprocess,sys,time; from pathlib import Path; p=subprocess.Popen([sys.executable,'-B','-c','import time; time.sleep(30)'],stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL); Path(sys.argv[1]).write_text(str(p.pid)); time.sleep(30)"
            kernel = ctypes.WinDLL("kernel32", use_last_error=True)
            kernel.OpenProcess.argtypes, kernel.OpenProcess.restype = [w.DWORD,w.BOOL,w.DWORD], w.HANDLE
            kernel.WaitForSingleObject.argtypes, kernel.WaitForSingleObject.restype = [w.HANDLE,w.DWORD], w.DWORD
            kernel.CloseHandle.argtypes, kernel.CloseHandle.restype = [w.HANDLE], w.BOOL
            kernel.IsProcessInJob.argtypes, kernel.IsProcessInJob.restype = [w.HANDLE,w.HANDLE,ctypes.POINTER(w.BOOL)], w.BOOL
            child = []
            job = OwnedJob()
            original_close = job.close
            def retain_then_close():
                try:
                    self.assertTrue(pidfile.exists())
                    # Retain the instance BEFORE teardown and prove membership.
                    # No PID lookup or process termination is used after teardown.
                    handle = kernel.OpenProcess(0x100400, False, int(pidfile.read_text()))
                    self.assertTrue(handle)
                    child.append(handle)
                    member = w.BOOL()
                    self.assertTrue(kernel.IsProcessInJob(handle, job.handle, ctypes.byref(member)))
                    self.assertTrue(member.value)
                finally:
                    original_close()
                return True
            job.close = retain_then_close
            try:
                with mock.patch(__name__ + ".OwnedJob", return_value=job):
                    with self.assertRaises(subprocess.TimeoutExpired):
                        command([sys.executable, "-B", "-c", program, str(pidfile)], directory, timeout=1)
                self.assertEqual(len(child),1)
                self.assertEqual(kernel.WaitForSingleObject(child[0], 5000), 0, "owned child outlived timeout")
            finally:
                for handle in child:
                    kernel.CloseHandle(handle)


if __name__ == "__main__":
    if "--self-test" in sys.argv:
        unittest.main(argv=[sys.argv[0]])
    else:
        raise SystemExit(main())
