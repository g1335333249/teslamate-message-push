'use strict';
function action(label,fn,cls=''){
 const b=node('button',label,cls);b.type='button';b.onclick=async()=>{
 b.disabled=true;try{await fn()}catch(e){alert(e.message)}finally{b.disabled=false}
 };return b;
}
function download(data,type,file){
 const a=node('a');a.href=URL.createObjectURL(new Blob([data],{type}));a.download=file;a.click();setTimeout(()=>URL.revokeObjectURL(a.href),1000);
}
function grid(head,rows,label){
 const section=node('div',null,'sheet'),table=node('table');
 const cell=(v)=>v instanceof HTMLElement?v:document.createTextNode(v??'—');
 const tr=node('tr');for(const h of head)tr.append(node('th',h));table.append(tr);
 for(const vals of rows){
 const tr=node('tr');
 for(const v of vals){const td=node('td');td.append(cell(v));tr.append(td)}
 table.append(tr)
 }
 if(label&&flags.csv&&rows.length)section.append(action('导出 CSV',()=>{
 const quote=v=>{
 let s=v instanceof HTMLElement?'':String(v??'');
 if(/^\s*[=+\-@]/.test(s)&&!Number.isFinite(Number(s)))s="'"+s;
 return '"'+s.replaceAll('"','""')+'"'
 };
 download('\ufeff'+[head,...rows].map(r=>r.map(quote).join(',')).join('\r\n'),'text/csv',label+'.csv');
 }));
 section.append(rows.length?table:node('p','这个区间没有记录','note'));return section;
}
function plot(title,points,labels,unit){
 const box=node('div',null,'chart'),canvas=node('canvas'),caption=node('p',null,'note');
 const finite=points.filter(Number.isFinite);
 box.append(node('strong',title));
 if(!finite.length){box.append(node('p','尚无有效采样'));return box}
 const lo=Math.min(...finite),hi=Math.max(...finite);
 canvas.width=1100;canvas.height=245;
 const g=canvas.getContext('2d');g.strokeStyle='#cedbe7';g.lineWidth=1;
 for(let i=0;i<4;i++){g.beginPath();g.moveTo(15,i*70+16);g.lineTo(1085,i*70+16);g.stroke()}
 g.lineWidth=4;g.strokeStyle='#08a491';g.fillStyle=g.strokeStyle;
 let prev;
 points.forEach((v,i)=>{
 if(!Number.isFinite(v)){prev=null;return}
 const x=15+1070*i/Math.max(1,points.length-1),y=hi===lo?120:226-210*(v-lo)/(hi-lo);
 if(prev){g.beginPath();g.moveTo(...prev);g.lineTo(x,y);g.stroke()}
 if(points.length<100){g.beginPath();g.arc(x,y,5,0,Math.PI*2);g.fill()}
 prev=[x,y];
 });
 caption.textContent=lo.toFixed(2)+' – '+hi.toFixed(2)+' '+unit+' · '+labels[0]+' 至 '+labels.at(-1);
 canvas.onpointermove=e=>{
 const i=Math.max(0,Math.min(points.length-1,Math.round((e.offsetX/canvas.clientWidth*1100-15)/1070*(points.length-1))));
 caption.textContent=labels[i]+' · '+(points[i]?.toFixed(2)??'缺少样本')+' '+unit;
 };
 box.append(canvas,caption);return box;
}
function metrics(pairs){
 const wrap=node('div',null,'summaryGrid');
 for(const [title,value] of pairs){
 const tile=node('div',null,'chart');tile.append(node('small',title),node('strong',value));wrap.append(tile)
 }
 return wrap;
}
const money=v=>v==null?'—':v.toFixed(2);
const stamp=s=>s.slice(0,16).replace('T',' ');
function dayView(wrap,name,d){
 const days=d.days,labels=days.map(x=>x.Day),sum=k=>days.reduce((a,x)=>a+x[k],0);
 if(name==='停车时间轴'){
 const records=d.parking||[],total=records.reduce((s,x)=>s+x.Minutes,0),on=records.reduce((s,x)=>s+x.On,0);
 wrap.append(metrics([['哨兵期间掉电',sum('Sentry')+'%'],['待机期间掉电',sum('Standby')+'%'],['哨兵时长占比',total?(100*on/total).toFixed(1)+'%':'—']]),
 node('p','只计实际观测。停车会话按结束日期归档，掉电按记录时间统计。','note'),
 grid(['开始','结束','停车分钟','哨兵分钟','掉电 %'],records.reverse().map(p=>[stamp(p.Start),stamp(p.End),p.Minutes,p.On,p.Loss]),'停车'),
 grid(['掉电时间','模式','掉电 %'],(d.drains||[]).sort((a,b)=>b.At.localeCompare(a.At)).map(x=>[x.At,x.Kind,x.Loss]),'掉电'));return
 }
 if(!d.db){wrap.append(node('p','请先配置 TeslaMate 数据库'));return}
 if(name==='电池趋势'){
 const h=d.battery;
 if(!h){wrap.append(node('p','缺少电池历史'));return}
 wrap.append(metrics([['累计充入',money(h.Added)+' kWh'],['快充占比',h.Added?(100*h.Fast/h.Added).toFixed(1)+'%':'—']]),plot('截至所选日期 · 近 12 个月可用容量',h.Monthly,d.months,'kWh'),
 grid(['月份','容量估算 kWh'],d.months.map((m,i)=>[m,money(h.Monthly[i])]),'容量趋势'));return
 }
 if(name==='能耗分析'){
 wrap.append(plot('行驶净耗电',days.map(x=>x.Drives&&!x.Missing?x.KWh:null),labels,'kWh'));
 for(const s of [d.speed,d.temperature,...d.journeys||[]])if(s)wrap.append(node('div',s,'chart lines'));return
 }
 wrap.append(metrics([['已结束行程',sum('Drives')+' 段'],['行驶里程',sum('KM').toFixed(1)+' km'],['驾驶时长',(sum('Minutes')/60).toFixed(1)+' h']]));
 const cal=node('div',null,'calendar');
 for(const s of '一二三四五六日')cal.append(node('small',s));
 for(let i=0;i<(new Date(labels[0]+'T12:00').getDay()+6)%7;i++)cal.append(node('span'));
 for(const x of days){
 const b=action(x.Day.slice(5).replace('-','/'),()=>{$('day').value=x.Day;openTab('行程');$('query').value='查行程';refresh()});
 b.append(node('small',x.Drives?x.KM.toFixed(1)+' km':'—'));if(x.Drives)b.className='used';cal.append(b)
 }
 wrap.append(node('p','点击日期查看当天出发的行程','note'),cal,grid(['日期','行程','里程 km','耗电 kWh','驾驶分钟'],days.filter(x=>x.Drives).map(x=>[x.Day,x.Drives,money(x.KM),x.Missing?null:money(x.KWh),Math.round(x.Minutes)]),'行程日历'));
}
// Use decimal digits for the product so half cents round up consistently with iOS.
function chargeTotal(input,kWh=null){
 const text=input.trim().replace(',','.');
 if(!/^(?=.*\d)\d{0,15}(?:\.\d{0,6})?$/.test(text))return null;
 if(kWh===null&&(text.split('.')[1]||'').length>2)return null;
 const quantity=String(kWh??1);
 if(!/^\d+(?:\.\d+)?$/.test(quantity)||!(Number(quantity)>0))return null;
 const scale=10n**BigInt([text,quantity].reduce((n,s)=>n+(s.split('.')[1]||'').length,0));
 const product=BigInt(text.replace('.',''))*BigInt(quantity.replace('.',''));
 const cents=(product*100n+scale/2n)/scale;
 return cents<100000000000n?Number(cents)/100:null;
}

function chargeEditor(wrap,b,save){
 const dialog=node('dialog',null,'chargeEditor'),form=node('form');
 dialog.setAttribute('aria-label','补录电费');
 const mode=node('select'),energy=node('select'),field=node('input');
 const label=(name,control)=>{
  const el=node('label',name);el.append(control);return el;
 };
 mode.add(new Option('总金额','total'));
 for(const [name,value] of [['用电量',b.Used],['充入量',b.Added]]){
  if(Number.isFinite(value)&&value>0)energy.add(new Option(name+' · '+value+' kWh',value));
 }
 if(energy.length)mode.add(new Option('每 kWh 单价','rate'));
 const basis=label('计费电量',energy),title=node('span'),entry=node('label');
 entry.append(title,field);
 field.inputMode='decimal';field.autocomplete='off';
 const preview=node('output'),buttons=node('div',null,'actions'),submit=node('button','保存','primary');
 const cancel=action('取消',()=>dialog.close());
 buttons.append(cancel,submit);
 const drafts={total:'',rate:''};
 const amount=()=>chargeTotal(field.value,mode.value==='rate'?Number(energy.value):null);
 function update(){
  const rate=mode.value==='rate',total=amount();
  drafts[mode.value]=field.value;
  basis.hidden=!rate;
  title.textContent=rate?'单价（元/kWh）':'总金额（元）';
  field.placeholder=rate?'最多 6 位小数':'最多 2 位小数';
  preview.textContent=total!==null?'入账合计  ¥'+money(total):field.value?'请检查输入值和小数位数':'入账合计  —';
  submit.disabled=total===null;
 }
 mode.onchange=()=>{field.value=drafts[mode.value];update();field.focus()};
 field.oninput=energy.onchange=update;
 let saving=false;
 form.onsubmit=async event=>{
  event.preventDefault();
  const total=amount();
  if(total===null||saving)return;
  saving=true;
  for(const control of [mode,energy,field,cancel,submit])control.disabled=true;
  try{await save(total);dialog.close()}
  catch(e){
   saving=false;
   for(const control of [mode,energy,field,cancel,submit])control.disabled=false;
   preview.textContent=e.message;
  }
 };
 dialog.oncancel=e=>{if(saving)e.preventDefault()};
 dialog.onclose=()=>dialog.remove();
 form.append(node('strong','补录电费'),node('small',b.Date+' · '+b.Station),
  energy.length?label('录入方式',mode):node('small','没有可用的电量数据，请直接填写总金额。'),
  basis,entry,preview,buttons);
 dialog.append(form);wrap.append(dialog);update();dialog.showModal();field.focus();
}

function budgetView(wrap,name,d,params){
 const refreshBill=async body=>{await api('api/finance?'+params,body);await refresh()};
 const bill=(cat,amount,day,note='',id='',session=0)=>refreshBill({Category:cat,Amount:amount,Day:day,Note:note,ID:id,Session:session});
 if(name==='充电站'){
 if(!flags.stations){wrap.append(node('p','充电站统计已关闭'));return}
 wrap.append(grid(['地点','次数','充入 kWh','峰值 kW','已记费用','收藏'],(d.Stations||[]).map(s=>[s.Name,s.Count,money(s.KWh),s.Peak||'—',s.Priced?money(s.Cost):null,action(s.Star?'取消收藏':'收藏',()=>bill(s.Star?'取消收藏':'收藏',0,serverDay,'',s.Key))]),'常用充电站'));return
 }
 if(name==='充电明细'){
 const curve=node('div');
 wrap.append(curve,grid(['充电结束','位置','充入 kWh','费用','峰值 kW','功率','记账'],(d.Bills||[]).map(b=>[b.Date,b.Station,money(b.Added),money(b.Cost)+(b.Manual?' · 补录':''),b.Peak,!flags.chargeCharts?'已关闭':action('曲线',async()=>{
 const data=await api('api/dashboard?'+params+'&session='+b.ID);
 curve.replaceChildren(plot(b.Date+' · 功率曲线（按采样顺序）',data,data.map((_,i)=>'#'+(i+1)),'kW'));curve.scrollIntoView({block:'center'})
 }),!flags.ledger?'':b.Manual?action('撤销补录',()=>{if(confirm('撤销本条补录？'))return bill('删除',0,serverDay,'','charge-'+b.ID)}):b.Cost==null?action('补录',()=>
 chargeEditor(wrap,b,total=>bill('充电',total,b.Date.slice(0,10),'','',b.ID))):'TeslaMate']), '充电记录'));return
 }
 wrap.append(metrics([['区间已记合计',money(d.Total)+' 元'],['充电费用',money(d.Electric)+' 元'],['年度已记 / 预算',money(d.YearTotal)+' / '+(d.Budget||'—')]]));
 wrap.append(node('p','按结束时间记账，'+d.Missing+' 次充电未记账。年度取结束日期所在年份。','note'));
 for(const s of d.Summary||[])wrap.append(node('p',s,'note'));
 if(!flags.ledger)return;
 const editor=node('div',null,'row'),date=node('input'),cat=node('select'),amount=node('input'),note=node('input');
 date.type='date';date.value=$('to').value;
 for(const label of ['停车','保险','洗车','高速','保养','其他','预算'])cat.append(new Option(label,label));
 amount.type='number';amount.min=0;amount.step='.01';amount.placeholder='金额（元）';note.placeholder='说明（可选）';
 editor.append(date,cat,amount,note,action('记一笔',()=>{
 if(!date.value||amount.value===''||!amount.checkValidity())throw Error('请检查日期和金额');
 return bill(cat.value,Number(amount.value),date.value,note.value);
 },'primary'));
 wrap.append(editor,grid(['类别','费用合计'],Object.entries(d.Categories).map(([k,v])=>[k,money(v)]),'分类汇总'),grid(['日期','分类','金额','说明','操作'],(d.Expenses||[]).map(e=>[e.Day,e.Category,money(e.Amount),e.Note,action('删除',()=>{if(confirm('确认删除这条本地记录？'))return bill('删除',0,serverDay,'',e.ID)})]),'本地费用'));
}
async function atlasView(wrap,name,d,params){
 const list=d.Trips||[];
 if(name==='城市足迹'){
 wrap.append(node('p','按起终点地址统计。需地址读取权限，开启隐私保护时隐藏。','note'),grid(['省份和城市','到访行程'],Object.entries(d.Cities||{}).sort((a,b)=>b[1]-a[1]),'城市足迹'));return
 }
 wrap.append(node('p','共 '+d.Count+' 段行程 · 展示最近 '+list.length+' 段 · 隐私区域和采样缺口会断开轨迹','note'));
 if(name==='轨迹导出'){
 wrap.append(grid(['行程','里程 km','下载'],list.map(t=>{
 const links=node('div',null,'actions');
 if(flags.tracks)for(const fmt of ['gpx','kml','geojson'])links.append(action(fmt.toUpperCase(),async()=>{
 const res=await fetch('api/atlas?'+params+'&format='+fmt+'&trip='+t.ID,{headers:{'X-TeslaMate':'admin'}});
 if(!res.ok)throw Error('无法导出，请检查轨迹或登录状态');download(await res.blob(),'application/octet-stream','trip-'+t.ID+'.'+fmt);
 }));
 return [t.Date,money(t.KM),links]
 })));return
 }
 const el=node('div',null,'atlas');wrap.append(el);
 const map=L.map(el,{preferCanvas:true,attributionControl:true}).setView([32,110],4);
 L.tileLayer('https://tile.openstreetmap.org/{z}/{x}/{y}.png',{attribution:'© OpenStreetMap contributors',maxZoom:19}).addTo(map);
 const bounds=L.latLngBounds([]),density=new Map(),layers=[];
 list.forEach((t,i)=>{
 const pts=t.Points||[],paths=[];
 for(const p of pts){
 if(!paths.length||p.gap)paths.push([]);
 paths.at(-1).push(p.p);bounds.extend(p.p);
 const key=p.p.map(n=>Math.round(n*500)).join('/');
 const cell=density.get(key)||{pos:p.p,count:0};cell.count++;density.set(key,cell)
 }
 if(name==='路线叠加'&&pts.length){
 const shape=L.polyline(paths,{weight:4,opacity:.78,color:['#078577','#386ddd','#d68123','#9852bc'][i%4]}).bindTooltip(t.Date+' · '+money(t.KM)+' km').addTo(map);
 layers.push({t,shape});
 }
 });
 if(name==='热力分布'){
 const peak=Math.max(1,...[...density.values()].map(x=>x.count));
 for(const cell of density.values()){
 const ratio=Math.log1p(cell.count)/Math.log1p(peak);
 L.circleMarker(cell.pos,{radius:5+12*ratio,stroke:false,fillColor:'hsl('+(160-155*ratio)+',88%,46%)',fillOpacity:.42}).bindTooltip(cell.count+' 个采样点').addTo(map)
 }
 wrap.append(node('small','由绿到红表示展示样本的定位点密度，长时间静止也会提高密度。'))
 }
 if(bounds.isValid())map.fitBounds(bounds,{padding:[18,18],maxZoom:17});
 if(layers.length){
 const row=node('div',null,'actions'),selects=[];
 row.append(action('全部',()=>{for(const x of selects){x.input.checked=true;x.shape.addTo(map)}}),action('清空选择',()=>{for(const x of selects){x.input.checked=false;x.shape.remove()}}));
 for(const {t,shape} of layers){
 const l=node('label'),input=node('input');input.type='checkbox';input.checked=true;
 input.onchange=()=>input.checked?shape.addTo(map):shape.remove();l.append(input,t.Date);row.append(l);selects.push({shape,input})
 }
 wrap.append(row)
 }
}
async function loadWorkspace(ticket,name,car){
 const params=new URLSearchParams({car,from:$('from').value,to:$('to').value});
 const kind=({'数据中心':'dashboard','费用账本':'finance','足迹地图':'atlas','分享管理':'links'})[tab];
 if(!car&&kind!=='links')throw Error('请先选择车辆');
 const feature=({'行程日历':'calendar','电池趋势':'batteryCharts','停车时间轴':'parkingTimeline','能耗分析':'energyCharts','路线叠加':'overlay','城市足迹':'footprint','热力分布':'heat','轨迹导出':'tracks'})[name];
 if(feature&&!flags[feature])throw Error('请先在功能设置中开启'+name);
 if(feature)params.set('view',feature);
 const data=await api('api/'+kind+'?'+params);
 if(ticket!==epoch)return;
 const wrap=node('div');$('content').replaceChildren(wrap);
 if(kind==='finance')budgetView(wrap,name,data,params);
 if(kind==='dashboard')dayView(wrap,name,data);
 if(kind==='atlas')await atlasView(wrap,name,data,params);
 if(kind==='links')wrap.append(grid(['链接尾号','状态','过期时间','操作'],data.map(l=>[l.Token.slice(-10),l.Live?'实时':'历史',l.Expires,action('撤销',async()=>{
 if(confirm('撤销后，持有该链接的人将无法继续查看。确认撤销？')){await api('api/links',{Token:l.Token});refresh()}
 })])));
}
document.addEventListener('DOMContentLoaded',()=>{
 $('apply').onclick=refresh;
 document.body.classList.toggle('dark',localStorage.getItem('theme')==='dark');
 $('theme').onclick=()=>{const dark=document.body.classList.toggle('dark');localStorage.setItem('theme',dark?'dark':'light')};
});
