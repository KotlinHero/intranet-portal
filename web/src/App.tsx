import { useCallback, useEffect, useMemo, useState } from 'react';
import { api, ApiError, getToken, setToken, type AgentStatus, type Site, type SiteInput } from './api';
import SiteCard from './components/SiteCard';
import SiteForm, { type EditTarget } from './components/SiteForm';

type AdminRecord = {
  slug: string;
  name: string;
  target: string;
  entryPath: string;
  localPort: number;
  agentId: string;
  enabled: boolean;
};

const REFRESH_MS = 5000;

export default function App() {
  const [sites, setSites] = useState<Site[]>([]);
  const [agents, setAgents] = useState<AgentStatus[]>([]);
  const [portal, setPortal] = useState<{ host: string; version: string } | null>(null);
  const [generatedAt, setGeneratedAt] = useState('');
  const [error, setError] = useState('');
  const [query, setQuery] = useState('');

  const [tokenInput, setTokenInput] = useState(getToken());
  const [adminUnlocked, setAdminUnlocked] = useState(false);
  const [adminNote, setAdminNote] = useState('');
  const [records, setRecords] = useState<Record<string, AdminRecord>>({});
  const [formOpen, setFormOpen] = useState(false);
  const [editing, setEditing] = useState<EditTarget | null>(null);

  const load = useCallback(async () => {
    try {
      const [data, agentData] = await Promise.all([api.sites(), api.agents().catch(() => null)]);
      setSites(data.sites);
      setPortal(data.portal);
      setGeneratedAt(data.generatedAt);
      if (agentData) setAgents(agentData.agents);
      setError('');
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  }, []);

  const loadAdminRecords = useCallback(async () => {
    try {
      const res = await fetch('/api/admin/sites', {
        headers: { Accept: 'application/json', 'X-Admin-Token': getToken() },
      });
      if (!res.ok) {
        const body = (await res.json().catch(() => ({}))) as { error?: string };
        throw new ApiError(res.status, body.error ?? `HTTP ${res.status}`);
      }
      const data = (await res.json()) as { revision: number; sites: AdminRecord[] };
      const map: Record<string, AdminRecord> = {};
      for (const s of data.sites) map[s.slug] = s;
      setRecords(map);
    } catch {
      // 管理数据拿不到就退化成只读，不影响导航
      setRecords({});
    }
  }, []);

  useEffect(() => {
    load();
    const t = setInterval(load, REFRESH_MS);
    return () => clearInterval(t);
  }, [load]);

  // 已保存过令牌时，进页面自动解锁一次
  useEffect(() => {
    if (!getToken()) return;
    api
      .session()
      .then(() => {
        setAdminUnlocked(true);
        setAdminNote('');
        loadAdminRecords();
      })
      .catch((e: unknown) => {
        if (e instanceof ApiError && e.status === 503) {
          setAdminNote('服务端未配置 ADMIN_TOKEN，管理功能已禁用');
        }
      });
  }, [loadAdminRecords]);

  async function unlock() {
    setAdminNote('');
    setToken(tokenInput);
    try {
      await api.session();
      setAdminUnlocked(true);
      setTokenInput(getToken());
      loadAdminRecords();
    } catch (e) {
      setAdminUnlocked(false);
      setToken('');
      if (e instanceof ApiError) {
        setAdminNote(e.status === 503 ? '服务端未配置 ADMIN_TOKEN，管理功能已禁用' : '令牌无效');
      } else {
        setAdminNote('校验失败');
      }
    }
  }

  function lock() {
    setToken('');
    setTokenInput('');
    setAdminUnlocked(false);
    setRecords({});
    setFormOpen(false);
    setEditing(null);
  }

  function startEdit(site: Site) {
    const rec = records[site.slug];
    setEditing({
      slug: site.slug,
      name: rec?.name ?? site.name,
      target: rec?.target ?? '',
      entryPath: rec?.entryPath ?? '',
    });
    setFormOpen(true);
  }

  async function submit(input: SiteInput) {
    if (editing) {
      const patch: Partial<SiteInput> = {
        name: input.name,
        entryPath: input.entryPath,
      };
      if (input.target && input.target !== editing.target) patch.target = input.target;
      await api.updateSite(editing.slug, patch);
    } else {
      await api.createSite(input);
    }
    setFormOpen(false);
    setEditing(null);
    await Promise.all([load(), loadAdminRecords()]);
  }

  async function toggle(site: Site) {
    await api.updateSite(site.slug, { enabled: !site.enabled });
    await Promise.all([load(), loadAdminRecords()]);
  }

  async function remove(site: Site) {
    if (!confirm(`删除「${site.name}」？\n域名 ${site.url} 会立即停止反代。`)) return;
    await api.deleteSite(site.slug);
    await Promise.all([load(), loadAdminRecords()]);
  }

  const visible = useMemo(() => {
    const kw = query.trim().toLowerCase();
    if (!kw) return sites;
    return sites.filter((s) => `${s.name} ${s.slug}`.toLowerCase().includes(kw));
  }, [sites, query]);

  const upCount = sites.filter((s) => s.enabled && s.status.up).length;
  const enabledCount = sites.filter((s) => s.enabled).length;
  const agentsOnline = agents.filter((a) => a.online).length;

  return (
    <div className="app">
      <header>
        <div className="brand">
          <span className="dot" />
          <h1>内网门户</h1>
          <span className="muted">{portal?.host}</span>
        </div>
        <div className="header-right">
          <AgentChips agents={agents} />
          <span className="muted">{enabledCount ? `${upCount}/${enabledCount} 在线` : '无启用站点'}</span>
          <a className="ghost-link" href="/agent">
            部署 agent
          </a>
          {adminUnlocked ? (
            <button className="ghost" onClick={lock}>
              退出管理
            </button>
          ) : null}
        </div>
      </header>

      <section className="toolbar">
        <input
          type="search"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          placeholder="搜索站点…"
          aria-label="搜索站点"
        />
        {adminUnlocked ? (
          <button
            onClick={() => {
              setEditing(null);
              setFormOpen(true);
            }}
          >
            + 新增站点
          </button>
        ) : null}
        <button className="ghost" onClick={() => load()}>
          刷新
        </button>
      </section>

      {error ? <div className="banner err">加载失败：{error}</div> : null}

      {agents.length > 0 && agentsOnline === 0 ? (
        <div className="banner warn">
          所有站点机都离线了，站点卡片会全部变红。检查那台机器上的 intranet-agent 服务：
          <code>sc query intranet-agent</code>
        </div>
      ) : null}

      {formOpen ? (
        <SiteForm
          editing={editing}
          onSubmit={submit}
          onCancel={() => {
            setFormOpen(false);
            setEditing(null);
          }}
        />
      ) : null}

      <main className="grid">
        {visible.map((site) => (
          <SiteCard
            key={site.slug}
            site={site}
            admin={adminUnlocked}
            onEdit={startEdit}
            onToggle={toggle}
            onDelete={remove}
          />
        ))}
      </main>

      {visible.length === 0 ? <p className="muted empty">还没有登记任何内网网站。</p> : null}

      {!adminUnlocked ? (
        <section className="admin-unlock">
          <span className="muted">管理</span>
          <input
            type="password"
            value={tokenInput}
            onChange={(e) => setTokenInput(e.target.value)}
            placeholder="管理令牌"
            aria-label="管理令牌"
            onKeyDown={(e) => {
              if (e.key === 'Enter') unlock();
            }}
          />
          <button onClick={unlock}>解锁</button>
          {adminNote ? <span className="note">{adminNote}</span> : null}
        </section>
      ) : null}

      <footer>
        <span>v{portal?.version ?? '?'}</span>
        <span className="sep">·</span>
        <span>{generatedAt ? new Date(generatedAt).toLocaleTimeString() : ''}</span>
      </footer>
    </div>
  );
}

// ago 把 ISO 时间转成"3 秒前"。心跳间隔 15 秒，所以秒级足够。
function ago(iso?: string): string {
  if (!iso) return '从未心跳';
  const t = new Date(iso).getTime();
  if (Number.isNaN(t)) return '';
  const s = Math.max(0, Math.round((Date.now() - t) / 1000));
  if (s < 60) return `${s} 秒前`;
  if (s < 3600) return `${Math.round(s / 60)} 分钟前`;
  if (s < 86400) return `${Math.round(s / 3600)} 小时前`;
  return `${Math.round(s / 86400)} 天前`;
}

// AgentChips 是"这台门户现在有没有站点机在线"的唯一可见入口。
// 装完 agent 刷新首页就该看到它，不用靠"加站点再等卡片变绿"来猜。
function AgentChips({ agents }: { agents: AgentStatus[] }) {
  if (agents.length === 0) {
    return (
      <a className="agent-chip off" href="/agent" title="还没有站点机接入">
        <span className="pill off" />
        尚未安装 agent
      </a>
    );
  }
  return (
    <>
      {agents.map((a) => (
        <a
          key={a.agentId}
          className={`agent-chip ${a.online ? 'up' : 'down'}`}
          href="/agent"
          title={[
            a.agentId,
            a.remote,
            a.sites?.length ? `${a.sites.length} 条隧道` : '',
          ]
            .filter(Boolean)
            .join(' · ')}
        >
          <span className={`pill ${a.online ? 'up' : 'off'}`} />
          {a.label || a.agentId}
          {a.version ? <span className="muted"> v{a.version}</span> : null}
          <span className="muted"> · {a.online ? ago(a.lastSeen) : `离线 ${ago(a.lastSeen)}`}</span>
        </a>
      ))}
    </>
  );
}
