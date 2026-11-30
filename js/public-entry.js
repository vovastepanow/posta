// The public page deliberately does not import the editor, calendar or parser.
const byId = id => document.getElementById(id);
const gate = byId('public-auth');
const app = document.querySelector('.studio.is-app');
const guest = byId('guest-enter');
const signIn = byId('public-sign-in');
const note = byId('public-entry-status');
const dialog = byId('auth-dialog');
let authModule;
let modalGeneration=0;
let previousFocus;
function closeAuth() { if (dialog.open) dialog.close(); }
byId('auth-dialog-close').onclick=closeAuth;
dialog.addEventListener('click', event=>{ if(event.target===dialog) closeAuth(); });
dialog.addEventListener('close',()=>{ ++modalGeneration; authModule?.cancelAuthPolling(); byId('auth-dialog-body').replaceChildren(); previousFocus?.focus(); });
async function openAuth() {
    if(dialog.open) return;
    const generation=++modalGeneration;
    previousFocus=document.activeElement;
    const body=byId('auth-dialog-body');
    body.textContent='Загрузка…';
    dialog.showModal();
    try {
        const [module,auth]=await Promise.all([import('./auth-dialog.js?v=telegram-finish-1'),authRequest('auth_status')]);
        authModule=module;
        if(!dialog.open || generation!==modalGeneration) return;
        body.replaceChildren(authModule.renderAuth({...auth,no_profile:true}));
    } catch(error) {
        console.error('Posta auth dialog:',error);
        if(dialog.open && generation===modalGeneration) {
            body.textContent='Не удалось открыть форму входа: '+error.message;
            const retry=document.createElement('button');
            retry.type='button'; retry.className='primary-button'; retry.textContent='Повторить';
            retry.onclick=()=>{dialog.close(); setTimeout(openAuth,0);};
            body.append(retry);
        }
    }
}

async function authRequest(action, post = false) {
    const query = new URLSearchParams({action});
    const response = await fetch('index.php?' + query, {
        method: post ? 'POST' : 'GET',
        headers: post ? {'X-Posta':'1'} : {},
        cache:'no-store',
        signal: AbortSignal.timeout(15000)
    });
    const data = await response.json();
    if (!response.ok) throw new Error(data.message || 'HTTP ' + response.status);
    return data;
}

let styles;
function appStyles() {
    return styles ||= Promise.all([...document.querySelectorAll('link[data-app-style]')].map(link => new Promise((resolve,reject) => {
        link.addEventListener('load',resolve,{once:true});
        link.addEventListener('error',()=>reject(new Error('Не удалось загрузить оформление приложения.')),{once:true});
        link.media='all';
        link.href=link.dataset.appStyle;
    })));
}

function failure(error) {
    document.documentElement.classList.remove('auth-pending');
    byId('app-loading')?.classList.add('is-done');
    note.textContent='Не удалось открыть приложение: ' + error.message;
    const retry=document.createElement('button');
    retry.type='button'; retry.className='account-secondary'; retry.textContent='Повторить';
    retry.onclick=()=>location.reload();
    note.after(retry);
}

async function start() {
    try {
        const auth=await authRequest('auth_status');
        const profileAuth=document.querySelector('[data-profile-auth]');
        if(profileAuth && auth.logged_in) profileAuth.textContent='Настройки входа и выход';
        document.addEventListener('click', event=>{ if(event.target.closest('[data-open-auth]')) openAuth(); });
        if (!auth.required || auth.logged_in || auth.guest) {
            if (auth.guest) document.body.classList.add('is-guest');
            if (auth.owner === true) { document.body.classList.add('is-owner'); document.querySelector('[data-tab="rejected-tab"]').hidden=false; }
            await appStyles();
            app.hidden=false;
            gate.hidden=true;
            document.documentElement.classList.remove('auth-pending');
            try { await import('./main.js?v=clean-header-1'); }
            catch (error) { app.hidden=true; gate.hidden=false; throw error; }
            if(new URLSearchParams(location.search).get('telegram')==='error') openAuth();
            return;
        }
        document.documentElement.classList.remove('auth-pending');
        byId('app-loading')?.classList.add('is-done');
        note.textContent='';
        guest.disabled=false;
        signIn.disabled=false;
        guest.onclick=async()=>{
            guest.disabled=true;
            byId('guest-note').textContent='Открываем приложение…';
            try { await authRequest('guest_start',true); location.reload(); }
            catch(error) { byId('guest-note').textContent=error.message; guest.disabled=false; }
        };
        signIn.onclick=()=>openAuth();
        const params=new URLSearchParams(location.search);
        if(params.get('telegram')==='error'||params.get('vk')==='error'){note.textContent='Не удалось подтвердить вход через соцсеть. Попробуйте снова.'; signIn.click();}
    } catch(error) { failure(error); signIn.disabled=false; signIn.onclick=openAuth; }
}
start();
