const fs=require('node:fs');
const {JSDOM}=require('jsdom');
const assert=require('node:assert/strict');
const read=file=>fs.readFileSync('ui/'+file,'utf8');
const flush=()=>new Promise(r=>setImmediate(r));
async function run(source) {
  const role=source?'client':'host';
  const dom=new JSDOM(read('index.html'),{runScripts:'outside-only',url:'http://127.0.0.1/#session-key',pretendToBeVisual:true});
  const w=dom.window,q=s=>w.document.querySelector(s),all=s=>Array.from(w.document.querySelectorAll(s));
  const peer={id:'peer',name:'paired',os:source?'darwin':'windows',ready:true,status:'online'};
  const model={supported:true,allowed:false,active:false,grant:'g1',multi:true,limit:4};
  const state={running:true,role,local:{os:source?'windows':'darwin',screens:[],id:'local'},peers:[peer],window:model,ready:true,settings:{clip:false}};
  const writes=[];
  w.fetch=async(url,opts)=>{
    assert.equal(opts.headers.Authorization,'Bearer session-key');
    if(opts.method==='POST'){
      assert.equal(url,'/api/action');
      const req=JSON.parse(opts.body);
      writes.push(req);
      if(req.action==='window-allow')model.allowed=req.value;
      if(req.action==='window-mode') {
        const target=model.sessions.find(s=>s.id===req.id);
        if (req.mode==='sharp') return {ok:false,json:async()=>({error:'无法切换模式'})};
        target.mode=req.mode;
      }
      if(req.action==='window-stop'){
        model.sessions=req.id?model.sessions.filter(s=>s.id!==req.id):[];
        model.active=!!model.sessions.length;
      }
    }
    return {ok:true,json:async()=>structuredClone(state)};
  };
  w.setTimeout=()=>1;
  const click=async selector=>{q(selector).click();await flush()};
  const pass=label=>console.log('PASS',role,label);
  try {
    w.eval(read('app.js')+'\nwindow.update=refresh;');
    await flush();
    await click('nav [data-page=devices]');
    assert(!q('#windowCard').hidden);
    assert.equal(q('#windowAllow').hidden,!source);
    assert.match(q('#windowCount').textContent,/0 \/ 4/);
    assert(q('#windowSessions').hidden && q('#stopAllWindows').hidden);
    pass('empty multi-window capacity');
    if(source){
      await click('#windowAllow');
      assert.match(q('#explanation').textContent,/前台窗口.*选中.*不共享整个桌面.*后台.*点击浮窗.*断开/);
      model.multi=false;await w.update();assert(q('#confirm').hidden);
      model.multi=true;await w.update();
      await click('#windowAllow');
      model.grant='g2';await w.update();assert(q('#confirm').hidden);
      await click('#windowAllow');await click('#confirmBtn');
      assert.deepEqual(writes.splice(0),[{action:'window-allow',value:true,id:peer.id,code:'g2'}]);
      pass('explicit multi consent, scope and grant changes invalidate stale dialogs');
    } else model.allowed=true;
    model.active=true;
    model.sessions=[{id:'one',title:'QQ'},{id:'two',title:'QQ'},{id:'other',title:'<img src="1">\u202emain'},{id:'four',title:''}];
    await w.update();
    assert.equal(q('#windowCount').textContent,'已共享 4 / 4');
    assert.match(q('#windowHint').textContent,/4 \/ 4/);
    assert(!q('#windowSessions').hidden && !q('#stopAllWindows').hidden && q('#windowSession').hidden);
    assert.match(q('#windowSummary').textContent,/已达上限/);
    if(!source) assert.match(q('#windowSummary').textContent,/切换控制.*左上角.*原窗口/);
    assert.equal(q('#windowSessions img'),null);
    assert.deepEqual(all('#windowSessions strong').map(x=>x.textContent),['QQ','QQ','<img src="1">main','Windows 窗口']);
    const stop='#windowSessions [data-action=window-stop]',raise='#windowSessions [data-action=window-raise]';
    const row=q(stop+'[data-id=two]');row.focus();
    await w.update();
    assert.equal(w.document.activeElement,row);
    pass('four independent entries, duplicate titles, safe markup, stable focus');
    assert.equal(all(raise).length,source?0:4);
    const mode='#windowSessions .windowMode';
    assert(!q(mode) && q('#windowModeHelp').hidden);
    pass('no controls on legacy connections');
    Object.assign(model.sessions[0],{mode:'auto',fps:1});
    Object.assign(model.sessions[1],{mode:'smooth',fps:58});
    Object.assign(model.sessions[2],{mode:'invalid',fps:5});
    await w.update();
    if (source) {
      assert(!q(mode) && !q('#windowSessions .windowFPS') && q('#windowModeHelp').hidden);
      pass('Windows cannot change the Mac viewing mode');
    } else {
      assert.deepEqual(all(mode).map(s=>s.value),['auto','smooth']);
      assert.deepEqual(all('.windowFPS').map(x=>x.textContent),['接收 1 FPS','接收 58 FPS']);
      assert(!q('#windowModeHelp').hidden);
      assert.match(q('#windowModeHelp').textContent,/60 FPS.*接收.*1 FPS/);
      const select=q(mode+'[data-id=two]');
      assert.deepEqual([...select.options].map(o=>o.text),['自动','游戏流畅','清晰']);
      select.focus();
      model.sessions[1].fps=53;
      await w.update();
      assert.equal(w.document.activeElement,select);
      assert.equal(select.previousElementSibling.textContent,'接收 53 FPS');
      pass('per-window FPS refresh preserves mode selection and focus');
      const change=async value=>{
        select.value=value;
        select.dispatchEvent(new w.Event('change',{bubbles:true}));
        await flush();
      };
      await change('auto');
      assert.deepEqual(writes.splice(0),[{action:'window-mode',id:'two',mode:'auto'}]);
      assert.equal(q(mode+'[data-id=two]'),select);
      await change('auto');await change('unknown');
      assert.deepEqual(writes,[]);assert.equal(select.value,'auto');
      await change('smooth');
      assert.deepEqual(writes.splice(0),[{action:'window-mode',id:'two',mode:'smooth'}]);
      assert.equal(model.sessions[0].mode,'auto');
      await change('sharp');
      assert.deepEqual(writes.splice(0),[{action:'window-mode',id:'two',mode:'sharp'}]);
      assert.equal(select.value,'smooth');
      assert.equal(q('#toast').textContent,'无法切换模式');
      select.dataset.id='expired'; await change('auto');
      assert.deepEqual(writes,[]);
      pass('target exact window by ID, roll back rejected choice, reject invalid and stale events');
    }
    if(!source){
      assert.equal(q(raise).textContent,'显示');
      await click(raise+'[data-id=two]');
      assert.deepEqual(writes.splice(0),[{action:'window-raise',id:'two'}]);
      assert.equal(model.sessions.length,4);
      q(raise).dataset.id='expired';await click(raise);
      assert.deepEqual(writes,[]);
    }
    pass('only Mac can raise a specific window with no input sent');
    await click(stop+'[data-id=two]');
    assert.deepEqual(writes.splice(0),[{action:'window-stop',id:'two'}]);
    assert.deepEqual(all(stop).map(b=>b.dataset.id),['one','other','four']);
    assert.match(q('#windowSummary').textContent,/Ctrl \+ Option \+ W/);
    assert(model.allowed);
    pass('individual stop leaves others visible, permits new sharing');
    q(stop).dataset.id='';await click(stop);
    q(stop).dataset.id='expired';await click(stop);
    assert.deepEqual(writes,[]);
    await click('#stopAllWindows');
    assert.deepEqual(writes.splice(0),[{action:'window-stop'}]);
    assert(model.allowed && q('#stopAllWindows').hidden && q('#windowSessions').hidden);
    assert(q('#windowModeHelp').hidden && !q(mode));
    pass('stop all distinct from malformed or stale row ID');
    model.active=true;model.sessions=[{id:'only',title:'editor'}];await w.update();
    assert(!q('#windowSessions').hidden && q('#stopAllWindows').hidden);
    assert.equal(all(raise).length,source?0:1);
    await click(stop);assert.deepEqual(writes.splice(0),[{action:'window-stop',id:'only'}]);
    model.active=true;model.sessions=[{id:'again',title:'editor'}];await w.update();
    peer.status='offline';await w.update();assert(q('#windowCard').hidden && q('#windowSessions').textContent==='');
    pass('last window and disconnect cleanup');
  } finally {w.close()}
}
(async()=>{await run(true);await run(false)})().catch(e=>{console.error(e);process.exit(1)});
