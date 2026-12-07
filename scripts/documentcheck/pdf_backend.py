"""Pinned Windows Poppler CLI adapter for OCR-001 qualification (Python 3.8+).

tool_dir may be the extracted distribution root, its Library directory, or bin.
No PATH discovery or alternate PDF engine is used.
"""
import hashlib
import math
import os
import re
import subprocess
import tempfile
import time
from pathlib import Path
from typing import Dict, Tuple

from PIL import Image


TOOLS = ("pdfinfo", "pdftotext", "pdftoppm", "pdfimages")
CALL_TIMEOUT_SECONDS = 30.0
MAX_RENDER_PIXELS = 25_000_000
MAX_RENDER_BYTES = 128 * 1024 * 1024
MAX_OUTPUT_BYTES = 32 * 1024 * 1024
_NUMBER = r"(?:\d+(?:\.\d*)?|\.\d+)"
_SIZE = re.compile(r"^Page\s*(?:(\d+)\s+)?size:\s*(%s)\s+x\s+(%s)\s+pts\b" % (_NUMBER, _NUMBER), re.M)


class PDFError(Exception):
    """Stable error category for the parent runner; message is diagnostic only."""

    def __init__(self, code: str, message: str):
        if code not in ("encrypted", "corrupt", "unavailable"):
            raise ValueError("Invalid PDF error code")
        self.code = code
        super().__init__(message)


class PopplerBackend:
    def __init__(self, tool_dir: Path):
        root = Path(tool_dir).resolve()
        candidates = (root, root / "bin", root / "Library" / "bin")
        self.tool_dir = next((p for p in candidates if (p / "pdfinfo.exe").is_file()), candidates[-1])
        self._paths = {name: self.tool_dir / (name + ".exe") for name in TOOLS}

    def _run(self, tool: str, args, output_file: Path = None) -> str:
        executable = self._paths[tool]
        if not executable.is_file():
            raise PDFError("unavailable", "Missing Poppler tool: %s" % executable)
        command = [str(executable)] + [str(arg) for arg in args]
        env = os.environ.copy()
        env.update({"LC_ALL": "C", "LANG": "C"})
        # Spool diagnostics instead of allowing untrusted PDF output to fill RAM.
        with tempfile.TemporaryFile() as stdout, tempfile.TemporaryFile() as stderr:
            try:
                started = time.monotonic()
                process = subprocess.Popen(
                    command, stdin=subprocess.DEVNULL, stdout=stdout, stderr=stderr,
                    shell=False, cwd=str(self.tool_dir), env=env,
                    creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0),
                )
            except OSError as exc:
                raise PDFError("unavailable", "Cannot launch %s: %s" % (tool, exc)) from exc
            try:
                while True:
                    if output_file is not None and output_file.exists() and output_file.stat().st_size > MAX_RENDER_BYTES:
                        raise PDFError("corrupt", "Rendered PNG exceeds byte limit")
                    if os.fstat(stdout.fileno()).st_size > MAX_OUTPUT_BYTES or os.fstat(stderr.fileno()).st_size > MAX_OUTPUT_BYTES:
                        raise PDFError("corrupt", "Poppler output exceeds byte limit")
                    if process.poll() is not None:
                        break
                    remaining = min(CALL_TIMEOUT_SECONDS, 30.0) - (time.monotonic() - started)
                    if remaining <= 0:
                        raise PDFError("unavailable", "%s exceeded call deadline" % tool)
                    try:
                        process.wait(timeout=min(0.05, remaining))
                    except subprocess.TimeoutExpired:
                        pass
            finally:
                if process.poll() is None:
                    process.kill()
                process.wait()
            stdout.seek(0)
            stderr.seek(0)
            out = stdout.read().decode("utf-8", errors="replace")
            err = stderr.read().decode("utf-8", errors="replace")
        if process.returncode:
            diagnostic = out + "\n" + err
            if process.returncode == 3 or re.search(r"password|encrypted|encryption", diagnostic, re.I):
                code = "encrypted"
            elif process.returncode in (1, 2, 99):
                code = "corrupt"
            else:
                code = "unavailable"
            # Do not echo arbitrary extracted text or full PDF paths in errors.
            raise PDFError(code, "%s failed with exit code %s" % (tool, process.returncode))
        return (out + err) if args == ["-v"] else out

    def version(self) -> dict:
        versions, hashes, paths = {}, {}, {}
        for name, path in self._paths.items():
            versions[name] = self._run(name, ["-v"]).strip()
            paths[name] = str(path)
            digest = hashlib.sha256()
            try:
                with path.open("rb") as stream:
                    for chunk in iter(lambda: stream.read(1024 * 1024), b""):
                        digest.update(chunk)
            except OSError as exc:
                raise PDFError("unavailable", "Cannot hash Poppler tool") from exc
            hashes[name] = digest.hexdigest()
        return {"versions": versions, "paths": paths, "sha256": hashes}

    @staticmethod
    def _input(path: Path) -> Path:
        path = Path(path).resolve()
        if not path.is_file():
            raise PDFError("corrupt", "PDF input is not a readable file")
        return path

    def _metadata(self, path: Path) -> Tuple[int, Dict[int, Tuple[float, float]]]:
        summary = self._run("pdfinfo", [path])
        encryption = re.search(r"^Encrypted:\s*(yes|no)\b", summary, re.M | re.I)
        # Empty-password PDFs can open successfully; policy still rejects them.
        if encryption and encryption.group(1).lower() == "yes":
            raise PDFError("encrypted", "Encrypted PDFs are not supported")
        count = re.search(r"^Pages:\s*(\d+)\s*$", summary, re.M)
        if not encryption or not count or int(count.group(1)) < 1:
            raise PDFError("corrupt", "Invalid pdfinfo metadata")
        page_count = int(count.group(1))
        details = self._run("pdfinfo", ["-f", "1", "-l", str(page_count), "-box", path])
        sizes = {}
        for match in _SIZE.finditer(details):
            page = int(match.group(1)) if match.group(1) else 1
            width, height = float(match.group(2)), float(match.group(3))
            if page in sizes or not 1 <= page <= page_count or not all(math.isfinite(x) and x > 0 for x in (width, height)):
                raise PDFError("corrupt", "Invalid PDF page dimensions")
            sizes[page] = (width, height)
        if len(sizes) != page_count:
            raise PDFError("corrupt", "Missing per-page PDF dimensions")
        return page_count, sizes

    @staticmethod
    def _raster_pages(output: str, page_count: int):
        pages = set()
        header = False
        for line in output.splitlines():
            fields = line.split()
            if not fields:
                continue
            if fields[:3] == ["page", "num", "type"]:
                header = True
                continue
            if set(line.strip()) == {"-"}:
                continue
            if not header or len(fields) < 5 or not fields[0].isdigit() or not fields[1].isdigit() or fields[2] not in ("image", "mask", "smask", "stencil"):
                raise PDFError("corrupt", "Invalid pdfimages listing")
            page = int(fields[0])
            if not 1 <= page <= page_count or not fields[3].isdigit() or not fields[4].isdigit():
                raise PDFError("corrupt", "Invalid pdfimages page or dimensions")
            pages.add(page)
        if not header:
            raise PDFError("corrupt", "Missing pdfimages listing header")
        return pages

    def inspect(self, path: Path) -> dict:
        path = self._input(path)
        page_count, sizes = self._metadata(path)
        raster = self._raster_pages(self._run("pdfimages", ["-list", path]), page_count)
        pages = []
        for page in range(1, page_count + 1):
            text = self._run("pdftotext", ["-f", str(page), "-l", str(page), "-raw", "-enc", "UTF-8", "-eol", "unix", path, "-"])
            # Remove only Poppler's page delimiter, preserving native whitespace.
            if text.endswith("\f"):
                text = text[:-1]
            width, height = sizes[page]
            pages.append({"page": page, "width_points": width, "height_points": height,
                          "has_raster": page in raster, "text": text})
        return {"page_count": page_count, "encrypted": False, "pages": pages}

    def render(self, path: Path, page: int, dpi: int) -> Image.Image:
        if type(page) is not int or type(dpi) is not int or page < 1 or dpi < 1:
            raise PDFError("corrupt", "Page and DPI must be positive integers")
        path = self._input(path)
        page_count, sizes = self._metadata(path)
        if page > page_count:
            raise PDFError("corrupt", "Requested page does not exist")
        width, height = sizes[page]
        try:
            scale = dpi / 72.0
        except OverflowError as exc:
            raise PDFError("corrupt", "Rendered page exceeds pixel limit") from exc
        if not math.isfinite(scale) or scale > MAX_RENDER_PIXELS / max(width, height):
            raise PDFError("corrupt", "Rendered page exceeds pixel limit")
        if math.ceil(width * scale) * math.ceil(height * scale) > MAX_RENDER_PIXELS:
            raise PDFError("corrupt", "Rendered page exceeds pixel limit")
        with tempfile.TemporaryDirectory(prefix="ocr-poppler-") as temporary:
            prefix = Path(temporary) / "page"
            output = prefix.with_suffix(".png")
            self._run("pdftoppm", ["-singlefile", "-f", str(page), "-l", str(page),
                                  "-r", str(dpi), "-cropbox", "-png", path, prefix], output_file=output)
            try:
                if output.stat().st_size > MAX_RENDER_BYTES:
                    raise PDFError("corrupt", "Rendered PNG exceeds byte limit")
                with Image.open(str(output)) as image:
                    if image.format != "PNG" or image.width * image.height > MAX_RENDER_PIXELS:
                        raise PDFError("corrupt", "Invalid or oversized rendered image")
                    image.load()
                    return image.copy()
            except (OSError, ValueError, Image.DecompressionBombError) as exc:
                raise PDFError("corrupt", "Cannot decode rendered PNG") from exc
