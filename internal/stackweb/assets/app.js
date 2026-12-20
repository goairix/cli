(() => {
  "use strict";

  const I18N = {
    zh: {
      "nav.overview": "总览",
      "nav.logs": "实时日志",
      "nav.topology": "路由与拓扑",
      "nav.middlewares": "中间件",
      "nav.env": "环境变量",
      "nav.check": "巡检与 Go",
      "sidebar.workspace": "工作区目录",
      "action.up": "启动工作区",
      "action.down": "全部停止",
      "action.auto": "自动刷新",
      "action.refresh": "刷新",
      "action.viewDetails": "查看详情 →",
      "action.lastOutput": "查看最近输出",
      "action.start": "启动",
      "action.restart": "重启",
      "action.stop": "停止",
      "action.logs": "日志",
      "action.env": "环境",
      "action.copy": "复制",
      "action.openConsole": "打开控制台 ↗",
      "overview.workloads": "服务与托管网关",
      "overview.workloadsSub": "实时监控进程、端口、路由与 Git 状态，一键启停或重编译重启",
      "overview.infraQuick": "本地 / 外部中间件快览",
      "overview.infraQuickSub": "底座组件健康状态与 Web 控制台快捷入口",
      "col.name": "名称",
      "col.status": "状态",
      "col.ports": "端口 / 监听",
      "col.route": "路由 / 模式",
      "col.git": "Git 分支",
      "col.actions": "操作",
      "col.gatewayUrl": "网关路径",
      "col.service": "目标服务",
      "col.upstream": "直连上游",
      "col.caller": "调用方",
      "col.clientKey": "Client Key",
      "col.callee": "目标服务",
      "col.endpoint": "地址 / 发现",
      "col.key": "变量名",
      "col.value": "值",
      "logs.search": "过滤关键字…",
      "logs.allLevels": "全部级别",
      "logs.pause": "暂停滚动",
      "logs.resume": "恢复滚动",
      "logs.clear": "清空",
      "logs.copy": "复制",
      "logs.download": "下载",
      "topology.graphTitle": "服务调用拓扑图",
      "topology.graphSub": "展示 HTTP 网关入口、服务路由分发、gRPC 跨服务调用与中间件依赖（点击服务节点可跳转日志）",
      "topology.httpRoutes": "HTTP 网关路由表",
      "topology.grpcEdges": "gRPC 调用关系",
      "topology.endpoints": "服务直连端点",
      "env.title": "服务运行参数与环境变量",
      "env.search": "搜索变量…",
      "env.showSecrets": "显示敏感值",
      "env.hideSecrets": "隐藏敏感值",
      "env.copyShell": "复制 export",
      "check.title": "工作区巡检（DDD 分层 / 模板版本 / 依赖漂移）",
      "check.sub": "等价于 goairix stack check，按需执行完整架构与治理检查",
      "check.run": "运行巡检",
      "go.title": "Go 工具链状态与已发现 SDK",
      "go.sub": "等价于 goairix stack go status 与 goairix stack go list",
      "kpi.services": "业务服务",
      "kpi.gateway": "托管 HTTP 网关",
      "kpi.infra": "中间件底座",
      "kpi.routes": "HTTP 路由 / gRPC",
      "status.ready": "就绪",
      "status.running": "运行中",
      "status.stopped": "已停止",
      "status.pending": "待克隆",
      "status.disabled": "未启用",
      "status.starting": "启动中…",
      "status.restarting": "重启中…",
      "status.stopping": "停止中…",
      "status.connected": "在线",
      "status.offline": "断开",
      "msg.copied": "已复制到剪贴板",
      "msg.noWorkloads": "尚未配置任何服务或托管网关",
      "msg.noInfra": "当前工作区未启用任何中间件",
      "msg.noRoutes": "暂无 HTTP 路由配置",
      "msg.noGrpc": "暂无跨服务 gRPC 调用关系",
      "msg.noEndpoints": "暂无服务端点",
      "msg.clickCheck": "点击右上角「运行巡检」以检查全工作区 DDD 分层、模板与依赖漂移。",
      "msg.checking": "正在执行工作区巡检…",
      "msg.checkPass": "巡检通过：所有服务均符合 DDD 分层与 go.mod 规范",
      "msg.checkFail": "巡检发现问题：请查看下方明细",
      "msg.confirmDown": "确认停止整个工作区的所有服务与本地中间件容器吗？",
      "msg.sseConnected": "SSE 实时日志流已连接",
      "msg.sseReconnecting": "日志流重连中…",
      "msg.noLogsYet": "暂无日志输出，等待进程产生日志…"
    },
    en: {
      "nav.overview": "Overview",
      "nav.logs": "Live Logs",
      "nav.topology": "Topology & Routes",
      "nav.middlewares": "Middlewares",
      "nav.env": "Environment",
      "nav.check": "Check & Go",
      "sidebar.workspace": "Workspace Root",
      "action.up": "Start Stack",
      "action.down": "Stop All",
      "action.auto": "Auto",
      "action.refresh": "Refresh",
      "action.viewDetails": "View Details →",
      "action.lastOutput": "Last Output",
      "action.start": "Start",
      "action.restart": "Restart",
      "action.stop": "Stop",
      "action.logs": "Logs",
      "action.env": "Env",
      "action.copy": "Copy",
      "action.openConsole": "Open Console ↗",
      "overview.workloads": "Services & Managed Gateway",
      "overview.workloadsSub": "Monitor live processes, ports, routes, and Git status with one-click start/restart/stop",
      "overview.infraQuick": "Local & External Middlewares",
      "overview.infraQuickSub": "Infrastructure readiness and web console quick links",
      "col.name": "Name",
      "col.status": "Status",
      "col.ports": "Ports / Listen",
      "col.route": "Route / Mode",
      "col.git": "Git Branch",
      "col.actions": "Actions",
      "col.gatewayUrl": "Gateway URL",
      "col.service": "Service",
      "col.upstream": "Upstream",
      "col.caller": "Caller",
      "col.clientKey": "Client Key",
      "col.callee": "Target",
      "col.endpoint": "Endpoint / Discovery",
      "col.key": "Variable",
      "col.value": "Value",
      "logs.search": "Filter keyword…",
      "logs.allLevels": "All levels",
      "logs.pause": "Pause",
      "logs.resume": "Resume",
      "logs.clear": "Clear",
      "logs.copy": "Copy",
      "logs.download": "Download",
      "topology.graphTitle": "Service Architecture & Call Graph",
      "topology.graphSub": "HTTP gateway ingress, service routes, gRPC edges, and middlewares (click any service to open logs)",
      "topology.httpRoutes": "Gateway HTTP Routes",
      "topology.grpcEdges": "gRPC Call Topology",
      "topology.endpoints": "Direct Service Endpoints",
      "env.title": "Launch Arguments & Environment",
      "env.search": "Filter variables…",
      "env.showSecrets": "Reveal Secrets",
      "env.hideSecrets": "Hide Secrets",
      "env.copyShell": "Copy export",
      "check.title": "Workspace Check (DDD / Template / Dep Drift)",
      "check.sub": "Equivalent to `goairix stack check` — run on demand",
      "check.run": "Run Check",
      "go.title": "Go Toolchain & Discovered SDKs",
      "go.sub": "Equivalent to `goairix stack go status` and `goairix stack go list`",
      "kpi.services": "Services",
      "kpi.gateway": "Managed Gateway",
      "kpi.infra": "Middlewares",
      "kpi.routes": "HTTP Routes / gRPC",
      "status.ready": "Ready",
      "status.running": "Running",
      "status.stopped": "Stopped",
      "status.pending": "Pending Clone",
      "status.disabled": "Disabled",
      "status.starting": "Starting…",
      "status.restarting": "Restarting…",
      "status.stopping": "Stopping…",
      "status.connected": "Connected",
      "status.offline": "Offline",
      "msg.copied": "Copied to clipboard",
      "msg.noWorkloads": "No services or gateway configured yet",
      "msg.noInfra": "No middlewares enabled in this workspace",
      "msg.noRoutes": "No HTTP routes configured",
      "msg.noGrpc": "No cross-service gRPC edges",
      "msg.noEndpoints": "No service endpoints",
      "msg.clickCheck": "Click \"Run Check\" to inspect DDD layering, templates, and dependency drift.",
      "msg.checking": "Running workspace check…",
      "msg.checkPass": "Workspace check passed: all services comply with DDD and go.mod rules",
      "msg.checkFail": "Workspace check found issues — inspect details below",
      "msg.confirmDown": "Stop all running workspace services and local middleware containers?",
      "msg.sseConnected": "SSE log stream connected",
      "msg.sseReconnecting": "Reconnecting log stream…",
      "msg.noLogsYet": "No logs yet — waiting for output…"
    }
  };

  const TAG_COLORS = ["#38bdf8", "#4ade80", "#facc15", "#c084fc", "#fb923c", "#2dd4bf", "#f472b6"];

  const state = {
    lang: "zh",
    theme: localStorage.getItem("goairix_theme") || "dark",
    view: "overview",
    connected: true,
    autoRefresh: true,
    timer: null,
    meta: null,
    overview: null,
    envCache: {},
    envTarget: "",
    envMasked: true,
    checkResult: null,
    goData: null,
    lastOutput: null,
    logsTarget: "all",
    logsFollow: true,
    logsBuffer: [],
    logsSource: null,
    logsSearch: "",
    logsLevel: "all",
    revealedCreds: {}
  };

  const $ = (id) => document.getElementById(id);

  function t(key) {
    return (I18N[state.lang] && I18N[state.lang][key]) || I18N.en[key] || key;
  }

  function esc(str) {
    if (str === null || str === undefined) return "";
    return String(str)
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;")
      .replace(/'/g, "&#39;");
  }

  function stripAnsi(s) {
    return String(s).replace(/\x1b\[[0-9;]*[A-Za-z]/g, "");
  }

  function tagColor(name) {
    let h = 0;
    for (let i = 0; i < name.length; i++) h = (h * 31 + name.charCodeAt(i)) >>> 0;
    return TAG_COLORS[h % TAG_COLORS.length];
  }

  function applyTheme() {
    document.documentElement.setAttribute("data-theme", state.theme);
    localStorage.setItem("goairix_theme", state.theme);
  }

  function applyI18n() {
    document.querySelectorAll("[data-i18n]").forEach((el) => {
      el.textContent = t(el.getAttribute("data-i18n"));
    });
    document.querySelectorAll("[data-i18n-placeholder]").forEach((el) => {
      el.setAttribute("placeholder", t(el.getAttribute("data-i18n-placeholder")));
    });
    $("btn-lang").textContent = state.lang === "zh" ? "EN" : "中文";
    $("btn-logs-follow").textContent = state.logsFollow ? t("logs.pause") : t("logs.resume");
    $("btn-env-mask").textContent = state.envMasked ? t("env.showSecrets") : t("env.hideSecrets");
  }

  function toast(msg, kind = "info") {
    const el = document.createElement("div");
    el.className = `toast ${kind}`;
    el.textContent = msg;
    $("toast-stack").appendChild(el);
    setTimeout(() => el.remove(), 4200);
  }

  async function copyText(text) {
    try {
      await navigator.clipboard.writeText(text);
      toast(t("msg.copied"), "ok");
    } catch {
      const ta = document.createElement("textarea");
      ta.value = text;
      document.body.appendChild(ta);
      ta.select();
      document.execCommand("copy");
      ta.remove();
      toast(t("msg.copied"), "ok");
    }
  }

  async function apiGet(path) {
    const sep = path.includes("?") ? "&" : "?";
    const res = await fetch(`${path}${sep}lang=${encodeURIComponent(state.lang)}`, { cache: "no-store" });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(data.error || `HTTP ${res.status}`);
    }
    return data;
  }

  async function apiPost(path, body = {}) {
    const res = await fetch(`${path}?lang=${encodeURIComponent(state.lang)}`, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "X-Goairix-Request": "1"
      },
      body: JSON.stringify(body)
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      const err = new Error(data.error || `HTTP ${res.status}`);
      err.output = data.output || "";
      throw err;
    }
    return data;
  }

  function showOutputModal(title, body) {
    $("output-modal-title").textContent = title;
    $("output-modal-body").textContent = stripAnsi(body || "(no output)");
    $("output-modal").hidden = false;
  }

  function setView(viewName) {
    state.view = viewName;
    document.querySelectorAll(".nav-item").forEach((b) => {
      b.classList.toggle("active", b.getAttribute("data-view") === viewName);
    });
    document.querySelectorAll(".view").forEach((v) => {
      v.classList.toggle("active", v.id === `view-${viewName}`);
    });
    if (viewName === "logs") {
      connectLogStream();
    } else {
      disconnectLogStream();
    }
    if (viewName === "env") {
      ensureEnvLoaded();
    }
    if (viewName === "check") {
      loadGoToolchain();
      renderCheckView();
    }
    if (viewName === "topology") {
      renderTopologyView();
    }
  }

  function infraEntries(infra) {
    if (!infra) return [];
    const list = [];
    if (infra.etcd_endpoint) {
      list.push({
        key: "etcd",
        label: "etcd",
        endpoint: infra.etcd_endpoint,
        ready: !!infra.etcd_ready,
        external: false,
        uiUrl: infra.ui_enabled ? infra.ui_url : "",
        uiReady: !!infra.ui_ready,
        consoleName: "etcd"
      });
    }
    const map = [
      ["postgres", "PostgreSQL", infra.postgres],
      ["mysql", "MySQL", infra.mysql],
      ["redis", "Redis", infra.redis],
      ["rabbitmq", "RabbitMQ", infra.rabbitmq],
      ["minio", "MinIO", infra.minio]
    ];
    for (const [key, label, item] of map) {
      if (!item) continue;
      list.push({
        key,
        label,
        endpoint: item.endpoint,
        ready: !!item.ready,
        external: !!item.external,
        uiUrl: item.ui_url || "",
        uiReady: !!item.ui_ready,
        consoleName: key
      });
    }
    return list;
  }

  function setConnectionStatus(ok) {
    state.connected = ok;
    const pill = $("live-status-pill");
    pill.className = `pill ${ok ? "pill-green" : "pill-red"}`;
    $("live-status-text").textContent = ok ? t("status.connected") : t("status.offline");
  }

  async function refreshOverview() {
    try {
      const data = await apiGet("/api/overview");
      state.overview = data;
      setConnectionStatus(true);
      $("ws-name").textContent = data.status.name || "stack";
      $("ws-root-path").textContent = data.status.root || "-";
      $("ws-root-path").title = data.status.root || "";
      $("last-updated").textContent = new Date().toLocaleTimeString();

      renderBadges();
      renderOverviewView();
      renderMiddlewaresView();
      renderLogsTargetPills();
      syncEnvTargetSelect();
      if (state.view === "topology") {
        renderTopologyView();
      }
    } catch (err) {
      setConnectionStatus(false);
      console.error("overview failed:", err);
    }
  }

  function renderBadges() {
    const ov = state.overview;
    if (!ov) return;
    const svcCount = (ov.status.services || []).length + (ov.status.gateway ? 1 : 0);
    const routeCount = (ov.routes.http_routes || []).length;
    const infraCount = infraEntries(ov.status.infra).length;
    $("badge-services").textContent = String(svcCount);
    $("badge-routes").textContent = String(routeCount);
    $("badge-infra").textContent = String(infraCount);
  }

  function renderStatusPill(running, ready, pending, op) {
    if (op) {
      return `<span class="pill pill-amber"><span class="status-dot"></span>${esc(t("status." + op) || op)}</span>`;
    }
    if (pending) {
      return `<span class="pill pill-purple"><span class="status-dot"></span>${esc(t("status.pending"))}</span>`;
    }
    if (running && ready) {
      return `<span class="pill pill-green"><span class="status-dot"></span>${esc(t("status.ready"))}</span>`;
    }
    if (running) {
      return `<span class="pill pill-amber"><span class="status-dot"></span>${esc(t("status.running"))}</span>`;
    }
    return `<span class="pill pill-muted"><span class="status-dot"></span>${esc(t("status.stopped"))}</span>`;
  }

  function renderOverviewView() {
    const ov = state.overview;
    if (!ov) return;
    const services = ov.status.services || [];
    const gw = ov.status.gateway;
    const ops = ov.active_ops || {};
    const wsBusy = !!ops._workspace;

    const readySvc = services.filter((s) => s.running && s.ready).length;
    const runningSvc = services.filter((s) => s.running).length;
    const infras = infraEntries(ov.status.infra);
    const readyInfra = infras.filter((x) => x.ready).length;
    const httpCount = (ov.routes.http_routes || []).length;
    const grpcCount = (ov.routes.grpc_edges || []).length;

    $("btn-stack-up").disabled = wsBusy;
    $("btn-stack-down").disabled = wsBusy;

    $("kpi-grid").innerHTML = `
      <div class="kpi-card">
        <div class="kpi-label">${esc(t("kpi.services"))}</div>
        <div class="kpi-value">${readySvc} / ${services.length}</div>
        <div class="kpi-sub">${runningSvc} running</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label">${esc(t("kpi.gateway"))}</div>
        <div class="kpi-value">${gw ? (gw.running && gw.ready ? esc(t("status.ready")) : gw.running ? esc(t("status.running")) : esc(t("status.stopped"))) : esc(t("status.disabled"))}</div>
        <div class="kpi-sub">${gw ? esc(gw.listen + " · " + gw.discovery) : "-"}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label">${esc(t("kpi.infra"))}</div>
        <div class="kpi-value">${readyInfra} / ${infras.length}</div>
        <div class="kpi-sub">${infras.map((x) => x.key).join(", ") || "-"}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label">${esc(t("kpi.routes"))}</div>
        <div class="kpi-value">${httpCount} / ${grpcCount}</div>
        <div class="kpi-sub">${gw && ov.routes.gateway_route_prefix ? "prefix " + esc(ov.routes.gateway_route_prefix) : "direct"}</div>
      </div>
    `;

    const rows = [];
    if (gw) {
      const op = ops.gateway || (wsBusy ? ops._workspace : "");
      const disabled = !!op || wsBusy;
      const gitText = gw.git_branch
        ? `<span class="mono">${esc(gw.git_branch)}</span>${gw.git_dirty ? ' <span class="pill pill-amber">dirty</span>' : ""}`
        : '<span class="mono-sm">-</span>';
      rows.push(`
        <tr>
          <td>
            <div class="workload-name">
              <span>gateway</span>
              <span class="pill pill-blue">HTTP GW</span>
            </div>
            <div class="workload-sub">${esc(gw.path)}</div>
          </td>
          <td>
            ${renderStatusPill(gw.running, gw.ready, gw.pending_clone, op)}
            ${gw.pid ? `<div class="workload-sub">PID ${gw.pid}</div>` : ""}
          </td>
          <td>
            <div class="port-chips">
              <span class="port-chip"><span>HTTP</span>${esc(gw.listen)}</span>
            </div>
          </td>
          <td>
            <div class="mono">${esc(ov.routes.gateway_route_prefix || "/")}</div>
            <div class="workload-sub">${esc(gw.discovery)} · cfg:${esc(gw.config_mode)}</div>
          </td>
          <td>${gitText}</td>
          <td class="text-right">
            <div class="row-actions">
              ${!gw.running
                ? `<button class="btn btn-xs btn-primary" data-op="start" data-target="gateway" ${disabled ? "disabled" : ""}>${esc(t("action.start"))}</button>`
                : `<button class="btn btn-xs" data-op="restart" data-target="gateway" ${disabled ? "disabled" : ""}>${esc(t("action.restart"))}</button>
                   <button class="btn btn-xs btn-danger-ghost" data-op="stop" data-target="gateway" ${disabled ? "disabled" : ""}>${esc(t("action.stop"))}</button>`
              }
              <button class="btn btn-xs btn-ghost" data-open-logs="gateway">${esc(t("action.logs"))}</button>
              <button class="btn btn-xs btn-ghost" data-open-env="gateway">${esc(t("action.env"))}</button>
            </div>
          </td>
        </tr>
      `);
    }

    for (const svc of services) {
      const op = ops[svc.alias] || (wsBusy ? ops._workspace : "");
      const disabled = !!op || wsBusy;
      const ports = [];
      if (svc.ports && svc.ports.http) ports.push(`<span class="port-chip"><span>HTTP</span>:${svc.ports.http}</span>`);
      if (svc.ports && svc.ports.grpc) ports.push(`<span class="port-chip"><span>gRPC</span>:${svc.ports.grpc}</span>`);
      if (svc.ports && svc.ports.ws) ports.push(`<span class="port-chip"><span>WS</span>:${svc.ports.ws}</span>`);
      if (svc.ports && svc.ports.health) ports.push(`<span class="port-chip"><span>HP</span>:${svc.ports.health}</span>`);
      const gitText = svc.git_branch
        ? `<span class="mono">${esc(svc.git_branch)}</span>${svc.git_dirty ? ' <span class="pill pill-amber">dirty</span>' : ""}`
        : '<span class="mono-sm">-</span>';
      rows.push(`
        <tr>
          <td>
            <div class="workload-name">
              <span>${esc(svc.alias)}</span>
              ${svc.app_name && svc.app_name !== svc.alias ? `<span class="mono-sm">(${esc(svc.app_name)})</span>` : ""}
            </div>
            <div class="workload-sub">${esc(svc.path)}</div>
          </td>
          <td>
            ${renderStatusPill(svc.running, svc.ready, svc.pending_clone, op)}
            ${svc.pid ? `<div class="workload-sub">PID ${svc.pid}</div>` : ""}
          </td>
          <td><div class="port-chips">${ports.join("") || '<span class="mono-sm">-</span>'}</div></td>
          <td>
            <div class="mono">${esc(svc.route || "-")}</div>
            <div class="workload-sub">cfg:${esc(svc.config_mode || "local")}</div>
          </td>
          <td>${gitText}</td>
          <td class="text-right">
            <div class="row-actions">
              ${!svc.running
                ? `<button class="btn btn-xs btn-primary" data-op="start" data-target="${esc(svc.alias)}" ${disabled ? "disabled" : ""}>${esc(t("action.start"))}</button>`
                : `<button class="btn btn-xs" data-op="restart" data-target="${esc(svc.alias)}" ${disabled ? "disabled" : ""}>${esc(t("action.restart"))}</button>
                   <button class="btn btn-xs btn-danger-ghost" data-op="stop" data-target="${esc(svc.alias)}" ${disabled ? "disabled" : ""}>${esc(t("action.stop"))}</button>`
              }
              <button class="btn btn-xs btn-ghost" data-open-logs="${esc(svc.alias)}">${esc(t("action.logs"))}</button>
              <button class="btn btn-xs btn-ghost" data-open-env="${esc(svc.alias)}">${esc(t("action.env"))}</button>
            </div>
          </td>
        </tr>
      `);
    }

    $("workloads-tbody").innerHTML = rows.length
      ? rows.join("")
      : `<tr><td colspan="6" class="empty-state">${esc(t("msg.noWorkloads"))}</td></tr>`;

    // Quick infra strip
    if (!infras.length) {
      $("overview-infra-strip").innerHTML = `<div class="empty-state">${esc(t("msg.noInfra"))}</div>`;
    } else {
      $("overview-infra-strip").innerHTML = infras.map((it) => `
        <div class="infra-chip">
          <div>
            <div class="infra-chip-title">
              <span class="pill ${it.ready ? "pill-green" : "pill-muted"}"><span class="status-dot"></span>${esc(it.label)}</span>
              ${it.external ? '<span class="pill pill-purple">ext</span>' : ""}
            </div>
            <div class="infra-chip-ep">${esc(it.endpoint)}</div>
          </div>
          ${it.uiUrl ? `<a class="btn btn-xs btn-ghost" href="${esc(it.uiUrl)}" target="_blank" rel="noopener">UI ↗</a>` : ""}
        </div>
      `).join("");
    }
  }

  async function runAction(action, target = "") {
    if (action === "down" && !confirm(t("msg.confirmDown"))) {
      return;
    }
    const label = target ? `${action} ${target}` : `stack ${action}`;
    toast(`${label}…`, "info");
    try {
      let res;
      if (action === "up") res = await apiPost("/api/actions/up", {});
      else if (action === "down") res = await apiPost("/api/actions/down", { clean: false });
      else if (action === "start") res = await apiPost("/api/actions/start", { target });
      else if (action === "restart") res = await apiPost("/api/actions/restart", { target });
      else if (action === "stop") res = await apiPost("/api/actions/stop", { target });
      state.lastOutput = { title: label, body: res.output || "OK" };
      $("btn-open-output").hidden = false;
      toast(`${label} ✓`, "ok");
      await refreshOverview();
    } catch (err) {
      state.lastOutput = { title: `${label} (failed)`, body: (err.output ? err.output + "\n\n" : "") + err.message };
      $("btn-open-output").hidden = false;
      toast(`${label}: ${err.message}`, "err");
      if (err.output) {
        showOutputModal(state.lastOutput.title, state.lastOutput.body);
      }
      await refreshOverview();
    }
  }

  /* ======================== LOGS (SSE) ======================== */
  function getAvailableLogTargets() {
    const targets = ["all"];
    const ov = state.overview;
    if (!ov) return targets;
    if (ov.status.gateway) targets.push("gateway");
    for (const s of ov.status.services || []) targets.push(s.alias);
    for (const inf of infraEntries(ov.status.infra)) {
      if (!inf.external) {
        targets.push(inf.key);
        if (inf.key === "etcd" && ov.status.infra && ov.status.infra.ui_enabled) {
          targets.push("etcd-manager");
        }
      }
    }
    return targets;
  }

  function renderLogsTargetPills() {
    const targets = getAvailableLogTargets();
    if (!targets.includes(state.logsTarget)) {
      state.logsTarget = "all";
    }
    $("logs-target-pills").innerHTML = targets.map((tg) => `
      <button class="target-pill ${tg === state.logsTarget ? "active" : ""}" data-log-target="${esc(tg)}">${esc(tg)}</button>
    `).join("");
  }

  function connectLogStream() {
    disconnectLogStream();
    state.logsBuffer = [];
    renderLogsViewport();
    $("logs-conn-state").textContent = `${state.logsTarget} · connecting…`;
    $("logs-live-dot").hidden = false;

    const url = `/api/logs/stream?target=${encodeURIComponent(state.logsTarget)}&tail=250`;
    const es = new EventSource(url);
    state.logsSource = es;

    es.addEventListener("ready", () => {
      $("logs-conn-state").textContent = `${state.logsTarget} · ${t("msg.sseConnected")}`;
    });
    es.addEventListener("log", (ev) => {
      try {
        const entry = JSON.parse(ev.data);
        state.logsBuffer.push(entry);
        if (state.logsBuffer.length > 3000) {
          state.logsBuffer.splice(0, state.logsBuffer.length - 3000);
        }
        appendLogIfMatches(entry);
      } catch {
        // ignore malformed event
      }
    });
    es.onerror = () => {
      $("logs-conn-state").textContent = `${state.logsTarget} · ${t("msg.sseReconnecting")}`;
    };
  }

  function disconnectLogStream() {
    if (state.logsSource) {
      state.logsSource.close();
      state.logsSource = null;
    }
    $("logs-live-dot").hidden = true;
  }

  function logMatchesFilter(entry) {
    if (state.logsLevel !== "all" && entry.level !== state.logsLevel) return false;
    if (state.logsSearch) {
      const q = state.logsSearch.toLowerCase();
      if (!entry.line.toLowerCase().includes(q) && !entry.target.toLowerCase().includes(q)) return false;
    }
    return true;
  }

  function buildLogLineEl(entry) {
    const div = document.createElement("div");
    div.className = `log-line lvl-${entry.level || "info"}`;
    const tag = document.createElement("span");
    tag.className = "log-tag";
    tag.style.color = tagColor(entry.target || "log");
    tag.textContent = `[${entry.target}]`;
    const msg = document.createElement("span");
    msg.textContent = stripAnsi(entry.line || "");
    div.appendChild(tag);
    div.appendChild(msg);
    return div;
  }

  function appendLogIfMatches(entry) {
    const vp = $("logs-viewport");
    if (!logMatchesFilter(entry)) {
      updateLogCount();
      return;
    }
    if (vp.querySelector(".empty-state")) {
      vp.innerHTML = "";
    }
    vp.appendChild(buildLogLineEl(entry));
    if (vp.childElementCount > 3000) {
      vp.removeChild(vp.firstElementChild);
    }
    if (state.logsFollow) {
      vp.scrollTop = vp.scrollHeight;
    }
    updateLogCount();
  }

  function renderLogsViewport() {
    const vp = $("logs-viewport");
    const filtered = state.logsBuffer.filter(logMatchesFilter);
    vp.innerHTML = "";
    if (!filtered.length) {
      vp.innerHTML = `<div class="empty-state">${esc(t("msg.noLogsYet"))}</div>`;
    } else {
      const frag = document.createDocumentFragment();
      for (const e of filtered) frag.appendChild(buildLogLineEl(e));
      vp.appendChild(frag);
      if (state.logsFollow) {
        vp.scrollTop = vp.scrollHeight;
      }
    }
    updateLogCount();
  }

  function updateLogCount() {
    const shown = state.logsBuffer.filter(logMatchesFilter).length;
    $("logs-line-count").textContent = `${shown} / ${state.logsBuffer.length} lines`;
  }

  /* ======================== TOPOLOGY & ROUTES ======================== */
  function renderTopologyView() {
    const ov = state.overview;
    if (!ov) return;
    const routes = ov.routes || {};
    const services = ov.status.services || [];
    const gw = ov.status.gateway;
    const infras = infraEntries(ov.status.infra);

    // Build SVG architecture graph
    const wrap = $("topology-svg-wrap");
    const svcCount = services.length;
    const infCount = infras.length;
    const maxRows = Math.max(svcCount, infCount, 1);
    const rowH = 74;
    const svgH = Math.max(240, maxRows * rowH + 84);
    const svgW = 960;

    const colClientX = 20;
    const colGwX = 172;
    const colSvcX = 450;
    const colInfX = 742;

    const nodeW = 160;
    const svcW = 192;
    const nodeH = 48;

    const centerY = svgH / 2 - nodeH / 2;
    const parts = [];

    parts.push(`<svg viewBox="0 0 ${svgW} ${svgH}" width="${svgW}" height="${svgH}" xmlns="http://www.w3.org/2000/svg">`);
    parts.push(`
      <defs>
        <marker id="arrow-http" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
          <path d="M 0 1 L 10 5 L 0 9 z" fill="#38bdf8" />
        </marker>
        <marker id="arrow-grpc" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
          <path d="M 0 1 L 10 5 L 0 9 z" fill="#a78bfa" />
        </marker>
        <marker id="arrow-inf" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="5" markerHeight="5" orient="auto-start-reverse">
          <path d="M 0 1 L 10 5 L 0 9 z" fill="#64748b" />
        </marker>
      </defs>
    `);

    const svcPos = {};
    const svcStartY = (svgH - (svcCount * rowH - 22)) / 2;
    services.forEach((s, i) => {
      svcPos[s.alias] = { x: colSvcX, y: svcStartY + i * rowH };
    });

    const infPos = {};
    const infStartY = (svgH - (infCount * rowH - 22)) / 2;
    infras.forEach((inf, i) => {
      infPos[inf.key] = { x: colInfX, y: infStartY + i * rowH };
    });

    // Edge: Client -> Gateway
    if (gw) {
      const x1 = colClientX + 108;
      const y1 = centerY + nodeH / 2;
      const x2 = colGwX - 2;
      parts.push(`<line class="topo-edge topo-http-edge" data-from="client" data-to="gateway" x1="${x1}" y1="${y1}" x2="${x2}" y2="${y1}" stroke="#38bdf8" stroke-width="1.8" marker-end="url(#arrow-http)" />`);
    }

    // Edges: Gateway -> Services (HTTP routes) with clean pill labels
    const httpRoutes = routes.http_routes || [];
    for (const r of httpRoutes) {
      const pos = svcPos[r.service];
      if (!gw || !pos) continue;
      const x1 = colGwX + nodeW;
      const y1 = centerY + nodeH / 2;
      const x2 = pos.x - 2;
      const y2 = pos.y + nodeH / 2;
      const cx = (x1 + x2) / 2;
      parts.push(`<path class="topo-edge topo-http-edge" data-from="gateway" data-to="${esc(r.service)}" d="M ${x1} ${y1} C ${cx} ${y1}, ${cx} ${y2}, ${x2} ${y2}" fill="none" stroke="#38bdf8" stroke-width="1.7" marker-end="url(#arrow-http)" />`);
      const label = r.prefix || "/";
      const lx = cx;
      const ly = (y1 + y2) / 2;
      const pillW = Math.max(46, label.length * 6.8 + 14);
      parts.push(`
        <g class="topo-edge topo-http-edge" data-from="gateway" data-to="${esc(r.service)}">
          <rect x="${(lx - pillW / 2).toFixed(1)}" y="${(ly - 10).toFixed(1)}" width="${pillW.toFixed(1)}" height="18" rx="9" fill="var(--bg-elevated)" stroke="rgba(56,189,248,0.45)" stroke-width="1" />
          <text x="${lx.toFixed(1)}" y="${(ly + 3).toFixed(1)}" text-anchor="middle" fill="#38bdf8" font-size="10.5" font-family="ui-monospace,monospace">${esc(label)}</text>
        </g>
      `);
    }

    // Edges: gRPC service-to-service (curved arcs on right side of service column)
    const grpcEdges = routes.grpc_edges || [];
    grpcEdges.forEach((e, idx) => {
      const from = svcPos[e.from];
      const to = svcPos[e.to];
      if (!from || !to) return;
      const x1 = from.x + svcW;
      const y1 = from.y + nodeH / 2 + 6;
      const x2 = to.x + svcW;
      const y2 = to.y + nodeH / 2 - 6;
      const bulge = 38 + idx * 16;
      parts.push(`<path class="topo-edge" data-from="${esc(e.from)}" data-to="${esc(e.to)}" d="M ${x1} ${y1} C ${x1 + bulge} ${y1}, ${x2 + bulge} ${y2}, ${x2 + 2} ${y2}" fill="none" stroke="#a78bfa" stroke-width="1.7" stroke-dasharray="4 3" marker-end="url(#arrow-grpc)" />`);
      parts.push(`<text class="topo-edge" data-from="${esc(e.from)}" data-to="${esc(e.to)}" x="${x1 + bulge - 4}" y="${(y1 + y2) / 2}" fill="#a78bfa" font-size="10" font-family="ui-monospace,monospace">gRPC:${esc(e.key)}</text>`);
    });

    // Real component-derived middleware dependency edges (Services & Gateway -> Middlewares)
    const infraEdges = ov.infra_edges || [];
    const infraEdgeColors = {
      etcd: "rgba(148,163,184,0.42)",
      postgres: "rgba(56,189,248,0.40)",
      mysql: "rgba(56,189,248,0.40)",
      redis: "rgba(248,113,113,0.42)",
      rabbitmq: "rgba(251,146,60,0.42)",
      minio: "rgba(167,139,250,0.42)"
    };
    for (const edge of infraEdges) {
      const targetPos = infPos[edge.to];
      if (!targetPos) continue;
      const stroke = infraEdgeColors[edge.to] || "rgba(148,163,184,0.38)";
      if (edge.from === "gateway" && gw) {
        // Draw a clean top arch from gateway to etcd so it doesn't cross service boxes
        const gx = colGwX + nodeW / 2;
        const gy = centerY;
        const tx = targetPos.x - 2;
        const ty = targetPos.y + nodeH / 2 - 6;
        const topY = Math.max(12, Math.min(svcStartY, infStartY) - 24);
        parts.push(`<path class="topo-edge topo-infra-edge" data-from="gateway" data-to="${esc(edge.to)}" d="M ${gx} ${gy} C ${gx} ${topY}, ${tx - 90} ${topY}, ${tx} ${ty}" fill="none" stroke="${stroke}" stroke-width="1.2" stroke-dasharray="3 3" marker-end="url(#arrow-inf)" />`);
        continue;
      }
      const fromPos = svcPos[edge.from];
      if (!fromPos) continue;
      const x1 = fromPos.x + svcW;
      const y1 = fromPos.y + nodeH / 2;
      const x2 = targetPos.x - 2;
      const y2 = targetPos.y + nodeH / 2;
      const dx = Math.max(40, (x2 - x1) * 0.48);
      parts.push(`<path class="topo-edge topo-infra-edge" data-from="${esc(edge.from)}" data-to="${esc(edge.to)}" d="M ${x1} ${y1} C ${x1 + dx} ${y1}, ${x2 - dx} ${y2}, ${x2} ${y2}" fill="none" stroke="${stroke}" stroke-width="1.25" stroke-dasharray="3 3" marker-end="url(#arrow-inf)" />`);
    }

    // Node: Client
    parts.push(`
      <g>
        <rect x="${colClientX}" y="${centerY}" width="108" height="${nodeH}" rx="8" fill="var(--bg-elevated)" stroke="var(--border-strong)" />
        <text x="${colClientX + 54}" y="${centerY + 21}" text-anchor="middle" fill="var(--text)" font-size="12" font-weight="600">Client</text>
        <text x="${colClientX + 54}" y="${centerY + 37}" text-anchor="middle" fill="var(--text-dim)" font-size="10.5" font-family="ui-monospace,monospace">HTTP / WS</text>
      </g>
    `);

    // Node: Gateway
    if (gw) {
      const dotColor = gw.running && gw.ready ? "#22c55e" : gw.running ? "#f59e0b" : "#64748b";
      parts.push(`
        <g class="topo-node" data-topo-id="gateway" data-open-logs="gateway">
          <rect x="${colGwX}" y="${centerY}" width="${nodeW}" height="${nodeH}" rx="8" fill="var(--bg-elevated)" stroke="#38bdf8" stroke-width="1.4" />
          <circle cx="${colGwX + 14}" cy="${centerY + 18}" r="4.5" fill="${dotColor}" />
          <text x="${colGwX + 26}" y="${centerY + 22}" fill="var(--text)" font-size="12.5" font-weight="700">gateway</text>
          <text x="${colGwX + 14}" y="${centerY + 38}" fill="var(--text-dim)" font-size="10.5" font-family="ui-monospace,monospace">${esc(gw.listen)}</text>
        </g>
      `);
    }

    // Nodes: Services
    for (const s of services) {
      const p = svcPos[s.alias];
      const dotColor = s.running && s.ready ? "#22c55e" : s.running ? "#f59e0b" : "#64748b";
      const portSummary = [
        s.ports && s.ports.http ? `:${s.ports.http}` : "",
        s.ports && s.ports.grpc ? `gRPC:${s.ports.grpc}` : ""
      ].filter(Boolean).join(" · ") || s.path;
      parts.push(`
        <g class="topo-node" data-topo-id="${esc(s.alias)}" data-open-logs="${esc(s.alias)}">
          <rect x="${p.x}" y="${p.y}" width="${svcW}" height="${nodeH}" rx="8" fill="var(--bg-elevated)" stroke="var(--border-strong)" stroke-width="1.2" />
          <circle cx="${p.x + 14}" cy="${p.y + 18}" r="4.5" fill="${dotColor}" />
          <text x="${p.x + 26}" y="${p.y + 22}" fill="var(--text)" font-size="12.5" font-weight="600">${esc(s.alias)}</text>
          <text x="${p.x + 14}" y="${p.y + 38}" fill="var(--text-dim)" font-size="10.5" font-family="ui-monospace,monospace">${esc(portSummary)}</text>
        </g>
      `);
    }

    // Nodes: Middlewares
    for (const inf of infras) {
      const p = infPos[inf.key];
      const dotColor = inf.ready ? "#22c55e" : "#64748b";
      parts.push(`
        <g class="topo-node" data-topo-id="${esc(inf.key)}" data-jump="middlewares">
          <rect x="${p.x}" y="${p.y}" width="192" height="${nodeH}" rx="8" fill="var(--bg-elevated)" stroke="var(--border-strong)" stroke-dasharray="${inf.external ? "4 3" : "none"}" />
          <circle cx="${p.x + 14}" cy="${p.y + 18}" r="4.5" fill="${dotColor}" />
          <text x="${p.x + 26}" y="${p.y + 22}" fill="var(--text)" font-size="12" font-weight="600">${esc(inf.label)}${inf.external ? " (ext)" : ""}</text>
          <text x="${p.x + 14}" y="${p.y + 38}" fill="var(--text-dim)" font-size="10" font-family="ui-monospace,monospace">${esc(inf.endpoint)}</text>
        </g>
      `);
    }

    parts.push("</svg>");
    wrap.innerHTML = parts.join("");

    // Interactive hover highlighting for connected edges
    wrap.querySelectorAll(".topo-node[data-topo-id]").forEach((node) => {
      const id = node.getAttribute("data-topo-id");
      node.addEventListener("mouseenter", () => {
        wrap.querySelectorAll(".topo-edge").forEach((edge) => {
          const match = edge.getAttribute("data-from") === id || edge.getAttribute("data-to") === id;
          edge.classList.toggle("hl", match);
          edge.classList.toggle("dim", !match);
        });
      });
      node.addEventListener("mouseleave", () => {
        wrap.querySelectorAll(".topo-edge").forEach((edge) => {
          edge.classList.remove("hl", "dim");
        });
      });
    });

    // HTTP routes table
    $("routes-http-tbody").innerHTML = httpRoutes.length
      ? httpRoutes.map((r) => `
          <tr>
            <td class="mono">${esc(r.gateway_url || r.prefix)}</td>
            <td><strong>${esc(r.service)}</strong></td>
            <td class="mono">${esc(r.upstream || "-")}</td>
            <td>${r.strip_prefix ? '<span class="pill pill-blue">yes</span>' : '<span class="mono-sm">no</span>'}</td>
          </tr>
        `).join("")
      : `<tr><td colspan="4" class="empty-state">${esc(t("msg.noRoutes"))}</td></tr>`;

    // gRPC edges table
    $("routes-grpc-tbody").innerHTML = grpcEdges.length
      ? grpcEdges.map((e) => `
          <tr>
            <td><strong>${esc(e.from)}</strong></td>
            <td class="mono">${esc(e.key)}</td>
            <td><strong>${esc(e.to)}</strong></td>
            <td class="mono">${esc(e.endpoint || "-")}</td>
          </tr>
        `).join("")
      : `<tr><td colspan="4" class="empty-state">${esc(t("msg.noGrpc"))}</td></tr>`;

    // Direct endpoints table
    const endpoints = routes.endpoints || [];
    $("routes-endpoints-tbody").innerHTML = endpoints.length
      ? endpoints.map((ep) => `
          <tr>
            <td><strong>${esc(ep.alias)}</strong></td>
            <td class="mono">${ep.http ? `<a href="${esc(ep.http)}" target="_blank" rel="noopener" style="color:var(--accent)">${esc(ep.http)}</a>` : "-"}</td>
            <td class="mono">${esc(ep.grpc || "-")}</td>
            <td class="mono">${esc(ep.websocket || "-")}</td>
            <td class="mono">${ep.health ? `<a href="${esc(ep.health)}/healthz" target="_blank" rel="noopener" style="color:var(--accent)">${esc(ep.health)}</a>` : "-"}</td>
          </tr>
        `).join("")
      : `<tr><td colspan="5" class="empty-state">${esc(t("msg.noEndpoints"))}</td></tr>`;
  }

  /* ======================== MIDDLEWARES ======================== */
  function renderMiddlewaresView() {
    const ov = state.overview;
    if (!ov) return;
    const infras = infraEntries(ov.status.infra);
    const consoleByName = {};
    for (const c of ov.consoles || []) {
      consoleByName[c.name] = c;
    }

    if (!infras.length) {
      $("middlewares-grid").innerHTML = `<div class="card"><div class="empty-state">${esc(t("msg.noInfra"))}</div></div>`;
      return;
    }

    $("middlewares-grid").innerHTML = infras.map((inf) => {
      const c = consoleByName[inf.consoleName];
      const revealed = !!state.revealedCreds[inf.key];
      const credRows = [];
      if (c && c.username) {
        credRows.push(`<div class="mw-k">User</div><div class="mw-v">${esc(c.username)}</div>`);
      }
      if (c && c.password) {
        credRows.push(`
          <div class="mw-k">Password</div>
          <div class="mw-v">
            <span>${revealed ? esc(c.password) : "••••••••"}</span>
            <button class="btn btn-xs btn-ghost" data-toggle-cred="${esc(inf.key)}">${revealed ? "Hide" : "Show"}</button>
            <button class="btn btn-xs btn-ghost" data-copy="${esc(c.password)}">${esc(t("action.copy"))}</button>
          </div>
        `);
      }
      if (c && c.extra) {
        credRows.push(`<div class="mw-k">Extra</div><div class="mw-v">${esc(c.extra)}</div>`);
      }
      return `
        <div class="mw-card">
          <div class="mw-head">
            <div class="mw-title">${esc(inf.label)}</div>
            <div style="display:flex;gap:6px;align-items:center">
              ${inf.external ? '<span class="pill pill-purple">External</span>' : '<span class="pill pill-muted">Docker</span>'}
              <span class="pill ${inf.ready ? "pill-green" : "pill-muted"}"><span class="status-dot"></span>${esc(inf.ready ? t("status.ready") : t("status.stopped"))}</span>
            </div>
          </div>
          <div class="mw-kv">
            <div class="mw-k">Endpoint</div>
            <div class="mw-v">${esc(inf.endpoint)}</div>
            ${inf.uiUrl ? `<div class="mw-k">Web UI</div><div class="mw-v">${esc(inf.uiUrl)}</div>` : ""}
            ${credRows.join("")}
          </div>
          <div class="mw-footer">
            <button class="btn btn-xs btn-ghost" data-copy="${esc(inf.endpoint)}">${esc(t("action.copy"))} Endpoint</button>
            ${!inf.external ? `<button class="btn btn-xs btn-ghost" data-open-logs="${esc(inf.key)}">${esc(t("action.logs"))}</button>` : ""}
            ${inf.uiUrl ? `<a class="btn btn-xs btn-primary" style="margin-left:auto;text-decoration:none" href="${esc(inf.uiUrl)}" target="_blank" rel="noopener">${esc(t("action.openConsole"))}</a>` : ""}
          </div>
        </div>
      `;
    }).join("");
  }

  /* ======================== ENVIRONMENT ======================== */
  function getEnvTargets() {
    const ov = state.overview;
    if (!ov) return [];
    const list = [];
    if (ov.status.gateway) list.push("gateway");
    for (const s of ov.status.services || []) list.push(s.alias);
    return list;
  }

  function syncEnvTargetSelect() {
    const targets = getEnvTargets();
    const sel = $("env-target-select");
    if (!targets.includes(state.envTarget)) {
      state.envTarget = targets[0] || "";
    }
    sel.innerHTML = targets.map((tg) => `<option value="${esc(tg)}" ${tg === state.envTarget ? "selected" : ""}>${esc(tg)}</option>`).join("");
  }

  async function ensureEnvLoaded(force = false) {
    syncEnvTargetSelect();
    if (!state.envTarget) {
      $("env-meta-bar").innerHTML = "";
      $("env-tbody").innerHTML = `<tr><td colspan="3" class="empty-state">${esc(t("msg.noWorkloads"))}</td></tr>`;
      return;
    }
    if (!force && state.envCache[state.envTarget]) {
      renderEnvView(state.envCache[state.envTarget]);
      return;
    }
    try {
      const data = await apiGet(`/api/env?target=${encodeURIComponent(state.envTarget)}`);
      state.envCache[state.envTarget] = data;
      renderEnvView(data);
    } catch (err) {
      $("env-meta-bar").innerHTML = "";
      $("env-tbody").innerHTML = `<tr><td colspan="3" class="empty-state">${esc(err.message)}</td></tr>`;
    }
  }

  function isSecretKey(k) {
    return /(PASSWORD|SECRET|TOKEN|PRIVATE_KEY|ACCESS_KEY|AUTH_JWT)/i.test(k);
  }

  function renderEnvView(info) {
    const argsStr = (info.args || []).join(" ");
    $("env-meta-bar").innerHTML = `
      <div class="env-meta-item"><strong>WorkDir:</strong><span class="mono">${esc(info.work_dir)}</span></div>
      <div class="env-meta-item"><strong>Config:</strong><span class="mono">${esc(info.config_path)}</span></div>
      <div class="env-meta-item"><strong>Args:</strong><span class="mono">${esc(argsStr)}</span></div>
    `;
    const filter = ($("env-search").value || "").trim().toLowerCase();
    const keys = Object.keys(info.env || {}).sort();
    const rows = [];
    for (const k of keys) {
      const v = info.env[k] ?? "";
      if (filter && !k.toLowerCase().includes(filter) && !String(v).toLowerCase().includes(filter)) continue;
      const hidden = state.envMasked && isSecretKey(k) && v !== "";
      rows.push(`
        <tr>
          <td class="mono"><strong>${esc(k)}</strong></td>
          <td class="mono" style="word-break:break-all">${hidden ? "••••••••••••" : esc(v)}</td>
          <td class="text-right">
            <button class="btn btn-xs btn-ghost" data-copy="${esc(v)}">${esc(t("action.copy"))}</button>
          </td>
        </tr>
      `);
    }
    $("env-tbody").innerHTML = rows.length
      ? rows.join("")
      : `<tr><td colspan="3" class="empty-state">-</td></tr>`;
  }

  /* ======================== CHECK & GO ======================== */
  function renderCheckView() {
    const box = $("check-content");
    if (!state.checkResult) {
      box.innerHTML = `<div class="empty-state">${esc(t("msg.clickCheck"))}</div>`;
      return;
    }
    const { ok, report } = state.checkResult;
    const parts = [];
    parts.push(`
      <div class="check-banner ${ok ? "ok" : "fail"}">
        <span>${esc(ok ? t("msg.checkPass") : t("msg.checkFail"))}</span>
        <span class="mono">${(report.services || []).length} services</span>
      </div>
    `);

    if (report.dep_drifts && report.dep_drifts.length) {
      parts.push(`
        <div class="check-service-card" style="margin-bottom:12px;border-color:var(--amber)">
          <div class="check-service-head">
            <strong>goairix/* Dependency Drift (${report.dep_drifts.length})</strong>
            <span class="pill pill-amber">drift</span>
          </div>
          ${report.dep_drifts.map((d) => `
            <div class="mono-sm" style="margin-top:4px">
              <strong>${esc(d.module)}</strong>: ${Object.entries(d.versions || {}).map(([k, v]) => `${esc(k)}=${esc(v)}`).join(", ")}
            </div>
          `).join("")}
        </div>
      `);
    }

    if (report.shared_database_warnings && report.shared_database_warnings.length) {
      parts.push(`
        <div class="check-service-card" style="margin-bottom:12px;border-color:var(--amber)">
          <div class="check-service-head">
            <strong>Shared Database Warnings (${report.shared_database_warnings.length})</strong>
            <span class="pill pill-amber">warn</span>
          </div>
          ${report.shared_database_warnings.map((w) => `<div class="mono-sm" style="margin-top:4px">${esc(w.database)}: ${esc((w.services || []).join(", "))}</div>`).join("")}
        </div>
      `);
    }

    parts.push('<div class="check-service-list">');
    for (const s of report.services || []) {
      const dddCount = (s.ddd_violations || []).length;
      const replaceCount = (s.local_replace_violations || []).length;
      const svcOk = dddCount === 0 && replaceCount === 0;
      parts.push(`
        <div class="check-service-card">
          <div class="check-service-head">
            <div>
              <strong>${esc(s.alias || s.name)}</strong>
              <span class="mono-sm" style="margin-left:8px">${esc(s.module)}</span>
            </div>
            <span class="pill ${svcOk ? "pill-green" : "pill-red"}">${svcOk ? "PASS" : "FAIL"}</span>
          </div>
          <div class="check-badges">
            <span class="pill ${s.template_up_to_date ? "pill-green" : "pill-amber"}">template ${esc(s.template_version)}${s.template_up_to_date ? "" : " → " + esc(s.latest_template)}</span>
            <span class="pill ${s.skill_status === "ok" ? "pill-green" : "pill-amber"}">skill: ${esc(s.skill_status || "unknown")}</span>
            <span class="pill ${s.hooks_configured ? "pill-green" : "pill-muted"}">hooks: ${s.hooks_configured ? "on" : "off"}</span>
            <span class="pill ${s.golangci_present ? "pill-green" : "pill-muted"}">golangci: ${s.golangci_present ? "yes" : "no"}</span>
          </div>
          ${dddCount > 0 ? `<ul class="violation-list">${s.ddd_violations.map((v) => `<li>${esc(v.file)}:${v.line} — ${esc(v.message || v.import)}</li>`).join("")}</ul>` : ""}
          ${replaceCount > 0 ? `<ul class="violation-list">${s.local_replace_violations.map((v) => `<li>local replace: ${esc(v)}</li>`).join("")}</ul>` : ""}
        </div>
      `);
    }
    parts.push("</div>");
    box.innerHTML = parts.join("");
  }

  async function runWorkspaceCheck() {
    $("btn-run-check").disabled = true;
    $("check-content").innerHTML = `<div class="empty-state">${esc(t("msg.checking"))}</div>`;
    try {
      state.checkResult = await apiGet("/api/check");
      renderCheckView();
    } catch (err) {
      $("check-content").innerHTML = `<div class="empty-state" style="color:var(--red)">${esc(err.message)}</div>`;
    } finally {
      $("btn-run-check").disabled = false;
    }
  }

  async function loadGoToolchain() {
    const box = $("go-content");
    try {
      const data = await apiGet("/api/go");
      state.goData = data;
      const st = data.status || {};
      const ls = data.list || {};
      const parts = [];
      parts.push(`
        <div class="go-summary-grid">
          <div class="go-stat"><div class="go-stat-k">Target goVersion</div><div class="go-stat-v">${esc(st.target_version || "-")}</div></div>
          <div class="go-stat"><div class="go-stat-k">Mode</div><div class="go-stat-v">${esc(st.mode || "auto")} ${st.ready ? '<span class="pill pill-green">ready</span>' : '<span class="pill pill-amber">pending</span>'}</div></div>
          <div class="go-stat"><div class="go-stat-k">Active Version</div><div class="go-stat-v">${esc(st.active_version || "-")}</div></div>
          <div class="go-stat"><div class="go-stat-k">Active GOROOT</div><div class="go-stat-v">${esc(st.active_root || "-")}</div></div>
        </div>
      `);
      if (st.warning) {
        parts.push(`<div class="check-banner fail" style="margin-bottom:12px">${esc(st.warning)}</div>`);
      }

      const sdks = [
        ...(ls.private_sdks || []).map((x) => ({
          scope: ".go/ (private)",
          version: x.version || x.Version || "",
          root: x.root || x.Root || "",
          active: !!(x.active || x.Active)
        })),
        ...(ls.local_sdks || []).map((x) => {
          const root = x.root || x.Root || "";
          return {
            scope: "local",
            version: x.version || x.Version || "",
            root,
            active: !!(ls.active_root && root === ls.active_root)
          };
        })
      ];
      parts.push(`
        <div class="table-wrap">
          <table class="data-table">
            <thead><tr><th>Scope</th><th>Version</th><th>GOROOT</th><th>Status</th></tr></thead>
            <tbody>
              ${sdks.length
                ? sdks.map((sdk) => `
                    <tr>
                      <td><span class="pill pill-muted">${esc(sdk.scope)}</span></td>
                      <td class="mono"><strong>${esc(sdk.version)}</strong></td>
                      <td class="mono">${esc(sdk.root)}</td>
                      <td>${sdk.active ? '<span class="pill pill-green">active</span>' : '<span class="mono-sm">-</span>'}</td>
                    </tr>
                  `).join("")
                : '<tr><td colspan="4" class="empty-state">No compatible SDKs found</td></tr>'
              }
            </tbody>
          </table>
        </div>
      `);
      box.innerHTML = parts.join("");
    } catch (err) {
      box.innerHTML = `<div class="empty-state" style="color:var(--red)">${esc(err.message)}</div>`;
    }
  }

  /* ======================== EVENT WIRING ======================== */
  function setupEvents() {
    $("nav-list").addEventListener("click", (e) => {
      const btn = e.target.closest(".nav-item");
      if (btn) setView(btn.getAttribute("data-view"));
    });

    document.addEventListener("click", (e) => {
      const opBtn = e.target.closest("[data-op]");
      if (opBtn) {
        runAction(opBtn.getAttribute("data-op"), opBtn.getAttribute("data-target"));
        return;
      }
      const logBtn = e.target.closest("[data-open-logs]");
      if (logBtn) {
        state.logsTarget = logBtn.getAttribute("data-open-logs");
        setView("logs");
        return;
      }
      const envBtn = e.target.closest("[data-open-env]");
      if (envBtn) {
        state.envTarget = envBtn.getAttribute("data-open-env");
        setView("env");
        ensureEnvLoaded(true);
        return;
      }
      const jumpBtn = e.target.closest("[data-jump]");
      if (jumpBtn) {
        setView(jumpBtn.getAttribute("data-jump"));
        return;
      }
      const copyBtn = e.target.closest("[data-copy]");
      if (copyBtn) {
        copyText(copyBtn.getAttribute("data-copy"));
        return;
      }
      const credBtn = e.target.closest("[data-toggle-cred]");
      if (credBtn) {
        const k = credBtn.getAttribute("data-toggle-cred");
        state.revealedCreds[k] = !state.revealedCreds[k];
        renderMiddlewaresView();
        return;
      }
      const logTargetBtn = e.target.closest("[data-log-target]");
      if (logTargetBtn) {
        state.logsTarget = logTargetBtn.getAttribute("data-log-target");
        renderLogsTargetPills();
        connectLogStream();
      }
    });

    $("btn-stack-up").addEventListener("click", () => runAction("up"));
    $("btn-stack-down").addEventListener("click", () => runAction("down"));
    $("btn-refresh").addEventListener("click", () => refreshOverview());
    $("btn-auto-refresh").addEventListener("click", () => {
      state.autoRefresh = !state.autoRefresh;
      $("auto-refresh-dot").classList.toggle("on", state.autoRefresh);
      restartTimer();
    });
    $("btn-lang").addEventListener("click", () => {
      state.lang = state.lang === "zh" ? "en" : "zh";
      applyI18n();
      setConnectionStatus(state.connected);
      renderOverviewView();
      renderMiddlewaresView();
      if (state.view === "topology") renderTopologyView();
      if (state.view === "check") renderCheckView();
    });
    $("btn-theme").addEventListener("click", () => {
      state.theme = state.theme === "dark" ? "light" : "dark";
      applyTheme();
    });
    $("btn-open-output").addEventListener("click", () => {
      if (state.lastOutput) showOutputModal(state.lastOutput.title, state.lastOutput.body);
    });
    $("btn-close-modal").addEventListener("click", () => { $("output-modal").hidden = true; });
    $("output-modal").addEventListener("click", (e) => {
      if (e.target === $("output-modal")) $("output-modal").hidden = true;
    });

    // Logs controls
    $("logs-search").addEventListener("input", (e) => {
      state.logsSearch = e.target.value.trim();
      renderLogsViewport();
    });
    $("logs-level").addEventListener("change", (e) => {
      state.logsLevel = e.target.value;
      renderLogsViewport();
    });
    $("btn-logs-follow").addEventListener("click", () => {
      state.logsFollow = !state.logsFollow;
      $("btn-logs-follow").textContent = state.logsFollow ? t("logs.pause") : t("logs.resume");
      if (state.logsFollow) {
        const vp = $("logs-viewport");
        vp.scrollTop = vp.scrollHeight;
      }
    });
    $("btn-logs-clear").addEventListener("click", () => {
      state.logsBuffer = [];
      renderLogsViewport();
    });
    $("btn-logs-copy").addEventListener("click", () => {
      const text = state.logsBuffer.filter(logMatchesFilter).map((e) => `[${e.target}] ${stripAnsi(e.line)}`).join("\n");
      copyText(text);
    });
    $("btn-logs-download").addEventListener("click", () => {
      const text = state.logsBuffer.filter(logMatchesFilter).map((e) => `[${e.target}] ${stripAnsi(e.line)}`).join("\n");
      const blob = new Blob([text], { type: "text/plain;charset=utf-8" });
      const a = document.createElement("a");
      a.href = URL.createObjectURL(blob);
      a.download = `goairix-${state.logsTarget}-${Date.now()}.log`;
      a.click();
      URL.revokeObjectURL(a.href);
    });

    // Env controls
    $("env-target-select").addEventListener("change", (e) => {
      state.envTarget = e.target.value;
      ensureEnvLoaded(true);
    });
    $("env-search").addEventListener("input", () => {
      if (state.envCache[state.envTarget]) renderEnvView(state.envCache[state.envTarget]);
    });
    $("btn-env-mask").addEventListener("click", () => {
      state.envMasked = !state.envMasked;
      $("btn-env-mask").textContent = state.envMasked ? t("env.showSecrets") : t("env.hideSecrets");
      if (state.envCache[state.envTarget]) renderEnvView(state.envCache[state.envTarget]);
    });
    $("btn-env-copy-all").addEventListener("click", () => {
      const info = state.envCache[state.envTarget];
      if (!info || !info.env) return;
      const lines = Object.keys(info.env).sort().map((k) => `export ${k}=${JSON.stringify(String(info.env[k]))}`);
      copyText(lines.join("\n"));
    });

    // Check & Go
    $("btn-run-check").addEventListener("click", runWorkspaceCheck);
    $("btn-refresh-go").addEventListener("click", loadGoToolchain);
  }

  function restartTimer() {
    if (state.timer) {
      clearInterval(state.timer);
      state.timer = null;
    }
    if (state.autoRefresh) {
      state.timer = setInterval(refreshOverview, 3000);
    }
  }

  async function init() {
    applyTheme();
    setupEvents();
    try {
      const meta = await apiGet("/api/meta");
      state.meta = meta;
      if (meta.lang === "en" || meta.lang === "zh") {
        state.lang = meta.lang;
      }
      if (meta.cli_version) {
        $("cli-version").textContent = meta.cli_version;
      }
    } catch {
      // keep defaults
    }
    applyI18n();
    await refreshOverview();
    restartTimer();
  }

  window.addEventListener("beforeunload", disconnectLogStream);
  init();
})();
