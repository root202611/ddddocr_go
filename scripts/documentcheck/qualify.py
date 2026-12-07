"""Reference qualification only: no production server endpoints are changed."""

import argparse
import hashlib
import importlib.metadata
import json
import math
import os
import platform
import statistics
import sys
import time
import unicodedata
from datetime import datetime, timezone
from pathlib import Path


def digest(path):
    h = hashlib.sha256()
    with Path(path).open("rb") as stream:
        for block in iter(lambda: stream.read(1024 * 1024), b""):
            h.update(block)
    return h.hexdigest()


def normalize(text):
    return unicodedata.normalize("NFC", text.replace("\r\n", "\n").replace("\r", "\n")).replace("\n", "")


def distance(left, right):
    if len(left) < len(right):
        left, right = right, left
    previous = list(range(len(right) + 1))
    for i, char in enumerate(left, 1):
        current = [i]
        for j, other in enumerate(right, 1):
            current.append(min(current[-1] + 1, previous[j] + 1, previous[j - 1] + (char != other)))
        previous = current
    return previous[-1]


def compare_page(expected, actual):
    reference, observed = normalize(expected["text"]), normalize(actual["text"])
    edits = distance(reference, observed)
    cer = edits / len(reference) if reference else float(bool(observed))
    wanted = expected["lines"]
    found = [line["text"] for line in actual["lines"]]
    # Check each line's nearest match independently of document-level CER.
    positions = []
    for line in wanted:
        if not found:
            break
        positions.append(min(range(len(found)), key=lambda j: distance(normalize(line), normalize(found[j]))))
    order_ok = len(wanted) == len(found) and positions == list(range(len(wanted)))
    return {
        "expected": expected["text"], "text": actual["text"], "edits": edits,
        "reference_chars": len(reference), "cer": cer, "order_passed": order_ok,
        "method_passed": actual["method"] == expected["method"],
    }


def validate_manifest(manifest, base):
    if manifest.get("schema_version") != 1:
        raise ValueError("unsupported manifest schema_version")
    cases = manifest["cases"]
    if sum(c["kind"] == "image" for c in cases) < 10 or sum(c["kind"] == "pdf" for c in cases) < 6:
        raise ValueError("need at least 10 image cases and 6 PDF cases")
    ids = set()
    for case in cases:
        if case["id"] in ids:
            raise ValueError("duplicate case id: " + case["id"])
        ids.add(case["id"])
        path = (base / case["path"]).resolve()
        if base.resolve() not in path.parents:
            raise ValueError("fixture path escapes manifest directory")
        if digest(path) != case["sha256"]:
            raise ValueError("fixture SHA-256 mismatch: " + case["id"])
        if case.get("expect_error", "") not in ("", "encrypted", "corrupt"):
            raise ValueError("unknown expected fault")
        if not case.get("expect_error") and not case["pages"]:
            raise ValueError("valid fixture has no expected pages")
        for page in case["pages"]:
            if page["text"] != "\n".join(page["lines"]):
                raise ValueError("reference text/lines disagree: " + case["id"])


class CaptureSession:
    """Save the first actual inference tensors for independent Go/ORT replay."""

    def __init__(self, wrapped, key, model, directory, probes):
        self.wrapped, self.key, self.model = wrapped, key, model
        self.directory, self.probes, self.captured = directory, probes, False

    def __getattr__(self, name):
        return getattr(self.wrapped, name)

    def __call__(self, values):
        import numpy as np
        result = self.wrapped(values)
        if not self.captured:
            self.directory.mkdir(parents=True, exist_ok=True)
            source, target = self.directory / (self.key + "-input.f32"), self.directory / (self.key + "-output.f32")
            np.asarray(values, dtype="<f4").tofile(str(source))
            np.asarray(result, dtype="<f4").tofile(str(target))
            self.probes.append({
                "id": self.key, "model_path": str(self.model.resolve()),
                "input_path": str(source.resolve()), "expected_path": str(target.resolve()),
                "input_name": self.wrapped.get_input_names()[0], "output_name": self.wrapped.get_output_names()[0],
                "input_shape": list(values.shape), "output_shape": list(result.shape),
                "atol": 0.001, "rtol": 0.001,
            })
            self.captured = True
        return result


class ReferenceOCR:
    def __init__(self, config, resources, probe_dir, probes):
        import rapidocr
        from rapidocr.ch_ppocr_det import TextDetector
        from rapidocr.ch_ppocr_rec import TextRecognizer
        from rapidocr.utils.parse_parameters import ParseParams
        cfg = ParseParams.load(Path(rapidocr.__file__).parent / "config.yaml")
        options = config["ocr"]
        runtime_cfg = cfg.EngineConfig.onnxruntime
        runtime_cfg.intra_op_num_threads = options["threads"]
        runtime_cfg.inter_op_num_threads = 1
        for component, name in ((cfg.Det, "det"), (cfg.Rec, "rec")):
            component.model_path = resources[name]["path"]
            component.engine_cfg = runtime_cfg
            if resources[name].get("ocr_version"):
                component.ocr_version = type(component.ocr_version)(resources[name]["ocr_version"])
        cfg.Det.limit_side_len, cfg.Det.limit_type = options["det_limit_side_len"], options["det_limit_type"]
        cfg.Det.thresh, cfg.Det.box_thresh = options["det_threshold"], options["box_threshold"]
        cfg.Det.unclip_ratio, cfg.Det.use_dilation = options["unclip_ratio"], options["dilation"]
        cfg.Rec.rec_keys_path = resources["keys"]["path"]
        cfg.Rec.rec_img_shape = [3, options["recognition_height"], options["recognition_min_width"]]
        cfg.Rec.rec_batch_num = options["recognition_batch_size"]
        reference_font = Path(os.environ.get("WINDIR", "C:/Windows")) / "Fonts/msyh.ttc"
        if not reference_font.is_file():
            raise ValueError("reference component requires the local fixture font: " + str(reference_font))
        # The reference result constructs a visualizer even though no drawing is requested.
        # A real local font prevents its unrelated, implicit network download.
        cfg.Rec.font_path = str(reference_font)
        self.det, self.rec = TextDetector(cfg.Det), TextRecognizer(cfg.Rec)
        self.det.session = CaptureSession(self.det.session, "det", Path(resources["det"]["path"]), probe_dir, probes)
        self.rec.session = CaptureSession(self.rec.session, "rec", Path(resources["rec"]["path"]), probe_dir, probes)
        embedded = self.rec.session.get_character_list()
        external = Path(resources["keys"]["path"]).read_text(encoding="utf-8").splitlines()
        output_classes = self.rec.session.session.get_outputs()[0].shape[-1]
        if embedded != external or len(self.rec.postprocess_op.character) != output_classes:
            raise ValueError("recognition dictionary does not exactly match embedded model metadata")
        self.options = options

    def recognize(self, image):
        import numpy as np
        from PIL import Image, ImageOps
        from rapidocr.ch_ppocr_rec import TextRecInput
        from rapidocr.utils.process_img import get_rotate_crop_image
        if image.width * image.height > 25000000:
            raise ValueError("image exceeds qualification pixel limit")
        image = ImageOps.exif_transpose(image).convert("RGBA")
        background = Image.new("RGBA", image.size, "white")
        image = Image.alpha_composite(background, image).convert("RGB")
        rgb = np.asarray(image)
        dark_fraction = float((rgb.min(axis=2) < 245).mean())
        if dark_fraction <= self.options["blank_dark_fraction"]:
            return {"text": "", "lines": [], "width": image.width, "height": image.height}
        bgr = rgb[:, :, ::-1].copy()
        detected = self.det(bgr)
        if len(detected) == 0:
            raise ValueError("nonblank image produced no text boxes")
        boxes = merge_line_boxes(detected.boxes)
        crops = [get_rotate_crop_image(bgr, box.copy()) for box in boxes]
        recognized = self.rec(TextRecInput(img=crops))
        lines = []
        for text, score, box in zip(recognized.txts, recognized.scores, boxes):
            if not text or not math.isfinite(float(score)):
                raise ValueError("empty or invalid recognition output")
            lines.append({"text": text, "score": float(score), "box": box.tolist()})
        return {"text": "\n".join(line["text"] for line in lines), "lines": lines,
                "width": image.width, "height": image.height, "dark_fraction": dark_fraction}


def merge_line_boxes(boxes):
    """Join nearby fragments on one baseline before recognition (single column)."""
    import cv2
    import numpy as np
    groups = []
    for box in boxes:
        left, top = box.min(axis=0)
        right, bottom = box.max(axis=0)
        match = None
        for group in reversed(groups):
            gx1, gy1 = group[0].min(axis=0)
            gx2, gy2 = group[0].max(axis=0)
            height = min(bottom - top, gy2 - gy1)
            overlap = min(bottom, gy2) - max(top, gy1)
            gap = max(left - gx2, gx1 - right, 0)
            if height > 0 and overlap / height >= 0.7 and gap <= height * 3:
                match = group
                break
        if match is None:
            groups.append([box.copy()])
        else:
            # Keep all original vertices; never widen crops using reference text.
            match[0] = np.concatenate([match[0], box])
    result = []
    for group in groups:
        if len(group[0]) == 4:
            result.append(group[0])
            continue
        points = cv2.boxPoints(cv2.minAreaRect(group[0].astype(np.float32)))
        # Crop helper requires TL, TR, BR, BL order.
        points = points[np.argsort(points[:, 0])]
        left = points[:2][np.argsort(points[:2, 1])]
        right = points[2:][np.argsort(points[2:, 1])]
        result.append(np.array([left[0], right[0], right[1], left[1]], dtype=np.float32))
    return result


def verified_resources(config):
    import onnx
    resources = {}
    for key, resource in config["models"].items():
        path = Path(resource["path"]).resolve()
        if not path.is_file() or digest(path) != resource["sha256"]:
            raise ValueError("missing or hash-mismatched resource: " + key)
        item = dict(resource, path=str(path), bytes=path.stat().st_size, license="Apache-2.0")
        if key != "keys":
            model = onnx.load(str(path))
            item["opsets"] = [{"domain": entry.domain, "version": entry.version} for entry in model.opset_import]
            def io_info(value):
                tensor = value.type.tensor_type
                return {"name": value.name, "element_type": tensor.elem_type,
                        "shape": [dim.dim_value if dim.HasField("dim_value") else dim.dim_param for dim in tensor.shape.dim]}
            item["inputs"] = [io_info(v) for v in model.graph.input]
            item["outputs"] = [io_info(v) for v in model.graph.output]
        else:
            item["characters"] = len(path.read_text(encoding="utf-8").splitlines())
        resources[key] = item
    return resources


def run_case(case, base, engine, pdf, options):
    from PIL import Image
    started = time.perf_counter()
    result = {key: case[key] for key in ("id", "path", "kind", "category")}
    result.update(pages=[], passed=False, expected_error=case.get("expect_error", ""))
    try:
        path = base / case["path"]
        if case["kind"] == "image":
            with Image.open(path) as image:
                output = engine.recognize(image)
            outputs = [dict(output, page=1, method="ocr")]
        elif case["kind"] == "pdf":
            inspection = pdf.inspect(path)
            if inspection["page_count"] > 20:
                raise ValueError("PDF exceeds qualification page limit")
            outputs = []
            for page in inspection["pages"]:
                text = page["text"]
                text_valid = bool(text.strip()) and "\ufffd" not in text and not any(0xD800 <= ord(c) <= 0xDFFF for c in text)
                if text_valid and not page["has_raster"]:
                    # Poppler -raw text is the chosen source, not OCR plus extracted text.
                    lines = [line for line in text.splitlines() if line.strip()]
                    output = {"text": "\n".join(lines), "lines": [{"text": line, "score": None, "box": None} for line in lines]}
                    method = "text_layer"
                else:
                    with pdf.render(path, page["page"], options["pdf_dpi"]) as image:
                        output = engine.recognize(image)
                    method = "ocr" if output["text"] else "text_layer"
                outputs.append(dict(output, page=page["page"], method=method,
                                    has_raster=page["has_raster"], extracted_text=text))
        else:
            raise ValueError("unsupported manifest input kind")
        if result["expected_error"]:
            raise ValueError("expected error did not occur: " + result["expected_error"])
        if len(outputs) != len(case["pages"]):
            raise ValueError("page count mismatch")
        for index, (expected, actual) in enumerate(zip(case["pages"], outputs), 1):
            metrics = compare_page(expected, actual)
            passed = metrics["cer"] <= 0.10 and metrics["order_passed"] and metrics["method_passed"] and actual["page"] == index
            result["pages"].append(dict(actual, **metrics, passed=passed))
        result["passed"] = all(p["passed"] for p in result["pages"])
    except Exception as error:
        result["error"] = {"code": getattr(error, "code", "unexpected"), "detail": str(error)}
        result["passed"] = bool(result["expected_error"]) and result["error"]["code"] == result["expected_error"]
        if not result["expected_error"]:
            # Failed execution must not disappear from the CER denominator.
            for index, expected in enumerate(case["pages"][len(result["pages"]):], len(result["pages"]) + 1):
                actual = {"page": index, "method": "error", "text": "", "lines": []}
                result["pages"].append(dict(actual, **compare_page(expected, actual), passed=False))
    result["elapsed_ms"] = round((time.perf_counter() - started) * 1000, 3)
    return result


def memory_snapshot():
    import psutil
    info = psutil.Process().memory_info()
    return {name: getattr(info, name) for name in ("rss", "vms", "private", "peak_wset") if hasattr(info, name)}


def qualify(args):
    import psutil
    from pdf_backend import PopplerBackend
    started = time.perf_counter()
    config = json.loads(Path(args.config).read_text(encoding="utf-8"))
    if config["thresholds"] != {"overall_cer": 0.05, "page_cer": 0.10}:
        raise ValueError("qualification thresholds cannot silently differ from approved specification")
    manifest_path = Path(args.manifest).resolve()
    manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
    validate_manifest(manifest, manifest_path.parent)
    resources = verified_resources(config)
    report = {
        "schema_version": 1, "passed": False, "created_utc": datetime.now(timezone.utc).isoformat(),
        "environment": {"platform": platform.platform(), "processor": platform.processor(),
                        "cpu_physical_cores": psutil.cpu_count(logical=False), "cpu_logical_cores": psutil.cpu_count(),
                        "memory_bytes": psutil.virtual_memory().total, "python": sys.version,
                        "packages": {name: importlib.metadata.version(name) for name in
                                     ("rapidocr", "onnxruntime", "onnx", "numpy", "Pillow", "psutil", "omegaconf", "pyclipper", "Shapely")}},
        "resources": resources, "ocr_config": config["ocr"], "thresholds": config["thresholds"],
        "manifest_sha256": digest(manifest_path), "cases": [], "probes": [], "failures": [],
        "limitations": ["Project-authored synthetic fixtures only; real textbooks and target-machine/NAS tests belong to OCR-008.",
                        "Full detection/crop/decode reference is Python RapidOCR; Go replays real model tensors independently, not production Go image algorithms.",
                        "Memory describes the Python reference process; Poppler child-process peaks and 50-document endurance are not certified here."]}
    before = memory_snapshot()
    engine = ReferenceOCR(config, resources, Path(args.probe_dir), report["probes"])
    pdf = PopplerBackend(Path(config["pdf_tool_dir"]).resolve())
    report["pdf_backend"] = pdf.version()
    pinned = config.get("pdf_distribution")
    if pinned is not None:
        if report["pdf_backend"]["sha256"] != pinned["tools"]:
            raise ValueError("PDF executable SHA-256 differs from pinned distribution")
        if any(pinned["version"] not in version for version in report["pdf_backend"]["versions"].values()):
            raise ValueError("PDF executable versions differ from pinned distribution")
    for case in manifest["cases"]:
        result = run_case(case, manifest_path.parent, engine, pdf, config["ocr"])
        report["cases"].append(result)
        print("{} {} {:.0f}ms".format("PASS" if result["passed"] else "FAIL", case["id"], result["elapsed_ms"]), flush=True)
        if not result["passed"]:
            report["failures"].append(case["id"] + ": " + json.dumps(result.get("error", {"page_metrics_failed": True}), ensure_ascii=False))
    pages = [page for case in report["cases"] for page in case["pages"]]
    count, edits = sum(p["reference_chars"] for p in pages), sum(p["edits"] for p in pages)
    cer = edits / count if count else 1.0
    durations = [case["elapsed_ms"] for case in report["cases"] if not case["expected_error"]]
    report["summary"] = {
        "total_characters": count, "total_edits": edits, "cer": cer,
        "max_page_cer": max((p["cer"] for p in pages), default=1.0),
        "order_passed": bool(pages) and all(p["order_passed"] for p in pages),
        "fault_cases_passed": all(c["passed"] for c in report["cases"] if c["expected_error"]),
        "image_cases": sum(c["kind"] == "image" for c in report["cases"]),
        "pdf_cases": sum(c["kind"] == "pdf" for c in report["cases"]),
        "quality_passed": cer <= config["thresholds"]["overall_cer"] and bool(pages) and all(p["passed"] for p in pages),
        "elapsed_ms": round((time.perf_counter() - started) * 1000, 3),
        "document_p50_ms": statistics.median(durations),
        "document_max_ms": max(durations),
        "memory": {"before": before, "after": memory_snapshot()},
    }
    if not report["summary"]["quality_passed"]:
        report["failures"].append("quality, page order or method gate failed")
    report["passed"] = report["summary"]["quality_passed"] and all(c["passed"] for c in report["cases"]) and len(report["probes"]) == 2
    return report


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--manifest", required=True)
    parser.add_argument("--config", required=True)
    parser.add_argument("--output", required=True)
    parser.add_argument("--probe-dir", required=True)
    args = parser.parse_args()
    try:
        report = qualify(args)
    except Exception as error:
        report = {"schema_version": 1, "passed": False, "created_utc": datetime.now(timezone.utc).isoformat(),
                  "probes": [], "cases": [], "failures": [type(error).__name__ + ": " + str(error)]}
        print(report["failures"][0], file=sys.stderr)
    output = Path(args.output)
    output.parent.mkdir(parents=True, exist_ok=True)
    output.write_text(json.dumps(report, ensure_ascii=False, indent=2, allow_nan=False) + "\n", encoding="utf-8")
    return 0 if report["passed"] else 1


if __name__ == "__main__":
    sys.exit(main())
