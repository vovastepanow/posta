import { renderContentPipeline as renderPipe } from './content-pipeline-widget.js';
// Главная страница: контент, источники и состояние подбора.
// Данные — тот же API, что у приложения.
import { initializeSourceDiscovery } from './source-discovery-widget.js';
import { loadProfileSummary, showPlan, showProfile } from './profile.js';
import { $, api, cleanCaption, el, formatAgo, log, onTabOpen, onTopicChange, safeSourcePostUrl, switchTab } from './core.js';
import { bindFutureDraftButton, applyRocketCheck, composePostFromItem, toggleFutureDraft } from './content.js';
import { fromRecord } from './post-adapters.js';
import { buildHomeFeed, describeFeedItem, reuseFeedItems } from './home-feed-model.js';
import { closePostView, openPostView } from './post-view.js';
import { pickDateTime } from './date-picker.js';

const state = { items: [], index: buildHomeFeed([]), filter: 'all', sort: 'new', q: '' };
const homeCards = new Map();

const firstLine = i => cleanCaption(i.text).split('\n')[0].replace(/#\S+/g, '').trim().slice(0, 90);

const videoObserver = 'IntersectionObserver' in window ? new IntersectionObserver(entries => {
    for (const entry of entries) {
        const video = entry.target;
        if (video.isConnected && entry.isIntersecting && !document.hidden) {
            if (!video.getAttribute('src')) video.src = video.dataset.src;
            video.play().catch(() => {});
        } else video.pause();
    }
}, { rootMargin: '150px' }) : null;
document.addEventListener('visibilitychange', () => {
    if (!videoObserver) return;
    const videos = document.querySelectorAll('#grid video, #rejected-grid video');
    if (document.hidden) videos.forEach(video => video.pause());
    else videos.forEach(video => { videoObserver.unobserve(video); videoObserver.observe(video); });
});

// Unobserve and release decoders only when a card actually leaves a grid.
function releaseCardMedia(node) {
    for (const video of node.querySelectorAll('video')) {
        videoObserver?.unobserve(video);
        video.pause();
        video.removeAttribute('src');
        video.load();
    }
}

function observeCardMedia(node) {
    if (videoObserver) node.querySelectorAll('video').forEach(video => videoObserver.observe(video));
}

function replaceGrid(grid, ...children) {
    releaseCardMedia(grid);
    grid.replaceChildren(...children);
    observeCardMedia(grid);
}

function reconcileFeed(rows) {
    const grid = $('grid');
    const keep = new Set(rows.map(row => row.item));
    for (const [item, node] of homeCards) {
        if (keep.has(item) && node.parentNode === grid) continue;
        releaseCardMedia(node);
        node.remove();
        homeCards.delete(item);
    }
    const nodes = rows.map(row => {
        let node = homeCards.get(row.item);
        if (!node) {
            node = card(row.item, null, row);
            homeCards.set(row.item, node);
        }
        return node;
    });
    if (!nodes.length) {
        grid.replaceChildren(el('p', { className: 'muted', textContent: 'Здесь пока пусто: лайкните посты в «Предложке» — они появятся здесь.' }));
        return;
    }
    const expected = new Set(nodes);
    for (const node of [...grid.children]) if (!expected.has(node)) node.remove();
    let next = grid.firstChild;
    for (const node of nodes) {
        if (node === next) next = next.nextSibling;
        else {
            const fresh = node.parentNode !== grid;
            grid.insertBefore(node, next);
            if (fresh) observeCardMedia(node);
        }
    }
}

function makeVideo(src, poster) {
    const video = el('video', { poster: poster || '', muted: true, loop: true, playsInline: true, preload: 'none' });
    if (!videoObserver) { video.src = src; video.autoplay = true; }
    else video.dataset.src = src;
    return video;
}

function card(i, rejection = null, row = describeFeedItem(i)) {
    const { files, video, platform } = row;
    const first = files[0];
    const media = first?.video ? makeVideo(first.video, first.image) : first?.image ? el('img', { src: first.image, alt: '', loading: 'lazy' }) : el('div', { className: 'text-only', textContent: (i.text || '').slice(0, 220) });
    const sourceUrl = safeSourcePostUrl(i);
    const ago = i.timestamp ? formatAgo(i.timestamp) : '';
    const title = firstLine(i);
    const rocket = el('button', { type: 'button', className: 'home-card-action', textContent: '🚀', ariaLabel: 'Подготовить пост', onclick: async e => {
        e.stopPropagation();
        try { await composePostFromItem(i, { onDone: () => loadContent().catch(() => {}) }); } catch (error) { log(`Не удалось открыть редактор: ${error.message}`); }
    } });
    applyRocketCheck(rocket, i.post_check, 'Подготовить пост');
    const add = bindFutureDraftButton(el('button', { type: 'button', className: 'home-card-action', textContent: '+🚀', ariaLabel: 'Добавить в будущий пост' }), () => i);
    const remove = el('button', { type: 'button', className: 'home-card-action', textContent: '✕', ariaLabel: 'Убрать из отобранных', title: 'Убрать из отобранных (оценка останется в истории)', onclick: async e => {
        e.stopPropagation();
        remove.disabled = true;
        try { await api('proposal_hide', { body: { image: i.item_key || i.image } }); await loadContent(); } catch (error) { remove.disabled = false; log(`Не удалось убрать пост: ${error.message}`); }
    } });
    return el('article', { className: 'tile', tabIndex: 0, role: 'button', ariaLabel: `Открыть пост: ${title}`, onclick: e => { if (!e.target.closest('a, img, button')) { e.stopPropagation(); openPreview(i); } }, onkeydown: e => { if ((e.key === 'Enter' || e.key === ' ') && e.target === e.currentTarget) { e.preventDefault(); openPreview(i); } } },
        el('div', { className: 'tile-media' }, media,
            video ? el('span', { className: 'tile-video-mark', ariaLabel: 'Есть видео', textContent: '▶' }) : null,
            files.length > 1 ? el('span', { className: 'tile-media-count', ariaLabel: `Медиафайлов: ${files.length}`, textContent: `▣ ${files.length}` }) : null),
        el('div', { className: 'tile-body' },
            el('b', { textContent: title }),
            el('small', { textContent: [platform, ago].filter(Boolean).join(' · ') }),
            rejection ? el('p', { className: 'rejected-reason', textContent: `Причина: ${rejection.reason || (rejection.stage === 'prescreen' ? 'Вероятный мусор' : 'Не прошёл оценку')}` }) : null,
            rejection ? el('small', { className: 'rejected-stage', textContent: [({ filter: 'Фильтры', prescreen: 'Быстрая оценка' })[rejection.stage] || 'Глубокая оценка', rejection.score != null ? `${rejection.score}%` : '', rejection.at ? formatAgo(rejection.at) : ''].filter(Boolean).join(' · ') }) : null,
            sourceUrl ? el('a', { href: sourceUrl, target: '_blank', rel: 'noopener', textContent: '↗', title: 'Открыть у источника' }) : null,
            el('div', { className: 'home-card-actions' }, rocket, add, rejection ? null : remove)));
}

// The same post viewer is used by the calendar, sources and home.
function openPreview(item) {
    const post = fromRecord(item);
    const openEditor = async scheduled => {
        let scheduledTs = 0;
        if (scheduled) {
            closePostView();
            const date = await pickDateTime({});
            if (!date) return openPreview(item);
            scheduledTs = Math.floor(date.getTime() / 1000);
        } else closePostView();
        try {
            await composePostFromItem(item, { scheduledTs, onDone: () => loadContent().catch(() => {}) });
        } catch (error) {
            log('Не удалось открыть редактор: ' + error.message);
            openPreview(item);
        }
    };
    openPostView([post], 0, {
        title: 'Просмотр поста',
        actions: () => [
            { label: 'Подготовить пост', icon: '🚀', primary: true, setup: button => applyRocketCheck(button, item.post_check, 'Подготовить пост'), run: () => openEditor(false) },
            { label: 'Добавить в будущий пост', setup: button => bindFutureDraftButton(button, () => item, { click: false }), run: () => toggleFutureDraft(item) },
            { label: 'Запланировать', icon: '🕒', run: () => openEditor(true) },
        ],
    });
}

// ---- Сводка подбора ----
const live = { timer: 0, controller: null, gen: 0, feedSignature: null };
let feedPreviewController = null;

// строка «Только что отобрано» в правой панели: миниатюра, первая строка текста, источник · балл
function feedItem(i) {
    const open = async e => {
        e.stopPropagation();
        e.preventDefault();
        const key = i.item_key || i.key;
        if (!key) return log('Запись недоступна. Обновите подборку.');
        feedPreviewController?.abort();
        const controller = new AbortController();
        feedPreviewController = controller;
        try {
            // The live feed is deliberately a compact preview. Never pass it
            // to publishing: it omits album members and completeness flags.
            const item = await api('get_current_item', { params: { item_key: key }, signal: controller.signal });
            if (controller.signal.aborted) return;
            if (item.status === 'empty' || item.status === 'loading' || item.item_key !== key)
                throw new Error('Запись больше не доступна. Обновите подборку.');
            openPreview(item);
        } catch (error) {
            if (!controller.signal.aborted) log('Не удалось открыть публикацию: ' + error.message);
        } finally {
            if (feedPreviewController === controller) feedPreviewController = null;
        }
    };
    return el('li', { tabIndex: 0, title: firstLine(i), onclick: open, onkeydown: e => { if (e.key === 'Enter') open(e); } },
        el('span', { className: 'th' }, i.display_image ? el('img', { src: i.display_image, alt: '', loading: 'lazy' }) : null),
        el('span', {}, el('span', { className: 'fline', textContent: firstLine(i) }),
            el('small', { textContent: `${String(i.source || '').split(' | ').pop()}${i.relevance ? ` · ★${i.relevance}` : ''}` })));
}

// История загружается при открытии страницы и смене темы.
let rejectedRequest = 0;
let rejectedSignature = null;
async function loadRejected({ silent = false } = {}) {
    const request = ++rejectedRequest;
    const grid = $('rejected-grid');
    if (!silent) {
        rejectedSignature = null;
        replaceGrid(grid, el('p', { className: 'muted', textContent: 'Загрузка…' }));
    }
    try {
        const data = await api('studio_rejected');
        if (request !== rejectedRequest) return;
        const records = data.items || [];
        const signature = JSON.stringify(records);
        if (signature === rejectedSignature) return;
        rejectedSignature = signature;
        replaceGrid(grid, ...(records.length ? records.map(record => card(record.item || {}, record)) : [el('p', { className: 'muted', textContent: 'Пока нет сохранённых отклонений. Они появятся после следующих проходов.' })]));
    } catch (error) {
        if (request === rejectedRequest && !silent) replaceGrid(grid, el('p', { className: 'muted', textContent: `Не удалось загрузить: ${error.message}` }));
    }
}
$('show-rejected').addEventListener('click', () => switchTab('rejected-tab'));

async function loadLive() {
    const gen = ++live.gen;
    clearTimeout(live.timer);
    live.controller?.abort();
    const controller = new AbortController();
    live.controller = controller;
    let r;
    try { r = await api('studio_live', { signal: controller.signal }); } catch (error) {
        if (gen !== live.gen || controller.signal.aborted) return;
        renderPipe({unavailable:true});
        live.feedSignature = null;
        $('feed').replaceChildren(el('li', { className: 'muted', textContent: error.status === 401 ? 'Войдите, чтобы увидеть материалы.' : 'Не удалось загрузить материалы.' }));
        if (gen === live.gen && error.status !== 401) live.timer = setTimeout(loadLive, 15000);
        return;
    } finally {
        if (live.controller === controller) live.controller = null;
    }
    if (gen !== live.gen) return;
    if ($('rejected-tab').classList.contains('active')) loadRejected({ silent: true });
    try { renderLive(r); }
    catch (e) { console.error('studio_live:', e); }   // ошибка отрисовки не должна останавливать опрос
    finally { if (gen === live.gen) live.timer = setTimeout(loadLive, r.running ? 4000 : 15000); }
}

function renderLive(r) {
    const items = (r.items || []).slice(0, 5);

    const poolCount = Number.isFinite(Number(r.pool)) ? Math.max(0, Math.trunc(Number(r.pool))) : 0;
    $('nav-pool').textContent = poolCount ? poolCount.toLocaleString('ru-RU') : '';
    $('home-pool-count').textContent = poolCount ? `· ${poolCount.toLocaleString('ru-RU')}` : '';

    if (!document.body.classList.contains('is-owner')) return;
    renderPipe(r);
    const signature = JSON.stringify([r.topic, items]);
    if (signature !== live.feedSignature) {
        $('feed').replaceChildren(...(items.length ? items.map(feedItem)
            : [el('li', { className: 'muted', textContent: 'Пока ничего: подборка пуста.' })]));
        live.feedSignature = signature;
    }
}

function renderFilters() {
    const filters = state.index.filters;
    const signature = JSON.stringify(filters);
    if (signature !== renderFilters.signature) {
        $('chips').replaceChildren(...filters.map(({ id, label, count }) => {
            const button = el('button', { type: 'button', onclick: () => { state.filter = id; render(); } }, label, el('em', { textContent: String(count) }));
            button.dataset.filter = id;
            return button;
        }));
        renderFilters.signature = signature;
    }
    for (const button of $('chips').children) {
        button.classList.toggle('is-active', button.dataset.filter === state.filter);
    }
}

function render() {
    reconcileFeed(state.index.visible(state.filter, state.sort, state.q));
    renderFilters();
}

async function loadContent() {
    const request = ++loadContent.request;
    try {
        const [proposals, info] = await Promise.all([api('proposals'), loadProfileSummary()]);
        if (request !== loadContent.request) return;
        state.items = reuseFeedItems(state.items, proposals.items || []);
        state.index = buildHomeFeed(state.items);
        showProfile(info);
        render();
    } catch (error) {
        if (request === loadContent.request) throw error;
    }
}

loadContent.request = 0;

function init() {
    $('sort').onchange = e => { state.sort = e.target.value; render(); };
    $('search').oninput = e => { state.q = e.target.value; render(); };
    document.addEventListener('keydown', e => { if (e.key === '/' && document.activeElement !== $('search')) { e.preventDefault(); $('search').focus(); } });
    const fail = e => { homeCards.clear(); replaceGrid($('grid'), el('p', { className: 'muted', textContent: e.status === 401 ? 'Войдите в приложение, чтобы увидеть материалы.' : `Ошибка: ${e.message}` })); };
    loadContent().catch(fail);
    const panel = $('live-panel');
    const placePanel = tab => {
        const excluded = !document.body.classList.contains('is-owner') || tab === 'tree-tab' || tab === 'calendar-tab';
        panel.hidden = excluded;
        $('shared-layout').classList.toggle('has-shared-panel', !excluded);
    };
    document.querySelectorAll('.tab-btn[data-tab]').forEach(button => onTabOpen(button.dataset.tab, () => placePanel(button.dataset.tab)));
    placePanel(document.querySelector('.view-panel.active')?.id || 'home-tab');
    onTabOpen('home-tab', () => loadContent().catch(fail));
    onTabOpen('rejected-tab', () => loadRejected());
    if ($('rejected-tab').classList.contains('active')) loadRejected();
    onTopicChange(() => { if(document.body.classList.contains('is-owner'))renderPipe({loading:true}); feedPreviewController?.abort(); loadContent().catch(fail); loadLive(); if ($('rejected-tab').classList.contains('active')) loadRejected(); });
    document.addEventListener('posta:pool-updated', loadLive);
    if (document.body.classList.contains('is-owner')) renderPipe({loading:true});
    initializeSourceDiscovery();
    loadLive();
    window.addEventListener('parser-stopped', loadLive);
    api('billing_info').then(showPlan).catch(() => {});
}

init();
