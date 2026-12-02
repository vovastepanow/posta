import { chromium } from 'playwright';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { readFile } from 'node:fs/promises';
import path from 'node:path';

const root=path.resolve(process.argv[2]||'.');
const server=createServer(async(req,res)=>{
    try{
        const p=new URL(req.url,'http://localhost').pathname;
        if(p==='/'){res.setHeader('Content-Type','text/html; charset=utf-8');return res.end('<!doctype html><html><head><meta name="viewport" content="width=device-width, initial-scale=1"><link rel="stylesheet" href="/css/app.css?v=style-split-1"><link rel="stylesheet" href="/css/app-dialogs.css?v=style-split-1"><link rel="stylesheet" href="/css/app-calendar.css?v=style-split-1"><link rel="stylesheet" href="/css/app-components.css?v=style-split-1"></head><body></body></html>');}
        if(p==='/server-version'){
            res.setHeader('Content-Type','application/json');
            return res.end(JSON.stringify({revision:'069f80b'}));
        }
        if(p==='/public-test'){
            res.setHeader('Content-Type','text/html; charset=utf-8');
            return res.end(await readFile(path.join(root,'index.html'),'utf8'));
        }
        if(p==='/index.php' && new URL(req.url,'http://localhost').searchParams.get('action')==='auth_status'){
            res.setHeader('Content-Type','application/json');
            return res.end(JSON.stringify({required:true,logged_in:false,guest:false,registration:true,tg_configured:true,vk_configured:true}));
        }
        if(p==='/home-test'){
            const html=(await readFile(path.join(root,'index.html'),'utf8')).replace(/<script\b[^>]*>[\s\S]*?<\/script>/gi,'').replace('class="app-loading"','class="app-loading is-done"').replace('<body>','<body class="is-owner">').replace('data-tab="rejected-tab" hidden','data-tab="rejected-tab"').replace('class="studio is-app" hidden','class="studio is-app"').replace('class="public-auth public-welcome"','class="public-auth public-welcome" hidden').replace(/data-app-style="([^"]+)" media="not all"/g,'href="$1"');
            res.setHeader('Content-Type','text/html; charset=utf-8');return res.end(html);
        }
        const toolFile={'/planner':'free-tools/content-plan.html','/counter':'free-tools/post-counter.html'}[p];
        if (toolFile) {
            res.setHeader('Content-Type','text/html; charset=utf-8');
            return res.end(await readFile(path.join(root,toolFile),'utf8'));
        }
        if(!/^\/(js|css)\/[\w./-]+\.(js|css)$/.test(p)||p.includes('..')){res.writeHead(404);return res.end();}
        res.setHeader('Content-Type',p.endsWith('.js')?'text/javascript':'text/css');res.end(await readFile(path.join(root,p)));
    }catch{res.writeHead(404);res.end();}
});
await new Promise(resolve=>server.listen(0,'127.0.0.1',resolve));
const browser=await chromium.launch();
try{
    const page=await browser.newPage({viewport:{width:1440,height:900}});
    const errors=[];page.on('pageerror',e=>errors.push(e.message));
    await page.goto('http://127.0.0.1:'+server.address().port);
    await page.evaluate(async()=>{
        const {openPostEditor}=await import('/js/editor.js');
        const {sourceEditorText,articleEditorContent}=await import('/js/source-format.js');
        const full=articleEditorContent({title:'Полная статья',lead:'Короткий анонс',blocks:[{type:'p',text:'Первый абзац'},{type:'h',text:'Раздел'},{type:'list',items:[{text:'Ссылка',links:[['Ссылка','https://example.com/a']]}]},{type:'image',src:'https://example.com/image.jpg',caption:'Подпись'},{type:'p',text:'Последний абзац'}]});
        if(!full.bodyFound||!full.text.endsWith('Последний абзац')||!full.text.includes('[Ссылка](https://example.com/a)')||full.text.includes('Короткий анонс')||full.media.length!==1)throw Error('Full article import failed');
        const {draftPayload,appendEditorMedia}=await import('/js/editor-variants.js');
        const photo=new File(['photo'],'photo.jpg',{type:'image/jpeg'});
        const cover=new File(['cover'],'cover.jpg',{type:'image/jpeg'});
        const attachments=[
            {kind:'image',name:'photo.jpg',file:photo,existing:3},
            {kind:'video',name:'remote.mp4',src:'https://example.com/remote.mp4',cover:{file:cover}},
            {kind:'video',name:'saved.mp4',src:'https://example.com/saved.mp4',existing:0,cover:{existing:true}}
        ];
        const editForm=new FormData();
        if(appendEditorMedia(editForm,attachments,{allowExisting:true})!==2)throw Error('Incorrect multipart file count');
        const expectedEdit=[{kind:'image',name:'photo.jpg',upload:0},{kind:'video',name:'remote.mp4',src:'https://example.com/remote.mp4',cover_upload:1},{kind:'video',name:'saved.mp4',existing:0,cover_existing:true}];
        if(JSON.stringify(JSON.parse(editForm.get('media')))!==JSON.stringify(expectedEdit)||editForm.getAll('files[]').map(f=>f.name).join(',')!=='photo.jpg,cover.jpg')throw Error('Queue attachment manifest or upload order lost');
        const newForm=new FormData();
        appendEditorMedia(newForm,attachments);
        const expectedNew=[expectedEdit[0],expectedEdit[1],{kind:'video',name:'saved.mp4',src:'https://example.com/saved.mp4'}];
        if(JSON.stringify(JSON.parse(newForm.get('media')))!==JSON.stringify(expectedNew))throw Error('Queue-only reference leaked to a new publication');
        const imported=sourceEditorText({text:'Bold\nRead',text_html:'<b>Bold</b><br><a href="https://example.com/a">Read</a>'},'Bold\nRead');
        if(imported.text!=='**Bold**\n[Read](https://example.com/a)'||!imported.styled)throw Error('Rich source import failed');
        const nested=sourceEditorText({text:'Read now',text_html:'<b><a href="https://example.com/a">Read</a> now</b>'},'Read now');
        if(nested.text!=='[Read](https://example.com/a) **now**')throw Error('Nested link lost');
        const fallback=draftPayload({text:imported.text,extras:{styled_text:true}},{value:'vk:2',capabilities:{extras:[]}});
        if(fallback.text!=='Bold\nRead (https://example.com/a)'||fallback.extras.styled_text)throw Error('Plain source fallback failed');
        const tg={value:'tg:main',label:'Telegram'};
        const vk={value:'vk:2',label:'VK',capabilities:{platform:'vk',kinds:['photo','video','document'],mediaMax:10,textLimit:[16384,16384],poll:true,pollLimits:{question_max:300,options_max:10,option_max:100,multiple:true,with_content:true,media_max:9},extras:['first_comment','close_comments']}};
        window.result=null;
        openPostEditor({key:'browser-test',targets:[tg,vk],picked:[tg.value,vk.value],media:[],original:'Общий текст',onSubmit:async post=>{window.result=post;}});
    });
    const text=page.locator('.pe-text');
    await text.waitFor({state:'visible'});
    assert.equal(await text.inputValue(),'Общий текст');
    assert.equal(await page.locator('.pe-demo-error').count(),0);
    assert.equal(await page.locator('.pe-settings-column .pe-target-option').count(),2);
    assert.equal(await page.locator('.pe-compose-column .pe-attachment-section').count(),1);
    await page.locator('.pe-settings-open').click();
    assert.equal(await page.locator('.pe-extra-section').isVisible(),true);
    await page.getByRole('button',{name:'← Назад',exact:true}).click();
    assert.equal(await page.locator('.pe-extra-section').isVisible(),false);
    await page.setViewportSize({width:975,height:899});
    await page.waitForTimeout(100);
    const compact=await page.locator('.pe-window').evaluate(e=>[...e.querySelectorAll('.pe-compose-column,.pe-settings-column,.pe-variant-bar')].map(n=>({name:n.className,client:n.clientHeight,scroll:n.scrollHeight,width:n.clientWidth,scrollWidth:n.scrollWidth})));
    assert.ok(compact.every(n=>n.scroll<=n.client+2&&n.scrollWidth<=n.width+2),JSON.stringify(compact));
    await page.setViewportSize({width:1440,height:900});
    const desktop=await page.locator('.pe-window').evaluate(e=>({height:e.getBoundingClientRect().height,bodyOverflow:getComputedStyle(e.querySelector('.pe-body')).overflowY,left:e.querySelector('.pe-compose-column').getBoundingClientRect().left,right:e.querySelector('.pe-settings-column').getBoundingClientRect().left,footer:e.querySelector('.pe-footer').getBoundingClientRect().bottom,bottom:e.getBoundingClientRect().bottom}));
    assert.ok(desktop.height>=830&&desktop.bodyOverflow==='hidden'&&desktop.left<desktop.right&&desktop.footer<=desktop.bottom,JSON.stringify(desktop));
    assert.equal(await page.locator('.pe-checks').isVisible(),false);
    assert.equal(await page.locator('.pe-attachment-section h3').first().textContent(),'Вложения');
    assert.equal(await page.locator('.pe-attachment-section .pe-chip-poll').count(),1);
    assert.equal(await page.locator('.pe-chips .pe-chip-poll').count(),0);
    await page.locator('.pe-variant-tab').filter({hasText:'Telegram'}).click();
    await page.locator('.pe-attachment-section [data-extra-card=location]').click();
    assert.equal(await text.isVisible(),false);
    assert.equal(await page.locator('.pe-attachment-section').isVisible(),true);
    assert.equal(await page.locator('.pe-checks').isVisible(),true);
    await page.getByLabel('Широта',{exact:true}).fill('60');
    await page.getByLabel('Долгота',{exact:true}).fill('24');
    assert.equal(await page.locator('.pe-checks').isVisible(),false);
    await page.locator('.pe-attachment-section [data-extra-card=location]').click();
    assert.equal(await text.inputValue(),'Общий текст');
    await page.locator('.pe-attachment-section [data-extra-card=contact]').click();
    assert.equal(await page.locator('.pe-checks').isVisible(),true);
    await page.getByLabel('Имя',{exact:true}).fill('Тест');
    await page.getByLabel('Телефон +…',{exact:true}).fill('+3581234567');
    assert.equal(await page.locator('.pe-checks').isVisible(),false);
    await page.locator('.pe-attachment-section [data-extra-card=contact]').click();
    assert.equal(await text.inputValue(),'Общий текст');
    await text.fill('Telegram text');
    await text.evaluate(t=>t.setSelectionRange(0,8));
    await page.locator('.pe-format-action').first().click();
    assert.equal(await page.locator('.pe-format-preview b').textContent(),'Telegram');
    await page.locator('.pe-window input[type=file]').first().setInputFiles({name:'clip.mp4',mimeType:'video/mp4',buffer:Buffer.from('video fixture')});
    await page.locator('.pe-card input[type=file]').setInputFiles({name:'cover.png',mimeType:'image/png',buffer:Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jXxkAAAAASUVORK5CYII=','base64')});
    await page.locator('.pe-cover-remove').waitFor({state:'visible'});
    assert.ok((await page.locator('.pe-card video').getAttribute('poster')).startsWith('blob:'));
    await page.locator('.pe-variant-tab').filter({hasText:'VK'}).click();
    assert.equal(await text.inputValue(),'Общий текст');
    await text.fill('VK text');
    await page.locator('.pe-chip-poll').click();
    await page.locator('.pe-poll-options').waitFor({state:'visible'});
    assert.equal(await page.locator('.pe-attachment-section .pe-poll-options').isVisible(),true);
    assert.equal(await page.locator('.pe-checks').isVisible(),true);
    await page.getByLabel('Добавить текст и медиа к опросу').check();
    await page.getByPlaceholder('Вопрос опроса').fill('Вопрос?');
    await page.locator('.pe-poll-options input').nth(0).fill('Да');
    await page.locator('.pe-poll-options input').nth(1).fill('Нет');
    assert.equal(await text.inputValue(),'VK text');
    await page.locator('.pe-variant-tab').filter({hasText:'Общая'}).click();
    assert.equal(await text.inputValue(),'Общий текст');
    assert.equal(await page.locator('.pe-btn-primary').isEnabled(),true);
    assert.equal(await page.locator('.pe-checks').isVisible(),false);
    await page.setViewportSize({width:390,height:844});
    const bounds=await page.locator('.pe-window').evaluate(e=>({width:e.getBoundingClientRect().width,scroll:e.scrollWidth,client:e.clientWidth,body:e.querySelector('.pe-body').scrollWidth,bodyClient:e.querySelector('.pe-body').clientWidth}));
    assert.ok(bounds.width<=391&&bounds.scroll<=bounds.client+2&&bounds.body<=bounds.bodyClient+2,JSON.stringify(bounds));
    assert.equal(await page.locator('.pe-demo-error').count(),0);
    await page.locator('.pe-btn-primary').click();
    await page.waitForFunction(()=>window.result!==null);
    const post=await page.evaluate(()=>window.result);
    assert.equal(post.payloads['tg:main'].text,'**Telegram** text');
    assert.equal(post.payloads['tg:main'].extras.styled_text,true);
    assert.equal(post.payloads['tg:main'].media[0].cover.name,'cover.png');
    assert.equal(post.payloads['vk:2'].media.length,0);
    assert.equal(post.payloads['vk:2'].text,'VK text');
    assert.equal(post.payloads['vk:2'].poll.with_content,true);
    assert.deepEqual(post.payloads['vk:2'].poll.options,['Да','Нет']);
    // A long poll in a short mobile viewport must not make the last
    // option inaccessible. A selected pane can scroll only as a last resort.
    await page.setViewportSize({width:390,height:500});
    await page.evaluate(async()=>{
        const {openPostEditor}=await import('/js/editor.js');
        const tg={value:'tg:main',label:'Telegram'};
        openPostEditor({key:'short-poll-test',targets:[tg],picked:[tg.value],media:[],original:'',poll:{question:'Long poll?',options:Array.from({length:10},(_,i)=>'Option '+(i+1)),multiple:false},onSubmit:async()=>{}});
    });
    const pane=page.locator('.pe-compose-column');
    await page.waitForFunction(()=>document.querySelector('.pe-compose-column')?.dataset.overflow==='true');
    assert.equal(await pane.evaluate(n=>getComputedStyle(n).overflowY),'auto');
    const lastOption=page.getByPlaceholder('Вариант 10',{exact:true});
    await lastOption.scrollIntoViewIfNeeded();
    await lastOption.fill('Last reachable option');
    assert.equal(await lastOption.inputValue(),'Last reachable option');
    await page.waitForFunction(()=>{const n=document.querySelector('input[placeholder="Вариант 10"]');if(!n)return false;const r=n.getBoundingClientRect(),p=n.closest('.pe-compose-column').getBoundingClientRect();return r.top>=p.top-2&&r.bottom<=p.bottom+2;},{},{timeout:5000});
    const previewPage=await browser.newPage({viewport:{width:900,height:700}});
    previewPage.on('pageerror',e=>errors.push(e.message));
    await previewPage.goto('http://127.0.0.1:'+server.address().port);
    await previewPage.evaluate(async()=>{
        const {fromRecord}=await import('/js/post-adapters.js');
        const {openPostView}=await import('/js/post-view.js');
        const post=fromRecord({text:'Проверяем общий просмотр',source:'Telegram | Example',source_url:'https://t.me/example/1',why_relevant:'Соответствует теме'});
        window.previewAction=0;
        openPostView([post],0,{actions:()=>[{label:'Тестовое действие',run:()=>{window.previewAction++;}}]});
    });
    await previewPage.locator('.pv').waitFor({state:'visible'});
    assert.equal(await previewPage.locator('.pv-source-name').textContent(),'Example');
    assert.ok((await previewPage.locator('.pv-body').textContent()).includes('Почему отобран: Соответствует теме'));
    await previewPage.getByRole('button',{name:'Тестовое действие'}).click();
    assert.equal(await previewPage.evaluate(()=>window.previewAction),1);
    await previewPage.keyboard.press('Escape');
    await previewPage.locator('.pv').waitFor({state:'hidden'});
    await previewPage.evaluate(async()=>{
        const {fromRecord}=await import('/js/post-adapters.js');
        const {renderPostSheet}=await import('/js/post-view.js');
        const host=document.createElement('div'); host.id='item-post'; host.style.width='600px'; document.body.append(host);
        const image='data:image/svg+xml,'+encodeURIComponent('<svg xmlns="http://www.w3.org/2000/svg" width="400" height="200"><rect width="400" height="200" fill="red"/></svg>');
        renderPostSheet(host,fromRecord({image,source:'Тест'}),{link:false,stats:false});
    });
    await previewPage.waitForFunction(()=>{const img=document.querySelector('#item-post .pv-cell-image img');return img?.complete && img.naturalWidth>0;});
    const mediaLayout=await previewPage.locator('#item-post .pv-mosaic').evaluate(mosaic=>{
        const cell=mosaic.querySelector('.pv-cell-image'), img=cell.querySelector('img');
        const bounds=cell.getBoundingClientRect(), picture=img.getBoundingClientRect();
        return {outer:getComputedStyle(mosaic).backgroundColor,inner:getComputedStyle(cell).backgroundColor,
            sameWidth:Math.abs(bounds.width-picture.width)<1,sameHeight:Math.abs(bounds.height-picture.height)<1};
    });
    assert.deepEqual(mediaLayout,{outer:'rgba(0, 0, 0, 0)',inner:'rgba(0, 0, 0, 0)',sameWidth:true,sameHeight:true});
    assert.equal(await previewPage.locator('#item-post .pv-cell-image').getAttribute('type'),'button');
    await previewPage.close();
    // Load the actual home module with the real markup and a deterministic API.
    const homePage=await browser.newPage({viewport:{width:1440,height:900}});
    homePage.on('pageerror',e=>errors.push(e.message));
    const profileRequests=[];
    const sidebarSourceRequests=[];
    await homePage.route('**/*',route=>{
        const url=new URL(route.request().url());
        if(url.hostname!=='127.0.0.1')return route.abort();
        if(url.pathname!=='/index.php')return route.continue();
        if(url.searchParams.get('action')==='account_info')profileRequests.push(url.searchParams.get('summary'));
        if(url.searchParams.get('action')==='topic_sources')sidebarSourceRequests.push(url.href);
        const fixtures={
            proposals:{items:[
                {item_key:'text',text:'Текстовый пост',text_post:true,timestamp:3,source:'Telegram | Example',why_relevant:'Соответствует теме'},
                {item_key:'photo',text:'Фото поста',display_image:'/fixture.png',timestamp:2},
                {item_key:'video',text:'Видео поста',video_via:'ytdlp',video_pending:true,timestamp:1}
            ]},
            account_info:{user_id:'test-home',auth:{login:'Test'}},
            studio_live:{items:[{item_key:'recent',key:'recent',text:'Краткая карточка',source:'Telegram | Example'}],pool:3,running:false,last_pass:{at:1796100000,funnel:{collected:122,candidates:43,filtered:70,prescreen_rejected:1,analyzed:38,added:1}},source_discovery:{configured:true,running:true,candidates:999}},
            source_autopilot_status:{auto_enabled:true,topics:[{topic:'Архитектура',mode:'auto',running:true,pipeline_phase:'review',auto_sources_active:12,auto_sources_probation:5,auto_candidates:7,available:8,target:30}]} ,
            get_current_item:{item_key:'recent',text:'Полная публикация из пула',text_post:true},
            billing_info:{plan:{title:'Тест'}},
        };
        return route.fulfill({json:fixtures[url.searchParams.get('action')]||{}});
    });
    await homePage.goto('http://127.0.0.1:'+server.address().port+'/home-test');
    await homePage.evaluate(async()=>{
        const {initializeCore,setCurrentTopic}=await import('/js/core.js');
        initializeCore();
        setCurrentTopic('Архитектура');
        await import('/js/home.js');
    });
    await homePage.waitForFunction(()=>document.querySelectorAll('#grid .tile').length===3);
    await homePage.locator('#source-discovery-title').filter({hasText:'Проверяем публикации'}).waitFor();
    assert.deepEqual(await homePage.locator('#source-discovery-counts dd').allTextContents(),['12','5','7']);
    assert.equal(await homePage.locator('#source-discovery-stages [aria-current="step"]').textContent(),'Проверка');
    assert.equal(await homePage.locator('#sourcePipe').count(),0);
    assert.equal(await homePage.locator('#source-discovery-stock').textContent(),'8 / 30');
    assert.equal(await homePage.locator('#content-pipeline-added').textContent(),'1');
    assert.deepEqual(await homePage.locator('#pipe .content-pipeline-row strong').allTextContents(),['122','43','1','38']);
    assert.equal(await homePage.locator('#content-pipeline-badge').textContent(),'Завершён');
    assert.equal(await homePage.locator('#pipe .dot').count(),0);
    assert.ok(await homePage.locator('#console-mini').isVisible());
    await homePage.evaluate(()=>document.body.classList.remove('is-owner'));
    assert.equal(await homePage.locator('#console-mini').isVisible(),false);
    assert.equal(await homePage.locator('#live-panel').isVisible(),false);
    await homePage.evaluate(()=>document.body.classList.add('is-owner'));
    assert.ok(profileRequests.length>0&&profileRequests.every(value=>value==='1'));
    await homePage.evaluate(async()=>{
        const {loadProfileSummary}=await import('/js/profile.js');
        await loadProfileSummary();
    });
    const profileReadsBefore=profileRequests.length;
    await homePage.evaluate(async()=>{
        const {loadProfileSummary}=await import('/js/profile.js');
        await Promise.all([loadProfileSummary(),loadProfileSummary(),loadProfileSummary()]);
    });
    assert.equal(profileRequests.length,profileReadsBefore+1);
    assert.ok(profileRequests.every(value=>value==='1'));
    assert.equal(await homePage.locator('#side-sources, #side-filters, .side-extra, #topic-tabs, .topic-switch, [data-tab="test-tab"]').count(),0);
    assert.equal(await homePage.locator('[data-admin-section="ai-test"] #analyze-form').count(),1);
    assert.equal(sidebarSourceRequests.length,0);
    assert.equal(await homePage.locator('#grid .rejected-reason').count(),0);
    assert.equal(await homePage.getByRole('button',{name:'Убрать из отобранных',exact:true}).count(),3);
    await homePage.locator('#grid .tile').filter({hasText:'Видео поста'}).evaluate(node => { window.savedVideoCard = node; });
    await homePage.locator('#chips button').filter({hasText:'Видео'}).evaluate(node=>{window.savedFilter=node;});
    await homePage.locator('#chips button').filter({hasText:'Видео'}).click();
    assert.equal(await homePage.locator('#chips button').filter({hasText:'Видео'}).evaluate(node=>node===window.savedFilter),true);
    assert.equal(await homePage.locator('#grid .tile').evaluate(node => node === window.savedVideoCard), true);
    assert.equal(await homePage.locator('#grid .tile').count(),1);
    assert.ok((await homePage.locator('#grid').textContent()).includes('Видео поста'));
    await homePage.locator('#chips button').filter({hasText:'Текст'}).click();
    assert.equal(await homePage.locator('#grid .tile').count(),1);
    await homePage.locator('#grid .tile b').click();
    await homePage.locator('.pv').waitFor({state:'visible'});
    assert.ok((await homePage.locator('.pv-body').textContent()).includes('Почему отобран: Соответствует теме'));
    await homePage.keyboard.press('Escape');
    await homePage.locator('.pv').waitFor({state:'hidden'});
    await homePage.locator('#feed li').filter({hasText:'Краткая карточка'}).click();
    await homePage.locator('.pv').waitFor({state:'visible'});
    assert.ok((await homePage.locator('.pv-body').textContent()).includes('Полная публикация из пула'));
    await homePage.keyboard.press('Escape');
    await homePage.locator('.pv').waitFor({state:'hidden'});
    await homePage.locator('#feed li').filter({hasText:'Краткая карточка'}).press('Enter');
    await homePage.locator('.pv').waitFor({state:'visible'});
    assert.ok((await homePage.locator('.pv-body').textContent()).includes('Полная публикация из пула'));
    await homePage.keyboard.press('Escape');
    await homePage.locator('.pv').waitFor({state:'hidden'});
    await homePage.close();
    // The calendar stays usable without connected communities on desktop and
    // mobile, and refreshes normally when a community is later connected.
    for (const viewport of [{width:1440,height:900},{width:390,height:844}]) {
        const calendarPage=await browser.newPage({viewport});
        calendarPage.on('pageerror',e=>errors.push(e.message));
        let calendarData={connected:false,channels:[],posts:[],hints_seen:true};
        await calendarPage.route('**/*',route=>{
            const url=new URL(route.request().url());
            if(url.hostname!=='127.0.0.1')return route.abort();
            if(url.pathname!=='/index.php')return route.continue();
            const fixtures={calendar:calendarData,calendar_fill_plan:{plan:[]},proposals:{items:[]}};
            return route.fulfill({json:fixtures[url.searchParams.get('action')]||{}});
        });
        await calendarPage.goto('http://127.0.0.1:'+server.address().port+'/home-test');
        await calendarPage.evaluate(async()=>{
            const {initializeCore,switchTab}=await import('/js/core.js');
            const {initializeCalendarTab}=await import('/js/calendar.js');
            initializeCore(); initializeCalendarTab(); switchTab('calendar-tab');
        });
        await calendarPage.locator('#cal-main').waitFor({state:'visible'});
        await calendarPage.locator(viewport.width<700?'.cal-phone-week':'.cal-days').waitFor({state:'visible'});
        assert.ok((await calendarPage.locator('#cal-empty').textContent()).includes('Подключите сообщество'));
        assert.equal(await calendarPage.locator('#cal-empty').isVisible(),true);
        assert.equal(await calendarPage.locator('.cal-hint-layer').isVisible(),false);
        calendarData={connected:true,channels:[],posts:[],hints_seen:true};
        await calendarPage.evaluate(async()=>{const {switchTab}=await import('/js/core.js');switchTab('home-tab');switchTab('calendar-tab');});
        assert.equal(await calendarPage.locator('#cal-main').isVisible(),true);
        assert.equal(await calendarPage.locator('#cal-empty').isVisible(),true);
        calendarData={connected:true,channels:[{id:'c1',title:'Тестовый канал',schedule:{slots:{}}}],posts:[{id:'scheduled',at:Math.floor(Date.now()/1000),channel:'c1',status:'queued',text:'Запланированный пост'}],hints_seen:true};
        await calendarPage.evaluate(async()=>{const {switchTab}=await import('/js/core.js');switchTab('home-tab');switchTab('calendar-tab');});
        await calendarPage.locator('#cal-empty').waitFor({state:'hidden'});
        await calendarPage.locator(viewport.width<700?'.cal-phone-card':'[data-post-key="scheduled"]').waitFor({state:'visible'});
        await calendarPage.close();
    }
    // Refreshing source status must preserve an opened, already loaded history.
    const sourcesPage=await browser.newPage({viewport:{width:1440,height:900}});
    sourcesPage.on('pageerror',e=>errors.push(e.message));
    let statusReads=0, historyReads=0, sourceTopic='SMM и блогинг';
    const sourceWrites=[];
    const toolReads=[];
    await sourcesPage.route('**/*',route=>{
        const url=new URL(route.request().url());
        if(url.hostname!=='127.0.0.1')return route.abort();
        if(url.pathname!=='/index.php')return route.continue();
        const action=url.searchParams.get('action');
        if(action==='source_autopilot_status')statusReads++;
        if(action==='source_autopilot_history')historyReads++;
        if(['mirror_list','telegram_queue'].includes(action))toolReads.push({action,summary:url.searchParams.get('summary')});
        if(['source_mute','source_personal_pin','remove_topic_source'].includes(action)) sourceWrites.push({action, body:route.request().postDataJSON()});
        const fixtures={
            topics:{topics:[{title:'SMM и блогинг',path:'SMM и блогинг'}]},
            source_autopilot_status:{server_revision:'test',auto_enabled:true,topics:[{topic:'SMM и блогинг',mode:'auto',posts_per_day:10,horizon_days:3,attempts:statusReads,
                auto_sources_active:12,auto_sources_probation:3,auto_candidates:6,available:18,target:30,
                last_search_at:1796080000,last_search_query:'вовлеченность аудитории соцсетей',
                last_unique_source_candidates:8,last_new_source_candidates:5,last_known_source_candidates:3}]},
            source_autopilot_history:{decisions:[{source_id:'rss:example.org',new_state:'candidate',reason:'discovered',at:1}]},
            topic_sources:{topic:sourceTopic,sources:[{
                source_id:'rss:https://example.org/feed',platform:'RSS',id:'https://example.org/feed',
                name:'Источник '+sourceTopic,url:'https://example.org',handle:'example.org',
                preview:[],topics:[sourceTopic],own:true
            }]},mirror_list:{mirrors:[]},telegram_queue:{connected:false}
        };
        return route.fulfill({json:fixtures[action]||{}});
    });
    await sourcesPage.goto('http://127.0.0.1:'+server.address().port+'/home-test');
    await sourcesPage.evaluate(async()=>{
        const {initializeCore,switchTab,setCurrentTopic}=await import('/js/core.js');
        initializeCore();
        setCurrentTopic('SMM и блогинг');
        const {initializeSourceTab}=await import('/js/sources.js');
        initializeSourceTab();
        switchTab('source-tab');
    });
    assert.equal(await sourcesPage.locator('#autopilot-topics .autopilot-overview .autopilot-metric').count(),6);
    assert.equal(await sourcesPage.locator('#autopilot-topics details[data-autopilot-diagnostics]').evaluate(e=>e.open),false);
    assert.equal(await sourcesPage.locator('#autopilot-topics .autopilot-metric-copy').count(),0);
    await sourcesPage.getByRole('heading',{name:'SMM и блогинг',exact:true}).waitFor();
    await sourcesPage.setViewportSize({width:390,height:844});
    assert.equal(await sourcesPage.evaluate(()=>document.documentElement.scrollWidth>window.innerWidth),false);
    if(process.env.POSTA_SOURCE_MOBILE_SCREENSHOT)await sourcesPage.screenshot({path:process.env.POSTA_SOURCE_MOBILE_SCREENSHOT,fullPage:true});
    await sourcesPage.setViewportSize({width:1440,height:900});
    await sourcesPage.locator('#autopilot-settings-open').click();
    assert.equal(await sourcesPage.locator('#autopilot-settings-dialog').isVisible(),true);
    assert.equal(await sourcesPage.locator('#autopilot-topic').evaluate(e=>e===document.activeElement),true);
    await sourcesPage.keyboard.press('Escape');
    assert.equal(await sourcesPage.locator('#autopilot-settings-dialog').isVisible(),false);
    if(process.env.POSTA_SOURCE_SCREENSHOT)await sourcesPage.screenshot({path:process.env.POSTA_SOURCE_SCREENSHOT,fullPage:true});
    const history=sourcesPage.locator('#autopilot-topics details[data-autopilot-history]');
    await sourcesPage.locator('#autopilot-topics details[data-autopilot-diagnostics] > summary').click();
    await history.locator('summary').click();
    await history.getByText('rss:example.org:',{exact:false}).waitFor();
    await sourcesPage.evaluate(async()=>{const {switchTab}=await import('/js/core.js');switchTab('source-tab');});
    await sourcesPage.evaluate(async()=>{const {loadAutopilot}=await import('/js/source-autopilot.js');await loadAutopilot();});
    assert.equal(await history.evaluate(e=>e.open),true);
    assert.equal(historyReads,1);
    assert.deepEqual(toolReads,[]);
    await Promise.all([
        sourcesPage.waitForResponse(response=>new URL(response.url()).searchParams.get('action')==='telegram_queue'),
        sourcesPage.locator('#source-tools-open').click()
    ]);
    assert.ok(toolReads.some(r=>r.action==='telegram_queue'&&r.summary==='1'));
    await sourcesPage.locator('#topic-sources-section summary').click();
    await sourcesPage.locator('#topic-sources-grid').getByText('Источник SMM и блогинг',{exact:true}).waitFor({state:'attached'});
    await sourcesPage.locator('#topic-sources-grid button').filter({hasText:'✕ Убрать'}).click();
    sourceTopic='Другая тема';
    await sourcesPage.evaluate(async()=>{const {setCurrentTopic}=await import('/js/core.js');setCurrentTopic('Другая тема');});
    await sourcesPage.locator('#topic-sources-grid').getByText('Источник Другая тема',{exact:true}).waitFor({state:'attached'});
    await sourcesPage.locator('.ask-ok').click();
    assert.equal(sourceWrites.length,0);
    await Promise.all([
        sourcesPage.waitForResponse(response=>new URL(response.url()).searchParams.get('action')==='source_mute'),
        sourcesPage.locator('#topic-sources-grid button').filter({hasText:'Исключить для меня'}).click()
    ]);
    assert.deepEqual(sourceWrites,[{action:'source_mute',body:{source_id:'rss:https://example.org/feed',on:false,expected_topic:'Другая тема'}}]);
    await sourcesPage.close();
    // A refresh while an edit/confirmation is open must never redirect a write
    // to the new record at the same row index.
    const dbPage = await browser.newPage({ viewport: { width: 1440, height: 900 } });
    dbPage.on('pageerror', e => errors.push(e.message));
    let dbReads = 0;
    const writes = [];
    await dbPage.route('**/*', route => {
        const url = new URL(route.request().url());
        if (url.hostname !== '127.0.0.1') return route.abort();
        if (url.pathname !== '/index.php') return route.continue();
        const action = url.searchParams.get('action');
        if (action === 'database_options') return route.fulfill({ json: {
            databases: [{ id: 'content_pool', label: 'Пул', by_topic: true, collections: [{ id: 'items', label: 'Записи' }] }]
        }});
        if (action === 'database_read') return route.fulfill({ json: {
            database_label: 'Пул', collection_label: 'Записи', topic: 'SMM',
            items: [{ image: 'https://example.com/image.jpg', text: 'Record ' + (++dbReads) }]
        }});
        if (['database_update', 'database_delete', 'database_add'].includes(action)) {
            writes.push({ action, body: route.request().postDataJSON() });
        }
        return route.fulfill({ json: {} });
    });
    await dbPage.goto('http://127.0.0.1:' + server.address().port + '/home-test');
    await dbPage.evaluate(async () => {
        const { initializeCore } = await import('/js/core.js');
        initializeCore();
        const { initializeDatabases, loadDatabaseOptions } = await import('/js/account-database.js');
        const tab = document.getElementById('admin-tab');
        tab.hidden = false;
        tab.classList.add('active');
        tab.querySelector('[data-admin-section=databases]').hidden = false;
        initializeDatabases();
        await loadDatabaseOptions();
    });
    await dbPage.locator('#database-list').getByText('Record 1').waitFor();
    await dbPage.locator('#database-edit').click();
    await dbPage.locator('#database-refresh').evaluate(button => button.click());
    await dbPage.locator('#database-list').getByText('Record 2').waitFor({ state: 'attached' });
    await dbPage.locator('#database-edit-form [type=submit]').click();
    await dbPage.locator('#database-dialog-status').getByText('Список изменился.', { exact: false }).waitFor();
    assert.equal(writes.length, 0);
    await dbPage.locator('#database-cancel').click();
    await dbPage.locator('#database-delete').click();
    await dbPage.locator('#database-refresh').evaluate(button => button.click());
    await dbPage.locator('#database-list').getByText('Record 3').waitFor({ state: 'attached' });
    await dbPage.locator('.ask-ok').click();
    await dbPage.locator('#database-status').getByText('Список изменился.', { exact: false }).waitFor();
    assert.equal(writes.length, 0);
    await dbPage.locator('#database-edit').click();
    await dbPage.locator('#database-record-json').fill(JSON.stringify({ image: 'https://example.com/image.jpg', text: 'Edited' }));
    await dbPage.locator('#database-edit-form [type=submit]').click();
    await dbPage.locator('#database-edit-dialog').waitFor({ state: 'hidden' });
    assert.equal(writes.length, 1);
    assert.deepEqual(writes[0], { action: 'database_update', body: {
        database: 'content_pool', collection: 'items', record: { image: 'https://example.com/image.jpg', text: 'Edited' },
        expected_topic: 'SMM', index: 0, expected: { image: 'https://example.com/image.jpg', text: 'Record 3' }
    }});
    await dbPage.close();

    const poolPage = await browser.newPage({ viewport: { width: 1440, height: 900 } });
    poolPage.on('pageerror', e => errors.push(e.message));
    let poolReads = 0, planReads = 0;
    await poolPage.route('**/*', route => {
        const url = new URL(route.request().url());
        if (url.hostname !== '127.0.0.1') return route.abort();
        if (url.pathname !== '/index.php') return route.continue();
        const action = url.searchParams.get('action');
        if (action === 'proposals') {
            poolReads++;
            return route.fulfill({ json: { items: [
                { item_key: 'one', text: 'First post', format: 'text' },
                { item_key: 'two', text: 'Video post', format: 'video' }
            ] } });
        }
        if (action === 'calendar_fill_plan') {
            planReads++;
            return route.fulfill({ json: { plan: [] } });
        }
        return route.fulfill({ json: {} });
    });
    await poolPage.goto('http://127.0.0.1:' + server.address().port);
    await poolPage.evaluate(async () => {
        const { renderPoolColumn, holesChildren, fetchPlan } = await import('/js/calendar-pool.js');
        const root = document.createElement('section');
        root.id = 'pool-test';
        document.body.append(root);
        const ctx = { targets: () => ['channel'], openFill: () => {} };
        const plan = fetchPlan(ctx.targets());
        await Promise.all([renderPoolColumn(ctx, root, plan), holesChildren(ctx, { queued: 0, free: 0 }, plan)]);
    });
    assert.equal(poolReads, 1);
    assert.equal(planReads, 1);
    assert.equal(await poolPage.locator('#pool-test .cal-pool-item').count(), 2);
    await poolPage.locator('#pool-test .cal-pool-filters button').filter({ hasText: 'Видео' }).click();
    assert.equal(await poolPage.locator('#pool-test .cal-pool-item').count(), 1);
    assert.equal(await poolPage.locator('#pool-test .cal-pool-filters button').filter({ hasText: 'Видео' }).getAttribute('aria-pressed'), 'true');
    await poolPage.locator('#pool-test .cal-pool-toggle').click();
    await poolPage.locator('#pool-test .cal-pool-toggle').click();
    assert.equal(poolReads, 1);
    assert.equal(planReads, 1);
    await poolPage.close();
    // Older network list responses and completed connection attempts must not
    // replace an authoritative resource list or clear the next setup form.
    const networkPage = await browser.newPage({ viewport: { width: 1440, height: 900 } });
    networkPage.on('pageerror', e => errors.push(e.message));
    await networkPage.goto('http://127.0.0.1:' + server.address().port + '/home-test');
    await networkPage.evaluate(async () => {
        const { loadNetworks } = await import('/js/networks.js');
        const networks = Object.fromEntries(['vk', 'ok'].map(key => [key, {
            title: key, publishing_in_scope: true, connect_available: true, status: 'ready',
            fields: [{name:'token', label:'Токен', secret:true}]
        }]));
        const old = {networks, channels:[], inactive_channels:[]};
        let reads = 0, completeRead, completeWrite;
        window.fetch = async (raw) => {
            const action = new URL(raw, location.href).searchParams.get('action');
            let data = {};
            if (action === 'networks_list') {
                data = ++reads === 1 ? old : await new Promise(resolve => { completeRead = resolve; });
            }
            if (action === 'network_connect') data = await new Promise(resolve => { completeWrite = resolve; });
            return new Response(JSON.stringify(data), {status:200, headers:{'Content-Type':'application/json'}});
        };
        await loadNetworks();
        const stale = loadNetworks();
        const buttons = [...document.querySelectorAll('#networks-list button')];
        buttons[0].click();
        const form = document.getElementById('networks-form');
        form.querySelector('input').value = 'fixture-first';
        const pending = form.onsubmit({preventDefault(){}, submitter:form.querySelector('[type=submit]')});
        buttons[1].click();
        form.querySelector('input').value = 'fixture-second';
        completeWrite({channels:[{id:1, platform:'vk', title:'New resource'}], inactive_channels:[]});
        await pending;
        completeRead(old);
        await stale;
        if (document.getElementById('networks-count').textContent !== '1') throw Error('Stale network list replaced connected resources');
        if (form.hidden || form.querySelector('input').value !== 'fixture-second') throw Error('Old mutation cleared the new setup form');
    });
    await networkPage.close();
    // An unsuccessful style save must release the AI lock without erasing
    // the user's text or unsaved style; retrying should work.
    const stylePage = await browser.newPage({viewport:{width:1440,height:900}});
    stylePage.on('pageerror', e => errors.push(e.message));
    await stylePage.goto('http://127.0.0.1:' + server.address().port);
    await stylePage.evaluate(async () => {
        const {openPostEditor} = await import('/js/editor.js');
        const target = {value:'tg:main',label:'Telegram'};
        let attempts = 0;
        openPostEditor({key:'style-save',targets:[target],picked:[target.value],media:[],original:'Draft',
            ai:{style:()=>({summary:'Old style'}),save:async()=>{if (++attempts === 1) throw Error('Save failed');}},
            onSubmit:async()=>{}});
        document.querySelector('.pe-style').open = true;
    });
    await stylePage.locator('.pe-style-text').fill('Unsaved style');
    await stylePage.getByRole('button',{name:'Сохранить стиль',exact:true}).click();
    await stylePage.locator('.pe-ai-note').filter({hasText:'Save failed'}).waitFor();
    assert.equal(await stylePage.locator('.pe-text').inputValue(), 'Draft');
    assert.equal(await stylePage.locator('.pe-style-text').inputValue(), 'Unsaved style');
    assert.equal(await stylePage.locator('.pe-btn-primary').isEnabled(), true);
    await stylePage.getByRole('button',{name:'Сохранить стиль',exact:true}).click();
    await stylePage.locator('.pe-style-text').evaluate(node => {
        if (node.value !== 'Old style') throw Error('Style save retry not completed');
    });
    await stylePage.close();
    const draftPage = await browser.newPage();
    draftPage.on('pageerror', e => errors.push(e.message));
    await draftPage.goto('http://127.0.0.1:' + server.address().port);
    await draftPage.evaluate(async () => {
        const {readFutureDraft,saveFutureDraft,clearFutureDraft} = await import('/js/future-draft.js');
        const key = 'draft-read-test';
        await saveFutureDraft(key,{text:'original',media:[]});
        const open = indexedDB.open.bind(indexedDB);
        let reads = 0;
        indexedDB.open = (...args) => { reads++; return open(...args); };
        const copies = await Promise.all(Array.from({length:20},()=>readFutureDraft(key)));
        if (reads !== 1) throw Error('Concurrent draft reads were not coalesced: '+reads);
        copies[0].text = 'changed';
        if (copies[1].text !== 'original') throw Error('Draft reads shared mutable data');
        const previous = readFutureDraft(key);
        const write = saveFutureDraft(key,{text:'updated'});
        const latest = readFutureDraft(key);
        await Promise.all([previous,write,latest]);
        if ((await latest).text !== 'updated') throw Error('Read returned stale draft after queued save');
        try { await saveFutureDraft(undefined,{text:'bad key'}); throw Error('Invalid key accepted'); }
        catch (error) { if (error.message === 'Invalid key accepted') throw error; }
        if ((await readFutureDraft(key)).text !== 'updated') throw Error('Failed write poisoned subsequent reads');
        await clearFutureDraft(key);
        if (await readFutureDraft(key) !== undefined) throw Error('Cleared draft was returned');
    });
    await draftPage.close();
    const deliveryPage = await browser.newPage();
    deliveryPage.on('pageerror', e => errors.push(e.message));
    await deliveryPage.goto('http://127.0.0.1:' + server.address().port);
    await deliveryPage.evaluate(async () => {
        const {deliverToTargets,channelParam} = await import('/js/publication-client.js');
        const post = {targets:['tg:main','vk:2','tg:3'],text:'shared',record:{id:1},
            payloads:{'vk:2':{text:'custom'}}};
        const calls = [], logs = [];
        const send = async payload => {
            calls.push([payload.target,payload.text,payload.record.id]);
            if (payload.target === 'vk:2') throw Error('rejected');
            return {marked:payload.target === 'tg:3'?'liked':'already'};
        };
        try {
            await deliverToTargets(post,send,v=>v,v=>logs.push(v));
            throw Error('Partial failure was ignored');
        } catch (error) {
            if (error.failedTargets?.join(',') !== 'vk:2') throw error;
        }
        if (JSON.stringify(calls)!==JSON.stringify([['tg:main','shared',1],['vk:2','custom',1],['tg:3','shared',1]]))
            throw Error('Publication stopped after an error or lost custom payload');
        if (logs.length!==1 || !logs[0].includes('rejected')) throw Error('Missing publication error');
        const result = await deliverToTargets({...post,targets:['tg:main','tg:3']},send,v=>v,()=>{});
        if (result.marked!=='liked'||channelParam('tg:main')!==''||channelParam('vk:2')!=='2')
            throw Error('Incorrect publication result or channel');
    });
    await deliveryPage.close();
    const privacyPage = await browser.newPage();
    privacyPage.on('pageerror', e => errors.push(e.message));
    await privacyPage.goto('http://127.0.0.1:' + server.address().port);
    await privacyPage.evaluate(async () => {
        const {parseVisibleCookies,renderPrivacy} = await import('/js/account-privacy.js');
        const parsed = parseVisibleCookies('ok=a%20b; broken=%E0%A4; equals=a=b; invalid; __proto__=literal');
        if (parsed.ok!=='a b'||parsed.broken!=='%E0%A4'||parsed.equals!=='a=b'||
            Object.hasOwn(parsed,'invalid')||parsed.__proto__!=='literal') throw Error('Cookie parsing failed');
        for (const id of ['privacy-cookies','privacy-files','privacy-storage','privacy-server-note']) {
            const node = document.createElement('div'); node.id=id; document.body.append(node);
        }
        Object.defineProperty(window,'localStorage',{configurable:true,get(){throw new DOMException('Denied','SecurityError');}});
        renderPrivacy({cookies:[],files:[],session_keys:[]});
        if (!document.getElementById('privacy-server-note').textContent) throw Error('Restricted storage broke privacy view');
    });
    await privacyPage.close();
    // A delayed pagination result from a previously opened post list must
    // not be appended to the next list or mutate the caller's array.
    const viewPage = await browser.newPage();
    viewPage.on('pageerror', e => errors.push(e.message));
    await viewPage.goto('http://127.0.0.1:' + server.address().port);
    await viewPage.evaluate(async () => {
        const {openPostView,renderPostSheet} = await import('/js/post-view.js');
        const post = text => ({text,media:[],source:{name:'Fixture'}});
        const first = [post('First')], second = [post('Second')];
        let finish;
        openPostView(first,0,{loadMore:()=>new Promise(resolve=>{finish=resolve;})});
        await Promise.resolve();
        openPostView(second);
        finish([post('Stale result')]);
        await new Promise(resolve=>setTimeout(resolve,30));
        if (document.querySelector('.pv-counter').textContent!=='1 / 1'||second.length!==1)
            throw Error('Stale pagination changed replacement list');
        const embedded=document.createElement('div');document.body.append(embedded);
        renderPostSheet(embedded,post('Embedded'),{stats:false});
        if (!document.querySelector('.pv-body').textContent.includes('Second')||!embedded.textContent.includes('Embedded'))
            throw Error('Embedded sheet interfered with overlay');
    });
    await viewPage.close();
    const pendingPage = await browser.newPage();
    pendingPage.on('pageerror', e => errors.push(e.message));
    await pendingPage.goto('http://127.0.0.1:' + server.address().port);
    await pendingPage.evaluate(async () => {
        const {watchVideo,loadImage} = await import('/js/video-pending.js');
        let calls = 0, release;
        const gate = new Promise(resolve => { release = resolve; });
        const busy = Array.from({length:6},()=>watchVideo(async()=>{calls++;await gate;return {state:'ready'};}));
        const queued = watchVideo(async()=>{calls++;return {state:'ready'};});
        queued.stop();
        await Promise.resolve();
        release();
        await new Promise(resolve=>setTimeout(resolve,30));
        if (calls!==6) throw Error('Cancelled queued watcher still requested status: '+calls);
        busy.forEach(w=>w.stop());
        let aborted=false, callback=false, entered;
        const entry=new Promise(resolve=>{entered=resolve;});
        const active=watchVideo(signal=>new Promise((resolve,reject)=>{
            entered();
            signal.addEventListener('abort',()=>{aborted=true;reject(new Error('aborted'));},{once:true});
        }),{onFail:()=>{callback=true;},onReady:()=>{callback=true;}});
        await entry;
        active.stop();
        await new Promise(resolve=>setTimeout(resolve,30));
        if (!aborted||callback) throw Error('Cancelled active watcher was not aborted cleanly');
        let retries=0;
        await new Promise((resolve,reject)=>{
            watchVideo(async()=>{
                if (++retries===1) throw Object.assign(new Error('Temporary error'),{status:503});
                return {state:'ready'};
            },{onReady:resolve,onFail:reject});
        });
        if (retries!==2) throw Error('Transient status failure was not retried');
        let permanent=0;
        await new Promise((resolve,reject)=>{
            watchVideo(async()=>{permanent++;throw Object.assign(new Error('Gone'),{status:404});},
                {onFail:resolve,onReady:()=>reject(Error('Gone video returned ready'))});
        });
        if (permanent!==1) throw Error('Permanent error was retried');
        const host=document.createElement('div'), img=document.createElement('img');
        host.append(img);document.body.append(host);
        const load=loadImage(img,'/cancelled-image.png',host);
        load.stop();
        await new Promise(resolve=>setTimeout(resolve,30));
        if (host.querySelector('.vp')||img.hasAttribute('src')) throw Error('Cancelled image started loading');
    });
    await pendingPage.close();
    const sourcePage = await browser.newPage({viewport:{width:1440,height:900}});
    sourcePage.on('pageerror', e => errors.push(e.message));
    let sourceReads=0;
    await sourcePage.route('**/*', route => {
        const url=new URL(route.request().url());
        if (url.hostname!=='127.0.0.1') return route.abort();
        if (url.pathname==='/index.php' && url.searchParams.get('action')==='source_autopilot_sources') {
            sourceReads++;
            return route.fulfill({json:{sources:[
                {source_id:'telegram:first',name:'First',state:'active'},
                {source_id:'telegram:second',name:sourceReads<3?'Second':'Updated',state:'active'},
            ]}});
        }
        return route.continue();
    });
    await sourcePage.goto('http://127.0.0.1:' + server.address().port);
    await sourcePage.evaluate(async()=>{
        const {openAutopilotSourceDialog}=await import('/js/source-autopilot-sources.js');
        openAutopilotSourceDialog({topic:'SMM',mode:'auto'},'active',2);
    });
    const sourceCards=sourcePage.locator('.autopilot-source-card');
    await sourceCards.first().waitFor();
    await sourceCards.first().evaluate(node=>node.dataset.preserved='yes');
    await sourcePage.getByRole('button',{name:'Обновить список'}).click();
    await sourcePage.waitForFunction(()=>!document.querySelector('.autopilot-sources-footer button').disabled);
    assert.equal(await sourceCards.first().getAttribute('data-preserved'),'yes');
    await sourcePage.getByRole('button',{name:'Обновить список'}).click();
    await sourcePage.waitForFunction(()=>!document.querySelector('.autopilot-sources-footer button').disabled);
    assert.equal(await sourceCards.first().getAttribute('data-preserved'),'yes');
    assert.ok((await sourceCards.nth(1).textContent()).includes('Updated'));
    await sourcePage.mouse.click(1,1);
    await sourcePage.locator('.autopilot-sources-modal').waitFor({state:'detached'});
    await sourcePage.close();
    const zoomPage = await browser.newPage({viewport:{width:1440,height:900}});
    zoomPage.on('pageerror', e => errors.push(e.message));
    await zoomPage.goto('http://127.0.0.1:' + server.address().port + '/home-test');
    await zoomPage.evaluate(async()=>{
        const {openViewerGallery}=await import('/js/viewer.js');
        window.nextZoom=()=>openViewerGallery([{kind:'image',src:'data:image/svg+xml,%3Csvg xmlns=%22http://www.w3.org/2000/svg%22 width=%2210%22 height=%2210%22/%3E'}]);
        openViewerGallery([{kind:'image',src:'data:image/png;base64,broken',refetch:()=>new Promise(resolve=>{window.finishRefetch=resolve;})}]);
    });
    const retry=zoomPage.locator('#image-viewer-refetch');
    await retry.waitFor({state:'visible'});
    await retry.click();
    await zoomPage.evaluate(()=>{window.nextZoom();window.finishRefetch();});
    await zoomPage.waitForTimeout(100);
    assert.equal(await zoomPage.locator('#image-viewer').isVisible(),true);
    await zoomPage.close();
    const autoPage = await browser.newPage({viewport:{width:1440,height:900}});
    autoPage.on('pageerror', e => errors.push(e.message));
    let polls=0;
    await autoPage.route('**/*',route=>{
        const url=new URL(route.request().url());
        if (url.hostname!=='127.0.0.1')return route.abort();
        if (url.pathname==='/index.php'&&url.searchParams.get('action')==='source_autopilot_status') {
            polls++;
            return route.fulfill({json:{auto_enabled:true,shadow_enabled:false,topics:[
                {topic:'First',mode:'auto',attempts:1},{topic:'Second',mode:'auto',attempts:polls<3?1:2}
            ]}});
        }
        return route.continue();
    });
    await autoPage.goto('http://127.0.0.1:' + server.address().port + '/home-test');
    await autoPage.evaluate(async()=>{
        const {loadAutopilot}=await import('/js/source-autopilot.js');
        const {reconcileChildren}=await import('/js/dom-reconcile.js');
        const root=document.createElement('div');
        const [a,b,c]=['a','b','c'].map(s=>Object.assign(document.createElement('span'),{textContent:s}));
        root.append(a,b,c);
        reconcileChildren(root,[b,c,a]);
        if(root.textContent!=='bca'||root.children[0]!==b)throw Error('Incorrect list reorder');
        reconcileChildren(root,[c]);
        if(root.textContent!=='c'||root.children[0]!==c)throw Error('Incorrect list removal');
        window.pollAutopilot=loadAutopilot;
        await loadAutopilot();
        const rows=document.querySelectorAll('#autopilot-topics .autopilot-topic-row');
        rows[0].dataset.preserved='yes';rows[1].dataset.preserved='yes';
    });
    await autoPage.evaluate(()=>window.pollAutopilot());
    const autoRows=autoPage.locator('#autopilot-topics .autopilot-topic-row');
    assert.equal(await autoRows.nth(0).getAttribute('data-preserved'),'yes');
    assert.equal(await autoRows.nth(1).getAttribute('data-preserved'),'yes');
    await autoPage.evaluate(()=>window.pollAutopilot());
    assert.equal(await autoRows.nth(0).getAttribute('data-preserved'),'yes');
    assert.equal(await autoRows.nth(1).getAttribute('data-preserved'),null);
    await autoPage.close();
    const proposalPage=await browser.newPage({viewport:{width:1440,height:1000}});
    proposalPage.on('pageerror',e=>errors.push(e.message));
    let preparedRequests=0, selectedTopic="smm", savedPrepared;
    await proposalPage.route('**/index.php?**',route=>{
        const action=new URL(route.request().url()).searchParams.get('action');
        if (action === 'prepared_topics') {
            preparedRequests++;
            return route.fulfill({ json: { collections: [
                {topic:'Лайфстайл', description:'Влоги и распаковки', selectable:true, ready:false, ready_count:21},
                {topic:'Юмор', selectable:false, ready_count:0}
            ] } });
        }
        if (action === 'save_topic') {
            savedPrepared = route.request().postDataJSON();
            selectedTopic = savedPrepared.topic;
            return route.fulfill({ json: {topic:selectedTopic, prepared_count:2} });
        }
        return route.fulfill({json:action==='settings' ? {topic:selectedTopic} : action==='get_current_item' ? {
            item_key:'layout-post',text:'Три инструмента для контент-команды\n\nТекст публикации для проверки размещения фильтров, карточки и панели действий.',text_post:true,source:'Telegram | Контент',source_url:'https://t.me/example/1',why_relevant:'Соответствует теме',relevance:94
        } : {}});
    });
    await proposalPage.goto('http://127.0.0.1:'+server.address().port+'/home-test?debug=1');
    assert.equal(await proposalPage.locator('#debug-toggle, #debug-banner, #debug-reset-button').count(),0);
    await proposalPage.evaluate(async()=>{
        const {initializeCore,switchTab}=await import('/js/core.js');initializeCore();switchTab('content-tab');
        const {initializeContentTab,loadCurrentItem}=await import('/js/content.js');initializeContentTab({onAddItem:()=>{}});await loadCurrentItem();
    });
    assert.equal(await proposalPage.locator('#item-card-wrapper').isVisible(),true);
    assert.equal(await proposalPage.locator('#item-error').isVisible(),false);
    assert.equal(await proposalPage.locator('#item-post .pv-source-name').getAttribute('href'),'https://t.me/example/1');
    assert.equal(await proposalPage.locator('#item-post').getByText('Почему отобран:',{exact:false}).count(),0);
    assert.equal(await proposalPage.locator('#item-why-text').textContent(),'Соответствует теме');
    assert.equal(await proposalPage.evaluate(async()=>{const {apiUrl}=await import('/js/core.js');return new URL(apiUrl('settings'),location.href).searchParams.has('debug');}),false);
    assert.equal(await proposalPage.locator('.prepared-collections').count(),0);
    assert.equal(await proposalPage.locator('#free-search').count(),0);
    assert.equal(preparedRequests,0);
    assert.equal(await proposalPage.locator('#proposal-filters').isVisible(),true);
    for (const width of [1920,1440,1280,1100,1000,800,390,320]) {
        await proposalPage.setViewportSize({width,height:1000});
        const layout=await proposalPage.evaluate(()=>{
            const filters=document.querySelector('#proposal-filters').getBoundingClientRect();
            const post=document.querySelector('#item-card-wrapper > .card').getBoundingClientRect();
            const actions=document.querySelector('#item-card-wrapper > .controls').getBoundingClientRect();
            return {overflow:document.documentElement.scrollWidth>innerWidth,left:filters.right<=post.left+1,above:filters.bottom<=post.top+1,actionsSeparate:actions.left>=post.right-1||actions.top>=post.bottom-1};
        });
        assert.equal(layout.overflow,false,'overflow at '+width);
        assert.equal(width>1000 ? layout.left : layout.above,true,'filter placement at '+width);
        assert.equal(layout.actionsSeparate,true,'action placement at '+width);
        const poolLayout=await proposalPage.evaluate(()=>{
            const pool=document.querySelector('#content-pool-section').getBoundingClientRect();
            const root=document.querySelector('#content-tab').getBoundingClientRect();
            const filters=document.querySelector('#proposal-filters').getBoundingClientRect();
            const review=document.querySelector('#item-card-wrapper').getBoundingClientRect();
            return {fullWidth:Math.abs(pool.left-root.left)<1&&Math.abs(pool.right-root.right)<1,below:pool.top>=Math.max(filters.bottom,review.bottom)};
        });
        assert.deepEqual(poolLayout,{fullWidth:true,below:true},'pool alignment at '+width);
        assert.equal(await proposalPage.locator('#proposal-filters').evaluate(e=>e.scrollWidth>e.clientWidth),false,'filter panel overflow at '+width);
    }
    if(process.env.POSTA_PROPOSAL_SCREENSHOT){await proposalPage.setViewportSize({width:1440,height:1000});await proposalPage.screenshot({path:process.env.POSTA_PROPOSAL_SCREENSHOT,fullPage:true});}
    if(process.env.POSTA_PROPOSAL_MOBILE_SCREENSHOT){await proposalPage.setViewportSize({width:390,height:844});await proposalPage.screenshot({path:process.env.POSTA_PROPOSAL_MOBILE_SCREENSHOT,fullPage:true});}
    await proposalPage.locator('#prepared-picker summary').click();
    const availableTopic = proposalPage.getByRole('button', {name:/Лайфстайл.*21 пост/});
    await availableTopic.waitFor();
    assert.equal(await proposalPage.getByRole('button', {name:/Юмор.*Пока нет/}).isDisabled(), true);
    await availableTopic.click();
    await proposalPage.getByText('В вашей подборке по теме «Лайфстайл» 2 поста.').waitFor();
    assert.equal(savedPrepared.prepared,true);
    assert.equal(await proposalPage.locator('#topic-input').inputValue(), 'Лайфстайл');
    assert.equal(preparedRequests, 1);
    await proposalPage.close();
    const blobPage=await browser.newPage({viewport:{width:1440,height:900}});
    blobPage.on('pageerror', e => errors.push(e.message));
    await blobPage.goto('http://127.0.0.1:' + server.address().port);
    await blobPage.evaluate(async()=>{
        const {openPostEditor}=await import('/js/editor.js');
        const {createEditorObjectURL,releaseUnusedEditorObjectURLs}=await import('/js/editor-media.js');
        const file=new File(['fixture'],'fixture.jpg',{type:'image/jpeg'});
        const external=URL.createObjectURL(file);
        const first=createEditorObjectURL(file);
        const cover=createEditorObjectURL(file);
        const unused=createEditorObjectURL(file);
        releaseUnusedEditorObjectURLs([{media:[{src:first}],variants:{other:{media:[{cover:{src:cover}}]}}}]);
        const alive=async url=>fetch(url).then(()=>true,()=>false);
        if(!await alive(first)||!await alive(cover)||await alive(unused)||!await alive(external))
            throw Error('Object URL collection removed a live or external attachment');
        releaseUnusedEditorObjectURLs([]);
        if(await alive(first)||await alive(cover))throw Error('Unused draft media was retained');
        URL.revokeObjectURL(external);
        const target={value:'tg:main',label:'Telegram'};
        openPostEditor({key:'blob-lifecycle',targets:[target],picked:[target.value],media:[],original:'Draft',onSubmit:async()=>{}});
    });
    await blobPage.locator('.pe-file-area input[type=file]').setInputFiles({name:'fixture.jpg',mimeType:'image/jpeg',buffer:Buffer.from('fixture')});
    const blobURL=await blobPage.locator('.pe-card img').getAttribute('src');
    assert.ok(blobURL.startsWith('blob:'));
    await blobPage.getByRole('button',{name:'Убрать из поста'}).click();
    assert.equal(await blobPage.evaluate(url=>fetch(url).then(()=>true,()=>false),blobURL),false);
    await blobPage.close();
    const undoPage=await browser.newPage();
    undoPage.on('pageerror', e => errors.push(e.message));
    const cancelled=[];
    await undoPage.route('**/*',route=>{
        const url=new URL(route.request().url());
        if (url.hostname!=='127.0.0.1') return route.abort();
        if (url.pathname==='/index.php' && url.searchParams.get('action')==='telegram_cancel') {
            const body=route.request().postDataJSON();
            cancelled.push(body);
            return route.fulfill({status:body.id==='bad'?409:200,json:body.id==='bad'?{error:'Already sending',message:'Already sending'}:{cancelled:1,errors:[]}});
        }
        return route.continue();
    });
    await undoPage.goto('http://127.0.0.1:'+server.address().port);
    await undoPage.evaluate(async()=>{
        const {undoable}=await import('/js/calendar-pool.js');
        const note=document.createElement('p');
        document.body.append(note);
        undoable(['one','one','bad'],note,{reload:()=>{window.didReload=true;}});
    });
    await undoPage.getByRole('button',{name:/Отменить/}).click();
    await undoPage.waitForFunction(()=>window.didReload);
    assert.deepEqual(cancelled,[{id:'one',only:true},{id:'bad',only:true}]);
    assert.match(await undoPage.locator('p').textContent(),/Отменено: 1\. Не удалось:/);
    await undoPage.close();
    const contentPage=await browser.newPage({viewport:{width:1440,height:900}});
    contentPage.on('pageerror', e => errors.push(e.message));
    let contentPoolReads=0, emptyContent=false;
    await contentPage.route('**/*',route=>{
        const url=new URL(route.request().url());
        if(url.hostname!=='127.0.0.1')return route.abort();
        const action=url.searchParams.get('action');
        if(action==='get_current_item')return route.fulfill({json:emptyContent?{status:'empty'}:{item_key:'a',text:'Current post',text_post:true}});
        if(action==='content_pool'){
            contentPoolReads++;
            return route.fulfill({json:{items:[{item_key:'a',text_post:true,text:'First'},{item_key:'b',text_post:true,text:contentPoolReads<2?'Second':'Changed'}]}});
        }
        if(action==='account_info')return route.fulfill({json:{user_id:'fixture'}});
        return route.continue();
    });
    await contentPage.goto('http://127.0.0.1:'+server.address().port+'/home-test');
    await contentPage.evaluate(async()=>{
        const {loadCurrentItem}=await import('/js/content.js');
        window.loadFixtureContent=loadCurrentItem;
        await loadCurrentItem();
    });
    const contentCards=contentPage.locator('#content-pool-grid .content-pool-card');
    await contentCards.nth(1).waitFor({state:'attached'});
    await contentCards.first().evaluate(node=>node.dataset.preserved='yes');
    await contentPage.evaluate(()=>window.loadFixtureContent());
    await contentPage.waitForFunction(()=>document.querySelector('#content-pool-grid').textContent.includes('Changed'));
    assert.equal(await contentCards.first().getAttribute('data-preserved'),'yes');
    await contentPage.evaluate(async()=>{
        const fetchOriginal=window.fetch;
        let aborted=false, entered;
        const entry=new Promise(resolve=>{entered=resolve;});
        window.fetch=(url,options)=>{
            const params=new URL(url,location.href).searchParams;
            if(params.get('action')==='get_current_item'&&params.get('item_key')==='old'){
                entered();
                return new Promise((resolve,reject)=>options.signal.addEventListener('abort',()=>{
                    aborted=true;reject(new DOMException('Aborted','AbortError'));
                },{once:true}));
            }
            return fetchOriginal(url,options);
        };
        try {
            const old=window.loadFixtureContent('old');
            await entry;
            await window.loadFixtureContent('a');
            await old;
            if(!aborted)throw Error('Previous item request was not aborted');
            if(!document.querySelector('#item-post').textContent.includes('Current post'))throw Error('Cancelled response replaced current post');
        }finally{window.fetch=fetchOriginal;}
    });
    emptyContent=true;
    await contentPage.evaluate(()=>window.loadFixtureContent());
    assert.equal(await contentPage.locator('#item-post').evaluate(n=>n.childElementCount),0);
    assert.equal(await contentCards.first().getAttribute('aria-current'),'false');
    await contentPage.close();
    assert.deepEqual(errors,[]);
    console.log('Editor browser: isolated variants, formatting, compound poll, mobile layout and submitted payloads passed');
    const toolsPage = await browser.newPage({viewport:{width:390,height:844},acceptDownloads:true});
    const toolErrors = [];
    toolsPage.on('pageerror', e => toolErrors.push(e.message));
    const baseURL='http://127.0.0.1:'+server.address().port;
    await toolsPage.goto(baseURL+'/planner');
    await toolsPage.getByLabel('Тема канала').fill('Маркетинг');
    await toolsPage.getByLabel('Дата начала').fill('2026-12-01');
    await toolsPage.getByLabel('Период').selectOption('7');
    await toolsPage.getByLabel('Постов в день').selectOption('2');
    await toolsPage.getByRole('button',{name:'Составить план'}).click();
    assert.equal(await toolsPage.locator('#plan-table tbody tr').count(),14);
    assert.ok((await toolsPage.locator('#plan-table tbody tr').first().textContent()).includes('2026-12-01'));
    assert.ok((await toolsPage.locator('#plan-table tbody tr').last().textContent()).includes('2026-12-07'));
    const downloaded=toolsPage.waitForEvent('download');
    await toolsPage.getByRole('button',{name:'Скачать CSV'}).click();
    const csv=await downloaded;
    assert.equal(csv.suggestedFilename(),'posta-content-plan.csv');
    const data=await readFile(await csv.path(),'utf8');
    assert.equal(data.split('\r\n').length,15);
    assert.ok(data.includes('Маркетинг'));
    await toolsPage.goto(baseURL+'/counter');
    await toolsPage.getByLabel('Текст публикации').fill('Привет мир');
    assert.equal(await toolsPage.locator('#counter-all').textContent(),'10');
    assert.equal(await toolsPage.locator('#counter-nospace').textContent(),'9');
    assert.equal(await toolsPage.locator('#counter-words').textContent(),'2');
    assert.equal(await toolsPage.locator('#counter-lines').textContent(),'1');
    assert.deepEqual(toolErrors,[]);
    await toolsPage.close();
    const publicPage=await browser.newPage({viewport:{width:360,height:800}});
    const publicErrors=[], publicRequests=[];
    publicPage.on('pageerror',err=>publicErrors.push(err.message));
    publicPage.on('request',req=>publicRequests.push(new URL(req.url()).pathname));
    // Public login works even when account/editor module graph is broken.
    await publicPage.route('**/js/account.js*',route=>route.abort());
    await publicPage.route('**/js/editor.js*',route=>route.abort());
    // Stub only external provider SDKs; assert the real UI initializes them.
    await publicPage.route('https://oauth.telegram.org/js/telegram-login.js*',route=>route.fulfill({contentType:'text/javascript',body:'window.Telegram={Login:{auth:(opts,cb)=>{window.tgOptions=opts;cb({id_token:"test-token"});}}};'}));
    await publicPage.route('https://cdn.jsdelivr.net/npm/@vkid/sdk@2.6.1/dist-sdk/umd/index.js',route=>route.fulfill({contentType:'text/javascript',body:'window.VKIDSDK={Config:{init:o=>window.vkOptions=o},ConfigAuthMode:{Redirect:1},WidgetEvents:{ERROR:"error"},OneTap:class{render({container}){const b=document.createElement("button");b.textContent="Войти через VK ID";container.append(b);return this}on(){return this}destroy(){}}};'}));
    await publicPage.route('**/index.php?action=telegram_widget_prepare',route=>route.fulfill({json:{client_id:'12345',nonce:'test-nonce'}}));
    await publicPage.route('**/index.php?action=vk_login_prepare',route=>route.fulfill({json:{app:'12345',redirect_url:'https://posta.rocks/auth/vk/callback',state:'test-state',code_challenge:'test-challenge'}}));
    await publicPage.goto(baseURL+'/public-test');
    await publicPage.getByRole('button',{name:'Открыть Posta без регистрации'}).waitFor({state:'visible'});
    await publicPage.waitForFunction(()=>!document.getElementById('guest-enter').disabled);
    await publicPage.locator('[data-server-version]').filter({hasText:'Версия: 069f80b'}).waitFor({state:'visible'});
    assert.equal(await publicPage.locator('[data-server-version]').evaluate(e=>getComputedStyle(e).fontSize),'16px');
    assert.ok(await publicPage.locator('#public-auth h1').isVisible());
    assert.equal(await publicPage.locator('.studio.is-app').isVisible(),false);
    assert.ok(!publicRequests.some(p=>/\/(main|editor|calendar|account)\.js$/.test(p)),JSON.stringify(publicRequests));
    assert.ok(await publicPage.evaluate(()=>document.documentElement.scrollWidth<=innerWidth+2),'public page horizontal overflow');
    assert.equal(await publicPage.locator('#public-auth form').count(),0);
    await publicPage.getByRole('button',{name:'Войти или зарегистрироваться'}).click();
    const modal=publicPage.locator('#auth-dialog');
    await modal.locator('form').waitFor({state:'visible'});
    assert.ok(!publicRequests.some(p=>/\/(account|editor)\.js$/.test(p)),JSON.stringify(publicRequests));
    await modal.getByLabel('Логин',{exact:true}).fill('test-login');
    await modal.getByLabel('Пароль',{exact:true}).fill('test-password');
    let loginBody;
    await publicPage.route('**/index.php?action=password_login',route=>{loginBody=route.request().postDataJSON();return route.fulfill({status:401,json:{message:'Неверный логин или пароль'}});});
    await modal.getByRole('button',{name:'Войти',exact:true}).click();
    await modal.locator('#auth-status').filter({hasText:'Неверный логин или пароль'}).waitFor({state:'visible'});
    assert.deepEqual(loginBody,{login:'test-login',password:'test-password'});
    await modal.getByRole('button',{name:'Войти через Telegram'}).waitFor({state:'visible'});
    await modal.getByRole('button',{name:'Войти через VK ID'}).waitFor({state:'visible'});
    assert.equal(await publicPage.evaluate(()=>window.vkOptions.codeChallenge),'test-challenge');
    let tgBody;
    await publicPage.route('**/index.php?action=telegram_widget_finish',route=>{tgBody=route.request().postDataJSON();return route.fulfill({status:401,json:{message:'Telegram test rejection'}});});
    await modal.getByRole('button',{name:'Войти через Telegram'}).click();
    await modal.locator('#auth-status').filter({hasText:'Telegram test rejection'}).waitFor({state:'visible'});
    assert.deepEqual(tgBody,{id_token:'test-token',nonce:'test-nonce'});
    assert.equal(await publicPage.evaluate(()=>window.tgOptions.nonce),'test-nonce');
    assert.ok(await modal.getByRole('button',{name:'Повторить вход через Telegram'}).isVisible());
    await modal.getByRole('button',{name:'Нет аккаунта? Зарегистрироваться'}).click();
    assert.ok(await modal.getByRole('heading',{name:'Регистрация в Posta'}).isVisible());
    assert.ok(await modal.getByLabel('Повторите пароль').isVisible());
    assert.equal(await modal.getByLabel('Пароль',{exact:true}).getAttribute('minlength'),'4');
    assert.equal(await modal.getByLabel('Повторите пароль').getAttribute('minlength'),'4');
    await modal.getByRole('button',{name:'Закрыть окно входа'}).click();
    assert.equal(await modal.isVisible(),false);
    await publicPage.getByRole('button',{name:'Войти или зарегистрироваться'}).click();
    await modal.getByRole('heading',{name:'Вход в Posta'}).waitFor({state:'visible'});
    await publicPage.keyboard.press('Escape');
    assert.equal(await modal.isVisible(),false);
    assert.deepEqual(publicErrors,[]);
    await publicPage.close();
    // A blocked CDN must not disable VK login, nor must slow Telegram block it.
    const slowAuthPage = await browser.newPage({viewport:{width:360,height:800}});
    const slowAuthErrors = [];
    slowAuthPage.on('pageerror', err => slowAuthErrors.push(err.message));
    await slowAuthPage.route('https://oauth.telegram.org/js/telegram-login.js*', async route => {
        await new Promise(resolve => setTimeout(resolve, 2200));
        await route.fulfill({contentType:'text/javascript',body:'window.Telegram={Login:{auth(){}}};'});
    });
    await slowAuthPage.route('https://cdn.jsdelivr.net/npm/@vkid/sdk@2.6.1/dist-sdk/umd/index.js',route=>route.abort());
    await slowAuthPage.route('https://unpkg.com/@vkid/sdk@2.6.1/dist-sdk/umd/index.js',route=>route.abort());
    await slowAuthPage.route('**/index.php?action=telegram_widget_prepare',route=>route.fulfill({json:{client_id:'12345',nonce:'test-nonce'}}));
    let vkPrepareCount = 0;
    await slowAuthPage.route('**/index.php?action=vk_login_prepare',route=>{
        vkPrepareCount++;
        return route.fulfill({json:{app:'12345',redirect_url:'https://posta.rocks/auth/vk/callback',state:'test-state',code_challenge:'test-challenge',url:'https://id.vk.ru/authorize?state=test-state'}});
    });
    await slowAuthPage.route('https://id.vk.ru/authorize?*',route=>route.fulfill({contentType:'text/html',body:'<p>VK authorization</p>'}));
    await slowAuthPage.goto(baseURL+'/public-test');
    await slowAuthPage.getByRole('button',{name:'Войти или зарегистрироваться'}).click();
    const direct = slowAuthPage.getByRole('button',{name:'Войти через VK без виджета'});
    await direct.waitFor({state:'visible',timeout:2000});
    assert.equal(await slowAuthPage.getByRole('button',{name:'Войти через Telegram',exact:true}).count(),0);
    await slowAuthPage.waitForFunction(()=>document.querySelector('[data-provider=vk] .auth-vk-direct')&&!document.querySelector('[data-provider=vk] .auth-vk-widget'));
    await direct.click();
    await slowAuthPage.waitForURL('https://id.vk.ru/authorize?state=test-state');
    assert.ok(vkPrepareCount>=2);
    assert.deepEqual(slowAuthErrors,[]);
    await slowAuthPage.close();
    // Simulate a proxy/browser serving a cached content.js without the new
    // named export. A guest must still be able to boot the application.
    const bootPage=await browser.newPage({viewport:{width:1280,height:800}});
    let staleModuleServed=false;
    await bootPage.route('**/*',async route=>{
        const url=new URL(route.request().url());
        if(url.hostname!=='127.0.0.1')return route.abort();
        if(url.pathname==='/js/content.js'){
            const src=await readFile(path.join(root,'js/content.js'),'utf8');
            staleModuleServed=true;
            return route.fulfill({contentType:'text/javascript',body:src.replace('export function openGuestEditor()', 'function openGuestEditor()')});
        }
        if(url.pathname==='/index.php'){
            const fixtures={
                auth_status:{required:true,logged_in:false,guest:true,owner:false,registration:true},
                account_info:{user_id:'guest-test',auth:{guest:true},channels:[]},
                networks_list:{channels:[],networks:{}},
                topics:{topics:[]},settings:{},proposals:{items:[]},
                studio_live:{pool:0,running:false},parser_status:{running:false},
                tab_open:{parser:'idle'},tab_heartbeat:{owner:true},
                get_current_item:{status:'empty'},content_pool:{items:[]},
                topic_sources:{counts:{}},billing_info:{plan:{title:'Тест'}}
            };
            return route.fulfill({json:fixtures[url.searchParams.get('action')]||{}});
        }
        return route.continue();
    });
    let releaseAuth;
    const authBarrier=new Promise(resolve=>{releaseAuth=resolve;});
    let initialAuth=true;
    await bootPage.route('**/index.php?action=auth_status',async route=>{
        if(initialAuth){initialAuth=false;await authBarrier;}
        return route.fulfill({json:{required:true,logged_in:false,guest:true,owner:false,registration:true}});
    });
    await bootPage.goto(baseURL+'/public-test',{waitUntil:'domcontentloaded'});
    await bootPage.locator('#app-loading .spinner').waitFor({state:'visible'});
    const initialTheme=await bootPage.evaluate(()=>({body:getComputedStyle(document.body).backgroundColor,loader:getComputedStyle(document.getElementById('app-loading')).backgroundColor,spinner:getComputedStyle(document.querySelector('#app-loading .spinner')).animationName}));
    assert.deepEqual(initialTheme,{body:'rgb(16, 17, 22)',loader:'rgb(16, 17, 22)',spinner:'posta-spin'});
    releaseAuth();
    await bootPage.waitForFunction(()=>document.querySelector('.studio.is-app')?.hidden===false && document.querySelector('#public-auth')?.hidden===true && (!document.getElementById('app-loading') || document.getElementById('app-loading').classList.contains('is-done')),null,{timeout:10000});
    assert.ok(staleModuleServed);
    assert.equal(await bootPage.locator('#public-auth').isVisible(),false);
    await bootPage.locator('[data-server-version]').filter({hasText:'Версия: 069f80b'}).waitFor({state:'visible'});
    assert.equal(await bootPage.locator('#console-mini').isVisible(),false);
    assert.equal(await bootPage.locator('#live-panel').isVisible(),false);
    assert.equal(await bootPage.locator('[data-tab="rejected-tab"]').isVisible(),false);
    const sideWidth=await bootPage.locator('.studio.is-app .side').evaluate(e=>e.getBoundingClientRect().width);
    assert.ok(sideWidth>=180 && sideWidth<=188,'unexpected desktop sidebar width '+sideWidth);
    assert.equal(await bootPage.evaluate(()=>getComputedStyle(document.body).backgroundColor),initialTheme.body);
    const spinStyles=await bootPage.evaluate(()=>{
        const host=document.createElement('div');
        host.innerHTML='<span class="spinner"></span><span class="dot run"></span><div class="vp is-indeterminate"><span class="vp-spinner"></span></div><div class="is-loading"></div>';
        document.body.append(host);
        const styles=[getComputedStyle(host.children[0]),getComputedStyle(host.children[1]),getComputedStyle(host.querySelector('.vp-spinner')),getComputedStyle(host.children[3],'::before')].map(s=>({animation:s.animationName,accent:s.borderTopColor,track:s.borderRightColor}));
        host.remove();
        return styles;
    });
    assert.ok(spinStyles.every(s=>s.animation==='posta-spin' && s.accent==='rgb(255, 218, 26)' && s.track===spinStyles[0].track),JSON.stringify(spinStyles));
    await bootPage.locator('[data-tab="account-tab"]').click();
    await bootPage.locator('[data-profile-auth]').waitFor({state:'visible'});
    assert.equal(await bootPage.locator('#account-profile-body form').count(),0);
    assert.equal(await bootPage.locator('.profile-auth-actions button').count(),1);
    await bootPage.locator('[data-profile-auth]').click();
    await bootPage.locator('#auth-dialog').getByRole('heading',{name:'Вход в Posta'}).waitFor({state:'visible'});
    assert.equal(await bootPage.locator('#auth-dialog form').count(),1);
    await bootPage.close();
}finally{await browser.close();await new Promise(resolve=>server.close(resolve));}
