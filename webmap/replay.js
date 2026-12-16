'use strict';

const replay = (() => {
  const el = id => document.getElementById(id);
  const panel=el('analysis'), paint=el('paint'), measure=el('measure');
  const canvas=el('curve'), slider=el('scrub'), play=el('play');
  const units={s:'km/h',a:'m',b:'%',r:'km',w:'kW',e:'Wh/km'};
  const palette=['#73808b','#1eaa8b','#227ed6','#6454cd','#d36720','#c32b4c'];
  let opened=false;
  let samples=[], base, map, tick, index=0, stops=[], lastKey='', seeking=false;

  function since(q){
    if(!samples.length)return;
    q.set('count',samples.length);
    q.set('last',samples.at(-1).t);
  }
  function merge(route){
    if(route.offset){
      if(route.offset!==samples.length){samples=[];throw Error('route reset')}
      route.samples=samples.concat(route.samples||[]);
    }
    if(!route.segments&&route.samples?.length)route.segments=segments(route.samples,route.spans||[]);
  }
  function segments(points,spans,level){
    const result=[];
    let j=0;
    for(let i=1;i<points.length;i++){
      const a=points[i-1], b=points[i];
      if(b.gap)continue;
      while(j+1<spans.length&&spans[j+1][0]<=a.t)j++;
      const band=level?level(b):spans[j]?.[1]||0;
      let part=result.at(-1);
      if(!part||part.band!==band||part.points.at(-1)!==a.p){
        part={points:[a.p],band};result.push(part);
      }
      part.points.push(b.p);
    }
    return result;
  }
  function limits(key){
    let lo=Infinity,hi=-Infinity;
    for(const s of samples)if(Number.isFinite(s[key])){lo=Math.min(lo,s[key]);hi=Math.max(hi,s[key])}
    return [lo,hi];
  }
  function colored(){
    const key=paint.value;
    const route={...base,stops,heading:samples.at(-1)?.h};
    if(key==='energy')return route;
    const [lo,hi]=limits(key);
    const step=Math.max(1,Math.ceil((hi-lo)/5));
    const band=s=>Number.isFinite(s[key])?1+Math.min(4,Math.floor((s[key]-lo)/step)):0;
    route.segments=segments(samples,[],band);
    route.levels=palette.map((color,i)=>({color,label:i?Math.floor(lo+(i-1)*step)+'–'+Math.floor(lo+i*step):'数据不足'}));
    return route;
  }
  function legend(){return {s:'速度 · km/h',a:'海拔 · m',energy:'平均能耗 · Wh/km'}[paint.value]}
  function time(t){
    const sec=Math.floor(t/1000);
    return [Math.floor(sec/3600),Math.floor(sec/60)%60,sec%60].map(x=>String(x).padStart(2,'0')).join(':');
  }
  function analyze(){
    stops=[];
    let parked=-1;
    for(let i=0;i<samples.length;i++){
      const s=samples[i],a=samples[i-1];
      if(a&&!s.gap){
        const km=111.195*Math.hypot(s.p[0]-a.p[0],(s.p[1]-a.p[1])*Math.cos(a.p[0]*Math.PI/180));
        if(s.s==null&&s.t>a.t)s.s=km*3600000/(s.t-a.t);
        if(s.w!=null&&km>=0.005)s.e=s.w*(s.t-a.t)/(3600*km);
      }
      if(s.gap||!(s.s<1)||i===samples.length-1){
        const until=i===samples.length-1&&!s.gap&&s.s<1?i:i-1;
        if(parked>=0&&samples[until].t-samples[parked].t>=120000){
          stops.push({point:samples[parked].p,label:'停'+(stops.length+1),index:parked,duration:time(samples[until].t-samples[parked].t)});
        }
        parked=-1;
      }
      if(parked<0&&s.s<1)parked=i;
    }
    if(base.highlights){
      for(const [label,key,direction] of [['高耗','e',1],['回收','w',-1]]){
        let best=-1,value=0;
        samples.forEach((s,i)=>{if(s[key]*direction>value){best=i;value=s[key]*direction}});
        if(best>=0)stops.push({point:samples[best].p,label,index:best,duration:samples[best][key].toFixed(0)+' '+units[key]});
      }
    }
    el('pauses').replaceChildren(...stops.map(stop=>{
      const b=document.createElement('button');
      b.textContent=stop.label+' · '+stop.duration;
      b.onclick=()=>{pause();seek(stop.index);map.center(stop.point)};
      return b;
    }));
    for(const select of [measure,paint]){
      for(const opt of select.options)opt.disabled=opt.value!=='energy'&&!Number.isFinite(limits(opt.value)[0]);
      if(!select.selectedOptions[0]||select.selectedOptions[0].disabled)select.value=[...select.options].find(o=>!o.disabled)?.value||'s';
    }
  }
  function chart(){
    if(!samples.length||panel.hidden)return;
    const w=canvas.clientWidth,h=canvas.clientHeight,dpr=Math.min(2,devicePixelRatio||1);
    canvas.width=w*dpr;canvas.height=h*dpr;
    const g=canvas.getContext('2d');g.scale(dpr,dpr);
    const key=measure.value,[min,max]=limits(key),start=samples[0].t;
    const x=s=>6+(w-12)*(s.t-start)/Math.max(1,samples.at(-1).t-start);
    const y=n=>h-8-(h-16)*(n-min)/Math.max(.01,max-min);
    g.strokeStyle='#dce6ee';g.beginPath();
    for(const v of [0,.5,1]){g.moveTo(0,8+(h-16)*v);g.lineTo(w,8+(h-16)*v)}
    g.stroke();
    if(key==='w'||key==='e'){g.fillStyle='#def6eb';if(min<0)g.fillRect(0,Math.max(0,y(0)),w,h)}
    g.strokeStyle='#186ccd';g.lineWidth=1.8;g.beginPath();
    let gap=true;
    for(const s of samples){
      if(s[key]==null){gap=true;continue}
      if(s.gap||gap)g.moveTo(x(s),y(s[key]));else g.lineTo(x(s),y(s[key]));
      gap=false;
    }
    g.stroke();
    const s=samples[index];if(!s)return;
    g.beginPath();g.strokeStyle='#172d49';g.moveTo(x(s),0);g.lineTo(x(s),h);g.stroke();
    el('reading').textContent=(s[key]==null?'暂无数据':s[key].toFixed(1)+' '+units[key])+(s.w<0&&key==='w'?' · 回收':'');
    el('offset').textContent=time(s.t-start);
  }
  function seek(i){
    index=Math.max(0,Math.min(i,samples.length-1));
    slider.value=index;seeking=true;map.cursor(samples[index].p);chart();
  }
  function pause(){cancelAnimationFrame(tick);tick=0;play.textContent='播放'}
  play.onclick=()=>{
    if(tick){pause();return}
    if(index===samples.length-1)seek(0);
    play.textContent='暂停';
    let last=performance.now(),t=samples[index].t;
    function step(now){
      t+=(now-last)*Number(el('rate').value);last=now;
      let next=index;
      while(next+1<samples.length&&samples[next+1].t<=t)next++;
      if(next!==index)seek(next);
      if(index===samples.length-1)pause();else tick=requestAnimationFrame(step);
    }
    tick=requestAnimationFrame(step);
  };
  slider.oninput=()=>{pause();seek(+slider.value)};
  canvas.onpointerdown=e=>{
    pause();
    const target=samples[0].t+(samples.at(-1).t-samples[0].t)*e.offsetX/canvas.clientWidth;
    let i=samples.findIndex(s=>s.t>=target);if(i<0)i=samples.length-1;
    if(i&&target-samples[i-1].t<samples[i].t-target)i--;
    seek(i);
    map.center(samples[i].p); follow=false; tracking=false;
  };
  measure.onchange=chart;
  paint.onchange=()=>{const r=colored();map.draw(r);showLegend(energyLevels(r));previousShape='';previousLegend=''};
  new ResizeObserver(chart).observe(canvas);
  function update(route,renderer){
    map=renderer;base=route;
    samples=route.samples||[];
    const live=route.state==='driving';
    const key=[live,samples.length,samples.at(-1)?.t].join('/');
    panel.hidden=samples.length<2;
    if(panel.hidden)return route;
    el('player').hidden=live;
    if(lastKey!==key){
      if(!live){pause();seeking=false;map.cursor(null)}
      lastKey=key;
      analyze();slider.max=samples.length-1;
      if(!seeking)index=live?samples.length-1:0;
      slider.value=index;
      const first=samples[0],end=samples.at(-1);
      const lines=['用时 '+time(end.t-first.t)+' · '+samples.length+' 个定位点'];
      if(first.b!=null&&end.b!=null)lines.push('电量 '+first.b+'% → '+end.b+'%');
      if(first.r!=null&&end.r!=null)lines.push('表显 '+first.r.toFixed(1)+' → '+end.r.toFixed(1)+' km');
      if(route.comparison)lines.push(route.comparison);
      el('comparison').textContent=lines.join('\n');
      chart();
      if(!opened&&!live){
        opened=true;
        if(['#details','#compare'].includes(location.hash))el('details').open=true;
        if(location.hash==='#play')play.click();
      }
    }
    return colored();
  }
  return {update,merge,since,legend,center(){if(base?.current)map.center(base.current.point)}};
})();
