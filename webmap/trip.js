'use strict';

const colors = ['#73808b', '#11915d', '#d5850f', '#d73740'];
const navigationColor = '#2a60c2';
const status = document.getElementById('map-status');
const container = document.getElementById('map');
const reset = document.getElementById('fit-route');
const legend = document.getElementById('legend');

function pin(kind, text) {
  const element = document.createElement('span');
  element.className = 'pin pin-' + kind;
  element.textContent = text;
  return element;
}

function energyLevels(route) {
  if (route.levels?.length) return route.levels;
  const bands = route.bands || [150, 220];
  const labels = ['数据不足', '低 < ' + bands[0], '中 ' + bands[0] + '–' + bands[1], '高 ≥ ' + bands[1]];
  return labels.map((label, i) => ({ label, color: colors[i] }));
}

function showLegend(levels) {
  legend.replaceChildren();
  const title = document.createElement('span');
  title.className = 'rate-title';
  title.textContent = replay.legend();
  legend.append(title);

  for (const level of [...levels.slice(1), levels[0]]) {
    const item = document.createElement('span');
    const swatch = document.createElement('i');
    swatch.style.backgroundColor = level.color;
    item.append(swatch, level.label);
    legend.append(item);
  }
}

function setStatus(message) {
  status.textContent = message;
  status.hidden = !message;
}

function showStops(route) {
  document.getElementById('trip-time').textContent = [route.started, route.ended].filter(Boolean).join(' → ');
  document.getElementById('start-place').textContent = route.from?.name || '起点';
  document.getElementById('end-place').textContent = route.to?.name || '终点';
  document.getElementById('end-stop').hidden = !route.to;
  document.getElementById('stops').hidden = !route.from;
  document.getElementById('live-stop').hidden = !route.current;

  const lastReport = route.updated ? ' · 定位上报 ' + route.updated : '';
  let text = '';
  if (route.state === 'driving') {
    const stale = Date.now() - Date.parse(route.fixAt) > 90_000;
    text = (stale ? '定位暂未更新' : route.current ? '行程进行中' : '等待车辆上报定位') + lastReport;
    if (!stale && Number.isFinite(route.speedKmh)) text += ' · 时速 ' + Math.round(route.speedKmh) + ' km/h';
  } else if (route.state === 'ended') {
    text = '行程已结束' + lastReport;
  } else if (route.state === 'interrupted') {
    text = '实时追踪已停止' + lastReport;
  }
  document.getElementById('tracking-status').textContent = text;
  showNavigation(route.navigation);
}

function showNavigation(nav) {
  document.getElementById('navigation').hidden = !nav;
  if (!nav) return;
  document.getElementById('navigation-name').textContent = nav.name || '未命名目的地';
  const km = nav.remainingKm;
  document.getElementById('navigation-distance').textContent = Number.isFinite(km)
    ? (km < 1 ? Math.round(km * 1000) + ' m' : km.toFixed(1) + ' km') : '—';
  const minutes = Math.ceil(nav.minutes);
  document.getElementById('navigation-time').textContent = Number.isFinite(minutes)
    ? (minutes < 60 ? minutes + ' 分钟' : Math.floor(minutes / 60) + ' 小时 ' + minutes % 60 + ' 分钟') : '—';
  document.getElementById('navigation-battery').textContent = Number.isFinite(nav.arrivalPercent)
    ? Math.round(nav.arrivalPercent) + '%' : '—';
  const note = document.getElementById('navigation-status');
  const messages = {
    ready: '高德规划的剩余路线',
    planning: '正在规划剩余路线',
    missing_destination: '车机尚未上报目的地坐标',
    waiting_location: '等待车辆定位后规划路线',
    near_destination: '已接近目的地',
    unconfigured: '配置高德 Web 服务 Key 后可显示剩余路线',
    outside_coverage: '当前位置或目的地超出高德驾车规划范围',
    unavailable: '剩余路线暂时无法规划'
  };
  note.textContent = messages[nav.pathStatus] || '';
  note.classList.toggle('has-path', !!nav.path?.length);
}

function routeLayers(route, position) {
  const levels = energyLevels(route);
  const paths = (route.segments || []).map((segment) => ({
    points: segment.points.map(position),
    color: levels[segment.band]?.color || colors[0]
  }));
  const points = (waypoint) => waypoint ? position(waypoint.point) : null;
  const start = points(route.from);
  const end = points(route.to);
  const current = points(route.current);
  const destination = points(route.navigation?.destination);
  const remaining = (route.navigation?.path || []).map(position);
  const same = (a, b) => a && b && a[0] === b[0] && a[1] === b[1];
  const markers = [];
  if (start && !same(start, current)) {
    markers.push({ point: start, kind: same(start, end) ? 'end' : 'start', label: same(start, end) ? 'A/B' : 'A' });
  }
  if (end && !same(start, end)) markers.push({ point: end, kind: 'end', label: 'B' });
  if (destination) markers.push({ point: destination, kind: 'destination', label: 'D' });
  for(const stop of route.stops||[])markers.push({point:position(stop.point),kind:'pause',label:stop.label});
  if (current) markers.push({ point: current, kind: 'live', label: route.heading!=null?'▲':same(start, current) ? 'A' : '●' });
  return { paths, markers, remaining };
}

function createLeafletMap(view) {
  const map = L.map(container, { zoomControl: true, maxZoom: 21 });
  const attribution = document.createElement('span');
  if (view.tiles.startsWith('https://tile.openstreetmap.org/')) {
    const link = document.createElement('a');
    link.href = 'https://www.openstreetmap.org/copyright';
    link.textContent = view.attribution;
    attribution.append(link);
  } else {
    attribution.textContent = view.attribution;
  }
  const tiles = L.tileLayer(view.tiles, {
    maxNativeZoom: view.nativeZoom,
    maxZoom: 21,
    attribution: attribution.innerHTML,
    referrerPolicy: 'origin'
  });
  tiles.on('tileerror', () => setStatus('部分道路底图暂未加载'));
  tiles.on('tileload', () => {
    if (status.textContent === '部分道路底图暂未加载') setStatus('');
  });
  tiles.addTo(map);
  L.control.scale({ imperial: false, position: 'bottomleft' }).addTo(map);
  const layers = L.featureGroup().addTo(map);
  return {
    draw(route) {
      layers.clearLayers();
      const anchor = route.from.point[1];
      const position = ([lat, lon]) => [lat, lon - Math.round((lon - anchor) / 360) * 360];
      const { paths, markers, remaining } = routeLayers(route, position);
      if (remaining.length > 1) {
        L.polyline(remaining, {
          color: navigationColor, weight: 4, dashArray: '8 8', interactive: false
        }).addTo(layers);
      }
      for (const path of paths) {
        L.polyline(path.points, { color: '#fff', weight: 8, opacity: .92, interactive: false }).addTo(layers);
      }
      for (const path of paths) {
        L.polyline(path.points, { color: path.color, weight: 5, interactive: false }).addTo(layers);
      }
      for (const { point, kind, label } of markers) {
        const node=pin(kind,label);if(label==='▲')node.style.rotate=route.heading+'deg';
        const icon = L.divIcon({ className: '', iconSize: [30, 30], iconAnchor: [15, 15], html: node });
        L.marker(point, { icon, keyboard: false, zIndexOffset: kind === 'live' ? 1000 : 0 }).addTo(layers);
      }
    },
    cursor: (()=>{let dot;return p=>{if(!p){dot?.remove();dot=null;return} if(!dot)dot=L.circleMarker(p,{color:'#fff',fillColor:'#294cca',fillOpacity:1,radius:8,weight:3}).addTo(map);else dot.setLatLng(p);dot.bringToFront()}})(),
    center(p){map.setView(p, Math.max(16,map.getZoom()),{animate:false})},
    resize(){map.invalidateSize({pan:false})},
    fit() { map.fitBounds(layers.getBounds(), { padding: [30, 36], maxZoom: 20, animate: false }); }
  };
}

function loadAMap(scriptURL) {
  window._AMapSecurityConfig = { serviceHost: new URL('./_AMapService', location.href).href };
  return new Promise((resolve, reject) => {
    const script = document.createElement('script');
    const callback = 'teslaMateAMapReady';
    const finish = (error) => {
      clearTimeout(timer);
      delete window[callback];
      script.onerror = null;
      if (error) {
        script.remove();
        reject(error);
      } else {
        resolve(window.AMap);
      }
    };
    window[callback] = () => {
      finish(window.AMap?.Map ? null : new Error('高德 JS API 初始化失败'));
    };
    const timer = setTimeout(() => finish(new Error('高德 JS API 初始化超时')), 8000);
    const url = new URL(scriptURL);
    url.searchParams.set('callback', callback);
    script.src = url.href;
    script.onerror = () => finish(new Error('高德 JS API 脚本无法加载'));
    document.head.append(script);
  });
}

async function createAMap(view) {
  const AMap = await loadAMap(view.amapScript);
  const point = ([lat, lon]) => [lon, lat];
  const map = new AMap.Map(container, { viewMode: '2D', center: point(view.route.from.point), zoom: 16 });
  let overlays = [];
  const renderer = {
    draw(route) {
      map.remove(overlays);
      const { paths, markers, remaining } = routeLayers(route, point);
      overlays = paths.map((path) => new AMap.Polyline({
        path: path.points, strokeColor: path.color, strokeWeight: 5, strokeOpacity: 1,
        isOutline: true, outlineColor: '#fff', borderWeight: 2, lineJoin: 'round', lineCap: 'round'
      }));
      if (remaining.length > 1) {
        overlays.unshift(new AMap.Polyline({
          path: remaining, strokeColor: navigationColor, strokeWeight: 4, strokeOpacity: 1,
          strokeStyle: 'dashed', strokeDasharray: [8, 8], lineCap: 'round', zIndex: 45
        }));
      }
      for (const { point: position, kind, label } of markers) {
        const element = pin(kind, label);
        element.classList.add('amap-route-pin');if(label==='▲') element.style.rotate=route.heading+'deg';
        overlays.push(new AMap.Marker({
          position, content: element, anchor: 'center', offset: new AMap.Pixel(0, 0),
          zIndex: kind === 'live' ? 120 : 110
        }));
      }
      map.add(overlays);
    },
    cursor: (()=>{let dot;return p=>{if(!p){if(dot)map.remove(dot);dot=null;return}if(!dot){dot=new AMap.Marker({position:point(p),content:pin('cursor','●'),anchor:'center',zIndex:200});map.add(dot)}else dot.setPosition(point(p))}})(),
    center(p){map.setZoomAndCenter(Math.max(16,map.getZoom()),point(p),true)},
    resize(){map.resize?.()},
    fit() { map.setFitView(overlays, true, [36, 36, 36, 36], 19); }
  };
  let tileTimeout;
  try {
    const ready = new Promise((resolve, reject) => {
      tileTimeout = setTimeout(() => reject(new Error('高德底图加载超时')), 15000);
      map.on('complete', resolve);
    });
    setStatus('正在加载高德道路图层…');
    // The GPS overlays can be displayed while the road tiles are loading.
    renderer.draw(view.route);
    if (follow) renderer.fit();
    await ready;
    return renderer;
  } catch (error) {
    map.destroy();
    throw error;
  } finally {
    clearTimeout(tileTimeout);
  }
}

async function readView(provider) {
  const params=new URLSearchParams({stream:'1'});
  if(provider==='amap')params.set('map','amap');
  if(renderer)replay.since(params);
  const response = await fetch('./data.json?'+params, {
    cache: 'no-store',
    signal: AbortSignal.timeout(6000)
  });
  if (response.status === 404) return null;
  if (!response.ok) throw new Error('route unavailable');
  const view=await response.json(); replay.merge(view.route);return view;
}

let renderer;
let provider;
let live = true;
let follow = true;
let previousShape = '';
let previousLegend = '';
let tracking=false;
const followButton=document.getElementById('follow');
followButton.onclick=()=>{tracking=true;follow=false;replay.center()};
new ResizeObserver(()=>renderer?.resize()).observe(container);

for (const action of ['pointerdown', 'wheel', 'keydown']) {
  container.addEventListener(action, () => { tracking=false;follow = false; });
}
reset.addEventListener('click', () => {
  tracking=false;follow = true;
  renderer.fit();
});

async function refresh() {
  try {
    let view = await readView(provider);
    if (!view) {
      live = false;
      setStatus('行程地图链接已失效。');
      return;
    }
    live = view.route.state === 'driving';
    showStops(view.route);
    if (!view.route.from) {
      setStatus(live ? '正在等待车辆定位…' : '暂无可用定位。');
      return;
    }

    if (!renderer) {
      let basemapNotice = '';
      if (view.amapScript) {
        setStatus('正在加载高德底图…');
        try {
          const amapView = await readView('amap');
          if (!amapView?.amapScript) throw new Error('高德轨迹数据暂不可用');
          renderer = await createAMap(amapView);
          provider = 'amap';
          view = amapView;
        } catch (error) {
          const reason = error instanceof Error && error.message.startsWith('高德') ? error.message : '高德底图加载失败';
          basemapNotice = reason + '，已切换底图。';
        }
      } else if (view.amapStatus === 'not_configured') {
        basemapNotice = '服务未启用高德 JS API，正在使用备用底图。';
      }
      if (!renderer) renderer = createLeafletMap(view);
      reset.hidden = false;
      document.getElementById('basemap-status').textContent = basemapNotice;
      setStatus('');
    }
    const route = replay.update(view.route,renderer);
    followButton.hidden=route.state!=='driving';
    live = route.state === 'driving';
    showStops(route);
    const levels = energyLevels(route);
    const legendKey = JSON.stringify(levels);
    const shape = JSON.stringify([route.from.point, route.to?.point, route.current?.point, route.segments,
      route.navigation?.destination?.point, route.navigation?.path, legendKey,route.heading,route.stops]);
    if (shape !== previousShape) {
      renderer.draw(route);
      if (follow) renderer.fit();else if(tracking&&route.current)renderer.center(route.current.point);
      previousShape = shape;
    }
    if (!route.segments?.length) {
      legend.hidden = true;
      previousLegend = '';
    } else if (legendKey !== previousLegend) {
      showLegend(levels);
      legend.hidden = false;
      previousLegend = legendKey;
    }
    if (status.textContent === '定位刷新暂时失败，正在重试…') setStatus('');
  } catch {
    setStatus(live ? '定位刷新暂时失败，正在重试…' : '行程暂时无法加载，请刷新重试。');
  } finally {
    if (live) setTimeout(refresh, 2000);
  }
}

refresh();
