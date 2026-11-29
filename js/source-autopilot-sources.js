import { api, el } from './core.js';
import { collectSourcePages } from './source-pages.js';
import { autopilotSourceIdentity, autopilotSourceStates, autopilotSourceStateLabels, autopilotSourceReasonLabels } from './source-autopilot-model.js';

let autopilotSourceDialog = null;

function autopilotSourceCard(item) {
    const raw = String(item.source_id || '');
    const identity = autopilotSourceIdentity(raw);
    // The server resolves technical feeds to actual community/profile pages.
    // Keep source_id untouched for deduplication and autopilot decisions.
    if (item.url) {
        try {
            const page = new URL(item.url);
            if (page.protocol === 'https:' || page.protocol === 'http:') {
                identity.url = page.href;
                identity.display = page.host + (page.pathname === '/' ? '' : page.pathname);
            }
        } catch { /* Invalid URLs remain non-preferred display links. */ }
    }
    const { platform, url } = identity;
    const sourceKind = String(item.source_kind || '');
    // The top line is always the platform, never the type of resource.
    if (item.platform_label) platform.label = String(item.platform_label);
    // Use the publisher's real name, not an API host, RSS endpoint or
    // technical channel identifier. The server already provides catalog
    // and previously verified public-source titles without extra fetches.
    const displayName = String(item.name || '').trim() || identity.display;
    const icon = el('span', { className: 'autopilot-source-brand', textContent: platform.fallback });
    icon.style.backgroundColor = platform.color;
    // The source artwork is decorative and never clickable. RSS uses the
    // website's actual favicon, not a generic RSS pictogram.
    const imageURL = platform.faviconHost
        ? 'https://www.google.com/s2/favicons?domain=' + encodeURIComponent(platform.faviconHost) + '&sz=128'
        : platform.icon ? 'https://cdn.simpleicons.org/' + platform.icon + '/ffffff' : '';
    if (imageURL) {
        const artwork = el('img', { alt: '', loading: 'lazy', decoding: 'async', src: imageURL });
        artwork.addEventListener('load', () => icon.classList.add('has-artwork'));
        artwork.addEventListener('error', () => artwork.remove());
        icon.append(artwork);
    }
    const name = url ? el('a', {
        href: url, target: '_blank', rel: 'noopener noreferrer', textContent: displayName,
        title: 'Открыть источник в новой вкладке'
    }) : el('span', { textContent: displayName });
    const reason = autopilotSourceReasonLabels[item.reason] || item.reason || 'Пока не проверен';
    // Personal blog is a cross-topic source tag, not an alternative category.
    const personalBlogTag = item.personal_blog === 'yes' && sourceKind !== 'category' && sourceKind !== 'community'
        ? '#личный_блог' : '';
    const formatNote = item.personal_blog === 'unknown' && !sourceKind ? 'Формат автора не определён' : '';
    const checked = item.checked_at ? new Date(item.checked_at * 1000).toLocaleString('ru-RU') : 'ещё не проверялся';
    const next = item.next_check_at ? new Date(item.next_check_at * 1000).toLocaleString('ru-RU') : '';
    return el('article', { className: 'autopilot-source-card' },
        icon,
        el('div', { className: 'autopilot-source-card-body' },
            el('div', { className: 'autopilot-source-card-top' },
                el('span', { className: 'autopilot-source-platform', textContent: platform.label }),
                el('span', { className: 'autopilot-source-state', textContent: autopilotSourceStateLabels[item.state] || item.state || 'Источник' })),
            el('div', { className: 'autopilot-source-card-name' }, name),
            el('div', { className: 'autopilot-source-card-reason', textContent: [reason, personalBlogTag, formatNote].filter(Boolean).join(' · ') }),
            el('div', { className: 'autopilot-source-card-meta' },
                el('span', { textContent: 'Последняя проверка: ' + checked }),
                ...(next ? [el('span', { textContent: 'Следующая: ' + next })] : []))
        ),
        url ? el('a', { className: 'autopilot-source-external', href: url, target: '_blank',
            rel: 'noopener noreferrer', 'aria-label': 'Открыть источник', textContent: '↗' }) : ''
    );
}
export function openAutopilotSourceDialog(topic, state, count) {
    if (topic.mode === 'off') return;
    if (autopilotSourceDialog?.dialog.open) {
        if (autopilotSourceDialog.topic === topic.topic && autopilotSourceDialog.state === state && autopilotSourceDialog.mode === topic.mode) {
            autopilotSourceDialog.dialog.focus();
            return;
        }
        autopilotSourceDialog.dialog.close();
    }
    const dialog = el('dialog', { className: 'autopilot-sources-modal' });
    const heading = el('h3', { textContent: autopilotSourceStates[state] || state });
    const subtitle = el('p', { className: 'autopilot-source-subtitle',
        textContent: topic.topic + ' · ' + Number(count || 0).toLocaleString('ru-RU') + ' источников' });
    const close = el('button', { type: 'button', className: 'autopilot-sources-close', textContent: '×', 'aria-label': 'Закрыть' });
    const list = el('div', { className: 'autopilot-source-grid' });
    const hint = el('p', { className: 'autopilot-source-hint',
        textContent: 'Источники могут переходить между этапами во время проверки. Уже загруженные карточки остаются на экране.' });
    const reload = el('button', { type: 'button', className: 'secondary-button', textContent: 'Обновить список' });
    const status = el('span', { className: 'autopilot-source-progress' });
    dialog.append(
        el('div', { className: 'autopilot-sources-header' },
            el('div', {}, heading, subtitle), close),
        hint, list,
        el('div', { className: 'autopilot-sources-footer' }, reload, status));
    document.body.append(dialog);
    const context = { dialog, topic: topic.topic, state, mode: topic.mode };
    autopilotSourceDialog = context;
    let version = 0;
    let controller;
    let cards = new Map();

    function renderSources(sources) {
        const next = new Map();
        for (const item of sources) {
            // Audit evidence can be large; only fields that affect the
            // displayed card participate in the presentation signature.
            const signature = JSON.stringify([
                item.source_id, item.url, item.name, item.platform_label,
                item.source_kind, item.state, item.reason, item.personal_blog,
                item.checked_at, item.next_check_at,
            ]);
            const old = cards.get(item.source_id);
            next.set(item.source_id, old?.signature === signature ? old :
                {signature, node: autopilotSourceCard(item)});
        }
        const nodes = [...next.values()].map(entry => entry.node);
        const unchanged = list.children.length === nodes.length &&
            nodes.every((node, i) => list.children[i] === node);
        if (!unchanged) list.replaceChildren(...nodes);
        cards = next;
    }
    const loadAllSources = async () => {
        const current = ++version;
        controller?.abort();
        controller = new AbortController();
        const signal = controller.signal;
        reload.disabled = true;
        status.textContent = 'Загрузка…';
        // Keep the current cards visible during refresh, including on errors.
        if (!list.children.length) list.append(el('p', { className: 'autopilot-source-empty', textContent: 'Загружаю источники…' }));
        try {
            const { sources, snapshotAvailable } = await collectSourcePages(
                after => api('source_autopilot_sources', {
                    params: { topic: topic.topic, mode: topic.mode, state, after, limit: 500 },
                    signal
                }), { state, signal });
            if (current !== version || !dialog.open) return;
            if (!snapshotAvailable || !sources.length) {
                cards.clear();
                list.replaceChildren(el('p', { className: 'autopilot-source-empty',
                    textContent: !snapshotAvailable
                        ? 'Список последнего поиска появится после следующего прохода: раньше сохранялось только количество.'
                        : 'В этой секции сейчас нет источников.' }));
            } else {
                renderSources(sources);
            }
            status.textContent = 'Всего показано: ' + sources.length.toLocaleString('ru-RU');
        } catch (error) {
            if (current !== version || !dialog.open) return;
            status.textContent = 'Ошибка загрузки';
            if (!list.querySelector('.autopilot-source-card')) {
                list.replaceChildren(el('p', { className: 'autopilot-source-empty', textContent: 'Не удалось загрузить: ' + error.message }));
            }
        } finally {
            if (current === version) reload.disabled = false;
        }
    };
    const dismiss = () => {
        version++;
        controller?.abort();
        if (autopilotSourceDialog === context) autopilotSourceDialog = null;
        dialog.remove();
    };
    close.addEventListener('click', () => dialog.close());
    // Native dialog sends backdrop pointer events to the dialog itself.
    // Clicks in its padding or a drag starting inside must not dismiss it.
    const outside = event => {
        if (event.target !== dialog) return false;
        const bounds = dialog.getBoundingClientRect();
        return event.clientX < bounds.left || event.clientX > bounds.right ||
            event.clientY < bounds.top || event.clientY > bounds.bottom;
    };
    let backdropDown = false;
    dialog.addEventListener('pointerdown', event => { backdropDown = outside(event); });
    dialog.addEventListener('click', event => {
        if (backdropDown && outside(event)) dialog.close();
        backdropDown = false;
    });
    dialog.addEventListener('close', dismiss, { once: true });
    reload.addEventListener('click', loadAllSources);
    close.setAttribute('aria-label', 'Закрыть окно источников');
    dialog.setAttribute('aria-label', 'Источники: ' + (autopilotSourceStates[state] || state));
    dialog.showModal();
    loadAllSources();
}
