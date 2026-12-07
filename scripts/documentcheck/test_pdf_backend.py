"""Contract tests; run with python -B -m unittest discover -s scripts/documentcheck."""
import importlib.util
import hashlib
import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from PIL import Image


MODULE = Path(__file__).with_name("pdf_backend.py")


class BackendTests(unittest.TestCase):
    def setUp(self):
        self.assertTrue(MODULE.is_file(), "PDF backend implementation is missing")
        spec = importlib.util.spec_from_file_location("pdf_backend", str(MODULE))
        self.mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(self.mod)
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        for name in self.mod.TOOLS:
            (self.root / (name + ".exe")).write_bytes(b"tool")
        self.pdf = self.root / "space and unicode \u4e2d\u6587.pdf"
        self.pdf.write_bytes(b"%PDF-1.7\n")
        self.backend = self.mod.PopplerBackend(self.root)

    def assert_code(self, code, operation):
        with self.assertRaises(self.mod.PDFError) as caught:
            operation()
        self.assertEqual(code, caught.exception.code)

    def outputs(self, encrypted="no", images=None):
        def run(tool, args, **kwargs):
            if tool == "pdfinfo":
                if "-box" in args:
                    return ("Pages: 2\nEncrypted: %s\n"
                            "Page    1 size: 612 x 792 pts (letter)\n"
                            "Page    2 size: 400.5 x 500.25 pts\n" % encrypted)
                return "Pages: 2\nEncrypted: %s\n" % encrypted
            if tool == "pdfimages":
                return images if images is not None else (
                    "   page   num  type   width height color comp bpc enc interp object ID x-ppi y-ppi size ratio\n"
                    "--------------------------------------------------------------------------------------------\n"
                    "     2     0 image  80 100 rgb 3 8 image no 8 0 72 72 1K 2%\n"
                    "     2     1 smask  80 100 gray 1 8 image no 8 0 72 72 1K 2%\n")
            if tool == "pdftotext":
                self.assertIn("UTF-8", args)
                self.assertIn("-raw", args)
                self.assertIn("-eol", args)
                self.assertEqual("unix", args[args.index("-eol") + 1])
                return "\u4e2d\u6587 text %s\n\f" % args[args.index("-f") + 1]
            self.fail("Unexpected tool " + tool)
        return run

    def test_inspect_all_pages_and_whitespace_image_header(self):
        with patch.object(self.backend, "_run", side_effect=self.outputs()):
            result = self.backend.inspect(self.pdf)
        self.assertEqual(2, result["page_count"])
        self.assertFalse(result["encrypted"])
        self.assertEqual([False, True], [p["has_raster"] for p in result["pages"]])
        self.assertEqual(400.5, result["pages"][1]["width_points"])
        self.assertEqual("\u4e2d\u6587 text 1\n", result["pages"][0]["text"])

    def test_empty_password_encryption_is_rejected_before_text(self):
        with patch.object(self.backend, "_run", side_effect=self.outputs("yes (print:yes)")) as run:
            self.assert_code("encrypted", lambda: self.backend.inspect(self.pdf))
        self.assertEqual(1, run.call_count)

    def test_invalid_info_and_image_rows_are_not_silently_accepted(self):
        for output in ("Pages: 0\nEncrypted: no\n", "Pages: 1\n", "Pages: 2\nEncrypted: no\nPage 1 size: nan x 5 pts\n"):
            with self.subTest(output=output), patch.object(self.backend, "_run", return_value=output):
                self.assert_code("corrupt", lambda: self.backend.inspect(self.pdf))
        for rows in ("garbage\n", "page num type\n----\n3 0 image 3 3\n"):
            with self.subTest(rows=rows), patch.object(self.backend, "_run", side_effect=self.outputs(images=rows)):
                self.assert_code("corrupt", lambda: self.backend.inspect(self.pdf))

    def test_missing_input_and_tool(self):
        self.assert_code("corrupt", lambda: self.backend.inspect(self.root / "absent.pdf"))
        (self.root / "pdfinfo.exe").unlink()
        self.assert_code("unavailable", lambda: self.backend.version())

    def test_single_page_info_size_format(self):
        def run(tool, args, **kwargs):
            if tool == "pdfinfo":
                return "Pages: 1\nEncrypted: no\nPage size: 10 x 20 pts\n"
            if tool == "pdfimages":
                return "page num type width height\n--------------------------\n"
            return "\f"
        with patch.object(self.backend, "_run", side_effect=run):
            result = self.backend.inspect(self.pdf)
        self.assertEqual(20.0, result["pages"][0]["height_points"])
        self.assertEqual("", result["pages"][0]["text"])

    def test_version_has_hashes_and_absolute_paths(self):
        with patch.object(self.backend, "_run", return_value="pdfinfo version 26.09.0\n"):
            result = self.backend.version()
        for name in self.mod.TOOLS:
            self.assertTrue(Path(result["paths"][name]).is_absolute())
            self.assertEqual(64, len(result["sha256"][name]))
            self.assertIn("26.09.0", result["versions"][name])

    def render_run(self, tool, args, **kwargs):
        if tool == "pdftoppm":
            self.assertIn("-singlefile", args)
            self.assertEqual(["2", "-l", "2"], args[args.index("-f") + 1:args.index("-f") + 4])
            filename = Path(str(args[-1]) + ".png")
            self.rendered_path = filename
            Image.new("RGB", (20, 30), "white").save(str(filename))
            return ""
        return self.outputs()(tool, args, **kwargs)

    def test_render_returns_detached_image_and_cleans_temporary_files(self):
        with patch.object(self.backend, "_run", side_effect=self.render_run):
            image = self.backend.render(self.pdf, 2, 72)
        self.assertEqual((20, 30), image.size)
        self.assertEqual((255, 255, 255), image.getpixel((0, 0)))
        self.assertFalse(self.rendered_path.parent.exists())
        image.close()

    def test_render_limits_and_invalid_arguments_precede_renderer(self):
        for page, dpi in ((0, 72), (3, 72), (1, 0), (1, True), (1, 100000), (1, 10 ** 1000)):
            with self.subTest(page=page, dpi=dpi), patch.object(self.backend, "_run", side_effect=self.outputs()) as run:
                self.assert_code("corrupt", lambda: self.backend.render(self.pdf, page, dpi))
                self.assertNotIn("pdftoppm", [c.args[0] for c in run.call_args_list])

    def test_render_failed_output_cleanup_and_postflight_bounds(self):
        for invalid in (True, False):
            def run(tool, args, **kwargs):
                if tool != "pdftoppm":
                    return self.outputs()(tool, args, **kwargs)
                filename = Path(str(args[-1]) + ".png")
                self.rendered_path = filename
                if invalid:
                    filename.write_bytes(b"not PNG")
                else:
                    Image.new("RGB", (20, 30)).save(str(filename))
                return ""
            with self.subTest(invalid=invalid), patch.object(self.backend, "_run", side_effect=run), patch.object(self.mod, "MAX_RENDER_PIXELS", 500):
                # Small info dimensions pass preflight; oversized PNG fails postflight.
                with patch.object(self.backend, "_metadata", return_value=(1, {1: (1.0, 1.0)})):
                    self.assert_code("corrupt", lambda: self.backend.render(self.pdf, 1, 72))
                self.assertFalse(self.rendered_path.parent.exists())

    def real_python(self):
        self.backend._paths["pdfinfo"] = Path(sys.executable).resolve()

    def test_subprocess_uses_native_arrays_and_utf8(self):
        self.real_python()
        text = self.backend._run("pdfinfo", ["-c", "import sys; sys.stdout.buffer.write(b'\\xe4\\xb8\\xad')"])
        self.assertEqual("\u4e2d", text)
        with patch.object(self.mod.subprocess, "Popen", wraps=subprocess.Popen) as popen:
            self.backend._run("pdfinfo", ["-c", "pass"])
        self.assertIsInstance(popen.call_args.args[0], list)
        self.assertFalse(popen.call_args.kwargs.get("shell", False))

    def test_subprocess_exit_and_password_error_classification(self):
        self.real_python()
        for message, exit_code, code in (("Incorrect password", 1, "encrypted"), ("broken xref", 1, "corrupt"), ("denied", 3, "encrypted")):
            with self.subTest(code=code):
                self.assert_code(code, lambda: self.backend._run("pdfinfo", ["-c", "import sys; sys.stderr.write(%r); sys.exit(%d)" % (message, exit_code)]))

    def test_launch_failure_is_unavailable(self):
        with patch.object(self.mod.subprocess, "Popen", side_effect=OSError("DLL missing")):
            self.assert_code("unavailable", lambda: self.backend._run("pdfinfo", ["-v"]))

    def test_timeout_is_bounded_and_child_is_reaped(self):
        self.real_python()
        children = []
        original_popen = subprocess.Popen
        def launch(*args, **kwargs):
            child = original_popen(*args, **kwargs)
            children.append(child)
            return child
        with patch.object(self.mod, "CALL_TIMEOUT_SECONDS", 0.15), patch.object(self.mod.subprocess, "Popen", side_effect=launch):
            self.assert_code("unavailable", lambda: self.backend._run("pdfinfo", ["-c", "import time; time.sleep(5)"]))
        self.assertEqual(1, len(children))
        self.assertIsNotNone(children[0].poll())

    def test_successful_empty_stdout_does_not_become_warning_text(self):
        self.real_python()
        self.assertEqual("", self.backend._run("pdfinfo", ["-c", "import sys; sys.stderr.write('warning')"]))

    def test_subprocess_output_file_bound(self):
        self.real_python()
        target = self.root / "render.png"
        with patch.object(self.mod, "MAX_RENDER_BYTES", 64):
            self.assert_code("corrupt", lambda: self.backend._run("pdfinfo", ["-c", "from pathlib import Path; Path(%r).write_bytes(b'x'*65)" % str(target)], output_file=target))

    @unittest.skipUnless((MODULE.parents[2] / "tools/poppler/Library/bin/pdfinfo.exe").is_file()
                         and (MODULE.parents[2] / "testdata/document/manifest.json").is_file(),
                         "Pinned Poppler and parent PDF manifest are required")
    def test_real_parent_pdf_manifest_inspect_and_render(self):
        root = MODULE.parents[2]
        fixture_dir = root / "testdata/document"
        backend = self.mod.PopplerBackend(root / "tools/poppler/Library/bin")
        manifest = json.loads((fixture_dir / "manifest.json").read_text(encoding="utf-8"))
        for case in manifest["cases"]:
            if case["kind"] != "pdf":
                continue
            with self.subTest(case=case["id"]):
                source = fixture_dir / case["path"]
                self.assertEqual(case["sha256"], hashlib.sha256(source.read_bytes()).hexdigest())
                if case["expect_error"]:
                    self.assert_code(case["expect_error"], lambda: backend.inspect(source))
                    self.assert_code(case["expect_error"], lambda: backend.render(source, 1, 120))
                    continue
                result = backend.inspect(source)
                self.assertEqual(len(case["pages"]), result["page_count"])
                for page, expected in zip(result["pages"], case["pages"]):
                    self.assertGreater(page["width_points"], 0)
                    self.assertGreater(page["height_points"], 0)
                    self.assertEqual(expected["method"] == "ocr", page["has_raster"])
                    if expected["method"] == "text_layer":
                        self.assertEqual(expected["text"], page["text"].strip("\n"))
                    with backend.render(source, page["page"], 120) as image:
                        self.assertLessEqual(image.width * image.height, self.mod.MAX_RENDER_PIXELS)
                        with image.convert("L") as gray:
                            self.assertEqual(expected["blank"], gray.getextrema()[0] == 255)

    @unittest.skipUnless((MODULE.parents[2] / "tools/poppler/Library/bin/pdfinfo.exe").is_file()
                         and importlib.util.find_spec("pypdf"), "Pinned Poppler and pypdf required")
    def test_real_empty_password_encryption_is_rejected(self):
        from pypdf import PdfWriter
        writer = PdfWriter()
        writer.add_blank_page(width=100, height=200)
        writer.encrypt(user_password="", owner_password="owner-only")
        source = self.root / "empty-password.pdf"
        with source.open("wb") as stream:
            writer.write(stream)
        backend = self.mod.PopplerBackend(MODULE.parents[2] / "tools/poppler/Library/bin")
        self.assert_code("encrypted", lambda: backend.inspect(source))
        self.assert_code("encrypted", lambda: backend.render(source, 1, 72))

    @unittest.skipUnless((MODULE.parents[2] / "tools/poppler/Library/bin/pdfinfo.exe").is_file()
                         and importlib.util.find_spec("pypdf"), "Pinned Poppler and pypdf required")
    def test_real_variable_sizes_crop_and_rotation(self):
        from pypdf import PdfWriter
        writer = PdfWriter()
        writer.add_blank_page(width=200, height=300)
        page = writer.add_blank_page(width=400, height=500)
        page.cropbox.lower_left = (0, 0)
        page.cropbox.upper_right = (100.5, 200.25)
        page.rotate(90)
        source = self.root / "crop rotated \u4e2d\u6587.pdf"
        with source.open("wb") as stream:
            writer.write(stream)
        backend = self.mod.PopplerBackend(MODULE.parents[2] / "tools/poppler/Library/bin")
        result = backend.inspect(source)
        self.assertEqual([(200.0, 300.0), (100.5, 200.25)],
                         [(p["width_points"], p["height_points"]) for p in result["pages"]])
        with backend.render(source, 2, 72) as image:
            self.assertEqual((201, 101), image.size)


if __name__ == "__main__":
    unittest.main()
