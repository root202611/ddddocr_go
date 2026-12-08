"""Dev-only tests for the Windows PowerShell 5.1 package preflight."""
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]
CORE = ["ocr_api.exe", "onnxruntime.dll", "common_old.onnx", "common_old.charset.json",
        "models/document/ch_PP-OCRv5_mobile_det.onnx", "models/document/ch_PP-OCRv5_rec_mobile_infer.onnx",
        "models/document/ppocrv5_dict.txt"] + ["tools/poppler/Library/bin/" + name + ".exe" for name in
        ("pdfinfo", "pdftotext", "pdftoppm", "pdfimages")]
CORE += ["tools/poppler/release-distribution.json", "tools/poppler/wrapper-LICENSE", "tools/poppler/conda-notices.json",
         "licenses/onnxruntime-1.25.0/LICENSE", "licenses/onnxruntime-1.25.0/ThirdPartyNotices.txt",
         "licenses/go-1.25.0/LICENSE", "licenses/go-1.25.0/PATENTS", "licenses/SOURCES.json",
         "licenses/ddddocr-cc3351e0/LICENSE", "licenses/rapidocr-3.4.2/LICENSE", "licenses/paddleocr-3.0.0/LICENSE",
         "licenses/rapidocr-modelscope-v3.4.0/MODEL_CARD.md", "start-document.bat", "start-legacy.bat",
         "ocr.config.example.psd1", "PROVENANCE.md", "OPERATIONS.md"]
CORE += ["msvcp140.dll", "msvcp140_1.dll", "vcruntime140.dll", "vcruntime140_1.dll"]


@unittest.skipUnless(os.name == "nt", "PowerShell Windows launchers")
class Launchers(unittest.TestCase):
    def setUp(self):
        self.owned = tempfile.TemporaryDirectory(prefix="ocr-launcher-test-")
        self.addCleanup(self.owned.cleanup)
        self.root = Path(self.owned.name) / "package space"
        self.root.mkdir()
        for name in CORE:
            file = self.root / name
            file.parent.mkdir(parents=True, exist_ok=True)
            file.write_bytes(b"fake resource for preflight only")
        for name in ("start.ps1", "verify-release.ps1"):
            shutil.copyfile(ROOT / "scripts/release" / name, self.root / name)
        data = (self.root / "tools/poppler/Library/bin/pdfinfo.exe").read_bytes()
        (self.root / "tools/poppler/release-distribution.json").write_text(json.dumps([
            {"path": "Library/bin/pdfinfo.exe", "bytes": len(data), "sha256": hashlib.sha256(data).hexdigest()}]), encoding="utf-8")
        self.write_manifest()

    def write_manifest(self):
        files = []
        for file in sorted(self.root.rglob("*")):
            if file.is_file() and file.name != "manifest.json":
                data = file.read_bytes()
                files.append({"path": file.relative_to(self.root).as_posix(), "bytes": len(data),
                              "sha256": hashlib.sha256(data).hexdigest()})
        self.manifest = {"schema_version": 1, "platform": "windows/amd64", "files": files}
        (self.root / "manifest.json").write_text(json.dumps(self.manifest), encoding="utf-8")

    def run_ps(self, script, *args, env=None):
        return subprocess.run(["powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File",
                               str(self.root / script)] + list(args), cwd=os.environ["TEMP"],
                              env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                              timeout=30, creationflags=subprocess.CREATE_NO_WINDOW)

    def test_preflight_resolves_package_and_ignores_inherited_model_paths(self):
        env = dict(os.environ, OCR_DET_MODEL_PATH="C:\\private.onnx", OCR_DOCUMENT_ENABLED="false")
        result = self.run_ps("start.ps1", "-Mode", "Document", "-CheckOnly", env=env)
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertIn(b"PREFLIGHT_OK mode=Document", result.stdout)
        self.assertNotIn(b"private.onnx", result.stdout)
        self.assertIn(b"resource_paths_ascii=True", result.stdout)
        self.assertEqual(self.run_ps("start.ps1", "-Mode", "Legacy", "-CheckOnly").returncode, 0)

    def test_unicode_install_uses_ascii_alias_or_fails_explicitly(self):
        import ctypes
        target = self.root.with_name("package 中文")
        self.root.rename(target)
        self.root = target
        api = ctypes.WinDLL("kernel32", use_last_error=True)
        api.GetShortPathNameW.argtypes = [ctypes.c_wchar_p, ctypes.c_wchar_p, ctypes.c_uint]
        api.GetShortPathNameW.restype = ctypes.c_uint
        buffer = ctypes.create_unicode_buffer(32768)
        size = api.GetShortPathNameW(str(target), buffer, len(buffer))
        result = self.run_ps("start.ps1", "-CheckOnly")
        if size and buffer.value.isascii():
            self.assertEqual(result.returncode, 0, result.stdout)
            self.assertIn(b"resource_paths_ascii=True", result.stdout)
        else:
            self.assertNotEqual(result.returncode, 0)
            self.assertIn(b"ASCII", result.stdout)

    def test_missing_and_changed_files_fail(self):
        (self.root / "onnxruntime.dll").unlink()
        self.assertNotEqual(self.run_ps("verify-release.ps1").returncode, 0)
        (self.root / "onnxruntime.dll").write_bytes(b"tampered")
        self.assertNotEqual(self.run_ps("verify-release.ps1").returncode, 0)

    def test_manifest_cannot_omit_required_components(self):
        self.manifest["files"] = [entry for entry in self.manifest["files"] if entry["path"] != "onnxruntime.dll"]
        (self.root / "manifest.json").write_text(json.dumps(self.manifest), encoding="utf-8")
        self.assertNotEqual(self.run_ps("verify-release.ps1").returncode, 0)

    def test_manifest_cannot_omit_app_local_vc(self):
        self.manifest["files"] = [entry for entry in self.manifest["files"] if entry["path"] != "msvcp140.dll"]
        (self.root / "manifest.json").write_text(json.dumps(self.manifest), encoding="utf-8")
        self.assertNotEqual(self.run_ps("verify-release.ps1").returncode, 0)

    def test_manifest_rejects_traversal_duplicates_and_absolute(self):
        for bad in ("../secret", "C:/secret", "models/CON.txt", "models/aa.", "a\\b"):
            self.write_manifest()
            self.manifest["files"][0]["path"] = bad
            (self.root / "manifest.json").write_text(json.dumps(self.manifest), encoding="utf-8")
            self.assertNotEqual(self.run_ps("verify-release.ps1").returncode, 0)
        self.write_manifest()
        self.manifest["files"].append(dict(self.manifest["files"][0]))
        (self.root / "manifest.json").write_text(json.dumps(self.manifest), encoding="utf-8")
        self.assertNotEqual(self.run_ps("verify-release.ps1").returncode, 0)

    def test_backslash_escape_with_real_valid_outside_file_is_rejected(self):
        outside = Path(self.owned.name) / "outside.txt"
        outside.write_bytes(b"owned sentinel")
        data = outside.read_bytes()
        self.manifest["files"].append({"path": ".." + chr(92) + "outside.txt", "bytes": len(data),
                                       "sha256": hashlib.sha256(data).hexdigest()})
        (self.root / "manifest.json").write_text(json.dumps(self.manifest), encoding="utf-8")
        self.assertNotEqual(self.run_ps("verify-release.ps1").returncode, 0)

    def test_launcher_source_has_no_binary_control_bytes(self):
        for name in ("start.ps1", "verify-release.ps1"):
            raw = (ROOT / "scripts/release" / name).read_bytes()
            self.assertFalse(any(byte < 32 and byte not in (9,10,13) for byte in raw), name)

    def test_config_is_literal_whitelisted_and_limits_checked(self):
        config = self.root / "ocr.config.psd1"
        config.write_text("@{ OCR_ADDR = '127.0.0.1:18000'; OCR_MAX_PAGES = 2 }", encoding="ascii")
        self.assertEqual(self.run_ps("start.ps1", "-CheckOnly").returncode, 0)
        config.write_text("@{ OCR_MODEL_PATH = 'C:\\untrusted' }", encoding="ascii")
        self.assertNotEqual(self.run_ps("start.ps1", "-CheckOnly").returncode, 0)
        config.write_text("@{ OCR_MAX_PAGES = 999 }", encoding="ascii")
        self.assertNotEqual(self.run_ps("start.ps1", "-CheckOnly").returncode, 0)
        for mode in ("AUTO", "Force"):
            config.write_text("@{ OCR_PDF_MODE = '" + mode + "' }", encoding="ascii")
            self.assertNotEqual(self.run_ps("start.ps1", "-CheckOnly").returncode, 0, mode)


if __name__ == "__main__":
    unittest.main()
