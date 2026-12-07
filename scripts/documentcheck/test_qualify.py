import tempfile
import unittest
from pathlib import Path

from qualify import compare_page, digest, distance, merge_line_boxes, normalize, run_case, validate_manifest


class MetricsTests(unittest.TestCase):
    def test_unicode_and_newlines_only(self):
        self.assertEqual(normalize("e\u0301\r\nHello world"), "éHello world")
        self.assertNotEqual(normalize("Hello world"), normalize("Helloworld"))
        self.assertNotEqual(normalize("你好，"), normalize("你好,"))

    def test_distance(self):
        self.assertEqual(distance("中文abc", "中文axc"), 1)
        self.assertEqual(distance("", "abc"), 3)
        self.assertEqual(distance("kitten", "sitting"), 3)

    def test_order_independent_of_document_score(self):
        expected = {"text": "first\nsecond", "lines": ["first", "second"], "method": "ocr"}
        actual = {"text": "second\nfirst", "lines": [{"text": "second"}, {"text": "first"}], "method": "ocr"}
        self.assertFalse(compare_page(expected, actual)["order_passed"])
        actual["text"] = "first\nsecond"
        actual["lines"].reverse()
        self.assertTrue(compare_page(expected, actual)["order_passed"])

    def test_blank_reference_does_not_hide_insertions(self):
        expected = {"text": "", "lines": [], "method": "text_layer"}
        actual = {"text": "noise", "lines": [{"text": "noise"}], "method": "ocr"}
        result = compare_page(expected, actual)
        self.assertEqual(result["cer"], 1)
        self.assertFalse(result["method_passed"])

    def test_manifest_checks_hash_and_path(self):
        with tempfile.TemporaryDirectory() as folder:
            base = Path(folder)
            path = base / "fixture"
            path.write_bytes(b"fixture")
            cases = [{"id": str(n), "path": "fixture", "kind": "image" if n < 10 else "pdf",
                      "sha256": digest(path), "expect_error": "", "pages": [{"text": "a", "lines": ["a"]}]}
                     for n in range(16)]
            manifest = {"schema_version": 1, "cases": cases}
            validate_manifest(manifest, base)
            cases[0]["sha256"] = "bad"
            with self.assertRaisesRegex(ValueError, "SHA-256 mismatch"):
                validate_manifest(manifest, base)
            cases[0]["path"] = "../fixture"
            with self.assertRaisesRegex(ValueError, "escapes"):
                validate_manifest(manifest, base)

    def test_merge_fragments_without_joining_other_rows(self):
        import numpy as np
        boxes = np.array([[[10,10],[40,10],[40,30],[10,30]],
                          [[55,10],[90,10],[90,30],[55,30]],
                          [[10,60],[90,60],[90,80],[10,80]]], dtype=np.float32)
        merged = merge_line_boxes(boxes)
        self.assertEqual(len(merged), 2)
        self.assertEqual(float(merged[0][:, 0].min()), 10)
        self.assertEqual(float(merged[0][:, 0].max()), 90)

    def test_execution_failure_counts_missing_reference_as_deletions(self):
        from PIL import Image
        class BrokenEngine:
            def recognize(self, image):
                raise OSError("output disk unavailable")
        with tempfile.TemporaryDirectory() as folder:
            base = Path(folder)
            Image.new("RGB", (10, 10), "white").save(base / "input.png")
            case = {"id": "broken", "path": "input.png", "kind": "image", "category": "failure",
                    "pages": [{"text": "Hello world", "lines": ["Hello world"], "method": "ocr"}]}
            result = run_case(case, base, BrokenEngine(), None, {})
            self.assertFalse(result["passed"])
            self.assertEqual(result["pages"][0]["reference_chars"], 11)
            self.assertEqual(result["pages"][0]["edits"], 11)
            self.assertEqual(result["pages"][0]["cer"], 1)


if __name__ == "__main__":
    unittest.main()
