'use strict';

const colors = ['#73808b', '#11915d', '#d5850f', '#d73740'];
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

function addLegend(bands) {
  const title = document.createElement('span');
  title.className = 'rate-title';
  title.textContent = '平均能耗 · Wh/km';
  legend.append(title);

  const labels = ['数据不足', '低 < ' + bands[0],
    '中 ' + bands[0] + '–' + bands[1], '高 ≥ ' + bands[1]];
  for (const band of [1, 2, 3, 0]) {
    const item = document.createElement('span');
    const swatch = document.createElement('i');
    swatch.style.backgroundColor = colors[band];
    item.append(swatch, labels[band]);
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
  } else if (route.state === 'ended') {
    text = '行程已结束' + lastReport;
  } else if (route.state === 'interrupted') {
    text = '实时追踪已停止' + lastReport;
  }
  document.getElementById('tracking-status').textContent = text;
}

function routeLayers(route, position) {
  const paths = (route.segments || []).map((segment) => ({
    points: segment.points.map(position),
    color: colors[segment.band] || colors[0]
  }));
  const points = (waypoint) => waypoint ? position(waypoint.point) : null;
  const start = points(route.from);
  const end = points(route.to);
  const current = points(route.current);
  const same = (a, b) => a && b && a[0] === b[0] && a[1] === b[1];
  const markers = [];
  if (start && !same(start, current)) {
    markers.push({ point: start, kind: same(start, end) ? 'end' : 'start', label: same(start, end) ? 'A/B' : 'A' });
  }
  if (end && !same(start, end)) markers.push({ point: end, kind: 'end', label: 'B' });
  if (current) markers.push({ point: current, kind: 'live', label: same(start, current) ? 'A' : '●' });
  return { paths, markers };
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
      const { paths, markers } = routeLayers(route, position);
      for (const path of paths) {
        L.polyline(path.points, { color: '#fff', weight: 8, opacity: .92, interactive: false }).addTo(layers);
      }
      for (const path of paths) {
        L.polyline(path.points, { color: path.color, weight: 5, interactive: false }).addTo(layers);
      }
      for (const { point, kind, label } of markers) {
        const icon = L.divIcon({ className: '', iconSize: [30, 30], iconAnchor: [15, 15], html: pin(kind, label) });
        L.marker(point, { icon, keyboard: false, zIndexOffset: kind === 'live' ? 1000 : 0 }).addTo(layers);
      }
    },
    fit() { map.fitBounds(layers.getBounds(), { padding: [30, 36], maxZoom: 20, animate: false }); }
  };
}

function loadAMap(scriptURL) {
  window._AMapSecurityConfig = { serviceHost: new URL('./_AMapService', location.href).href };
  return new Promise((resolve, reject) => {
    const script = document.createElement('script');
    const timer = setTimeout(() => {
      script.remove();
      reject(new Error('AMap SDK timed out'));
    }, 4500);
    script.src = scriptURL;
    script.onload = () => {
      clearTimeout(timer);
      if (window.AMap?.Map) resolve(window.AMap);
      else reject(new Error('AMap SDK unavailable'));
    };
    script.onerror = () => {
      clearTimeout(timer);
      reject(new Error('AMap SDK unavailable'));
    };
    document.head.append(script);
  });
}

async function createAMap(view) {
  const AMap = await loadAMap(view.amapScript);
  const point = ([lat, lon]) => [lon, lat];
  const map = new AMap.Map(container, { viewMode: '2D', center: point(view.route.from.point), zoom: 16 });
  try {
    await new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(new Error('AMap base map timed out')), 4000);
      map.on('complete', () => { clearTimeout(timer); resolve(); });
    });
  } catch (error) {
    map.destroy();
    throw error;
  }

  let overlays = [];
  return {
    draw(route) {
      map.remove(overlays);
      const { paths, markers } = routeLayers(route, point);
      overlays = paths.map((path) => new AMap.Polyline({
        path: path.points, strokeColor: path.color, strokeWeight: 5, strokeOpacity: 1,
        isOutline: true, outlineColor: '#fff', borderWeight: 2, lineJoin: 'round', lineCap: 'round'
      }));
      for (const { point: position, kind, label } of markers) {
        const element = pin(kind, label);
        element.classList.add('amap-route-pin');
        overlays.push(new AMap.Marker({
          position, content: element, anchor: 'center', offset: new AMap.Pixel(0, 0),
          zIndex: kind === 'live' ? 120 : 110
        }));
      }
      map.add(overlays);
    },
    fit() { map.setFitView(overlays, true, [36, 36, 36, 36], 19); }
  };
}

async function readView(provider) {
  const response = await fetch(provider === 'amap' ? './data.json?map=amap' : './data.json', {
    signal: AbortSignal.timeout(6000)
  });
  if (response.status === 404) return null;
  if (!response.ok) throw new Error('route unavailable');
  return response.json();
}

let renderer;
let provider;
let live = true;
let follow = true;
let previousShape = '';

for (const action of ['pointerdown', 'wheel', 'keydown']) {
  container.addEventListener(action, () => { follow = false; });
}
reset.addEventListener('click', () => {
  follow = true;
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
      if (view.amapScript) {
        try {
          const amapView = await readView('amap');
          if (amapView?.amapScript) {
            renderer = await createAMap(amapView);
            provider = 'amap';
            view = amapView;
          }
        } catch {
          // Loading the SDK is optional. The route is still available.
        }
      }
      if (!renderer) renderer = createLeafletMap(view);
      reset.hidden = false;
      setStatus('');
    }
    const route = view.route;
    live = route.state === 'driving';
    showStops(route);
    const shape = JSON.stringify([route.from.point, route.to?.point, route.current?.point, route.segments]);
    if (shape !== previousShape) {
      renderer.draw(route);
      if (follow) renderer.fit();
      previousShape = shape;
    }
    if (route.segments?.length && legend.hidden) {
      addLegend(route.bands);
      legend.hidden = false;
    }
    if (status.textContent === '定位刷新暂时失败，正在重试…') setStatus('');
  } catch {
    setStatus(live ? '定位刷新暂时失败，正在重试…' : '行程暂时无法加载，请刷新重试。');
  } finally {
    if (live) setTimeout(refresh, 2000);
  }
}

refresh();
