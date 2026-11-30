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
    const password = authField(auth.has_password ? 'Новый пароль' : 'Пароль', { type: 'password', autocomplete: 'new-password', minLength: 8, placeholder: 'Не короче 8 знаков' });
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

// Official provider SDKs are loaded only when the login dialog is opened.
const sdkCache=new Map();
let widgetGeneration=0;
let vkInstance;
function loadSDK(url,read){
    if(read())return Promise.resolve(read());
    if(!sdkCache.has(url)){
        const promise=new Promise((resolve,reject)=>{
            const script=document.createElement('script');
            const timeout=setTimeout(()=>{script.remove();reject(new Error('Не удалось загрузить виджет.'));},12000);
            script.src=url;script.async=true;
            script.onload=()=>{clearTimeout(timeout);const sdk=read();if(sdk)resolve(sdk);else reject(new Error('SDK недоступен.'));};
            script.onerror=()=>{clearTimeout(timeout);script.remove();reject(new Error('Не удалось загрузить виджет.'));};
            document.head.append(script);
        }).catch(error=>{sdkCache.delete(url);throw error;});
        sdkCache.set(url,promise);
    }
    return sdkCache.get(url);
}
const currentWidget=(host,generation)=>host.isConnected&&generation===widgetGeneration;
function widgetFailure(host,name,error){
    if(host.isConnected)host.replaceChildren(el('p',{className:'auth-tg-caption',textContent:name+': '+error.message}),el('button',{type:'button',className:'account-secondary',textContent:'Повторить',onclick:()=>{const mount=name==='Telegram'?mountTelegram:mountVK;mount(host,widgetGeneration).catch(err=>widgetFailure(host,name,err));}}));
}
function providerHost(name,configured){
    const host=el('div',{className:'auth-provider-host','ariaLabel':name});
    host.textContent=configured?'Загрузка '+name+'…':name+' временно недоступен';
    return host;
}
async function mountTelegram(host,generation){
    const config=await api('telegram_widget_prepare',{body:null});
    const sdk=await loadSDK('https://oauth.telegram.org/js/telegram-login.js?3',()=>window.Telegram?.Login);
    if(!currentWidget(host,generation))return;
    // The documented SDK opens Telegram's own authorization popup.
    // No browser-side user data is accepted as identity.
    const button=el('button',{type:'button',className:'tg-auth-button auth-telegram-button',textContent:'Войти через Telegram'});
    button.setAttribute('data-style','rounded');
    host.replaceChildren(button);
    let busyLogin=false;
    const complete=async data=>{
        if(!currentWidget(host,generation)||busyLogin)return;
        if(!data?.id_token){authStatus('Вход через Telegram не подтверждён.');return;}
        busyLogin=true;button.disabled=true;
        try{
            await api('telegram_widget_finish',{body:{id_token:data.id_token,nonce:config.nonce}});
            location.reload();
        }catch(error){authStatus(error.message);host.replaceChildren(el('button',{type:'button',className:'account-secondary',textContent:'Повторить вход через Telegram',onclick:()=>mountTelegram(host,generation).catch(err=>widgetFailure(host,'Telegram',err))}));}
        finally{busyLogin=false;button.disabled=false;}
    };
    button.onclick=()=>sdk.auth({client_id:Number(config.client_id),scope:['profile'],lang:'ru',nonce:config.nonce},complete);
}
async function mountVK(host,generation){
    const config=await api('vk_login_prepare',{body:null});
    const sdk=await loadSDK('https://unpkg.com/@vkid/sdk@2.6.1/dist-sdk/umd/index.js',()=>window.VKIDSDK);
    if(!currentWidget(host,generation))return;
    host.replaceChildren();
    sdk.Config.init({app:Number(config.app),redirectUrl:config.redirect_url,state:config.state,codeChallenge:config.code_challenge,mode:sdk.ConfigAuthMode.Redirect,scope:''});
    vkInstance=new sdk.OneTap();
    vkInstance.render({container:host}).on(sdk.WidgetEvents.ERROR,()=>authStatus('Не удалось войти через VK ID. Попробуйте ещё раз.'));
}
function socialWidgets(auth){
    const telegram=providerHost('Telegram',auth.tg_configured);
    const vk=providerHost('VK ID',auth.vk_configured);
    telegram.dataset.provider='telegram';vk.dataset.provider='vk';
    const group=el('div',{className:'auth-provider-widgets'},!auth.telegram?telegram:null,!auth.vk?vk:null);
    const generation=++widgetGeneration;
    // Sequential preparation prevents two temporary browser sessions racing.
    queueMicrotask(async()=>{
        if(auth.tg_configured&&!auth.telegram&&currentWidget(telegram,generation)){
            try{await mountTelegram(telegram,generation);}catch(error){widgetFailure(telegram,'Telegram',error);}
        }
        if(auth.vk_configured&&!auth.vk&&currentWidget(vk,generation)){
            try{await mountVK(vk,generation);}catch(error){widgetFailure(vk,'VK ID',error);}
        }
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

