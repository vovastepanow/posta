#!/usr/bin/env python3
"""Install pinned, offline CPU retrieval assets; never called by the server."""
import concurrent.futures
import hashlib
import json
import os
from pathlib import Path
import sys
import urllib.request

root = Path(sys.argv[1] if len(sys.argv) > 1 else 'data/publisher-encoder').resolve()
root.mkdir(parents=True, exist_ok=True)
root.chmod(0o755)
manifest = json.loads(Path(__file__).with_name('models.json').read_text())

def digest_file(path):
    digest = hashlib.sha256()
    with path.open('rb') as f:
        while chunk := f.read(1024 * 1024): digest.update(chunk)
    return digest.hexdigest()

def install(asset):
    path = root / asset['path']
    def valid():
        if not path.is_file(): return False
        return digest_file(path) == asset['sha256']
    if valid(): return
    path.parent.mkdir(parents=True, exist_ok=True)
    path.parent.chmod(0o755)
    temp = path.with_suffix(path.suffix + '.download')
    url = f"https://huggingface.co/{asset['repo']}/resolve/{asset['revision']}/{asset['file']}"
    with urllib.request.urlopen(url, timeout=240) as response, temp.open('wb') as output:
        while chunk := response.read(1024 * 1024): output.write(chunk)
    digest = digest_file(temp)
    if digest != asset['sha256']:
        temp.unlink(missing_ok=True)
        raise ValueError(f"Checksum mismatch: {asset['path']}")
    os.replace(temp, path)
    path.chmod(0o644)
    print(asset['path'], flush=True)

with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
    list(pool.map(install, manifest))
