import { $, api } from './core.js';

let snapshot = null;
let search = null;
let running = false;
function render() {
    const report = { snapshot, search };
    $('admin-diagnostics-report').value = JSON.stringify(report, null, 2);
    $('admin-diagnostics-copy').disabled = !snapshot && !search;
    const db = snapshot?.database;
    const inventory = snapshot?.inventory_observed;
    const workers = snapshot?.workers;
    $('admin-diagnostics-summary').textContent = snapshot ? [
        'Версия: ' + (snapshot.server_revision?.slice(0,7) || '—'),
        snapshot.direct_network ? 'Сеть: напрямую' : 'Сеть: настроенные прокси',
        'PostgreSQL: ' + (db?.status || db || '—'),
        'Публикации в индексе: ' + (inventory?.total_posts ?? '—'),
        'Обновлены за сутки: ' + (inventory?.seen_last_24h ?? '—'),
        'Автопилот: ' + (workers?.auto?.alive ? 'работает' : 'нет сигнала')
    ].join(' · ') : 'Не проверено.';
    $('admin-diagnostics-form').querySelector('button').disabled = running || !snapshot?.direct_network;
}
export async function loadDiagnostics() {
    try { snapshot = await api('admin_diagnostics'); render(); }
    catch (error) { $('admin-diagnostics-note').textContent = error.message; }
}
export function initializeDiagnostics() {
    $('admin-diagnostics-refresh').onclick = loadDiagnostics;
    $('admin-diagnostics-copy').onclick = async () => {
        try {
            await navigator.clipboard.writeText($('admin-diagnostics-report').value);
            $('admin-diagnostics-note').textContent = 'Отчёт скопирован.';
        } catch { $('admin-diagnostics-note').textContent = 'Не удалось скопировать. Выделите текст отчёта вручную.'; }
    };
    $('admin-diagnostics-form').onsubmit = async event => {
        event.preventDefault();
        if (running || !snapshot?.direct_network) return;
        running = true;
        search = null;
        render();
        $('admin-diagnostics-note').textContent = 'Проверяются публичные площадки и индекс…';
        try {
            search = await api('admin_search_diagnostics', {body: {query: $('admin-diagnostics-query').value.trim()}});
            $('admin-diagnostics-note').textContent = search.status === 'observed' ? 'Проверка завершена. Отчёт содержит фактические ответы площадок.' : 'Запрос не обработан: ' + search.status;
        } catch (error) { $('admin-diagnostics-note').textContent = error.message; }
        finally { running = false; render(); }
    };
}
