const fs=require('node:fs');
const {JSDOM}=require('jsdom');
const assert=require('node:assert/strict');
const read=file=>fs.readFileSync('ui/'+file,'utf8');
const flush=()=>new Promise(resolve=>setImmediate(resolve));

async function run(os) {
  const dom=new JSDOM(read('index.html'),{runScripts:'outside-only',url:'http://127.0.0.1/#secret',pretendToBeVisual:true});
  const w=dom.window,q=s=>w.document.querySelector(s);
  const update={current:'0.3.4',auto:true,phase:'idle'};
  const state={running:false,local:{id:'local',os,screens:[]},settings:{},ready:true,update};
  const writes=[];
  let fail=false;
  w.fetch=async(url,opts)=>{
    assert.equal(opts.headers.Authorization,'Bearer secret');
    if (opts.method==='POST') {
      assert.equal(url,'/api/action');
      const req=JSON.parse(opts.body);
      writes.push(req);
      if (fail) return {ok:false,json:async()=>({error:'保存失败'})};
      if (req.action==='update-auto') update.auto=req.value;
      if (req.action==='update-check') update.phase='checking';
      if (req.action==='update-install') update.phase='downloading';
      if (req.action==='update-cancel') update.phase='available';
    }
    return {ok:true,json:async()=>structuredClone(state)};
  };
  w.setTimeout=()=>1;
  const pass=label=>console.log('PASS',os,label);
  const click=async selector=>{q(selector).click();await flush()};
  const checkWrite=request=>assert.deepEqual(writes.splice(0),[request]);
  const phase=async (phase,props={})=>{Object.assign(update,{phase,message:''},props);await w.poll()};
  try {
    w.eval(read('app.js')+'\nwindow.poll=refresh;');
    await flush();
    const row=q('#updateRow'),toggle=q('#updateAuto'),status=q('#updateStatus');
    assert(!row.hidden && row.closest('#welcome'));
    assert.match(q('#updateVersion').textContent,/0\.3\.4/);
    assert.equal(toggle.getAttribute('aria-checked'),'true');
    assert.match(status.textContent,/GitHub.*重启/);
    assert.deepEqual(writes,[]);
    await click('#updateAuto');checkWrite({action:'update-auto',value:false});
    assert.equal(toggle.getAttribute('aria-checked'),'false');
    await click('#updateCheck');checkWrite({action:'update-check'});
    assert(q('#updateCheck').disabled);
    await click('#updateCheck');assert.deepEqual(writes,[]);
    await phase('current');assert.match(status.textContent,/最新/);
    pass('check and opt out before selecting a role, no duplicate checks');

    state.running=true;state.role=os==='darwin'?'host':'client';
    await phase('available',{latest:'0.3.5'});
    assert(row.closest('#devices') && !row.hidden && !q('#updateBadge').hidden);
    assert.match(status.textContent,/0\.3\.5.*重启/);
    assert(!q('#updateInstall').hidden && q('#updateCheck').hidden);
    await click('#updateInstall');checkWrite({action:'update-install'});
    assert(!q('#updateCancel').hidden);
    const cancel=q('#updateCancel');cancel.focus();
    await phase('downloading',{progress:63});
    assert.equal(q('#updateProgress').value,63);
    assert.match(status.textContent,/63%/);
    assert.equal(w.document.activeElement,cancel);
    await phase('downloading',{progress:180});
    assert.equal(q('#updateProgress').value,100);
    await click('#updateCancel');checkWrite({action:'update-cancel'});
    assert(q('#updateProgress').hidden && !q('#updateInstall').hidden);
    pass('manual installation, stable progress controls and download cancellation');

    await phase('waiting',{message:'正在等待文件传输完成'});
    assert.equal(status.textContent,update.message);
    assert(q('#updateBadge').classList.contains('warn'));
    await click('#updateCancel');checkWrite({action:'update-cancel'});
    await phase('installing');
    assert(q('#updateCancel').hidden && q('#updateInstall').hidden && q('#updateCheck').disabled && toggle.disabled);
    assert.match(status.textContent,os==='darwin'?/授权.*控制权限/:/目录.*重启/);
    await click('#updateCancel');await click('#updateAuto');assert.deepEqual(writes,[]);
    pass('cancel idle wait, block late cancellation and show platform-specific install guidance');

    await phase('error',{message:'校验失败 <img src=x>',latest:'0.3.5'});
    assert.equal(status.textContent,update.message);
    assert(!q('#updateRow img') && !q('#updateInstall').hidden);
    await click('#updateInstall');checkWrite({action:'update-install'});
    await phase('error',{message:'GitHub 暂不可用',latest:''});
    assert(q('#updateInstall').hidden && !q('#updateCheck').hidden);
    await click('#updateCheck');checkWrite({action:'update-check'});
    fail=true;await click('#updateAuto');checkWrite({action:'update-auto',value:true});
    assert.equal(toggle.getAttribute('aria-checked'),'false');
    assert.equal(q('#toast').textContent,'保存失败');
    pass('safe errors, separate retry actions and preference rollback');

    state.running=false;fail=false;await phase('idle');
    assert(row.closest('#welcome') && !row.hidden);
    await click('#updateAuto');checkWrite({action:'update-auto',value:true});
    assert.equal(toggle.getAttribute('aria-checked'),'true');
    delete state.update;await w.poll();
    assert(row.hidden && q('#updateBadge').hidden);
    await click('#updateCheck');assert.deepEqual(writes,[]);
    pass('paused sharing and legacy state without updater');
  } finally {w.close()}
}
(async()=>{await run('darwin');await run('windows')})().catch(e=>{console.error(e);process.exit(1)});
