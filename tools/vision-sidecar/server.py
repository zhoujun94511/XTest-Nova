#!/usr/bin/env python3
"""
XTest-Nova Route 1 Lightweight Vision Sidecar (PP-OCRv3/v4 ONNX + CornerCV).
Zero external tokens, 100% generic (no app-specific rules).

Listens on 127.0.0.1:9010 and serves:
  GET  /health
  POST /v1/vision/locate?intent=dismiss_ad|primary_cta|canvas_play
       Body: raw image/png bytes
       Response: {"targets": [{"x": int, "y": int, "width": int, "height": int,
                               "confidence": float, "label": str, "kind": str}]}
"""

import argparse
import json
import re
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, urlparse

import cv2
import numpy as np
from rapidocr_onnxruntime import RapidOCR

DISMISS_RE = re.compile(
    r"^(?:x|×|✕|✖|skip|close|dismiss|no thanks|later|not now|cancel|跳过|关闭|取消|暂不|以后再说)$",
    re.I,
)
CTA_RE = re.compile(
    r"^(?:start|play|continue|next|ok|enter|begin|go|accept|agree|allow|confirm|retry|try again|开始|开始游戏|进入|继续|下一步|确定|确认|同意|允许|重试)$",
    re.I,
)
AVOID_RE = re.compile(
    r"\b(?:ad|ads|install|download|get app|play now|more games|sponsored)\b|广告|立即下载|立即安装|了解详情|立即玩",
    re.I,
)


class VisionEngine:
    def __init__(self) -> None:
        self.ocr = RapidOCR()

    def _run_ocr(self, img: np.ndarray):
        h, w = img.shape[:2]
        scale = min(1.0, 540.0 / max(1, w))
        small = cv2.resize(img, (max(1, int(w * scale)), max(1, int(h * scale)))) if scale < 1.0 else img
        raw, _ = self.ocr(small)
        items = []
        if not raw:
            return items
        for box, txt, conf in raw:
            xs = [p[0] / scale for p in box]
            ys = [p[1] / scale for p in box]
            x0, x1 = int(min(xs)), int(max(xs))
            y0, y1 = int(min(ys)), int(max(ys))
            items.append({
                "text": str(txt).strip(),
                "conf": float(conf),
                "x": (x0 + x1) // 2,
                "y": (y0 + y1) // 2,
                "w": max(1, x1 - x0),
                "h": max(1, y1 - y0),
                "x0": x0, "y0": y0, "x1": x1, "y1": y1,
            })
        return items

    def _detect_corner_icons(self, img: np.ndarray):
        h, w = img.shape[:2]
        rois = [
            ("top_right", int(w * 0.78), 0, w, int(h * 0.16)),
            ("top_left", 0, 0, int(w * 0.22), int(h * 0.16)),
        ]
        results = []
        for side, x0, y0, x1, y1 in rois:
            crop = img[y0:y1, x0:x1]
            if crop.size == 0:
                continue
            gray = cv2.cvtColor(crop, cv2.COLOR_BGR2GRAY)
            edges = cv2.Canny(gray, 60, 180)
            kernel = cv2.getStructuringElement(cv2.MORPH_RECT, (5, 5))
            dilated = cv2.dilate(edges, kernel, iterations=2)
            contours, _ = cv2.findContours(dilated, cv2.RETR_EXTERNAL, cv2.CHAIN_APPROX_SIMPLE)
            best = None
            for c in contours:
                bx, by, bw, bh = cv2.boundingRect(c)
                if bw < w * 0.025 or bh < w * 0.025 or bw > w * 0.14 or bh > w * 0.14:
                    continue
                aspect = bw / max(1, bh)
                if aspect < 0.55 or aspect > 1.85:
                    continue
                cx = x0 + bx + bw // 2
                cy = y0 + by + bh // 2
                edge_dist = (w - cx if side == "top_right" else cx) + cy
                score = 10000 - edge_dist
                if best is None or score > best[0]:
                    best = (score, {
                        "x": cx, "y": cy, "width": bw, "height": bh,
                        "confidence": 0.78, "label": f"{side}_corner_icon", "kind": "corner_icon",
                    })
            if best:
                results.append(best[1])
        return results

    def _detect_canvas_objects(self, img: np.ndarray, avoid_y_min: int):
        """Locate prominent interactive foreground objects in the safe body area
        of an opaque game/canvas screen, excluding any detected banner-ad band."""
        h, w = img.shape[:2]
        y_top = int(h * 0.14)
        y_bot = min(int(h * 0.86), avoid_y_min)
        if y_bot - y_top < 80:
            return []
        crop = img[y_top:y_bot, int(w * 0.06):int(w * 0.94)]
        gray = cv2.cvtColor(crop, cv2.COLOR_BGR2GRAY)
        edges = cv2.Canny(gray, 50, 150)
        kernel = cv2.getStructuringElement(cv2.MORPH_RECT, (9, 9))
        dilated = cv2.dilate(edges, kernel, iterations=2)
        contours, _ = cv2.findContours(dilated, cv2.RETR_EXTERNAL, cv2.CHAIN_APPROX_SIMPLE)
        x_off = int(w * 0.06)
        objs = []
        for c in contours:
            bx, by, bw, bh = cv2.boundingRect(c)
            area = bw * bh
            if area < (w * h) * 0.008 or area > (w * h) * 0.35:
                continue
            cx = x_off + bx + bw // 2
            cy = y_top + by + bh // 2
            objs.append({
                "x": cx, "y": cy, "width": bw, "height": bh,
                "confidence": 0.62, "label": "canvas_object", "kind": "canvas_object",
                "_area": area,
            })
        objs.sort(key=lambda o: o["_area"], reverse=True)
        for o in objs:
            o.pop("_area", None)
        return objs[:6]

    def locate(self, png_bytes: bytes, intent: str):
        arr = np.frombuffer(png_bytes, dtype=np.uint8)
        img = cv2.imdecode(arr, cv2.IMREAD_COLOR)
        if img is None:
            return []
        h, w = img.shape[:2]
        ocr_items = self._run_ocr(img)
        corners = self._detect_corner_icons(img)

        # Identify avoid boxes (AD / INSTALL / Download) and bottom banner ad band.
        avoid_boxes = [it for it in ocr_items if AVOID_RE.search(it["text"])]
        bottom_banner_y = h
        for it in avoid_boxes:
            if it["y"] > int(h * 0.86):
                bottom_banner_y = min(bottom_banner_y, it["y0"] - 10)

        def overlaps_avoid(x: int, y: int) -> bool:
            for ab in avoid_boxes:
                if abs(x - ab["x"]) < max(80, ab["w"]) and abs(y - ab["y"]) < max(60, ab["h"]):
                    return True
            return False

        targets = []

        if intent == "dismiss_ad":
            # 1. Explicit OCR dismiss/skip text
            for it in ocr_items:
                if DISMISS_RE.match(it["text"]) and not AVOID_RE.search(it["text"]):
                    targets.append({
                        "x": it["x"], "y": it["y"], "width": it["w"], "height": it["h"],
                        "confidence": min(0.95, it["conf"] + 0.1),
                        "label": it["text"], "kind": "ocr_dismiss",
                    })
            # 2. Top-corner icons not overlapping Install/Download text
            for c in corners:
                if not overlaps_avoid(c["x"], c["y"]):
                    targets.append(c)
            targets.sort(key=lambda t: t["confidence"], reverse=True)
            return targets[:4]

        # primary_cta or canvas_play
        promo_wall = len(avoid_boxes) >= 3
        if promo_wall:
            # Promo wall detected (e.g. multiple AD/INSTALL tiles): prioritize top-right X first!
            for c in corners:
                if c["label"] == "top_right_corner_icon" and not overlaps_avoid(c["x"], c["y"]):
                    c_copy = dict(c)
                    c_copy["confidence"] = 0.94
                    targets.append(c_copy)

        for it in ocr_items:
            if CTA_RE.match(it["text"]) and not AVOID_RE.search(it["text"]) and it["y"] < int(h * 0.96):
                targets.append({
                    "x": it["x"], "y": it["y"], "width": it["w"], "height": it["h"],
                    "confidence": min(0.92, it["conf"] + 0.08),
                    "label": it["text"], "kind": "ocr_cta",
                })

        if not promo_wall:
            for c in corners:
                if not overlaps_avoid(c["x"], c["y"]):
                    targets.append(c)

        if len(targets) == 0 or intent == "canvas_play":
            targets.extend(self._detect_canvas_objects(img, bottom_banner_y))

        targets.sort(key=lambda t: t["confidence"], reverse=True)
        return targets[:6]


def make_handler(engine: VisionEngine):
    class Handler(BaseHTTPRequestHandler):
        def log_message(self, fmt, *args):
            pass

        def do_GET(self):
            if urlparse(self.path).path == "/health":
                body = json.dumps({"status": "ok", "engine": "ppocr-onnx+cornercv"}).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)
                return
            self.send_error(404)

        def do_POST(self):
            parsed = urlparse(self.path)
            if parsed.path != "/v1/vision/locate":
                self.send_error(404)
                return
            length = int(self.headers.get("Content-Length", "0"))
            if length <= 0 or length > 20 * 1024 * 1024:
                self.send_error(400, "invalid image size")
                return
            png_bytes = self.rfile.read(length)
            intent = parse_qs(parsed.query).get("intent", ["primary_cta"])[0]
            t0 = time.perf_counter()
            targets = engine.locate(png_bytes, intent)
            elapsed_ms = int((time.perf_counter() - t0) * 1000)
            body = json.dumps({"targets": targets, "elapsedMs": elapsed_ms}).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

    return Handler


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--host", default="127.0.0.1")
    ap.add_argument("--port", type=int, default=9010)
    args = ap.parse_args()
    engine = VisionEngine()
    srv = ThreadingHTTPServer((args.host, args.port), make_handler(engine))
    print(f"XTest-Nova Vision Sidecar listening on http://{args.host}:{args.port}", flush=True)
    srv.serve_forever()


if __name__ == "__main__":
    main()
