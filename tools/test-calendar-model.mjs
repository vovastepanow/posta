import assert from 'node:assert/strict';
import { calendarPresentationIndex, calendarCardSignature, calendarDisabledChannels, calendarGhostFor } from '../js/calendar-presentation.js';
import { addDays, calendarAgenda, calendarAgendaIndex, dayAgenda, freeSlots, freeSlotsForChannels, slotTimes, summary, layoutDay, layoutRow, raiseAtBottom, raiseAtEnd } from '../js/calendar-model.js';

const start = new Date(2026, 10, 23).getTime();
const end = addDays(start, 7);
const channel = { id: 'a', schedule: { slots: Object.fromEntries(Array.from({ length: 7 }, (_, i) => [i + 1, ['00:00', '10:00', '15:30']])) } };
const other = { ...channel, id: 'b' };
const channels = [channel, other];
const posts = [
    { id: 1, channel: 'a', at: (start - 60000) / 1000, status: 'sent' },
    { id: 2, channel: 'a', at: (start + 10 * 3600000 + 60000) / 1000, status: 'queued' },
    { id: 3, channel: 'b', at: (start + 10 * 3600000 + 61000) / 1000, status: 'telegram' },
    { id: 4, channel: 'a', at: (start + 15.5 * 3600000) / 1000, status: 'failed' },
    { id: 5, channel: 'c', at: (start + 15.5 * 3600000) / 1000, status: 'queued' },
    { id: 6, channel: 'b', at: (start + 15.5 * 3600000) / 1000, status: 'queued' },
];
const now = start - 120000;
function referenceSlots(c, from, to) {
    return slotTimes(c.schedule, from, to - 1)
        .filter(at => at > now && !posts.some(p => p.channel === c.id && Math.abs(p.at * 1000 - at) <= 60000))
        .map(at => ({ kind: 'slot', at, channel: c }));
}
function referenceDay(day) {
    const next = addDays(day, 1);
    return [
        ...posts.filter(p => channels.some(c => c.id === p.channel) && p.at * 1000 >= day && p.at * 1000 < next)
            .map(post => ({ kind: 'post', at: post.at * 1000, post })),
        ...channels.flatMap(c => referenceSlots(c, day, next)),
    ].sort((a, b) => a.at - b.at);
}
const agenda = calendarAgenda(posts, channels, now);
for (let d = start; d < end; d = addDays(d, 1)) {
    assert.deepEqual(agenda(d), referenceDay(d));
    assert.deepEqual(dayAgenda(posts, channels, d, now), referenceDay(d));
}
assert.deepEqual(agenda(start + 3600000), referenceDay(start + 3600000));
const reusable = calendarAgendaIndex(posts, channels);
assert.deepEqual(reusable(start, now), agenda(start));
const firstRows = reusable(start, now);
const later = start + 12 * 3600000;
assert.deepEqual(reusable(start, later), dayAgenda(posts, channels, start, later));
assert.deepEqual(reusable(start + 3600000, later), dayAgenda(posts, channels, start + 3600000, later));
if (firstRows.length) firstRows[0].at = -1;
firstRows.pop();
assert.deepEqual(reusable(start, now), agenda(start));
for (let i = 0; i < 80; i++) reusable(addDays(start, i), now);
assert.deepEqual(reusable(start, now), agenda(start));
assert.deepEqual(freeSlots(channel, posts, start, end, now), referenceSlots(channel, start, end));
assert.deepEqual(summary(posts, channels, start, now), { queued: 3, freeThisWeek: channels.flatMap(c => referenceSlots(c, start, end)).length });
// Helsinki changes from UTC+2 to UTC+3 on March 29, 2026.
const spring = slotTimes({ tz: 'Europe/Helsinki', slots: { 6: ['10:00'], 7: ['10:00'] } }, Date.UTC(2026, 2, 28), Date.UTC(2026, 2, 30));
assert.deepEqual(spring, [Date.UTC(2026, 2, 28, 8), Date.UTC(2026, 2, 29, 7)]);
const autumn = slotTimes({ tz: 'Europe/Helsinki', slots: { 6: ['10:00'], 7: ['10:00'] } }, Date.UTC(2026, 9, 24), Date.UTC(2026, 9, 26));
assert.deepEqual(autumn, [Date.UTC(2026, 9, 24, 7), Date.UTC(2026, 9, 25, 8)]);
console.log('Calendar agenda, occupancy boundaries, order and DST checks passed.');

const row = (minute, kind = 'post') => ({ at: minute * 60000, kind });
const wide = { originMs: 0, pxPerMinute: 1, colWidth: 240, cardHeight: 40 };
const horizontal = { originMs: 0, pxPerMinute: 1, rowHeight: 100, rowWidth: 500, cardWidth: 40, cardHeight: 50 };
const events = [row(0), row(20), row(40), row(120)];
assert.deepEqual(layoutDay(events, wide).map(({ type, left, top, width }) => ({ type, left, top, width })), [
    { type: 'card', left: 0, top: 0, width: 120 },
    { type: 'card', left: 120, top: 20, width: 120 },
    { type: 'card', left: 0, top: 40, width: 120 },
    { type: 'card', left: 0, top: 120, width: 240 },
]);
assert.deepEqual(layoutRow(events, horizontal).map(({ type, left, top, height }) => ({ type, left, top, height })), [
    { type: 'card', left: 0, top: 0, height: 50 },
    { type: 'card', left: 20, top: 50, height: 50 },
    { type: 'card', left: 40, top: 0, height: 50 },
    { type: 'card', left: 120, top: 0, height: 50 },
]);
const overlap = [row(12), row(12), row(12), row(12)];
const stack = layoutDay(overlap, wide)[0];
assert.deepEqual([stack.type, stack.items, stack.from, stack.to], ['stack', overlap, 720000, 720000]);
assert.equal(layoutRow(overlap, horizontal)[0].type, 'stack');
assert.equal(layoutDay(overlap.slice(0, 2), { ...wide, colWidth: 100 })[0].type, 'cover');
assert.deepEqual(layoutDay([row(10), row(10, 'slot')], { ...wide, colWidth: 100 }).map(i => i.type), ['card', 'card']);
const verticalEdge = [{ top: -1 }, { top: 60 }, { top: 85 }, { top: 110 }];
const horizontalEdge = verticalEdge.map(({ top }) => ({ left: top }));
raiseAtBottom(verticalEdge, 30, 100);
raiseAtEnd(horizontalEdge, 30, 100);
assert.deepEqual(verticalEdge, [{ top: -1 }, { top: 40, raisedFrom: 60 }, { top: 70, raisedFrom: 85 }, { top: 110 }]);
assert.deepEqual(horizontalEdge, verticalEdge.map(({ top, ...rest }) => ({ left: top, ...rest })));
assert.deepEqual(layoutDay([], wide), []);
assert.deepEqual(layoutRow([], horizontal), []);
console.log('Calendar collision lanes, stacks, slots and edge positioning checks passed.');

// Group order and channel labels are part of the rendered card, not only
// the post payload. Cached DOM must update when another copy is cancelled.
const groupPost = { id: 'p', group: 'g', channel: 'a', text: 'caption', at: 1 };
const copy = { ...groupPost, id: 'q', channel: 'b' };
const lanes = [{ id: 'a', title: 'A' }, { id: 'b', title: 'B' }];
const colors = ['#123456', '#abcdef'];
const indexed = calendarPresentationIndex([groupPost, copy, { ...copy, id: 'r' }], lanes, colors);
assert.deepEqual(indexed.groupChannels(groupPost), ['a', 'b']);
assert.equal(indexed.groupCopies(groupPost).length, 3);
assert.deepEqual(indexed.laneOf('missing'), { color: 'var(--faint)', title: 'Другие' });
const sig = (p, index) => calendarCardSignature(p, 'full', false, false, index);
const original = sig(groupPost, indexed);
assert.equal(original, sig({ ...groupPost }, indexed));
assert.notEqual(original, sig(groupPost, calendarPresentationIndex([groupPost], lanes, colors)));
assert.notEqual(original, sig(groupPost, calendarPresentationIndex([groupPost, copy], [{ id: 'a', title: 'Renamed' }, lanes[1]], colors)));
assert.notEqual(original, sig(groupPost, calendarPresentationIndex([groupPost, copy], [...lanes].reverse(), colors)));
assert.notEqual(original, sig({ ...groupPost, kind: 'video' }, indexed));
assert.notEqual(original, sig({ ...groupPost, full_text: 'tooltip' }, indexed));
assert.notEqual(sig({ ...groupPost, text: 'a|b', full_text: 'c' }, indexed),
    sig({ ...groupPost, text: 'a', full_text: 'b|c' }, indexed));
console.log('Calendar presentation index and card cache checks passed.');

assert.deepEqual(freeSlotsForChannels(channels, posts, start, end, now),
    channels.flatMap(c => freeSlots(c, posts, start, end, now)));
assert.deepEqual([...calendarDisabledChannels([{id:'a'},{id:'b'}],['a','b','old'])],['b']);
assert.deepEqual([...calendarDisabledChannels([{id:'a'}],['a'])],[]);
assert.deepEqual([...calendarDisabledChannels([{id:'a'}],{bad:true})],[]);
const simultaneous = [
    {channel:'a',slot_at:100, text:'A'},
    {channel:'b',slot_at:100, text:'B'},
];
assert.equal(calendarGhostFor(simultaneous,{channel:{id:'b'},at:100000}).text,'B');
assert.equal(calendarGhostFor(simultaneous,{channel:{id:'c'},at:100000}),undefined);
assert.equal(calendarGhostFor(simultaneous,{channel:{id:'b'},at:160000}),undefined);
