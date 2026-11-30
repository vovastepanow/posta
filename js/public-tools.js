// Stateless public tools. No network calls, storage or account required.
const form = document.getElementById('plan-form');
const templates = [
    ['Совет', 'Объясните один практический приём по теме'],
    ['Разбор ошибки', 'Разберите частую ошибку и способ её исправить по теме'],
    ['Новости', 'Найдите актуальную новость, проверьте первоисточник и объясните последствия по теме'],
    ['Кейс', 'Опишите задачу, решение и ограничения реального примера по теме'],
    ['Вопрос', 'Спросите аудиторию о конкретной трудности по теме'],
    ['Подборка', 'Соберите проверенные ресурсы по теме'],
    ['Итоги', 'Выделите полезные выводы и следующую задачу по теме'],
    ['Инструкция', 'Подготовьте пошаговый пример по теме'],
    ['Сравнение', 'Сравните два подхода с понятными критериями по теме'],
    ['FAQ', 'Ответьте на часто задаваемый вопрос по теме'],
];
if (form) {
    const start = form.elements.start;
    const now = new Date();
    start.value = [now.getFullYear(), String(now.getMonth()+1).padStart(2,'0'), String(now.getDate()).padStart(2,'0')].join('-');
    const table = document.getElementById('plan-table');
    const download = document.getElementById('plan-download');
    let rows = [];
    form.addEventListener('submit', event => {
        event.preventDefault();
        const topic = form.elements.topic.value.trim();
        const days = Number(form.elements.days.value);
        const freq = Number(form.elements.frequency.value);
        const date = new Date(start.value + 'T12:00:00Z');
        if (!topic || ![7,14,30].includes(days) || ![1,2,3].includes(freq) || !Number.isFinite(date.getTime())) return;
        rows = [];
        for (let d=0; d<days; d++) {
            for (let n=0; n<freq; n++) {
                const [rubric, task] = templates[(d*freq+n)%templates.length];
                rows.push([date.toISOString().slice(0,10),rubric,task + ' «' + topic + '».']);
            }
            date.setUTCDate(date.getUTCDate()+1);
        }
        const body = table.tBodies[0];
        body.replaceChildren(...rows.map(row=>{
            const tr=document.createElement('tr');
            for(const value of row){const td=document.createElement('td');td.textContent=value;tr.append(td);}
            return tr;
        }));
        table.hidden=false; download.hidden=false;
        document.getElementById('plan-status').textContent='Готово: '+rows.length+' заданий.';
    });
    download.addEventListener('click',()=>{
        const cell = v => '"' + (/^[=+\-@\t\r\n]/.test(v) ? "'" + v : v).replaceAll('"','""') + '"';
        const csv=[['Дата','Рубрика','Задание'],...rows].map(row=>row.map(cell).join(';')).join('\r\n');
        const url=URL.createObjectURL(new Blob(['\ufeff'+csv],{type:'text/csv;charset=utf-8'}));
        const a=document.createElement('a');a.href=url;a.download='posta-content-plan.csv';a.click();setTimeout(()=>URL.revokeObjectURL(url),1000);
    });
}
const input=document.getElementById('counter-text');
if(input){
    const count=()=>{
        const value=input.value;
        const values={all:[...value].length,nospace:[...value.replace(/\s/gu,'')].length,words:(value.match(/[\p{L}\p{N}]+/gu)||[]).length,lines:value?value.split(/\r\n|\r|\n/).length:0};
        for(const [key,n] of Object.entries(values))document.getElementById('counter-'+key).textContent=String(n);
    };
    input.addEventListener('input',count);count();
}
