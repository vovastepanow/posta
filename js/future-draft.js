// Один собираемый пост хранится в браузере, включая добавленные пользователем файлы.
import { editorRecordKey } from './source-format.js';
import { draftHasContent } from './editor-variants.js';

export const futureItemKey = item => item ? editorRecordKey(item) : '';

export function futureDraftHasRecord(draft, item, media = []) {
    if (!item || !draft) return false;
    const versions = [draft, ...Object.values(draft.variants || {})];
    if (!versions.some(draftHasContent)) return false;
    if (draft.items?.includes(futureItemKey(item))) return true;

    // Old drafts used only a media URL or caption. Do not equate distinct
    // articles or videos that happen to have the same publisher cover.
    const distinct = item.article_source || item.article || item.video || item.video_page ||
        item.video_via || media.some(m => m.kind === 'video');
    if (distinct) return false;
    if (draft.items) {
        const id = item.image || item.source_url || item.url;
        const legacy = id ? 'media:' + id : 'text:' + String(item.text || '').trim();
        return draft.items.includes(legacy);
    }
    return versions.some(version =>
        media.some(m => version.media?.some(saved => (saved.originalSrc || saved.src) === m.src)) ||
        (!media.length && !!item.text && version.text === item.text.trim()));
}

const DB = 'posta-future-draft';
let queue = Promise.resolve();
const pendingReads = new Map();
function database() {
    return new Promise((resolve, reject) => {
        const request = indexedDB.open(DB, 1);
        request.onupgradeneeded = () => request.result.createObjectStore('drafts');
        request.onsuccess = () => resolve(request.result);
        request.onerror = () => reject(request.error);
    });
}
async function operation(mode, action) {
    const db = await database();
    try {
        return await new Promise((resolve, reject) => {
            const tx = db.transaction('drafts', mode);
            const req = action(tx.objectStore('drafts'));
            tx.oncomplete = () => resolve(req.result);
            tx.onerror = () => reject(tx.error);
            tx.onabort = () => reject(tx.error || new Error('Не удалось сохранить черновик'));
        });
    } finally { db.close(); }
}
export function readFutureDraft(key) {
    // All cards asking about the same draft concurrently share one read.
    // Return independent snapshots because callers may edit the result.
    let read = pendingReads.get(key);
    if (!read) {
        read = queue.catch(() => {}).then(() => operation('readonly', store => store.get(key)));
        pendingReads.set(key, read);
        const forget = () => { if (pendingReads.get(key) === read) pendingReads.delete(key); };
        read.then(forget, forget);
    }
    return read.then(draft => structuredClone(draft));
}
export function saveFutureDraft(key, draft) {
    const snapshot = structuredClone(draft);
    pendingReads.delete(key);
    const task = queue.catch(() => {}).then(() => operation('readwrite', store => store.put(snapshot, key)));
    queue = task;
    return task;
}
export function clearFutureDraft(key) {
    pendingReads.delete(key);
    const task = queue.catch(() => {}).then(() => operation('readwrite', store => store.delete(key)));
    queue = task;
    return task;
}
