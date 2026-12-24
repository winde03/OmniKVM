const fs=require('node:fs');
const {JSDOM}=require('jsdom');
const assert=require('node:assert/strict');
const read=file=>fs.readFileSync('ui/'+file,'utf8');
const flush=()=>new Promise(resolve=>setImmediate(resolve));
const pass=label=>console.log('PASS game',label);

async function run() {
  const dom=new JSDOM(read('index.html'),{runScripts:'outside-only',url:'http://127.0.0.1/#session-key',pretendToBeVisual:true});
  const w=dom.window,q=s=>w.document.querySelector(s);
  const peer={id:'peer',name:'paired',os:'windows',ready:true,status:'online'};
  const initial={edge:1920,fps:60,mbps:35,codec:'auto'};
  const model={supported:true,allowed:false,active:false,grant:'g1',multi:true,limit:4,game:initial,gameStart:false};
  const state={running:true,role:'host',local:{id:'local',os:'darwin',screens:[]},peers:[peer],window:model,ready:true,settings:{clip:false}};
  let reject=false;
  const writes=[];
  w.fetch=async(url,opts)=>{
    assert.equal(opts.headers.Authorization,'Bearer session-key');
    if(opts.method==='POST') {
      assert.equal(url,'/api/action');
      const req=JSON.parse(opts.body);
      writes.push(req);
      if(reject) return {ok:false,json:async()=>({error:'无法保存设置'})};
      const target=model.sessions?.find(s=>s.id===req.id);
      if(req.action==='window-game') {
        model.game=req.game;
        model.gameStart=req.value;
        if(req.id) Object.assign(target,{game:req.game,mode:'smooth'});
      }
      if(req.action==='window-mode') target.mode=req.mode;
    }
    return {ok:true,json:async()=>structuredClone(state)};
  };
  w.setTimeout=()=>1;
  const click=async selector=>{q(selector).click();await flush()};
  const change=async (selector,value,event='change')=>{
    const el=q(selector);
    el.value=value;
    el.dispatchEvent(new w.Event(event,{bubbles:true}));
    await flush();
  };
  const values=()=>['#gameEdge','#gameFPS','#gameMbps','#gameCodec'].map(s=>q(s).value);
  try {
    w.eval(read('app.js')+'\nwindow.update=refresh;');
    await flush();await click('nav [data-page=devices]');
    assert(q('#gameForm').hidden);
    await click('#gameStart');await click('#gameApply');
    assert.deepEqual(writes,[]);
    model.allowed=true;await w.update();
    assert(!q('#gameForm').hidden && q('#windowSessions').hidden);
    assert.deepEqual(values(),['1920','60','35','auto']);
    assert.equal(q('#gameStart').getAttribute('aria-checked'),'false');
    assert.match(q('#windowSummary').textContent,/被遮挡.*前台/);
    assert.match(q('#gameHelp').textContent,/游戏按键.*0\.4\.1/);
    model.gameKeys=true;await w.update();
    assert.match(q('#gameHelp').textContent,/游戏按键.*方向键.*WASD.*右键.*文字/);
    pass('game key hint follows the negotiated peer capability');
    pass('Mac may configure defaults after consent and before first window');

    await change('#gameEdge','0');await change('#gameFPS','120');
    await change('#gameCodec','hevc');
    const rate=q('#gameMbps');
    rate.focus();
    for(const bad of ['','9','10.1','151']) {
      await change('#gameMbps',bad,'input');await w.update();
      assert.equal(rate.value,bad);
      assert.equal(w.document.activeElement,rate);
      await click('#gameApply');
      assert.match(q('#toast').textContent,/10.*150/);
    }
    assert.deepEqual(writes,[]);
    await change('#gameMbps',150,'input');
    await click('#gameStart');
    assert.deepEqual(writes.splice(0),[{action:'window-game',game:initial,value:true}]);
    assert.equal(q('#gameStart').getAttribute('aria-checked'),'true');
    assert.deepEqual(values(),['0','120','150','hevc']);
    pass('partial input, bounds checks and independent default mode switch');

    const defaults={edge:0,fps:120,mbps:150,codec:'hevc'};
    reject=true;
    await click('#gameApply');
    assert.deepEqual(writes.splice(0),[{action:'window-game',game:defaults,value:true}]);
    assert.equal(q('#toast').textContent,'无法保存设置');
    assert.deepEqual(values(),['0','120','150','hevc']);
    reject=false;await click('#gameApply');
    assert.deepEqual(writes.splice(0),[{action:'window-game',game:defaults,value:true}]);
    assert.deepEqual(model.game,defaults);
    pass('failed save retains edits and retry persists defaults without window ID');

    model.active=true;
    const first={id:'one',title:'Game',game:initial,mode:'sharp',fps:10};
    const second={id:'two',title:'Game',game:defaults,mode:'smooth',fps:59};
    model.sessions=[first,second,{id:'three',title:'<img src="1">\u202etest',game:initial,mode:'auto',fps:1}];
    await w.update();
    assert.equal(q('#gameTarget').value,'two');
    assert.deepEqual([...q('#gameTarget').options].map(o=>o.text),['新浮窗默认值','1 · Game','2 · Game','3 · <img src="1">test']);
    assert.equal(q('#windowCard img'),null);
    const mode='.windowMode[data-id=two]', select=q(mode);
    const stats=select.parentElement.querySelector('.streamStats');
    assert(stats.hidden);
    select.focus();
    second.stats={codec:'hevc',capture:'WGC',transport:'SRTP',width:2560,height:1440,mbps:62.5,encodeUs:3200,decodeUs:1400,rttUs:800};
    second.fps=98;await w.update();
    assert.equal(q(mode),select);assert.equal(w.document.activeElement,select);
    assert.equal(select.previousElementSibling.textContent,'接收 98 FPS');
    assert(!stats.hidden);
    assert.match(stats.textContent,/HEVC 硬编解码.*WGC.*SRTP.*2560 × 1440.*62.5 Mbps.*编码 3.2 ms.*解码 1.4 ms.*往返 0.8 ms/);
    pass('actual metrics update in place and preserve focus for duplicate titles');

    second.stats={codec:'jpeg',capture:'PrintWindow',transport:'TLS',fallback:'<img src="1">\u202e回退'};
    await w.update();
    assert.match(stats.textContent,/JPEG 兼容模式.*PrintWindow.*TLS.*回退/);
    assert.equal(stats.querySelector('img'),null);
    assert(!stats.textContent.includes('HEVC') && !stats.textContent.includes('\u202e'));
    await change(mode,'auto');
    assert.deepEqual(writes.splice(0),[{action:'window-mode',id:'two',mode:'auto'}]);
    assert(stats.hidden);
    pass('safe fallback text, stale timing removed and office mode hides metrics');

    await change('#gameTarget','one');
    await change('#gameEdge','2560');await change('#gameFPS','90');
    await change('#gameMbps','10','input');await change('#gameCodec','h264');
    await change('#gameTarget','two');assert.deepEqual(values(),['0','120','150','hevc']);
    await change('#gameTarget','one');assert.deepEqual(values(),['2560','90','10','h264']);
    await click('#gameApply');
    const game={edge:2560,fps:90,mbps:10,codec:'h264'};
    assert.deepEqual(writes.splice(0),[{action:'window-game',id:'one',game,value:true}]);
    assert.equal(first.mode,'smooth');assert.deepEqual(first.game,game);
    assert.equal(second.mode,'auto');assert.deepEqual(second.game,defaults);
    assert.deepEqual(model.game,game);
    pass('per-window drafts and apply by session ID, never by shared title');

    await change('#gameEdge','3840');model.sessions.shift();await w.update();
    assert.equal(q('#gameTarget').value,'');
    assert.deepEqual(values(),['2560','90','10','h264']);
    await click('#gameApply');
    assert.deepEqual(writes,[]);
    await change(mode,'smooth');
    assert.deepEqual(writes.splice(0),[{action:'window-mode',id:'two',mode:'smooth'}]);
    assert.equal(q('#gameTarget').value,'two');
    await change('#gameMbps','75','input');
    peer.status='offline';await w.update();
    assert(q('#gameForm').hidden);
    peer.status='online';await w.update();
    assert.equal(rate.value,'150');
    pass('closed session discards stale submissions, reconnect clears drafts');

    delete model.game;await w.update();
    assert(q('#gameForm').hidden && !q('#windowModeHelp').hidden && !q('.streamStats'));
    await click('#gameStart');await click('#gameApply');assert.deepEqual(writes,[]);
    pass('legacy mode capability preserved and no game action without support');

    state.role='client';state.local.os='windows';peer.os='darwin';
    Object.assign(model,{allowed:false,game,active:false,sessions:[]});
    await w.update();await click('#windowAllow');
    assert(q('#gameForm').hidden);
    assert.match(q('#windowSummary').textContent,/Mac.*操作.*被.*遮挡.*游戏.*前台/);
    assert.match(q('#explanation').textContent,/被遮挡.*Mac.*操作.*游戏.*前台.*断开/);
    pass('Windows consent states background control scope and foreground limitations');
  } finally {w.close()}
}
run().catch(e=>{console.error(e);process.exit(1)});
