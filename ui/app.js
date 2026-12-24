'use strict';

const $ = s => document.querySelector(s);
const $$ = s => document.querySelectorAll(s);
const icons = {
  logo:'M8 4H5a2 2 0 0 0-2 2v3m13-5h3a2 2 0 0 1 2 2v3M3 15v3a2 2 0 0 0 2 2h3m8 0h3a2 2 0 0 0 2-2v-3M8 9l8 3-3 1-1 4Z',
  display:'M4 4h16q2 0 2 2v10q0 2-2 2H4q-2 0-2-2V6q0-2 2-2M12 18v3m-5 0h10',
  window:'M8 7V5q0-2 2-2h10q2 0 2 2v9q0 2-2 2h-2M4 8h10q2 0 2 2v9q0 2-2 2H4q-2 0-2-2v-9q0-2 2-2Zm-2 4h14',
  devices:'M5 11V6a2 2 0 0 1 2-2h10a2 2 0 0 1 2 2v5M4 12h16l2 5q0 3-2 3H4q-2 0-2-3Z M6 16h1m3 0h8',
  folder:'M2 7V5q0-2 2-2h5l3 3h8q2 0 2 2v10q0 2-2 2H4q-2 0-2-2Zm0 2h20',
  clipboard:'M8 5H6q-2 0-2 2v13q0 2 2 2h12q2 0 2-2V7q0-2-2-2h-2M9 3h6v4H9ZM8 12h8m-8 4h6',
  reset:'M3 10a9 9 0 1 1 1 7M3 4v6h6',
  laptop:'M4 17V6q0-2 2-2h12q2 0 2 2v11M2 17h20q0 3-3 3H5q-3 0-3-3',
  keyboard:'M4 5h16q2 0 2 2v10q0 2-2 2H4q-2 0-2-2V7q0-2 2-2M6 9h.1m3 0h.1m3 0h.1m3 0h.1m3 0h.1M6 12h.1m3 0h.1m3 0h.1m3 0h.1m3 0h.1M9 15h6',
  arrow:'M9 5l7 7-7 7',
  upload:'M12 16V3m-5 5 5-5 5 5M4 14v5q0 2 2 2h12q2 0 2-2v-5',
  download:'M12 3v13m-5-5 5 5 5-5M4 14v5q0 2 2 2h12q2 0 2-2v-5'
};
const icon = k => '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="'+icons[k]+'"/></svg>';
$$('[data-icon]').forEach(el => el.innerHTML = icon(el.dataset.icon));
document.body.classList.toggle('mac', /Macintosh/.test(navigator.userAgent));

// All device-supplied names, status messages and attributes are untrusted text.
const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({'&':'&amp;', '<':'&lt;', '>':'&gt;', '"':'&quot;', "'":'&#39;'}[c]));
const safe = s => String(s ?? '').replace(/[\x00-\x1f\u202a-\u202e\u2066-\u2069]/g, '');
const html = (selector, markup) => {
  const el = $(selector);
  if (el.lastMarkup !== markup) { el.innerHTML = markup; el.lastMarkup = markup; }
};
const token = location.hash.slice(1);
const authorization = {Authorization: 'Bearer ' + token};
let state, page = 'devices', seq = 0, toastTimer, busy = false;
let selected = '', tiles = [], drag, geometry, resizing = false;
const key = t => t.device + '/' + t.screen.id;
const device = id => id === state.local.id ? state.local : state.peers.find(d => d.id === id);
const name = p => safe(p?.name) || (p?.os === 'windows' ? 'Windows PC' : 'MacBook');
const os = d => d.os === 'windows' ? 'Windows' : 'macOS';
const ms = p => p?.status === 'online' && p.rtt > 0 ? Number(p.rtt).toFixed(p.rtt < 10 ? 1 : 0) + ' ms' : '';
const online = () => state.peers.filter(p => p.status === 'online');
const hasPair = () => state.peers.some(p => p.paired || p.status==='online');
const reconnectLabel = () => state.role==='host' ? '等待从控重连' : '正在自动重连';
// A mirrored desk includes other receivers. It must never grant them direct
// pairing, clipboard or file actions by adding them to the connection list.
const hostId = () => state.role==='host' ? state.local.id : state.hostId;
const deskDevice = id => state.deskDevices?.find(d=>d.id===id) || device(id);
const deskTiles = () => hostId() ? state.tiles : state.tiles.filter(t=>t.device===state.local.id);
const deskReady = id => deskDevice(id)?.ready!==false && (id!==state.local.id || state.ready);
const deskRole = id => id===hostId() ? '主机' : '从控';
const canMove = t => t && state.role === 'host';
const canResize = t => canMove(t) && t.device !== state.local.id;
const emergency = () => state.local.os === 'windows' ? 'Ctrl + Alt + Esc' : 'Ctrl + Option + Esc';

// A peer only reports readiness. Only the local app can diagnose its own input.
function inputIssue() {
  if (state.ready) return null;
  if (state.local.os==='darwin' && state.inputStatus==='accessibility')
    return {title:'本机辅助功能未生效', detail:'请点「请求控制权限」，在 macOS 提示中确认。', access:true};
  if (state.inputStatus==='session')
    return {title:'本机桌面暂不可用', detail:'请唤醒并解锁本机，回到当前用户的桌面。'};
  if (state.inputStatus==='capture')
    return {title:'本机键鼠捕获失败', detail:'主机正在自动重试。若持续失败，请重启 OmniKVM。'};
  return {title:'本机键鼠未就绪', detail:'请稍后重新检测本机键鼠状态。'};
}

function toast(msg) {
  clearTimeout(toastTimer);
  $('#toast').textContent = msg;
  $('#toast').hidden = false;
  toastTimer = setTimeout(() => $('#toast').hidden = true, 4400);
}
async function api(path, options = {}) {
  const response = await fetch('/api/' + path, {
    cache:'no-store', ...options, headers:{...authorization, ...options.headers}
  });
  const body = await response.json();
  if (!response.ok) throw new Error(body.error || '操作未完成，请重试');
  return body;
}
// One outstanding request on the screen page, woken by focus changes.
// All other pages keep their ordinary periodic status refresh.
let pollTimer, pollRequest;
function scheduleRefresh() {
  clearTimeout(pollTimer);
  const watch = state?.running && page==='screens' && !document.hidden;
  pollTimer = setTimeout(()=>{ if (!busy) refresh(watch); }, watch ? 0 : 950);
}
async function refresh(watch = false) {
  clearTimeout(pollTimer);
  const n = ++seq;
  pollRequest?.abort();
  pollRequest = new AbortController();
  let data;
  try {
    const path = watch ? 'state?focus='+encodeURIComponent(state.active || '') : 'state';
    data = await api(path, {signal:pollRequest.signal});
  }
  catch {
    if (n !== seq) return;
    if (!state) $('#welcome').hidden = false;
    const restarting = state?.update?.phase === 'installing';
    $('#startStatus').textContent = restarting ? '正在重启 OmniKVM…' : '本地服务未连接，请重新打开 OmniKVM。';
    $('#status span').textContent = restarting ? '正在重启 OmniKVM…' : '本地服务未连接';
    $('#status').className = 'status badge warn';
    pollTimer = setTimeout(()=>refresh(), 950);
    return;
  }
  if (n !== seq) return;
  const entering = data.running && !state?.running;
  state = data;
  state.peers ||= [];
  state.filePeers ??= online();
  state.tiles ||= [];
  state.transfers ||= [];
  state.ips ||= [];
  // A status/latency poll can arrive mid-drag. Keep the preview intact unless
  // the underlying desk actually changed (e.g. a monitor was unplugged).
  if (drag && (!state.running || state.role!=='host' ||
      JSON.stringify(state.tiles)!==drag.layout)) {
    cancelDrag();
    if (state.running) toast('屏幕布局已变更，请重新拖动');
  }
  document.body.classList.toggle('mac', state.local.os === 'darwin');
  $('#startStatus').textContent = state.running ? '' : state.notice || (state.role
    ? '共享已停止。选择角色后恢复共享和自动连接。'
    : '下次打开时会记住角色并自动连接已配对设备。');
  if (entering) show(hasPair() && state.ready ? 'screens' : 'devices');
  else render();
  scheduleRefresh();
}
async function action(action, params = {}) {
  if (busy) return false;
  busy = true;
  ++seq;
  try {
    await api('action',{method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify({action,...params})});
    return true;
  } catch (e) {
    toast(e.message || '本地服务未连接');
    return false;
  } finally { busy = false; await refresh(); }
}
let windowConsent;
function ask(title, detail, label, proceed) {
  windowConsent = undefined;
  $('#question').textContent = title;
  $('#explanation').textContent = detail;
  $('#confirmBtn').textContent = label;
  $('#confirm').hidden = false;
  $('#dismiss').focus();
  $('#confirmBtn').onclick = () => { $('#confirm').hidden = true; proceed(); };
}
$('#dismiss').onclick = () => $('#confirm').hidden = true;
function show(id) {
  if (!state?.running) return;
  page = id;
  $$('nav button').forEach(b => {
    if (b.dataset.page === id) b.setAttribute('aria-current','page');
    else b.removeAttribute('aria-current');
  });
  $$('section').forEach(s => s.hidden = s.id !== id);
  if (state) render();
}
function render() {
  // No keyboard or sharing controls are available until a role is running.
  $('#welcome').hidden = state.running;
  $('header').hidden = $('main').hidden = !state.running;
  renderUpdate();
  if (!state.running) {
    $('#confirm').hidden = true;
    renderGameForm();
    selected = '';
    drag = null;
    resizing = false;
    return;
  }
  const pending = state.peers.filter(p => p.status === 'pending' && !p.approved).length;
  const incoming = state.transfers.filter(t => t.status === 'pending' && t.direction === 'receive').length;
  for (const [id,n] of [['#pairBadge',pending],['#fileBadge',incoming]]) {
    $(id).hidden = !n;
    $(id).textContent = String(n);
  }
  const peers = online();
  const issue = inputIssue();
  const peerWaiting = peers.some(p=>p.ready===false) ||
    deskTiles().some(t=>t.device!==state.local.id && !deskReady(t.device));
  const count = deskTiles().length;
  const latency = ms(peers.find(p => p.id === state.active) || peers[0]);
  $('#status').className = 'status badge' + (issue || peerWaiting || pending || (!peers.length && state.scan===false) ? ' warn' : ' good');
  $('#status span').textContent = pending ? '有待确认的配对' : issue ? issue.title : peerWaiting ? '对方键鼠未就绪' :
    !peers.length ? (hasPair() ? reconnectLabel() : state.scan===false ? '请手动连接' : '局域网扫描中') :
    !hostId() ? '等待主机布局' : count + ' 块屏幕' + (latency ? ' · ' + latency : '');
  $$('[data-setting]').forEach(b => {
    b.hidden = b.dataset.setting !== 'clip' && state.role === 'client';
    b.setAttribute('aria-checked', String(!!state.settings[b.dataset.setting]));
  });
  renderWindowSharing();
  if (page === 'screens' && !drag && !resizing) renderBoard(pending, incoming, issue, peerWaiting);
  if (page === 'devices') renderDevices(issue);
  if (page === 'files') renderFiles();
  if (page === 'clipboard') renderClipboard();
}

function tileName(t) {
  const d=deskDevice(t.device);
  const screens=d?.screens || tiles.filter(a=>a.device===t.device).map(a=>a.screen);
  const number=screens.findIndex(s=>s.id===t.screen.id)+1;
  if (t.device===hostId() || !hostId()) return (d?.os==='windows'?'Windows':'Mac')+' 屏幕 '+number;
  return name(d)+(screens.length>1?' '+number:'');
}
function renderBoard(pending, incoming, issue, peerWaiting) {
  tiles = deskTiles();
  if (!tiles.some(t => key(t) === selected)) {
    const local=tiles.find(t=>t.device===state.local.id);
    selected = tiles.length ? key(local || tiles[0]) : '';
  }
  const host = state.role === 'host';
  const active = state.active && deskDevice(state.active);
  let label = host ? '主机 · 拖动屏幕调整跨机位置' : '从控 · 本机屏幕';
  if (host && active) label='正在控制 '+name(active);
  if (!host && hostId()) {
    const target=!active ? '主机' : active.id===state.local.id ? '本机' : name(active);
    label='从控 · 只读 · 键鼠在'+target;
  }
  $('#canvasLabel').hidden = false;
  $('#canvasLabel').textContent = label;
  $('#reset').hidden = !host || !tiles.length;
  fit();
  draw();
  inspect();

  let title, sub, button, target = 'data-page="devices"', tone = '';
  if (pending) {
    title = '有新的配对请求'; sub = '核对两台电脑的配对码后再确认'; button = '查看设备'; tone = 'warn';
  } else if (incoming) {
    title = '收到文件请求'; sub = '请在 2 分钟内确认接收'; button = '查看文件'; target = 'data-page="files"';
  } else if (issue || peerWaiting) {
    title = issue ? issue.title : '对方键鼠未就绪';
    sub = issue ? issue.detail : '请在对应电脑的「设备」页查看原因。';
    button = '查看设备'; tone = 'warn';
  } else if (!online().length && hasPair()) {
    title = reconnectLabel();
    sub = host ? '从控打开 OmniKVM 后会自动连接' : '主机上线后会自动连接';
    button = '管理设备'; tone = 'good';
  } else if (!online().length) {
    title = state.scan===false ? '自动发现不可用' : '局域网自动扫描中';
    sub = state.scan===false ? '请在从控上输入主机的局域网地址' : host ? '在另一台电脑上选择「从控」' : '从设备列表中选择主机并配对';
    button = '查看设备'; tone = state.scan===false ? 'warn' : 'good';
  } else if (!hostId()) {
    title='已连接主机'; sub='尚未收到主机布局，暂时只显示本机屏幕'; button='管理设备'; tone='warn';
  } else {
    title = host ? '键鼠共享中' : '已连接主机';
    sub = host ? emergency() + ' 强制返回主机' : '请在主机上调整屏幕位置';
    button = active && host ? '返回主机' : '管理设备';
    if (active && host) target = 'data-action="return"';
    tone = 'good';
  }
  html('#dock','<div><strong class="'+tone+'">'+(tone ? '<b class="dot"></b>' : '')+title+'</strong><small>'+sub+'</small></div><button class="'+(pending || incoming ? 'primary' : '')+'" '+target+'>'+button+'</button>');
}
const right = t => t.x+t.w;
const bottom = t => t.y+t.h;
const overlap = (lo,hi,lo2,hi2)=> Math.min(hi,hi2) - Math.max(lo,lo2);
const commonX = (a,b) => overlap(a.x,right(a),b.x,right(b));
const commonY = (a,b) => overlap(a.y,bottom(a),b.y,bottom(b));
const collide = t => tiles.some(a => key(a) !== key(t) && commonX(a,t)>0 && commonY(a,t)>0);
function fit() {
  if (!tiles.length) return;
  const el = $('#map'), ax = tiles.map(t=>t.x), ay = tiles.map(t=>t.y);
  const x = Math.min(...ax), y = Math.min(...ay), w = Math.max(...tiles.map(right))-x, h = Math.max(...tiles.map(bottom))-y;
  const k = Math.min(el.clientWidth / w, (el.clientHeight-16) / h, 355 / Math.max(...tiles.map(t=>t.w)));
  geometry = {k, x:(el.clientWidth-w*k)/2-x*k, y:(el.clientHeight-h*k)/2-y*k-5};
}
function box(t) {
  const {k,x,y} = geometry;
  const w=t.w*k, h=t.h*k;
  const factor=Math.max(.58, 1-Math.min(26,Math.min(w,h)*.24)/Math.max(w,h));
  return {x:x+(t.x+t.w/2)*k-w*factor/2,y:y+(t.y+t.h/2)*k-h*factor/2,w:w*factor,h:h*factor};
}
function px(n) { return n.toFixed(2)+'px'; }
// Native screen positions stay fixed when a tile is dragged on the desk.
// Rotate each same-device neighbor into this tile's frame and mark the edge
// intervals the OS already uses. Each interval is half-open in desk pixels.
function nativeSeams(t) {
  const seams={left:[],right:[],top:[],bottom:[]}, s=t.screen;
  const turns=Math.floor(((t.rotation-s.rotation)%360+360)%360/90);
  function reserve(side,start,end,native,origin,span) {
    if (start>=native || end<=0) return;
    // Invert layout.project: first desk pixel mapped to this native pixel or later.
    const at=i=>i<=0 ? origin : i>=native || span===1 ? origin+span :
      origin+Math.ceil((i*(span-1)-Math.floor((span-1)/2))/(native-1));
    const lo=at(start), hi=at(end);
    if (hi>lo) seams[side].push([lo,hi]);
  }
  for (const other of tiles) {
    if (other===t || other.device!==t.device) continue;
    const n=other.screen;
    let x=n.x-s.x, y=n.y-s.y, w=n.w, h=n.h, W=s.w, H=s.h;
    for (let i=0;i<turns;i++) [x,y,w,h,W,H]=[H-y-h,x,h,w,H,W];
    if (x===W || x+w===0) reserve(x===W?'right':'left',y,y+h,H,t.y,t.h);
    if (y===H || y+h===0) reserve(y===H?'bottom':'top',x,x+w,W,t.x,t.w);
  }
  return seams;
}

// Draw only between computers. Both facing edges must be free at the same
// point, including when a virtual gap spans a third display.
function passage(t,u,usable,seams) {
  if (t.device===u.device) return;
  const down=commonX(t,u)>0;
  if (down ? commonY(t,u)>0 : commonY(t,u)<=0) return;
  const axis=down?'y':'x', along=down?'x':'y';
  const end=down?bottom:right, far=down?right:bottom;
  if (t[axis]>u[axis]) [t,u]=[u,t];
  const gap=u[axis]-end(t);
  const closed=!usable.has(t) || !usable.has(u) || (gap>0 && state.settings.clamp);
  let start=Math.max(t[along],u[along]), finish=Math.min(far(t),far(u));
  const blockers=[...seams.get(t)[down?'bottom':'right'],...seams.get(u)[down?'top':'left']];
  if (gap>0) for (const z of tiles) {
    if ((closed || usable.has(z)) && z[axis]>=end(t) && end(z)<=u[axis] &&
        z[along]<finish && far(z)>start) blockers.push([z[along],far(z)]);
  }
  blockers.sort((a,b)=>a[0]-b[0]);
  let width=0, center;
  for (const [lo,hi] of [...blockers,[finish,finish]]) {
    const stop=Math.min(lo,finish);
    if (stop-start>width) { width=stop-start; center=(start+stop)/2; }
    start=Math.max(start,hi);
    if (start>=finish) break;
  }
  if (!width) return;
  const a=box(t), b=box(u), mid=geometry[along]+geometry.k*center;
  const onEdge=box=>Math.max(box[along],Math.min(far(box),mid));
  const [x1,y1,x2,y2]=down ? [onEdge(a),end(a),onEdge(b),b.y] : [end(a),onEdge(a),b.x,onEdge(b)];
  const style=closed?'closed':gap?'gap':'';
  return {closed,line:'<line class="'+style+'" x1="'+x1+'" y1="'+y1+'" x2="'+x2+'" y2="'+y2+'"/>'};
}
function draw() {
  let screens='', links='';
  const host=hostId();
  const usable=new Set(host && deskReady(host) ? tiles.filter(t=>deskReady(t.device)) : []);
  const seams=new Map(tiles.map(t=>[t,nativeSeams(t)]));
  const connected=new Set(host ? [host] : []);
  const edges=[];
  tiles.forEach((t,i)=>{
    const a=box(t), d=deskDevice(t.device), title=tileName(t);
    const win=d?.os==='windows', local=t.device===state.local.id;
    const laptop=!win && (/macbook/i.test(name(d)) || (host && t.device!==host));
    const available=deskReady(t.device), role=deskRole(t.device);
    const detail=role+(local?' · 本机':'')+' · '+name(d)+' · '+title+' · '+t.screen.w+' × '+t.screen.h+(available?'':' · 未就绪');
    const tag=(local?'本机':role)+(available?'':' · 未就绪');
    const latency=ms(device(t.device));
    const classes = ['monitor',win?'win':'',laptop?'laptop':'',t.device===host?'grouped':'',canMove(t)?'editable':'',
      usable.has(t) && t.device!==host && t.device===state.active?'active':'',available?'':'unavailable',
      drag?.index===i?'drag':'',collide(t)?'invalid':''].join(' ');
    const style = 'left:'+px(a.x)+';top:'+px(a.y)+';width:'+px(a.w)+';height:'+px(a.h)+';--inset:'+px(Math.min(5,Math.min(a.w,a.h)*(laptop ? .035 : .055)));
    screens += '<button class="'+classes+'" data-tile="'+i+'" aria-pressed="'+(key(t)===selected)+'" style="'+style+'" title="'+esc(detail)+'"><span class="wallpaper"></span><span class="roleTag">'+tag+'</span><span class="name"><span>'+esc(title)+'</span>'+(t.rotation?'<b>'+t.rotation+'°</b>':latency&&a.w>98?'<em>· '+latency+'</em>':'')+'</span></button>';
    if (!host) return;
    for (const u of tiles.slice(i+1)) {
      const path=passage(t,u,usable,seams);
      if (!path) continue;
      if (!path.closed) edges.push([t.device,u.device]);
      links+=path.line;
    }
  });
  // All screens on a given computer are reachable through its own desktop.
  for (const id of connected) for (const [a,b] of edges) {
    if (id===a) connected.add(b);
    if (id===b) connected.add(a);
  }
  if (geometry) geometry.disconnected=host && usable.size===tiles.length && tiles.some(t=>!connected.has(t.device));
  $('#legend').hidden=!links;
  html('#links',links);
  html('#monitors',screens || '<div class="empty">未检测到可用屏幕</div>');
}
function inspect() {
  const t=tiles.find(a=>key(a)===selected);
  $('#geometry').hidden=!t;
  $('#screenName').textContent=t ? tileName(t):'暂无屏幕';
  $('#resolution').textContent=t ? deskRole(t.device)+(t.device===state.local.id?' · 本机':'')+' · '+
    t.screen.w+' × '+t.screen.h+' · '+(t.w<t.h?'竖屏':'横屏') : '';
  $('.screenIcon').classList.toggle('portrait',!!t&&t.w<t.h);
  if (!t) { $('#editHelp').textContent=''; return; }
  $$('[data-deg]').forEach(b=>{
    b.disabled=!canResize(t);
    b.setAttribute('aria-pressed',String(+b.dataset.deg===t.rotation));
  });
  for(const [id,val] of [['#posX',t.x],['#posY',t.y],['#scale',t.scale]]) {
    const el=$(id);
    el.disabled=id==='#scale' ? !canResize(t) : !canMove(t);
    if (el!==document.activeElement || drag) el.value=val;
  }
  scaleText(t.scale);
  const warning = collide(t) ? '屏幕重叠了，请移到空白处。' :
    !deskReady(t.device) ? '此设备尚未就绪，无法切换到这块屏幕。' :
    geometry?.disconnected ? '部分电脑没有切换路径，请在主机上对齐两台电脑的屏幕外缘。' : '';
  $('#editHelp').classList.toggle('warn',!!warning);
  $('#editHelp').textContent=warning || (canMove(t) ?
    '同机多屏切换由系统处理。拖动只调整电脑之间的切换位置，松开自动保存。按住 Shift 暂停吸附。' :
    hostId() ? '同机多屏切换由系统处理。跨机路径由主机设置，'+(state.settings.clamp?'仅相邻边缘可切换。':'可跨越屏幕间隙。') :
    '连接并收到主机布局后，可在这里查看所有屏幕和切换路径。');
}
function scaleText(v) {
  $('#percent').textContent=v+'%';
  $('#scale').style.setProperty('--amount',(v-25)/3.75+'%');
}

function snap(t) {
  // Keep the coordinate along the seam exact, including small height offsets.
  const near = 12/geometry.k;
  const candidates = [];
  for (const a of tiles) {
    if (key(a)===key(t)) continue;
    if (commonY(t,a)>0) for (const edge of [a.x-t.w,right(a)]) {
      if (Math.abs(t.x-edge)<near) candidates.push({...t,x:edge});
    }
    if (commonX(t,a)>0) for (const edge of [a.y-t.h,bottom(a)]) {
      if (Math.abs(t.y-edge)<near) candidates.push({...t,y:edge});
    }
  }
  const cost = a => (a.x-t.x)**2+(a.y-t.y)**2;
  return candidates.filter(c=>!collide(c)).sort((a,b)=>cost(a)-cost(b))[0] || t;
}
function save(t) {
  $('#scale').blur();
  if (!canMove(t)) return;
  if (collide(t)) {
    toast('屏幕不能重叠，请先留出足够空间');
    render();
    return;
  }
  const {x,y,scale,rotation}=t;
  action('place',{device:t.device,screen:t.screen.id,x,y,scale,rotation});
}
function resize(params) {
  const old=tiles.find(t=>key(t)===selected);
  if (!canResize(old)) return;
  const t={...old,...params};
  const turn=(t.rotation-t.screen.rotation)%180 !== 0;
  t.w=Math.max(1,Math.round((turn?t.screen.h:t.screen.w)*t.scale/100));
  t.h=Math.max(1,Math.round((turn?t.screen.w:t.screen.h)*t.scale/100));
  for (const a of tiles) {
    if(right(old)===a.x && commonY(old,a)>0) t.x=a.x-t.w;
    if(bottom(old)===a.y && commonX(old,a)>0) t.y=a.y-t.h;
  }
  save(t);
}
$('#scale').oninput=e=>{resizing=true;scaleText(e.target.value);};
$('#scale').onchange=e=>{resizing=false;resize({scale:+e.target.value});};
$('#scale').onblur=()=>{resizing=false;};
for (const [id,axis] of [['#posX','x'],['#posY','y']]) {
  $(id).onchange=e=>{
    const el=e.target, t=tiles.find(a=>key(a)===selected);
    if (!t) return;
    const val=el.valueAsNumber;
    if (!Number.isInteger(val) || !el.validity.valid) {el.value=t[axis];return;}
    el.blur();
    save({...t,[axis]:val});
  };
  $(id).onkeydown=e=>{if(e.key==='Enter') e.target.blur();};
}
const map=$('#map');
function cancelDrag() {
  if (!drag) return;
  const {id}=drag;
  drag=null;
  if (map.hasPointerCapture(id)) map.releasePointerCapture(id);
  render();
}
map.onpointerdown=e=>{
  const el=e.target.closest('[data-tile]');
  if (!el || e.button!==0 || drag || busy) return;
  const index=+el.dataset.tile, t=tiles[index];
  if (!t) return;
  // Commit a coordinate edit against the old selection before changing it.
  if (document.activeElement?.matches('.coords input')) document.activeElement.blur();
  selected=key(t);
  if (canMove(t) && !busy) {
    map.setPointerCapture(e.pointerId);
    drag={index,t,id:e.pointerId,x:e.clientX,y:e.clientY,layout:JSON.stringify(tiles),
      view:geometry,frame:map.getBoundingClientRect()};
    tiles=tiles.slice();
  }
  draw();inspect();
};
// On a full canvas the pointer would have to leave the window to move a
// display past the outermost edge. Zoom out near that edge, keeping the
// grabbed point under the pointer. Always calculate from the initial view.
function dragView(dx,dy) {
  const {t,index,view,frame,x,y}=drag;
  const others=tiles.filter((_,i)=>i!==index);
  function zoom(distance, room, travel) {
    if (distance<=0 || room<=0 || travel*view.k<=room) return view.k;
    const progress=Math.max(0,Math.min(1,1-(room-distance)/Math.min(60,room/2)));
    return view.k+(room/travel-view.k)*progress;
  }
  const k=Math.min(
    zoom(-dx,x-frame.left,right(t)-Math.min(...others.map(a=>a.x))),
    zoom( dx,frame.right-x,Math.max(...others.map(right))-t.x),
    zoom(-dy,y-frame.top,bottom(t)-Math.min(...others.map(a=>a.y))),
    zoom( dy,frame.bottom-y,Math.max(...others.map(bottom))-t.y)
  );
  const factor=1-k/view.k;
  return {k,x:view.x+(x-frame.left-view.x)*factor,y:view.y+(y-frame.top-view.y)*factor};
}
map.onpointermove=e=>{
  if (!drag || e.pointerId!==drag.id) return;
  const dx=e.clientX-drag.x, dy=e.clientY-drag.y;
  if (!drag.moved && Math.hypot(dx,dy)<3) return;
  drag.moved=true;
  geometry=dragView(dx,dy);
  const t={...drag.t,x:drag.t.x+Math.round(dx/geometry.k),y:drag.t.y+Math.round(dy/geometry.k)};
  tiles[drag.index]=e.shiftKey?t:snap(t);
  draw();inspect();
};
map.onpointerup=e=>{
  if (!drag || e.pointerId!==drag.id) return;
  const {index,moved,t}=drag;
  drag=null;
  if(moved && (t.x!==tiles[index].x || t.y!==tiles[index].y)) save(tiles[index]); else render();
};
map.onlostpointercapture=map.onpointercancel=e=>{if(e.pointerId===drag?.id) cancelDrag();};
window.addEventListener('blur',cancelDrag);
window.addEventListener('focus',()=>{
  if (state?.running && state.local.os==='darwin' && !state.ready && !busy &&
      !drag && !resizing && $('#confirm').hidden) action('recheck');
});
map.onclick=e=>{
  const el=e.target.closest('[data-tile]');
  if (el && e.detail===0) {selected=key(tiles[+el.dataset.tile]);draw();inspect();}
};
window.addEventListener('resize',()=>{if(state && page==='screens' && !drag) render();});

const symbol = id=>'<span class="symbol"><i>'+icon(id)+'</i></span>';
const button = (action,label,id='',cls='',extra='')=>'<button class="'+cls+'" data-action="'+action+'" data-id="'+esc(id)+'" '+extra+'>'+label+'</button>';
const empty = text=>'<div class="empty">'+text+'</div>';
// Keep this permission out of saved settings. Only a Windows receiver can
// enable sharing, and only for its currently connected Mac host.
function windowPeer() {
  if (!state.window || !state.running) return;
  if (state.role==='client' && state.local.os==='windows') return online().find(p=>p.os==='darwin');
  if (state.role==='host' && state.local.os==='darwin') return online().find(p=>p.os==='windows');
}
function sameWindowConsent(peer,w) {
  return windowConsent && peer && windowConsent.id===peer.id && windowConsent.grant===w.grant &&
    windowConsent.multi===w.multi && windowConsent.limit===w.limit;
}
// Drafts are local to this host and the explicitly chosen session. A status
// poll, another window closing or a failed save must not overwrite an edit.
const gameForm=$('#gameForm'), gameTarget=$('#gameTarget'), gameStart=$('#gameStart');
const gameFields={edge:$('#gameEdge'),fps:$('#gameFPS'),mbps:$('#gameMbps'),codec:$('#gameCodec')};
const gameDrafts=new Map();
let gamePeer='', gameSelection='', gameFollow=true;
function gameEnabled(w=state?.window) {
  return !!(state?.running && state.role==='host' && state.local.os==='darwin' &&
    windowPeer() && w?.allowed && w.game);
}
function gameWindows(w) {
  return w.active ? (w.sessions || []).filter(s=>s.id && s.game && windowModes.includes(s.mode)) : [];
}
function readGame() {
  return Object.fromEntries(Object.entries(gameFields).map(([key,input])=>[key,input.value]));
}
function renderGameForm(peer,w) {
  const enabled=gameEnabled(w);
  gameForm.hidden=!enabled;
  if (!enabled || gamePeer!==peer.id) {
    gameDrafts.clear();
    gameSelection='';
    gameFollow=true;
    gamePeer=enabled?peer.id:'';
    if (!enabled) return;
  }
  const sessions=gameWindows(w);
  for (const id of gameDrafts.keys()) {
    if (id && !sessions.some(s=>s.id===id)) gameDrafts.delete(id);
  }
  if (gameSelection && !sessions.some(s=>s.id===gameSelection)) gameSelection='';
  if (gameFollow && !gameDrafts.has('')) {
    gameSelection=sessions.find(s=>s.mode==='smooth')?.id || '';
    if (gameSelection) gameFollow=false;
  }
  const target=sessions.find(s=>s.id===gameSelection);
  html('#gameTarget','<option value="">新浮窗默认值</option>'+sessions.map((s,i)=>
    '<option dir="auto" value="'+esc(s.id)+'">'+(i+1)+' · '+esc(safe(s.title) || 'Windows 窗口')+'</option>').join(''));
  if (gameTarget.value!==gameSelection) gameTarget.value=gameSelection;
  const game=gameDrafts.get(gameSelection) || target?.game || w.game;
  for (const [key,input] of Object.entries(gameFields)) {
    if (input.value!==String(game[key])) input.value=game[key];
  }
  gameStart.setAttribute('aria-checked',String(!!w.gameStart));
  $('#gameApply').textContent=target?'应用到窗口':'保存默认值';
  $('#gameHelp').textContent=(target?'应用后切换到「游戏流畅」，并保存为新浮窗默认值。':
    '拖入游戏前可开启默认游戏模式。')+'原生最高 4096 × 2160。实际帧率取决于设备和网络。'+
    (w.gameKeys?'「游戏流畅」默认开启游戏按键。先点击画面，再按方向键或 WASD。⌥ + 右键可切换文字输入。':'游戏按键需要两端升级到 0.4.1。');
}
gameTarget.onchange=()=>{
  if (gameForm.hidden || !gameEnabled()) return;
  gameFollow=false;
  gameSelection=gameTarget.value;
  renderGameForm(windowPeer(),state.window);
};
gameForm.oninput=gameForm.onchange=e=>{
  if (!gameForm.hidden && Object.values(gameFields).includes(e.target)) gameDrafts.set(gameSelection,readGame());
};
gameStart.onclick=async()=>{
  if (busy || gameForm.hidden || !gameEnabled() || !$('#confirm').hidden) return;
  // Toggling the default mode alone never applies a draft or changes an open window.
  await action('window-game',{game:state.window.game,value:!state.window.gameStart});
};
gameForm.onsubmit=async e=>{
  e.preventDefault();
  if (busy || gameForm.hidden || !gameEnabled() || !$('#confirm').hidden) return;
  const id=gameSelection;
  if (id!==gameTarget.value || (id && !gameWindows(state.window).some(s=>s.id===id))) return;
  const v=readGame();
  // If a target disappeared just before the click, a clean default form
  // must not turn the old Apply into a write to the user's preferences.
  if (!id && Object.keys(v).every(key=>v[key]===String(state.window.game[key]))) return;
  const game={edge:Number(v.edge),fps:Number(v.fps),mbps:Number(v.mbps),codec:v.codec};
  if (!Number.isInteger(game.mbps) || game.mbps<10 || game.mbps>150) {
    gameFields.mbps.focus();
    return toast('请输入 10 到 150 之间的整数码率（Mbps）');
  }
  if (!v.edge || ![0,1280,1920,2560,3840].includes(game.edge) ||
      ![30,60,90,120].includes(game.fps) || !['auto','h264','hevc'].includes(game.codec)) return;
  const draft=gameDrafts.get(id);
  const params={game,value:!!state.window.gameStart};
  if (id) params.id=id;
  if (await action('window-game',params)) {
    if (gameDrafts.get(id)===draft) gameDrafts.delete(id);
    toast(id?'已应用游戏串流设置并保存默认值':'已保存游戏串流默认值');
  }
};
function renderStreamStats(row,session) {
  if (!row) return;
  const s=session.stats;
  row.hidden=session.mode!=='smooth' || !s;
  if (row.hidden) return;
  const hw=s.codec==='h264' || s.codec==='hevc';
  const engine=row.querySelector('.engine');
  const codec=hw?(s.codec==='h264'?'H.264':'HEVC'):(s.codec==='jpeg'?'JPEG':s.codec==='png'?'PNG':'');
  engine.textContent=codec ? codec+(hw?(s.decodeUs>0?' 硬编解码':' 硬编'):' 兼容模式') : '正在协商串流';
  engine.classList.toggle('good',hw && s.decodeUs>0);
  const positive=v=>Number.isFinite(v) && v>0;
  const detail=[safe(s.capture),safe(s.transport)];
  if (positive(s.width) && positive(s.height)) detail.push(s.width+' × '+s.height);
  if (positive(s.mbps)) detail.push(s.mbps.toFixed(1)+' Mbps');
  row.querySelector('.streamInfo').textContent=detail.filter(Boolean).join(' · ');
  row.querySelector('.streamTime').textContent=[['编码',s.encodeUs],['解码',s.decodeUs],['往返',s.rttUs]]
    .filter(([,us])=>positive(us)).map(([label,us])=>label+' '+(us/1000).toFixed(1)+' ms').join(' · ');
  const reason=row.querySelector('.warn');
  reason.hidden=!s.fallback;
  reason.textContent=safe(s.fallback);
}
const windowModes = ['auto','smooth','sharp'];
$('#windowSessions').onchange=e=>{
  const select=e.target;
  if (!select.matches('select.windowMode') || state?.role!=='host' || !windowPeer() || !state.window.active) return;
  const id=select.dataset.id, mode=select.value;
  const session=id && state.window.sessions?.find(s=>s.id===id);
  if (!windowModes.includes(session?.mode) || mode===session.mode) return;
  if (busy || !windowModes.includes(mode)) {
    select.value=session.mode;
    return;
  }
  if (mode==='smooth' && session.game && gameEnabled() && !gameDrafts.has(gameSelection)) {
    gameSelection=id;
    gameFollow=false;
  }
  action('window-mode',{id,mode});
};
function renderWindowSharing() {
  const peer=windowPeer(), w=state.window;
  const source=state.role==='client';
  const canAllow=source && peer && state.ready && peer.ready!==false && w.supported;
  if (windowConsent && (!canAllow || !sameWindowConsent(peer,w) || w.allowed)) {
    $('#confirm').hidden=true;
    windowConsent=undefined;
  }
  const hint=$('#windowHint'), card=$('#windowCard'), toggle=$('#windowAllow');
  renderGameForm(peer,w);
  if (!peer && card.hidden) return;
  hint.hidden=card.hidden=!peer;
  const multi=!!(peer && w.supported && w.multi);
  const sessions=peer && w.active && Array.isArray(w.sessions) && (multi || w.sessions.length>1) ? w.sessions : [];
  const limit=multi && Number.isInteger(w.limit) && w.limit>0 ? w.limit : 0;
  const count=sessions.length;
  const full=limit>0 && count>=limit;
  const usage=count+(limit?' / '+limit:'');
  $('#windowCount').hidden=!multi;
  $('#windowCount').textContent=multi ? '已共享 '+usage : '';
  $('#windowCount').classList.toggle('good',!!count);
  const title=peer && w.active && !count ? safe(w.title) || 'Windows 窗口' : '';
  const notice=peer ? safe(w.notice) : '';
  $('#windowTitle').textContent=$('#windowTitle').title=title;
  $('#windowNotice').textContent=notice;
  $('#windowNotice').hidden=!notice;
  $('#windowSession').hidden=!title;
  $('#stopAllWindows').hidden=count<2;
  $('#windowSessions').hidden=!count;
  // Keep changing FPS and selected values out of the markup cache. Polls
  // must not recreate a native select while the user has its menu open.
  const gaming=gameEnabled(w);
  html('#windowSessions',sessions.map(({id,title,mode,game},index)=>{
    const label=esc(safe(title) || 'Windows 窗口');
    const name='第 '+(index+1)+' 个窗口「'+label+'」';
    const quality=!source && windowModes.includes(mode) ?
      '<span class="windowFPS"></span><select class="windowMode" data-id="'+esc(id)+'" aria-label="'+name+'的画面模式" aria-describedby="'+(gaming?'gameHelp':'windowModeHelp')+'">'+
      '<option value="auto" title="画面快速变化时前台目标 60 FPS，后台最高 6 FPS">自动</option>'+
      '<option value="smooth" title="'+(gaming && game?'按游戏串流设置尝试硬件编解码':'前台目标 60 FPS，后台最高 30 FPS')+'">游戏流畅</option>'+
      '<option value="sharp" title="前台最高 30 FPS，后台最高 6 FPS">清晰</option></select>' : '';
    const raise=source?'':button('window-raise','显示',id,'ghost','aria-label="显示'+name+'"');
    const stop=button('window-stop','停止共享',id,'','aria-label="停止共享'+name+'"');
    const stats=gaming && game ? '<div class="streamStats" hidden><span class="engine"></span><span class="streamInfo"></span><span class="streamTime"></span><span class="warn" hidden></span></div>' : '';
    return '<div class="row'+(stats?' streamRow':'')+'" role="listitem"><i>'+icon('window')+'</i><div class="grow"><strong dir="auto" title="'+label+'">'+label+'</strong></div>'+quality+raise+stop+stats+'</div>';
  }).join(''));
  const modes=$$('#windowSessions .windowMode');
  $('#windowModeHelp').hidden=gaming || !modes.length;
  modes.forEach(select=>{
    const session=sessions.find(s=>s.id===select.dataset.id);
    if (!session) return;
    if (select.value!==session.mode) select.value=session.mode;
    const fps=Number.isFinite(session.fps) && session.fps>=0 ? Math.round(session.fps) : '—';
    select.previousElementSibling.textContent='接收 '+fps+' FPS';
    renderStreamStats(select.parentElement.querySelector('.streamStats'),session);
  });
  toggle.hidden=!peer || !source || !w.supported;
  toggle.disabled=!canAllow && !w?.allowed;
  toggle.setAttribute('aria-checked', String(!!peer && source && !!w.allowed));
  if (!peer) return;
  const summary=!w.supported ? '请将 Windows 和 Mac 上的 OmniKVM 都更新到 0.3.0 或更高版本。' :
    source && multi && (canAllow || w.allowed) ? '本次授权允许 Mac 查看和操作选中的窗口，即使它被其他窗口遮挡。部分游戏需要保持在前台。断开后授权失效。' :
    w.active && multi ? (source ? '窗口切到后台后仍会共享。关闭原窗口时，对应的 Mac 浮窗也会关闭。' :
      '点击浮窗切换控制。鼠标移到左上角可单独关闭浮窗。关闭 Windows 原窗口时，浮窗也会关闭。') :
    w.active ? (source ? '请让原窗口保持在 Windows 前台。停止浮窗不会关闭原窗口。' :
      '拖动窗口顶部移动，⌥ + 右键查看选项，⌘0 恢复原始大小，⌘W 关闭浮窗。') :
    source && !canAllow && !w.allowed ? '请等两台电脑的键鼠都就绪后再开启浮窗。' :
    !w.allowed && !source ? '请在 Windows 从控的「设备」页开启「允许窗口拖到 Mac」。' :
    multi ? '可逐个拖入多个窗口，在 Mac 上点击浮窗切换控制。断开连接后授权自动失效。' :
    '仅共享 Windows 前台的普通窗口。原窗口保持打开，断开连接后授权自动失效。';
  const more=multi && w.active ? (full ? '已达上限，请先停止共享一个窗口。' :
    '在 Windows 上指向另一个前台窗口，按 Ctrl + Option + W 即可添加。') : '';
  $('#windowSummary').textContent=summary+(gaming?'被遮挡的窗口仍可尝试操作，部分游戏需保持在 Windows 前台。':'')+more;
  $('#windowHelp').hidden=!w.supported || !!w.active;
  hint.className='ghost'+(notice?' warn':w.active || w.allowed?' good':'');
  $('#windowHint span').textContent=notice?'浮窗提示':w.active?'浮窗共享中'+(multi?' · '+usage:''):!w.supported?'浮窗需升级':
    w.allowed?'浮窗 · Ctrl + Option + W':'设置 Windows 浮窗';
  hint.title=notice || (w.allowed && !w.active ? $('#windowHelp').textContent : summary);
}
function toggleWindowSharing() {
  const peer=windowPeer(), w=state.window;
  if (!peer || state.role!=='client' || !w.supported) return;
  if (w.allowed) return action('window-allow',{value:false});
  const {grant,multi,limit}=w;
  const scope=multi ? '已配对的 Mac「'+name(peer)+'」可选择和操作这台电脑的前台窗口。只共享选中的窗口，不共享整个桌面。窗口切到后台或被遮挡时，Mac 仍可查看和操作。点击浮窗可切换控制。游戏按键支持长按和组合操作，部分游戏需要保持在前台。' :
    '已配对的 Mac「'+name(peer)+'」将能选择、查看和操作这台电脑的前台窗口。';
  ask(multi?'允许多个窗口拖到 Mac？':'允许窗口拖到 Mac？',scope+'仅本次连接有效，断开后自动关闭。','允许本次连接',()=>{
    if (sameWindowConsent(windowPeer(),state.window) && state.window.supported && !state.window.allowed)
      action('window-allow',{value:true,id:peer.id,code:grant});
  });
  windowConsent={id:peer.id,grant,multi,limit};
}
// The updater is local to this computer and available before choosing a role.
// Keep one set of controls so polling cannot replace a focused button.
function renderUpdate() {
  const u=state.update, row=$('#updateRow'), badge=$('#updateBadge');
  badge.hidden=true;
  row.hidden=!u?.current;
  if (row.hidden) return;
  const parent=$(state.running?'#localCard':'#welcomeUpdate');
  if (row.parentElement!==parent) parent.append(row);
  const phase=u.phase, latest=safe(u.latest), auto=!!u.auto;
  const progress=Math.max(0,Math.min(100,Math.round(Number(u.progress)||0)));
  const downloading=phase==='downloading', installing=phase==='installing';
  const cancel=downloading || phase==='waiting';
  const retry=phase==='error' && latest && latest!==u.current;
  const install=phase==='available' || !!retry;
  const warn=phase==='error' || phase==='waiting';
  const message={
    idle:auto?'从 GitHub 自动下载新版，空闲时安装并重启 OmniKVM。':'可手动从 GitHub 检查更新。',
    checking:'正在从 GitHub 检查更新…',
    current:'已是最新版本。',
    available:'发现新版本 '+latest+'，下载后会在空闲时安装并重启 OmniKVM。',
    downloading:'正在下载 '+latest+' · '+progress+'%，完成后将在空闲时安装并重启。',
    waiting:safe(u.message) || '下载完成，等待本机空闲时安装并重启。',
    installing:'正在安装 '+latest+'。'+(state.local.os==='darwin'
      ? '若系统要求授权，请在本机确认。更新后可能需要重新授予控制权限。'
      : '将更新当前目录中的程序并重启 OmniKVM。'),
    error:safe(u.message) || '更新失败，请稍后重试。'
  }[phase];
  const status=$('#updateStatus'), check=$('#updateCheck'), button=$('#updateInstall');
  $('#updateVersion').textContent='当前版本 '+safe(u.current)+(warn && latest && latest!==u.current?' → '+latest:'');
  if (status.textContent!==message) status.textContent=message || '';
  status.className=warn?'warn':phase==='available'?'good':'';
  if (warn || phase==='available') {
    badge.hidden=false;
    badge.className='dot '+status.className;
    badge.title=phase==='error'?'更新失败':warn?'等待安装更新':'发现新版本';
    badge.setAttribute('aria-label',badge.title);
  }
  $('#updateProgress').hidden=!downloading;
  if (downloading) $('#updateProgress').value=progress;
  $('#updateAuto').setAttribute('aria-checked',String(auto));
  $('#updateAuto').disabled=installing;
  $('#updateCancel').hidden=!cancel;
  button.hidden=!install;
  button.textContent=retry?'重试安装':'下载并安装';
  check.hidden=cancel || install;
  check.disabled=phase==='checking' || installing;
  check.textContent=installing?'安装中…':phase==='checking'?'检查中…':phase==='error'?'重新检查':'检查更新';
}
function renderDevices(issue) {
  const {role,local}=state;
  const host=role==='host';
  html('#service',button('stop','停止共享 / 切换角色'));
  html('#local',symbol(host?'keyboard':'display')+'<div class="grow"><strong>'+esc(name(local))+' · 本机</strong><small>'+os(local)+' · '+(local.screens?.length || 0)+' 块屏幕 · '+(state.ips.map(esc).join(' / ') || '未找到局域网地址')+'</small></div>'+
    (issue?'':'<span class="good">键鼠已就绪</span>')+'<span class="badge">'+(host?'主机':'从控')+'</span>');
  $('#permissions').hidden=!issue;
  if (!issue) html('#permissions','');
  else {
    const help = issue.access ?
      '<small>若开关已打开，按 ⌘Q 完全退出后重开。仍未生效时，在「设备控制和数据访问」或「辅助功能」中移除旧的 OmniKVM，再添加访达中选中的当前应用。</small>' : '';
    const controls = issue.access ?
      button('access','请求控制权限','','primary')+button('reveal','在访达中显示应用') : '';
    html('#permissions','<div><strong>'+issue.title+'</strong><span>'+issue.detail+'</span>'+help+'</div>'+
      '<div class="actions">'+controls+button('recheck','重新检测')+'</div>');
  }
  $('#notice').hidden=!state.notice;
  $('#notice').textContent=state.notice || '';
  $('#peerTitle').textContent=host?'从控设备':'局域网主机';
  html('#scanStatus',hasPair() && !online().length ? '<span class="good"><b class="dot"></b>'+reconnectLabel()+'</span>' :
    state.scan===false ? '<span class="warn">自动发现不可用</span>' : '<span class="good"><b class="dot"></b>自动扫描中</span>');
  const records=state.peers.map(p=>{
    let actions='', hint='', status='';
    if(p.status==='online'){
      const paused=!!issue || p.ready===false;
      status='<span class="badge '+(paused?'warn':'good')+'">'+(paused?'网络已连接 · 键鼠暂停':'已连接')+(ms(p)?' · '+ms(p):'')+'</span>';
      actions=button('forget','取消配对',p.id);
      if(issue) hint='本机键鼠未就绪，配对仍有效。';
      else if(p.ready===false) hint='对方键鼠未就绪，请在该电脑的「设备」页查看原因。';
    } else if(p.status==='pending'){
      status='<span class="code">'+esc(p.code)+'</span>';
      actions=(p.approved?'<span class="good">等待对方确认</span>':button('approve','两边一致，确认',p.id,'primary','data-code="'+esc(p.code)+'"'))+button('forget','拒绝',p.id);
      hint='请核对两台电脑上的 8 位配对码';
    } else if(p.status==='nearby') actions=host?'<small>等待对方发起</small>':button('connect','请求配对',p.id,'primary','data-address="'+esc(p.address)+'"');
    else {
      const label=p.paired ? (host?'等待重连':'自动重连中') : (p.status==='connecting'?'正在连接':'离线');
      status='<span class="badge">'+label+'</span>';
      actions=button('forget',p.paired?'取消配对':'取消',p.id);
    }
    return '<div class="row">'+symbol(p.os==='windows'?'display':'laptop')+'<div class="grow"><strong>'+esc(name(p))+'</strong><small>'+os(p)+' · '+esc(p.address)+'</small>'+(hint?'<small class="warn">'+hint+'</small>':'')+'</div>'+status+actions+'</div>';
  }).join('');
  const help = state.scan===false
    ? (host?'在从控上输入上方的主机地址。':'在下方输入主机地址。')
    : (host?'在另一台电脑选择「从控」，再向这台主机请求配对。':'正在查找主机，请确认另一台电脑已选择「主机」。');
  html('#peers',records || empty(help));
  $('#manual').hidden=host || online().length>0;
  $('#howTo').textContent=(hasPair() ? '再次打开会自动连接。选择「停止共享」可暂停自动连接。' : '两台电脑的 8 位配对码一致时，请分别确认。')+
    (host?'按 '+emergency()+' 可强制返回主机。':'请只与可信任的主机配对。');
}
$('#manual').onsubmit=e=>{e.preventDefault();action('connect',{address:$('#address').value.trim()});};

function renderClipboard() {
  $('#clipState').textContent=!state.settings.clip?'已关闭，不会读写共享文本。':state.clipInfo || '等待复制新的纯文本。';
  html('#clipPeers',online().map(p=>'<div class="row">'+symbol('display')+'<div class="grow"><strong>'+esc(name(p))+'</strong><small>'+os(p)+' · '+esc(p.address)+'</small></div><span class="badge '+(p.clip?'good':'')+'">'+(p.clip?'对方已开启同步':'对方未开启同步')+'</span></div>').join('')||empty('暂无已连接设备'));
}

function bytes(size) {
  let v=size, i=0;
  while(v>=1024 && i<4){v/=1024;i++;}
  return (i ? v.toFixed(1):v)+' '+['B','KiB','MiB','GiB','TiB'][i];
}
const fileInput=$('#fileInput'), recipient=$('#recipient'), drop=$('#drop');
const receiveDir=$('#receiveDir');
const filePeerName = p => name(p) + (p.via ? ' · 经主机转发' : '');
let sending=false;
const queue=[];
function copyFolder() {
  const path=state.receiveDir;
  if (!path) return;
  async function copy() {
    if (state.receiveDir!==path || !state.running || page!=='files') return;
    try {
      await navigator.clipboard.writeText(path);
      toast('已复制接收目录路径');
    } catch {
      if (state.receiveDir!==path || !state.running || page!=='files') return;
      receiveDir.focus();
      receiveDir.select();
      toast('已选中路径，请按 '+(state.local.os==='windows'?'Ctrl + C':'⌘C')+' 复制');
    }
  }
  if (state.settings.clip)
    return ask('复制接收目录路径？','剪贴板同步已开启，路径中的本机用户名可能会同步到其他设备。','复制路径',copy);
  return copy();
}
function renderFiles() {
  const path=state.receiveDir || '';
  $('#receiveLocation').hidden=!path;
  // Preserve manual selections across status polls.
  if (receiveDir.value!==path) receiveDir.value=receiveDir.title=path;
  const peers=state.filePeers;
  const target=recipient.value;
  html('#recipient',peers.map(p=>'<option value="'+esc(p.id)+'">'+esc(filePeerName(p))+'</option>').join('')||'<option value="">暂无已连接设备</option>');
  if (peers.some(p=>p.id===target)) recipient.value=target;
  recipient.disabled=!peers.length;
  $('#pick').disabled=!peers.length;
  $('#fileHelp').textContent=peers.length?'可以一次选择多个文件，将按顺序发送':'请先在「设备」中完成配对';
  html('#transfers',state.transfers.map(t=>{
    const incoming=t.direction==='receive', pending=t.status==='pending', ongoing=t.status==='transferring';
    const label={pending:incoming?'等待确认':'等待对方接收',transferring:bytes(t.done)+' / '+bytes(t.size),done:'已完成',cancelled:'已取消',failed:'传输失败'}[t.status];
    const d=peers.find(p=>p.id===t.peer);
    const peer=d?filePeerName(d):incoming && state.role==='client' && (pending || ongoing) && !device(t.peer)?'经主机转发的设备':'已断开的设备';
    const info=(incoming?'来自 ':'发送至 ')+esc(peer)+' · '+bytes(t.size)+' · '+label;
    const buttons=(incoming&&pending?button('accept','接收',t.id,'primary'):'')+(pending||ongoing?button('cancel',incoming&&pending?'拒绝':'取消',t.id):'');
    return '<div class="row">'+symbol(incoming?'download':'upload')+'<div class="grow"><strong title="'+esc(t.name)+'">'+esc(safe(t.name))+'</strong><small>'+info+'</small>'+(t.error?'<small class="warn">'+esc(t.error)+'</small>':'')+(ongoing?'<progress max="'+Math.max(1,t.size)+'" value="'+Number(t.done)+'"></progress>':'')+'</div>'+buttons+'</div>';
  }).join('')||empty('暂无传输记录'));
}
function queueStatus() {
  $('#queue').hidden=!queue.length;
  html('#queue','<small>另有 '+queue.length+' 个文件排队等待发送　<button class="ghost" id="clearQueue">清空排队文件</button></small>');
}
async function sendFiles(files) {
  if (!recipient.value) return toast('请先选择已连接设备');
  for (const file of files) {
    if (file.size > 100*1024**3) {toast('单个文件不能超过 100 GiB');continue;}
    queue.push({file,peer:recipient.value});
  }
  queueStatus();
  if(sending) return;
  sending=true;
  while(queue.length) {
    const {file,peer}=queue.shift();
    queueStatus();
    if (!state.filePeers.some(p=>p.id===peer)) {toast('接收设备已断开，已跳过对应文件');continue;}
    const query=new URLSearchParams({peer,name:file.name,size:String(file.size)});
    try { await api('send?'+query,{method:'POST',body:file,headers:{'Content-Type':'application/octet-stream'}}); }
    catch(e) { toast(file.name+' · '+e.message); }
    await refresh();
  }
  sending=false;
}
$('#pick').onclick=()=>fileInput.click();
fileInput.onchange=()=>{sendFiles(Array.from(fileInput.files));fileInput.value='';};
window.ondragover=e=>e.preventDefault();
window.ondrop=e=>e.preventDefault();
drop.ondragover=e=>{e.preventDefault();drop.classList.add('over');};
drop.ondragleave=e=>{if(!drop.contains(e.relatedTarget))drop.classList.remove('over');};
drop.ondrop=e=>{
  e.preventDefault();
  drop.classList.remove('over');
  if (Array.from(e.dataTransfer.items || []).some(i=>i.webkitGetAsEntry?.()?.isDirectory)) return toast('请将文件夹压缩为单个文件后再发送');
  sendFiles(Array.from(e.dataTransfer.files));
};

document.addEventListener('click',async e=>{
  const b=e.target.closest('button');
  if (!b || b.disabled || !$('#confirm').hidden) return;
  const {page:to,start,setting,action:verb,id,address,code,deg}=b.dataset;
  if (b.closest('#updateRow')) {
    if (!state?.update || b.hidden || $('#updateRow').hidden) return;
    if (verb==='update-auto') return action(verb,{value:!state.update.auto});
    return action(verb);
  }
  if (start) {
    if (busy || state?.running) return;
    $$('#roles button').forEach(el => el.disabled=true);
    $('#startStatus').textContent = '正在启动…';
    try { await action('start',{role:start}); }
    finally { $$('#roles button').forEach(el => el.disabled=false); }
    return;
  }
  if (!state?.running) return;
  if (to) {
    show(to);
    if (b.id==='windowHint') $('#windowCard').scrollIntoView?.({block:'nearest'});
    scheduleRefresh();
    return;
  }
  if (verb==='window-allow') return toggleWindowSharing();
  if (verb==='window-stop-all' && !b.hidden) return action('window-stop');
  if (verb==='window-stop' || verb==='window-raise') {
    if (verb==='window-raise' && (state.role!=='host' || state.local.os!=='darwin')) return;
    if (verb==='window-stop' && b.id==='stopWindows' && !$('#windowSession').hidden) return action('window-stop');
    // A missing or expired row ID must never turn into a stop-all request.
    if (id && state.window?.sessions?.some(s=>s.id===id)) return action(verb,{id});
    return;
  }
  if (verb==='copy-folder') return copyFolder();
  if (verb==='folder') {
    if (await action('folder')) toast('已请求打开接收目录');
    return;
  }
  if (b.id==='clearQueue') {queue.length=0;queueStatus();return;}
  if (setting) return action('setting',{key:setting,value:!state.settings[setting]});
  if (verb==='recheck') {
    if (await action('recheck')) toast(inputIssue()?.title || '本机键鼠已就绪');
    return;
  }
  if (deg!==undefined) return resize({rotation:+deg});
  if (verb==='reset') {
    return ask('恢复默认布局？','将清除自定义屏幕位置、方向与缩放。','恢复默认',()=>action('reset'));
  }
  if (verb==='forget' && (device(id)?.paired || !['pending','connecting'].includes(device(id)?.status)))
    return ask('与「'+name(device(id))+'」取消配对？','将断开连接。下次连接时需要重新核对配对码。','取消配对',()=>action('forget',{id}));
  if (verb==='stop' && (sending || state.transfers.some(t=>['pending','transferring'].includes(t.status))))
    return ask('停止共享？','未完成的文件传输将中断。','停止共享',()=>{queue.length=0;queueStatus();action('stop');});
  if (verb) action(verb,{id,address,code});
});
document.addEventListener('keydown',e=>{
  if (!$('#confirm').hidden && e.key==='Tab') {
    e.preventDefault();
    (document.activeElement===$('#dismiss')?$('#confirmBtn'):$('#dismiss')).focus();
  }
  if (e.key==='Escape') {
    $('#confirm').hidden=true;
    cancelDrag();
  }
});
refresh();
