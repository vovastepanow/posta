// Editor input classification. Keep explicit attachment choices (sticker
// and video note) in the editor; this is the automatic file/URL detection.
const DOCUMENT = /\.(pdf|txt|csv|zip|docx|xlsx|pptx)$/i;
const AUDIO = /\.(mp3|m4a)$/i;
const VOICE = /\.(ogg|opus)$/i;

export function fileKind(file) {
    const { name, type } = file;
    if (/\.tgs$/i.test(name)) return 'sticker';
    if (DOCUMENT.test(name) || type === 'application/pdf') return 'document';
    if (VOICE.test(name)) return 'voice';
    if (/^(audio\/mpeg|audio\/mp4|audio\/x-m4a)$/i.test(type) || AUDIO.test(name)) return 'audio';
    if (type.startsWith('video')) return 'video';
    if (type.startsWith('image')) return 'image';
    return '';
}

export function urlMediaKind(path) {
    if (AUDIO.test(path)) return 'audio';
    if (DOCUMENT.test(path)) return 'document';
    if (VOICE.test(path)) return 'voice';
    if (/\.(mp4|webm|mov|m4v)$/i.test(path)) return 'video';
    return 'image';
}

export const KIND_LABELS = {photo:'Фото', animation:'GIF', video:'Видео', audio:'Аудио', document:'Документ', voice:'Голосовое',sticker:'Стикер (WEBP/TGS/WEBM)',video_note:'Видеокружок'};
export const fileAccept = {photo:'image/jpeg,image/png,image/webp,image/bmp,image/heic,image/avif', animation:'image/gif', video:'video/*', audio:'.mp3,.m4a,audio/mpeg,audio/mp4', document:'.pdf,.txt,.csv,.zip,.docx,.xlsx,.pptx', voice:'.ogg,.opus,audio/ogg',sticker:'.webp,.tgs,.webm,image/webp,video/webm',video_note:'.mp4,video/mp4'};

// Only revoke object URLs created by the editor. Externally supplied URLs
// may still be in use by the source card or another viewer.
const editorObjectURLs = new Set();

export function createEditorObjectURL(file) {
    const url = URL.createObjectURL(file);
    editorObjectURLs.add(url);
    return url;
}

export function releaseEditorObjectURL(url) {
    if (editorObjectURLs.delete(url)) URL.revokeObjectURL(url);
}

export function releaseUnusedEditorObjectURLs(drafts, originals = []) {
    if (!editorObjectURLs.size) return;
    const used = new Set();
    function visit(draft) {
        for (const media of draft?.media || []) {
            for (const url of [media.src, media.thumb, media.cover?.src]) {
                if (editorObjectURLs.has(url)) used.add(url);
            }
        }
        for (const variant of Object.values(draft?.variants || {})) visit(variant);
    }
    for (const draft of drafts) visit(draft);
    for (const original of originals) visit(original);
    for (const url of editorObjectURLs) {
        if (!used.has(url)) releaseEditorObjectURL(url);
    }
}

export function restoreEditorMedia(draft) {
    draft.media = (draft.media || []).map(media => {
        const next = { ...media };
        if (media.file) {
            next.src = createEditorObjectURL(media.file);
            next.thumb = media.kind === 'image' ? next.src : '';
        }
        if (media.cover?.file) {
            next.cover = { ...media.cover, src: createEditorObjectURL(media.cover.file) };
        }
        return next;
    });
}
