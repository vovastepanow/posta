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
