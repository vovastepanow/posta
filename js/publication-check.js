/** Ракета по предварительной проверке поста: перечёркнута (нельзя) или с жёлтой точкой (замечания). */
export function applyRocketCheck(buttonEl, check, idleTitle = 'Запостить') {
    const problems = [...(check?.problems || []), ...(check?.warnings || [])];
    const blocked = check?.status === 'blocked';
    buttonEl.classList.toggle('rocket-blocked', blocked);
    buttonEl.classList.toggle('rocket-warn', !blocked && problems.length > 0);
    buttonEl.title = problems.length ? `${blocked ? 'Запостить нельзя' : 'Есть замечания'}: ${problems.join(' · ')}` : idleTitle;
}
