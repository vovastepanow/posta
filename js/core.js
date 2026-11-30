// core.js — общее: DOM-помощники, журнал, запросы к API, опрос парсера, вкладки и привязка процессов к вкладке.

export const DEBUG_MODE = new URLSearchParams(location.search).get('debug') === '1';
export const $ = id => document.getElementById(id);
const node = target => (typeof target === 'string' ? $(target) : target);
export const show = (target, visible = true) => { node(target).hidden = !visible; };
export const hide = target => show(target, false);

// One backdrop-click handler for native modal dialogs throughout the app.
document.addEventListener('click', event => {
    const dialog = event.target;
    if (!(dialog instanceof HTMLDialogElement) || !dialog.open) return;
    const rect = dialog.getBoundingClientRect();
    const outside = event.clientX < rect.left || event.clientX > rect.right ||
        event.clientY < rect.top || event.clientY > rect.bottom;
    if (outside) dialog.close();
});

/** Текст в блоке статуса или ошибки; пустой текст прячет блок. */
export function setMessage(target, text) { const n = node(target); n.textContent = text || ''; n.hidden = !text; }

/** el('div', { className: 'x' }, child1, child2) */
export function el(tag, props = {}, ...children) {
    const element = Object.assign(document.createElement(tag), props);
    element.append(...children.filter(child => child !== null && child !== undefined && child !== false));
    return element;
}

export const COUNT = new Intl.NumberFormat('ru-RU', { notation: 'compact', maximumFractionDigits: 1 });
export const chip = (label, value, title = '', className = '') => el('span', { className: `eng-chip ${className}`.trim(), title }, `${label} `, el('b', { textContent: value }));

/** Метки записи от ИИ (tags_info с сервера) в контейнер; нет меток — контейнер скрыт. */
export function renderTags(container, tags, onPick = null) {
    // Метки записи — как хэштеги; onPick(метка) — клик «искать по теме #…»
    container.replaceChildren(...(tags || []).map(t => el('span', { className: `tag-chip${t.nsfw ? ' is-nsfw' : ''}${onPick ? ' is-hashtag' : ''}`, title: onPick ? `Искать по теме «${t.title}»` : t.path,
        textContent: onPick ? t.title.replace(/\s+/g, '_') : t.title, onclick: onPick ? () => onPick(t) : null })));
    container.hidden = !tags?.length;
}
export const VIDEO_ICON = '<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="2" y="6" width="13" height="12" rx="3" fill="currentColor"/><path d="M16.5 10.2 21 7.6v8.8l-4.5-2.6z" fill="currentColor"/></svg>';
export const NO_TEXT = ['Текст к посту отсутствует', 'Пост без текста'];
export const PHOTO_ICON = '<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="5" width="18" height="14" rx="2" fill="none" stroke="currentColor" stroke-width="2"/><circle cx="9" cy="10" r="1.8" fill="currentColor"/><path d="M4 17l5-5 4 4 2-2 5 5" fill="none" stroke="currentColor" stroke-width="2" stroke-linejoin="round"/></svg>';

/** Подпись для отправки: заглушки «Пост без текста» и т.п. не уходят (как post_caption_clean на сервере). */
export function cleanCaption(text) { return NO_TEXT.includes(String(text || '').trim()) ? '' : String(text || ''); }

/** Тип содержимого вместо пустой подписи в карточке: «видео 0:42», «альбом · 4», «фото», «опрос». */
export function postTypeLabel(post) {
    if (post.poll) return 'опрос';
    if (post.media > 1) return `альбом · ${post.media}`;
    if (post.kind === 'video') return post.duration ? `видео ${Math.floor(post.duration / 60)}:${String(post.duration % 60).padStart(2, '0')}` : 'видео';
    if (post.kind === 'photo') return 'фото';
    if(post.kind==='audio')return 'аудио';
    if(post.kind==='voice')return 'голосовое';
    if(post.kind==='document')return 'документ';
    if(post.kind==='sticker')return 'стикер';
    if(post.kind==='video_note')return 'видеокружок';
    if (post.kind === 'animation') return 'гифка';
    return post.media > 0 ? 'медиа' : 'без подписи';
}

/** Ссылка на исходный пост — только HTTPS и известные площадки (та же проверка, что на сервере). */
/** Адрес ролика для кнопки «Загрузить видео»: пост Telegram, видео TikTok или YouTube (Shorts и обычные ролики); иначе ''. Общий помощник для всех мест галереи. */
export function videoPageFor(url) {
    const s = String(url || '');
    return /^https:\/\/t\.me\/[A-Za-z0-9_]{4,32}\/\d+$/.test(s) || /^https:\/\/www\.tiktok\.com\/@[A-Za-z0-9_.]{2,24}\/video\/\d{5,25}$/.test(s)
        || /^https:\/\/www\.youtube\.com\/(shorts\/|watch\?v=)[A-Za-z0-9_-]{11}$/.test(s)
        || /^https:\/\/(?:www\.)?rutube\.ru\/video\/[a-fA-F0-9]{32}\/?$/.test(s)
        || /^https:\/\/(?:www\.)?(?:vk\.com|vkvideo\.ru)\/video-?\d+_\d+$/.test(s) ? s : '';
}

export function safeSourcePostUrl(record) {
    try {
        const url = new URL(record?.source_url);
        if (url.protocol !== 'https:' || url.username || url.password) return '';
        const hosts = ['2ch.hk', 't.me', 'vk.com', 'vkvideo.ru', 'www.vkvideo.ru', 'ok.ru', 'www.tiktok.com', 'youtube.com', 'www.youtube.com', 'rutube.ru', 'www.rutube.ru', '9gag.com', 'joyreactor.cc', 'x.com', 'boards.4chan.org'];
        const key = String(record?.source_key || '');
        const fediverse = /^(mastodon|lemmy):/.test(key) && url.hostname.includes('.') && !/\.(local|internal)$/i.test(url.hostname) && !/^\d+\.\d+\.\d+\.\d+$/.test(url.hostname) && (!url.port || url.port === '443');
        return key.startsWith('rss:') || hosts.includes(url.hostname) || fediverse ? url.href : '';
    } catch { return ''; }
}

export function pluralRu(n, one, few, many) {
    const [m10, m100] = [n % 10, n % 100];
    return m100 >= 11 && m100 <= 14 ? many : m10 === 1 ? one : m10 >= 2 && m10 <= 4 ? few : many;
}

/** «только что», «5 мин назад», «3 ч назад», «2 дн назад». */
export function formatAgo(seconds) {
    const minutes = Math.max(0, Math.round((Date.now() / 1000 - seconds) / 60));
    if (minutes < 1) return 'только что';
    if (minutes < 60) return `${minutes} мин назад`;
    const hours = Math.round(minutes / 60);
    return hours < 48 ? `${hours} ч назад` : `${Math.round(hours / 24)} дн назад`;
}

/** Выпадающее меню у кнопки: клик по пункту → onPick(пункт), закрывается кликом мимо и Esc. */
export function bindMenu(button, menu, onPick) {
    const setOpen = open => { menu.hidden = !open; button.setAttribute('aria-expanded', String(open)); };
    button.addEventListener('click', event => { event.stopPropagation(); setOpen(menu.hidden); });
    menu.addEventListener('click', event => {
        const item = event.target.closest('button');
        if (item) { setOpen(false); onPick(item); }
    });
    document.addEventListener('click', event => { if (!menu.hidden && !menu.parentElement.contains(event.target)) setOpen(false); });
    document.addEventListener('keydown', event => { if (event.key === 'Escape') setOpen(false); });
    return setOpen;
}

// ---- Текущая тема поиска: одно место на всё приложение ----
// Сама настройка живёт на сервере (settings.topic); здесь — её последняя копия. Записывает только refreshTopicLabel,
// остальные (подбор, «Предложка», «Дерево», «Базы данных») читают currentTopic() и перерисовываются по onTopicChange.
const topicState = { topic: '', topic2: '', query: '' };
const topicListeners = new Set();
export const currentTopic = () => ({ ...topicState });
export const onTopicChange = fn => topicListeners.add(fn);
export function setCurrentTopic(topic, topic2 = '', query = '') {
    if (topic === topicState.topic && topic2 === topicState.topic2 && query === topicState.query) return;
    const first = topicState.topic === '';
    Object.assign(topicState, { topic, topic2, query });
    if (!first) topicListeners.forEach(fn => fn(currentTopic()));   // первая загрузка — не смена
}

// ---- Журнал ----
// Строки обмена с моделью: «[ИИ → модель] запрос», «[ИИ ← модель] ответ», «[ИИ мысли модель] …», «[ИИ мысли+ модель] продолжение».
const AI_LINE = /^\[ИИ (→|←|мысли\+?) ([^\]]+)\] ?([\s\S]*)$/;
const AI_KIND = { '→': ['запрос →', 'ai-request'], '←': ['ответ ←', 'ai-response'], 'мысли': ['размышления', 'ai-thinking'] };
// Ссылки: «[текст](url)», голые адреса, доски/треды/посты Двача, @каналы, паблики VK, «/b/» в строках про Двач
const LINK = new RegExp([
    String.raw`\[(?<mdText>[^\]\n]+)\]\((?<mdUrl>https?:\/\/[^\s)]+)\)`,
    String.raw`(?<url>https?:\/\/[^\s<>"«»]+)`,
    String.raw`(?<dvach>Двача? )\/(?<board>[a-z0-9]{1,10})\/(?: · тред #(?<thread>\d+)(?: · пост #(?<post>\d+))?)?`,
    String.raw`(?<![\w@/])@(?<tg>[A-Za-z][A-Za-z0-9_]{4,31})\b`,
    String.raw`(?<vkPrefix>Парсинг ВКонтакте )(?<vk>[A-Za-z0-9_.]{2,64}?)(?=\.\.\.|[\s,]|$)`,
    String.raw`(?<=^|[\s,(:])\/(?<boardOnly>[a-z0-9]{1,10})\/(?=[\s,.;)]|$)`
].join('|'), 'gu');
const console_ = { box: null, lines: 0, parserLines: [], waitingShown: false, followsTail: true, live: null };

const logLink = (href, textContent) => el('a', { className: 'console-link', href, textContent, target: '_blank', rel: 'noopener noreferrer', onclick: e => e.stopPropagation() });

function linkify(text) {
    const nodes = [];
    let last = 0;
    for (const m of text.matchAll(LINK)) {
        const g = m.groups;
        if (g.boardOnly && !text.includes('Двач')) continue;
        nodes.push(text.slice(last, m.index));
        last = m.index + m[0].length;
        const board = `https://2ch.hk/${g.board || g.boardOnly}/`;
        if (g.mdUrl) nodes.push(logLink(g.mdUrl, `[${g.mdText}]`));
        else if (g.url) { const url = g.url.replace(/[.,;:!?)\]]+$/, ''); nodes.push(logLink(url, url), g.url.slice(url.length)); }
        else if (g.board) {
            nodes.push(g.dvach, logLink(board, `/${g.board}/`));
            if (g.thread) nodes.push(' · тред ', logLink(`${board}res/${g.thread}.html`, `#${g.thread}`));
            if (g.post) nodes.push(' · пост ', logLink(`${board}res/${g.thread}.html#${g.post}`, `#${g.post}`));
        } else if (g.tg) nodes.push(logLink(`https://t.me/${g.tg}`, `@${g.tg}`));
        else if (g.vk) nodes.push(g.vkPrefix, logLink(`https://vk.com/${g.vk}`, g.vk));
        else nodes.push(logLink(board, `/${g.boardOnly}/`));
    }
    nodes.push(text.slice(last));
    return nodes.filter(n => n !== '');
}

function finishLiveThinking() { console_.live?.classList.remove('is-live'); console_.live = null; }

function appendConsole(entry) {
    const track = $('activity-track');
    track.append(entry);
    for (console_.lines++; console_.lines > 200 && track.firstElementChild !== console_.live; console_.lines--) track.firstElementChild.remove();
    if (console_.followsTail) track.scrollTop = track.scrollHeight;
}

/** Плашка вместо псевдографики: строки «╔═╗ / ║ … ║ / ╚═╝» от парсера собираются в одну карточку (заголовок и пары «подпись — значение»). */
const BOX_TOP = /^\s*╔/, BOX_BOTTOM = /^\s*╚/, BOX_ROW = /^\s*║(.*?)\s*║?\s*$/;
function boxLine(message) {
    if (BOX_TOP.test(message)) {
        const body = el('div', { className: 'console-box-body' });
        console_.box = { body, rows: 0 };
        appendConsole(el('div', { className: 'activity-console-line console-box' }, body));
        return true;
    }
    if (!console_.box) return false;
    if (BOX_BOTTOM.test(message)) { console_.box = null; return true; }
    const row = BOX_ROW.exec(message);
    if (!row) { console_.box = null; return false; }
    const text = row[1].trim();
    if (!text) return true;
    if (!console_.box.rows++) console_.box.body.append(el('div', { className: 'console-box-title', textContent: text }));
    else {
        const [, label, value] = /^([^:«]{1,40}):\s*(.*)$/.exec(text) || [, '', text];
        console_.box.body.append(el('div', { className: 'console-box-row' }, label ? el('span', { className: 'console-box-key', textContent: label }) : null,
            el('span', { className: 'console-box-value', textContent: value.replace(/^«/, '').replace(/»$/, '').trim() })));
    }
    if (console_.followsTail) $('activity-track').scrollTop = $('activity-track').scrollHeight;
    return true;
}

export function log(message) {
    if (!document.body.classList.contains('is-owner')) return;
    if (!String(message ?? '').trim() || boxLine(String(message))) return;
    const time = new Date().toLocaleTimeString('ru-RU', { hour: '2-digit', minute: '2-digit', second: '2-digit' });
    const ai = AI_LINE.exec(message);
    if (!ai) return appendConsole(el('p', { className: 'activity-console-line' }, el('span', { className: 'console-time', textContent: time }), ' ', ...linkify(message)));
    const [, direction, model, text] = ai;
    if (direction === 'мысли+' && console_.live) {
        console_.live.querySelector('.ai-message-text').append(` ${text}`);
        if (console_.followsTail) $('activity-track').scrollTop = $('activity-track').scrollHeight;
        return;
    }
    if (direction !== 'мысли+') finishLiveThinking();
    const [label, cls] = AI_KIND[direction.replace('+', '')];
    const entry = el('p', { className: `activity-console-line ai-message ${cls}` },
        el('span', { className: 'ai-message-meta', textContent: `${time} · ${label} ${model}` }), el('span', { className: 'ai-message-text' }, ...linkify(text)));
    entry.addEventListener('click', () => entry.classList.toggle('is-expanded'));
    if (direction.startsWith('мысли')) { entry.classList.add('is-live'); console_.live = entry; }
    appendConsole(entry);
}

/** Сервер присылает хвост журнала парсера целиком: выводим только новые строки (по перекрытию с прошлой порцией). */
function appendParserActivity(activity) {
    const incoming = (activity || []).filter(line => typeof line === 'string' && line.trim());
    const previous = console_.parserLines;
    let overlap = Math.min(previous.length, incoming.length);
    while (overlap > 0 && !previous.slice(-overlap).every((line, i) => line === incoming[i])) overlap--;
    console_.parserLines = incoming;
    const fresh = incoming.slice(overlap);
    if (!previous.length && !incoming.length && !console_.waitingShown) { console_.waitingShown = true; fresh.push('Запуск парсера и загрузка источников...'); }
    fresh.forEach(log);
}

function initializeConsole() {
    const [track, follow] = [$('activity-track'), $('activity-console-follow')];
    const update = () => { console_.followsTail = track.scrollHeight - track.scrollTop - track.clientHeight <= 24; follow.hidden = console_.followsTail; };
    track.addEventListener('scroll', update, { passive: true });
    follow.addEventListener('click', () => { console_.followsTail = true; track.scrollTo({ top: track.scrollHeight, behavior: 'smooth' }); follow.hidden = true; });
    update();
}

// ---- API ----

const ACTION_LABELS = {
    telegram_publish: 'Отправка поста…', refresh_content: 'Запущен поиск контента', save_topic: 'Сохранение темы поиска', save_filters: 'Сохранение фильтров подбора',
    topic_parent: 'Сохранение общей темы', topic_reprofile: 'Пересоставление профиля темы', control_search: 'Поиск контента', control_sources: 'Обновление базы источников',
    app_stop: 'Остановка приложения', analyze_image: 'Запущен анализ изображения', suggest_sources: 'Поиск нового источника', vote: 'Сохранение оценки',
    source_vote: 'Сохранение решения по источнику', database_add: 'Добавление записи в базу', database_update: 'Обновление записи в базе', database_delete: 'Удаление записи из базы',
    database_read: 'Загрузка записей базы', database_options: 'Загрузка списка баз', database_reset: 'Очистка всех баз', discover_sources: 'Запуск автоподбора источников', debug_reset: 'Сброс демо-данных'
};

/** Идентификатор этой вкладки (новый при каждой загрузке): к нему привязаны фоновые процессы. */
export const TAB_ID = Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, '0')).join('');

export function apiUrl(action, params = {}) {
    const query = new URLSearchParams({ action, ...params });
    if (DEBUG_MODE) query.set('debug', '1');
    return `index.php?${query}`;
}

/** Запрос к API. body: объект (JSON), FormData или null (пустой POST); без body — GET. Ошибка HTTP — исключение с текстом сервера. */
export async function api(action, { body, params, signal } = {}) {
    if (ACTION_LABELS[action]) log(ACTION_LABELS[action]);
    const options = { method: body === undefined ? 'GET' : 'POST', headers: {}, signal };
    if (options.method === 'POST') {
        options.headers['X-Posta'] = '1';
        if (body instanceof FormData) options.body = body;
        else if (body !== null) { options.headers['Content-Type'] = 'application/json'; options.body = JSON.stringify(body); }
    }
    const response = await fetch(apiUrl(action, params), options);
    const data = await response.json().catch(() => null);
    (data?.ai_log || []).forEach(log);
    if (!response.ok) throw Object.assign(new Error(data?.message || `HTTP ${response.status}`), { status: response.status, data });
    if (data === null) throw new Error('Сервер вернул некорректный ответ.');
    return data;
}

// ---- Опрос парсера: часто, пока работает (размышления идут «вживую»), иначе редко ----

const parser = { timer: null, running: false, busy: false, listeners: [], statusListeners: [] };
export const onParserStateChange = listener => parser.listeners.push(listener);
/** Каждый ответ parser_status (running, phase, runtime, progress) — без отдельного опроса. */
export const onParserStatus = listener => parser.statusListeners.push(listener);

async function pollParser() {
    clearTimeout(parser.timer);
    if (parser.busy) return;
    parser.busy = true;
    let running = parser.running;
    let phase = 'ничего не делается';
    let runtime = 0;
    try {
        const data = await api('parser_status');
        running = Boolean(data.running);
        phase = data.phase || (running ? 'парсер работает' : 'ничего не делается');
        runtime = data.runtime || 0;
        if (running && !parser.running) { console_.parserLines = []; console_.waitingShown = false; }
        if (document.body.classList.contains('is-owner') && (running || data.activity?.length)) appendParserActivity(data.activity);
        parser.statusListeners.forEach(listener => listener(data));
    } catch { /* сервер временно недоступен */ }
    if (running !== parser.running) {
        parser.running = running;
        if (!running) finishLiveThinking();
        parser.listeners.forEach(listener => listener(running));
    }
    // Показываем статус парсера с временем работы если оно есть
    let statusText = running ? phase : 'ничего не делается';
    if (running && runtime > 0) {
        const runtimeText = runtime < 60 ? `${Math.floor(runtime)}с` : `${Math.floor(runtime / 60)}м ${runtime % 60}с`;
        statusText = `${phase} (${runtimeText})`;
    }
    $('activity-console-status').textContent = statusText;
    $('activity-console').classList.toggle('is-active', running);
    $('console-mini-status').textContent = statusText;   // свёрнутый журнал повторяет статус
    $('console-mini-status').title = statusText;
    $('console-mini').classList.toggle('is-active', running);
    parser.busy = false;
    parser.timer = setTimeout(pollParser, running ? 2000 : 15000);
}

/** Запускает опрос; повторный вызов опрашивает сразу. */
export function watchParser() { if (!DEBUG_MODE) pollParser(); }

// ---- Вкладки ----

const tabHandlers = {};
export const onTabOpen = (tab, handler) => (tabHandlers[tab] ||= []).push(handler);
export const isTabActive = tab => $(tab).classList.contains('active');

export function switchTab(tab) {
    const button = document.querySelector(`.tab-btn[data-tab="${tab}"]`);
    if (!button || button.hidden) return;
    log(`Открыта вкладка: ${button.textContent.trim()}`);
    document.querySelectorAll('.view-panel').forEach(panel => panel.classList.toggle('active', panel.id === tab));
    document.querySelectorAll('.tab-btn[data-tab]').forEach(b => { b.classList.toggle('active', b === button); b.setAttribute('aria-selected', String(b === button)); });
    try { sessionStorage.setItem('postaActiveViewTab', tab); } catch { /* browser storage can be disabled */ }
    tabHandlers[tab]?.forEach(handler => handler());
    applyConsoleState();
}

// Журнал — всплывающая панель поверх страницы, вёрстка от неё не зависит: одно состояние на приложение, в localStorage. По умолчанию — свёрнут.
// Кнопка #console-mini в шапке видна всегда и открывает/закрывает панель. Ошибки хранилища не мешают работе.
const CONSOLE_KEY = 'postaConsoleCollapsed';
const CONSOLE_POSITION_KEY = 'postaConsolePosition';
const consoleCollapsedPref = () => { try { return localStorage.getItem(CONSOLE_KEY) !== '0'; } catch (e) { return true; } };
let consolePosition = null;
let consoleDrag = null;

function clampConsolePosition(left, top) {
    const panel = $('activity-console');
    if (!panel) return { left, top };
    const width = panel.getBoundingClientRect().width || Math.min(420, innerWidth - 24);
    return {
        left: Math.round(Math.max(0, Math.min(left, innerWidth - width))),
        top: Math.round(Math.max(0, Math.min(top, innerHeight - 80)))
    };
}

function setConsolePosition(position, persist = false) {
    const panel = $('activity-console');
    if (!panel) return;
    consolePosition = clampConsolePosition(position.left, position.top);
    panel.classList.add('is-positioned');
    panel.style.left = `${consolePosition.left}px`;
    document.documentElement.style.setProperty('--console-top', `${consolePosition.top}px`);
    if (persist) {
        try { localStorage.setItem(CONSOLE_POSITION_KEY, JSON.stringify(consolePosition)); } catch (e) { /* позиция действует до перезагрузки */ }
    }
}

function initializeConsoleDragging() {
    const panel = $('activity-console');
    const header = panel?.querySelector('.activity-console-header');
    if (!panel || !header) return;
    try {
        const saved = JSON.parse(localStorage.getItem(CONSOLE_POSITION_KEY) || 'null');
        if (Number.isFinite(saved?.left) && Number.isFinite(saved?.top)) setConsolePosition(saved);
    } catch (e) { /* повреждённое сохранённое значение игнорируем */ }
    header.addEventListener('pointerdown', event => {
        if (event.button !== 0 || event.target.closest('button, a, input, select, textarea')) return;
        const rect = panel.getBoundingClientRect();
        consoleDrag = { id: event.pointerId, x: event.clientX, y: event.clientY, left: rect.left, top: rect.top, moved: false };
        header.setPointerCapture(event.pointerId);
    });
    header.addEventListener('pointermove', event => {
        if (!consoleDrag || event.pointerId !== consoleDrag.id) return;
        const dx = event.clientX - consoleDrag.x;
        const dy = event.clientY - consoleDrag.y;
        if (!consoleDrag.moved && Math.hypot(dx, dy) < 4) return;
        consoleDrag.moved = true;
        setConsolePosition({ left: consoleDrag.left + dx, top: consoleDrag.top + dy });
    });
    const finishDrag = event => {
        if (!consoleDrag || event.pointerId !== consoleDrag.id) return;
        if (consoleDrag.moved) setConsolePosition(consolePosition, true);
        consoleDrag = null;
    };
    header.addEventListener('pointerup', finishDrag);
    header.addEventListener('pointercancel', finishDrag);
    window.addEventListener('resize', () => { if (consolePosition) setConsolePosition(consolePosition, true); });
}

function applyConsoleState() {
    const collapsed = !document.body.classList.contains('is-owner') || consoleCollapsedPref();
    document.body.classList.toggle('console-collapsed', collapsed);
    const toggle = $('console-toggle');   // на страницах без журнала кнопки нет
    if (toggle) {
        toggle.textContent = collapsed ? '+' : '—';
        toggle.title = collapsed ? 'Развернуть журнал' : 'Свернуть журнал';
        toggle.setAttribute('aria-label', toggle.title);
        toggle.setAttribute('aria-expanded', String(!collapsed));
    }
    $('console-mini').setAttribute('aria-expanded', String(!collapsed));
    placeConsole();
    window.dispatchEvent(new Event('resize'));   // высота календаря пересчитывается под новую ширину
}

// Панель журнала — под шапкой с вкладками; при прокрутке шапка уходит, панель поднимается к краю окна.
function placeConsole() {
    if (consolePosition) return;
    const top = document.querySelector('.app-top')?.getBoundingClientRect().bottom ?? 0;
    document.documentElement.style.setProperty('--console-top', `${Math.max(12, Math.round(top) + 8)}px`);
}

function toggleConsole() {
    try { localStorage.setItem(CONSOLE_KEY, consoleCollapsedPref() ? '0' : '1'); } catch (e) { /* без хранилища состояние на сессию не сохраняется */ }
    applyConsoleState();
}

// ---- Сессия вкладки: открытие занимает её (парсер не прерывается, а продолжает работу), сигнал раз в 5 с, закрытие освобождает ----

const session = { timer: null, inactive: false };

function setInactive(value) {
    session.inactive = value;
    document.body.classList.toggle('tab-inactive', value);
    show('tab-inactive', value);
    if (value) { log('Приложение открыто в другой вкладке: поиск и обновления идут там, эта вкладка неактивна.'); clearInterval(session.timer); }
}

async function claimSession() {
    setInactive(false);
    const data = await api('tab_open', { body: { tab: TAB_ID } });
    log(data.parser === 'started' ? 'Вкладка открыта: поиск запущен.' : 'Вкладка открыта: фоновые процессы продолжают работу.');
    clearInterval(session.timer);
    session.timer = setInterval(async () => {
        try { if (!(await api('tab_heartbeat', { body: { tab: TAB_ID } })).owner) setInactive(true); } catch { /* повторим со следующим сигналом */ }
    }, 5000);
}

/** Вызывать до первого запроса пула: он может запустить парсер. Парсер вкладкой не управляется: переключение и закрытие его не останавливают. */
export async function startTabSession() {
    if (DEBUG_MODE) return;
    $('tab-inactive-reload').addEventListener('click', () => location.reload());
    addEventListener('pagehide', () => {   // keepalive: запрос дойдёт и после закрытия; не дошёл — сервер остановит сам по таймауту
        if (!session.inactive) fetch(apiUrl('tab_close'), { method: 'POST', keepalive: true, headers: { 'Content-Type': 'application/json', 'X-Posta': '1' }, body: JSON.stringify({ tab: TAB_ID }) }).catch(() => {});
        clearInterval(session.timer);
    });
    addEventListener('pageshow', event => { if (event.persisted) claimSession().catch(() => {}); });
    await claimSession().catch(error => log(`Не удалось привязать процессы к вкладке: ${error.message}`));
}

export function initializeCore() {
    initializeConsole();
    initializeConsoleDragging();
    document.querySelectorAll('.tab-btn[data-tab]').forEach(button => button.addEventListener('click', () => switchTab(button.dataset.tab)));
    $('console-toggle').addEventListener('click', toggleConsole);
    $('console-mini').addEventListener('click', toggleConsole);
    placeConsole();
    window.addEventListener('scroll', placeConsole, { passive: true });
    window.addEventListener('resize', placeConsole);
    applyConsoleState();   // состояние журнала восстанавливаем после загрузки страницы
}

// ---- Подтверждение внутри страницы: вместо браузерного confirm() (он блокирует вкладку и выглядит чужеродно) ----

/**
 * Спросить пользователя. Возвращает Promise<boolean>: true — «Да», false — отмена (кнопка, Esc, щелчок по фону).
 * options: ok — подпись кнопки подтверждения, cancel — отмены, danger — красная кнопка (удаление, необратимое).
 */
export function ask(text, { ok = 'Да', cancel = 'Отмена', danger = false, title = '' } = {}) {
    return new Promise(resolve => {
        const dialog = el('dialog', { className: 'ask-dialog' });
        let settled = false;
        const done = value => {
            if (settled) return;
            settled = true;
            if (dialog.open) dialog.close();
            dialog.remove();
            resolve(value);
        };
        const okButton = el('button', { type: 'button', className: danger ? 'ask-ok danger' : 'ask-ok', textContent: ok, onclick: () => done(true) });
        const lines = String(text).split('\n').filter(Boolean).map(line => el('p', { textContent: line }));
        dialog.append(
            ...(title ? [el('h2', { textContent: title })] : []),
            ...lines,
            el('div', { className: 'dialog-actions' },
                el('button', { type: 'button', className: 'ask-cancel', textContent: cancel, onclick: () => done(false) }), okButton));
        dialog.addEventListener('cancel', event => { event.preventDefault(); done(false); });
        dialog.addEventListener('close', () => done(false), { once: true });

        document.body.append(dialog);
        dialog.showModal();
        okButton.focus();
    });
}

/** Индекс качества источника: «Качество 63 · 👍 5 👎 2»; оценок ещё не было — нейтральные 50. */
export function qualityText(q) {
    return q ? `Качество ${Math.round(q.quality)} · 👍 ${q.likes} 🤷 ${q.maybes || 0} 👎 ${q.dislikes}` : 'оценок пока нет';
}
