// admin-settings.js — разделы админки «Модели» (поставщик и модель по ролям, бюджет) и «Поведение» (параметры для всех пользователей).
import { $, api, el, log } from './core.js';
import { adminSections } from './account.js';

const money = n => `$${Number(n || 0).toFixed(n >= 1 ? 2 : 4)}`;

// ---- Модели ----

let llm = null;

function modelOptions(provider) {
    if (provider === 'ollama') return (llm.ollama_models || []).map(m => [m, m]);
    if (provider === 'openrouter') {
        const free = $('admin-llm-free-only').checked;
        return (llm.openrouter_models || []).filter(m => !free || m.id.endsWith(':free'))
            .map(m => [m.id, `${m.id}${m.vision ? ' 👁' : ''}${m.id.endsWith(':free') ? '' : ` · ${money(m.prompt_price * 1e6)}/${money(m.completion_price * 1e6)} за 1M`}`]);
    }
    return [];
}

/** Поставщик + модель одной цели (основная или резерв). */
function targetPicker(target, onChange) {
    const provider = el('select', { className: 'llm-provider' },
        ...[['off', 'выключено'], ['ollama', 'Ollama (свой компьютер)'], ['openrouter', 'OpenRouter']].map(([v, t]) => el('option', { value: v, textContent: t })));
    const model = el('select', { className: 'llm-model' });
    const fill = () => {
        const opts = modelOptions(provider.value);
        const current = target.model || '';
        if (current && !opts.some(([v]) => v === current)) opts.unshift([current, `${current} (нет в списке)`]);
        model.replaceChildren(...opts.map(([v, t]) => el('option', { value: v, textContent: t })));
        model.value = current;
        model.hidden = provider.value === 'off';
    };
    provider.value = target.provider || 'off';
    if (!llm.openrouter_key) provider.querySelector('[value="openrouter"]').disabled = true;
    provider.onchange = () => { target.provider = provider.value; target.model = ''; fill(); target.model = model.value; onChange(); };
    model.onchange = () => { target.model = model.value; onChange(); };
    fill();
    return el('span', { className: 'llm-target' }, provider, model);
}

function renderLLM(data) {
    llm = data;
    const s = data.settings;
    $('admin-llm-presets').replaceChildren(...data.presets.map(p => el('button', {
        type: 'button', className: s.preset === p.id ? 'primary-button' : 'secondary-button', textContent: p.title, title: p.note,
        onclick: () => saveLLM({ preset: p.id }, `Набор моделей: ${p.title}.`),
    })));
    $('admin-llm-preset-note').textContent = (data.presets.find(p => p.id === s.preset)?.note) || 'Свой набор моделей.';
    const credits = data.openrouter_credits ? ` · баланс OpenRouter: ${money(data.openrouter_credits.total - data.openrouter_credits.used)}` : '';
    $('admin-llm-state').textContent = data.openrouter_key
        ? `Сегодня потрачено ${money(data.spent_today)} из ${money(s.daily_budget_usd)} · бесплатных запросов Posta (примерно): ${data.free_used}${credits}`
        : 'Ключ OpenRouter не задан на сервере (OPENROUTER_API_KEY в posta.env): доступна только Ollama.';
    if (data.ollama_error) $('admin-llm-state').textContent += ` · ${data.ollama_error}`;
    $('admin-llm-paid-posts').checked = !!s.paid_post_analysis;
    $('admin-llm-budget').value = s.daily_budget_usd;
    $('admin-llm-free-limit').value = s.free_daily_limit;
    $('admin-llm-fast-only').checked = !!s.fast_only;
    const rows = data.roles.map(r => {
        const rc = s.roles[r.role];
        const threshold = r.role === 'analysis'
            ? el('label', { className: 'llm-threshold' }, 'порог «по теме» ', el('input', { type: 'number', min: 0, max: 100, value: rc.threshold || 0, onchange: e => { rc.threshold = Number(e.target.value); } }))
            : '';
        return el('div', { className: 'llm-role' }, el('b', { textContent: r.title }),
            el('div', {}, el('span', { className: 'account-muted', textContent: 'основная ' }), targetPicker(rc.primary, () => {})),
            el('div', {}, el('span', { className: 'account-muted', textContent: 'резерв ' }), targetPicker(rc.fallback, () => {})), threshold);
    });
    $('admin-llm-roles').replaceChildren(...rows);
}

const loadLLM = () => api('admin_llm').then(renderLLM).catch(e => { $('admin-llm-state').textContent = `Ошибка: ${e.message}`; });

async function saveLLM(body, message) {
    try { renderLLM(await api('admin_llm_save', { body })); $('admin-llm-note').textContent = message; log(message); }
    catch (e) { $('admin-llm-note').textContent = `Ошибка: ${e.message}`; }
}

function saveCustom() {
    const s = llm.settings;
    s.paid_post_analysis = $('admin-llm-paid-posts').checked;
    s.daily_budget_usd = Number($('admin-llm-budget').value) || 0;
    s.free_daily_limit = Number($('admin-llm-free-limit').value) || 0;
    s.fast_only = $('admin-llm-fast-only').checked;
    saveLLM({ settings: s }, 'Модели сохранены.');
}

// ---- Поведение ----

let tunables = [];

function tunableInput(t) {
    const input = t.kind === 'bool' ? el('input', { type: 'checkbox', checked: !!t.value })
        : t.kind === 'text' ? el('input', { type: 'text', value: t.value ?? '' })
        : el('input', { type: 'number', value: t.value, min: t.min, max: t.max, step: t.kind === 'float' ? 'any' : 1 });
    input.dataset.key = t.key;
    return input;
}

function renderTunables(list) {
    tunables = list;
    const groups = {};
    for (const t of list) (groups[t.group] ||= []).push(t);
    $('admin-tunables').replaceChildren(...Object.entries(groups).map(([group, items]) => el('fieldset', { className: 'tunable-group' },
        el('legend', { textContent: group }),
        ...items.map(t => el('label', { className: `tunable${t.changed ? ' is-changed' : ''}` },
            el('span', { className: 'tunable-title', textContent: t.title + (t.unit ? `, ${t.unit}` : '') }),
            tunableInput(t),
            el('small', { className: 'account-muted', textContent: [t.help, t.changed ? `по умолчанию: ${t.default === true ? 'да' : t.default === false ? 'нет' : t.default}` : ''].filter(Boolean).join(' · ') }),
            t.changed ? el('button', { type: 'button', className: 'link-button', textContent: 'сбросить', onclick: e => { e.preventDefault(); saveTunables({ [t.key]: null }, `«${t.title}»: по умолчанию.`); } }) : '')))));
}

const loadTunables = () => api('admin_tunables').then(d => renderTunables(d.tunables)).catch(e => { $('admin-tunables-note').textContent = `Ошибка: ${e.message}`; });

async function saveTunables(values, message) {
    try { const d = await api('admin_tunables_save', { body: { values } }); renderTunables(d.tunables); $('admin-tunables-note').textContent = message; log(message); }
    catch (e) { $('admin-tunables-note').textContent = `Ошибка: ${e.message}`; }
}

function collectTunables() {
    const values = {};
    for (const input of $('admin-tunables').querySelectorAll('[data-key]')) {
        const t = tunables.find(x => x.key === input.dataset.key);
        const v = t.kind === 'bool' ? input.checked : t.kind === 'text' ? input.value : Number(input.value);
        if (JSON.stringify(v) !== JSON.stringify(t.value)) values[t.key] = v;
    }
    return values;
}

function renderPrompts(prompts) {
    const box = $('admin-prompts');
    box.replaceChildren(...prompts.map(p => {
        const field = el('textarea', { rows: 9, value: p.value, spellcheck: false });
        const note = el('p', { className: 'account-muted', textContent: p.variables?.length ? `Обязательные переменные: ${p.variables.map(v => `{{${v}}}`).join(', ')}` : 'Переменных нет.' });
        const save = el('button', { type: 'button', className: 'primary-button', textContent: 'Сохранить' });
        const reset = el('button', { type: 'button', className: 'secondary-button', textContent: 'Вернуть исходный' });
        const send = async resetValue => {
            save.disabled = reset.disabled = true;
            try {
                const d = await api('admin_prompt_save', { body: { id: p.id, value: field.value, reset: resetValue } });
                field.value = d.prompts.find(item => item.id === p.id).value;
                $('admin-prompts-note').textContent = `«${p.title}»: сохранено.`;
            } catch (e) { $('admin-prompts-note').textContent = `Ошибка: ${e.message}`; }
            finally { save.disabled = reset.disabled = false; }
        };
        save.onclick = () => send(false);
        reset.onclick = () => send(true);
        return el('fieldset', { className: 'tunable-group' }, el('legend', { textContent: p.title }), note, field, el('div', { className: 'admin-action' }, save, reset));
    }));
}
const loadPrompts = () => api('admin_prompts').then(d => renderPrompts(d.prompts)).catch(e => { $('admin-prompts-note').textContent = `Ошибка: ${e.message}`; });

let editorialReport = null;
const auditPercent = n => n == null ? '—' : `${Math.round(n * 100)}%`;
function renderEditorialAudit(report) {
    editorialReport = report;
    $('admin-editorial-start').disabled = report.status === 'running' || Number(report.retry_at || 0) > Date.now() / 1000;
    $('admin-editorial-copy').disabled = !report.run_id;
    const state = $('admin-editorial-state');
    if (!report.run_id) { state.textContent = 'Проверка ещё не запускалась.'; return; }
    const labels = { running: 'Выполняется', completed: 'Завершена', partial: 'Частично завершена', interrupted: 'Прервана' };
    const summary = (label, m) => `${label}: ${m?.Judged || 0}/${m?.Total || 0} решений; precision ${auditPercent(m?.Precision)}, recall ${auditPercent(m?.Recall)}, F1 ${auditPercent(m?.F1)}`;
    const retrieval = report.retrieval_rows || [];
    const retrievalSummary = key => {
        const measured = retrieval.filter(row => row[key]);
        const found = measured.reduce((n, row) => n + (row[key].RetrievedPositive || 0), 0);
        const total = measured.reduce((n, row) => n + (row[key].KnownPositive || 0), 0);
        return `${measured.length}/4 запросов; найдено ${total ? `${found}/${total}` : '—'} известных подходящих`;
    };
    state.textContent = [labels[report.status] || report.status,
        `версия ${report.server_revision}`, `попыток ${report.attempted_calls}/${report.max_calls}`,
        summary('Текст', report.text_metrics), summary('Изображения', report.image_metrics),
        `Статусы: ${report.text_status || '—'} / ${report.image_status || '—'}`,
        `Буквальный поиск: ${retrievalSummary('literal')}`,
        `Текстовый поиск без планировщика: ${retrievalSummary('fallback')}`,
        `Планирование поиска: ${retrievalSummary('planned')} (${report.retrieval_status || '—'})`,
        'Неопределённые ответы не считаются отказами.'].join(' · ');
}
async function loadEditorialAudit() {
    try { renderEditorialAudit(await api('admin_editorial_audit')); }
    catch (e) { $('admin-editorial-state').textContent = `Ошибка: ${e.message}`; }
}
async function startEditorialAudit() {
    $('admin-editorial-start').disabled = true;
    try { renderEditorialAudit(await api('admin_editorial_audit_start', { body: {} })); }
    catch (e) { $('admin-editorial-state').textContent = `Ошибка: ${e.message}`; $('admin-editorial-start').disabled = false; }
}

export function initializeAdminSettings() {
    $('admin-llm-save').onclick = saveCustom;
    $('admin-llm-free-only').onchange = () => llm && renderLLM(llm);
    $('admin-tunables-save').onclick = () => {
        const values = collectTunables();
        if (!Object.keys(values).length) { $('admin-tunables-note').textContent = 'Изменений нет.'; return; }
        saveTunables(values, `Сохранено параметров: ${Object.keys(values).length}. Действует для всех пользователей.`);
    };
    adminSections.prompts = loadPrompts;
    $('admin-editorial-start').onclick = startEditorialAudit;
    $('admin-editorial-refresh').onclick = loadEditorialAudit;
    $('admin-editorial-copy').onclick = async () => {
        if (!editorialReport?.run_id) return;
        try { await navigator.clipboard.writeText(JSON.stringify(editorialReport, null, 2)); log('Отчёт качества скопирован.'); }
        catch (e) { $('admin-editorial-state').textContent = `Ошибка копирования: ${e.message}`; }
    };
    adminSections.models = () => Promise.all([loadLLM(), loadEditorialAudit()]);
    adminSections.behavior = loadTunables;
}
