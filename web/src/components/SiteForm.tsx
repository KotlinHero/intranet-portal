import { useState } from 'react';
import type { SiteInput } from '../api';

// 编辑时的初始值。target 只在管理接口里才有，公开接口故意不返回。
export type EditTarget = {
  slug: string;
  name: string;
  target: string;
  entryPath: string;
  csp?: string;
};

type Props = {
  editing?: EditTarget | null;
  onSubmit: (input: SiteInput) => Promise<void>;
  onCancel: () => void;
};

// 新增/编辑表单。slug 一旦创建就不可改（它决定域名与端口分配）。
export default function SiteForm({ editing, onSubmit, onCancel }: Props) {
  const [slug, setSlug] = useState(editing?.slug ?? '');
  const [name, setName] = useState(editing?.name ?? '');
  const [target, setTarget] = useState(editing?.target ?? '');
  const [entryPath, setEntryPath] = useState(editing?.entryPath ?? '');
  const [csp, setCsp] = useState(editing?.csp ?? '');
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true);
    setErr('');
    try {
      await onSubmit({ slug, name, target, entryPath, csp });
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <form className="form" onSubmit={submit}>
      <h3>{editing ? `编辑「${editing.name}」` : '新增站点'}</h3>

      <label>
        标识（slug）
        <input
          value={slug}
          onChange={(e) => setSlug(e.target.value.toLowerCase())}
          placeholder="demo"
          pattern="[a-z0-9-]{1,20}"
          required
          disabled={!!editing}
        />
        <small>决定域名 {slug || 'slug'}.&lt;域名&gt; 与端口分配，创建后不可修改</small>
      </label>

      <label>
        名称
        <input
          value={name}
          onChange={(e) => setName(e.target.value)}
          placeholder="某内网业务系统"
          required
        />
      </label>

      <label>
        内网地址
        <input
          value={target}
          onChange={(e) => setTarget(e.target.value)}
          placeholder="192.168.1.10:8080"
          required
        />
        <small>只允许内网地址（10./172.16-31./192.168./CGNAT/ULA）</small>
      </label>

      <label>
        入口路径
        <input
          value={entryPath}
          onChange={(e) => setEntryPath(e.target.value)}
          placeholder="/demo/index.html"
        />
        <small>点卡片直接落到这里；留空则访问站点根路径</small>
      </label>

      <label>
        内容安全策略（CSP）
        <textarea
          value={csp}
          onChange={(e) => setCsp(e.target.value)}
          placeholder="script-src 'self' 'unsafe-inline'; img-src 'self' data: blob:"
          rows={3}
        />
        <small>
          留空=不下发。用于拦掉页面里写死的内网绝对地址：访问者不在那个网段时，这类请求会挂到 TCP
          超时（实测 20 秒级），同步脚本甚至会阻塞解析。需要保留的本机插件来源要在策略里显式放行。
        </small>
      </label>

      {err ? <div className="form-err">{err}</div> : null}

      <div className="form-actions">
        <button type="submit" disabled={busy}>
          {busy ? '保存中…' : '保存'}
        </button>
        <button type="button" className="ghost" onClick={onCancel} disabled={busy}>
          取消
        </button>
      </div>
    </form>
  );
}
