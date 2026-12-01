const value = n => Number.isFinite(n) ? Math.max(0, n) : null;
const reasons = {
    rejected_before:'Отклонены в прошлых проходах',outdated:'Устаревшие публикации',ukraine:'Региональные ограничения',format:'Не подходят по формату',filter:'Не прошли ваши фильтры',source_excluded:'Исключённые источники',personal_blog:'Фильтр личных блогов',advertising:'Реклама',adult:'Контент 18+',source_busy:'Лимит публикаций от источника',seen:'Уже просмотрены',duplicate:'Повторные публикации',no_key:'Нет текста и медиа'
};
export function contentPipelineView(data = {}) {
    if (data.unavailable || data.loading) return {tone:data.unavailable ? 'warning' : 'idle',badge:data.unavailable ? 'Нет связи' : 'Обновление',title:data.unavailable ? 'Статус недоступен' : 'Загружаем состояние',detail:data.unavailable ? 'Не удалось обновить данные. Повторим запрос.' : 'Проверяем состояние сборщика.'};
    const running = Boolean(data.running);
    // Never mix the previous pass with an unfinished new pass.
    const funnel = running ? data.progress?.funnel : data.last_pass?.funnel;
    const view = {tone:running ? 'running' : 'idle',badge:running ? 'В работе' : 'Ожидание',title:'Ещё не было проходов',detail:'Здесь появится результат первого подбора.',running,at:!running && data.last_pass?.at > 0 ? data.last_pass.at : null};
    if (running) {
        const stages = {collect:['Собираем публикации','Получаем посты из подключённых источников.'],filter:['Отбираем кандидатов','Убираем повторы, просмотренное и неподходящие публикации.'],prescreen:['Быстро проверяем медиа','Отсеиваем неподходящие изображения перед полным анализом.'],analysis:['Оцениваем публикации','Проверяем соответствие теме и качество материалов.'],pool:['Сохраняем результат','Добавляем подходящие посты в вашу подборку.']};
        [view.title,view.detail] = stages[data.stage] || ['Подбор выполняется','Готовим публикации для вашей подборки.'];
        if (data.progress?.queued) [view.title,view.detail] = ['Ожидаем свободного сборщика','Проход начнётся, когда освободится очередь.'];
        else if (Number.isFinite(data.progress?.eta) && data.progress.eta > 0) view.eta = data.progress.eta;
    } else if (funnel) {
        Object.assign(view,{tone:'ready',badge:'Завершён',title:value(funnel.added) === 0 ? 'Новых постов не добавлено' : 'Проход завершён',detail:value(funnel.added)>0 ? 'Подходящие посты доступны в «Предложке».' : 'Посмотрите, что было проверено и отсеяно.'});
    }
    if (data.stopping) Object.assign(view,{tone:'idle',badge:'Остановка',title:'Завершаем текущую проверку',detail:'После остановки новые проверки не начнутся.',eta:null});
    else if (data.paused) Object.assign(view,{tone:'idle',badge:'На паузе',title:'Сбор публикаций остановлен',detail:funnel ? 'Ниже — результат последнего прохода.' : 'Продолжите подбор, чтобы получить новые публикации.',eta:null});
    if (funnel) {
        view.added = value(funnel.added);
        view.metrics = [
            {label:'Получено из источников',value:value(funnel.collected),stage:'collect'},
            {label:'Допущено к оценке',value:value(funnel.candidates),note:value(funnel.filtered) === null ? '' : 'Отсеяно фильтрами: ' + funnel.filtered,stage:'filter'},
            {label:'Отсев быстрой оценкой',value:value(funnel.prescreen_rejected),stage:'prescreen'},
            {label:'Полных оценок',value:value(funnel.analyzed),stage:'analysis'}
        ].map(metric => ({...metric,active:running && !data.stopping && !data.paused && !data.progress?.queued && metric.stage === data.stage}));
        view.reasons = Object.entries(funnel.filtered_by || {}).filter(([,n])=>value(n)>0).map(([key,n])=>({label:reasons[key] || 'Другие фильтры',value:n})).reduce((all,item)=>{
            const previous=all.find(row=>row.label===item.label); if(previous)previous.value+=item.value;else all.push(item);return all;
        },[]).sort((a,b)=>b.value-a.value);
        if (value(funnel.duplicates)>0) view.duplicates=funnel.duplicates;
    }
    return view;
}
