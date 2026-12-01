#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
npm ci --prefix tools/publisher-encoder --no-audit --no-fund --onnxruntime-node-install-cuda=skip
python3 tools/publisher-encoder/install-models.py "${1:-data/publisher-encoder}"
