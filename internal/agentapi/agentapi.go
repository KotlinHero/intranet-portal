// Package agentapi 是 agent 侧接口：拉期望状态、报状态、登记公钥。
//
// 认证有两层：
//  1. Cloudflare Access Service Token（由 CF 边缘校验 /api/agent/*）；
//  2. portal 自己的 AGENT_TOKEN（本文件），防止 Access 没配好时的裸奔。
//     AGENT_TOKEN 为空时接口**拒绝服务**，与 admin 一致：宁可不可用。
package agentapi

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/KotlinHero/intranet-portal/internal/agentdist"
	"github.com/KotlinHero/intranet-portal/internal/agents"
	"github.com/KotlinHero/intranet-portal/internal/agentupdate"
	"github.com/KotlinHero/intranet-portal/internal/sites"
)

// HeaderToken 是 agent 接口的共享令牌头。
const HeaderToken = "X-Agent-Token"

// Uplink 是下发给 agent 的上行目标（公网服务器 A）。
type Uplink struct {
	User     string   `json:"user"`
	Host     string   `json:"host"`
	Port     int      `json:"port"`
	HostKeys []string `json:"hostKeys,omitempty"` // agent 用来写 known_hosts，避免 TOFU
}

// Config 是接口参数。
type Config struct {
	Token              string // AGENT_TOKEN，空则禁用
	Uplink             Uplink
	AuthorizedKeysPath string // 空则不同步公钥
	LongPollMax        time.Duration

	Dist         *agentdist.Store // agent 二进制目录（nil 则不下发更新）
	UpdateMode   string           // auto（默认）| hold
	MinSupported string           // 低于这个版本的 agent 必须更新（仅做提示）
}

// Controller 实现 /api/agent/*。
type Controller struct {
	cfg     Config
	store   *sites.Store
	agents  *agents.Registry
	notify  *Notifier
	log     *slog.Logger
	updates *agentupdate.Store // 网页上手动点的更新请求；nil 表示只用自动更新

	keysMu sync.Mutex
}

// New 构造 Controller。
func New(cfg Config, store *sites.Store, reg *agents.Registry, notify *Notifier, log *slog.Logger) *Controller {
	if cfg.LongPollMax <= 0 {
		cfg.LongPollMax = 25 * time.Second
	}
	return &Controller{cfg: cfg, store: store, agents: reg, notify: notify, log: log}
}

// SetUpdates 注入"手动更新请求"表（nil 表示禁用该能力，只保留自动更新）。
func (c *Controller) SetUpdates(s *agentupdate.Store) { c.updates = s }

// Register 挂路由。
func (c *Controller) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/agent/desired", c.guard(http.HandlerFunc(c.handleDesired)))
	mux.Handle("POST /api/agent/status", c.guard(http.HandlerFunc(c.handleStatus)))
	mux.Handle("POST /api/agent/register", c.guard(http.HandlerFunc(c.handleRegister)))
	mux.Handle("GET /api/agent/v1/manifest", c.guard(http.HandlerFunc(c.handleManifest)))
	mux.Handle("GET /api/agent/v1/binary", c.guard(http.HandlerFunc(c.handleBinary)))
}

func (c *Controller) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c.cfg.Token == "" {
			writeErr(w, http.StatusServiceUnavailable, "agent 接口未启用：portal 没有配置 AGENT_TOKEN")
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get(HeaderToken)), []byte(c.cfg.Token)) != 1 {
			writeErr(w, http.StatusUnauthorized, "令牌无效")
			return
		}
		next.ServeHTTP(w, r)
	})
}

type desiredSite struct {
	Slug      string `json:"slug"`
	Name      string `json:"name"`
	LocalPort int    `json:"localPort"`
	Target    string `json:"target"`
	EntryPath string `json:"entryPath,omitempty"`
}

// agentUpdate 是更新指令。
type agentUpdate struct {
	TargetVersion string `json:"targetVersion"`
	MinSupported  string `json:"minSupported,omitempty"`
	DownloadPath  string `json:"downloadPath"`
	SHA256        string `json:"sha256"`
	Size          int64  `json:"size"`
	// Force 表示运维在网页上手动点的更新：agent 应跳过维护窗口立即执行。
	Force bool `json:"force,omitempty"`
}

type desiredResp struct {
	Revision int64         `json:"revision"`
	Uplink   Uplink        `json:"uplink"`
	Sites    []desiredSite `json:"sites"`
	Agent    *agentUpdate  `json:"agent,omitempty"`
}

// handleDesired 支持长轮询：revision 未变就挂起到有变更或超时为止。
// 这样"网页点保存 → 隧道 1 秒内起来"，不用每 30 秒才对齐一次。
func (c *Controller) handleDesired(w http.ResponseWriter, r *http.Request) {
	after, _ := strconv.ParseInt(r.URL.Query().Get("revision"), 10, 64)

	// 不带 wait 参数 = 立即返回（客户端首次同步就靠这个）。
	// 带 wait 才会挂起，且上限不超过 LongPollMax。
	var wait time.Duration
	if v := r.URL.Query().Get("wait"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			wait = d
			if wait > c.cfg.LongPollMax {
				wait = c.cfg.LongPollMax
			}
		}
	}

	// after == 当前 revision 就挂起（包括 0）：客户端已是最新，等下一次变更。
	if wait > 0 && after == c.store.Revision() {
		ctx, cancel := context.WithTimeout(r.Context(), wait)
		defer cancel()
		c.notify.Wait(ctx, after, func() int64 { return c.store.Revision() })
	}

	if c.cfg.Uplink.Host == "" {
		writeErr(w, http.StatusInternalServerError,
			"portal 未配置上行目标（UPLINK_HOST/UPLINK_PORT/UPLINK_USER）")
		return
	}

	arch := archOf(r)
	resp := desiredResp{Revision: c.store.Revision(), Uplink: c.cfg.Uplink, Sites: []desiredSite{}}
	resp.Agent = c.updateFor(arch)

	// 手动更新请求只对目标 agent 生效。旧版 agent 不带 agentId：如果全站
	// 只剩一台还没上报架构，就把这次请求认领给它（架构取自本次的 arch 参数）。
	agentID := strings.TrimSpace(r.URL.Query().Get("agentId"))
	if agentID == "" {
		agentID = c.soleUnknownArchAgent()
	}
	if agentID != "" {
		c.agents.NoteArch(agentID, arch)
		if manual := c.manualUpdateFor(agentID, arch); manual != nil {
			resp.Agent = manual
		}
	}
	for _, s := range c.store.List() {
		if !s.Enabled {
			continue // 停用的站点不下发 → agent 会把对应隧道停掉
		}
		resp.Sites = append(resp.Sites, desiredSite{
			Slug: s.Slug, Name: s.Name, LocalPort: s.LocalPort, Target: s.Target, EntryPath: s.EntryPath,
		})
	}
	writeJSON(w, http.StatusOK, resp)
}

// updateFor 组装自动更新指令。hold 模式下不下发。
func (c *Controller) updateFor(arch string) *agentUpdate {
	if c.cfg.Dist == nil || strings.EqualFold(c.cfg.UpdateMode, "hold") {
		return nil
	}
	a, ok := c.cfg.Dist.Latest(arch)
	if !ok {
		return nil
	}
	return &agentUpdate{
		TargetVersion: a.Version,
		MinSupported:  c.cfg.MinSupported,
		DownloadPath:  "/api/agent/v1/binary?arch=" + arch,
		SHA256:        a.SHA256,
		Size:          a.Size,
	}
}

// manualUpdateFor 组装"网页上手动点的那次更新"：按 agent 的架构选包，并带 force。
// 已经是最新版本时顺手把请求清掉，避免网页上一直显示"已请求"。
func (c *Controller) manualUpdateFor(agentID, arch string) *agentUpdate {
	if c.updates == nil || c.cfg.Dist == nil {
		return nil
	}
	now := time.Now()
	req, ok := c.updates.Get(agentID)
	if !ok || req.Expired(now) {
		return nil
	}
	// 失败重试要有上限：agent 下载失败后会在下一次心跳里再次拿到同一条指令，
	// 不设门槛就变成每 25 秒重下一次安装包。
	if req.Attempts >= agentupdate.MaxAttempts {
		return nil
	}
	if !req.SentAt.IsZero() && now.Sub(req.SentAt) < agentupdate.RetryCooldown {
		return nil
	}
	art, ok := c.cfg.Dist.Latest(arch)
	if !ok {
		return nil
	}
	if cur := c.currentVersion(agentID); cur != "" && agentdist.CompareVersions(art.Version, cur) <= 0 {
		_ = c.updates.Delete(agentID)
		return nil
	}
	// 记下这次解析出的目标版本，agent 上报到它就算完成（见 handleStatus）。
	req.TargetVersion = art.Version
	req.ResolvedAt = now
	req.Attempts++
	req.SentAt = now
	_ = c.updates.Put(req)
	return &agentUpdate{
		TargetVersion: art.Version,
		MinSupported:  c.cfg.MinSupported,
		DownloadPath:  "/api/agent/v1/binary?arch=" + arch,
		SHA256:        art.SHA256,
		Size:          art.Size,
		Force:         true,
	}
}

func (c *Controller) currentVersion(agentID string) string {
	if st, ok := c.agents.StatusOf(agentID); ok {
		return st.Version
	}
	return ""
}

// soleUnknownArchAgent 返回"唯一一台还没上报架构的已登记 agent"。
// 多台都未知时返回空：宁可让网页提示"架构未知"，也不能猜错架构把 386 机器刷成 amd64。
func (c *Controller) soleUnknownArchAgent() string {
	var unknown []string
	for _, a := range c.agents.List() {
		if st, ok := c.agents.StatusOf(a.ID); ok && st.Arch != "" {
			continue
		}
		unknown = append(unknown, a.ID)
	}
	if len(unknown) == 1 {
		return unknown[0]
	}
	return ""
}

func archOf(r *http.Request) string {
	arch := strings.TrimSpace(r.URL.Query().Get("arch"))
	switch arch {
	case "386", "amd64", "arm64":
		return arch
	default:
		return "amd64"
	}
}

func (c *Controller) handleManifest(w http.ResponseWriter, r *http.Request) {
	if c.cfg.Dist == nil {
		writeErr(w, http.StatusNotFound, "未配置 agent 二进制目录")
		return
	}
	a, ok := c.cfg.Dist.Latest(archOf(r))
	if !ok {
		writeErr(w, http.StatusNotFound, "没有该架构的 agent 二进制")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version": a.Version,
		"arch":    a.Arch,
		"size":    a.Size,
		"sha256":  a.SHA256,
		"path":    "/api/agent/v1/binary?arch=" + a.Arch,
	})
}

// handleBinary 下发二进制。http.ServeFile 自带 Range 支持（断点续传）。
func (c *Controller) handleBinary(w http.ResponseWriter, r *http.Request) {
	if c.cfg.Dist == nil {
		writeErr(w, http.StatusNotFound, "未配置 agent 二进制目录")
		return
	}
	a, ok := c.cfg.Dist.Latest(archOf(r))
	if !ok {
		writeErr(w, http.StatusNotFound, "没有该架构的 agent 二进制")
		return
	}
	w.Header().Set("X-Checksum-SHA256", a.SHA256)
	w.Header().Set("X-Agent-Version", a.Version)
	w.Header().Set("Content-Type", "application/vnd.microsoft.portable-executable")
	w.Header().Set("Content-Disposition", `attachment; filename="`+agentdist.Filename(a.Version, a.Arch)+`"`)
	http.ServeFile(w, r, a.Path)
}

type statusReq struct {
	AgentID      string              `json:"agentId"`
	AgentVersion string              `json:"agentVersion"`
	Arch         string              `json:"arch,omitempty"` // runtime.GOARCH，旧版 agent 不发
	SSHOK        bool                `json:"sshOk"`
	Sites        []agents.SiteStatus `json:"sites"`
}

func (c *Controller) handleStatus(w http.ResponseWriter, r *http.Request) {
	var req statusReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	if strings.TrimSpace(req.AgentID) == "" {
		writeErr(w, http.StatusBadRequest, "缺少 agentId")
		return
	}

	c.agents.SetStatus(agents.Status{
		AgentID: req.AgentID,
		Version: req.AgentVersion,
		Arch:    req.Arch,
		SSHOK:   req.SSHOK,
		Remote:  clientIP(r),
		Sites:   req.Sites,
	})

	// 手动更新完成：上报版本追平目标版本，清掉请求（网页上"已请求"消失）。
	if c.updates != nil {
		if u, ok := c.updates.Get(req.AgentID); ok && u.TargetVersion != "" &&
			agentdist.CompareVersions(req.AgentVersion, u.TargetVersion) >= 0 {
			_ = c.updates.Delete(req.AgentID)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type registerReq struct {
	AgentID     string `json:"agentId"`
	Label       string `json:"label"`
	Fingerprint string `json:"fingerprint"`
	PublicKey   string `json:"publicKey"`
	Version     string `json:"version"`
}

// handleRegister 登记 agent 并把公钥写进 A 上的 authorized_keys。
// portal 就跑在 A 上，所以这里是一次本地文件写入，不需要额外通道。
func (c *Controller) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req registerReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	req.AgentID = strings.TrimSpace(req.AgentID)
	if req.AgentID == "" {
		writeErr(w, http.StatusBadRequest, "缺少 agentId")
		return
	}
	if !validPublicKey(req.PublicKey) {
		writeErr(w, http.StatusBadRequest, "publicKey 必须是 OpenSSH 格式的单行公钥")
		return
	}

	agent, err := c.agents.Register(agents.Agent{
		ID:          req.AgentID,
		Label:       strings.TrimSpace(req.Label),
		Fingerprint: strings.TrimSpace(req.Fingerprint),
		PublicKey:   strings.TrimSpace(req.PublicKey),
		Version:     req.Version,
		RemoteAddr:  clientIP(r),
	}, req.Fingerprint)
	if errors.Is(err, agents.ErrConflict) {
		writeErr(w, http.StatusConflict,
			"agentId 已被另一台机器占用（典型原因：Windows 镜像克隆）。请用 --agent-id 指定唯一名字后重装")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	if err := c.syncAuthorizedKeys(); err != nil {
		c.log.Error("同步 authorized_keys 失败", "err", err, "path", c.cfg.AuthorizedKeysPath)
		writeErr(w, http.StatusInternalServerError, "公钥已记录，但写入 authorized_keys 失败: "+err.Error())
		return
	}

	c.log.Info("agent 已登记", "agentId", agent.ID, "label", agent.Label, "remote", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "agentId": agent.ID})
}

// syncAuthorizedKeys 用登记表整体重写 authorized_keys 的"托管段"。
// 用标记包裹，保留手工添加的行（避免把运维自己加的密钥冲掉）。
func (c *Controller) syncAuthorizedKeys() error {
	if c.cfg.AuthorizedKeysPath == "" {
		return nil
	}
	c.keysMu.Lock()
	defer c.keysMu.Unlock()

	const (
		begin = "# BEGIN intranet-portal managed"
		end   = "# END intranet-portal managed"
	)

	var block strings.Builder
	block.WriteString(begin + " (do not edit)\n")
	for _, a := range c.agents.PublicKeys() {
		// restrict + port-forwarding：只能做端口转发，不能开 shell；
		// command="/bin/false" 用来堵住"无 pty 执行命令"这条路（restrict 本身不禁）。
		fmt.Fprintf(&block, "restrict,port-forwarding,command=\"/bin/false\" %s intranet-agent:%s\n",
			a.PublicKey, a.ID)
	}
	block.WriteString(end + "\n")

	existing, err := os.ReadFile(c.cfg.AuthorizedKeysPath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}

	var kept []string
	inside := false
	for _, line := range strings.Split(string(existing), "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, begin):
			inside = true
		case strings.HasPrefix(trimmed, end):
			inside = false
		case inside:
			// 托管段旧内容丢弃
		case trimmed != "":
			kept = append(kept, line)
		}
	}

	out := strings.Join(kept, "\n")
	if out != "" {
		out += "\n"
	}
	out += block.String()

	// 0o644 + 属主对齐目录属主：sshd 是以 tunnel 身份去读这个文件的，
	// root:root 0600 会让它直接报 "Could not open ... Permission denied"，
	// 表现为 agent 侧 "unable to authenticate ... [none publickey]"。
	return writeFileAtomic(c.cfg.AuthorizedKeysPath, []byte(out), 0o644)
}

func validPublicKey(key string) bool {
	key = strings.TrimSpace(key)
	if key == "" || strings.ContainsAny(key, "\r\n") {
		return false
	}
	fields := strings.Fields(key)
	if len(fields) < 2 {
		return false
	}
	return strings.HasPrefix(fields[0], "ssh-") || strings.HasPrefix(fields[0], "ecdsa-")
}

func clientIP(r *http.Request) string {
	if v := r.Header.Get("CF-Connecting-IP"); v != "" {
		return v
	}
	host := r.RemoteAddr
	if i := strings.LastIndex(host, ":"); i > 0 {
		host = host[:i]
	}
	return host
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".authorized_keys-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, perm); err != nil {
		return err
	}
	// 临时文件是 root 创建的；宿主机上 sshd 用 tunnel 身份读不到 root:root 的文件，
	// 所以把属主/属组对齐到目录（安装脚本会把目录 chown 给 tunnel）。
	if di, err := os.Stat(dir); err == nil {
		if err := chownLike(name, di); err != nil {
			return fmt.Errorf("调整 %s 的属主失败: %w", name, err)
		}
	}
	return os.Rename(name, path)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
