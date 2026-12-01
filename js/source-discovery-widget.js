import { $, api, currentTopic, el, onTabOpen, onTopicChange, switchTab } from './core.js';
import { sourceDiscoveryView } from './source-discovery-model.js';

const count = n => Number.isFinite(n) ? Math.max(0, n).toLocaleString('ru-RU') : '—';
const time = stamp => new Date(stamp * 1000).toLocaleString('ru-RU', {day:'numeric', month:'short', hour:'2-digit', minute:'2-digit'});
let timer, controller, revision = 0;

export function renderSourceDiscovery(view) {
    const root = $('source-discovery-widget');
    root.dataset.tone = view.tone;
    $('source-discovery-topic').textContent = view.topic;
    $('source-discovery-badge').textContent = view.badge;
    $('source-discovery-title').textContent = view.title;
    $('source-discovery-detail').textContent = view.detail;
    const stages = $('source-discovery-stages');
    stages.hidden = view.tone !== 'running';
    for (const [index, node] of [...stages.children].entries()) {
        node.classList.toggle('is-current', index === view.phase);
        if (index === view.phase) node.setAttribute('aria-current', 'step');
        else node.removeAttribute('aria-current');
    }
    const stats = $('source-discovery-counts');
    stats.hidden = !view.counts;
    stats.replaceChildren(...(view.counts || []).map((value, index) => el('div', {},
        el('dt', {textContent:['Проверены','Испытание','В очереди'][index], title:['Подтверждённые источники','Источники на испытании','Источники, ожидающие проверки'][index]}), el('dd', {textContent:count(value)}))));
    const supply = $('source-discovery-supply');
    supply.hidden = !view.supply || view.supply.target <= 0;
    if (view.supply) {
        $('source-discovery-stock').textContent = `${count(view.supply.available)} / ${count(view.supply.target)}`;
        const progress = $('source-discovery-progress');
        progress.max = view.supply.target || 1;
        progress.value = Math.min(view.supply.available, view.supply.target);
    }
    const footer = $('source-discovery-note');
    footer.replaceChildren();
    if (view.result) footer.append(el('span', {textContent: 'Последний поиск: найдено ' + count(view.result.found)}), el('time', {dateTime:new Date(view.result.at * 1000).toISOString(),textContent:time(view.result.at)}));
    if (view.next) footer.append(el('span', {className:'source-discovery-next',textContent:view.next.label + (view.next.at ? ': ' + time(view.next.at) : '')}));
    footer.hidden = !footer.childNodes.length;
}

function visible() { return !document.hidden && !$('live-panel').hidden && !$('source-tab').classList.contains('active'); }
function selectedTopic() { return currentTopic().topic; }

export async function refreshSourceDiscovery() {
    clearTimeout(timer);
    controller?.abort();
    const generation = ++revision;
    if (!visible()) return;
    const topic = selectedTopic();
    const request = new AbortController();
    controller = request;
    let delay = 20000;
    try {
        const data = await api('source_autopilot_status', {signal:request.signal});
        if (generation !== revision || topic !== selectedTopic()) return;
        const view = sourceDiscoveryView(data, topic);
        renderSourceDiscovery(view);
        if (view.tone === 'running') delay = 5000;
    } catch (error) {
        if (request.signal.aborted || generation !== revision) return;
        renderSourceDiscovery({topic:topic || 'Тема не выбрана',tone:'warning',badge:'Нет связи',title:'Статус недоступен',detail:error.status === 401 ? 'Войдите, чтобы увидеть состояние подбора.' : 'Не удалось обновить данные. Попробуем ещё раз.'});
    } finally {
        if (generation === revision) { controller = null; timer = setTimeout(refreshSourceDiscovery, delay); }
    }
}

export function initializeSourceDiscovery() {
    if (!document.body.classList.contains('is-owner')) return;
    $('source-discovery-open').addEventListener('click', () => switchTab('source-tab'));
    onTopicChange(() => {
        renderSourceDiscovery({topic:selectedTopic() || 'Тема не выбрана',tone:'idle',badge:'Обновление',title:'Загружаем состояние',detail:'Проверяем подбор для выбранной темы.'});
        refreshSourceDiscovery();
    });
    document.querySelectorAll('.tab-btn[data-tab]').forEach(button => onTabOpen(button.dataset.tab, refreshSourceDiscovery));
    document.addEventListener('visibilitychange', refreshSourceDiscovery);
    // Settings changes immediately update the widget and invalidate older polls.
    document.addEventListener('posta:source-autopilot-updated', event => {
        ++revision; controller?.abort(); clearTimeout(timer);
        renderSourceDiscovery(sourceDiscoveryView(event.detail, selectedTopic()));
        timer = setTimeout(refreshSourceDiscovery, 20000);
    });
    refreshSourceDiscovery();
}
