// Compact projection of the canonical source-autopilot status, never studio_live.
export function sourceDiscoveryView(data, selectedTopic, now = Date.now() / 1000) {
    const normalize = value => String(value || '').trim().toLocaleLowerCase('ru-RU');
    const topic = (data.topics || []).find(item => normalize(item.topic) === normalize(selectedTopic));
    if (!topic) return { tone: 'idle', badge: 'Не настроен', title: 'Добавьте тему для подбора', detail: 'Найдём источники и проверим их публикации.', topic: selectedTopic || 'Тема не выбрана' };
    const auto = topic.mode === 'auto';
    const view = { topic: topic.topic, tone: 'idle', badge: 'Ожидание', title: 'Ожидает следующего запуска', detail: 'Подбор пополняет запас автоматически.',
        counts: [auto ? topic.auto_sources_active : topic.shadow_confirmed, auto ? topic.auto_sources_probation : topic.shadow_probation, auto ? topic.auto_candidates : topic.shadow_candidates],
        supply: auto && Number.isFinite(topic.available) && Number.isFinite(topic.target) ? { available: Math.max(0, topic.available), target: Math.max(0, topic.target) } : null };
    const stamp = value => Number(value) > 0 ? Number(value) : 0;
    const next = stamp(topic.next_run_at);
    view.next = next ? { label: next > now ? 'Следующий запуск' : 'Запуск ожидается', at: next > now ? next : 0 } : null;
    const stop = (title, detail, badge = 'На паузе', tone = 'idle') => Object.assign(view, {title, detail, badge, tone, next: null});
    if (topic.mode === 'off') return stop('Подбор выключен', 'Включите его в настройках источников.', 'Выключен');
    if (topic.paused || topic.job_paused) return stop('Подбор на паузе', 'Продолжите подбор в разделе «Источники».');
    if (!(auto ? data.auto_enabled : data.shadow_enabled)) return stop('Подбор выключен на сервере', 'Автоматические запуски сейчас отключены.', 'Выключен');
    const faults = {
        worker_not_running: ['Обработчик не отвечает', 'Фоновые задания сейчас не выполняются.'],
        worker_disabled_in_dev: ['Фоновый подбор отключён', 'Запуски отключены в настройках сервера.'],
        scheduler_error: ['Не удалось запустить подбор', 'Планировщик сообщает об ошибке.'],
        job_missing: ['Задание ещё не создано', 'Проверьте настройки подбора для этой темы.']
    };
    const fault = faults[topic.diagnosis] || (topic.background_enabled === false ? faults.worker_disabled_in_dev : topic.worker_alive === false ? faults.worker_not_running : topic.worker_reconcile_error ? faults.scheduler_error : topic.job_exists === false ? faults.job_missing : null);
    if (fault) return stop(...fault, 'Внимание', 'warning');
    if (topic.running) {
        const phase = String(topic.pipeline_phase || '');
        const search = phase === 'search';
        const review = phase === 'review';
        const delivery = phase === 'delivery' || phase.startsWith('delivery_');
        return Object.assign(view, { tone: 'running', badge: 'В работе', next: null, phase: search ? 0 : review ? 1 : delivery ? 2 : -1,
            title: search ? 'Ищем новые источники' : review ? 'Проверяем публикации' : delivery ? (auto ? 'Пополняем запас постов' : 'Сверяем результаты проверки') : 'Готовим следующий проход',
            detail: search ? 'Ищем каналы, блоги и сайты по вашей теме.' : review ? 'Оцениваем тему и полезность материалов.' : delivery ? (auto ? 'Передаём подходящие публикации в подборку.' : 'Проверочный режим: источники не подключаются.') : 'Обновляем источники и очередь проверок.' });
    }
    const issues = {
        fetch_budget_exhausted: ['Достигнут лимит загрузок', 'Продолжим после обновления суточного лимита.'],
        model_budget_exhausted: ['Достигнут лимит AI-проверок', 'Продолжим после обновления суточного лимита.'],
        server_fetch_budget_exhausted: ['Достигнут лимит сервера', 'Загрузки продолжатся после обновления лимита.'],
        server_model_budget_exhausted: ['Достигнут лимит сервера', 'AI-проверки продолжатся после обновления лимита.'],
        budget_exhausted: ['Достигнут лимит подбора', 'Продолжим после обновления суточного лимита.'],
        classifier_unavailable: ['AI-проверка недоступна', 'Публикации ожидают повторной оценки.'],
        search_unavailable: ['Поиск временно недоступен', 'Повторим обращение к поисковым площадкам.'],
        news_search_unavailable: ['Поиск временно недоступен', 'Повторим обращение к поисковым площадкам.'],
        news_search_disabled: ['Поиск отключён', 'Проверьте настройки поисковых площадок.'],
        supply_unavailable: ['Не удалось проверить запас', 'Повторим проверку доступных публикаций.'],
        restricted_profile: ['Поиск по теме ограничен', 'Проверьте настройки этой темы.'],
        topic_busy: ['Тема уже обрабатывается', 'Дождёмся завершения текущего задания.'],
        other_error: ['Проход прерван', 'Не удалось завершить подбор. Ожидаем повторного запуска.']
    };
    const reason = topic.diagnosis || topic.failure;
    if (issues[reason]) {
        Object.assign(view, {tone: 'warning', badge: 'Ожидание', title: issues[reason][0], detail: issues[reason][1]});
        if (reason.includes('budget_exhausted') && stamp(topic.budget_resets_at) > now) view.next = {label: 'Лимит обновится', at: topic.budget_resets_at};
    } else if (auto && view.supply?.target > 0 && view.supply.available >= view.supply.target) {
        Object.assign(view, {tone: 'ready', badge: 'Готово', title: 'Постов достаточно', detail: 'Новые публикации пополнят запас по мере расходования.'});
    } else if (!auto) {
        Object.assign(view, {title: 'Подбор в проверочном режиме', detail: 'Проверяем источники без подключения и доставки постов.'});
    } else if (topic.eligible === false) {
        return stop('Нет активного задания', 'Проверьте объём и настройки подбора.', 'Ожидание');
    } else if (topic.diagnosis === 'no_sources_found') {
        Object.assign(view, {title: 'Продолжаем искать источники', detail: 'Подходящие источники пока не найдены.'});
    } else if (topic.diagnosis === 'sources_under_review') {
        Object.assign(view, {title: 'Источники ждут проверки', detail: 'Проверим публикации в следующем проходе.'});
    }
    if (stamp(topic.last_search_at)) {
        const found = topic.last_unique_source_candidates ?? topic.last_source_candidates;
        if (Number.isFinite(found)) view.result = {found, at: topic.last_search_at};
    }
    return view;
}
