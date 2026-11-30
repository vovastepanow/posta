import assert from 'node:assert/strict';
import { collectSourcePages } from '../js/source-pages.js';

const pages = {
    '': { sources: [{ source_id: 'a', name: 'old' }, { source_id: 'b' }], next_after: '1' },
    '1': { sources: [{ source_id: 'a', name: 'new' }, { source_id: 'c' }, {}] }
};
const result = await collectSourcePages(async after => pages[after], { state: 'candidate' });
assert.deepEqual(result, { sources: [{ source_id: 'a', name: 'new' }, { source_id: 'b' }, { source_id: 'c' }], snapshotAvailable: true });
assert.deepEqual(await collectSourcePages(async () => ({ snapshot_available: false }), { state: 'found' }), { sources: [], snapshotAvailable: false });
await assert.rejects(collectSourcePages(async () => ({ next_after: '1' }), { state: 'active' }), /пагинацию/);
await assert.rejects(collectSourcePages(async after => ({ next_after: after === '1' ? '2' : '1' })), /пагинацию/);
await assert.rejects(collectSourcePages(async () => ({ next_after: '1' }), { maxPages: 1 }), /пагинацию/);
const controller = new AbortController();
await assert.rejects(collectSourcePages(async () => { controller.abort(); return { sources: [] }; }, { signal: controller.signal }), { name: 'AbortError' });
console.log('Source pagination checks passed.');

import { autopilotSourceIdentity, autopilotExportSafeValue, autopilotExportSourcesForTopic, autopilotDiagnosticReport } from '../js/source-autopilot-model.js';
assert.equal(autopilotSourceIdentity('telegram:sample_channel').url, 'https://t.me/sample_channel');
assert.equal(autopilotSourceIdentity('vk:invalid/name').url, '');
assert.equal(autopilotSourceIdentity('rss:https://api.vc.ru/feed?subsitesids=123').display, 'Раздел vc.ru · #123');
assert.equal(autopilotExportSafeValue('https://user:pass@example.com/feed?token=secret&x=1'), 'https://[redacted]@example.com/feed?token=[redacted]&x=1');
const exported = await autopilotExportSourcesForTopic({topic:'SMM',mode:'auto'}, async ({state}) => ({
    sources: state === 'candidate' ? [{source_id:'a',state:'candidate'}] :
        state === 'active' ? [{source_id:'a',state:'active',review_evidence:{review_samples:[{text:'fixture'}]}},{source_id:'b',state:'active'}] : [],
}));
assert.equal(exported.count, 2);
assert.equal(exported.counts.candidate, 0);
assert.equal(exported.counts.active, 2);
assert.equal(exported.with_post_evidence, 1);
assert.equal(exported.without_post_evidence, 1);
console.log('Autopilot source identity and export snapshot checks passed');

const diagnostic = JSON.parse(autopilotDiagnosticReport({ topics: [
    { topic:'new', last_unique_source_candidates:3, last_new_source_candidates:2, last_known_source_candidates:1, last_search_source_ids:['private-identity'] },
    { topic:'historical', last_source_candidates:5 },
] }));
assert.equal(diagnostic.topics[0].last_unique_source_candidates, 3);
assert.equal(diagnostic.topics[0].last_new_source_candidates, 2);
assert.equal(diagnostic.topics[0].last_known_source_candidates, 1);
assert.equal(diagnostic.topics[0].last_search_source_ids, undefined);
assert.equal(diagnostic.topics[1].last_new_source_candidates, undefined);
