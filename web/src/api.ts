// 门户 API 的最小封装。认证只有一条：管理接口的 X-Admin-Token（存在 localStorage）。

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
};

export type SitesResponse = {
  portal: { host: string; version: string; base: string };
  generatedAt: string;
  sites: Site[];
};

export type SiteInput = {
  slug: string;
  name: string;
  target: string;
  entryPath?: string;
  agentId?: string;
  enabled?: boolean;
};

const TOKEN_KEY = 'intranet-portal.admin-token';

export function getToken(): string {
  try {
    return localStorage.getItem(TOKEN_KEY) ?? '';
  } catch {
    return '';
  }
}

export function setToken(token: string): void {
  try {
    if (token) localStorage.setItem(TOKEN_KEY, token);
    else localStorage.removeItem(TOKEN_KEY);
  } catch {
    /* 隐私模式下忽略 */
  }
}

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
  const token = getToken();
  if (token) headers.set('X-Admin-Token', token);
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
