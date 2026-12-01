// Pure source identity, lifecycle labels and audit serialization.
import { collectSourcePages } from './source-pages.js';

export const autopilotSourceStates = { found: 'Найдено за цикл', candidate: 'Ожидают проверки', probation: 'На испытании', active: 'Подтверждено', cooldown: 'Повторная проверка позже', rejected: 'Отклонённые источники' };
export const autopilotSourceStateLabels = { candidate: 'Ожидает проверки', probation: 'На испытании', active: 'Подтверждён', cooldown: 'Повторная проверка', rejected: 'Отклонён' };
export const autopilotSourceReasonLabels = {
    publisher_plan_rebuild: 'Ожидает повторного подбора как источника', manual_publisher_review: 'Проверяется по вашему запросу',
    discovered: 'Ожидает первой проверки', insufficient_fresh_samples: 'Недостаточно публикаций в коротком окне (устаревшая проверка)', sparse_publisher: 'Публикует редко — мониторинг без отклонения',
    feed_unavailable: 'Лента недоступна', feed_access_restricted: 'Площадка ограничила публичный доступ', feed_too_large: 'Ответ ленты превышает лимит размера', rate_limited: 'Ограничение запросов площадки',
    source_identity_recovered: 'Адрес исправлен — проверяется новый источник', invalid_source_identity: 'Повреждён идентификатор источника', unsupported_source_format: 'Формат источника не поддерживается',
    source_not_found: 'Источник не найден', unrecognized_feed: 'Формат ленты не распознан',
    feed_parse_failed: 'Ошибка разбора ленты', preliminary_match_uncertain: 'Недостаточно высокая оценка тематики',
    preliminary_topic_mismatch: 'Проверен и отклонён: не соответствует теме', off_topic_group: 'Группа не соответствует теме',
    assessment_unavailable: 'AI-оценка временно недоступна', probation_full: 'Все места испытания заняты', probation_full_verified: 'Группа проверена; все места испытания заняты', projection_conflict: 'Конфликт подключения',
    shadow_preliminary_pass: 'Прошёл предварительную проверку',
    observed_useful: 'Полезность подтверждена', observed_useful_curation: 'Одобрен как куратор качественных публикаций', insufficient_evidence: 'Недостаточно данных для решения',
    observed_irrelevant: 'Недостаточно публикаций по теме', observed_low_yield: 'Мало полезных публикаций после фильтров', quality_drift: 'Качество снизилось',
    observed_ad_or_duplicates: 'Слишком много рекламы или дублей',
    preliminary_probe_scheduled: 'Назначена повторная диагностика старого отказа',
    yield_readable_trial: 'Испытание по полезной отдаче',
    yield_confirmed: 'Полезная отдача подтверждена новыми публикациями',
    yield_observing: 'Ожидаем новые полезные публикации',
    yield_confirmation_required: 'Нужно подтвердить отдачу новыми публикациями на испытании',
    yield_retain: 'Полезный источник продолжает наблюдаться',
    yield_declined: 'Полезная отдача снизилась',
    yield_no_useful_posts: 'Не найдено полезных постов в оценённой выборке',
    yield_ad_or_self_repeats: 'Слишком много рекламы или собственных повторов'
};

export function autopilotSourceIdentity(raw) {
    const source = String(raw || '').trim();
    const prefixes = [
        ['ok:', 'Одноклассники', 'odnoklassniki', 'OK', '#f58220', id => /^\d+$/.test(id) ? 'https://ok.ru/group/' + id : ''],
        ['vk:', 'ВКонтакте', 'vk', 'VK', '#0077ff', id => /^[a-z0-9_.-]+$/i.test(id) ? 'https://vk.com/' + id : ''],
        ['telegram:', 'Telegram', 'telegram', 'TG', '#26a5e4', id => /^[a-z0-9_]+$/i.test(id) ? 'https://t.me/' + id : ''],
        ['tiktok:', 'TikTok', 'tiktok', 'TT', '#171717', id => /^[a-z0-9_.]+$/i.test(id) ? 'https://www.tiktok.com/@' + id : '']
    ];
    const prefixed = prefixes.find(([prefix]) => source.startsWith(prefix));
    if (prefixed) {
        const [prefix, label, icon, fallback, color, toURL] = prefixed;
        const id = source.slice(prefix.length);
        const url = toURL(id);
        return { url, display: url ? url.replace(/^https?:\/\//, '') : source, platform: { label, icon, fallback, color } };
    }
    const rawURL = source.startsWith('rss:') ? source.slice(4) : source;
    let url = '', host = '', pathname = '';
    try {
        const parsed = new URL(rawURL);
        if (['https:', 'http:'].includes(parsed.protocol)) {
            url = parsed.href;
            host = parsed.hostname.toLowerCase();
            pathname = parsed.pathname;
        }
    } catch { /* Unrecognized source IDs stay visible as text. */ }
    const domains = [
        [/^(?:api\.)?vc\.ru$/, 'vc.ru', '', 'VC', '#3268c7'],
        [/^(?:api\.)?dtf\.ru$/, 'DTF', '', 'DTF', '#3268c7'],
        [/^(?:.+\.)?pikabu\.ru$/, 'Пикабу', '', 'П', '#8dc33b'],
        [/^(?:.+\.)?ok\.ru$/, 'Одноклассники', 'odnoklassniki', 'OK', '#f58220'],
        [/^(?:.+\.)?vk\.com$/, 'ВКонтакте', 'vk', 'VK', '#0077ff'],
        [/^(?:.+\.)?(?:t\.me|telegram\.org|telegram\.me)$/, 'Telegram', 'telegram', 'TG', '#26a5e4'],
        [/^(?:.+\.)?(?:youtube\.com|youtu\.be)$/, 'YouTube', 'youtube', 'YT', '#ff0033'],
        [/^(?:.+\.)?tiktok\.com$/, 'TikTok', 'tiktok', 'TT', '#171717'],
        [/^(?:.+\.)?bsky\.app$/, 'Bluesky', 'bluesky', 'BS', '#1185fe'],
        [/^(?:.+\.)?reddit\.com$/, 'Reddit', 'reddit', 'RD', '#ff4500'],
        [/^(?:.+\.)?(?:habr\.com|habrahabr\.ru)$/, 'Хабр', 'habr', 'Х', '#4b7796'],
        [/^(?:.+\.)?tumblr\.com$/, 'Tumblr', 'tumblr', 'T', '#36465d'],
        [/^(?:.+\.)?(?:mastodon\.social|mastodon\.online|mstdn\.social)$/, 'Mastodon', 'mastodon', 'M', '#6364ff'],
        [/^(?:.+\.)?(?:lemmy\.world|lemmy\.ml|lemmy\.zip|lemmy\.today|lemm\.ee)$/, 'Lemmy', 'lemmy', 'L', '#50b879']
    ];
    const match = domains.find(([pattern]) => pattern.test(host));
    const platform = match
        ? { label: match[1], icon: match[2], fallback: match[3], color: match[4] }
        : { label: host || 'Сайт', icon: '', fallback: (host || 'SITE').slice(0, 2).toUpperCase(), color: '#3e4b60', faviconHost: host };
    let display = url ? host + (pathname === '/' ? '' : pathname) : source;
    if (host === 'api.vc.ru' || host === 'api.dtf.ru') {
        const id = new URL(url).searchParams.get('subsitesids') || new URL(url).searchParams.get('subsitesIds');
        display = 'Раздел ' + host.slice(4) + (id ? ' · #' + id : '');
        url = 'https://' + host.slice(4) + '/';
        platform.label = host.slice(4);
    }
    return { url, display: display || source, platform };
}

export function autopilotDiagnosticReport(data) {
    // Share only aggregate operational facts. Never include source IDs,
    // account details, raw exceptions or credential-bearing URLs.
    return JSON.stringify({
        server_revision: data.server_revision,
        captured_at: new Date().toISOString(),
        auto_enabled: data.auto_enabled,
        shadow_enabled: data.shadow_enabled,
        background_content_enabled: data.background_content_enabled,
        public_warmup_enabled: data.public_warmup_enabled,
        public_warmup: data.public_warmup || [],
        public_warmup_budget: data.public_warmup_budget || null,
        public_inventory: data.public_inventory || null,
        topics: (data.topics || []).map(topic => ({
            topic: topic.topic, mode: topic.mode, paused: topic.paused,
            diagnosis: topic.diagnosis, failure: topic.failure,
            worker_alive: topic.worker_alive, worker_last_tick: topic.worker_last_tick,
            worker_reconcile_error: topic.worker_reconcile_error,
            worker_panics: topic.worker_panics, background_enabled: topic.background_enabled,
            job_exists: topic.job_exists, job_paused: topic.job_paused,
            eligible: topic.eligible, running: topic.running,
            attempts: topic.attempts, next_run_at: topic.next_run_at,
            pipeline_phase: topic.pipeline_phase, pipeline_phase_at: topic.pipeline_phase_at,
            last_search_at: topic.last_search_at, last_search_outcome: topic.last_search_outcome,
            last_search_query: topic.last_search_query,
            auto_candidates: topic.auto_candidates, auto_sources_probation: topic.auto_sources_probation,
            auto_sources_active: topic.auto_sources_active,
            auto_sources_cooldown: topic.auto_sources_cooldown, auto_sources_rejected: topic.auto_sources_rejected,
            reaudit_total: topic.reaudit_total, reaudit_checked: topic.reaudit_checked, reaudit_ready: topic.reaudit_ready,
            rejected_reasons: topic.rejected_reasons, cooldown_reasons: topic.cooldown_reasons,
            last_source_candidates: topic.last_source_candidates, last_direct_sources: topic.last_direct_sources,
            last_unique_source_candidates: topic.last_unique_source_candidates,
            last_new_source_candidates: topic.last_new_source_candidates,
            last_known_source_candidates: topic.last_known_source_candidates,
            last_search_backends: topic.last_search_backends, last_backends_ok: topic.last_backends_ok,
            last_backends_empty: topic.last_backends_empty, last_backends_unavailable: topic.last_backends_unavailable,
            last_cached_feed_posts: topic.last_cached_feed_posts,
            last_cached_backlog_at: topic.last_cached_backlog_at, last_cached_backlog_posts: topic.last_cached_backlog_posts,
            direct_reviewed_total: topic.direct_reviewed_total, direct_accepted_total: topic.direct_accepted_total,
            direct_rejected_total: topic.direct_rejected_total, available: topic.available, target: topic.target,
            delivery: topic.delivery,
            rejected_24h: topic.rejected_24h,
            queue_ready: topic.queue_ready, queue_delayed: topic.queue_delayed,
            queue_unchecked: topic.queue_unchecked, checked_24h: topic.checked_24h,
            assessment_unavailable: topic.assessment_unavailable,
            decisions_24h: topic.decisions_24h, promoted_24h: topic.promoted_24h,
            candidate_reasons: topic.candidate_reasons,
            candidate_assessment_causes: topic.candidate_assessment_causes,
            probation_reasons: topic.probation_reasons,
            audit_funnel: topic.audit_funnel,
            audit_funnel_unavailable: topic.audit_funnel_unavailable,
            yield_policy_enabled: topic.yield_policy_enabled,
            yield_pilot_enabled: topic.yield_pilot_enabled,
            control_audit: topic.control_audit,
            fetch_remaining: topic.fetch_remaining, model_remaining: topic.model_remaining,
            fetch_limit: topic.fetch_limit, model_limit: topic.model_limit,
            fetch_used: topic.fetch_used, model_used: topic.model_used,
            budget_resets_at: topic.budget_resets_at,
            server_fetch_remaining: topic.server_fetch_remaining,
            server_model_remaining: topic.server_model_remaining,
            server_fetch_limit: topic.server_fetch_limit,
            server_model_limit: topic.server_model_limit
        }))
    }, null, 2);
}

const autopilotExportStates = ['candidate', 'probation', 'active', 'cooldown', 'rejected'];

// These are public-source rows only, but a malformed legacy URL may still
// contain a credential in its raw identifier. Never copy such values verbatim.
export function autopilotExportSafeValue(value) {
    return String(value || '')
        .replace(/:\/\/[^\s/@]+@/g, '://[redacted]@')
        .replace(/([?&](?:access_token|api_key|apikey|key|token|signature|sig|auth|password|secret)=)[^&#\s]*/gi, '$1[redacted]');
}

// Export lifecycle states, not "found": found is a subset of the latest
// discovery cohort and would duplicate sources already included below.
export async function autopilotExportSourcesForTopic(topic, fetchPage, states = autopilotExportStates) {
    const sources = new Map();
    let snapshotAvailable = true;
    for (const state of states) {
        const section = await collectSourcePages(after => fetchPage({
            topic: topic.topic, mode: topic.mode, state, after, limit: 500
        }), { state });
        if (!section.snapshotAvailable) snapshotAvailable = false;
        for (const item of section.sources) {
            // A recheck may move a source between states during export.
            sources.set(item.source_id, {
                source_id: autopilotExportSafeValue(item.source_id),
                url: autopilotExportSafeValue(item.url),
                name: item.name || '',
                source_kind: item.source_kind || '',
                state: item.state,
                reason: item.reason || '',
                reason_label: autopilotSourceReasonLabels[item.reason] || item.reason || '',
                personal_blog: item.personal_blog || 'unknown',
                source_tags: item.personal_blog === 'yes' && !['category', 'community'].includes(item.source_kind) ? ['личный_блог'] : [],
                review_evidence: item.review_evidence || {},
                first_seen_at: item.first_seen_at || 0,
                checked_at: item.checked_at || 0,
                next_check_at: item.next_check_at || 0
            });
        }
    }
    const entries = [...sources.values()];
    const counts = Object.fromEntries(autopilotExportStates.map(state => [state, 0]));
    let withPostEvidence = 0;
    for (const item of entries) {
        if (Object.hasOwn(counts, item.state)) counts[item.state]++;
        if (Array.isArray(item.review_evidence?.review_samples) && item.review_evidence.review_samples.length)
            withPostEvidence++;
    }
    return {
        topic: topic.topic, mode: topic.mode,
        section: states.length === 1 ? autopilotSourceStates[states[0]] : 'Все источники',
        section_key: states.length === 1 ? states[0] : 'all',
        snapshot_available: snapshotAvailable,
        count: entries.length, counts,
        with_post_evidence: withPostEvidence,
        without_post_evidence: entries.length - withPostEvidence,
        sources: entries
    };
}
