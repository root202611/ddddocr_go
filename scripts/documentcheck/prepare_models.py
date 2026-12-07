"""Provision hash-pinned qualification models without touching global settings."""

import argparse
import hashlib
import json
import shutil
import urllib.request
from pathlib import Path


def sha256(path):
    digest = hashlib.sha256()
    with path.open("rb") as stream:
        for block in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(block)
    return digest.hexdigest()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--config", default="scripts/documentcheck/resources.json")
    parser.add_argument("--from-dir", type=Path, help="Reuse verified files from a local directory")
    args = parser.parse_args()
    config = json.loads(Path(args.config).read_text(encoding="utf-8"))
    for key, item in config["models"].items():
        target = Path(item["path"])
        if target.is_file() and sha256(target) == item["sha256"]:
            print("verified {}: {}".format(key, target))
            continue
        target.parent.mkdir(parents=True, exist_ok=True)
        temporary = target.with_suffix(target.suffix + ".download")
        try:
            candidates = [] if args.from_dir is None else args.from_dir.glob("*")
            local = next((p for p in candidates if p.is_file() and sha256(p) == item["sha256"]), None)
            if local:
                shutil.copyfile(str(local), str(temporary))
            else:
                with urllib.request.urlopen(item["url"], timeout=60) as source, temporary.open("wb") as dest:
                    shutil.copyfileobj(source, dest)
            if sha256(temporary) != item["sha256"]:
                raise ValueError("SHA-256 mismatch for {}".format(key))
            temporary.replace(target)
            print("verified {}: {}".format(key, target))
        finally:
            if temporary.exists():
                temporary.unlink()


if __name__ == "__main__":
    main()
