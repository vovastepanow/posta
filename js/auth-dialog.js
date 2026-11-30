import { createPoller } from './account-poll.js';
// Standalone login UI: independent of the application and editor modules.
const $ = id => document.getElementById(id);
function el(tag, props = {}, ...children) {
    const node = Object.assign(document.createElement(tag), props);
    node.append(...children.filter(child => child != null && child !== false));
    return node;
}
async function api(action, {body,params} = {}) {
    const query = new URLSearchParams({action,...params});
    const options = {method:body === undefined?'GET':'POST',credentials:'same-origin',cache:'no-store',headers:{},signal:AbortSignal.timeout(20000)};
    if (body !== undefined) {
        options.headers['X-Posta']='1';
        if (body !== null) {
            options.headers['Content-Type']='application/json';
            options.body=JSON.stringify(body);
        }
    }
    const response=await fetch('index.php?'+query, options);
    const data=await response.json().catch(()=>null);
    if(!response.ok || !data) throw new Error(data?.message || 'Ошибка сервера (HTTP '+response.status+').');
    return data;
}
async function busy(button, statusId, action) {
    const target=$(statusId);
    if(button) button.disabled=true;
    try { return await action(); }
    catch(error) { if(target?.isConnected) target.textContent=error.message; }
    finally { if(button?.isConnected) button.disabled=false; }
}
const loginPoll = createPoller();
const authField = (label, props) => el('label', {}, el('span', { textContent: label }), el('input', { required: true, ...props }));
const authStatus = text => { const node=$('auth-status'); if(node) node.textContent=text; };
export function cancelAuthPolling() { loginPoll.stop(); ++widgetGeneration; vkInstance?.destroy?.(); vkInstance=undefined; }

/** Форма логина и пароля: задать (create) или сменить (change). Логин — почта, телефон или ник. */
function credentialsForm(auth) {
    const login = authField('Логин — почта, телефон или ник', { name: 'username', autocomplete: 'username', value: auth.login || '', placeholder: 'name@mail.ru или +7 999 123-45-67', maxLength: 254 });
    const current = auth.has_password ? authField('Текущий пароль', { type: 'password', autocomplete: 'current-password' }) : null;
    const password = authField(auth.has_password ? 'Новый пароль' : 'Пароль', { type: 'password', autocomplete: 'new-password', minLength: 4, placeholder: 'От 4 знаков' });
    const form = el('form', { className: 'telegram-form auth-form' }, login, current, password,
        el('button', { className: 'primary-button', type: 'submit', textContent: auth.has_password ? 'Сохранить' : 'Создать вход' }));
    form.addEventListener('submit', e => { e.preventDefault(); busy(e.submitter, 'auth-status', async () => {
        const d = await api('credentials_save', { body: { login: login.lastChild.value, password: password.lastChild.value, current: current?.lastChild.value ?? '' } });
        location.reload();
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
    const password = authField('Пароль', { type: 'password', autocomplete: 'new-password', minLength: 4, placeholder: 'От 4 знаков' });
    const confirm = authField('Повторите пароль', { type: 'password', autocomplete: 'new-password', minLength: 4 });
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

// Load independent SDKs concurrently, but serialize session-creating requests.
const sdkCache = new Map();
let widgetGeneration = 0;
let telegramAttempt = 0;
let telegramFinishing = false;
let vkInstance;
let prepareQueue = Promise.resolve();
function prepare(action) {
    const next = prepareQueue.then(() => api(action, {body:null}));
    prepareQueue = next.catch(() => {});
    return next;
}
function loadSDK(url, read, timeoutMs = 6000) {
    if (read()) return Promise.resolve(read());
    if (!sdkCache.has(url)) {
        const promise = new Promise((resolve, reject) => {
            const script = document.createElement('script');
            const fail = () => {
                clearTimeout(timeout);
                script.onload = script.onerror = null;
                script.remove();
                reject(new Error('Не удалось загрузить виджет.'));
            };
            const timeout = setTimeout(fail, timeoutMs);
            script.src = url;
            script.async = true;
            script.onload = () => {
                const sdk = read();
                if (!sdk) return fail();
                clearTimeout(timeout);
                resolve(sdk);
            };
            script.onerror = fail;
            document.head.append(script);
        }).catch(error => { sdkCache.delete(url); throw error; });
        sdkCache.set(url, promise);
    }
    return sdkCache.get(url);
}
const telegramSDK = () => loadSDK('https://oauth.telegram.org/js/telegram-login.js?3', () => window.Telegram?.Login);
const vkSDK = () => loadSDK('https://cdn.jsdelivr.net/npm/@vkid/sdk@2.6.1/dist-sdk/umd/index.js', () => window.VKIDSDK, 3500)
    .catch(() => loadSDK('https://unpkg.com/@vkid/sdk@2.6.1/dist-sdk/umd/index.js', () => window.VKIDSDK, 3500));
const currentWidget = (host, generation) => host.isConnected && generation === widgetGeneration;
function widgetFailure(host, name, error, generation) {
    if (!currentWidget(host, generation)) return;
    host.replaceChildren(el('p', {className:'auth-tg-caption', textContent:name+': '+error.message}),
        el('button', {type:'button', className:'account-secondary', textContent:'Повторить', onclick:() => {
            if (!currentWidget(host, generation)) return;
            host.textContent = 'Загрузка '+name+'…';
            mountTelegram(host, generation).catch(err => widgetFailure(host, name, err, generation));
        }}));
}
function providerHost(name, configured) {
    const host = el('div', {className:'auth-provider-host', ariaLabel:name});
    host.textContent = configured ? 'Загрузка '+name+'…' : name+' временно недоступен';
    return host;
}
async function mountTelegram(host, generation) {
    const [config, sdk] = await Promise.all([prepare('telegram_widget_prepare'), telegramSDK()]);
    if (!currentWidget(host, generation)) return;
    const button = el('button', {type:'button', className:'tg-auth-button auth-telegram-button', textContent:'Войти через Telegram'});
    button.setAttribute('data-style','rounded');
    const note = el('p', {className:'auth-tg-caption', role:'status'});
    host.replaceChildren(button, note);
    let timer;
    let activeAttempt = 0;
    let callbackReceived = false;
    const clearTimer = () => { clearTimeout(timer); timer = undefined; };
    const retry = message => {
        if (!currentWidget(host, generation)) return;
        note.textContent = message;
        button.textContent = 'Повторить вход через Telegram';
        button.disabled = false;
        button.onclick = () => {
            ++telegramAttempt;
            clearTimer();
            button.disabled = true;
            mountTelegram(host, generation).catch(error => widgetFailure(host, 'Telegram', error, generation));
        };
    };
    button.onclick = () => {
        if (button.disabled || telegramFinishing) return;
        activeAttempt = ++telegramAttempt;
        callbackReceived = false;
        button.disabled = true;
        note.textContent = 'Подтвердите вход в Telegram и вернитесь в окно браузера.';
        // Do not discard a valid late callback merely because a dialog was closed
        // or a hint was shown; the backend still requires the exact browser session.
        timer = setTimeout(() => {
            if (!callbackReceived && activeAttempt === telegramAttempt) {
                retry('Telegram ещё не передал результат в Posta. Вернитесь в окно входа Telegram; если оно закрыто, повторите вход.');
            }
        }, 45000);
        const complete = async data => {
            if (activeAttempt !== telegramAttempt || callbackReceived || telegramFinishing) return;
            callbackReceived = true;
            clearTimer();
            if (!data?.id_token) {
                retry(data?.error ? 'Telegram не завершил вход: ' + String(data.error).slice(0,180) : 'Telegram не передал токен входа.');
                return;
            }
            telegramFinishing = true;
            button.disabled = true;
            note.textContent = 'Telegram подтвердил вход. Создаём сессию Posta…';
            try {
                const result = await api('telegram_widget_finish', {body:{id_token:data.id_token,nonce:config.nonce}});
                if (result.status !== 'done') throw new Error('Сервер не подтвердил завершение входа.');
                const auth = await api('auth_status');
                if (!auth.logged_in || !auth.telegram) throw new Error('Сессия создана, но браузер не сохранил вход. Проверьте cookies для posta.rocks.');
                location.reload();
            } catch (error) {
                authStatus(error.message);
                retry(error.message);
            } finally { telegramFinishing = false; }
        };
        try {
            sdk.auth({client_id:Number(config.client_id),scope:['profile'],lang:'ru',nonce:config.nonce},complete);
        } catch (error) {
            clearTimer();
            retry('Не удалось открыть Telegram: '+error.message);
        }
    };
}

// Server supplies a fresh PKCE state and authorization URL even if both CDNs
// are blocked. Never bypass callback verification or accept a client identity.
function vkDirectButton(host, generation, secondary = false) {
    const button = el('button', {type:'button', className:secondary?'auth-vk-direct-link':'auth-vk-direct',
        textContent:secondary?'Открыть VK ID напрямую':'Войти через VK без виджета'});
    button.onclick = async () => {
        if (button.disabled || !currentWidget(host, generation)) return;
        button.disabled = true;
        try {
            const config = await prepare('vk_login_prepare');
            if (!currentWidget(host, generation)) return;
            const url = new URL(config.url);
            if (url.protocol !== 'https:' || !['id.vk.ru','id.vk.com'].includes(url.hostname) || url.username || url.password)
                throw new Error('Некорректный адрес VK ID.');
            location.assign(url.href);
        } catch (error) { authStatus(error.message); }
        finally { button.disabled = false; }
    };
    return button;
}
async function mountVK(host, generation) {
    // Offer a functional OAuth entry immediately, without waiting on a CDN.
    const fallback = vkDirectButton(host, generation);
    host.replaceChildren(fallback);
    try {
        const [config, sdk] = await Promise.all([prepare('vk_login_prepare'), vkSDK()]);
        if (!currentWidget(host, generation) || fallback.disabled) return;
        const widget = el('div', {className:'auth-vk-widget'});
        host.replaceChildren(widget, vkDirectButton(host, generation, true));
        sdk.Config.init({app:Number(config.app),redirectUrl:config.redirect_url,state:config.state,codeChallenge:config.code_challenge,
            mode:sdk.ConfigAuthMode.Redirect,responseMode:sdk.ConfigResponseMode?.Redirect,scope:''});
        vkInstance = new sdk.OneTap();
        vkInstance.render({container:widget}).on(sdk.WidgetEvents.ERROR, () => {
            if (!currentWidget(host, generation)) return;
            host.replaceChildren(vkDirectButton(host, generation));
        });
    } catch (error) {
        if (currentWidget(host, generation) && !fallback.disabled) host.replaceChildren(vkDirectButton(host, generation));
    }
}
function socialWidgets(auth) {
    const telegram = providerHost('Telegram', auth.tg_configured);
    const vk = providerHost('VK ID', auth.vk_configured);
    telegram.dataset.provider = 'telegram';
    vk.dataset.provider = 'vk';
    const group = el('div', {className:'auth-provider-widgets'}, !auth.telegram?telegram:null, !auth.vk?vk:null);
    const generation = ++widgetGeneration;
    queueMicrotask(() => {
        if (auth.tg_configured && !auth.telegram && currentWidget(telegram, generation))
            mountTelegram(telegram, generation).catch(error => widgetFailure(telegram, 'Telegram', error, generation));
        if (auth.vk_configured && !auth.vk && currentWidget(vk, generation))
            mountVK(vk, generation);
    });
    return group;
}

function logoutButton(label, action, question) {
    const button = el('button', { type: 'button', className: 'account-secondary', textContent: label });
    button.onclick = async () => (window.confirm(question)) && busy(button, 'auth-status', async () => { await api(action, { body: null }); location.reload(); });
    return button;
}

export function renderAuth(auth) {
    loginPoll.stop();
    const status = el('p', { id: 'auth-status', className: 'account-muted', role: 'status' });
    if (!auth.logged_in) {
        const panel = el('div', { className: 'public-auth-form' });
        const title = el('h2', { textContent: 'Вход в Posta' });
        const description = el('p', {className:'account-muted',textContent:'Сохраняйте подборки и публикуйте контент'});
        const toggle = el('button', { type: 'button', className: 'auth-switch', textContent: 'Создать аккаунт' });
        const widgets=socialWidgets(auth);
        let registering = false;
        const render = () => {
            loginPoll.stop();
            title.textContent = registering ? 'Регистрация в Posta' : 'Вход в Posta';
            description.textContent = registering ? 'Создайте аккаунт, чтобы сохранить свой контент.' : 'Сохраняйте подборки и публикуйте контент';
            toggle.textContent = registering ? 'Уже есть аккаунт? Войти' : 'Нет аккаунта? Зарегистрироваться';
            status.textContent = '';
            panel.replaceChildren(registering ? registerForm() : passwordLoginForm());
        };
        toggle.onclick = () => { registering = !registering; render(); };
        render();
        return el('div', { className: 'auth-box public-auth-box' }, title, description,
            widgets, el('p',{className:'auth-tg-caption',textContent:auth.registration?'При первом входе аккаунт создаётся автоматически':'Вход доступен существующим пользователям.'}),
            el('div',{className:'auth-divider',textContent:'или по логину и паролю'}), panel,
            auth.registration ? toggle : el('p', { className: 'account-muted', textContent: 'Регистрация новых профилей сейчас отключена.' }), status);
    }
    const tg = auth.telegram ? `${auth.tg_name}${auth.tg_username ? ` (@${auth.tg_username})` : ''}`.trim() || 'привязан' : '';
    const change = el('details', { className: 'auth-change' }, el('summary', { textContent: 'Сменить логин или пароль' }), credentialsForm(auth));
    return el('div', { className: 'auth-box' },
        el('h4', { textContent: 'Вход' }),
        el('div', { className: 'auth-methods' },
            el('p', { className: 'account-muted' }, 'Логин и пароль: ', auth.login ? el('strong', { textContent: auth.login }) : el('span', { className: 'queue-error', textContent: 'не заданы' })),
            el('p', { className: 'account-muted' }, 'Telegram: ', tg ? el('strong', { textContent: tg }) : 'не привязан'),
            el('p', { className: 'account-muted' }, 'VK ID: ', auth.vk ? 'привязан' : 'не привязан')),
        !auth.vk || !auth.telegram ? socialWidgets(auth) : null,
        ...(auth.login ? [change] : [
            el('p', { className: 'auth-warning', textContent: 'Задайте логин и пароль — это запасной вход: если Telegram не работает или бот недоступен, войдёте по ним.' }),
            credentialsForm(auth)]),
        el('div', { className: 'tgu-actions' },
            logoutButton('Выйти', 'logout', 'Выйти из профиля в этом браузере? Вернуться можно по логину и паролю или через Telegram.'),
            auth.sessions > 1 ? logoutButton('Выйти на всех устройствах', 'logout_all', `Закрыть все входы в профиль (${auth.sessions})? Войти снова можно по логину и паролю или через Telegram.`) : null),
        status);
}

