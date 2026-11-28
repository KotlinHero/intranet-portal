import type { Site } from '../api';

type Props = {
  site: Site;
  admin: boolean;
  onEdit: (site: Site) => void;
  onToggle: (site: Site) => void;
  onDelete: (site: Site) => void;
};

function statusLabel(site: Site): string {
  if (!site.enabled) return '已停用';
  if (site.status.up) return `在线 ${site.status.latencyMs}ms`;
  return '离线';
}

function statusClass(site: Site): string {
  if (!site.enabled) return 'off';
  return site.status.up ? 'up' : 'down';
}

export default function SiteCard({ site, admin, onEdit, onToggle, onDelete }: Props) {
  const cls = statusClass(site);

  return (
    <div className="card">
      <a className="card-main" href={site.entryUrl || site.url} target="_blank" rel="noreferrer">
        <div className="card-title">
          <span className={`pill ${cls}`} />
          <span className="name">{site.name}</span>
          <span className={`badge ${cls}`}>{statusLabel(site)}</span>
        </div>
        <div className="card-sub">{site.url}</div>
        {!site.status.up && site.enabled && site.status.error ? (
          <div className="card-err">{site.status.error}</div>
        ) : null}
      </a>

      {admin ? (
        <div className="card-actions">
          <button onClick={() => onEdit(site)}>编辑</button>
          <button onClick={() => onToggle(site)}>{site.enabled ? '停用' : '启用'}</button>
          <button className="danger" onClick={() => onDelete(site)}>
            删除
          </button>
        </div>
      ) : null}
    </div>
  );
}
