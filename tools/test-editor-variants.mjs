import assert from 'node:assert/strict';
import {cloneDraft,cloneEditorMedia,clonePoll,cloneExtras,draftFor,draftPayload,draftProblem,draftNeedsQueue,draftHasContent,payloadAllowsSourceLink} from '../js/editor-variants.js';
const base={text:'A',media:[{kind:'photo',src:'https://example.com/a.jpg'}],tags:['#a'],poll:null,extras:{}};
const tg={value:'tg:main'};
const x={value:'x:1',capabilities:{platform:'x',kinds:['photo'],mediaMax:4,textLimit:[280,280],poll:false,extras:['first_comment']}};
const variants={'tg:main':cloneDraft(base)};
variants['tg:main'].media.push({kind:'photo',src:'https://example.com/b.jpg'});
variants['tg:main'].text='B';
variants['tg:main'].extras.styled_text=true;
assert.equal(base.media.length,1);
assert.equal(draftFor(base,variants,x.value).text,'A');
assert.equal(draftPayload(draftFor(base,variants,tg.value)).media.length,2);
assert.equal(draftProblem(tg,variants['tg:main']),'');
assert.equal(draftProblem(x,base),'');
assert.equal(draftProblem(x,variants['tg:main']),'');
assert.equal(draftPayload({...base,text:'**Bold** [Read](https://example.com/a)',extras:{styled_text:true}},x).text,'Bold Read (https://example.com/a)');
assert.equal(draftNeedsQueue(variants['tg:main']),true);
assert.equal(draftNeedsQueue(base),false);
const card={...cloneDraft(base),extras:{location:{latitude:'0',longitude:'0'}}};
assert.equal(draftPayload(card).media.length,0);
assert.equal(draftPayload(card).text,'');
assert.equal(draftProblem(tg,card),'');
assert.equal(draftHasContent({extras:{max_sticker:'a'}}),true);
assert.equal(draftPayload({...cloneDraft(base),poll:{question:'Q',options:['A','B']}}).media.length,0);
console.log('editor variant isolation tests passed');

assert.equal(payloadAllowsSourceLink(draftPayload(base)),true);
assert.equal(payloadAllowsSourceLink(draftPayload({...base,extras:{ig_story:true}})),false);
assert.equal(payloadAllowsSourceLink(draftPayload(card)),false);
assert.equal(payloadAllowsSourceLink(draftPayload({...base,media:[{kind:'video_note'}]})),false);
assert.equal(payloadAllowsSourceLink(draftPayload({...base,poll:{question:'Q',options:['A','B']}})),false);
assert.equal(payloadAllowsSourceLink(draftPayload({...base,poll:{question:'Q',options:['A','B'],with_content:true}})),true);

import {editorRecordKey} from '../js/source-format.js';
assert.notEqual(editorRecordKey({text:'First text'}),editorRecordKey({text:'Second text'}));
assert.notEqual(editorRecordKey({video:'a',image:'same'}),editorRecordKey({video:'b',image:'same'}));
assert.equal(editorRecordKey({source_key:'telegram:abcde',post_id:'12',image:'old'}),editorRecordKey({source_key:'telegram:abcde',post_id:'12',image:'new'}));
assert.notEqual(editorRecordKey({source_key:'telegram:abcde',post_id:'12'}),editorRecordKey({source_key:'telegram:other',post_id:'12'}));

import {editorArticleURL,editorDestinationSelection} from '../js/source-format.js';
assert.equal(editorArticleURL({url:'https://vc.ru/123456',source_url:'https://example.com/feed'}),'https://vc.ru/123456');
assert.equal(editorArticleURL({url:'javascript:alert(1)',source_url:'https://example.com/a'}),'https://example.com/a');
const destinations=[{value:'tg:main'},{value:'vk:group'},{value:'tg:second'}];
assert.deepEqual(editorDestinationSelection(destinations,['primary','group','second'],'primary'),['tg:main','vk:group','tg:second']);
assert.throws(()=>editorDestinationSelection(destinations,['missing'],'primary'));

assert.notEqual(editorRecordKey({url:'https://example.org/1',source_url:'https://example.org/feed'}),editorRecordKey({url:'https://example.org/2',source_url:'https://example.org/feed'}));

const fileIdentity = { name: 'cover.jpg' };
const initialMedia = [{kind:'video',src:'video',cover:{name:'cover.jpg',file:fileIdentity}}];
const mediaCopy = cloneEditorMedia(initialMedia);
mediaCopy[0].cover.name = 'new name';
assert.equal(initialMedia[0].cover.name, 'cover.jpg');
assert.equal(mediaCopy[0].cover.file, fileIdentity);
const initialPoll = {question:'Q',options:['A','B'],multiple:1};
const pollCopy = clonePoll(initialPoll);
pollCopy.options.push('C');
assert.deepEqual(initialPoll.options, ['A','B']);
assert.equal(pollCopy.multiple, true);
assert.equal(pollCopy.duration_minutes, 1440);
const initialExtras = {buttons:[{text:'A',url:'https://example.com'}],location:{latitude:'1',longitude:'2'}};
const extrasCopy = cloneExtras(initialExtras);
extrasCopy.buttons[0].text = 'B';
extrasCopy.location.latitude = '3';
assert.equal(initialExtras.buttons[0].text, 'A');
assert.equal(initialExtras.location.latitude, '1');
assert.equal(extrasCopy.preview, 'default');

import {futureItemKey,futureDraftHasRecord} from '../js/future-draft.js';
const articleA = {article_source:true, url:'https://example.com/a', image:'cover.jpg', text:'A'};
const articleB = {...articleA,url:'https://example.com/b',text:'B'};
const videoA = {video:'a.mp4',image:'cover.jpg',source_url:'https://example.com/feed'};
const videoB = {...videoA,video:'b.mp4'};
assert.notEqual(futureItemKey(articleA),futureItemKey(articleB));
assert.notEqual(futureItemKey(videoA),futureItemKey(videoB));
assert.notEqual(editorRecordKey({source_url:'https://example.com/feed',text:'A'}),editorRecordKey({source_url:'https://example.com/feed',text:'B'}));
const onlyVariant = {items:[futureItemKey(articleA)],variants:{'tg:main':{text:'A'}}};
assert.equal(futureDraftHasRecord(onlyVariant,articleA),true);
assert.equal(futureDraftHasRecord(onlyVariant,articleB),false);
assert.equal(futureDraftHasRecord({items:['media:cover.jpg'],text:'A'},articleB),false);
assert.equal(futureDraftHasRecord({items:['media:cover.jpg'],text:'A'},{image:'cover.jpg'}),true);
assert.equal(futureDraftHasRecord({items:[futureItemKey(articleA)]},articleA),false);

import {EXTRA_KEYS,extraActive} from '../js/editor-capabilities.js';
import {fileKind,urlMediaKind} from '../js/editor-media.js';
assert.deepEqual(Object.keys(cloneExtras({})).sort(), [...EXTRA_KEYS].sort());
assert.equal(EXTRA_KEYS.some(key=>extraActive(cloneExtras({}),key)),false);
for (const d of [
    base, {...base,poll:{question:'Q',options:['A','B']}},
    {...base,extras:{location:{latitude:'0',longitude:'0'}}},
    {...base,extras:{preview:'default'}}, {...base,extras:{preview:'off'}},
    {...base,media:[{kind:'video',cover:{name:'cover.jpg'}}]},
    {...base,media:[{kind:'audio'}]}, {...base,media:[{kind:'image',name:'a.gif'}]},
]) {
    const p = draftPayload(d);
    const reference = Boolean(p.poll) || p.media.some(m=>m.cover||['audio','document','voice','sticker','video_note'].includes(m.kind)) ||
        EXTRA_KEYS.some(key=>extraActive(p.extras,key));
    assert.equal(draftNeedsQueue(d),reference);
}
for (const [name,type,want] of [
    ['a.TGS','application/octet-stream','sticker'], ['a.docx','application/zip','document'],
    ['a.ogg','audio/ogg','voice'], ['a.m4a','video/mp4','audio'],
    ['a.mp4','video/mp4','video'], ['a.gif','image/gif','image'],
    ['a.xyz','application/octet-stream',''],
]) assert.equal(fileKind({name,type}),want);
for (const [path,want] of [['/a.MP4','video'],['/a.pdf','document'],['/a.mp3','audio'],['/a.opus','voice'],['/a','image']])
    assert.equal(urlMediaKind(path),want);
