import http from 'node:http';
import fs from 'node:fs';
import path from 'node:path';
import { AutoTokenizer, AutoModel, env } from '@huggingface/transformers';

const args = Object.fromEntries(process.argv.slice(2).reduce((out, v, i, all) => i % 2 ? out : [...out, [v, all[i + 1]]], []));
const modelDir = args['--model'];
const socket = args['--socket'];
if (!path.isAbsolute(modelDir || '') || !path.isAbsolute(socket || '')) throw new Error('absolute model and socket paths required');
const modelID = 'local:multilingual-e5-small:q8:761b726dd34fb83930e26aab4e9ac3899aa1fa78:v1';
env.allowRemoteModels = false;
env.allowLocalModels = true;
env.useFSCache = false;
let tokenizer;
let activeModel;
const options = { device: 'cpu', dtype: 'q8', local_files_only: true,
  session_options: { intraOpNumThreads: 1, interOpNumThreads: 1, executionMode: 'sequential', enableCpuMemArena: false, enableMemPattern: false } };
async function modelFor() {
  if (activeModel) return activeModel;
  tokenizer = await AutoTokenizer.from_pretrained(modelDir, { local_files_only: true });
  activeModel = await AutoModel.from_pretrained(modelDir, options);
  global.gc?.();
  return activeModel;
}
function meanPool(output, mask) {
  const [batch, length, dims] = output.dims;
  const vectors = [];
  for (let b = 0; b < batch; b++) {
    const v = new Array(dims).fill(0); let count = 0;
    for (let s = 0; s < length; s++) {
      if (!Number(mask.data[b * length + s])) continue;
      count++;
      for (let d = 0; d < dims; d++) v[d] += output.data[(b * length + s) * dims + d];
    }
    let norm = 0;
    for (let d = 0; d < dims; d++) { v[d] /= count; norm += v[d] * v[d]; }
    norm = Math.sqrt(norm);
    vectors.push(v.map(x => x / norm));
  }
  return vectors;
}
let busy = false;
const server = http.createServer(async (req, res) => {
  res.setHeader('content-type', 'application/json');
  if (req.method === 'GET' && req.url === '/health') {
    res.end(JSON.stringify({ model: modelID, rss_bytes: process.memoryUsage().rss, peak_rss_bytes: process.resourceUsage().maxRSS * 1024 })); return;
  }
  if (req.method !== 'POST' || req.url !== '/embed') { res.writeHead(404).end('{}'); return; }
  if (busy) { res.writeHead(429).end('{}'); return; }
  busy = true;
  try {
    let raw = '';
    for await (const chunk of req) { raw += chunk; if (Buffer.byteLength(raw) > 65536) throw new Error('request too large'); }
    const body = JSON.parse(raw);
    if (!Array.isArray(body.texts) || body.texts.length < 1 || body.texts.length > 32 || body.texts.some(t => typeof t !== 'string' || t.length > 6000)) throw new Error('invalid texts');
      if (!['query', 'document'].includes(body.mode)) throw new Error('invalid mode');
      const model = await modelFor(); const vectors = [];
      const prefix = body.mode === 'query' ? 'query: ' : 'passage: ';
      for (const text of body.texts) {
        const inputs = await tokenizer(prefix + text, { padding: true, truncation: true, max_length: 256 });
        const output = await model(inputs);
        vectors.push(...meanPool(output.last_hidden_state, inputs.attention_mask));
      }
      res.end(JSON.stringify({ model: modelID, vectors }));
  } catch (error) { res.writeHead(400).end(JSON.stringify({ error: error.message })); }
  finally { busy = false; }
});
server.listen(socket, () => { fs.chmodSync(socket, 0o660); console.log(JSON.stringify({ ready: true, model: modelID })); });
for (const signal of ['SIGTERM', 'SIGINT']) process.on(signal, () => server.close(() => { try { fs.unlinkSync(socket); } catch {} process.exit(0); }));
