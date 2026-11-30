import { $, api, el, ask, setMessage } from './core.js';

const platforms = [
    ['all','Все'], ['dzen','Дзен'], ['ok','Одноклассники'], ['vk','ВКонтакте'],
    ['max','MAX'], ['meta','Meta (включая Instagram/Threads)'], ['instagram','Instagram'], ['threads','Threads'], ['x','X'], ['telegram','Telegram'],
    ['youtube','YouTube'], ['rutube','Rutube'], ['tiktok','TikTok'], ['reddit','Reddit'],
    ['pinterest','Pinterest'], ['tumblr','Tumblr'], ['discord','Discord'], ['bluesky','Bluesky'], ['web','Прочие сайты / RSS']
];
function scopePicker(selected = []) {
    const box = el('div', {className:'proxy-scopes'});
    for (const [value,label] of platforms) {
        const input = el('input',{type:'checkbox',value,checked:selected.includes(value)});
        input.onchange=()=>{
            if (!input.checked) return;
            for (const item of box.querySelectorAll('input')) {
                if (item!==input && (value==='all'||item.value==='all')) item.checked=false;
            }
        };
        box.append(el('label',{className:'proxy-scope'},input,label));
    }
    return {box,values:()=>Array.from(box.querySelectorAll('input:checked'),x=>x.value)};
}
const roles = [['scraper','Парсинг лент'],['media','Загрузка медиа'],['both','Оба контура (безлимитный прокси)']];
function rolePicker(role='scraper',priority=100){
    const select=el('select',{},...roles.map(([value,label])=>el('option',{value,textContent:label})));
    select.value=role;
    const rank=el('input',{type:'number',min:0,max:10000,value:priority,required:true});
    return {box:el('div',{className:'proxy-role-grid'},el('label',{},el('span',{textContent:'Роль'}),select),el('label',{},el('span',{textContent:'Приоритет (меньше — раньше)'}),rank)),value:()=>({role:select.value,priority:Number(rank.value)})};
}
function bytes(n){
    n=Number(n||0);
    return n>=1e9?(n/1e9).toFixed(2)+' ГБ':(n/1e6).toFixed(2)+' МБ';
}
let version=0;
function note(message){setMessage('admin-proxy-note',message);}
async function perform(button,action,body){
    if(button.disabled)return;
    button.disabled=true;
    note('Выполняется…');
    try{
        const result=await api(action,{body});
        await loadProxies();
        note(action==='admin_proxy_import'?'Добавлено: '+result.added:'Готово');
        return result;
    }catch(error){note(error.message);}
    finally{button.disabled=false;}
}
function proxyCard(p){
    const status = p.status==='ok'?'Доступен':p.status==='error'?'Ошибка':'Не проверен';
    const scopes = p.platforms.map(x=>platforms.find(y=>y[0]===x)?.[1]||x).join(' · ');
    const check = el('button',{type:'button',className:'secondary-button',textContent:'Проверить'});
    check.onclick=()=>perform(check,'admin_proxy_check',{id:p.id});
    const toggle=el('button',{type:'button',className:'secondary-button',textContent:p.enabled?'Выключить':'Включить'});
    toggle.onclick=()=>perform(toggle,'admin_proxy_update',{id:p.id,name:p.name,enabled:!p.enabled,platforms:p.platforms,role:p.role,priority:p.priority});
    const remove=el('button',{type:'button',className:'danger-button',textContent:'Удалить'});
    remove.onclick=async()=>{if(await ask('Удалить этот прокси?',{danger:true,ok:'Удалить'}))await perform(remove,'admin_proxy_delete',{id:p.id});};
    const name=el('input',{type:'text',value:p.name,maxLength:120,required:true});
    const picker=scopePicker(p.platforms);
    const role=rolePicker(p.role,p.priority);
    const secret=el("input",{type:"password",autocomplete:"new-password",placeholder:"Новый URL (оставьте пустым, чтобы не менять)"});
    const save=el('button',{type:'submit',className:'primary-button',textContent:'Сохранить'});
    const form=el('form',{className:'proxy-editor'},el('label',{},el('span',{textContent:'Имя'}),name),role.box,el('label',{},el('span',{textContent:'Заменить адрес'}),secret),picker.box,save);
    form.onsubmit=e=>{e.preventDefault();perform(save,'admin_proxy_update',{id:p.id,name:name.value.trim(),enabled:p.enabled,platforms:picker.values(),...role.value(),url:secret.value});};
    const details=el('details',{},el('summary',{textContent:'Настроить'}),form);
    const quotaKey=el('input',{type:'text',value:p.quota_key||'',placeholder:'например: residential',maxLength:64,pattern:'[a-z0-9][a-z0-9_-]{0,63}',required:true,readOnly:!!p.quota_key});
    const quotaLimit=el('input',{type:'number',min:0,step:0.01,value:p.quota_key?String(p.quota_limit_bytes/1e9):'',placeholder:'9',required:true});
    const quotaSave=el('button',{type:'submit',className:'secondary-button',textContent:'Сохранить общий лимит'});
    const quotaForm=el('form',{className:'proxy-editor'},el('label',{},el('span',{textContent:'Группа трафика'}),quotaKey),el('label',{},el('span',{textContent:'Накопительный лимит, ГБ'}),quotaLimit),el('p',{className:'account-muted',textContent:'Одинаковая группа делит один бюджет между прокси. При пополнении увеличьте общий лимит; расход не сбрасывается.'}),quotaSave);
    quotaForm.onsubmit=e=>{e.preventDefault();const limit=Math.round(Number(quotaLimit.value)*1e9);if(Number.isSafeInteger(limit)&&limit>=0)perform(quotaSave,'admin_proxy_quota',{id:p.id,quota_key:quotaKey.value.trim(),limit_bytes:limit});};
    const quotaDetails=el('details',{},el('summary',{textContent:'Лимит трафика'}),quotaForm);
    return el('div',{className:'proxy-item'},
        el('div',{className:'proxy-item-head'},el('strong',{textContent:p.name}),el('span',{className:'proxy-state '+p.status,textContent:p.enabled?status:'Выключен'})),
        el('div',{className:'account-muted',textContent:p.endpoint}),
        el('div',{className:'account-muted',textContent:scopes}),
        el('div',{className:'proxy-usage'},el('strong',{textContent:roles.find(r=>r[0]===p.role)?.[1]||p.role}),el('span',{textContent:bytes(p.bytes_used)+' · '+(p.requests_count||0)+' запросов · '+(p.errors_count||0)+' ошибок'})),
        p.quota_key?el('div',{className:'account-muted',textContent:'Общий пакет '+p.quota_key+': '+bytes(p.quota_charged_bytes)+' / '+bytes(p.quota_limit_bytes)+' (учтено и зарезервировано)'}):null,
        p.last_checked_at?el('div',{className:'account-muted',textContent:[p.external_ip,p.country,p.latency_ms+' мс','Проверка: '+new Date(p.last_checked_at*1000).toLocaleString('ru-RU')].filter(Boolean).join(' · ')}):null,
        p.last_error?el('div',{className:'account-muted',textContent:p.last_error}):null,
        el('div',{className:'proxy-actions'},check,toggle,remove),
        details,quotaDetails
    );
}
export async function loadProxies(){
    const seq=++version;
    try{
        const data=await api('admin_proxies');
        if(seq!==version)return;
        $('admin-proxy-env').textContent=data.env_configured?'Резервные шлюзы заданы на сервере (действуют только при пустой таблице).':'Резервные шлюзы не заданы.';
        $('admin-proxy-list').replaceChildren(...(data.proxies.length?data.proxies.map(proxyCard):[el('p',{className:'account-muted',textContent:'Прокси пока не добавлены.'})]));
    }catch(error){if(seq===version)note(error.message);}
}
export function initializeAdminProxies(){
    const form=$('admin-proxy-import');
    if(!form)return;
    const picker=scopePicker(['dzen','ok','vk','max']);
    const role=rolePicker();
    $('admin-proxy-role').replaceChildren(role.box);
    $('admin-proxy-scopes').replaceChildren(picker.box);
    form.onsubmit=async e=>{
        e.preventDefault();
        const field=$('admin-proxy-urls');
        const result=await perform(e.submitter,'admin_proxy_import',{name:$('admin-proxy-name').value.trim(),urls:field.value,platforms:picker.values(),...role.value()});
        if(result){field.value='';$('admin-proxy-name').value='';}
    };
    $('admin-proxy-refresh').onclick=loadProxies;
}
