// video-pending.js — ожидание ролика: опрос статуса раз в 2 с (пока качается — раз в секунду), не дольше 5 минут,
// не больше шести опросов сразу на страницу. Проверка — функция check(): {state: 'pending'|'ready'|'failed', video?, error?, progress?}.
// Скрытая вкладка — опрос на паузе. videoProgress() — полоса загрузки поверх плитки, если ждать дольше двух секунд.
import { api, el } from './core.js';
import { cachedImage, storeImage } from './image-cache.js';

const POLL_MS = 2000;
const POLL_ACTIVE_MS = 1000;   // ролик уже качается: полоса должна двигаться
const ACTIVE_STAGES = ['probe', 'download', 'merge', 'convert', 'telegram'];
const SHOW_AFTER_MS = 2000;    // быстрая загрузка — без полосы
const LIMIT_MS = 5 * 60 * 1000;
const MAX_AT_ONCE = 6;
let running = 0;
const queue = [];

/** Даёт слот опроса (не больше MAX_AT_ONCE на страницу). */
function slot(signal) {
    return new Promise(resolve => {
        if (signal.aborted) { resolve(false); return; }
        const go = () => {
            signal.removeEventListener('abort', cancel);
            running++;
            resolve(true);
        };
        const cancel = () => {
            const index = queue.indexOf(go);
            if (index >= 0) queue.splice(index, 1);
            resolve(false);
        };
        if (running < MAX_AT_ONCE) go();
        else {
            queue.push(go);
            signal.addEventListener('abort', cancel, { once: true });
        }
    });
}

function release() {
    running--;
    queue.shift()?.();
}

function pause(ms, signal) {
    return new Promise(resolve => {
        if (signal.aborted) { resolve(); return; }
        const finish = () => {
            clearTimeout(timer);
            signal.removeEventListener('abort', finish);
            resolve();
        };
        const timer = setTimeout(finish, ms);
        signal.addEventListener('abort', finish, { once: true });
    });
}

/** Опрашивает check(signal) до готовности или ошибки; возвращает {stop}. */
export function watchVideo(check, { onReady, onFail, onProgress } = {}) {
    const controller = new AbortController();
    const { signal } = controller;
    const started = Date.now();
    let failures = 0;
    (async () => {
        while (!signal.aborted && Date.now() - started < LIMIT_MS) {
            if (document.hidden) {
                await pause(POLL_MS, signal);
                continue;
            }
            if (!await slot(signal)) return;
            let result;
            try {
                if (signal.aborted) return;
                result = await check(signal);
                failures = 0;
            } catch (error) {
                if (signal.aborted) return;
                const transient = !error.status || error.status >= 500 || error.status === 429;
                result = transient && ++failures <= 3
                    ? { state: 'pending' }
                    : { state: 'failed', error: error.message };
            } finally {
                release();
            }
            if (signal.aborted) return;
            if (result.state === 'ready') return onReady?.(result);
            if (result.state === 'failed') return onFail?.(result.error || 'Видео не скачалось.');
            if ('progress' in result) onProgress?.(result.progress);
            await pause(ACTIVE_STAGES.includes(result.progress?.stage) ? POLL_ACTIVE_MS : POLL_MS, signal);
        }
        if (!signal.aborted) onFail?.('Видео скачивается слишком долго: попробуйте позже.');
    })();
    return { stop() { controller.abort(); } };
}

/** Проверка по адресу ролика (Telegram, TikTok, Shorts): состояние очереди. */
export function pageCheck(page) {
    return async signal => {
        const s = await api('video_status', { params: { url: page }, signal });
        if (s.status === 'done' && s.local) return { state: 'ready', video: s.local };
        if (s.status === 'failed') return { state: 'failed', error: s.error || 'Видео не скачалось.' };
        if (s.status === 'none') return { state: 'failed', error: 'Задачи скачивания нет: запустите загрузку заново.' };
        return { state: 'pending', progress: s.progress || null };
    };
}

/** Проверка по записи подборки: появился ли ролик в пуле (get_item_video). */
export function itemCheck(image) {
    return async signal => {
        const r = await api('get_item_video', { params: { image }, signal });
        if (r.video_unavailable) return { state: 'failed', error: r.error || 'Видео не скачалось. Попробуйте повторить загрузку.' };
        if (r.video) return { state: 'ready', video: r.display_video || r.video, video_local: r.video_local };
        if (!r.progress) return { state: 'failed', error: r.error || 'Загрузка не поставлена в очередь. Попробуйте снова.' };
        return { state: 'pending', progress: r.progress };
    };
}

/**
 * Полоса загрузки ролика поверх плитки host (у host должен быть position: relative): стадия, процент и полосатая полоса,
 * как у поиска. Появляется, только если ждать дольше двух секунд. compact — для маленьких миниатюр: без подписи, только процент.
 * Возвращает {update(progress), stop()}; progress — {label, percent|null} с сервера.
 */
export function videoProgress(host, { compact = false, title = 'Видео загружается' } = {}) {
    const label = el('span', { className: 'vp-label', textContent: title });
    const percent = el('span', { className: 'vp-percent' });
    const fill = el('span', { className: 'vp-fill' });
    const root = el('div', { className: `vp is-indeterminate${compact ? ' is-compact' : ''}`, role: 'progressbar', ariaLabel: 'Загрузка видео', hidden: true },
        el('div', { className: 'vp-head' }, el('span', { className: 'vp-spinner', ariaHidden: 'true' }), compact ? null : label, percent), el('div', { className: 'vp-track' }, fill));
    host.append(root);
    let shown = false;
    const count = delta => {   // полос на плитке может быть две (обложка и ролик): класс снимается, когда скрыта последняя
        const n = (Number(host.dataset.vp) || 0) + delta;
        host.dataset.vp = String(n);
        host.classList.toggle('has-vp', n > 0);
    };
    const timer = setTimeout(() => { root.hidden = false; shown = true; count(1); }, SHOW_AFTER_MS);
    return {
        update(p) {
            if (!p) return;
            label.textContent = p.label || title;
            const known = typeof p.percent === 'number';
            root.classList.toggle('is-indeterminate', !known);
            fill.style.width = known ? `${Math.max(0, Math.min(100, p.percent))}%` : '';
            percent.textContent = known ? `${Math.round(p.percent)}%` : '';
            if (known) root.setAttribute('aria-valuenow', String(Math.round(p.percent))); else root.removeAttribute('aria-valuenow');
            root.title = known ? `${p.label}: ${Math.round(p.percent)}%` : p.label;
        },
        stop() { clearTimeout(timer); root.remove(); if (shown) { shown = false; count(-1); } },
    };
}

/**
 * Картинка с полосой загрузки на host, если грузится дольше двух секунд. Грузится, когда host показался на экране (как loading="lazy").
 * Своя (кэш сайта) — потоком, с процентом; чужая — обычной загрузкой, полоса без процента (чужой поток браузер читать не даёт).
 * Ошибка — как у обычной картинки (событие error на img).
 */
export function loadImage(img, src, host, { compact = false } = {}) {
    let stopped = false, bar = null, seen = null, objectURL = '';
    const controller = new AbortController();
    const revoke = () => {
        if (objectURL) URL.revokeObjectURL(objectURL);
        objectURL = '';
    };
    const finish = () => { bar?.stop(); bar = null; revoke(); };
    const handle = {
        stop() {
            if (stopped) return;
            stopped = true;
            seen?.disconnect();
            controller.abort();
            img.removeEventListener('load', finish);
            img.removeEventListener('error', finish);
            finish();
        },
    };
    const active = () => !stopped && host.isConnected;
    const showBlob = blob => {
        if (!active()) return;
        objectURL = URL.createObjectURL(blob);
        img.src = objectURL;
    };
    const start = () => {
        if (stopped) return;
        bar = videoProgress(host, { compact, title: 'Картинка загружается' });
        img.addEventListener('load', finish, { once: true });
        img.addEventListener('error', finish, { once: true });
        let own = false;
        try { own = new URL(src, location.href).origin === location.origin; } catch {}
        if (!own || !window.ReadableStream) { img.src = src; return; }
        (async () => {
            try {
                const cached = await cachedImage(src);
                if (!active()) { handle.stop(); return; }
                if (cached) { showBlob(cached); return; }
                const response = await fetch(src, { signal: controller.signal });
                if (!response.ok || !response.body) throw new Error(String(response.status));
                const total = Number(response.headers.get('Content-Length')) || 0;
                const reader = response.body.getReader();
                const chunks = [];
                let done = 0;
                for (;;) {
                    const part = await reader.read();
                    if (part.done) break;
                    if (!active()) { handle.stop(); return; }
                    chunks.push(part.value);
                    done += part.value.length;
                    if (total) bar?.update({ label: 'Картинка загружается', percent: Math.min(99, done / total * 100) });
                }
                if (!active()) { handle.stop(); return; }
                const blob = new Blob(chunks, { type: response.headers.get('Content-Type') || '' });
                storeImage(src, blob);
                showBlob(blob);
            } catch {
                if (active()) img.src = src;
                else handle.stop();
            }
        })();
    };
    if (!window.IntersectionObserver) start();
    else {
        seen = new IntersectionObserver(entries => {
            if (!entries.some(e => e.isIntersecting)) return;
            seen.disconnect();
            start();
        }, { rootMargin: '200px' });
        seen.observe(host);
    }
    return handle;
}
