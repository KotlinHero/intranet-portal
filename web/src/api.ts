// 门户 API 的最小封装。认证靠门户登录会话（同源 Cookie），不再需要管理令牌。

export type ProbeStatus = {
  up: boolean;
  latencyMs: number;
  checkedAt: string;
  error?: string;
};

export type Site = {
  slug: string;
  name: string;
  url: string;
  entryUrl: string;
  agentId?: string;
  enabled: boolean;
  status: ProbeStatus;
  // agent 自己上报的隧道状态（探活只能看出"端口没监听"，原因在这里）
  agentState?: string;
  agentError?: string;
};

export type SitesResponse = {
  portal: { host: string; version: string; base: string };
  generatedAt: string;
  sites: Site[];
};

export type AgentSiteStatus = {
  slug: string;
  state: string;
  since?: string;
  lastError?: string;
};

// 一台站点机的登记信息 + 最近心跳（门户每 15 秒收一次）。
export type AgentStatus = {
  agentId: string;
  label?: string;
  version?: string;
  online: boolean;
  sshOk: boolean;
  lastSeen?: string;
  remote?: string;
  sites?: AgentSiteStatus[];
};

export type AgentsResponse = { generatedAt: string; agents: AgentStatus[] };

export type SiteInput = {
  slug: string;
  name: string;
  target: string;
  entryPath?: string;
  // 站点级 CSP：只作用于 HTML 响应，留空=不下发。
  csp?: string;
  agentId?: string;
  enabled?: boolean;
};

export class ApiError extends Error {
  status: number;
  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
  const headers = new Headers(init.headers);
  headers.set('Accept', 'application/json');
  if (init.body) headers.set('Content-Type', 'application/json');

  const res = await fetch(path, { ...init, headers });
  const text = await res.text();
  const body = text ? JSON.parse(text) : null;

  if (!res.ok) {
    throw new ApiError(res.status, body?.error ?? `HTTP ${res.status}`);
  }
  return body as T;
}

export const api = {
  sites: () => request<SitesResponse>('/api/sites'),

  agents: () => request<AgentsResponse>('/api/agents'),

  session: () => request<{ ok: boolean; revision: number; actor: string }>('/api/admin/session'),

  createSite: (input: SiteInput) =>
    request<{ revision: number; site: Site }>('/api/admin/sites', {
      method: 'POST',
      body: JSON.stringify(input),
    }),

  updateSite: (slug: string, patch: Partial<SiteInput>) =>
    request<{ revision: number; site: Site }>(`/api/admin/sites/${encodeURIComponent(slug)}`, {
      method: 'PATCH',
      body: JSON.stringify(patch),
    }),

  deleteSite: (slug: string) =>
    request<{ revision: number }>(`/api/admin/sites/${encodeURIComponent(slug)}`, { method: 'DELETE' }),
};
