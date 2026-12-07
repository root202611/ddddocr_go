"""Download the pinned qualification Poppler distribution, preserving DLL/data layout."""

import argparse
import json
import shutil
import tempfile
import urllib.request
import zipfile
from pathlib import Path

from prepare_models import sha256
from pdf_backend import PopplerBackend


def verify_tools(directory, pinned):
    for name, expected in pinned["tools"].items():
        path = directory / (name + ".exe")
        if not path.is_file() or sha256(path) != expected:
            return False
    return (directory.parent.parent / "share/poppler/cMap").is_dir()


def verify_distribution(directory, pinned):
    inventory_path = Path(pinned["inventory"])
    if sha256(inventory_path) != pinned["inventory_sha256"]:
        raise ValueError("Poppler inventory SHA-256 mismatch")
    entries = json.loads(inventory_path.read_text(encoding="utf-8"))
    root = directory.parent.parent.resolve()
    for item in entries:
        path = (root / item["path"]).resolve()
        if root not in path.parents:
            raise ValueError("unsafe Poppler inventory path")
        if not path.is_file() or path.stat().st_size != item["bytes"] or sha256(path) != item["sha256"]:
            return False
    try:
        observed = PopplerBackend(directory).version()
    except Exception:
        return False
    return observed["sha256"] == pinned["tools"] and all(pinned["version"] in value for value in observed["versions"].values())


def provision(config):
    pinned = config["pdf_distribution"]
    destination = Path(config["pdf_tool_dir"]).resolve()
    if verify_tools(destination, pinned) and verify_distribution(destination, pinned):
        print("Verified pinned Poppler tools and data: " + str(destination))
        return
    root = destination.parent.parent
    # Download/extract on the system temp volume instead of consuming project-disk space twice.
    with tempfile.TemporaryDirectory(prefix="ocr-poppler-") as folder:
        staging = Path(folder)
        archive = staging / "poppler.zip"
        with urllib.request.urlopen(pinned["url"], timeout=60) as source, archive.open("wb") as output:
            shutil.copyfileobj(source, output)
        if sha256(archive) != pinned["sha256"]:
            raise ValueError("Poppler ZIP SHA-256 mismatch")
        extracted = staging / "distribution"
        extracted.mkdir()
        with zipfile.ZipFile(archive) as package:
            for member in package.infolist():
                target = (extracted / member.filename).resolve()
                if extracted.resolve() not in target.parents and target != extracted.resolve():
                    raise ValueError("unsafe ZIP path")
            package.extractall(extracted)
        candidates = list(extracted.glob("*/Library/bin/pdfinfo.exe"))
        if len(candidates) != 1:
            raise ValueError("unexpected Poppler ZIP layout")
        distribution = candidates[0].parents[2]
        if not verify_tools(distribution / "Library/bin", pinned) or not verify_distribution(distribution / "Library/bin", pinned):
            raise ValueError("extracted Poppler distribution is incomplete")
        root.mkdir(parents=True, exist_ok=True)
        for item in distribution.iterdir():
            target = root / item.name
            if item.is_dir():
                shutil.copytree(str(item), str(target), dirs_exist_ok=True)
            else:
                shutil.copy2(str(item), str(target))
    if not verify_tools(destination, pinned) or not verify_distribution(destination, pinned):
        raise ValueError("Poppler provision verification failed")
    print("Verified pinned Poppler tools and data: " + str(destination))
    print("This is a qualification download. Release packaging must also preserve/recover dependency notices; see docs/deeptutor-ocr-pdf-backend.md.")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--config", default="scripts/documentcheck/resources.json")
    args = parser.parse_args()
    provision(json.loads(Path(args.config).read_text(encoding="utf-8")))


if __name__ == "__main__":
    main()
