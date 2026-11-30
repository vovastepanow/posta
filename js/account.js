// account.js — личный кабинет: профиль, соцсети (VK на весь сайт, бот и аккаунт Telegram), «Мои данные и куки», базы данных.
import { initializeNetworks, loadNetworks } from './networks.js';
import { $, ask, DEBUG_MODE, api, apiUrl, el, log, onTabOpen, pluralRu, switchTab } from './core.js';
import { initializeDatabases, loadDatabaseOptions, openPoolRecordEditor } from './account-database.js';
import { pickDateTime } from './date-picker.js';
import { createPoller } from './account-poll.js';
import { formatDate, files, status, revealable, busy } from './account-ui.js';
import { renderPrivacy } from './account-privacy.js';
import { loadBilling, initializeBilling } from './account-billing.js';
import { loadApiToken, initializeApiToken } from './account-api.js';
export { consumeReferralLink } from './account-billing.js';

const VK_MESSAGES = { signed_in: 'Вход через VK выполнен.', connected: 'VK подключён.', misconfigured: 'Настройте VK_CLIENT_ID и адрес сайта на сервере.', error: 'Не удалось подключить VK. Проверьте настройки OAuth и журнал приложения.' };
const COLLECTIONS = { liked: 'Нравится', disliked: 'Не нравится', undecided: 'Не знаю', complaints: 'Жалобы' };
const sections = {};
export const adminSections = {};   // загрузчики разделов админки; радар добавляет свой
let current = 'profile';
let adminCurrent = 'control';
let vkMessage = '';
const qrPoll = createPoller();
const loginPoll = createPoller();
let telegramUserConnected = false;
let telegramAccountLoaded = false;
let telegramAuthDone = null;
let telegramAuthModal = null;

/** Открыть красивый вход из карточки недоступного большого видео. */
export async function openTelegramAuth(onConnected = null) {
    if (!telegramAccountLoaded) await loadAccount();
    if (telegramUserConnected) { onConnected?.(); return; }
    telegramAuthDone = onConnected;
    const card = $('tgu-card');
    if (!card || !telegramAuthModal) return openAccountSection('social');
    $('telegram-auth-slot').append(card);
    telegramAuthModal.hidden = false;
    document.body.classList.add('telegram-auth-open');
    $('telegram-auth-close').focus();
}

function closeTelegramAuth() {
    if (!telegramAuthModal || telegramAuthModal.hidden) return;
    $('tgu-card-anchor').append($('tgu-card'));
    telegramAuthModal.hidden = true;
    document.body.classList.remove('telegram-auth-open');
    telegramAuthDone = null;
}

function telegramAuthSuccess() {
    const done = telegramAuthDone;
    if (!done) return;
    closeTelegramAuth();
    done();
}

export function openAccountSection(name) {
    current = name;
    if (!$('account-tab').classList.contains('active')) return switchTab('account-tab');   // покажет текущий раздел сама
    document.querySelectorAll('[data-account-section]').forEach(b => b.classList.toggle('is-active', b.dataset.accountSection === name));
    document.querySelectorAll('.account-section').forEach(s => { s.hidden = s.dataset.section !== name; });
    sections[name]?.();
}

export function openAdminSection(name) {
    adminCurrent = name;
    if (!$('admin-tab').classList.contains('active')) return switchTab('admin-tab');   // покажет текущий раздел сама
    document.querySelectorAll('[data-admin-nav]').forEach(b => b.classList.toggle('is-active', b.dataset.adminNav === name));
    document.querySelectorAll('.admin-section').forEach(s => { s.hidden = s.dataset.adminSection !== name; });
    adminSections[name]?.();
}

/** Вкладка «Админка» — только владелец: управление, радар, базы данных, куки. */
export function initializeAdminTab() {
    $('admin-tab').hidden = false;
    document.querySelector('.tab-btn[data-tab="admin-tab"]').hidden = false;
    document.querySelectorAll('[data-admin-nav]').forEach(b => b.addEventListener('click', () => openAdminSection(b.dataset.adminNav)));
    adminSections.users = loadAdminUsers;
    $('admin-users-search').onsubmit = e => { e.preventDefault(); loadAdminUsers(); };
    $('admin-users-registration').onchange = async e => {
        const checkbox = e.currentTarget;
        checkbox.disabled = true;
        try {
            await api('admin_tunables_save', { body: { values: { registration: checkbox.checked } } });
        } catch (error) {
            checkbox.checked = !checkbox.checked;
            status('admin-users-note', error.message);
        } finally { checkbox.disabled = false; }
    };
    onTabOpen('admin-tab', () => openAdminSection(adminCurrent));
}

let adminUsersVersion = 0;
async function loadAdminUsers() {
    const version = ++adminUsersVersion;
    const target = $('admin-users-list');
    status('admin-users-note', 'Загрузка…');
    try {
        const data = await api('admin_users', { params: { q: $('admin-users-query').value } });
        if (version !== adminUsersVersion) return;
        $('admin-users-registration').checked = data.registration;
        target.replaceChildren(...data.users.map(u => {
            const methods = [u.telegram && 'Telegram', u.vk && 'VK'].filter(Boolean).join(' · ');
            const action = !u.owner && u.sessions > 0 ? el('button', { type: 'button', className: 'account-secondary', textContent: 'Завершить сессии' }) : null;
            if (action) action.onclick = async () => {
                if (!await ask('Завершить все активные сессии этого пользователя?')) return;
                await busy(action, 'admin-users-note', async () => {
                    await api('admin_user_logout', { body: { id: u.id } });
                    await loadAdminUsers();
                });
            };
            return el('div', { className: 'admin-action' }, el('div', {},
                el('strong', { textContent: u.login || methods || 'Пользователь' }),
                el('p', { className: 'account-muted', textContent: [u.owner ? 'Администратор' : 'Пользователь', methods, 'ID: ' + u.id].filter(Boolean).join(' · ') }),
                el('p', { className: 'account-muted', textContent: 'Создан: ' + formatDate(u.created_at) + ' · Последний вход: ' + formatDate(u.last_seen) + ' · Сессии: ' + u.sessions })), action);
        }));
        status('admin-users-note', data.users.length ? 'Показано: ' + data.users.length + ' (до 100). Для уточнения используйте поиск.' : 'Пользователи не найдены.');
    } catch (error) {
        if (version === adminUsersVersion) status('admin-users-note', error.message);
    }
}

// ---- Профиль ----

function renderProfile(info) {
    const counts = info.counts || {};
    const votes = Object.values(counts).reduce((a, b) => a + b, 0);
    const stat = (value, label) => el('div', { className: 'account-stat' }, el('strong', { textContent: String(value) }), el('span', { textContent: label }));
    const copy = el('button', { type: 'button', className: 'account-secondary', textContent: 'Скопировать ID' });
    copy.onclick = async () => {
        copy.textContent = await navigator.clipboard.writeText(info.user_id).then(() => 'Скопировано', () => 'Не удалось скопировать');
        setTimeout(() => { copy.textContent = 'Скопировать ID'; }, 1500);
    };
    const body = $('account-profile-body');
    body.classList.remove('is-loading', 'status-msg');
    body.replaceChildren(
        el('div', { className: 'account-profile-head' }, el('div', { className: 'account-avatar', textContent: info.user_id.slice(0, 2).toUpperCase(), ariaHidden: 'true' }),
            el('div', {}, el('h3', { textContent: 'Ваш профиль' }), el('p', { className: 'account-muted' }, 'ID ', revealable(info.user_id)),
                el('p', { className: 'account-muted', textContent: `Тема поиска: «${info.topic}» · последний заход: ${formatDate(info.last_seen)}` })), copy),
        el('div', { className: 'account-stats' }, stat(info.pool, `${pluralRu(info.pool, 'запись', 'записи', 'записей')} ждёт оценки`), stat(votes, pluralRu(votes, 'оценка', 'оценки', 'оценок')),
            ...Object.entries(COLLECTIONS).map(([k, label]) => stat(counts[k] ?? 0, label))),
        authDialogButton(info.auth?.logged_in ? 'Настройки входа и выход' : 'Войти или зарегистрироваться'),
        ...(info.auth?.logged_in ? [] : [el('p', { className: 'account-muted', textContent: info.auth?.guest ? "Гостевой профиль доступен до суток. Зарегистрируйтесь, чтобы сохранить его." : "Профиль привязан к этому браузеру." })]));
}

// ---- Вход: единственное окно, вызываемое кнопкой ----
function authDialogButton(label) {
    const button = el('button', { type:'button', className:'primary-button', textContent:label });
    button.setAttribute('data-open-auth','');
    return button;
}

const authField = (label, props) => el('label', {}, el('span', { textContent: label }), el('input', { required: true, ...props }));
const authStatus = text => { const node=$('auth-status'); if(node) node.textContent=text; };
export function cancelAuthPolling() { loginPoll.stop(); }

/** Форма логина и пароля: задать (create) или сменить (change). Логин — почта, телефон или ник. */
function credentialsForm(auth) {
    const login = authField('Логин — почта, телефон или ник', { name: 'username', autocomplete: 'username', value: auth.login || '', placeholder: 'name@mail.ru или +7 999 123-45-67', maxLength: 254 });
    const current = auth.has_password ? authField('Текущий пароль', { type: 'password', autocomplete: 'current-password' }) : null;
    const password = authField(auth.has_password ? 'Новый пароль' : 'Пароль', { type: 'password', autocomplete: 'new-password', minLength: 8, placeholder: 'Не короче 8 знаков' });
    const form = el('form', { className: 'telegram-form auth-form' }, login, current, password,
        el('button', { className: 'primary-button', type: 'submit', textContent: auth.has_password ? 'Сохранить' : 'Создать вход' }));
    form.addEventListener('submit', e => { e.preventDefault(); busy(e.submitter, 'auth-status', async () => {
        const d = await api('credentials_save', { body: { login: login.lastChild.value, password: password.lastChild.value, current: current?.lastChild.value ?? '' } });
        log(auth.has_password ? `Вход: логин и пароль обновлены (${d.login}).` : `Вход: создан логин ${d.login}. По нему можно войти с любого устройства.`);
        await loadAccount();
        authStatus(auth.has_password ? 'Сохранено. Другие устройства вышли из профиля.' : `Готово: входите по логину ${d.login} и паролю.`);
    }); });
    return form;
}

function passwordLoginForm() {
    const login = authField('Логин', { name: 'username', autocomplete: 'username', placeholder: 'Почта, телефон или ник' });
    const password = authField('Пароль', { type: 'password', autocomplete: 'current-password', placeholder: 'Введите пароль' });
    const form = el('form', { className: 'telegram-form auth-form' }, login, password, el('button', { className: 'primary-button', type: 'submit', textContent: 'Войти' }));
    form.addEventListener('submit', e => { e.preventDefault(); busy(e.submitter, 'auth-status', async () => {
        authStatus('Проверяю…');
        await api('password_login', { body: { login: login.lastChild.value, password: password.lastChild.value } });
        location.reload();
    }); });
    return form;
}

function registerForm() {
    const login = authField('Логин', { name: 'username', autocomplete: 'username', placeholder: 'Ник или адрес почты', maxLength: 254 });
    const password = authField('Пароль', { type: 'password', autocomplete: 'new-password', minLength: 12, placeholder: 'От 12 знаков' });
    const confirm = authField('Повторите пароль', { type: 'password', autocomplete: 'new-password', minLength: 12 });
    const form = el('form', { className: 'telegram-form auth-form' }, login, password, confirm,
        el('p', { className: 'account-muted', textContent: 'Сохраните пароль в менеджере паролей. Почта и телефон пока не подтверждаются и не используются для восстановления.' }),
        el('button', { type: 'submit', className: 'primary-button', textContent: 'Зарегистрироваться' }));
    form.addEventListener('submit', e => {
        e.preventDefault();
        if (password.lastChild.value !== confirm.lastChild.value) return authStatus('Пароли не совпадают.');
        busy(e.submitter, 'auth-status', async () => {
            await api('password_register', { body: { login: login.lastChild.value, password: password.lastChild.value } });
            location.reload();
        });
    });
    return form;
}

/** Вход через Telegram: ссылка на бота, затем раз в 2 с спрашиваем, подтвердил ли человек вход (не дольше 10 минут). */
function telegramLoginButton(label) {
    const button = el('button', { type: 'button', className: 'auth-telegram-button' }, el('span',{className:'auth-telegram-icon',textContent:'➤',ariaHidden:'true'}), label);
    button.onclick = () => busy(button, 'auth-status', async () => {
        const attempt = loginPoll.begin();
        const { url, token } = await api('login_start', { body: null });
        if (!attempt.current()) return;
        // Always provide a real link: asynchronous popup opening can be blocked.
        const link = el('a', { href: url, target: '_blank', rel: 'noopener noreferrer', className: 'auth-telegram-button', textContent: 'Открыть Telegram' });
        const cancel = el('button', { type: 'button', className: 'account-secondary', textContent: 'Отмена' });
        const statusNode=$('auth-status');
        if(!statusNode) { loginPoll.stop(); return; }
        statusNode.replaceChildren(el('p', {textContent:'Откройте бота, нажмите «Старт» и «Подтвердить вход». Затем вернитесь сюда — вход завершится автоматически.'}), link, cancel);
        const deadline = Date.now() + 600000;
        const stop = text => { if (!attempt.current()) return; loginPoll.stop(); button.hidden = false; authStatus(text); };
        cancel.onclick = () => stop('');
        button.hidden = true;
        attempt.run(async current => {
            if (Date.now() > deadline) return stop('Время на вход вышло, попробуйте ещё раз.');
            const d = await api('login_status', { params: { token } }).catch(() => null);
            if (!current()) return;
            if (d?.status === 'done') { loginPoll.stop(); location.reload(); }
            else if (d?.status === 'expired') stop('Время на вход вышло, попробуйте ещё раз.');
        });
    });
    return button;
}

function logoutButton(label, action, question) {
    const button = el('button', { type: 'button', className: 'account-secondary', textContent: label });
    button.onclick = async () => (await ask(question)) && busy(button, 'auth-status', async () => { await api(action, { body: null }); location.reload(); });
    return button;
}

let vkSDKPromise;
function vkLoginWidget() {
    const container = el('div', { className: 'vk-login-widget' });
    (async () => {
        try {
            const config = await api('vk_login_prepare', { body: null });
            if (!vkSDKPromise) vkSDKPromise = new Promise((resolve, reject) => {
                const script = document.createElement('script');
                script.src = 'https://unpkg.com/@vkid/sdk@2/dist-sdk/umd/index.js';
                script.onload = () => window.VKIDSDK ? resolve(window.VKIDSDK) : reject(new Error('VK ID SDK не загрузился.'));
                script.onerror = () => reject(new Error('Не удалось загрузить виджет VK ID.'));
                document.head.append(script);
            });
            const vk = await vkSDKPromise;
            vk.Config.init({ app: Number(config.app), redirectUrl: config.redirect_url, state: config.state,
                codeChallenge: config.code_challenge, mode: vk.ConfigAuthMode.Redirect });
            new vk.OneTap().render({ container }).on(vk.WidgetEvents.ERROR, () => authStatus('Не удалось запустить вход через VK. Попробуйте ещё раз.'));
        } catch (error) { authStatus(error.message); }
    })();
    return container;
}

/** Блок «Вход» в карточке профиля. Не вошёл — создать вход или войти; вошёл — способы входа, смена пароля, выход. */
export function renderAuth(auth) {
    loginPoll.stop();
    const status = el('p', { id: 'auth-status', className: 'account-muted', role: 'status' });
    if (!auth.logged_in && auth.no_profile) {
        const panel = el('div', { className: 'public-auth-form' });
        const title = el('h2', { textContent: 'Вход в Posta' });
        const description = el('p', {className:'account-muted',textContent:'Сохраняйте подборки и публикуйте контент'});
        const toggle = el('button', { type: 'button', className: 'auth-switch', textContent: 'Создать аккаунт' });
        const telegram = telegramLoginButton('Продолжить через Telegram');
        if (!auth.tg_configured) { telegram.disabled=true; telegram.title='Бот авторизации ещё не настроен'; }
        const vk = auth.vk_configured ? el('button',{type:'button',className:'auth-switch auth-vk-alternative',textContent:'Войти через VK ID',onclick: e=>e.currentTarget.replaceWith(vkLoginWidget())}) : null;
        let registering = false;
        const render = () => {
            loginPoll.stop();
            title.textContent = registering ? 'Регистрация в Posta' : 'Вход в Posta';
            description.textContent = registering ? 'Создайте аккаунт, чтобы сохранить свой контент.' : 'Сохраняйте подборки и публикуйте контент';
            toggle.textContent = registering ? 'Уже есть аккаунт? Войти' : 'Нет аккаунта? Зарегистрироваться';
            status.textContent = '';
            if (telegram) telegram.hidden=false;
            panel.replaceChildren(registering ? registerForm() : passwordLoginForm());
        };
        toggle.onclick = () => { registering = !registering; render(); };
        render();
        return el('div', { className: 'auth-box public-auth-box' }, title, description,
            telegram, el('p',{className:'auth-tg-caption',textContent:!auth.tg_configured?'Вход через Telegram пока не настроен.':auth.registration?'При первом входе аккаунт создаётся автоматически':'Вход через Telegram доступен существующим пользователям.'}),
            el('div',{className:'auth-divider',textContent:'или по логину и паролю'}), panel,
            auth.registration ? toggle : el('p', { className: 'account-muted', textContent: 'Регистрация новых профилей сейчас отключена.' }), vk, status);
    }
    if (!auth.logged_in) {
        return el('div', { className: 'auth-box' },
            el('h4', { textContent: 'Вход' }),
            auth.vk_configured ? vkLoginWidget() : null,
            el('p', { className: 'account-muted', textContent: 'Профиль привязан только к этому браузеру. Создайте логин и пароль, чтобы не потерять оценки и баланс и открывать профиль с других устройств.' }),
            el('div', { className: 'auth-grid' },
                el('div', { className: 'auth-col' }, el('strong', { textContent: 'Новый вход для этого профиля' }), credentialsForm(auth)),
                el('div', { className: 'auth-col' }, el('strong', { textContent: 'Уже есть профиль' }), passwordLoginForm(),
                    auth.tg_configured ? telegramLoginButton('Войти через Telegram') : null)),
            status);
    }
    const tg = auth.telegram ? `${auth.tg_name}${auth.tg_username ? ` (@${auth.tg_username})` : ''}`.trim() || 'привязан' : '';
    const change = el('details', { className: 'auth-change' }, el('summary', { textContent: 'Сменить логин или пароль' }), credentialsForm(auth));
    return el('div', { className: 'auth-box' },
        el('h4', { textContent: 'Вход' }),
        el('div', { className: 'auth-methods' },
            el('p', { className: 'account-muted' }, 'Логин и пароль: ', auth.login ? el('strong', { textContent: auth.login }) : el('span', { className: 'queue-error', textContent: 'не заданы' })),
            el('p', { className: 'account-muted' }, 'Telegram: ', tg ? el('strong', { textContent: tg }) : 'не привязан'),
            el('p', { className: 'account-muted' }, 'VK ID: ', auth.vk ? 'привязан' : 'не привязан')),
        !auth.vk && auth.vk_configured ? vkLoginWidget() : null,
        ...(auth.login ? [change] : [
            el('p', { className: 'auth-warning', textContent: 'Задайте логин и пароль — это запасной вход: если Telegram не работает или бот недоступен, войдёте по ним.' }),
            credentialsForm(auth)]),
        el('div', { className: 'tgu-actions' },
            !auth.telegram && auth.tg_configured ? telegramLoginButton('Привязать Telegram') : null,
            logoutButton('Выйти', 'logout', 'Выйти из профиля в этом браузере? Вернуться можно по логину и паролю или через Telegram.'),
            auth.sessions > 1 ? logoutButton('Выйти на всех устройствах', 'logout_all', `Закрыть все входы в профиль (${auth.sessions})? Войти снова можно по логину и паролю или через Telegram.`) : null),
        status);
}

function renderExposure(info) {
    const exposed = info.exposed || [];
    $('account-exposure').hidden = !exposed.length;
    if (exposed.length) $('account-exposure').replaceChildren(el('strong', { textContent: 'Защита данных не работает' }),
        el('p', { className: 'account-muted', textContent: `Apache не читает .htaccess, поэтому по HTTP отдаются служебные файлы: ${exposed.join(', ')}. Это каталог источников, история оценок и сам репозиторий (.git) — их может скачать любой, кто видит сайт в сети. Токены ботов на диске зашифрованы. Чтобы закрыть всё, выполните один раз в терминале:` }),
        el('code', { className: 'account-command', textContent: info.fix_command }));
}

// ---- Соцсети ----

async function loadVkStatus() {
    try {
        const d = await api('vk_oauth_status');
        $('vk-oauth-button').textContent = d.connected ? 'Переподключить VK' : 'Подключить VK';
        const callback = d.redirect_uri ? ` Адрес возврата для настроек VK: ${d.redirect_uri}` : '';
        status('vk-oauth-status', vkMessage || (!d.configured ? `Для OAuth задайте VK_CLIENT_ID и POSTA_PUBLIC_URL на сервере.${callback}` : d.connected ? `VK подключён${d.user_id ? ` · ID ${d.user_id}` : ''}.` : `Подключите VK, чтобы подбирать паблики.${callback}`));
        vkMessage = '';
    } catch (error) { status('vk-oauth-status', `Статус VK недоступен: ${error.message}`); }
}

/** После возврата с VK ID в адресе ?vk=<результат>: показать и убрать из адреса. */
export function consumeVkRedirectResult() {
    const result = new URLSearchParams(location.search).get('vk');
    if (!result) return false;
    const url = new URL(location.href);
    url.searchParams.delete('vk');
    url.hash = '';
    history.replaceState({}, '', url);
    status('vk-oauth-status', vkMessage = VK_MESSAGES[result] || VK_MESSAGES.error);
    return true;
}

let channelList = [];

/** Каналы Telegram: основной помечен, у остальных «Сделать основным» и «Отключить»; затем выбор бота для нового канала. */
/** Кнопка очереди: run() — запрос к серверу (undefined — действие отменено пользователем), потом обновляем список. */
function queueButton(text, run, done) {
    const button = el('button', { type: 'button', className: 'account-secondary', textContent: text });
    button.onclick = async () => {
        button.disabled = true;
        try {
            if (await run() !== undefined) log(done);
        } catch (error) {
            log(`Не удалось: ${error.message}`);
        }
        loadTelegramQueue();
    };
    return button;
}

const DAY_NAMES = ['Понедельник', 'Вторник', 'Среда', 'Четверг', 'Пятница', 'Суббота', 'Воскресенье'];

/** Расписание канала: слоты по дням недели, случайный сдвиг; часовой пояс берём из браузера. */
function openSchedule(channel) {
    const schedule = channel.schedule || {};
    const slots = schedule.slots || {};
    const fields = DAY_NAMES.map((name, i) => {
        const input = el('input', { type: 'text', value: (slots[String(i + 1)] || []).join(', '), placeholder: 'например 10:00, 14:00, 19:00', autocomplete: 'off' });
        input.dataset.day = String(i + 1);
        return el('label', { className: 'sched-day' }, el('span', { textContent: name }), input);
    });
    const copyMonday = el('button', { type: 'button', className: 'account-secondary', textContent: 'Как в пн' });
    copyMonday.onclick = () => {
        const monday = fields[0].querySelector('input').value;
        fields.slice(1, 5).forEach(field => { field.querySelector('input').value = monday; });   // вторник — пятница
    };
    const jitter = el('input', { type: 'number', min: '0', max: '30', step: '1', value: String(schedule.jitter ?? 0), ariaLabel: 'Случайный сдвиг, минут' });
    const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
    const message = el('p', { className: 'sched-error', role: 'status' });
    const save = el('button', { type: 'button', className: 'primary-button', textContent: 'Сохранить' });
    save.onclick = async () => {
        const days = {};
        for (const field of fields) {
            const input = field.querySelector('input');
            const times = input.value.split(',').map(t => t.trim()).filter(Boolean);
            if (times.length) days[input.dataset.day] = times;
        }
        save.disabled = true;
        message.textContent = '';
        try {
            const d = await api('channel_schedule_save', { body: { channel: channel.id, schedule: { tz: zone, jitter: Number(jitter.value) || 0, slots: days } } });
            renderTelegram(d.channels);
            renderChannelLimit(d.channels.length);
            log(`Расписание канала «${channel.title || channel.id}» сохранено.`);
            $('sched-panel').hidden = true;
        } catch (error) {
            message.textContent = error.message;
        } finally {
            save.disabled = false;
        }
    };
    $('sched-panel').replaceChildren(el('h4', { textContent: `Расписание: «${channel.title || channel.id}»` }),
        el('p', { className: 'account-muted', textContent: `Время по поясу ${zone}. Через запятую — несколько слотов в день; день без времени — без публикаций.` }),
        ...fields, el('label', { className: 'sched-day' }, el('span', { textContent: 'Случайный сдвиг, мин (0–30)' }), jitter),
        el('div', { className: 'sched-actions' }, copyMonday, save, el('button', { type: 'button', className: 'account-secondary', textContent: 'Закрыть', onclick: () => { $('sched-panel').hidden = true; } })),
        message);
    $('sched-panel').hidden = false;
}

const HASHTAG_MODES = { off: 'Хэштеги: нет', rubric: 'Хэштеги: рубрика', full: 'Хэштеги: рубрика, имя, формат' };

/** Хэштеги в постах канала: рубрика темы (#котики), имя (#дота) и вид поста (#видео) дописываются последней строкой. */
function hashtagSelect(channel) {
    const select = el('select', { className: 'account-secondary channel-hashtags', ariaLabel: 'Хэштеги в постах канала',
        title: 'Рубрика — по теме записи (#котики), имя — герой поста (#дота), формат — вид поста (#видео). Редактор покажет их перед отправкой.' },
        ...Object.entries(HASHTAG_MODES).map(([value, label]) => el('option', { value, textContent: label, selected: (channel.hashtags || 'off') === value })));
    select.onchange = async () => {
        select.disabled = true;
        try {
            const d = await api('channel_hashtags_save', { body: { channel: channel.id, mode: select.value } });
            renderTelegram(d.channels);
            log(`Канал «${channel.title || channel.id}»: ${HASHTAG_MODES[select.value].toLowerCase()}.`);
        } catch (error) {
            log(`Не удалось сохранить: ${error.message}`);
            select.disabled = false;
        }
    };
    return select;
}

function renderTelegram(channels) {
    window.dispatchEvent(new Event('posta:resources-changed'));
    channelList = channels || [];
    $('telegram-channels').hidden = !channelList.length;
    $('telegram-channels').replaceChildren(...channelList.map(c => el('div', { className: 'channel-row' },
        el('div', { className: 'channel-main' }, el('strong', { textContent: c.title || c.id }),
            c.username ? el('a', { href: `https://t.me/${c.username}`, target: '_blank', rel: 'noopener noreferrer', textContent: `@${c.username}` }) : el('span', { className: 'account-muted', textContent: 'канал без имени' }),
            el('span', { className: 'account-muted', textContent: `бот @${c.bot_username} · с ${formatDate(c.connected_at)}` })),
        el('div', { className: 'channel-actions' }, c.default ? el('span', { className: 'channel-default', textContent: 'по умолчанию' })
            : channelButton('Сделать основным', 'telegram_channel_default', c, `Основной канал: «${c.title || c.id}».`),
            el('button', { type: 'button', className: 'account-secondary', textContent: 'Расписание', onclick: () => openSchedule(c) }),
            hashtagSelect(c),
            channelButton('Отключить', 'telegram_disconnect', c, `Telegram: канал «${c.title || c.id}» отключён.`)))));
    renderBotChoice();
}

function channelButton(text, action, channel, done) {
    const button = el('button', { type: 'button', className: 'account-secondary', textContent: text });
    button.onclick = async () => {
        if (action === 'telegram_disconnect' && !(await ask('Бот и уже отправленные посты не затрагиваются.', { title: `Отключить канал «${channel.title || channel.id}»?`, ok: 'Отключить', danger: true }))) return;
        busy(button, 'telegram-status', async () => {
            const d = await api(action, { body: { channel: channel.id } });
            renderTelegram(d.channels);
            renderChannelLimit(d.channels.length);
            log(done);
            loadAccount();
        });
    };
    return button;
}

/** Выбор бота для нового канала: боты уже подключённых каналов или новый (тогда нужен токен). */
function renderBotChoice() {
    const bots = new Map();
    for (const c of channelList) if (!bots.has(c.bot_username)) bots.set(c.bot_username, c);
    $('telegram-bot').replaceChildren(...[...bots.values()].map(c => el('option', { value: c.id, textContent: `@${c.bot_username} (как у канала «${c.title || c.id}»)` })),
        el('option', { value: '', textContent: 'Новый бот (ввести токен)' }));
    $('telegram-bot-row').hidden = !channelList.length;
    syncTokenRow();
}

function syncTokenRow() {
    const newBot = !channelList.length || $('telegram-bot').value === '';
    $('telegram-token-row').hidden = !newBot;
    $('telegram-token').required = newBot;
}

/** Строка «Каналов: N из M по тарифу»; сверх тарифа — предупреждение (лимиты пока не проверяются). */
let channelLimitRequest = 0;
async function renderChannelLimit(count) {
    const request = ++channelLimitRequest;
    const box = $('telegram-channels-limit');
    const plan = await api('billing_info').then(b => b.plan, () => null);
    if (request !== channelLimitRequest) return;
    box.hidden = !plan;
    if (!plan) return;
    const over = count > plan.channels;
    box.textContent = `Каналов: ${count} из ${plan.channels} по тарифу «${plan.title}».` + (over ? ` Больше каналов, чем в тарифе: когда включатся лимиты, публиковать можно будет только в первые ${plan.channels}.` : '');
    box.classList.toggle('is-warning', over);
}

let telegramQueueRequest = 0;
async function loadTelegramQueue() {
    const request = ++telegramQueueRequest;
    const data = await api('telegram_queue').catch(() => null);
    if (request !== telegramQueueRequest) return;
    const box = $('telegram-queue');
    const [scheduled, published] = [data?.scheduled || [], data?.published || []];
    box.hidden = !data?.connected || (!scheduled.length && !published.length);
    if (box.hidden) return;
    const multi = (data.channels || []).length > 1;   // название канала — только когда их несколько
    const row = (when, entry, extra, action = null) => el('div', { className: 'queue-row' }, el('div', { className: 'queue-main' }, el('strong', { textContent: formatDate(when) }),
        el('span', { textContent: `${files(entry.media)}${entry.text ? ' · ' + entry.text : ''}${multi && entry.channel_title ? ` · канал «${entry.channel_title}»` : ''}` }), extra), action);
    box.replaceChildren(
        ...(scheduled.length ? [el('h4', { textContent: `Запланировано: ${scheduled.length}` }), ...scheduled.map(p => {
            const text = { telegram: 'в «Отложенных» Telegram — уйдёт само', failed: `не вышел: ${p.error}`, sending: 'отправляется…' }[p.status] || (p.error ? `будет повтор ${formatDate(p.publish_at)}: ${p.error}` : 'ждёт времени');
            const actions = el('div', { className: 'sched-actions' });
            if (p.status === 'failed') actions.append(queueButton('Повторить', () => api('telegram_retry', { body: { id: p.id } }), 'Пост снова в очереди.'));
            if (p.status === 'queued') {
                actions.append(queueButton('В слот', () => api('telegram_reschedule', { body: { id: p.id, slot: true } }), 'Пост перенесён в ближайший слот.'));
                actions.append(queueButton('Перенести', async () => {
                    const chosen = await pickDateTime({ value: new Date(p.publish_at * 1000) });
                    return chosen ? api('telegram_reschedule', { body: { id: p.id, publish_at: Math.floor(chosen.getTime() / 1000) } }) : undefined;
                }, 'Пост перенесён.'));
            }
            if (p.status !== 'sending') actions.append(queueButton('Отменить', () => api('telegram_cancel', { body: { id: p.id } }), 'Отложенный пост отменён.'));
            else actions.append(el('span', { className: 'account-muted', textContent: '…' }));
            return row(p.publish_at, p, el('span', { className: `account-muted${p.status === 'failed' || p.error ? ' queue-error' : ''}`, textContent: text }), actions);
        })] : []),
        ...(published.length ? [el('h4', { textContent: 'Последние отправленные' }), ...published.map(e => row(e.at, e, e.status !== 'ok' ? el('span', { className: 'account-muted queue-error', textContent: `не отправлено: ${e.error}` })
            : e.url ? el('a', { href: e.url, target: '_blank', rel: 'noopener noreferrer', textContent: 'Открыть в Telegram ↗' }) : el('span', { className: 'account-muted', textContent: 'отправлено' })))] : []));
}

/** Блок «Отложенные посты средствами Telegram»: ключи (если не сохранены), телефон, код, пароль, QR. */
let telegramUserRevision = 0;
function renderTelegramUser(info) {
    ++telegramUserRevision;
    telegramAccountLoaded = true;
    telegramUserConnected = Boolean(info?.connected);
    const keys = Boolean(info?.app_keys);
    $('tgu-keys').hidden = $('tgu-step-keys').hidden = keys;
    $('tgu-api-id').required = $('tgu-api-hash').required = !keys;
    if (keys) $('tgu-api-id').value = $('tgu-api-hash').value = '';   // скрытые поля мог заполнить менеджер паролей браузера
    const [connected, awaiting] = [Boolean(info?.connected), !info?.connected && Boolean(info?.awaiting_code)];
    if (connected) stopQr();
    $('tgu-connected').hidden = !connected;
    $('tgu-start').hidden = connected || awaiting || !$('tgu-qr').hidden;
    $('tgu-confirm').hidden = !awaiting;
    if (connected) {
        $('tgu-summary').replaceChildren(el('strong', { textContent: `Аккаунт ${info.name || ''}${info.username ? ' @' + info.username : ''} подключён` }),
            el('span', { className: 'account-muted', textContent: `с ${formatDate(info.connected_at)} · используется для скачивания больших видео Telegram` }),
            ...(info.warning ? [el('span', { className: 'queue-error', textContent: info.warning })] : []));
        telegramAuthSuccess();
    } else if (awaiting) {
        $('tgu-code').closest('label').hidden = info.qr;
        if (info.qr) { $('tgu-password-row').hidden = false; $('tgu-resend').hidden = true; return status('tgu-status', 'Вход по QR принят. В аккаунте включена двухэтапная защита: введите пароль.'); }
        const where = { app: 'в приложение Telegram: ищите сообщение от «Telegram» (служебные уведомления) в чатах на телефоне или компьютере, где вы уже вошли', sms: 'по SMS',
            call: 'голосовым звонком', flashcall: 'звонком (последние цифры номера — код)', missedcall: 'звонком (последние цифры номера — код)' }[info.code_type] || 'способом, который выбрал Telegram';
        status('tgu-status', `Код отправлен на ${info.phone} ${where}.`);
        $('tgu-resend').hidden = !info.next_type;
        $('tgu-resend').textContent = { sms: 'Отправить код по SMS', call: 'Позвонить с кодом', flashcall: 'Код звонком', missedcall: 'Код звонком' }[info.next_type] || 'Запросить код другим способом';
    }
}

/** «8 (999) 123-45-67», «9991234567» → «+7 999 123-45-67»; номера других стран с «+» — без лишних знаков. */
export function normalizePhone(value) {
    const raw = String(value || '').trim();
    const d = raw.replace(/\D/g, '');
    if (!d) return raw;
    if (raw.startsWith('+') && !d.startsWith('7')) return `+${d}`;
    const n = d.length === 11 && '78'.includes(d[0]) ? d.slice(1) : d.length === 10 ? d : null;
    return n ? `+7 ${n.slice(0, 3)} ${n.slice(3, 6)}-${n.slice(6, 8)}-${n.slice(8)}` : raw.startsWith('+') ? `+${d}` : raw;
}

function stopQr() {
    qrPoll.stop();
    $('tgu-qr').hidden = true;
    $('tgu-qr-image').replaceChildren();
}

/** QR-вход: код на экране, раз в 2 с спрашиваем сервер, отсканировали ли его. */
/** api_id и api_hash — только если поля видны (ключей на сайте ещё нет). Иначе менеджер паролей Chrome подставляет в эту
 *  пару «текст + пароль» сохранённый логин, и сервер отвечает «api_id — число». */
const appKeysInput = () => ($('tgu-keys').hidden ? {} : { api_id: $('tgu-api-id').value.trim(), api_hash: $('tgu-api-hash').value.trim() });

async function startQr() {
    const attempt = qrPoll.begin();
    const button = $('tgu-qr-button');
    button.disabled = true;
    status('tgu-status', 'Готовлю QR-код…');
    try {
        await api('telegram_user_qr_start', { body: appKeysInput() });
        if (!attempt.current()) return;
        $('tgu-start').hidden = true;
        $('tgu-qr').hidden = false;
        $('tgu-qr-image').replaceChildren();
        status('tgu-status', 'Жду, пока вы отсканируете код в приложении Telegram…');
        attempt.run(async current => {
            const d = await api('telegram_user_qr_status').catch(() => null);
            if (!current() || !d || d.status === 'busy') return;
            if (d.status === 'waiting') {
                if (d.svg) $('tgu-qr-image').replaceChildren(el('img', { src: `data:image/svg+xml;charset=utf-8,${encodeURIComponent(d.svg)}`, alt: 'QR-код', width: 220, height: 220 }));
                return;
            }
            stopQr();
            if (d.status === 'success' || d.status === 'ok') {
                status('tgu-status', '');
                renderTelegramUser(d.telegram_user);
                log('Telegram: личный аккаунт подключён.');
            } else if (d.status === 'needs_password') loadAccount();
            else {
                $('tgu-start').hidden = false;
                status('tgu-status', { expired: 'QR-код устарел: запросите новый.', none: 'Вход по QR прервался: запросите код ещё раз.' }[d.status] || d.error || 'Не удалось войти по QR-коду.');
                log(`Telegram, вход по QR: ${d.status === 'error' ? d.error : d.status}`);
            }
        });
    } catch (error) {
        if (attempt.current()) status('tgu-status', error.message);
    } finally { button.disabled = false; }
}

function initializeTelegram() {
    telegramAuthModal = $('telegram-auth-modal');
    telegramAuthModal.addEventListener('click', e => { if (e.target === telegramAuthModal || e.target.closest('#telegram-auth-close')) closeTelegramAuth(); });
    document.addEventListener('keydown', e => { if (e.key === 'Escape') closeTelegramAuth(); });
    $('telegram-bot').addEventListener('change', syncTokenRow);
    $('telegram-form').addEventListener('submit', e => { e.preventDefault(); busy($('telegram-connect'), 'telegram-status', async () => {
        status('telegram-status', 'Проверяю бота и канал в Telegram…');
        const bot = $('telegram-bot-row').hidden ? '' : $('telegram-bot').value;   // тот же бот — токен не нужен
        const d = await api('telegram_connect', { body: { channel: $('telegram-channel').value, ...(bot ? { bot } : { token: $('telegram-token').value }) } });
        $('telegram-token').value = '';
        status('telegram-status', '');
        renderTelegram(d.channels);
        renderChannelLimit(d.channels.length);
        loadAccount();
        log(`Telegram: подключён канал «${d.telegram.chat_title}».`);
    }); });
    const phone = $('tgu-phone');
    phone.addEventListener('blur', () => { phone.value = normalizePhone(phone.value); });
    phone.addEventListener('paste', () => setTimeout(() => { phone.value = normalizePhone(phone.value); }));
    $('tgu-start').addEventListener('submit', e => { e.preventDefault(); phone.value = normalizePhone(phone.value); busy(e.submitter, 'tgu-status', async () => {
        stopQr();
        status('tgu-status', 'Запрашиваю код у Telegram…');
        const d = await api('telegram_user_start', { body: { ...appKeysInput(), phone: phone.value } });
        $('tgu-api-id').value = $('tgu-api-hash').value = '';
        $('tgu-password-row').hidden = true;
        renderTelegramUser(d.telegram_user);
    }); });
    $('tgu-confirm').addEventListener('submit', e => { e.preventDefault(); busy(e.submitter, 'tgu-status', async () => {
        status('tgu-status', 'Подтверждаю вход Telegram…');
        const d = await api('telegram_user_confirm', { body: { code: $('tgu-code').value, password: $('tgu-password').value } });
        if (d.status === 'needs_password') { $('tgu-password-row').hidden = false; $('tgu-password').focus(); return status('tgu-status', 'В аккаунте включена двухэтапная защита: введите пароль.'); }
        $('tgu-code').value = $('tgu-password').value = '';
        status('tgu-status', '');
        renderTelegramUser(d.telegram_user);
        log('Telegram: личный аккаунт подключён.');
    }); });
    $('tgu-resend').addEventListener('click', e => busy(e.currentTarget, 'tgu-status', async () => {
        status('tgu-status', 'Запрашиваю код другим способом…');
        renderTelegramUser((await api('telegram_user_resend', { body: null })).telegram_user);
    }));
    $('tgu-disconnect').addEventListener('click', () => busy(null, 'tgu-status', async () => {
        stopQr();
        renderTelegramUser((await api('telegram_user_disconnect', { body: null })).telegram_user);
        status('tgu-status', 'Отключено. Чтобы завершить вход совсем, закройте сессию «Postä» в Telegram → Настройки → Устройства.');
        log('Аккаунт Telegram отключён.');
    }));
    $('tgu-restart').addEventListener('click', () => busy(null, 'tgu-status', async () => { stopQr(); renderTelegramUser((await api('telegram_user_disconnect', { body: null })).telegram_user); status('tgu-status', ''); }));
    $('tgu-qr-button').addEventListener('click', startQr);
    $('tgu-qr-cancel').addEventListener('click', () => { stopQr(); $('tgu-start').hidden = false; status('tgu-status', ''); });
}

let accountRequest = 0;
async function loadAccount() {
    const request = ++accountRequest;
    const telegramRevision = telegramUserRevision;
    if (DEBUG_MODE) return void ($('account-profile-body').textContent = 'В демо-режиме личного кабинета нет: данные живут только в сессии демо.');
    try {
        const info = await api('account_info');
        if (request !== accountRequest) return;
        renderProfile(info);
        renderTelegram(info.channels);
        renderChannelLimit(info.channels.length);
        if (telegramRevision === telegramUserRevision) renderTelegramUser(info.telegram_user);
        renderExposure(info);
        if (info.telegram) loadTelegramQueue();
        else {
            ++telegramQueueRequest;
            $('telegram-queue').hidden = true;
        }
        renderPrivacy(info);
    } catch (error) {
        if (request !== accountRequest) return;
        $('account-profile-body').classList.remove('is-loading', 'status-msg');
        if (error.status === 401) {
            try {
                const auth = await api('auth_status');
                if (request !== accountRequest) return;
                $('account-profile-body').replaceChildren(authDialogButton('Войти или зарегистрироваться'));
                return;
            } catch (_) { /* Show the original error. */ }
        }
        if (request === accountRequest) $('account-profile-body').textContent = `Не удалось загрузить кабинет: ${error.message}`;
    }
}

export function initializeAccountTab({ onDatabasesReset } = {}) {
    initializeNetworks();
    document.querySelectorAll('[data-account-section]').forEach(b => b.addEventListener('click', () => openAccountSection(b.dataset.accountSection)));
    $('vk-oauth-button').addEventListener('click', () => location.assign(apiUrl('vk_oauth_start')));
    initializeTelegram();
    initializeApiToken();
    Object.assign(sections, { api: loadApiToken, profile: loadAccount, social: () => { loadVkStatus(); loadAccount(); loadNetworks(); }, billing: loadBilling });
    Object.assign(adminSections, { privacy: loadAccount, databases: loadDatabaseOptions });
    initializeBilling();
    onTabOpen('account-tab', () => openAccountSection(current));
    if (DEBUG_MODE) ['billing', 'api'].forEach(name => { document.querySelector(`[data-account-section="${name}"]`).hidden = true; });
    else initializeDatabases(onDatabasesReset, () => adminCurrent === 'databases');
}

export function openNewItemEditor() {
    if (DEBUG_MODE) return;
    openAdminSection('databases');
    return openPoolRecordEditor();
}
