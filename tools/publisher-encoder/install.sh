#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
npm ci --prefix tools/publisher-encoder --no-audit --no-fund --onnxruntime-node-install-cuda=skip
node tools/publisher-encoder/install-models.mjs "${1:-data/publisher-encoder}"
