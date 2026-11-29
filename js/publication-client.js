// Publication transport is shared by the content and calendar editor.
// Resource state and labels stay outside the transport.
import { api, apiUrl, DEBUG_MODE, log } from './core.js';
import { formatWhen } from './date-picker.js';
import { appendEditorMedia } from './editor-variants.js';

export const channelParam = value => (value === 'tg:main' ? '' : value.slice(value.indexOf(':') + 1));

/** POST с файлами через XMLHttpRequest: fetch не сообщает, сколько байт ушло на сервер. */
function postFormWithUpload(action, form, onUpload) {
    return new Promise((resolve, reject) => {
        const xhr = new XMLHttpRequest();
        xhr.upload.addEventListener('progress', e => { if (e.lengthComputable) onUpload(Math.round(e.loaded / e.total * 100)); });
        xhr.addEventListener('load', () => {
            try {
                const data = JSON.parse(xhr.responseText);
                if (xhr.status >= 400) throw Object.assign(new Error(data?.message || `HTTP ${xhr.status}`), { status: xhr.status, data });
                (data?.ai_log || []).forEach(log);
                resolve(data);
            } catch (e) { reject(e); }
        });
        xhr.addEventListener('error', () => reject(new Error('Ошибка загрузки')));
        xhr.addEventListener('abort', () => reject(new Error('Загрузка отменена')));
        xhr.open('POST', apiUrl(action, { debug: DEBUG_MODE ? '1' : undefined }));
        xhr.setRequestHeader('X-Posta', '1');
        xhr.send(form);
    });
}

/**
 * Файлы из редактора уходят загрузкой, остальные медиа — адресом (кэш сайта или ссылка).
 * onProgress({stage, percent}): пока файлы идут на сервер — «Загрузка на сервер», дальше — этапы сервера из опроса (percent null — без процентов).
 */
async function publishToResource(post, onProgress, targetName) {
    const form = new FormData();
    form.append('text', post.text);
    if (post.article) form.append('article', JSON.stringify(post.article));   // статья: признак уйдёт в очередь, календарь покажет заголовок
    form.append('channel', channelParam(post.target));   // пусто — канал по умолчанию
    form.append('mode', post.mode || (post.scheduledTs ? 'native' : 'now'));
    if (post.scheduledTs) form.append('scheduled_ts', String(post.scheduledTs));
    if (post.poll) form.append('poll', JSON.stringify(post.poll));
    if (post.extras) form.append('extras',JSON.stringify(post.extras));
    if (post.hashtags?.length) form.append('hashtags', JSON.stringify(post.hashtags));   // сервер оставит те, что разрешены каналу
    if (post.record) form.append('record', JSON.stringify(post.record));   // поля записи: сервер отметит её лайком после публикации
    const fileCount = appendEditorMedia(form, post.media);
    // Сервер пишет этап и процент в файл по этому id, а мы опрашиваем его, пока идёт отправка
    const id = crypto.randomUUID().replaceAll('-', '');
    form.append('progress_id', id);
    let [uploading, done] = [fileCount > 0 && !!onProgress, false];
    const report = p => { if (!done) onProgress(p); };
    const poll = onProgress && setInterval(() => {
        if (!uploading) api('telegram_publish_progress', { params: { id } }).then(p => p?.stage && report({ stage: p.stage, percent: p.percent ?? null })).catch(() => {});
    }, 700);
    const send = () => uploading
        ? postFormWithUpload('telegram_publish', form, percent => {
            if (!uploading) return;
            uploading = percent < 100;
            report({ stage: 'Загрузка на сервер', percent });
        })
        : api('telegram_publish', { body: form });
    let result;
    try {
        result = await send();
    } finally {
        done = true;
        clearInterval(poll);
    }
    log(result.scheduled
        ? `🚀 ${targetName(post.target)}: пост запланирован на ${formatWhen(new Date(result.publish_at * 1000))}, ${result.native ? 'он в «Отложенных» Telegram' : 'он в очереди Posta и уйдёт сам'}.`
        : `🚀 ${targetName(post.target)}: пост опубликован${result.url ? `: [открыть пост](${result.url})` : ''}.`);
    if (result.marked === 'liked') log('Пост отмечен лайком и убран из «Предложки».');
    return result;
}

/** Один пост во все отмеченные ресурсы по очереди: сбой одного не останавливает остальные. Если упали все — исключение (редактор останется открытым). */
export async function deliverToTargets(post, send, targetName, reportLog, onProgress = null) {
    const failed = [];
    const failedTargets = [];
    let marked = null;   // 'liked', если хоть один канал отметил запись сейчас; иначе 'already' при повторе
    for (const target of post.targets) {
        try {
            const result = await send({ ...post, ...(post.payloads?.[target]||{}), target }, onProgress);
            if (result?.warning) reportLog(result.warning);
            if (result?.marked === 'liked' || (result?.marked === 'already' && !marked)) marked = result.marked;
        } catch (e) {
            failed.push(`${targetName(target)}: ${e.message}`);
            failedTargets.push(target);
            reportLog(`✖ ${targetName(target)}: ${e.message}`);
        }
    }
    if (failed.length) { const error = new Error(`${failed.length < post.targets.length ? 'Часть публикаций выполнена. Не удалось отправить: ' : ''}${failed.join('; ')}`); error.failedTargets = failedTargets; throw error; }
    return { marked };
}

export function createPublicationClient(targetName) {
    return (post, onProgress = null) => deliverToTargets(post,
        (payload, progress) => publishToResource(payload, progress, targetName),
        targetName, log, onProgress);
}
