import { $, el } from './core.js';
import { formatBytes, formatDate, files, revealable, table } from './account-ui.js';

// ---- Мои данные и куки ----

// A cookie set by an older client can contain malformed percent escapes.
// Keep the original value visible instead of breaking the entire account page.
export function parseVisibleCookies(raw) {
    const decode = value => { try { return decodeURIComponent(value); } catch { return value; } };
    return Object.fromEntries(raw.split(';').map(part => part.trim()).filter(Boolean).flatMap(part => {
        const separator = part.indexOf('=');
        return separator < 0 ? [] : [[decode(part.slice(0, separator)), decode(part.slice(separator + 1))]];
    }));
}

export function renderPrivacy(info) {
    let visible = {};
    try { visible = parseVisibleCookies(document.cookie); } catch { /* cookies disabled */ }
    const cookies = info.cookies.map(c => [el('code', { textContent: c.name }), c.http_only ? el('span', { className: 'account-muted', textContent: 'Скрыто: HttpOnly' }) : Object.hasOwn(visible, c.name) ? revealable(visible[c.name]) : 'Недоступно скриптам', c.lifetime,
        c.http_only ? el('span', { className: 'privacy-badge', textContent: 'HttpOnly', title: 'Скрипты страницы её не видят — только сервер' }) : Object.hasOwn(visible, c.name) ? 'видна скриптам' : 'недоступна скриптам', c.purpose]);
    for (const [name, value] of Object.entries(visible)) if (!info.cookies.some(c => c.name === name)) cookies.push([el('code', { textContent: name }), revealable(value), '—', 'видна скриптам', 'Есть в браузере, но сервер её не получает.']);
    $('privacy-cookies').replaceChildren(table(['Кука', 'Значение', 'Срок', 'Доступ', 'Зачем'], cookies, 'Браузер не отправляет этому сайту ни одной куки.'));
    renderStorage();
    const total = info.files.reduce((a, f) => a + f.size, 0);
    $('privacy-server-note').textContent = `Пул, история оценок, тема, соцсети и баланс хранятся в базе сайта (их видно в «Базах данных»). Папка профиля — только временные файлы парсера: ${files(info.files.length)}, ${formatBytes(total)}.`
        + (info.session_keys.length ? ` В сессии PHP: ${info.session_keys.join(', ')}.` : ' Сессии PHP нет.') + ' Общие для всех данные (каталог источников, кэш картинок и анализов) к профилю не привязаны.';
    $('privacy-files').replaceChildren(table(['Файл', 'Размер', 'Изменён', 'Что внутри'], info.files.map(f => [el('code', { textContent: f.name }), formatBytes(f.size), formatDate(f.modified), f.about]), 'Файлов нет.'));
}

function renderStorage() {
    const rows = [];
    for (const label of ['localStorage', 'sessionStorage']) {
        // Access to the storage property itself can throw a SecurityError.
        try {
            const storage = window[label];
            for (const key of Object.keys(storage)) {
                const value = storage.getItem(key) ?? '';
                rows.push([label, el('code', { textContent: key }), revealable(value), formatBytes(new Blob([value]).size),
                    el('button', { type: 'button', className: 'account-secondary', textContent: 'Удалить', onclick: () => {
                        try { storage.removeItem(key); renderStorage(); } catch { /* access was revoked */ }
                    } })]);
            }
        } catch { /* storage disabled by browser settings */ }
    }
    $('privacy-storage').replaceChildren(table(['Где', 'Ключ', 'Значение', 'Размер', ''], rows, 'Пусто: сайт ничего не хранит в localStorage и sessionStorage.'));
}
