// 门户页面的最小逻辑：拉 /api/sites，渲染卡片，5 秒刷新一次。
// M1 换成 React 后这个文件会整体被替换。

const REFRESH_MS = 5000;

const el = {
  grid: document.getElementById('grid'),
  empty: document.getElementById('empty'),
  q: document.getElementById('q'),
  refresh: document.getElementById('refresh'),
  summary: document.getElementById('summary'),
  host: document.getElementById('portal-host'),
  version: document.getElementById('version'),
  updated: document.getElementById('updated'),
};

let sites = [];

function statusClass(s) {
  if (!s.enabled) return 'off';
  return s.status && s.status.up ? 'up' : 'down';
}

function statusText(s) {
  if (!s.enabled) return '已停用';
  if (s.status && s.status.up) return '在线 ' + s.status.latencyMs + 'ms';
  return '离线';
}

function render() {
  const kw = el.q.value.trim().toLowerCase();
  const list = kw
    ? sites.filter((s) => (s.name + ' ' + s.slug).toLowerCase().includes(kw))
    : sites;

  el.grid.replaceChildren(...list.map(card));
  el.empty.hidden = sites.length !== 0;

  const up = sites.filter((s) => s.enabled && s.status && s.status.up).length;
  const enabled = sites.filter((s) => s.enabled).length;
  el.summary.textContent = enabled ? `${up}/${enabled} 在线` : '无启用站点';
}

function card(s) {
  const a = document.createElement('a');
  a.className = 'card';
  a.href = s.entryUrl || s.url;
  a.rel = 'noreferrer';

  const cls = statusClass(s);
  a.innerHTML = `
    <div class="name">
      <span class="pill ${cls}"></span>
      <span>${escapeHTML(s.name)}</span>
      <span class="badge ${cls}">${statusText(s)}</span>
    </div>
    <div class="slug">${escapeHTML(s.url)}</div>`;
  return a;
}

function escapeHTML(v) {
  return String(v).replace(/[&<>"']/g, (c) => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
  }[c]));
}

async function load() {
  try {
    const res = await fetch('/api/sites', { headers: { Accept: 'application/json' } });
    if (!res.ok) throw new Error('HTTP ' + res.status);
    const data = await res.json();
    sites = data.sites || [];
    el.host.textContent = data.portal?.host || '';
    el.version.textContent = 'v' + (data.portal?.version || '?');
    el.updated.textContent = '更新于 ' + new Date(data.generatedAt).toLocaleTimeString();
    render();
  } catch (err) {
    el.summary.textContent = '刷新失败：' + err.message;
  }
}

el.q.addEventListener('input', render);
el.refresh.addEventListener('click', load);
load();
setInterval(load, REFRESH_MS);
