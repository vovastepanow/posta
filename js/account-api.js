import { $, api, apiUrl, ask } from './core.js';

// ---- API: токен для постов в подборку ----

/** Пример curl с адресом этого сайта и (если токен только что создан) самим токеном. */
function renderApiCurl(token = '<ТОКЕН>') {
    const url = new URL(apiUrl('api_add_post'), location.href).href;
    $('api-curl').textContent = `curl -X POST '${url}' \\\n  -H 'Authorization: Bearer ${token}' \\\n  -H 'Content-Type: application/json' \\\n  -d '{"text": "Подпись к посту", "image_url": "https://example.com/photo.jpg"}'`;
}

export async function loadApiToken() {
    renderApiCurl();
    try {
        const { exists } = await api('api_token_status');
        $('api-token-state').textContent = exists ? 'Токен создан. Самого токена не видно: если потеряли — создайте новый.' : 'Токена пока нет.';
        $('api-token-revoke').hidden = !exists;
        $('api-token-create').textContent = exists ? 'Создать новый токен' : 'Создать токен API';
    } catch (error) { $('api-token-state').textContent = error.message; }
}

export function initializeApiToken() {
    $('api-token-create').addEventListener('click', async () => {
        if (!$('api-token-revoke').hidden && !(await ask('Старый токен перестанет работать.', { title: 'Создать новый токен?', ok: 'Создать' }))) return;
        try {
            const { token } = await api('api_token_create', { body: null });
            $('api-token-value').textContent = token;
            $('api-token-box').hidden = false;
            await loadApiToken();
            renderApiCurl(token);
        } catch (error) { $('api-token-state').textContent = error.message; }
    });
    $('api-token-revoke').addEventListener('click', async () => {
        if (!(await ask('Скрипты с ним перестанут работать.', { title: 'Отозвать токен?', ok: 'Отозвать', danger: true }))) return;
        try { await api('api_token_revoke', { body: null }); $('api-token-box').hidden = true; await loadApiToken(); } catch (error) { $('api-token-state').textContent = error.message; }
    });
}
