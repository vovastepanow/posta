// Автопилот источников: состояние, диагностика, история и отчёты.
import { $, DEBUG_MODE, api, el, formatAgo, isTabActive } from './core.js';
import { openAutopilotSourceDialog } from './source-autopilot-sources.js';
import { reconcileChildren } from './dom-reconcile.js';
import { autopilotSourceStates, autopilotDiagnosticReport, autopilotExportSourcesForTopic } from './source-autopilot-model.js';

const fetchAutopilotSourcePage = params => api('source_autopilot_sources', { params });

let latestAutopilotDiagnostic = null;
let autopilotStatusLoading = false;
let autopilotStatusRevision = 0;
let autopilotPendingMutations = 0;
let autopilotMutationQueue = Promise.resolve();
let topicRows = new Map();

function renderAutopilot(data, force = false) {
    latestAutopilotDiagnostic = data;
    renderAutopilotWarmup(data);
    const container = $('autopilot-topics');
    const histories = new Map([...container.querySelectorAll('details[data-autopilot-history]')]
        .map(node => [node.dataset.autopilotHistory, node]));
    const nextRows = new Map();
    const backends = (data.backends || []).filter(backend => backend.enabled).map(backend => backend.name).join(', ') || 'не включены';
    $('autopilot-status').textContent = `Версия сервера: ${data.server_revision || 'неизвестна'}. Теневой режим на сервере: ${data.shadow_enabled ? 'включён' : 'выключен'}; автоматический: ${data.auto_enabled ? 'включён' : 'выключен'}. Настроенные площадки: ${backends}.`;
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
        const failureNames = {
            budget_exhausted: 'Исчерпан бюджет одного из ресурсов во время прошлого цикла',
            news_search_disabled: 'Поиск источников отключён',
            news_search_unavailable: 'Новостной поиск недоступен',
            search_unavailable: 'Поисковые площадки не ответили',
            topic_busy: 'Тема занята другим процессом',
            supply_unavailable: 'Не удалось проверить запас',
            classifier_unavailable: 'Модель анализа недоступна',
            restricted_profile: 'Тема не допускает публичный поиск',
            other_error: 'Последний цикл завершился с ошибкой'
        };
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
        const scarceServerBudget = [
            [topic.server_fetch_remaining, topic.server_fetch_limit],
            [topic.server_model_remaining, topic.server_model_limit]
        ].some(([remaining, limit]) => Number(limit) > 0 && Number(remaining) / Number(limit) < 0.05);
        const phase = (name, value, detail, state) => el('div', { className: 'autopilot-phase' },
            el('span', { className: 'autopilot-phase-dot ' + state, 'aria-hidden': 'true' }),
            el('div', {}, el('strong', { textContent: name }), el('span', { textContent: value }),
                el('small', { textContent: detail })));
        const sourceStat = (label, value, hint, state) => {
            const metric = stat(label, value, hint);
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
            // The copy control is a sibling, not nested in the clickable card,
            // so copying never opens the source dialog or creates nested buttons.
            const copy = el('button', {
                type: 'button', className: 'autopilot-metric-copy',
                textContent: '⧉ Скопировать',
                title: 'Скопировать все источники секции «' + label + '»',
                'aria-label': 'Скопировать источники: ' + label
            });
            copy.addEventListener('click', () => copyAutopilotSection(topic, state, copy));
            return el('div', { className: 'autopilot-metric-group' }, metric, copy);
        };
        const hasIdentityCounts = Number.isFinite(topic.last_unique_source_candidates);
        const found = Number((hasIdentityCounts ? topic.last_unique_source_candidates : topic.last_source_candidates) || 0);
        const discoveryCounts = hasIdentityCounts
            ? ' · ' + number(topic.last_new_source_candidates) + ' новых, ' + number(topic.last_known_source_candidates) + ' уже известных'
            : '';
        const totalChecked = Number(topic.direct_reviewed_total || 0);
        const failure = failureNames[topic.failure];
        const staleError = failure ? el('p', { className: 'autopilot-alert', textContent:
            'Последняя ошибка: ' + failure + '. Это история предыдущего цикла, а не обязательно текущий лимит.' }) : '';
        const description = el('div', { className: 'autopilot-overview' },
            el('div', { className: 'autopilot-overview-head' },
                el('strong', { textContent: topic.topic }),
                el('span', { className: 'autopilot-state' + (topic.running ? ' is-running' : ''), textContent: status })),
            el('div', { className: 'autopilot-metrics' },
                sourceStat('Найдено за 1 цикл', found, 'Нажмите, чтобы открыть список', 'found'),
                sourceStat('Ожидают проверки', sourceCandidates, 'Нажмите, чтобы открыть список', 'candidate'),
                sourceStat('На испытании', sourcesReview, 'Нажмите, чтобы открыть список', 'probation'),
                sourceStat('Подтверждено', sourcesActive, 'Нажмите, чтобы открыть список', 'active'),
                sourceStat('На повторной проверке', sourcesCooldown, 'Пауза без отклонения; нажмите для списка', 'cooldown'),
                sourceStat('Отклонено', sourcesRejected, 'Проверенные отрицательные решения', 'rejected')),
            el('div', { className: 'autopilot-pipeline', 'aria-label': 'Этапы подбора источников' },
                phase('1. Поиск', topic.last_search_at ? number(found) + ' кандидатов' : 'Нет данных',
                    topic.last_search_at ? 'Последний поиск: ' + dateTime(topic.last_search_at) + discoveryCounts +
                        ' · площадки: ' + number(topic.last_backends_ok) + ' с результатами, ' +
                        number(topic.last_backends_empty) + ' пустых, ' + number(topic.last_backends_unavailable) + ' недоступны · ' + number(topic.last_cached_feed_posts) + ' постов из ранее прочитанных лент'
                        : 'Поиск ещё не проводился', activePhase === 'search' ? 'active' : topic.last_search_at ? 'done' : 'waiting'),
                phase('2. Проверка источников', number(sourceCandidates) + ' в очереди · ' + number(sourcesReview) + ' на испытании',
                    'Источник подключается после проверки качества; найденный кандидат ещё не одобрен.',
                    activePhase === 'review' ? 'active' : sourcesActive > 0 ? 'done' : sourcesReview > 0 ? 'done' : 'waiting'),
                phase('3. AI-отбор постов', number(totalChecked) + ' проверено',
                    number(topic.direct_accepted_total) + ' принято · ' + number(topic.direct_rejected_total) +
                        ' отклонено. Счётчики относятся к прямому поиску постов.',
                    totalChecked > 0 ? 'done' : 'waiting'),
                phase('4. Контент в пуле', number(topic.available) + ' из ' + number(topic.target) + ' постов',
                    topic.capacity_limited ? 'Цель ограничена вместимостью пула.' :
                        'Это текущий запас публикаций по теме, не число найденных кандидатов.',
                    activePhase === 'delivery' ? 'active' : topic.available > 0 ? 'done' : 'waiting')),
            el('div', { className: 'autopilot-footnotes' },
                el('span', { textContent: 'Сегодня осталось: ' + number(topic.fetch_remaining) +
                    ' HTTP-загрузок · ' + number(topic.model_remaining) + ' AI-вызовов по теме' }),
                el('span', { textContent: 'Сервер: ' + number(topic.server_fetch_remaining ?? 0) +
                    ' из ' + number(topic.server_fetch_limit ?? 0) + ' HTTP · ' +
                    number(topic.server_model_remaining ?? 0) + ' из ' +
                    number(topic.server_model_limit ?? 0) + ' AI' }),
                scarceServerBudget ? el('span', { className: 'autopilot-alert',
                    textContent: 'Внимание: осталось менее 5% одного из ОБЩЕСЕРВЕРНЫХ лимитов. Лимиты одной темы могут быть ещё далеко от исчерпания.' }) : '',
                el('span', { textContent: 'Очередь: ' + number(topic.queue_ready) + ' готовы к проверке · ' +
                    number(topic.queue_delayed) + ' ожидают повторной попытки · ' +
                    number(topic.queue_unchecked) + ' ещё ни разу не проверялись' }),
                Number(topic.reaudit_total || 0) > 0 ? el('span', { textContent: 'Полная переоценка: ' +
                    number(topic.reaudit_checked) + ' из ' + number(topic.reaudit_total) + ' проверено по новым правилам · ' +
                    number(topic.reaudit_ready) + ' готовы к проверке · ' +
                    number(Math.max(0, Number(topic.reaudit_total) - Number(topic.reaudit_checked) - Number(topic.reaudit_ready))) + ' ожидают или недоступны' }) : '',
                el('span', { textContent: 'Причины ожидания: ' + Object.entries(topic.candidate_reasons || {})
                    .sort((a, b) => Number(b[1]) - Number(a[1]))
                    .map(([reason, count]) => (({
                        not_checked: 'ещё не проверены',
                        insufficient_fresh_samples: 'мало свежих публикаций',
                        feed_unavailable: 'лента недоступна',
                        feed_access_restricted: 'доступ ограничен площадкой',
                        feed_too_large: 'слишком большая лента',
                        rate_limited: 'ограничение площадки',
                        source_not_found: 'источник не найден',
                        unrecognized_feed: 'не распознана лента',
                        feed_parse_failed: 'ошибка разбора ленты',
                        preliminary_match_uncertain: 'не прошли порог качества',
                        assessment_unavailable: 'AI-оценка недоступна',
                        projection_conflict: 'конфликт подключения',
                        probation_full: 'старое ограничение испытания',
                        sparse_publisher: 'редко публикуют'
                    })[reason] || reason) + ': ' + number(count)).join(' · ') || 'нет кандидатов' }),
                topic.audit_funnel?.full_recheck?.scheduled ? el('span', { textContent: 'Полная повторная проверка: ' +
                    number(topic.audit_funnel.full_recheck.scheduled) + ' источников поставлено в очередь · ' +
                    number(topic.audit_funnel.full_recheck.waiting_first_check) + ' ожидают первого прохода · ' +
                    number(topic.audit_funnel.full_recheck.preliminary_checked) + ' завершили предварительную стадию · ' +
                    number(topic.audit_funnel.full_recheck.fresh_post_assessment) + ' с новыми вердиктами постов.' }) : '',
                topic.audit_funnel ? el('span', { textContent: 'Воронка сохранённых данных: ' +
                    number(topic.audit_funnel.sources) + ' источников · ' +
                    number(topic.audit_funnel.sources_with_fetch) + ' с успешным чтением · ' +
                    number(topic.audit_funnel.sources_with_post_verdict) + ' с оценками постов · ' +
                    number(topic.audit_funnel.sources_with_eligible) + ' с пригодными постами · ' +
                    number(topic.audit_funnel.sources_with_saved_result) + ' с сохранённым контентом. История ограничена сроком хранения.' }) : '',
                topic.audit_funnel ? el('span', { textContent: 'Разрыв воронки: ' +
                    number(topic.audit_funnel.stages?.fetched_no_post_verdict) + ' прочитаны, но нет оценок постов · ' +
                    number(topic.audit_funnel.stages?.assessed_no_eligible) + ' оценены, но нет пригодных · ' +
                    number(topic.audit_funnel.stages?.eligible_no_saved_result) + ' с пригодными, но без сохранённых результатов · ' +
                    number(topic.audit_funnel.actual_state_changes) + ' фактических смен состояния (не всех записей решений).' }) : '',
                topic.audit_funnel?.preliminary_post_probes?.sources ? el('span', { textContent: 'Повторная диагностика тематического отказа: ' +
                    number(topic.audit_funnel.preliminary_post_probes.sources) + ' источников · ' +
                    number(topic.audit_funnel.preliminary_post_probes.sources_with_eligible) + ' с пригодными постами · ' +
                    number(topic.audit_funnel.preliminary_post_probes.no_text_only_input) + ' без подходящего текстового входа · ' +
                    number(topic.audit_funnel.preliminary_post_probes.provider_failure) + ' с ошибкой модели. Только текст, не независимая разметка.' }) : '',
                topic.audit_funnel?.policy_comparison?.length ? el('span', { textContent: 'Сравнение политик (последняя общая выборка, не эталон): ' +
                    topic.audit_funnel.policy_comparison.map(item => item.strict_next + ' → ' + item.yield_next + ': ' + number(item.sources)).join(' · ') +
                    ' · режим: ' + (topic.yield_policy_enabled ? 'по отдаче (эксперимент)' : 'старый, сравнение в фоне') }) : '',
                topic.yield_pilot_enabled && !topic.yield_policy_enabled && topic.audit_funnel ? el('span', { textContent: 'Ограниченный пилот отдачи: ' +
                    number(topic.audit_funnel.yield_pilot_states?.probation) + ' на испытании · ' +
                    number(topic.audit_funnel.yield_pilot_states?.active) + ' подтверждены · ' +
                    number(topic.audit_funnel.yield_pilot_states?.rejected) + ' отклонены. Только после положительной проверки отдельного поста.' }) : '',
                topic.control_audit ? el('span', { textContent: 'Независимые контрольные издатели SMM: ' +
                    number(topic.control_audit.attempted) + '/' + number(topic.control_audit.panel_size) + ' проверены · ' +
                    number(topic.control_audit.readable) + ' прочитаны · ' +
                    number(topic.control_audit.preliminary_pass) + ' прошли старый порог · ' +
                    number(topic.control_audit.completed) + '/' + number(topic.control_audit.submitted) + ' завершённых оценок постов · ' +
                    number(topic.control_audit.eligible) + ' пригодных · ' +
                    number(topic.control_audit.sources_with_eligible) + ' издателей с пригодными постами. Не подключаются автоматически; не ручная разметка.' }) : '',
                topic.audit_funnel_unavailable ? el('span', { textContent: 'Расширенная диагностическая воронка временно недоступна.' }) : '',
                el('span', { textContent: 'За 24 часа: ' + number(topic.decisions_24h) + ' записанных решений · ' +
                    number(topic.promoted_24h) + ' прошли предварительный отбор · ' +
                    number(topic.rejected_24h) + ' отклонены' }),
                el('span', { textContent: 'За 24 часа проверено: ' + number(topic.checked_24h) +
                    ' источников · ошибок AI-оценки в реестре: ' + number(topic.assessment_unavailable) +
                    ' · мест испытания: ' + number(topic.probation_limit) }),
                el('span', { textContent: 'Фоновый обработчик: ' +
                    (topic.worker_alive ? 'работает' : 'не отвечает') +
                    ' · последний сигнал: ' + dateTime(topic.worker_last_tick) +
                    ' · ошибок запуска: ' + number(topic.worker_panics) +
                    (topic.worker_reconcile_error ? ' · ошибка планировщика' : '') +
                    (topic.job_exists ? '' : ' · задание отсутствует') }),
                el('span', { textContent: 'Запусков задания: ' + number(topic.attempts) +
                    (topic.pipeline_phase_at ? ' · последний этап: ' + dateTime(topic.pipeline_phase_at) : '') }),
                el('span', { textContent: topic.running ? 'Текущий цикл выполняется' :
                    'Следующая проверка: ' + dateTime(topic.next_run_at) })),
            staleError);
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
        const node = el('div', { className: 'autopilot-topic-row' }, description,
            el('div', { className: 'autopilot-topic-actions' }, modeSelect, blogFilter, pause, request), history);
        nextRows.set(key, {signature, node});
    }
    reconcileChildren(container, [...nextRows.values()].map(entry => entry.node));
    topicRows = nextRows;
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
        $('autopilot-status').textContent = 'Диагностика скопирована. Можно вставить её в чат — без команд на сервере.';
    } catch (error) {
        $('autopilot-status').textContent = 'Не удалось скопировать диагностику: ' + error.message;
    } finally {
        button.disabled = false;
    }
}

// A copy action beside each metric exports exactly that section, including
// its name and all pages. "Found" is a search cohort, not a lifecycle state.
async function copyAutopilotSection(topic, state, button) {
    button.disabled = true;
    const original = button.textContent;
    button.textContent = 'Копирую…';
    try {
        const report = await autopilotExportSourcesForTopic(topic, fetchAutopilotSourcePage, [state]);
        const data = {
            export_kind: 'posta_autopilot_source_section',
            server_revision: latestAutopilotDiagnostic?.server_revision || '',
            captured_at: new Date().toISOString(),
            ...report
        };
        await navigator.clipboard.writeText(JSON.stringify(data, null, 2));
        $('autopilot-status').textContent = report.snapshot_available
            ? 'Скопировано: «' + report.section + '» — ' + report.count.toLocaleString('ru-RU') +
                ' источников, тема «' + report.topic + '».'
            : 'Для «' + report.section + '» сервер не сохранил список последнего поиска; скопирован отчёт с пометкой об отсутствии снимка.';
    } catch (error) {
        $('autopilot-status').textContent = 'Не удалось скопировать секцию «' +
            (autopilotSourceStates[state] || state) + '»: ' + error.message;
    } finally {
        button.textContent = original;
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
            $('autopilot-status').textContent = 'Собираю источники: ' + topic.topic + '…';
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
        $('autopilot-status').textContent = 'Скопировано ' + total.toLocaleString('ru-RU') +
            ' источников; с примерами постов: ' + documented.toLocaleString('ru-RU') +
            ', пока без примеров: ' + (total - documented).toLocaleString('ru-RU') +
            '. Вставь аудит в чат для независимой проверки.';
    } catch (error) {
        $('autopilot-status').textContent = 'Не удалось скопировать список источников: ' + error.message;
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
    try {
        const query = $('autopilot-topic').value.trim();
        if (!query) throw new Error('Введите поисковый запрос.');
        await mutateAutopilot('source_autopilot_demand', { topic: query, mode: $('autopilot-mode').value, posts_per_day: Number($('autopilot-rate').value), horizon_days: Number($('autopilot-horizon').value) });
    } catch (error) { $('autopilot-status').textContent = `Настройки не сохранены: ${error.message}`; }
    finally { button.disabled = false; }
}

export function initializeAutopilot() {
    $('autopilot-form').addEventListener('submit', saveAutopilot);
    $('autopilot-copy-diagnostic').addEventListener('click', copyAutopilotDiagnostic);
    $('autopilot-copy-sources').addEventListener('click', copyAutopilotSources);
    window.setInterval(() => { if (isTabActive('source-tab')) loadAutopilot(); }, 30000);
}
