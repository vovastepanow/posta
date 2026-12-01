// Install pinned CPU retrieval assets, verifying each file before replacing it.
import { createHash } from 'node:crypto';
import { createReadStream, createWriteStream } from 'node:fs';
import { chmod, mkdir, readFile, rename, rm } from 'node:fs/promises';
import { dirname, resolve } from 'node:path';
import { Readable, Transform } from 'node:stream';
import { pipeline } from 'node:stream/promises';

const root = resolve(process.argv[2] || 'data/publisher-encoder');
const manifest = JSON.parse(await readFile(new URL('./models.json', import.meta.url), 'utf8'));
await mkdir(root, { recursive: true, mode: 0o755 });
await chmod(root, 0o755);

async function digestFile(path) {
    const hash = createHash('sha256');
    for await (const chunk of createReadStream(path)) hash.update(chunk);
    return hash.digest('hex');
}

async function install(asset) {
    const path = resolve(root, asset.path);
    try { if (await digestFile(path) === asset.sha256) return; }
    catch (error) { if (error.code !== 'ENOENT') throw error; }
    await mkdir(dirname(path), { recursive: true, mode: 0o755 });
    await chmod(dirname(path), 0o755);
    const temp = `${path}.download`;
    const url = `https://huggingface.co/${asset.repo}/resolve/${asset.revision}/${asset.file}`;
    try {
        const response = await fetch(url, { signal: AbortSignal.timeout(240000) });
        if (!response.ok || !response.body) throw new Error(`Download failed (${response.status}): ${asset.path}`);
        const hash = createHash('sha256');
        const checksum = new Transform({ transform(chunk, encoding, callback) { hash.update(chunk); callback(null, chunk); } });
        await pipeline(Readable.fromWeb(response.body), checksum, createWriteStream(temp));
        if (hash.digest('hex') !== asset.sha256) throw new Error(`Checksum mismatch: ${asset.path}`);
        await chmod(temp, 0o644);
        await rename(temp, path);
        console.log(asset.path);
    } finally {
        await rm(temp, { force: true });
    }
}

let next = 0;
await Promise.all(Array.from({ length: 2 }, async () => {
    while (next < manifest.length) await install(manifest[next++]);
}));
