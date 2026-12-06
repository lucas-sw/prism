const GC={session:'#43c6ff',telemetry:'#a78bfa',order:'#ffb347',remote_cmd:'#ff6bd6'};
function devColor(id){let h=0;for(let i=0;i<id.length;i++)h=(h*31+id.charCodeAt(i))>>>0;return 'hsl('+(h%360)+',85%,66%)'}
const NAMES={};const META={};
// tms 解析 RFC3339（含纳秒）为带亚毫秒精度的 epoch 毫秒。
function tms(iso){
 const base=Date.parse(iso);
 const m=/\.(\d{1,9})/.exec(iso);
 if(!m) return base;
 const frac=Number('0.'+m[1])*1000;
 return base + (frac - Math.floor(frac));
}
function fmtMs(ms){
 const d=new Date(Math.floor(ms));
 return d.toTimeString().slice(0,8)+'.'+String(Math.floor(ms)%1000).padStart(3,'0');
}
function jsonHtml(p){
 if(!p) return '<span class="dim">—</span>';
 const esc0=esc(p);
 return esc0.replace(/"([^"]+)":/g,'<span class="k">"$1"</span>:').replace(/:\s*"([^"]*)"/g,': <span class="s">"$1"</span>');
}
// 流向显示：本端用服务名，对端用角色名（客户端无法得知服务端名字）。
let SELF_NAME = '', SELF_ROLE = 'server';
function dirLabel(dir){
 const up = (SELF_ROLE === 'client' && dir === 'out') || (SELF_ROLE === 'server' && dir === 'in');
 const self = SELF_NAME || SELF_ROLE;
 const peer = SELF_ROLE === 'client' ? 'server' : 'client';
 return up ? (peer + ' → ' + self) : (self + ' → ' + peer);
}
function hex2(c){return '0x'+c.toString(16).toUpperCase().padStart(2,'0')}
function cmdPair(req,resp){
 const meta=META[req.cmd]||{};
 const col=kindOf(req.cmd)[1];
 if(meta.no_reply) return '<span class="cmdp" style="color:'+col+'">'+hex2(req.cmd)+' ➔</span>';
 if(resp) return '<span class="cmdp" style="color:'+col+'">'+hex2(req.cmd)+' ⇄ '+hex2(resp.cmd)+'</span>';
 return '<span class="cmdp" style="color:'+col+'">'+hex2(req.cmd)+' ⇢ ?</span>';
}
function kindOf(cmd){
 const m=META[cmd]; if(!m) return ['⇄','#43c6ff',false,'req'];
 if(m.periodic_ms>0) return ['∿','#ff6bd6',true,'beat'];
 if(m.is_reply) return ['⇄','#5ce27b',false,'reply'];
 if(m.no_reply) return ['➡','#ffb347',false,'oneway'];
 return ['⇄','#43c6ff',false,'req'];
}
function esc(s){return String(s==null?'':s).replace(/[&<>]/g,function(c){return {'&':'&amp;','<':'&lt;','>':'&gt;'}[c]})}
/* ---------- PULSE ---------- */
const cv=document.getElementById('ecg'),cx=cv.getContext('2d');
let W=0,H=0,samples=[],beatPhase=-1,lastBeats=-1;
let beatTimes=[],sweepX=0,periodMs=5000;
function fit(){const r=devicePixelRatio||1;W=cv.width=Math.max(1,cv.clientWidth*r);H=cv.height=Math.max(1,cv.clientHeight*r);samples=new Array(Math.ceil(W/3)).fill(0)}
addEventListener('resize',fit);fit();
function ecg(p){
 if(p>0.30&&p<0.345)return -0.18;
 if(p>=0.345&&p<0.375)return 1.0;
 if(p>=0.375&&p<0.415)return -0.38;
 if(p>0.55&&p<0.63)return 0.20;
 if(p>0.70&&p<0.78)return -0.08;
 return 0;
}
function draw(){
 requestAnimationFrame(draw);
 let v;
 if(beatPhase>=0){v=ecg(beatPhase);beatPhase+=0.028;if(beatPhase>1)beatPhase=-1}
 else{v=(Math.random()-0.5)*0.03+0.018*Math.sin(Date.now()/420)}
 samples.push(v);if(samples.length>Math.ceil(W/3))samples.shift();
 sweepX=(sweepX+2*devicePixelRatio)%W;
 cx.clearRect(0,0,W,H);
 const mid=H*0.55, amp=H*0.38;
 // grid
 cx.strokeStyle='rgba(67,198,255,.06)';cx.lineWidth=1;
 for(let x=0;x<W;x+=40){cx.beginPath();cx.moveTo(x,0);cx.lineTo(x,H);cx.stroke()}
 for(let y=0;y<H;y+=30){cx.beginPath();cx.moveTo(0,y);cx.lineTo(W,y);cx.stroke()}
 // beat ticks：按时间衰减，跨整个周期常亮
 const now=Date.now();
 for(let i=beatTimes.length-1;i>=0;i--){
  const age=(now-beatTimes[i])/periodMs;
  if(age>1){beatTimes.splice(i,1);continue}
  const bx=W*(1-age), a=0.35*(1-age);
  cx.strokeStyle='rgba(255,107,214,'+a.toFixed(3)+')';
  cx.setLineDash([4*devicePixelRatio,5*devicePixelRatio]);
  cx.lineWidth=1*devicePixelRatio;
  cx.beginPath();cx.moveTo(bx,0);cx.lineTo(bx,H);cx.stroke();
  cx.setLineDash([]);
 }
 // sweep
 const sg=cx.createLinearGradient(sweepX-60*devicePixelRatio,0,sweepX+10*devicePixelRatio,0);
 sg.addColorStop(0,'rgba(67,198,255,0)');sg.addColorStop(1,'rgba(67,198,255,.10)');
 cx.fillStyle=sg;cx.fillRect(sweepX-60*devicePixelRatio,0,70*devicePixelRatio,H);
 // trace
 const g=cx.createLinearGradient(0,0,W,0);
 g.addColorStop(0,'#43c6ff');g.addColorStop(.55,'#7a6bff');g.addColorStop(1,'#ff6bd6');
 cx.strokeStyle=g;cx.lineWidth=2*devicePixelRatio;cx.shadowBlur=14;cx.shadowColor='#43c6ff';
 cx.beginPath();
 for(let i=0;i<samples.length;i++){
  const x=i*3,y=mid-samples[i]*amp;
  if(i===0)cx.moveTo(x,y);else cx.lineTo(x,y);
 }
 cx.stroke();cx.shadowBlur=0;
 // head glow
 const hx=(samples.length-1)*3, hy=mid-samples[samples.length-1]*amp;
 cx.beginPath();cx.arc(hx,hy,3*devicePixelRatio,0,Math.PI*2);
 cx.fillStyle='#ffffff';cx.shadowBlur=16;cx.shadowColor='#ff6bd6';cx.fill();cx.shadowBlur=0;
}
draw();
/* ---------- state ---------- */
let LAST=null;
function kindOfCmd(cmd){const m=META[cmd];if(!m)return 'req';if(m.periodic_ms>0)return 'beat';if(m.is_reply)return 'reply';if(m.no_reply)return 'oneway';return 'req';}
function pairEvents(evs){
 const reqs=evs.filter(function(e){return !(META[e.cmd]||{}).is_reply});
 const reps=evs.filter(function(e){return (META[e.cmd]||{}).is_reply});
 const usedReq=new Set();
 const items=[];
 reps.forEach(function(r){
  const ro=(META[r.cmd]||{}).reply_of;
  let best=null,bestDt=Infinity;
  reqs.forEach(function(q){
   if(q.cmd!==ro || q.seq!==r.seq) return;
   if(q.client_id && r.client_id && q.client_id!==r.client_id) return;
   if(usedReq.has(q)) return;
   const dt=Math.abs(tms(r.at)-tms(q.at));
   if(dt>5000 || dt>=bestDt) return;
   best=q;bestDt=dt;
  });
  // 只渲染「请求」行；找不到请求的孤立应答直接丢弃，
  // 保证一次交互永远只有一行。
  if(best){usedReq.add(best);items.push({req:best,resp:r,at:tms(best.at)||0});}
 });
 reqs.forEach(function(q){
  if(!usedReq.has(q)) items.push({req:q,resp:null,at:tms(q.at)||0});
 });
 return items;
}
function renderFrames(){
 if(!LAST) return;
 const dev=document.getElementById('fdev').value;
 const kind=document.getElementById('fkind').value;
 const dir=document.getElementById('fdir').value;
 const sort=document.getElementById('fsort').value;
 let evs=(LAST.events||[]).filter(function(e){
  if(dev && e.client_id!==dev) return false;
  if(kind && kindOfCmd(e.cmd)!==kind) return false;
  if(dir && e.dir!==dir) return false;
  return true;
 });
 let items=pairEvents(evs);
 items.sort(function(a,b){
  if(sort==='dur_desc') return b.req.dur_ms-a.req.dur_ms;
  if(sort==='cmd_asc') return a.req.cmd-b.req.cmd;
  return 0; // natural：保持事件到达顺序（新→旧）
 });
 document.getElementById('fcount').textContent='共 '+items.length+' 条请求';
 document.getElementById('frames').innerHTML=items.map(function(it){
  const e=it.req;const m=META[e.cmd]||{};const k=kindOf(e.cmd);
  const t=new Date(e.at);
  const ts=t.toTimeString().slice(0,8)+'.'+String(t.getMilliseconds()).padStart(3,'0');
  const rtt=it.resp?(tms(it.resp.at)-tms(e.at)):null;
  const tx=fmtMs(tms(e.at));
  const rx=it.resp?fmtMs(tms(it.resp.at)):'';
  const pending=!it.resp && !m.no_reply && !m.is_reply;
  const timedOut=pending && (Date.now()-tms(e.at) > 3000);
  let cell='<span class="json">'+jsonHtml(e.payload)+'</span>';
  if(m.is_reply && !it.resp){
   // 孤立的应答（请求已滑出窗口）：按应答本体展示
  }else if(it.resp){
   cell+=' <span class="sep">⇢</span> <span class="json">'+jsonHtml(it.resp.payload)+'</span>';
  }else if(m.no_reply){
   // 单发不回：只显示请求内容，不标注
  }else if(timedOut){
   cell+=' <span class="sep err">⇢ 超时</span>';
  }else{
   cell+=' <span class="sep dim">⇢ …</span>';
  }
  const dur=it.resp? rtt : e.dur_ms;
  const outcome=(it.resp||m.is_reply||m.no_reply)? 'ok' : (timedOut? 'timeout' : 'wait');
  return '<tr>'+
   '<td><span style="color:'+devColor(e.client_id||'')+'">'+esc(e.client_id||'-')+'</span></td>'+
   '<td class="dir" style="color:'+(e.dir==='out'?'#43c6ff':'#ff9f43')+'">'+dirLabel(e.dir)+'</td>'+
   '<td title="'+k[3]+'">'+cmdPair(e,it.resp)+'<div class="msgname">'+esc(e.msg)+'</div></td>'+
   '<td class="content">'+cell+'</td>'+
   '<td class="time">'+tx+(it.resp?' <span class="dim">↓</span> '+rx:(m.no_reply?' <span class="dim">—</span>':' <span class="err">超时</span>'))+'</td>'+
   '<td class="dur">'+(it.resp?(dur<0.001?'<0.001':dur.toFixed(2)):dur.toFixed(2))+'</td>'+
   '<td class="st" title="'+outcome+'"><i class="dot '+outcome+'"></i></td></tr>';
 }).join('');
}
['fdev','fkind','fdir','fsort'].forEach(function(id){
 document.getElementById(id).addEventListener('change',renderFrames);
});
async function tick(){
 try{
  const r=await fetch('/api/state',{cache:'no-store'});const s=await r.json();
  document.getElementById('meta').innerHTML=
   'app <b>'+esc(s.app)+'</b> · role <b>'+esc(s.role)+'</b> · addr <b>'+esc(s.addr)+'</b> · peers <b>'+s.peers+'</b> · uptime <b>'+s.uptime_s.toFixed(1)+'s</b>';
  SELF_NAME = s.app || '';
  SELF_ROLE = s.role || 'server';
  (s.meta||[]).forEach(function(m){META[m.cmd]=m});
  document.getElementById('dcount').textContent=(s.devices||[]).length+' 台';
  document.getElementById('devices').innerHTML=(s.devices||[]).map(function(d){
   const c=devColor(d.id);
   return '<div class="dev '+(d.online?'':'off')+'">'+
    '<div class="id"><i class="'+(d.online?'on':'offdot')+'"></i><span style="color:'+c+'">'+esc(d.id)+'</span></div>'+
    '<div class="row"><span class="k">frames</span><span>'+d.frames+'</span></div>'+
    '<div class="row"><span class="k">beats</span><span>'+d.beats+'</span></div>'+
    '<div class="row"><span class="k">bpm</span><span>'+(d.bpm>0?d.bpm.toFixed(1):'--')+'</span></div>'+
    '<div class="row"><span class="k">last</span><span>'+(d.last_ms>0?d.last_ms.toFixed(0)+'ms':'--')+'</span></div>'+
   '</div>';
  }).join('');
  const lg=document.getElementById('legend');lg.innerHTML='';
  const seen={};
  (s.groups||[]).forEach(function(g){if(seen[g.group])return;seen[g.group]=1;
   lg.innerHTML+='<span><i class="dot" style="background:'+(GC[g.group]||'#888')+'"></i>'+esc(g.group)+'</span>';});
  (s.groups||[]).forEach(function(g){NAMES[g.cmd]=g});
  const p=(s.pulse||[])[0];
  if(p){
   if(p.beats!==lastBeats){lastBeats=p.beats;beatPhase=0;beatTimes.push(Date.now())}
   periodMs=p.period_ms||5000;
   const pct=Math.min(100,100*(p.last_ms/(p.period_ms||5000)));
   const bf=document.getElementById('beatfill');bf.style.width=pct.toFixed(1)+'%';
   document.getElementById('bpm').textContent=p.bpm>0?p.bpm.toFixed(1):'--';
   document.getElementById('beats').textContent=p.beats;
   document.getElementById('period').textContent=p.period_ms.toFixed(0)+' ms';
   document.getElementById('jitter').textContent=p.jitter_ms?p.jitter_ms.toFixed(1)+' ms':'--';
   document.getElementById('last').textContent=p.last_ms.toFixed(0)+' ms';
   document.getElementById('pcmd').textContent='0x'+p.cmd.toString(16).toUpperCase().padStart(2,'0')+' '+p.name;
   const mx=Math.max.apply(null,(p.intervals||[0]).concat([1]));
   document.getElementById('bars').innerHTML=(p.intervals||[]).map(function(x){
    const h=Math.max(3,Math.round(30*x/mx));
    return '<i style="height:'+h+'px" title="'+x.toFixed(1)+'ms"></i>';
   }).join('');
  }
  LAST=s;
  const devSel=document.getElementById('fdev');
  const cur=devSel.value;
  const ids=(s.devices||[]).map(function(d){return d.id});
  devSel.innerHTML='<option value="">全部</option>'+ids.map(function(id){return '<option>'+esc(id)+'</option>'}).join('');
  devSel.value=cur;
  renderFrames();
  document.getElementById('counters').innerHTML=(s.counters||[]).map(function(c){
   const meta=NAMES[c.cmd]||{};const col=GC[meta.group]||'#e6e9f2';
   const kk=kindOf(c.cmd);
   return '<tr><td style="color:'+kk[1]+'">0x'+c.cmd.toString(16).toUpperCase().padStart(2,'0')+
    '</td><td>'+esc(c.msg)+'</td><td>'+c.total+'</td><td class="'+(c.errors?'err':'dim')+'">'+c.errors+
    '</td><td class="dim">'+c.avg_ms.toFixed(2)+'</td></tr>';
  }).join('');
 }catch(e){document.getElementById('meta').textContent='disconnected';}
}
tick();setInterval(tick,1000);

// 列宽拖拽：每个表头右缘（除最后一列）都有手柄，拖动即调整该列宽度。
// 内容列（自增列）被拖动时，转为调整「其左侧所有固定列」的总宽，从而挤压内容列。
(function(){
 const table=document.getElementById('frames-table');
 if(!table) return;
 const cols=table.querySelectorAll('colgroup col');
 const ths=table.querySelectorAll('thead th');
 const KEY='prism.cols.v3';
 const widths=function(){ return Array.prototype.map.call(cols,function(c){
   const w=parseInt(c.style.width);
   return w>0?w:Math.round(c.getBoundingClientRect().width);
 }); };
 try{
  const saved=JSON.parse(localStorage.getItem(KEY)||'[]');
  saved.forEach(function(w,i){ if(w>0 && cols[i]) cols[i].style.width=w+'px'; });
 }catch(e){}
 ths.forEach(function(th,i){
  if(i===ths.length-1) return;           // 最后一列右缘无边界
  const h=document.createElement('div');
  h.className='rz';
  th.appendChild(h);
  h.addEventListener('mousedown',function(ev){
   ev.preventDefault();
   ev.stopPropagation();
   const startX=ev.clientX;
   const before=widths();
   document.body.style.cursor='col-resize';
   function move(e){
    const d=e.clientX-startX;
    const next=before.slice();
    next[i]=Math.max(48, before[i]+d);
    next.forEach(function(w,j){ if(cols[j]) cols[j].style.width=w+'px'; });
   }
   function up(){
    document.removeEventListener('mousemove',move);
    document.removeEventListener('mouseup',up);
    document.body.style.cursor='';
    localStorage.setItem(KEY, JSON.stringify(widths()));
   }
   document.addEventListener('mousemove',move);
   document.addEventListener('mouseup',up);
  });
 });
})();
