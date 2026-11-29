import { cleanCaption, el, PHOTO_ICON, VIDEO_ICON } from './core.js';
import { STATUS, STATUS_SHORT, hhmm, dayName, whenLabel, isPast, setAttrs, fmtViews } from './calendar-format.js';

/** Цвет буквы на фоне: тёмная на светлом (жёлтый канал), белая на тёмном. Порог — там, где контраст с обоими одинаковый. */
function inkOn(hex) {
    const m = /^#([0-9a-f]{6})$/i.exec(hex || '');
    if (!m) return '#0b0d1a';
    const lin = c => { const v = parseInt(c, 16) / 255; return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4; };
    const [r, g, b] = [m[1].slice(0, 2), m[1].slice(2, 4), m[1].slice(4, 6)].map(lin);
    return 0.2126 * r + 0.7152 * g + 0.0722 * b > 0.179 ? '#0b0d1a' : '#FFFFFF';
}

/** Плашка статуса на миниатюре (полная карточка): текст и цвет по статусу; прошедший пост — «вышел». Для очереди — нет. */
export function statusPlate(post) {
    if (post.status === 'failed') return ['ошибка', 'is-danger'];
    if (post.status === 'sending') return ['уходит…', 'is-accent'];
    if (post.status === 'telegram') return ['в TG', 'is-blue'];
    if (post.status === 'sent' || isPast(post)) return ['вышел', 'is-ok'];
    return null;
}

/** Точка статуса рядом со временем (средняя и пилюля): без точки — обычный или прошедший пост. */
function statusDot(post) {
    const dot = { failed: 'is-danger', telegram: 'is-blue', sending: 'is-accent' }[post.status];
    return dot ? el('i', { className: `cal-status-dot ${dot}`, role: 'img', 'aria-label': STATUS[post.status], title: STATUS[post.status] }) : null;
}

/** Миниатюра карточки: картинка или камера; без медиа — большая кавычка на тонированном фоне. Полная карточка — ещё и плашка статуса. */
function cardMedia(post, mode) {
    const box = el('span', { className: 'cal-media' });
    box.append(mediaNode(post) || el('span', { className: 'cal-quote', textContent: '“', 'aria-hidden': 'true' }));
    if (mode === 'full') {
        const plate = statusPlate(post);
        if (plate) box.append(el('span', { className: `cal-plate ${plate[1]}`, textContent: plate[0] }));
        if (post.status === 'sending') box.append(el('span', { className: 'cal-plate-bar', 'aria-hidden': 'true' }));
    }
    return box;
}

/** Картинка поста; без картинки, но с медиа — 📷 с числом; без медиа — пусто. */
export function mediaNode(post) {
    if (post.thumb_url) {
        const img = el('img', { className: 'cal-thumb', src: post.thumb_url, alt: '', loading: 'lazy' });
        img.addEventListener('error', () => img.replaceWith(placeholder(post)));
        return img;
    }
    return post.media > 0 ? placeholder(post) : null;
}

/** Нет картинки, но в посте есть медиа: значок камеры без цифр (число файлов — в подсказке). */
export const CAMERA_ICON = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M3 8h4l2-3h6l2 3h4v11H3z" fill="none" stroke="currentColor" stroke-width="2" stroke-linejoin="round"/><circle cx="12" cy="13" r="3.5" fill="none" stroke="currentColor" stroke-width="2"/></svg>';
const placeholder = post => el('span', { className: 'cal-ph', title: `Медиа: ${post.media || 1}`, 'aria-hidden': 'true', innerHTML: post.kind === 'video' ? VIDEO_ICON : PHOTO_ICON });

// Rendering depends only on the current presentation lookup, never calendar state.
export function createCalendarCardRenderer(laneOf, groupChannels) {
    /** Аватар канала: первая буква названия на его цвете (в узкой карточке — без буквы, только кружок). */
    function channelAvatar(channelId, size, letter = true) {
        const lane = laneOf(channelId);
        const av = el('span', { className: `cal-avatar is-${size}`, textContent: letter ? (lane.title || '?').trim().charAt(0).toUpperCase() : '', title: lane.title, 'aria-hidden': 'true' });
        av.style.setProperty('--c', lane.color);
        av.style.setProperty('--ink', inkOn(lane.color));
        return av;
    }

    /** Аватары группы внахлёст: до трёх каналов и «+N». */
    function avatarStack(post, size, letter = true) {
        const ids = groupChannels(post);
        const shown = ids.slice(0, 3).map(id => channelAvatar(id, size, letter));
        if (ids.length > 3) shown.push(el('span', { className: `cal-avatar-more is-${size}`, textContent: `+${ids.length - 3}` }));
        return el('span', { className: 'cal-avatars', title: ids.length > 1 ? `в ${ids.length} каналах` : '' }, ...shown);
    }

    /** Содержимое карточки по ширине — как в утверждённом макете (cards-mock.html):
     *  полная — миниатюра во всю высоту, время, сразу за ним аватар канала, справа прогноз или «повтор», текст, при ошибке — причина под заголовком;
     *  средняя — первая строка: миниатюра 24, время, точка статуса, аватар справа; вторая: текст во всю ширину (при ошибке — «ошибка»);
     *  пилюля — время и точка статуса, без аватара. */
    function fillCard(card, post, mode, rows = false) {
        const lane = laneOf(post.channel);
        const past = isPast(post);
        const when = el('b', { className: 'cal-when', textContent: hhmm(post.at * 1000) });
        const dot = mode === 'full' ? null : statusDot(post);
        const avatars = mode === 'pill' ? null : avatarStack(post, mode === 'full' ? 'lg' : 'sm', mode === 'full');
        const meta = mode === 'full' && !rows && post.duplicate ? el('span', { className: 'cal-dup', textContent: 'повтор', title: 'Похожий пост уже выходил' })
            : mode === 'full' && !rows && post.forecast && !past ? el('span', { className: 'cal-forecast', textContent: `≈${fmtViews(post.forecast)}`, title: 'Прогноз просмотров по часу канала' })
            : null;
        const head = el('span', { className: 'cal-card-row' }, when, ...(dot ? [dot] : []), ...(avatars ? [avatars] : []), el('span', { className: 'cal-spacer' }), ...(meta ? [meta] : []));
        const failed = post.status === 'failed';
        const title = el('span', { className: 'cal-text', textContent: cleanCaption(post.text) });
        const reason = failed && post.error && mode === 'full' ? el('span', { className: 'cal-err', textContent: post.error }) : null;
        if (mode === 'mid') {
            // средняя: миниатюра и первая строка в одном ряду, текст — во всю ширину под ними
            const top = el('span', { className: 'cal-card-top' }, cardMedia(post, mode), head);
            card.replaceChildren(top, el('span', { className: 'cal-text', textContent: failed ? 'ошибка' : (cleanCaption(post.text)) }));
        } else if (mode === 'pill') {
            card.replaceChildren(el('span', { className: 'cal-card-body' }, head));
        } else {
            const body = el('span', { className: 'cal-card-body' }, head, title, ...(reason ? [reason] : []));
            card.replaceChildren(cardMedia(post, mode), body);
        }
        card.dataset.mode = mode;
        card.dataset.status = post.status;
        card.classList.toggle('is-past', past);
        card.classList.toggle('is-duplicate', !!post.duplicate);
        card.style.setProperty('--c', lane.color);
        const groupN = groupChannels(post).length;
        setAttrs(card, {
            'aria-label': `Пост, ${dayName(post.at * 1000)} ${hhmm(post.at * 1000)}, ${STATUS_SHORT[post.status] || post.status}${groupN > 1 ? `, в ${groupN} каналах` : `, ${lane.title}`}${post.duplicate ? ', похожий пост уже выходил' : ''}`,
            title: `${lane.title}${groupN > 1 ? ` и ещё ${groupN - 1}` : ''} · ${whenLabel(post.at * 1000)}\n${(post.full_text || post.text || '').slice(0, 200)}`
        });
    }
    return { channelAvatar, fillCard };
}
