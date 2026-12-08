"""Dev-only Windows endurance driver, pure stdlib; no production Python.

Two full seven-fixture warmup cycles, then exactly 50 sequential requests.
No retries, GC requests, working-set trimming, downloads, or Git operations.
Thresholds below are fixed before measurement, not fitted to observed data.
"""

import ctypes
from ctypes import wintypes
import contextlib
import datetime
import hashlib
import json
import math
import ntpath
import os
from pathlib import Path
import platform
import statistics
import subprocess
import sys
import tempfile
import threading
import time

sys.dont_write_bytecode = True
import smoke_image_api as helper
import smoke_native_pdf as native
import smoke_scanned_pdf as scanned
import smoke_tika_image as tika

ROOT = Path(__file__).resolve().parents[2]
OUTPUT = ROOT / "docs/deeptutor-ocr-resource-endurance.json"
CYCLE = ("png", "jpeg", "native_text", "scanned", "same_page_mixed", "mixed_pages", "blank_page")
MIB = 1024 * 1024
THRESHOLDS = {
    "private_median_growth_bytes": 64 * MIB,
    "private_median_growth_fraction": 0.20,
    "private_sustained_slope_bytes_per_doc": 0.5 * MIB,
    "private_increasing_batch_bytes": 8 * MIB,
    "private_hard_growth_bytes": 256 * MIB,
    "handle_median_growth": 8,
    "handle_sustained_slope_per_doc": 0.1,
    "handle_sustained_growth": 4,
    "handle_increasing_batch": 0.5,
    "increasing_batch_count": 3,
    "batch_documents": 10,
    "idle_settle_seconds": 0.35,
    "sample_interval_seconds": 0.1,
}

# Reviewed tracked inventory differs from a stale catalog field; defer catalog
# correction to OCR007, without editing historical catalog/report evidence here.
REVIEWED_INVENTORY_SHA256 = "a97c3eabc33d3f0e5f0f9524748a633bd57d840434cf556a3221ae8eb6751057"
REVIEWED_CATALOG_SHA256 = "aec482cd9399a5d912508774cde4385505a46dfca8a0042013d41aaf9fab476e"


def check_catalog_hash(actual):
    if actual != REVIEWED_CATALOG_SHA256:
        raise RuntimeError("resource catalog differs from reviewed snapshot")


def check_inventory_hash(actual, expected):
    if actual not in (expected, REVIEWED_INVENTORY_SHA256):
        raise RuntimeError("Poppler inventory differs from catalog and explicit reviewed exception")


def temp_leftovers(temp):
    return sorted(str(p.relative_to(temp)) for p in temp.rglob("*")
                  if p.relative_to(temp).as_posix() not in ("server.exe", "endurance.log"))


def baseline_consoles(children, system_root):
    expected = ntpath.normcase(ntpath.join(system_root, "System32", "conhost.exe"))
    return [child for child in children if ntpath.normcase(child["image_path"]) == expected]


def document_children(children, baseline):
    identities = {(child["pid"], child["creation_time"]) for child in baseline}
    return [child["pid"] for child in children if (child["pid"], child["creation_time"]) not in identities]


def child_needs_open(pid, handles, is_live):
    return pid not in handles or not is_live(handles[pid])


def check_snapshot_end(code):
    if code != 18:  # ERROR_NO_MORE_FILES is the only successful enumeration end.
        raise OSError(code, "unexpected Toolhelp process enumeration failure")


def sampling_error(error, phase):
    frames = []
    tb = error.__traceback__
    while tb is not None:
        frame = tb.tb_frame
        frames.append({"function": frame.f_code.co_name, "line": tb.tb_lineno,
                       "pid": frame.f_locals.get("pid"), "handle": frame.f_locals.get("handle")})
        tb = tb.tb_next
    return {"error": type(error).__name__ + ": " + str(error), "errno": getattr(error, "errno", None),
            "winerror": getattr(error, "winerror", None), "phase": phase, "frames": frames}


def trend(values):
    """Theil-Sen slope resists isolated allocator/measurement spikes."""
    batches = [statistics.median(values[i:i + 10]) for i in range(0, 50, 10)]
    slope = statistics.median((values[j] - values[i]) / (j - i)
                              for i in range(50) for j in range(i + 1, 50))
    return {"first_batch_median": batches[0], "last_batch_median": batches[-1],
            "batch_medians": batches, "median_growth": batches[-1] - batches[0],
            "theil_sen_slope_per_document": slope, "min": min(values), "max": max(values)}


def analyze(records):
    if len(records) != 50:
        return {"passed": False, "failures": ["exactly 50 measured documents required"], "count": len(records)}
    memory = trend([r["idle"]["private_bytes"] for r in records])
    handles = trend([r["idle"]["handles"] for r in records])
    t = THRESHOLDS
    memory_limit = max(t["private_median_growth_bytes"], memory["first_batch_median"] * t["private_median_growth_fraction"])
    memory["effective_growth_threshold_bytes"] = memory_limit
    memory["increasing_batches"] = sum(b - a > t["private_increasing_batch_bytes"] for a, b in zip(memory["batch_medians"], memory["batch_medians"][1:]))
    handles["increasing_batches"] = sum(b - a > t["handle_increasing_batch"] for a, b in zip(handles["batch_medians"], handles["batch_medians"][1:]))
    failures = []
    if (memory["median_growth"] > memory_limit or memory["median_growth"] > t["private_hard_growth_bytes"] or
        (memory["theil_sen_slope_per_document"] > t["private_sustained_slope_bytes_per_doc"] and
         memory["increasing_batches"] >= t["increasing_batch_count"])):
        failures.append("postwarm private-memory growth requires investigation")
    if (handles["median_growth"] > t["handle_median_growth"] or
        (handles["median_growth"] > t["handle_sustained_growth"] and handles["theil_sen_slope_per_document"] > t["handle_sustained_slope_per_doc"] and
         handles["increasing_batches"] >= t["increasing_batch_count"])):
        failures.append("postwarm handle growth requires investigation")
    if any(r["idle"].get("document_children", r["idle"]["children"]) for r in records):
        failures.append("owned descendants remain after document")
    if any(r["temp_leftovers"] for r in records):
        failures.append("document temporary leftovers")
    if not all(r["valid"] for r in records):
        failures.append("invalid document response")
    latencies = sorted(r["latency_ms"] for r in records)
    return {"passed": not failures, "failures": failures, "count": 50,
            "private": memory, "handles": handles,
            "latency_ms": {"min": latencies[0], "median": statistics.median(latencies),
                           "p95_nearest_rank": latencies[math.ceil(0.95 * len(latencies)) - 1], "max": latencies[-1]},
            "interpretation": "Local bounded leak screen, not a proof of no small leaks or throughput qualification."}


class Memory(ctypes.Structure):
    _fields_ = [("cb", wintypes.DWORD), ("PageFaultCount", wintypes.DWORD)] + [
        (name, ctypes.c_size_t) for name in ("PeakWorkingSetSize", "WorkingSetSize", "QuotaPeakPagedPoolUsage",
        "QuotaPagedPoolUsage", "QuotaPeakNonPagedPoolUsage", "QuotaNonPagedPoolUsage", "PagefileUsage",
        "PeakPagefileUsage", "PrivateUsage")]


class ProcessEntry(ctypes.Structure):
    _fields_ = [("dwSize", wintypes.DWORD), ("cntUsage", wintypes.DWORD), ("th32ProcessID", wintypes.DWORD),
               ("th32DefaultHeapID", ctypes.c_size_t), ("th32ModuleID", wintypes.DWORD), ("cntThreads", wintypes.DWORD),
               ("th32ParentProcessID", wintypes.DWORD), ("pcPriClassBase", wintypes.LONG),
               ("dwFlags", wintypes.DWORD), ("szExeFile", wintypes.WCHAR * 260)]


class MemoryStatus(ctypes.Structure):
    _fields_ = [("length", wintypes.DWORD), ("load_percent", wintypes.DWORD)] + [
        (name, ctypes.c_ulonglong) for name in ("total_physical", "available_physical", "total_pagefile",
        "available_pagefile", "total_virtual", "available_virtual", "available_extended_virtual")]


def host_info():
    import winreg
    with winreg.OpenKey(winreg.HKEY_LOCAL_MACHINE, r"HARDWARE\DESCRIPTION\System\CentralProcessor\0") as key:
        cpu = winreg.QueryValueEx(key, "ProcessorNameString")[0].strip()
    memory = MemoryStatus()
    memory.length = ctypes.sizeof(memory)
    kernel = ctypes.WinDLL("kernel32", use_last_error=True)
    kernel.GlobalMemoryStatusEx.argtypes = [ctypes.POINTER(MemoryStatus)]
    kernel.GlobalMemoryStatusEx.restype = wintypes.BOOL
    if not kernel.GlobalMemoryStatusEx(ctypes.byref(memory)):
        raise ctypes.WinError(ctypes.get_last_error())
    return {"platform": platform.platform(), "machine": platform.machine(), "python": sys.version,
            "windows_version": str(sys.getwindowsversion()), "cpu_model": cpu,
            "physical_ram_bytes": memory.total_physical, "available_physical_ram_at_start_bytes": memory.available_physical,
            "memory_load_at_start_percent": memory.load_percent, "logical_cpu_count": os.cpu_count(),
            "computer_name": platform.node()}


class WindowsMetrics:
    """Queries only owned server + Toolhelp-discovered descendants; never kills."""
    def __init__(self, pid):
        if os.name != "nt":
            raise RuntimeError("this evidence driver requires Windows ctypes process counters")
        self.pid = pid
        self.kernel = ctypes.WinDLL("kernel32", use_last_error=True)
        self.psapi = ctypes.WinDLL("psapi", use_last_error=True)
        signatures = {
            "OpenProcess": ([wintypes.DWORD, wintypes.BOOL, wintypes.DWORD], wintypes.HANDLE),
            "CloseHandle": ([wintypes.HANDLE], wintypes.BOOL),
            "GetProcessHandleCount": ([wintypes.HANDLE, ctypes.POINTER(wintypes.DWORD)], wintypes.BOOL),
            "CreateToolhelp32Snapshot": ([wintypes.DWORD, wintypes.DWORD], wintypes.HANDLE),
            "Process32FirstW": ([wintypes.HANDLE, ctypes.POINTER(ProcessEntry)], wintypes.BOOL),
            "Process32NextW": ([wintypes.HANDLE, ctypes.POINTER(ProcessEntry)], wintypes.BOOL),
            "WaitForSingleObject": ([wintypes.HANDLE, wintypes.DWORD], wintypes.DWORD),
            "GetProcessTimes": ([wintypes.HANDLE] + [ctypes.POINTER(wintypes.FILETIME)] * 4, wintypes.BOOL),
            "QueryFullProcessImageNameW": ([wintypes.HANDLE, wintypes.DWORD, wintypes.LPWSTR, ctypes.POINTER(wintypes.DWORD)], wintypes.BOOL),
        }
        for name, (args, result) in signatures.items():
            function = getattr(self.kernel, name)
            function.argtypes, function.restype = args, result
        self.psapi.GetProcessMemoryInfo.argtypes = [wintypes.HANDLE, ctypes.POINTER(Memory), wintypes.DWORD]
        self.psapi.GetProcessMemoryInfo.restype = wintypes.BOOL
        self.handle = self.kernel.OpenProcess(0x410 | 0x100000, False, pid)
        if not self.handle:
            raise ctypes.WinError(ctypes.get_last_error())
        self.children = {}
        self.observed = []
        self.instances = {}
        self.baseline = []
        self.parent_threads = None
        self.process_info_probes = []

    def is_live(self, handle):
        result = self.kernel.WaitForSingleObject(handle, 0)
        if result not in (0, 258):
            raise ctypes.WinError(ctypes.get_last_error())
        return result == 258

    def instance(self, pid, parent, name, handle):
        created, exited, kernel, user = (wintypes.FILETIME() for _ in range(4))
        if not self.kernel.GetProcessTimes(handle, ctypes.byref(created), ctypes.byref(exited), ctypes.byref(kernel), ctypes.byref(user)):
            raise ctypes.WinError(ctypes.get_last_error())
        buffer = ctypes.create_unicode_buffer(32768)
        size = wintypes.DWORD(len(buffer))
        if not self.kernel.QueryFullProcessImageNameW(handle, 0, buffer, ctypes.byref(size)):
            error_code = ctypes.get_last_error()
            first_status = 258 if self.is_live(handle) else 0
            started = time.monotonic()
            status = first_status
            # A terminated Windows process can deny image queries before its
            # retained process object becomes signaled. Prove exit, not "ignore 5".
            if first_status == 258 and error_code in (5, 31):
                status = self.kernel.WaitForSingleObject(handle, 50)
            self.process_info_probes.append({"api": "QueryFullProcessImageNameW", "pid": pid,
                "parent_pid": parent, "exe": name, "creation_time": (created.dwHighDateTime << 32) | created.dwLowDateTime,
                "initial_error": error_code, "first_wait_status": first_status,
                "final_wait_status": status, "maximum_wait_ms": 50 if first_status == 258 and error_code in (5, 31) else 0,
                "elapsed_wait_ms": round((time.monotonic() - started) * 1000, 3),
                "classification": "verified_exit" if status == 0 else "fatal_not_verified_exited"})
            if status != 0:
                raise ctypes.WinError(error_code)
            buffer.value = ""  # Exited between open/query; never baseline-exempt.
        return {"pid": pid, "parent_pid": parent, "exe": name, "image_path": buffer.value,
                "creation_time": (created.dwHighDateTime << 32) | created.dwLowDateTime}

    def close(self):
        for handle in list(self.children.values()) + [self.handle]:
            self.kernel.CloseHandle(handle)

    def memory(self, handle):
        counters = Memory()
        counters.cb = ctypes.sizeof(counters)
        if not self.psapi.GetProcessMemoryInfo(handle, ctypes.byref(counters), counters.cb):
            raise ctypes.WinError(ctypes.get_last_error())
        count = wintypes.DWORD()
        if not self.kernel.GetProcessHandleCount(handle, ctypes.byref(count)):
            raise ctypes.WinError(ctypes.get_last_error())
        return {"private_bytes": counters.PrivateUsage, "working_set_bytes": counters.WorkingSetSize,
                "peak_working_set_bytes": counters.PeakWorkingSetSize,
                "peak_pagefile_bytes": counters.PeakPagefileUsage, "handles": count.value}

    def discover(self):
        snapshot = self.kernel.CreateToolhelp32Snapshot(2, 0)
        if snapshot == ctypes.c_void_p(-1).value:
            raise ctypes.WinError(ctypes.get_last_error())
        entries = []
        try:
            entry = ProcessEntry()
            entry.dwSize = ctypes.sizeof(entry)
            ok = self.kernel.Process32FirstW(snapshot, ctypes.byref(entry))
            while ok:
                entries.append((entry.th32ProcessID, entry.th32ParentProcessID, entry.szExeFile))
                if entry.th32ProcessID == self.pid:
                    self.parent_threads = entry.cntThreads
                ok = self.kernel.Process32NextW(snapshot, ctypes.byref(entry))
            check_snapshot_end(ctypes.get_last_error())
        finally:
            self.kernel.CloseHandle(snapshot)
        family = {self.pid}
        family.update(pid for pid, handle in self.children.items() if self.is_live(handle))
        changed = True
        while changed:
            changed = False
            for pid, parent, name in entries:
                if parent not in family or pid in family:
                    continue
                family.add(pid)
                changed = True
                if child_needs_open(pid, self.children, self.is_live):
                    handle = self.kernel.OpenProcess(0x410 | 0x100000, False, pid)
                    if handle:
                        if pid in self.children:
                            self.kernel.CloseHandle(self.children[pid])
                        self.children[pid] = handle
                        self.instances[pid] = self.instance(pid, parent, name, handle)
                        self.observed.append(self.instances[pid])
                    elif ctypes.get_last_error() != 87:
                        raise ctypes.WinError(ctypes.get_last_error())
        return [pid for pid, handle in self.children.items() if self.is_live(handle)]

    def sample(self):
        live = self.discover()
        result = self.memory(self.handle)
        result["children"] = live
        result["child_instances"] = [self.instances[pid] for pid in live]
        result["document_children"] = document_children(result["child_instances"], self.baseline)
        result["threads"] = self.parent_threads
        result["child_metrics"] = []
        for pid in live:
            try:
                result["child_metrics"].append(dict(self.memory(self.children[pid]), pid=pid))
            except OSError:
                # A short-lived Poppler process can exit between snapshot/query.
                if self.is_live(self.children[pid]):
                    raise
        return result


class Sampler:
    def __init__(self, metrics):
        self.metrics, self.samples, self.errors = metrics, [], []
        self.stop = threading.Event()
        self.started = time.monotonic()
        self.label = "startup"
        self.thread = threading.Thread(target=self.run, name="owned-process-sampler", daemon=True)

    def run(self):
        while not self.stop.is_set():
            try:
                self.samples.append(dict(self.metrics.sample(), seconds=round(time.monotonic() - self.started, 4), phase=self.label))
            except Exception as error:
                failure = sampling_error(error, self.label)
                self.errors.append(failure)
                print("sampling failure " + json.dumps(failure), flush=True)
            self.stop.wait(THRESHOLDS["sample_interval_seconds"])

    def idle(self, label):
        self.label = label + "_idle"
        time.sleep(THRESHOLDS["idle_settle_seconds"])
        # All metrics calls stay on one sampling thread, including Toolhelp state.
        before = len(self.samples)
        deadline = time.monotonic() + 2
        while len(self.samples) == before and time.monotonic() < deadline:
            time.sleep(0.01)
        if len(self.samples) == before:
            raise RuntimeError("no idle metric sample")
        return self.samples[-1]


def sha(path):
    digest = hashlib.sha256()
    with Path(path).open("rb") as stream:
        for block in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(block)
    return digest.hexdigest()


def source_hashes():
    paths = [ROOT / "go.mod", ROOT / "go.sum"]
    for folder in ("cmd", "internal"):
        paths.extend(p for p in (ROOT / folder).rglob("*.go") if not p.name.endswith("_test.go"))
    return {str(p.relative_to(ROOT)).replace("\\", "/"): sha(p) for p in sorted(paths)}


def verify_resources(report, catalog):
    check_catalog_hash(sha(ROOT / "scripts/documentcheck/resources.json"))
    resources = {}
    for item in catalog["models"].values():
        actual = sha(ROOT / item["path"])
        if actual != item["sha256"]:
            raise RuntimeError("model SHA mismatch: " + item["path"])
        resources[item["path"]] = actual
    inventory = ROOT / catalog["pdf_distribution"]["inventory"]
    check_inventory_hash(sha(inventory), catalog["pdf_distribution"]["inventory_sha256"])
    report["poppler_inventory_hash"] = {"actual": sha(inventory),
        "catalog_expected": catalog["pdf_distribution"]["inventory_sha256"],
        "catalog_matches": sha(inventory) == catalog["pdf_distribution"]["inventory_sha256"],
        "reviewed_exception_sha256": REVIEWED_INVENTORY_SHA256,
        "verification": "Only exact reviewed tracked inventory exception allowed (preexisting stale catalog field, deferred OCR007). All listed installed files plus independent four tool pins checked. No claim of perfect catalog consistency."}
    for name, expected in catalog["pdf_distribution"]["tools"].items():
        if sha(ROOT / catalog["pdf_tool_dir"] / (name + ".exe")) != expected:
            raise RuntimeError("pinned Poppler executable SHA mismatch: " + name)
    for item in json.loads(inventory.read_text(encoding="utf-8")):
        path = ROOT / "tools/poppler" / item["path"]
        actual = sha(path)
        if actual != item["sha256"]:
            raise RuntimeError("Poppler SHA mismatch: " + item["path"])
        resources[str(path.relative_to(ROOT)).replace("\\", "/")] = actual
    for name in ("onnxruntime.dll", "common_old.onnx", "common_old.charset.json", "scripts/documentcheck/resources.json", "scripts/documentcheck/poppler-distribution.json"):
        resources[name] = sha(ROOT / name)
    report["resource_sha256"] = resources


def busy_checks(phase, base, conn, fixtures):
    """Upload held by caller occupies the shared slot; zero retry/probe loops."""
    time.sleep(0.15)
    health = helper.request(base, "/health", timeout=5)
    helper.envelope(phase, "health_busy", health, 200)
    tika.version(phase, base, "version_busy", 200)
    body, media = helper.multipart(fixtures["legacy"], "captcha1.png")
    legacy = helper.request(base, "/ocr", body, media, timeout=5)
    if helper.envelope(phase, "legacy_busy", legacy, 200) != "MtJe":
        raise RuntimeError("legacy OCR contract changed while busy")
    rejected = tika.request(base, "PUT", "/tika", fixtures["png"], tika.tika_headers())
    phase["requests"]["rejected_busy"] = rejected
    if rejected["http_status"] != 429 or rejected["retry_after"] != "1":
        raise RuntimeError("held upload did not reserve admission with Retry-After 1")


def document(base, kind, index, fixtures, references, expected_markdown, busy=False):
    path = "/ocr/document" if index % 2 == 0 else "/tika"
    extension = "png" if kind == "png" else "jpg" if kind == "jpeg" else "pdf"
    data = fixtures[kind]
    if path == "/ocr/document":
        body, media = helper.multipart(data, kind + "." + extension, {"return_boxes": "true"})
        method, headers = "POST", {"Content-Type": media}
    else:
        body = data
        method, headers = "PUT", tika.tika_headers("image/png" if extension == "png" else "image/jpeg" if extension == "jpg" else "application/pdf")
    phase = {"checks": [], "requests": {}}
    if busy:
        conn = tika.connection(base)
        started = time.monotonic()
        try:
            conn.putrequest(method, path)
            for key, value in dict(headers, **{"Content-Length": str(len(body))}).items():
                conn.putheader(key, value)
            conn.endheaders()
            conn.send(body[:1])
            busy_checks(phase, base, conn, fixtures)
            conn.send(body[1:])
            with conn.getresponse() as response:
                record = tika.response_record(response, started)
        finally:
            conn.close()
    else:
        record = scanned.request(base, method, path, body, headers)
    if path == "/ocr/document":
        result = native.json_response(phase, kind, record, 200)
        if kind in ("png", "jpeg"):
            helper.validate_document(phase, kind, result, True)
        else:
            scanned.validate_pdf(phase, kind, result, references[kind], True)
        markdown = result["markdown"]
    else:
        markdown = tika.plain_response(phase, kind, record, 200, tika.MARKDOWN)
        expected_pages = 1 if kind in ("png", "jpeg") else len(references[kind])
        if markdown.count("## Page ") != expected_pages:
            raise RuntimeError("Tika page count mismatch")
    if kind in expected_markdown and markdown != expected_markdown[kind]:
        raise RuntimeError("document Markdown differs from full warmup reference: " + kind)
    expected_markdown[kind] = markdown
    page_count = 1 if kind in ("png", "jpeg") else len(references[kind])
    return {"fixture": kind, "endpoint": path, "valid": True, "http_status": record["http_status"],
            "latency_ms": record["duration_ms"], "response_bytes": len(record["body"].encode("utf-8")),
            "page_count": page_count, "derived_request_latency_per_page_ms": round(record["duration_ms"] / page_count, 3),
            "per_page_metric_definition": "Derived whole HTTP request latency / page count, NOT independently timed pages.",
            "markdown_sha256": hashlib.sha256(markdown.encode("utf-8")).hexdigest(),
            "checks": len(phase["checks"]), "busy_probes": phase["requests"] if busy else None}


@contextlib.contextmanager
def server_metrics(executable, env, temp, phase, report):
    metrics = None
    try:
        with helper.server(executable, env, temp, phase) as (base, log_path):
            metrics = WindowsMetrics(phase["pid"])
            yield base, log_path, metrics
    finally:
        if metrics is not None:
            try:
                deadline = time.monotonic() + 5
                live = [pid for pid, handle in metrics.children.items() if metrics.is_live(handle)]
                while live and time.monotonic() < deadline:
                    time.sleep(0.05)
                    live = [pid for pid, handle in metrics.children.items() if metrics.is_live(handle)]
                report["live_owned_descendants_after_server_stop"] = live
                report["all_observed_descendants_exited_after_server_stop"] = not live
            finally:
                metrics.close()


def measure(executable, env, temp, report, fixtures, references):
    phase = {"name": "endurance", "requests": {}}
    report["server"] = phase
    with server_metrics(executable, env, temp, phase, report) as (base, log_path, metrics):
        sampler = Sampler(metrics)
        sampler.thread.start()
        try:
            report["startup_baseline"] = sampler.idle("startup")
            metrics.baseline = baseline_consoles(report["startup_baseline"]["child_instances"], os.environ["SystemRoot"])
            report["baseline_console_infrastructure"] = metrics.baseline
            report["child_accounting"] = "Raw children always retained. Only exact startup System32/conhost.exe PID+creation-time instances are infrastructure, never PDF tools or later consoles. All observed descendants, including baseline console, must exit after owned server stops."
            expected = {}
            for index in range(14):
                sampler.label = "warmup_" + str(index + 1)
                row = document(base, CYCLE[index % 7], index, fixtures, references, expected, busy=index == 0)
                row["idle"] = sampler.idle("warmup_" + str(index + 1))
                row["temp_leftovers"] = temp_leftovers(temp)
                report["warmups"].append(row)
                print("warmup {}/14 {} {} {:.1f}ms".format(index + 1, row["fixture"], row["endpoint"], row["latency_ms"]), flush=True)
            report["postwarm_baseline"] = sampler.idle("postwarm")
            for index in range(50):
                label = "document_" + str(index + 1)
                sampler.label = label
                start_sample = len(sampler.samples)
                try:
                    row = document(base, CYCLE[index % 7], index, fixtures, references, expected)
                except Exception as error:
                    # Never retry; preserve exact failed position and stop the run.
                    report["documents"].append({"number": index + 1, "fixture": CYCLE[index % 7], "valid": False,
                                                "error": type(error).__name__ + ": " + str(error)})
                    raise
                row["number"] = index + 1
                row["idle"] = sampler.idle(label)
                row["temp_leftovers"] = temp_leftovers(temp)
                active = sampler.samples[start_sample:]
                row["sampled_peak_private_bytes"] = max(s["private_bytes"] for s in active)
                row["sampled_peak_working_set_bytes"] = max(s["working_set_bytes"] for s in active)
                row["sampled_peak_children"] = max(len(s["children"]) for s in active)
                row["sampled_peak_family_private_bytes"] = max(s["private_bytes"] + sum(c["private_bytes"] for c in s["child_metrics"]) for s in active)
                report["documents"].append(row)
                print("document {}/50 {} {} {:.1f}ms private={:.1f}MiB handles={}".format(
                    index + 1, row["fixture"], row["endpoint"], row["latency_ms"], row["idle"]["private_bytes"] / MIB, row["idle"]["handles"]), flush=True)
            time.sleep(2)
            report["final_idle"] = sampler.idle("final")
            report["final_temp_leftovers"] = temp_leftovers(temp)
            report["analysis"] = analyze(report["documents"])
            report["health_after"] = helper.request(base, "/health")
            tika.version(phase, base, "version_after", 200)
        finally:
            sampler.stop.set()
            sampler.thread.join(timeout=5)
            report["samples"] = sampler.samples
            report["sampling_errors"] = sampler.errors
            report["observed_descendants"] = metrics.observed
            report["process_info_probes"] = metrics.process_info_probes
            report["live_descendants_before_stop"] = metrics.discover()
            report["live_document_descendants_before_stop"] = document_children(
                [metrics.instances[pid] for pid in report["live_descendants_before_stop"]], metrics.baseline)
            report["sampler_stopped"] = not sampler.thread.is_alive()
            if sampler.samples:
                report["peaks"] = {key: max(s[key] for s in sampler.samples) for key in (
                    "private_bytes", "working_set_bytes", "peak_working_set_bytes", "peak_pagefile_bytes", "handles", "threads")}
                report["peaks"]["sampled_children"] = max(len(s["children"]) for s in sampler.samples)
                report["peaks"]["sampled_document_children"] = max(len(s["document_children"]) for s in sampler.samples)


def main():
    report = {"schema_version": 1, "started_utc": datetime.datetime.now(datetime.timezone.utc).isoformat(),
              "source_commit": "c17d328", "source_provenance": "user supplied; no Git invoked",
              "source_scope": "local working tree including parent OCR006 telemetry changes",
              "script_sha256": sha(__file__), "analysis_test_sha256": sha(Path(__file__).with_name("test_endurance.py")),
              "build_env": dict(helper.BUILD_ENV), "thresholds_predeclared": dict(THRESHOLDS),
              "method": "Two complete alternating seven-input warmup cycles; exactly 50 sequential alternating JSON/Tika documents. Idle sampling after 350ms; 100ms Toolhelp + native counters throughout.",
              "sampling_limitations": "100ms snapshots may miss short-lived Poppler children; observed OS peaks are process lifetime peaks, sampled family peaks are lower bounds. No ETW or kernel accounting.",
              "client_retries": 0, "working_set_trimmed": False, "forced_gc": False,
              "not_claimed": ["throughput benchmark", "clean Windows 10 qualification", "NAS or DeepTutor target acceptance", "unbounded endurance", "absence of leaks below declared thresholds"],
              "warmups": [], "documents": [], "all_passed": False}
    temp = None
    try:
        if os.name != "nt":
            raise RuntimeError("Windows-only native resource measurement")
        report["host"] = host_info()
        if OUTPUT.exists():
            previous = json.loads(OUTPUT.read_text(encoding="utf-8"))
            report["previous_run_summary"] = {"script_sha256": previous.get("script_sha256"),
                "finished_utc": previous.get("finished_utc"), "documents_completed": len(previous.get("documents", [])),
                "all_passed": previous.get("all_passed"), "error": previous.get("error"),
                "sampling_errors_count": len(previous.get("sampling_errors", [])),
                "sampling_errors_examples": previous.get("sampling_errors", [])[:8],
                "analysis": previous.get("analysis"), "scope": "Historical preliminary run only, not substituted for this final exact-script measurement."}
            history = list(previous.get("prior_sampling_failures", []))
            older = previous.get("previous_run_summary", {})
            if older.get("sampling_errors_count", 0):
                history.append(older)
            if previous.get("sampling_errors"):
                history.append(report["previous_run_summary"])
            report["prior_sampling_failures"] = history[-5:]
        fixtures, references = scanned.load_fixtures(report)
        catalog = json.loads((ROOT / "scripts/documentcheck/resources.json").read_text(encoding="utf-8"))
        verify_resources(report, catalog)
        report["source_sha256_before_build"] = source_hashes()
        report["workingtree_fingerprint_sha256"] = hashlib.sha256(json.dumps(
            report["source_sha256_before_build"], sort_keys=True).encode("utf-8")).hexdigest()
        report["helper_sha256"] = {name: sha(ROOT / "scripts/documentcheck" / name) for name in (
            "smoke_image_api.py", "smoke_native_pdf.py", "smoke_tika_image.py", "smoke_scanned_pdf.py")}
        temp_root = Path(os.environ["LOCALAPPDATA"]) / "Temp"
        if temp_root.drive.lower() != "c:":
            raise RuntimeError("owned build directory must be on C:")
        with tempfile.TemporaryDirectory(prefix="ocr-resource-endurance-", dir=temp_root) as directory:
            temp = Path(directory)
            executable = temp / "server.exe"
            env = native.fresh_environment(temp)
            env.update(native.PDF_CONFIG)
            env.update(OCR_DOCUMENT_ENABLED="true", OCR_DOCUMENT_TIMEOUT_SECONDS="240")
            for key, name in (("det", "OCR_DET_MODEL_PATH"), ("rec", "OCR_REC_MODEL_PATH"), ("keys", "OCR_KEYS_PATH")):
                env[name] = str(ROOT / catalog["models"][key]["path"])
            report["ocr_environment_reset"] = True
            report["server_config"] = {key: value for key, value in env.items() if key.startswith("OCR_")}
            result = subprocess.run(["go", "build", "-o", str(executable), "./cmd/server"], cwd=ROOT, env=env,
                                    capture_output=True, text=True, timeout=120, creationflags=helper.HIDDEN)
            report["build_output_drive"], report["build_exit_code"] = temp.drive, result.returncode
            if result.returncode:
                raise RuntimeError("Go build failed: " + (result.stderr + result.stdout)[-4000:])
            report["binary_sha256"] = sha(executable)
            measure(executable, env, temp, report, fixtures, references)
        report["source_sha256_after_measurement"] = source_hashes()
        report["source_unchanged_during_measurement"] = report["source_sha256_before_build"] == report["source_sha256_after_measurement"]
        resources_after = {}
        verify_resources(resources_after, catalog)
        report["resources_unchanged_during_measurement"] = (report["resource_sha256"] == resources_after["resource_sha256"] and
            report["poppler_inventory_hash"] == resources_after["poppler_inventory_hash"])
        fixtures_after = {}
        scanned.load_fixtures(fixtures_after)
        report["fixtures_unchanged_during_measurement"] = report["fixture_sha256"] == fixtures_after["fixture_sha256"]
        report["script_unchanged_during_measurement"] = report["script_sha256"] == sha(__file__)
        report["analysis_tests_unchanged_during_measurement"] = report["analysis_test_sha256"] == sha(Path(__file__).with_name("test_endurance.py"))
        report["helpers_unchanged_during_measurement"] = all(sha(ROOT / "scripts/documentcheck" / name) == digest
            for name, digest in report["helper_sha256"].items())
        report["all_passed"] = (report.get("analysis", {}).get("passed", False) and
            not report.get("sampling_errors") and report.get("sampler_stopped", False) and
            not report.get("live_document_descendants_before_stop") and not report.get("final_temp_leftovers") and
            report["final_idle"]["document_children"] == [] and report["server"].get("owned_process_stopped", False) and
            report.get("all_observed_descendants_exited_after_server_stop", False) and
            all(not row["idle"]["document_children"] and not row["temp_leftovers"] for row in report["warmups"]) and
            report.get("health_after", {}).get("http_status") == 200 and report["source_unchanged_during_measurement"] and
            all(report[key] for key in ("resources_unchanged_during_measurement", "fixtures_unchanged_during_measurement",
                "script_unchanged_during_measurement", "analysis_tests_unchanged_during_measurement", "helpers_unchanged_during_measurement")))
    except Exception as error:
        report["error"] = type(error).__name__ + ": " + str(error)
    finally:
        report["temporary_directory_removed"] = temp is not None and not temp.exists()
        report["all_passed"] = report["all_passed"] and report["temporary_directory_removed"]
    report["finished_utc"] = datetime.datetime.now(datetime.timezone.utc).isoformat()
    OUTPUT.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print("all_passed=" + str(report["all_passed"]) + "; report=" + str(OUTPUT), flush=True)
    return 0 if report["all_passed"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
