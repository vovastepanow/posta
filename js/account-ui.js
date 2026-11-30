import { $, el, pluralRu } from './core.js';

export const formatBytes = b => (b < 1024 ? `${b} Б` : b < 1048576 ? `${(b / 1024).toFixed(1)} КБ` : `${(b / 1048576).toFixed(1)} МБ`);
export const formatDate = s => (s ? new Date(s * 1000).toLocaleString('ru-RU', { day: 'numeric', month: 'long', hour: '2-digit', minute: '2-digit' }) : '—');
export const files = n => `${n} ${pluralRu(n, 'файл', 'файла', 'файлов')}`;
export const status = (id, text) => { $(id).textContent = text; };

/** Длинное значение скрыто до клика: начало…конец. */
export function revealable(value) {
    const text = String(value);
    if (text.length <= 14) return el('code', { className: 'privacy-value', textContent: text || '(пусто)' });
    const short = `${text.slice(0, 6)}…${text.slice(-4)}`;
    const b = el('button', { type: 'button', className: 'privacy-value', textContent: short, title: 'Показать целиком' });
    b.onclick = () => { const full = b.textContent === short; b.textContent = full ? text : short; b.title = full ? 'Скрыть' : 'Показать целиком'; };
    return b;
}

export const table = (headers, rows, empty) => rows.length ? el('table', { className: 'privacy-table' }, el('thead', {}, el('tr', {}, ...headers.map(h => el('th', { textContent: h })))),
    el('tbody', {}, ...rows.map(cells => el('tr', {}, ...cells.map(c => el('td', {}, c)))))) : el('p', { className: 'account-muted', textContent: empty });

/** Кнопка с занятостью на время действия; ошибка — в статус $statusId. */
export async function busy(button, statusId, action) {
    const target = $(statusId);
    if (button) button.disabled = true;
    try { return await action(); } catch (error) { if (target?.isConnected) target.textContent = error.message; } finally { if (button) button.disabled = false; }
}
