import { el } from './core.js';

export const STATUS = {
    queued: 'В очереди: уйдёт в свой срок', sending: 'Отправляется…', failed: 'Не вышел', telegram: 'В «Отложенных» Telegram: уйдёт само', sent: 'Опубликован'
};
export const STATUS_SHORT = { queued: 'в очереди', sending: 'отправляется', failed: 'не вышел', telegram: 'в «Отложенных» Telegram', sent: 'опубликован' };
const BADGE = { sent: ['вышел', 'ok'], failed: ['ошибка', 'danger'], telegram: ['отложен в TG', 'blue'], sending: ['отправляется', 'accent'] };

export const MONTHS_SHORT = ['янв', 'фев', 'мар', 'апр', 'май', 'июн', 'июл', 'авг', 'сен', 'окт', 'ноя', 'дек'];
export const WEEK_SHORT = ['пн', 'вт', 'ср', 'чт', 'пт', 'сб', 'вс'];   // неделя с понедельника
export const MONTHS_GEN = ['января', 'февраля', 'марта', 'апреля', 'мая', 'июня', 'июля', 'августа', 'сентября', 'октября', 'ноября', 'декабря'];

export const pad = n => String(n).padStart(2, '0');
export const hhmm = ms => { const d = new Date(ms); return `${pad(d.getHours())}:${pad(d.getMinutes())}`; };
export const dayName = ms => { const d = new Date(ms); return `${WEEK_SHORT[(d.getDay() + 6) % 7]} ${d.getDate()} ${MONTHS_GEN[d.getMonth()]}`; };
export const whenLabel = ms => `${dayName(ms)}, ${hhmm(ms)}`;

export const isPast = post => post.status === 'sent' || post.at * 1000 < Date.now();

/** Значок статуса: одинаковый во всех видах и в панели; queued значка не имеет. */
export function statusBadge(post, compact = false) {
    const spec = BADGE[post.status];
    if (!spec) return null;
    if (compact) return el('i', { className: `cal-status-dot is-${spec[1]}`, role: 'img', 'aria-label': STATUS[post.status], title: STATUS[post.status] });   // узкая колонка — кружок 14 px
    const badge = el('span', { className: `cal-badge is-${spec[1]}`, textContent: spec[0] });
    setAttrs(badge, { role: 'img', 'aria-label': STATUS[post.status], title: STATUS[post.status] });
    return badge;
}

/** Атрибуты data-* и aria-* задаются через setAttribute: свойства в el() для них не работают. */
export function setAttrs(node, attrs) {
    for (const [key, value] of Object.entries(attrs)) node.setAttribute(key, String(value));
    return node;
}

/** Просмотры: «3,1 тыс.» или число. */
export function fmtViews(n) { return n >= 1000 ? `${(n / 1000).toFixed(1).replace('.', ',')} тыс.` : String(n); }
