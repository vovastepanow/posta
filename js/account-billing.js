import { $, api, ask, DEBUG_MODE, el, log, pluralRu } from './core.js';
import { formatDate, table, status, busy } from './account-ui.js';

// ---- Тариф, баланс в рублях и приглашения ----

const billing = { info: null };
const rub = n => `${Number(n).toLocaleString('ru-RU', { maximumFractionDigits: 2 })} ₽`;
const plural = (n, forms) => `${n} ${pluralRu(n, ...forms)}`;
const CHANNELS = ['канал', 'канала', 'каналов'];
const POSTS = ['пост', 'поста', 'постов'];
const DAYS = ['день', 'дня', 'дней'];

/** Цена своего тарифа — та же формула, что billing_custom_price на сервере (сервер при покупке считает сам). */
function customPrice(c, channels, perDay) {
    return c.base + c.channel * Math.max(0, channels - 1) + c.posts_step_price * Math.ceil(Math.max(0, perDay - c.posts_step) / c.posts_step);
}

// Подписи бирок — как в лендинге
const PLAN_TAGS = {
    free: { desc: 'Лента лучших постов по вашей теме', unit: 'навсегда' },
    trial: { desc: 'Неделя Автопилота', unit: 'один раз · 7 дней' },
    autopilot: { desc: 'Тренды сразу, посты в 1 клик', unit: 'в месяц · как две чашки кофе', main: true, badge: 'Выбор админов' },
    network: { desc: 'До 5 каналов на разных площадках', unit: 'в месяц' }
};

/** Подвесная бирка «390,–₽» из лендинга. */
function priceTag(plan, copy) {
    const [whole, frac] = String(plan.price).split('.');
    return el('div', { className: 'tag-slot' }, el('div', { className: 'htag-wrap' }, el('div', { className: `htag${copy.main ? ' red' : ''}` },
        el('div', { className: 'htag-in' }, el('span', { className: 'hole' }),
            el('span', { className: 'ik-name', textContent: plan.tag }),
            copy.desc ? el('span', { className: 'ik-desc', textContent: copy.desc }) : null,
            el('span', { className: 'ik-price' }, whole, el('sup', { textContent: frac ? `,${frac}` : ',–' }), el('span', { className: 'rub', textContent: 'P', ariaLabel: 'рублей' })),
            el('span', { className: 'ik-unit', textContent: copy.unit || (plan.price ? `за ${plural(plan.days, DAYS)}` : 'навсегда') })))));
}

function renderBilling(info) {
    billing.info = info;
    const p = info.plan;
    const stat = (value, label) => el('div', { className: 'account-stat' }, el('strong', { textContent: String(value) }), el('span', { textContent: label }));
    $('billing-summary').replaceChildren(stat(rub(info.balance), 'на балансе'), stat(p.title, p.until ? `тариф до ${formatDate(p.until)}` : 'тариф'),
        stat(`${info.usage.day} / ${p.posts_per_day}`, 'постов за сутки'), stat(`${info.usage.hour} / ${p.posts_per_hour}`, 'постов за час'));
    $('billing-plan-note').textContent = `${plural(p.channels, CHANNELS)}, до ${plural(p.posts_per_day, POSTS)} в день${p.schedule ? ', отложенные посты' : ', только публикация сразу'}.`
        + (info.enforce ? '' : ' Лимиты пока не ограничивают публикацию — включатся вместе с приёмом оплаты.');

    $('billing-plans').replaceChildren(...info.plans.map(plan => {
        const isCurrent = plan.id === p.id;
        // Разовый «Хот-дог» после первой покупки не продаётся — вместо кнопки пояснение
        const buy = !plan.price ? null : !plan.available ? el('p', { className: 'muted', textContent: 'Только один раз, до первой покупки тарифа.' })
            : el('button', { type: 'button', className: isCurrent ? 'account-secondary' : 'primary-button', textContent: isCurrent ? 'Продлить' : 'Купить',
                onclick: e => buyPlan(e.currentTarget, { plan: plan.id }, plan.title, plan.price) });
        const copy = PLAN_TAGS[plan.id] || {};
        const badge = isCurrent ? 'Ваш тариф' : copy.badge;
        return el('div', { className: `billing-plan${copy.main ? ' is-main' : ''}${isCurrent ? ' is-current' : ''}` },
            badge ? el('span', { className: 'billing-plan-badge', textContent: badge }) : null,
            el('h4', { textContent: plan.title }),
            priceTag(plan, copy),
            el('ul', {}, el('li', { textContent: plural(plan.channels, CHANNELS) }), el('li', { textContent: `до ${plural(plan.posts_per_day, POSTS)} в день, ${plan.posts_per_hour} в час` }),
                el('li', { textContent: plan.schedule ? 'Отложенные посты' : 'Только публикация сразу' })), buy);
    }));

    const c = info.custom;
    Object.assign($('billing-channels'), { max: c.max_channels });
    Object.assign($('billing-posts'), { min: c.posts_step, max: c.max_posts_per_day, step: c.posts_step });
    renderCustomQuote();

    const r = info.referral;
    const link = `${location.origin}${location.pathname}?ref=${encodeURIComponent(r.code)}`;
    $('billing-ref-link').textContent = link;
    $('billing-ref-copy').onclick = async e => {
        const button = e.currentTarget;
        try {
            await navigator.clipboard.writeText(link);
            button.textContent = 'Скопировано';
        } catch { button.textContent = 'Не удалось'; }
        clearTimeout(button._copyTimer);
        button._copyTimer = setTimeout(() => { button.textContent = 'Скопировать'; }, 1500);
    };
    $('billing-ref-about').textContent = `Друг заходит по ссылке и оплачивает любой тариф — вам на баланс ${r.percent}% от суммы, с каждой его оплаты. Ссылка работает для новых пользователей.`;
    $('billing-ref-stats').replaceChildren(stat(r.invited, 'пришли по ссылке'), stat(r.paid, 'оплатили'), stat(rub(r.earned), 'заработано'));

    $('billing-ledger').replaceChildren(table(['Когда', 'Сумма', 'Операция', 'Подробности'], info.ledger.map(o => [formatDate(o.at),
        el('span', { className: o.amount > 0 ? 'billing-amount-plus' : '', textContent: `${o.amount > 0 ? '+' : ''}${rub(o.amount)}` }), o.kind, o.note || '—']), 'Операций пока не было.'));
}

function renderCustomQuote() {
    const info = billing.info;
    if (!info) return;
    const [channels, perDay] = [Number($('billing-channels').value), Number($('billing-posts').value)];
    $('billing-channels-out').textContent = channels;
    $('billing-posts-out').textContent = `${perDay} (до ${Math.max(1, Math.ceil(perDay / info.custom.hour_share))} в час)`;
    const price = customPrice(info.custom, channels, perDay);
    $('billing-custom-price').textContent = `${rub(price)} / ${info.period_days} дней`;
    // Готовый тариф, который даёт не меньше и стоит дешевле, — подсказываем честно
    const cheaper = info.plans.find(p => !p.once && p.price > 0 && p.price < price && p.channels >= channels && p.posts_per_day >= perDay);
    $('billing-custom-hint').textContent = cheaper ? `«${cheaper.title}» даст не меньше и выйдет дешевле: ${rub(cheaper.price)}.` : '';
}

async function buyPlan(button, body, title, price) {
    const balance = billing.info?.balance ?? 0;
    if (!(await ask(`С баланса (сейчас ${rub(balance)}). Если сейчас действует другой тариф, неиспользованный остаток вернётся на баланс.`, { title: `Купить «${title}» за ${rub(price)}?`, ok: 'Купить' }))) return;
    await busy(button, 'billing-status', async () => {
        const d = await api('billing_buy', { body });
        status('billing-status', `Тариф «${d.plan.title}» действует до ${formatDate(d.plan.until)}. На балансе ${rub(d.balance)}.`);
        log(`Оплачен тариф «${d.plan.title}».`);
        await loadBilling();
    });
}

export async function loadBilling() {
    try { renderBilling(await api('billing_info')); }
    catch (error) { status('billing-status', `Не удалось загрузить тариф: ${error.message}`); }
}

export function initializeBilling() {
    ['billing-channels', 'billing-posts'].forEach(id => $(id).addEventListener('input', renderCustomQuote));
    $('billing-custom').addEventListener('submit', e => {
        e.preventDefault();
        if (!billing.info) return;
        const [channels, perDay] = [Number($('billing-channels').value), Number($('billing-posts').value)];
        buyPlan(e.submitter, { plan: 'custom', channels, posts_per_day: perDay }, 'Свой тариф', customPrice(billing.info.custom, channels, perDay));
    });
}

/** Ссылка-приглашение ?ref=код: засчитываем и убираем код из адреса. */
export async function consumeReferralLink() {
    const url = new URL(location.href);
    const code = url.searchParams.get('ref');
    if (!code || DEBUG_MODE) return;
    url.searchParams.delete('ref');
    history.replaceState(null, '', url);
    try {
        const d = await api('referral_bind', { body: { code } });
        if (d.bound) log('Вы пришли по приглашению — спасибо! Пригласивший получит бонус, когда вы оплатите тариф.');
    } catch { /* приглашение не главное: молча */ }
}
