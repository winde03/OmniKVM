const fs=require('node:fs');
const {JSDOM}=require('jsdom');
const assert=require('node:assert/strict');
const read=p=>fs.readFileSync('ui/'+p,'utf8');
const flush=()=>new Promise(r=>setImmediate(r));
async function run(os,path) {
  const dom=new JSDOM(read('index.html'),{runScripts:'outside-only',url:'http://127.0.0.1/#secret',pretendToBeVisual:true});
  const w=dom.window,q=s=>w.document.querySelector(s);
  const model={running:true,role:os==='windows'?'client':'host',local:{id:'test',name:'local',os,screens:[]},settings:{clip:false},ready:true};
  const writes=[],actions=[];
  let error='',denied=false;
  w.fetch=async (url,opts)=>{
    assert.equal(opts.headers.Authorization,'Bearer secret');
    if (opts.method==='POST') {
      assert.equal(url,'/api/action');
      actions.push(JSON.parse(opts.body));
      return {ok:!error,json:async()=>({error})};
    }
    return {ok:true,json:async()=>structuredClone(model)};
  };
  Object.defineProperty(w.navigator,'clipboard',{configurable:true,value:{writeText:async value=>{
    if (denied) throw Error('denied');
    writes.push(value);
  }}});
  w.setTimeout=()=>1;
  const click=async s=>{q(s).click();await flush()};
  const pass=label=>console.log('PASS',os,label);
  try {
    w.eval(read('app.js')+'\nwindow.update=refresh;');
    await flush();
    await click('nav [data-page="files"]');
    assert(!q('#files').hidden);
    assert(q('#receiveLocation').hidden);
    await click('[data-action="folder"]');
    assert.deepEqual(actions.splice(0),[{action:'folder'}]);
    assert.match(q('#toast').textContent,/请求打开/);
    pass('missing path preserves local opener');
    model.receiveDir=path;
    await w.update();
    const input=q('#receiveDir');
    assert(!q('#receiveLocation').hidden);
    assert(input.readOnly);assert(input.labels.length===1);
    assert.equal(input.value,path);assert.equal(input.title,path);
    assert(!q('#receiveLocation img'));
    input.setSelectionRange(2,9);
    await w.update();
    assert.deepEqual([input.selectionStart,input.selectionEnd],[2,9]);
    pass('read-only path, escaped characters and selection persist');
    error='无法打开目录';
    await click('[data-action="folder"]');
    assert.equal(q('#toast').textContent,error);
    assert.deepEqual(actions.splice(0),[{action:'folder'}]);
    assert.deepEqual(writes,[]);
    pass('open failure surfaces, no automatic clipboard writes');
    const copy='[data-action="copy-folder"]';
    await click(copy);
    assert.deepEqual(writes.splice(0),[path]);
    assert.match(q('#toast').textContent,/已复制/);
    pass('copies exact value');
    denied=true;
    await click(copy);
    assert.equal(w.document.activeElement,input);
    assert.deepEqual([input.selectionStart,input.selectionEnd],[0,path.length]);
    assert(q('#toast').textContent.includes(os==='windows'?'Ctrl + C':'⌘C'));
    pass('clipboard denied selects full path and shows local shortcut');
    denied=false;
    model.settings.clip=true;
    await w.update();
    await click(copy);
    assert(!q('#confirm').hidden);
    assert.match(q('#explanation').textContent,/同步/);
    await click('#dismiss');
    assert.deepEqual(writes,[]);
    await click(copy);
    model.receiveDir=path+'-new';
    await w.update();
    await click('#confirmBtn');
    assert.deepEqual(writes,[]);
    await click(copy);
    await click('#confirmBtn');
    assert.deepEqual(writes,[model.receiveDir]);
    assert.deepEqual(actions,[]);
    pass('clipboard sharing prompts and rechecks stale path');
  } finally {w.close()}
}
(async()=>{
  await run('windows',String.raw`C:\Users\王 & 周\Downloads\OmniKVM`);
  await run('darwin','/Users/test<IMG SRC=x>/Downloads/OmniKVM');
})().catch(e=>{console.error(e);process.exit(1)});
