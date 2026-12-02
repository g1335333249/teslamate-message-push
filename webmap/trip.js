'use strict';

const colors = ['#73808b', '#11915d', '#d5850f', '#d73740'];
const status = document.getElementById('map-status');

function marker(point, band, text, map) {
  const icon = L.divIcon({
    className: '',
    iconSize: [30, 30],
    iconAnchor: [15, 15],
    html: '<span class="pin pin-' + band + '">' + text + '</span>'
  });
  L.marker(point, { icon, keyboard: false }).addTo(map);
}

function addLegend(bands, segments) {
  if (!segments.length) return;

  const legend = document.getElementById('legend');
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
  legend.hidden = false;
}

function showTrip(view) {
  const route = view.route;
  const segments = route.segments || [];
  const anchor = route.from.point[1];
  const position = ([lat, lon]) => [lat, lon - Math.round((lon - anchor) / 360) * 360];
  const startPoint = position(route.from.point);
  const endPoint = route.to ? position(route.to.point) : null;

  const timing = document.getElementById('trip-time');
  timing.textContent = [route.started, route.ended].filter(Boolean).join(' → ');
  document.getElementById('start-place').textContent = route.from.name || '起点';
  if (route.to) {
    document.getElementById('end-place').textContent = route.to.name || '终点';
    document.getElementById('end-stop').hidden = false;
  }
  document.getElementById('stops').hidden = false;

  const map = L.map('map', { zoomControl: true, maxZoom: 21 });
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
  tiles.on('tileerror', () => {
    status.textContent = '部分道路底图暂未加载';
    status.hidden = false;
  });
  tiles.on('tileload', () => { status.hidden = true; });
  tiles.addTo(map);
  L.control.scale({ imperial: false, position: 'bottomleft' }).addTo(map);

  const bounds = L.latLngBounds([startPoint]);
  const paths = segments.map((segment) => {
    const points = segment.points.map(position);
    for (const point of points) bounds.extend(point);
    return { points, color: colors[segment.band] || colors[0] };
  });
  for (const path of paths) {
    L.polyline(path.points, { color: '#fff', weight: 8, opacity: .92, interactive: false }).addTo(map);
  }
  for (const path of paths) {
    L.polyline(path.points, { color: path.color, weight: 5, opacity: 1, interactive: false }).addTo(map);
  }
  marker(startPoint, 'start', 'A', map);
  if (endPoint) {
    bounds.extend(endPoint);
    if (endPoint[0] === startPoint[0] && endPoint[1] === startPoint[1]) {
      marker(startPoint, 'end', 'A/B', map);
    } else {
      marker(endPoint, 'end', 'B', map);
    }
  }

  const fit = () => map.fitBounds(bounds, { padding: [30, 36], maxZoom: 20, animate: false });
  const reset = document.getElementById('fit-route');
  reset.hidden = false;
  reset.addEventListener('click', fit);
  addLegend(route.bands, segments);
  fit();
  status.hidden = true;
}

fetch('./data.json')
  .then((response) => {
    if (!response.ok) throw new Error('route unavailable');
    return response.json();
  })
  .then(showTrip)
  .catch(() => {
    status.textContent = '行程暂时无法加载，请重新查询最近行程。';
    status.hidden = false;
  });
