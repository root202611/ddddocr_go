import json
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from prepare_models import sha256
from prepare_pdf import verify_distribution


class DistributionTests(unittest.TestCase):
    def setUp(self):
        self.folder = tempfile.TemporaryDirectory()
        self.addCleanup(self.folder.cleanup)
        self.root = Path(self.folder.name)
        self.bin = self.root / "Library/bin"
        self.bin.mkdir(parents=True)
        self.dll = self.bin / "poppler.dll"
        self.data = self.root / "share/poppler/cMap/test-map"
        self.data.parent.mkdir(parents=True)
        self.dll.write_bytes(b"original DLL")
        self.data.write_bytes(b"original data")
        self.inventory = self.root / "inventory.json"
        self.inventory.write_text(json.dumps([
            {"path": path.relative_to(self.root).as_posix(), "sha256": sha256(path), "bytes": path.stat().st_size}
            for path in (self.dll, self.data)
        ]), encoding="utf-8")
        self.pinned = {"inventory": str(self.inventory), "inventory_sha256": sha256(self.inventory),
                       "tools": {"pdfinfo": "expected"}, "version": "26.09.0"}

    def check(self):
        with patch("prepare_pdf.PopplerBackend") as backend:
            backend.return_value.version.return_value = {"sha256": {"pdfinfo": "expected"},
                                                        "versions": {"pdfinfo": "pdfinfo version 26.09.0"}}
            return verify_distribution(self.bin, self.pinned)

    def test_missing_dependency_is_not_verified(self):
        self.assertTrue(self.check())
        self.dll.unlink()
        self.assertFalse(self.check())

    def test_corrupt_data_is_not_verified(self):
        self.data.write_bytes(b"tampered data")
        self.assertFalse(self.check())

    def test_tampered_inventory_rejected(self):
        self.inventory.write_text("[]", encoding="utf-8")
        with self.assertRaisesRegex(ValueError, "inventory SHA-256 mismatch"):
            self.check()

    def test_loader_failure_is_not_verified(self):
        with patch("prepare_pdf.PopplerBackend") as backend:
            backend.return_value.version.side_effect = OSError("missing imported DLL")
            self.assertFalse(verify_distribution(self.bin, self.pinned))


if __name__ == "__main__":
    unittest.main()
