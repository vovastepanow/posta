import { $, api, el, pluralRu } from './core.js';

const postCount = n => n + ' ' + pluralRu(n, 'пост', 'поста', 'постов');

export function initializePreparedTopics(select) {
    const picker = $('prepared-picker'), grid = $('prepared-topics'), status = $('prepared-status');
    let generation = 0, selecting = false;
    picker.addEventListener('toggle', async () => {
        if (!picker.open || selecting) return;
        const request = ++generation;
        grid.replaceChildren();
        status.textContent = 'Проверяем запас…';
        try {
            const { collections = [] } = await api('prepared_topics');
            if (request !== generation) return;
            for (const topic of collections) {
                const count = Number(topic.ready_count || 0);
                const label = !topic.selectable ? 'Пока нет доступного запаса' :
                    topic.stale ? 'Перепроверить запас' : 'В общем запасе ' + postCount(count);
                const button = el('button', { type: 'button', className: 'prepared-topic', disabled: !topic.selectable },
                    el('strong', { textContent: topic.topic }), el('span', { textContent: topic.description }),
                    el('small', { textContent: label }));
                button.addEventListener('click', async () => {
                    if (selecting || $('topic-save').disabled) return;
                    selecting = true;
                    status.textContent = 'Загружаем публикации с учётом ваших фильтров…';
                    try {
                        const result = await select(topic.topic);
                        status.textContent = 'В вашей подборке по теме «' + topic.topic + '» ' + postCount(result.prepared_count) + '.';
                    } catch (error) {
                        status.textContent = 'Не удалось открыть подборку. ' + error.message;
                    } finally { selecting = false; }
                });
                grid.append(button);
            }
            status.textContent = collections.some(t => t.selectable) ? 'При выборе темы учтём ваши фильтры и уже просмотренные посты.' :
                'Подборки наполняются. Пока можно ввести свою тему поиска.';
        } catch (error) {
            if (request === generation) status.textContent = 'Не удалось проверить запас. ' + error.message;
        }
    });
}
