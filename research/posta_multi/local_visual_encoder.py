#!/usr/bin/env python3
"""Offline EmbeddingGemma 2 worker for Posta's optional visual candidate index."""
import base64
import io
import json
import math
import os
import re
import socketserver
import sys
from http.server import BaseHTTPRequestHandler
from pathlib import Path

MAX_REQUEST = 2 * 1024 * 1024

def clean_text(text):
    # Prevent publisher text from injecting multimodal processor placeholders.
    return text.replace("<|", "‹|").replace("|>", "|›")

def main():
    os.umask(0o077)
    os.environ["HF_HUB_OFFLINE"] = "1"
    os.environ["TRANSFORMERS_OFFLINE"] = "1"
    import torch
    from PIL import Image
    from sentence_transformers import SentenceTransformer

    torch.set_num_threads(2)
    torch.set_num_interop_threads(1)
    model_path, socket_path = sys.argv[1:]
    revision = Path(model_path).name
    if not Path(model_path).is_dir() or not re.fullmatch(r"[0-9a-f]{40}", revision):
        raise ValueError("Immutable local model snapshot required")
    model_id = f"local:embeddinggemma-2:{revision}:image-text:512:v1"
    model = SentenceTransformer(model_path, device="cpu", local_files_only=True,
                                trust_remote_code=False, config_kwargs={"audio_config": None})
    model.eval()
    Image.MAX_IMAGE_PIXELS = 768 * 768

    def embed(body):
        if body.get("model") != model_id:
            raise ValueError("Embedding model mismatch")
        text = body.get("text", "")
        if not isinstance(text, str) or len(text) > 800:
            raise ValueError("Invalid text")
        text = clean_text(text)
        image = body.get("image")
        with torch.inference_mode():
            if image:
                data = base64.b64decode(image, validate=True)
                with Image.open(io.BytesIO(data), formats=["JPEG"]) as pic:
                    if pic.width > 768 or pic.height > 768:
                        raise ValueError("Image too large")
                    payload = {"image": pic.convert("RGB")}
                    if text:
                        payload["text"] = text + "\n<|image|>"
                    vector = model.encode(payload, normalize_embeddings=True, show_progress_bar=False)
            elif text.strip():
                prompt = "SearchQuery" if "SearchQuery" in model.prompts else "query"
                vector = model.encode(text, prompt_name=prompt, normalize_embeddings=True, show_progress_bar=False)
            else:
                raise ValueError("Empty input")
        v = [float(x) for x in vector.reshape(-1)[:512]]
        if len(v) != 512 or not all(math.isfinite(x) for x in v) or not any(v):
            raise ValueError("Invalid embedding")
        return v

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass

        def do_POST(self):
            try:
                size = int(self.headers.get("Content-Length", "0"))
                if self.path != "/embed" or not 0 < size <= MAX_REQUEST:
                    self.send_error(400)
                    return
                self.connection.settimeout(45)
                body = json.loads(self.rfile.read(size))
                result = json.dumps(embed(body), allow_nan=False).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(result)))
                self.end_headers()
                self.wfile.write(result)
            except (BrokenPipeError, ConnectionResetError):
                return
            except Exception:
                # Do not log original text, images or processor exceptions.
                self.send_error(422)

    with socketserver.UnixStreamServer(socket_path, Handler) as server:
        server.serve_forever()

if __name__ == "__main__":
    main()
