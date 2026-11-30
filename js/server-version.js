// Independent of the application boot: still works if authentication or an
// app module fails. Resolve relative to this module to support a base path.
const labels = document.querySelectorAll('[data-server-version]');
if (labels.length) {
    fetch(new URL('../server-version', import.meta.url), {
        cache: 'no-store',
        credentials: 'omit',
        signal: AbortSignal.timeout(10000)
    }).then(response => {
        if (!response.ok) throw new Error('version unavailable');
        return response.json();
    }).then(({revision}) => {
        if (!/^[a-f0-9]{7}$/.test(revision)) throw new Error('version unavailable');
        labels.forEach(label => {
            label.textContent = 'Версия: ' + revision;
            label.setAttribute('aria-label', 'Версия сервера: ' + revision);
        });
    }).catch(() => {
        labels.forEach(label => {
            label.textContent = 'Версия: неизвестна';
            label.setAttribute('aria-label', 'Версия сервера неизвестна');
        });
    });
}
