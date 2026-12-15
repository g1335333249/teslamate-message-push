'use strict';
const $ = id => document.getElementById(id);
const main = document.querySelector('main'), nav = document.querySelector('nav');
const tabs = {
  车辆概览:['查车况','实时行程','查位置','查胎压','今日总结','本周总结','本月总结','年度总结'],
  行程:['最近行程','实时行程','查行程','查历史','查通勤','查排行榜'],
  电池:['查电池健康','查续航','查能耗'],
  充电:['查充电记录','查充电','本月电费','查本年电费'],
  停车与哨兵:['查停车','查哨兵','本月总结','查历史'],
  投递日志:['全部通知','重试中','已过期','已发送'],
  卡片预览:['样例 · 行程结束','样例 · 用车总结','样例 · 停车掉电'],
  系统:['查服务','查配置']
};
let tab='车辆概览', cars=[], epoch=0, timer;
function node(tag,text,cls){
  const n=document.createElement(tag);
  if(text!=null)n.textContent=text;
  if(cls)n.className=cls;
  return n;
}
function signOut(){
  clearInterval(timer);
  epoch++; cars=[];
  ['content','live','charts','car'].forEach(id=>$(id).replaceChildren());
  main.hidden=true;
  $('login').hidden=false;
}
async function api(path,data){
  const res=await fetch(path,{method:data?'POST':'GET',headers:{'X-TeslaMate':'admin','Content-Type':'application/json'},body:data?JSON.stringify(data):undefined});
  if(res.status===401){signOut();if(path==='api/overview')return null}
  if(!res.ok)throw Error(({401:'密码有误或登录已过期',429:'尝试次数过多，请稍后再试',409:'通知已进入队列或状态已改变，请刷新'})[res.status]||'暂时无法读取数据，请刷新重试');
  return res.status===204?null:res.json();
}
function render(e){
  const wrap=node('div',null,e.tag);
  switch(e.tag){
    case 'hr':return node('hr');
    case 'column_set':
      wrap.className='columns';
      for(const col of e.columns){
        const cell=node('div');
        cell.append(...col.elements.map(render));wrap.append(cell);
      }
      break;
    case 'markdown':
      for(const s of e.content.split(/(\*\*[^*]+\*\*|<font [^>]+>.*?<\/font>)/g)){
        if(s.startsWith('**'))wrap.append(node('b',s.slice(2,-2)));
        else if(s.startsWith('<font '))wrap.append(node(s.includes('**')?'b':'small',s.replace(/<[^>]*>|\*\*/g,'')));
        else wrap.append(s);
      }
      break;
    case 'action':
      wrap.className='actions';
      for(const b of e.actions){
        if(!/^https?:\/\//i.test(b.url))continue;
        const a=node('a',b.text.content);a.href=b.url;a.target='_blank';a.rel='noopener noreferrer';wrap.append(a);
      }
      break;
    case 'note':wrap.textContent=e.elements.map(t=>t.content).join(' ');break;
    default:wrap.textContent=e.text?.content||e.alt?.content||'';
  }
  return wrap;
}
function preview(card){
  const article=node('article');
  article.append(node('h2',card.header.title.content,card.header.template),...(card.elements||[]).map(render));
  if(tab!=='卡片预览')return article;
  const block=node('div');
  block.append(node('p','模拟飞书排版，仅供预览。样例使用演示数据，不会发送消息。','note'),article);
  return block;
}
function records(rows,filter){
  const list=node('div');
  for(const r of rows||[]){
    if(filter!=='全部通知'&&r.Status!==filter)continue;
    const row=node('div',null,'record'), info=node('div','#'+r.Car+'　'+r.Kind);
    info.append(node('small',new Date(r.At).toLocaleString()+' · 失败 '+r.Failures+' 次'));
    if(r.Error)info.append(node('small',r.Error,'bad'));
    if(r.Status==='重试中')info.append(node('small','下次重试 '+new Date(r.Retry).toLocaleString()));
    row.append(info,node('span',r.Status));
    if(['重试中','已过期'].includes(r.Status)){
      const button=node('button','立即重试');
      button.onclick=async()=>{
        if(!confirm('确认向飞书重新发送这条车辆通知？'))return;
        button.disabled=true;
        try{await api('api/retry',{ID:r.ID});await refresh()}
        catch(e){button.disabled=false;alert(e.message)}
      };
      row.append(button);
    }
    list.append(row);
  }
  if(!list.childElementCount)list.textContent='暂无对应的车辆通知';
  return list;
}
function bars(title,week,key){
  const chart=node('div',null,'chart'),plot=node('div',null,'plot');
  const peak=Math.max(.1,...week.map(d=>d[key]||0));
  chart.append(node('strong',title),plot);
  for(const d of week){
    const bar=node('div',null,'bar'),fill=node('i');
    fill.style.height=(d[key]||0)/peak*68+'px';
    bar.append(node('span',d[key]?.toFixed(key==='KM'?1:0)??'—'),fill,node('small',d.Day));
    plot.append(bar);
  }
  chart.append(node('small',key==='Sentry'?'仅统计实际观测到的哨兵开启期间掉电':'仅含已结束行程，跨日按时长分摊'));
  return chart;
}
function current(){
  $('live').replaceChildren();
  if(tab!=='车辆概览')return;
  const v=cars.find(c=>c.id===Number($('car').value));
  if(!v)return;
  function stat(label,value,detail){
    const box=node('div');
    box.append(node('small',label),node('b',value),node('small',detail));
    $('live').append(box);
    return box;
  }
  const format=(v,u)=>v==null?'—':Math.round(v)+' '+u;
  const state=v.offline?'离线':({online:'在线',asleep:'休眠',offline:'离线',driving:'行驶中',charging:'充电中',suspended:'暂停采集'})[v.state]||v.state||'未知';
  const battery=stat(v.name+' · '+state,format(v.battery,'%'),new Date(v.batteryAt).getFullYear()>2000?'电量上报 '+v.batteryAt.slice(5,19).replace('T',' '):'等待电量上报');
  if(v.battery!=null){const m=node('meter');m.max=100;m.value=v.battery;m.setAttribute('aria-label','电量');battery.append(m)}
  stat('表显续航',format(v.range,'km'),v.sentry==null?'哨兵状态未知':v.sentry?'哨兵开启':'哨兵关闭');
  stat('累计里程',format(v.km,'km'),v.locked==null?'车锁状态未知':v.locked?'已上锁':'未上锁');
  stat('车内温度',format(v.inside,'°C'),v.state==='driving'?'时速 '+format(v.speed,'km/h'):'室外 '+format(v.outside,'°C'));
}
async function refresh(){
  const ticket=++epoch,name=$('query').value,car=$('car').value;
  $('page').hidden=name!=='查行程';
  $('day').hidden=!['查历史','查行程'].includes(name);
  $('content').textContent='正在查询…';
  $('charts').replaceChildren();
  current();
  if(car&&['车辆概览','停车与哨兵'].includes(tab)){
    api('api/week?car='+car).then(week=>{
      if(ticket===epoch)$('charts').append(bars('近七日里程 · km',week,'KM'),bars('哨兵期间掉电 · %',week,'Sentry'));
    }).catch(()=>{if(ticket===epoch)$('charts').textContent='趋势暂不可用'});
  }
  try{
    const result=tab==='投递日志'?records(await api('api/records'),name):preview(await api('api/card?'+new URLSearchParams({name,car,day:$('day').value,page:name==='查行程'?$('page').value:1})));
    if(ticket===epoch)$('content').replaceChildren(result);
  }catch(e){if(ticket===epoch)$('content').textContent=e.message}
}
function openTab(key){
  tab=key;$('page').value=1;
  for(const b of nav.children)b.classList.toggle('active',b.textContent===key);
  $('heading').textContent=key;
  $('car').hidden=['系统','投递日志'].includes(key);
  $('query').replaceChildren(...tabs[key].map(q=>new Option(q,q)));
  refresh();
}
async function overview(first=false){
  const ticket=epoch;
  try{
    const state=await api('api/overview');
    if(!state)return;
    if(!first&&(main.hidden||ticket!==epoch))return;
    main.hidden=false;$('login').hidden=true;
    const id=$('car').value;
    cars=state.cars;
    $('car').replaceChildren(...cars.map(c=>new Option(c.name,c.id)));
    if(cars.some(c=>String(c.id)===id))$('car').value=id;
    if(!cars.length)$('car').append(new Option('全部车辆',''));
    $('status').textContent=state.connected?'●  采集已连接':'○  采集断开 · 仅供参考';
    $('clock').textContent='状态刷新 '+state.now.slice(11,19);
    if(first){
      $('day').value=state.now.slice(0,10);
      tabs.卡片预览=tabs.卡片预览.slice(0,3).concat(state.commands);
      openTab('车辆概览');
      clearInterval(timer);timer=setInterval(()=>overview(),10000);
    }else if(id!==$('car').value){refresh()}else current();
  }catch(e){if(first){signOut();$('warning').textContent=e.message}else $('status').textContent='连接中断'}
}
for(const key of Object.keys(tabs)){
  const b=node('button',key);b.onclick=()=>openTab(key);nav.append(b);
}
$('day').onchange=$('car').onchange=$('query').onchange=()=>{$('page').value=1;refresh()};
$('page').onchange=$('refresh').onclick=refresh;
$('login').onsubmit=async e=>{
  e.preventDefault();$('warning').textContent='';
  try{await api('login',{password:$('password').value});$('password').value='';await overview(true)}
  catch(e){$('warning').textContent=e.message}
};
$('logout').onclick=async()=>{try{await api('logout',{});signOut()}catch(e){alert(e.message)}};
overview(true);
