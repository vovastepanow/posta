// Автопилот источников: состояние, диагностика, история и отчёты.
import { $, DEBUG_MODE, api, el, formatAgo, isTabActive } from './core.js';
import { openAutopilotSourceDialog } from './source-autopilot-sources.js';
import { reconcileChildren } from './dom-reconcile.js';
import { autopilotDiagnosticReport, autopilotExportSourcesForTopic } from './source-autopilot-model.js';

const fetchAutopilotSourcePage = params => api('source_autopilot_sources', { params });

let latestAutopilotDiagnostic = null;
let autopilotStatusLoading = false;
let autopilotStatusRevision = 0;
let autopilotPendingMutations = 0;
let autopilotMutationQueue = Promise.resolve();
let topicRows = new Map();

function renderAutopilot(data, force = false) {
    latestAutopilotDiagnostic = data;
    document.dispatchEvent(new CustomEvent('posta:source-autopilot-updated', {detail:data}));
    $('autopilot-status').textContent = '';
    renderAutopilotWarmup(data);
    const container = $('autopilot-topics');
    const histories = new Map([...container.querySelectorAll('details[data-autopilot-history]')]
        .map(node => [node.dataset.autopilotHistory, node]));
    const nextRows = new Map();
    const backends = (data.backends || []).filter(backend => backend.enabled).map(backend => backend.name).join(', ') || 'не включены';
    $('autopilot-server-info').textContent = `Версия сервера: ${data.server_revision || 'неизвестна'}. Теневой режим на сервере: ${data.shadow_enabled ? 'включён' : 'выключен'}; автоматический: ${data.auto_enabled ? 'включён' : 'выключен'}. Настроенные площадки: ${backends}.`;
    for (const topic of data.topics || []) {
        const key = JSON.stringify([topic.topic, topic.mode]);
        const signature = JSON.stringify([topic, data.auto_enabled, data.shadow_enabled]);
        const cached = topicRows.get(key);
        if (!force && cached?.signature === signature) {
            nextRows.set(key, cached);
            continue;
        }
        const number = value => Number(value || 0).toLocaleString('ru-RU');
        const dateTime = stamp => stamp ? new Date(stamp * 1000).toLocaleString('ru-RU') : 'ещё нет';
        const disabled = topic.mode === 'off' || topic.paused || topic.job_paused ||
            !(topic.mode === 'auto' ? data.auto_enabled : data.shadow_enabled);
        const activePhase = topic.running ? topic.pipeline_phase : '';
        const phaseLabels = {
            prepare: 'Подготовка',
            prepare_legacy: 'Перенос старых предложений',
            prepare_hints: 'Обработка подсказок источников',
            prepare_projection: 'Подключение и очистка источников',
            prepare_delivery: 'Передача проверенных постов',
            search: 'Поиск по площадкам', review: 'Проверка источников', delivery: 'Доставка в пул',
            delivery_projection: 'Сверка источников перед доставкой', delivery_content: 'Доставка проверенного контента'
        };
        const diagnosisNames = {
            classifier_unavailable: 'AI-оценка источников недоступна — проверяю повторно',
            worker_not_running: 'Фоновый обработчик не работает — задания не исполняются',
            worker_disabled_in_dev: 'Фоновые задачи отключены в режиме разработки',
            scheduler_error: 'Ошибка планировщика — задания не запускаются',
            job_missing: 'Задание не создано — проверьте включение режима',
            fetch_budget_exhausted: 'Исчерпан лимит загрузок — повтор после сброса бюджета UTC',
            model_budget_exhausted: 'Исчерпан лимит модели — повтор после сброса бюджета UTC',
            server_fetch_budget_exhausted: 'Исчерпан общий лимит HTTP сервера — повтор после сброса бюджета UTC',
            server_model_budget_exhausted: 'Исчерпан общий лимит AI сервера — повтор после сброса бюджета UTC',
            search_unavailable: 'Поисковики недоступны — назначен повтор',
            supply_unavailable: 'Не удалось оценить запас — назначен повтор',
            topic_busy: 'Тема занята другим процессом',
            no_sources_found: 'Источники пока не найдены',
            sources_under_review: 'Кандидаты проходят проверку'
        };
        const workerFault = ['worker_not_running', 'worker_disabled_in_dev', 'scheduler_error', 'job_missing'].includes(topic.diagnosis);
        const status = disabled ? (topic.paused ? 'На паузе' :
                !(topic.mode === 'auto' ? data.auto_enabled : data.shadow_enabled) ? 'Выключено на сервере' :
                topic.job_paused ? 'Задание отключено' : 'Выключен')
            : workerFault ? diagnosisNames[topic.diagnosis]
            : topic.running ? 'Работает: ' + (phaseLabels[activePhase] || 'запуск цикла')
            : topic.mode === 'auto' && diagnosisNames[topic.diagnosis] ? diagnosisNames[topic.diagnosis]
            : topic.failure ? 'Ошибка на этапе: ' + (phaseLabels[topic.pipeline_phase] || 'выполнение цикла') + ' — назначен повтор'
            : topic.mode === 'shadow' ? 'Теневой режим — без подключения источников'
            : topic.mode === 'auto' && topic.available >= topic.target && topic.target > 0 ? 'Запас собран'
            : 'Ожидает следующего цикла';
        const sourceCandidates = topic.mode === 'auto' ? topic.auto_candidates : topic.shadow_candidates;
        const sourcesReview = topic.mode === 'auto' ? topic.auto_sources_probation : topic.shadow_probation;
        const sourcesActive = topic.mode === 'auto' ? topic.auto_sources_active : topic.shadow_confirmed;
        const sourcesCooldown = topic.mode === 'auto' ? topic.auto_sources_cooldown : topic.shadow_cooldown;
        const sourcesRejected = topic.mode === 'auto' ? topic.auto_sources_rejected : topic.shadow_rejected;
        const stat = (label, value, hint) => el('div', { className: 'autopilot-metric' },
            el('span', { className: 'autopilot-metric-value', textContent: number(value) }),
            el('span', { className: 'autopilot-metric-label', textContent: label }),
            hint ? el('small', { textContent: hint }) : '');
        const sourceStat = (label, value, hint, state) => {
            const metric = stat(label, value, hint);
            metric.dataset.sourceState = state;
            metric.append(el('span', { className: 'sources-card-arrow', textContent: '↗', ariaHidden: 'true' }));
            metric.classList.add('autopilot-metric-clickable');
            metric.setAttribute('role', 'button');
            metric.setAttribute('tabindex', '0');
            metric.setAttribute('aria-label', 'Открыть источники: ' + label);
            metric.addEventListener('click', () => openAutopilotSourceDialog(topic, state, value));
            metric.addEventListener('keydown', event => {
                if (event.key === 'Enter' || event.key === ' ') {
                    event.preventDefault();
                    openAutopilotSourceDialog(topic, state, value);
                }
            });
            return metric;
        };
        const found = Number(topic.last_unique_source_candidates ?? topic.last_source_candidates ?? 0);
        const description = el('div', { className: 'autopilot-overview' },
            el('div', { className: 'autopilot-overview-head' },
                el('div', { className: 'sources-topic-heading' },
                    el('span', { className: 'sources-eyebrow', textContent: 'ТЕМА' }),
                    el('h3', { textContent: topic.topic })),
                el('span', { className: 'autopilot-state' + (topic.running ? ' is-running' : '') + (disabled ? ' is-paused' : ''), textContent: status })),
            el('div', { className: 'autopilot-metrics' },
                sourceStat('Подтверждено', sourcesActive, 'Проверены и приносят контент', 'active'),
                sourceStat('На испытании', sourcesReview, 'Наблюдаем за публикациями', 'probation'),
                sourceStat('Ожидают проверки', sourceCandidates, 'Следующие на очереди', 'candidate'),
                sourceStat('Ожидают повтора', sourcesCooldown, 'Вернёмся к проверке позже', 'cooldown'),
                sourceStat('Отклонено', sourcesRejected, 'Не прошли отбор по теме', 'rejected'),
                sourceStat('Найдено за цикл', found, 'Результаты последнего поиска', 'found')));
        const diagnosticsKey = JSON.stringify([topic.topic, topic.mode]);
        const diagnosticsOpen = [...container.querySelectorAll('details[data-autopilot-diagnostics]')]
            .some(node => node.dataset.autopilotDiagnostics === diagnosticsKey && node.open);
        const diagnostics = el('details', { className: 'sources-topic-settings', open: diagnosticsOpen },
            el('summary', { textContent: 'Управление подбором' }));
        diagnostics.dataset.autopilotDiagnostics = diagnosticsKey;
        const modeSelect = el('select');
        modeSelect.setAttribute('aria-label', `Режим для темы ${topic.topic}`);
        for (const [value, label] of [['off', 'Выключен'], ['shadow', 'Теневой'], ['auto', 'Автоматический']]) {
            const option = el('option', { value, textContent: label });
            option.selected = topic.mode === value;
            modeSelect.append(option);
        }
        modeSelect.addEventListener('change', async () => {
            modeSelect.disabled = true;
            try {
                await mutateAutopilot('source_autopilot_demand', { topic: topic.topic, mode: modeSelect.value, posts_per_day: topic.posts_per_day, horizon_days: topic.horizon_days });
            } catch (error) { $('autopilot-status').textContent = `Настройки не сохранены: ${error.message}`; modeSelect.value = topic.mode; modeSelect.disabled = false; }
        });
        const blogSelect = el('select');
        blogSelect.setAttribute('aria-label', 'Персональные блоги для темы ' + topic.topic);
        for (const [value, label] of [
            ['any', 'Все типы блогов'],
            ['only', 'Только персональные'],
            ['exclude', 'Исключить персональные']
        ]) {
            const option = el('option', { value, textContent: label });
            option.selected = (topic.personal_blog_mode || 'any') === value;
            blogSelect.append(option);
        }
        blogSelect.addEventListener('change', async () => {
            blogSelect.disabled = true;
            try {
                await mutateAutopilot('source_personal_blog_mode', { topic: topic.topic, mode: blogSelect.value });
            } catch (error) {
                $('autopilot-status').textContent = 'Не удалось сохранить фильтр блогов: ' + error.message;
                blogSelect.value = topic.personal_blog_mode || 'any';
                blogSelect.disabled = false;
            }
        });
        const blogFilter = el('label', { title: 'Фильтр применяется к выдаче постов и сборщику. Неизвестный тип исключается при строгом режиме.' },
            el('span', { textContent: 'Тег #личный_блог: ' }), blogSelect);

        const historyKey = JSON.stringify([topic.topic, topic.mode]);
        const history = histories.get(historyKey) || createAutopilotHistory(topic, historyKey);
        const request = el('button', { className: 'secondary-button', type: 'button', textContent: 'Запросить проверку', disabled: topic.mode === 'off' || topic.paused });
        request.addEventListener('click', async () => {
            request.disabled = true;
            try {
                await mutateAutopilot('source_autopilot_request', { topic: topic.topic });
                $('autopilot-status').textContent = 'Проверка запрошена. Срок повтора и суточные лимиты сохранены.';
            } catch (error) { $('autopilot-status').textContent = `Не удалось запросить проверку: ${error.message}`; request.disabled = false; }
        });
        const pause = el('button', { className: 'secondary-button', type: 'button', textContent: topic.paused ? 'Продолжить' : 'Пауза', disabled: topic.mode === 'off' });
        pause.addEventListener('click', async () => {
            pause.disabled = true;
            try { await mutateAutopilot('source_autopilot_pause', { topic: topic.topic, paused: !topic.paused }); }
            catch (error) { $('autopilot-status').textContent = `Не удалось изменить паузу: ${error.message}`; pause.disabled = false; }
        });
        const edit = el('button', { type: 'button', className: 'secondary-button', textContent: 'Настроить тему' });
        edit.addEventListener('click', () => openAutopilotSettings(topic));
        diagnostics.append(el('div', { className: 'sources-controls' },
            el('label', {}, el('span', { textContent: 'Режим подбора' }), modeSelect), blogFilter,
            el('div', { className: 'autopilot-topic-actions' }, edit, pause, request)),
            el('p', { className: 'sources-last-check', textContent: topic.last_search_at ? 'Последний поиск: ' + dateTime(topic.last_search_at) : 'Первый поиск ещё впереди' }),
            history);
        const available = Math.max(0, Number(topic.available || 0));
        const target = Math.max(0, Number(topic.target || 0));
        const progress = el('progress', { max: target || 1, value: Math.min(available, target), ariaLabel: 'Запас публикаций' });
        const supply = el('div', { className: 'sources-supply' },
            el('span', {}, el('strong', { textContent: number(available) }), ' постов в запасе'),
            progress, el('span', { textContent: target ? 'Цель: ' + number(target) : 'Цель не задана' }));
        const node = el('article', { className: 'autopilot-topic-row' }, description, supply, diagnostics);
        nextRows.set(key, {signature, node});
    }
    reconcileChildren(container, [...nextRows.values()].map(entry => entry.node));
    topicRows = nextRows;
    if (!nextRows.size) {
        const start = el('button', { type: 'button', className: 'primary-button', textContent: 'Настроить первую тему' });
        start.addEventListener('click', openAutopilotSettings);
        container.replaceChildren(el('div', { className: 'sources-empty' },
            el('span', { className: 'sources-empty-icon', textContent: '↗', ariaHidden: 'true' }),
            el('h3', { textContent: 'Найдём ваши источники' }),
            el('p', { textContent: 'Расскажите, о чём вы публикуете. Подбор найдёт каналы, блоги и сайты и проверит их по вашей теме.' }), start));
    }
}

function createAutopilotHistory(topic, key) {
    const history = el('details', {}, el('summary', { textContent: 'История решений' }));
    history.hidden = topic.mode === 'off';
    history.dataset.autopilotHistory = key;
    const historyList = el('div', { textContent: 'Откройте историю, чтобы загрузить решения.' });
    const more = el('button', { className: 'secondary-button', type: 'button', textContent: 'Показать ещё', hidden: true });
    history.append(historyList, more);
    let historyLoaded = false, historyLoading = false, before = 0;
    const loadHistoryPage = async () => {
        if (historyLoading) return;
        historyLoading = true;
        more.disabled = true;
        try {
            const result = await api('source_autopilot_history', { params: { topic: topic.topic, mode: topic.mode, before, limit: 20 } });
            if (!historyLoaded) historyList.replaceChildren();
            historyLoaded = true;
            for (const decision of result.decisions || []) {
                const states = { candidate: 'кандидат', probation: 'испытание', active: 'подтверждён', rejected: 'отклонён', cooldown: 'ожидание' };
                const reasons = { discovered: 'найден', shadow_preliminary_pass: 'прошёл предварительную проверку', observed_useful: 'подтверждена полезность', observed_ad_or_duplicates: 'слишком много рекламы или дублей', observed_irrelevant: 'недостаточно материалов по теме', observed_low_yield: 'мало полезных публикаций после фильтров', source_reaudit_v3_scheduled: 'назначена повторная проверка', quality_drift: 'качество снизилось' };
                const text = `${decision.source_id}: ${states[decision.old_state] || 'найден'} → ${states[decision.new_state] || decision.new_state}; ${reasons[decision.reason] || decision.reason}. ${formatAgo(decision.at)}.`;
                historyList.append(el('p', { textContent: text }));
            }
            if (!before && !(result.decisions || []).length) historyList.textContent = 'Решений пока нет.';
            before = result.next_before || 0;
            more.hidden = !before;
        } catch (error) { $('autopilot-status').textContent = `История недоступна: ${error.message}`; }
        finally { historyLoading = false; more.disabled = false; }
    };
    more.addEventListener('click', loadHistoryPage);
    history.addEventListener('toggle', () => {
        if (history.open && !historyLoaded && topic.mode !== 'off') loadHistoryPage();
    });
    return history;
}

function renderAutopilotWarmup(data) {
    const suggestions = $('autopilot-query-suggestions');
    const profiles = data.public_warmup || [];
    const unique = new Set();
    const options = [];
    for (const title of [...profiles.map(p => p.query), ...(data.topics || []).map(p => p.topic)]) {
        const name = String(title || '').trim();
        if (!name || unique.has(name.toLocaleLowerCase('ru-RU'))) continue;
        unique.add(name.toLocaleLowerCase('ru-RU'));
        options.push(el('option', { value: name }));
    }
    suggestions.replaceChildren(...options);
    const details = $('autopilot-warmup');
    details.hidden = profiles.length === 0;
    const complete = profiles.filter(p => p.checked_at && !p.stale && Number(p.ready_count) >= Number(p.target)).length;
    const budget = data.public_warmup_budget;
    const budgetText = budget ? ` · AI: ${Number(budget.model_used || 0)} / ${Number(budget.model_limit || 0)}, доступно ${Number(budget.model_remaining || 0)}` : '';
    $('autopilot-warmup-summary').textContent = data.public_warmup_enabled && data.auto_enabled
        ? `Общая заготовка: ${complete} из ${profiles.length} запросов обеспечены запасом${budgetText}`
        : 'Общая заготовка выключена';
    const labels = {
        ready: 'Запас сформирован', missing_media: 'Не хватает загруженных медиа',
        duplicates: 'Много повторов', needs_review: 'Источники проверяются',
        no_sources: 'Не хватает источников', needs_content: 'Не хватает подходящих публикаций',
        not_checked: 'Ещё не проверялся'
    };
    $('autopilot-warmup-rows').replaceChildren(...profiles.map(p => {
        const count = Number(p.ready_count || 0);
        const status = p.running ? 'Проверяется сейчас' : ({
            warmup_budget_exhausted: 'Достигнут лимит фонового сбора',
            budget_exhausted: 'Исчерпан общий бюджет',
            classifier_unavailable: 'AI недоступен',
            search_unavailable: 'Поиск недоступен',
            supply_unavailable: 'Не удалось проверить запас'
        })[p.failure];
        const description = status || (p.stale ? 'Запас требует повторной проверки' : (!p.checked_at ? 'Ещё не проверялся' : (labels[p.diagnosis] || 'Проверка')));
        return el('div', { className: 'autopilot-topic-row' },
            el('div', {}, el('strong', { textContent: p.query }),
                el('div', { textContent: `${count} / ${Number(p.target || 100)} · ${description}` })));
    }));
}

async function copyAutopilotDiagnostic() {
    const button = $('autopilot-copy-diagnostic');
    button.disabled = true;
    try {
        const data = await api('source_autopilot_status');
        latestAutopilotDiagnostic = data;
        await navigator.clipboard.writeText(autopilotDiagnosticReport(data));
        $('autopilot-settings-status').textContent = 'Диагностика скопирована. Можно вставить её в чат — без команд на сервере.';
    } catch (error) {
        $('autopilot-settings-status').textContent = 'Не удалось скопировать диагностику: ' + error.message;
    } finally {
        button.disabled = false;
    }
}

async function copyAutopilotSources() {
    const button = $('autopilot-copy-sources');
    button.disabled = true;
    const original = button.textContent;
    button.textContent = 'Собираю источники…';
    try {
        const data = await api('source_autopilot_status');
        const topics = (data.topics || []).filter(topic => topic.mode === 'auto' || topic.mode === 'shadow');
        if (!topics.length) throw new Error('Нет тем с настроенным автопилотом.');
        const exported = [];
        for (const topic of topics) {
            $('autopilot-settings-status').textContent = 'Собираю источники: ' + topic.topic + '…';
            exported.push(await autopilotExportSourcesForTopic(topic, fetchAutopilotSourcePage));
        }
        const text = JSON.stringify({
            export_kind: 'posta_autopilot_public_sources',
            server_revision: data.server_revision || '',
            captured_at: new Date().toISOString(),
            note: 'Публичные источники; статусы могут изменяться во время выгрузки. Технические ошибки — не оценка тематики.',
            topics: exported
        }, null, 2);
        await navigator.clipboard.writeText(text);
        const total = exported.reduce((sum, topic) => sum + topic.count, 0);
        const documented = exported.reduce((sum, topic) => sum + topic.with_post_evidence, 0);
        $('autopilot-settings-status').textContent = 'Скопировано ' + total.toLocaleString('ru-RU') +
            ' источников; с примерами постов: ' + documented.toLocaleString('ru-RU') +
            ', пока без примеров: ' + (total - documented).toLocaleString('ru-RU') +
            '. Вставь аудит в чат для независимой проверки.';
    } catch (error) {
        $('autopilot-settings-status').textContent = 'Не удалось скопировать список источников: ' + error.message;
    } finally {
        button.textContent = original;
        button.disabled = false;
    }
}

// Serialize mutations and invalidate older status polls. A slow read cannot
// undo a successful setting change in the interface.
async function mutateAutopilot(action, body) {
    autopilotStatusRevision++;
    autopilotPendingMutations++;
    const request = autopilotMutationQueue.then(() => api(action, { body }));
    autopilotMutationQueue = request.catch(() => {});
    try {
        // A mutation may have disabled controls even when the response
        // is identical. Rebuild them from the authoritative server state.
        renderAutopilot(await request, true);
    } finally {
        autopilotPendingMutations--;
    }
}

export async function loadAutopilot(reloadTopics = false) {
    if (DEBUG_MODE) { $('autopilot-status').textContent = 'В демо-режиме проверка недоступна.'; return; }
    if (autopilotStatusLoading || autopilotPendingMutations) return;
    autopilotStatusLoading = true;
    const revision = autopilotStatusRevision;
    try {
        const data = await api('source_autopilot_status');
        if (revision === autopilotStatusRevision && !autopilotPendingMutations) renderAutopilot(data);
    } catch (error) {
        if (revision === autopilotStatusRevision) $('autopilot-status').textContent = `Сведения недоступны: ${error.message}`;
    } finally { autopilotStatusLoading = false; }
}

async function saveAutopilot(event) {
    event.preventDefault();
    const button = event.currentTarget.querySelector('button');
    button.disabled = true;
    $('autopilot-settings-status').textContent = 'Сохраняю…';
    try {
        const query = $('autopilot-topic').value.trim();
        if (!query) throw new Error('Введите поисковый запрос.');
        await mutateAutopilot('source_autopilot_demand', { topic: query, mode: $('autopilot-mode').value, posts_per_day: Number($('autopilot-rate').value), horizon_days: Number($('autopilot-horizon').value) });
        $('autopilot-settings-status').textContent = '';
        $('autopilot-settings-dialog').close();
    } catch (error) { $('autopilot-settings-status').textContent = `Настройки не сохранены: ${error.message}`; }
    finally { button.disabled = false; }
}

function openAutopilotSettings(topic) {
    if (topic?.topic) {
        $('autopilot-topic').value = topic.topic;
        $('autopilot-mode').value = topic.mode;
        $('autopilot-rate').value = topic.posts_per_day ?? 5;
        $('autopilot-horizon').value = topic.horizon_days ?? 3;
    }
    const dialog = $('autopilot-settings-dialog');
    if (!dialog.open) dialog.showModal();
    $('autopilot-topic').focus();
}

export function initializeAutopilot() {
    $('autopilot-settings-open').addEventListener('click', openAutopilotSettings);
    $('autopilot-settings-close').addEventListener('click', () => $('autopilot-settings-dialog').close());
    $('autopilot-form').addEventListener('submit', saveAutopilot);
    $('autopilot-copy-diagnostic').addEventListener('click', copyAutopilotDiagnostic);
    $('autopilot-copy-sources').addEventListener('click', copyAutopilotSources);
    window.setInterval(() => { if (isTabActive('source-tab')) loadAutopilot(); }, 30000);
}
