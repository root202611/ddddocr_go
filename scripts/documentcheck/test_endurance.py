"""Standard-library regression tests for predeclared endurance leak analysis."""

import unittest
from pathlib import Path
import tempfile
import endurance
import os
import subprocess
import sys
import ctypes
from ctypes import wintypes

try:
    from endurance import analyze
except ImportError:
    analyze = None


MIB = 1024 * 1024


class AnalysisTests(unittest.TestCase):
    def run_analysis(self, memory=None, handles=None, children=None, leftovers=None):
        self.assertTrue(callable(analyze), "metric analysis is not implemented")
        records = []
        for index in range(50):
            records.append({"idle": {"private_bytes": (memory or [300 * MIB] * 50)[index],
                                     "handles": (handles or [90] * 50)[index],
                                     "children": (children or [[]] * 50)[index]},
                            "temp_leftovers": (leftovers or [[]] * 50)[index],
                            "latency_ms": 100 + index, "valid": True})
        return analyze(records)

    def test_stable_allocator_noise_passes(self):
        result = self.run_analysis(memory=[(300 + i % 7) * MIB for i in range(50)])
        self.assertTrue(result["passed"])
        self.assertEqual(len(result["private"]["batch_medians"]), 5)

    def test_sustained_private_growth_fails(self):
        self.assertFalse(self.run_analysis(memory=[(300 + 3 * i) * MIB for i in range(50)])["passed"])

    def test_high_baseline_does_not_hide_sustained_growth(self):
        self.assertFalse(self.run_analysis(memory=[(1024 + 3 * i) * MIB for i in range(50)])["passed"])

    def test_large_late_growth_fails_even_without_three_increasing_batches(self):
        self.assertFalse(self.run_analysis(memory=[300 * MIB] * 40 + [600 * MIB] * 10)["passed"])

    def test_large_cache_step_requires_investigation(self):
        self.assertFalse(self.run_analysis(memory=[300 * MIB] * 20 + [396 * MIB] * 30)["passed"])

    def test_single_transient_private_peak_does_not_mean_leak(self):
        self.assertTrue(self.run_analysis(memory=[300 * MIB] * 25 + [800 * MIB] + [300 * MIB] * 24)["passed"])

    def test_small_one_time_allocator_cache_passes(self):
        self.assertTrue(self.run_analysis(memory=[300 * MIB] * 10 + [330 * MIB] * 40)["passed"])

    def test_one_handle_per_document_leak_fails(self):
        self.assertFalse(self.run_analysis(handles=[90 + i for i in range(50)])["passed"])

    def test_small_steady_handle_growth_fails(self):
        self.assertFalse(self.run_analysis(handles=[90 + i // 5 for i in range(50)])["passed"])

    def test_handle_noise_passes(self):
        self.assertTrue(self.run_analysis(handles=[90 + i % 3 for i in range(50)])["passed"])

    def test_idle_children_fail(self):
        self.assertFalse(self.run_analysis(children=[[]] * 49 + [[123]])["passed"])

    def test_temp_leftovers_fail(self):
        self.assertFalse(self.run_analysis(leftovers=[[]] * 49 + [["ocr-document-left"]])["passed"])

    def test_exactly_fifty_required(self):
        self.assertTrue(callable(analyze), "metric analysis is not implemented")
        self.assertFalse(analyze([])["passed"])


class DriverSafetyTests(unittest.TestCase):
    def api(self, name):
        function = getattr(endurance, name, None)
        self.assertTrue(callable(function), name + " is not implemented")
        return function

    def test_inventory_accepts_only_catalog_or_explicit_reviewed_pin(self):
        check = self.api("check_inventory_hash")
        check("a9594a9f815b26240a01e887f982ea77c51e212127311c4fcb730577b8d8091d",
              "a9594a9f815b26240a01e887f982ea77c51e212127311c4fcb730577b8d8091d")
        check("a97c3eabc33d3f0e5f0f9524748a633bd57d840434cf556a3221ae8eb6751057",
              "a9594a9f815b26240a01e887f982ea77c51e212127311c4fcb730577b8d8091d")
        with self.assertRaises(RuntimeError):
            check("0" * 64, "a9594a9f815b26240a01e887f982ea77c51e212127311c4fcb730577b8d8091d")

    def test_catalog_cannot_be_replaced_to_weaken_pins(self):
        check = self.api("check_catalog_hash")
        check("aec482cd9399a5d912508774cde4385505a46dfca8a0042013d41aaf9fab476e")
        with self.assertRaises(RuntimeError):
            check("0" * 64)

    def test_unknown_temp_names_are_not_hidden(self):
        check = self.api("temp_leftovers")
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "server.exe").touch()
            (root / "endurance.log").touch()
            self.assertEqual(check(root), [])
            (root / "multipart-123").touch()
            (root / "unexpected").mkdir()
            self.assertEqual(check(root), ["multipart-123", "unexpected"])

    def test_only_verified_startup_console_instance_is_infrastructure(self):
        baseline = self.api("baseline_consoles")
        classify = self.api("document_children")
        console = {"pid": 12, "creation_time": 101, "image_path": "C:\\Windows\\System32\\conhost.exe"}
        unknown = {"pid": 13, "creation_time": 102, "image_path": "C:\\Windows\\System32\\pdfinfo.exe"}
        fake = {"pid": 14, "creation_time": 103, "image_path": "C:\\Temp\\conhost.exe"}
        pinned = baseline([console, unknown, fake], "C:\\Windows")
        self.assertEqual(pinned, [console])
        self.assertEqual(classify([console, unknown, fake], pinned), [13, 14])
        later = dict(console, pid=15, creation_time=104)
        reused = dict(console, creation_time=105)
        self.assertEqual(classify([later, reused], pinned), [15, 12])

    def test_reused_pid_replaces_exited_handle(self):
        needs_open = self.api("child_needs_open")
        self.assertTrue(needs_open(12, {}, lambda handle: True))
        self.assertTrue(needs_open(12, {12: "old"}, lambda handle: False))
        self.assertFalse(needs_open(12, {12: "live"}, lambda handle: True))

    def test_toolhelp_unexpected_errors_fail_sampling(self):
        check = self.api("check_snapshot_end")
        check(18)
        for code in (0, 5, 87):
            with self.assertRaises(OSError):
                check(code)

    def test_sampling_error_retains_failure_stage(self):
        record = self.api("sampling_error")
        try:
            raise PermissionError(5, "denied")
        except OSError as error:
            result = record(error, "document_3")
        self.assertEqual(result["phase"], "document_3")
        self.assertEqual(result["errno"], 5)
        self.assertEqual(result["frames"][-1]["function"], "test_sampling_error_retains_failure_stage")

    @unittest.skipUnless(os.name == "nt", "Windows process rundown regression")
    def test_image_query_rundown_waits_for_same_handle_exit(self):
        metrics = self.fake_image_query(exits=True)
        try:
            child = metrics.instance(12, 1, "pdfinfo.exe", 99)
        except OSError as error:
            self.fail("pre-signal process exit must be verified with bounded retained-handle wait: " + str(error))
        self.assertEqual(child["image_path"], "")
        self.assertEqual(child["creation_time"], 123)
        self.assertEqual(metrics.kernel.waits, [0, 50])
        self.assertEqual(metrics.process_info_probes[0]["initial_error"], 5)
        self.assertEqual(metrics.process_info_probes[0]["final_wait_status"], 0)

    @unittest.skipUnless(os.name == "nt", "Windows persistent access failure regression")
    def test_live_image_query_denied_is_fatal_and_preserves_original_error(self):
        metrics = self.fake_image_query(exits=False)
        with self.assertRaises(OSError) as raised:
            metrics.instance(12, 1, "pdfinfo.exe", 99)
        self.assertEqual(raised.exception.winerror, 5)

    def fake_image_query(self, exits):
        class Kernel:
            def __init__(self):
                self.waits = []

            def GetProcessTimes(self, handle, created, exited, kernel, user):
                ctypes.cast(created, ctypes.POINTER(wintypes.FILETIME)).contents.dwLowDateTime = 123
                return True

            def QueryFullProcessImageNameW(self, handle, flags, buffer, size):
                ctypes.set_last_error(5)
                return False

            def WaitForSingleObject(self, handle, milliseconds):
                self.waits.append(milliseconds)
                ctypes.set_last_error(123)  # Must not overwrite the original API error.
                return 0 if exits and milliseconds == 50 else 258

        metrics = object.__new__(endurance.WindowsMetrics)
        metrics.kernel = Kernel()
        metrics.process_info_probes = []
        return metrics

    @unittest.skipUnless(os.name == "nt", "Windows retained process handle regression")
    def test_process_exit_before_image_query_is_not_sampling_error(self):
        metrics = endurance.WindowsMetrics(os.getpid())
        handle = None
        try:
            process = subprocess.Popen([sys.executable, "-B", "-c", "pass"],
                                       creationflags=subprocess.CREATE_NO_WINDOW)
            try:
                handle = metrics.kernel.OpenProcess(0x410 | 0x100000, False, process.pid)
                self.assertTrue(handle)
                process.wait(timeout=5)
                child = metrics.instance(process.pid, os.getpid(), "python.exe", handle)
                self.assertGreater(child["creation_time"], 0)
                self.assertEqual(endurance.baseline_consoles([child], os.environ["SystemRoot"]), [])
            finally:
                if process.poll() is None:
                    process.kill()
                    process.wait(timeout=5)
        finally:
            if handle:
                metrics.kernel.CloseHandle(handle)
            metrics.close()


if __name__ == "__main__":
    unittest.main()
