import { $, el } from './core.js';
import { contentPipelineView } from './content-pipeline-model.js';
const number = n => n === null ? '—' : n.toLocaleString('ru-RU');
let signature;
export function renderContentPipeline(data) {
    const view=contentPipelineView(data);
    const next=JSON.stringify(view);
    if(next===signature)return;
    signature=next;
    $('content-pipeline-widget').dataset.tone=view.tone;
    $('content-pipeline-badge').textContent=view.badge;
    $('pipeNow').textContent=view.title;
    $('content-pipeline-detail').textContent=view.detail;
    const stamp=$('content-pipeline-time');
    stamp.hidden=!view.at;
    stamp.textContent=view.at ? 'Последний проход · '+new Date(view.at*1000).toLocaleString('ru-RU',{day:'numeric',month:'short',hour:'2-digit',minute:'2-digit'}) : '';
    const result=$('content-pipeline-result');result.hidden=view.added===undefined;
    $('content-pipeline-added').textContent=view.added===undefined ? '—' : number(view.added);
    $('content-pipeline-result-label').textContent=view.running ? 'Добавлено в этом проходе' : 'Добавлено за проход';
    $('pipe').replaceChildren(...(view.metrics || []).map(metric=>el('div',{className:'content-pipeline-row'+(metric.active?' is-current':'')},
        el('div',{},el('span',{textContent:metric.label}),metric.note ? el('small',{textContent:metric.note}) : null),
        el('strong',{textContent:number(metric.value)}))));
    const eta=$('content-pipeline-eta');eta.hidden=!view.eta;
    eta.textContent=view.eta ? 'Ориентировочно ещё '+(view.eta<60?'меньше минуты':Math.ceil(view.eta/60)+' мин') : '';
    const reasons=$('content-pipeline-reasons');reasons.hidden=!view.metrics;
    $('content-pipeline-breakdown').replaceChildren(...(view.reasons || []).map(row=>el('div',{},el('dt',{textContent:row.label}),el('dd',{textContent:number(row.value)}))));
    $('content-pipeline-breakdown').hidden=!view.reasons?.length;
    $('content-pipeline-duplicates').hidden=!view.duplicates;
    $('content-pipeline-duplicates').textContent=view.duplicates ? 'Повторов при быстрой проверке: '+number(view.duplicates) : '';
}
