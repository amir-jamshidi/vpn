import { useEffect, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Activity,
  AlertTriangle,
  ArrowLeftRight,
  GitBranch,
  Grid,
  Plus,
  RefreshCw,
  RotateCcw,
  Save,
  Table2,
  Trash2,
  ZoomIn,
  ZoomOut,
} from "lucide-react";
import { api } from "@/api/client";
import { TunnelLinkFormModal } from "@/components/TunnelLinkFormModal";
import { Button } from "@/components/ui/button";
import { Badge, Card, CardContent, CardHeader, CardTitle, ConfirmModal, StatusDot, Switch } from "@/components/ui/primitives";
import { useToast } from "@/components/ui/toast";
import { useI18n } from "@/lib/i18n";
import type { NodeItem, NodeRouteItem, TopologyLayout, TunnelFeatureFlags, TunnelJobItem, TunnelLinkItem } from "@/types";

interface Point {
  x: number;
  y: number;
}

const GRID_STEP = 20;

export function TopologyPage() {
  const qc = useQueryClient();
  const { toast } = useToast();
  const { locale, t } = useI18n();

  const { data: nodes = [] } = useQuery<NodeItem[]>({
    queryKey: ["nodes"],
    queryFn: async () => (await api.get("/nodes")).data,
  });
  const { data: routes = [] } = useQuery<NodeRouteItem[]>({
    queryKey: ["routes"],
    queryFn: async () => (await api.get("/routes")).data,
  });
  const { data: tunnelResp } = useQuery<{ flags: TunnelFeatureFlags; links: TunnelLinkItem[] }>({
    queryKey: ["tunnels"],
    queryFn: async () => (await api.get("/tunnels")).data,
    refetchInterval: 10_000,
  });
  const { data: jobs = [] } = useQuery<TunnelJobItem[]>({
    queryKey: ["tunnel-jobs"],
    queryFn: async () => (await api.get("/tunnels/jobs")).data,
    refetchInterval: 5_000,
  });
  const { data: layout } = useQuery<TopologyLayout>({
    queryKey: ["topology-layout"],
    queryFn: async () => (await api.get("/topology/layout")).data,
  });

  const links = tunnelResp?.links || [];
  const flags = tunnelResp?.flags;

  const [positions, setPositions] = useState<Record<string, Point>>({});
  const [zoom, setZoom] = useState(1);
  const [pan, setPan] = useState<Point>({ x: 0, y: 0 });
  const [snapToGrid, setSnapToGrid] = useState(true);
  const [viewMode, setViewMode] = useState<"canvas" | "table">("canvas");
  const [selectedNodeId, setSelectedNodeId] = useState<string | null>(null);
  const [selectedLinkId, setSelectedLinkId] = useState<string | null>(null);
  const [connectFromEdgeId, setConnectFromEdgeId] = useState<string | null>(null);
  const [modalOpen, setModalOpen] = useState(false);
  const [editingLink, setEditingLink] = useState<TunnelLinkItem | null>(null);
  const [defaultEdgeId, setDefaultEdgeId] = useState<string | undefined>(undefined);
  const [defaultExitId, setDefaultExitId] = useState<string | undefined>(undefined);
  const [deleteTarget, setDeleteTarget] = useState<TunnelLinkItem | null>(null);

  const draggingRef = useRef<{ id: string; startX: number; startY: number; orig: Point } | null>(null);
  const panningRef = useRef<{ startX: number; startY: number; orig: Point } | null>(null);

  // Merge authoritative live nodes with persisted versioned coordinates
  useEffect(() => {
    const saved = layout?.nodes_json || {};
    const next: Record<string, Point> = {
      "control-plane": saved["control-plane"] || { x: 420, y: 70 },
    };
    const edges = nodes.filter((n) => n.role === "iran_edge");
    const exits = nodes.filter((n) => n.role === "foreign_exit");
    edges.forEach((n, idx) => {
      next[n.id] = saved[n.id] || { x: 140, y: 210 + idx * 140 };
    });
    exits.forEach((n, idx) => {
      next[n.id] = saved[n.id] || { x: 700, y: 190 + idx * 130 };
    });
    setPositions(next);
    if (layout?.viewport_json) {
      setZoom(layout.viewport_json.zoom || 1);
      setPan({ x: layout.viewport_json.x || 0, y: layout.viewport_json.y || 0 });
    }
  }, [nodes, layout]);

  const saveLayoutMut = useMutation({
    mutationFn: async () =>
      (
        await api.put("/topology/layout", {
          expected_version: layout?.version || 0,
          nodes_json: positions,
          viewport_json: { x: pan.x, y: pan.y, zoom },
        })
      ).data,
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["topology-layout"] });
      toast(locale === "fa" ? "چیدمان ذخیره شد (بدون اعمال تغییر روی سرورها)" : "Layout saved (no infrastructure deployed)", "success");
    },
    onError: (err: any) => toast(err.response?.data?.error || "Version conflict; reload layout", "error"),
  });

  const deleteLinkMut = useMutation({
    mutationFn: async (id: string) => (await api.delete(`/tunnels/${id}`)).data,
    onSuccess: () => {
      setDeleteTarget(null);
      qc.invalidateQueries({ queryKey: ["tunnels"] });
      qc.invalidateQueries({ queryKey: ["tunnel-jobs"] });
      toast(locale === "fa" ? "حذف لینک در صف دوطرفه قرار گرفت" : "Link removal queued", "info");
    },
    onError: (err: any) => toast(err.response?.data?.error || "Delete failed", "error"),
  });

  const retryJobMut = useMutation({
    mutationFn: async (jobId: string) => (await api.post(`/tunnels/jobs/${jobId}/retry`)).data,
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["tunnel-jobs"] });
      toast(locale === "fa" ? "عملیات مجدداً در صف قرار گرفت" : "Job requeued", "success");
    },
  });

  const snapVal = (v: number) => (snapToGrid ? Math.round(v / GRID_STEP) * GRID_STEP : v);

  const handleCardKeyDown = (id: string, e: React.KeyboardEvent) => {
    const step = snapToGrid ? GRID_STEP : 10;
    const cur = positions[id] || { x: 100, y: 100 };
    if (e.key === "ArrowUp") {
      e.preventDefault();
      setPositions((p) => ({ ...p, [id]: { x: cur.x, y: cur.y - step } }));
    } else if (e.key === "ArrowDown") {
      e.preventDefault();
      setPositions((p) => ({ ...p, [id]: { x: cur.x, y: cur.y + step } }));
    } else if (e.key === "ArrowLeft") {
      e.preventDefault();
      setPositions((p) => ({ ...p, [id]: { x: cur.x - step, y: cur.y } }));
    } else if (e.key === "ArrowRight") {
      e.preventDefault();
      setPositions((p) => ({ ...p, [id]: { x: cur.x + step, y: cur.y } }));
    }
  };

  const handleMouseMove = (e: React.MouseEvent<SVGSVGElement>) => {
    if (draggingRef.current) {
      const d = draggingRef.current;
      const nx = snapVal(d.orig.x + (e.clientX - d.startX) / zoom);
      const ny = snapVal(d.orig.y + (e.clientY - d.startY) / zoom);
      setPositions((prev) => ({ ...prev, [d.id]: { x: nx, y: ny } }));
    } else if (panningRef.current) {
      const p = panningRef.current;
      setPan({ x: p.orig.x + (e.clientX - p.startX), y: p.orig.y + (e.clientY - p.startY) });
    }
  };

  const handleMouseUp = () => {
    draggingRef.current = null;
    panningRef.current = null;
  };

  const selectedLink = links.find((l) => l.id === selectedLinkId) || null;
  const selectedNode = nodes.find((n) => n.id === selectedNodeId) || null;

  const linkStrokeStyle = (lk: TunnelLinkItem) => {
    const isDraft = lk.state === "planned" || lk.state === "prepared" || lk.state === "verifying";
    const isDown = lk.state === "failed" || lk.last_health?.redundancy_state === "down";
    const isDegraded = lk.last_health?.redundancy_state === "degraded_redundancy";
    const color = isDown ? "#f87171" : isDraft ? "#f59e0b" : isDegraded ? "#fbbf24" : lk.mode === "automatic" ? "#38bdf8" : lk.mode === "kernel" ? "#34d399" : "#22d3ee";
    const dash = isDraft ? "6 6" : lk.mode === "reverse" ? "10 4" : lk.mode === "kernel" ? "3 3" : undefined;
    return { color, dash, isDraft, isDown, isDegraded };
  };

  return (
    <div className="space-y-5 w-full">
      {/* Header & Toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="text-xl font-bold text-white flex items-center gap-2">
            <GitBranch className="h-5 w-5 text-sky-400" />
            {t("topology.title")}
          </h2>
          <p className="text-xs text-zinc-500 mt-1">{t("topology.subtitle")}</p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <div className="flex items-center gap-2 rounded-xl border border-white/[0.07] bg-zinc-900/60 px-3 py-1.5 text-xs">
            <Grid className="h-3.5 w-3.5 text-zinc-400" />
            <span className="text-zinc-300">{t("topology.snap")}</span>
            <Switch checked={snapToGrid} onCheckedChange={setSnapToGrid} />
          </div>
          <Button variant="outline" size="sm" onClick={() => setViewMode((v) => (v === "canvas" ? "table" : "canvas"))}>
            <Table2 className="h-4 w-4" />
            {viewMode === "canvas" ? t("topology.tableView") : t("topology.canvasView")}
          </Button>
          <Button variant="outline" size="sm" onClick={() => saveLayoutMut.mutate()} disabled={saveLayoutMut.isPending}>
            <Save className="h-4 w-4" />
            {t("topology.saveLayout")} (v{layout?.version || 1})
          </Button>
          <Button
            size="sm"
            onClick={() => {
              setEditingLink(null);
              setDefaultEdgeId(undefined);
              setDefaultExitId(undefined);
              setModalOpen(true);
            }}
          >
            <Plus className="h-4 w-4" />
            {t("topology.newLink")}
          </Button>
        </div>
      </div>

      {/* Isometric SVG Canvas OR Accessible Synchronized Table View */}
      {viewMode === "canvas" ? (
        <div className="grid gap-5 lg:grid-cols-3">
          <Card className="lg:col-span-2 overflow-hidden">
            <div className="flex items-center justify-between border-b border-white/[0.06] px-4 py-2.5 text-xs">
              <div className="flex items-center gap-3 text-zinc-400">
                <span>{t("topology.saveNote")}</span>
                {connectFromEdgeId && (
                  <Badge variant="warning">
                    {locale === "fa" ? "حالت اتصال: روی سرور خارج کلیک کنید" : "Connect mode: click target Foreign Exit"}
                  </Badge>
                )}
              </div>
              <div className="flex items-center gap-1" dir="ltr">
                <Button size="icon" variant="ghost" onClick={() => setZoom((z) => Math.max(0.5, +(z - 0.1).toFixed(2)))} aria-label="Zoom out">
                  <ZoomOut className="h-4 w-4" />
                </Button>
                <span className="text-[11px] text-zinc-400 tabular w-10 text-center">{Math.round(zoom * 100)}%</span>
                <Button size="icon" variant="ghost" onClick={() => setZoom((z) => Math.min(1.8, +(z + 0.1).toFixed(2)))} aria-label="Zoom in">
                  <ZoomIn className="h-4 w-4" />
                </Button>
                <Button size="icon" variant="ghost" onClick={() => { setZoom(1); setPan({ x: 0, y: 0 }); }} aria-label="Reset view">
                  <RotateCcw className="h-4 w-4" />
                </Button>
              </div>
            </div>

            {/* Isometric SVG Graph (Zero WebGL) */}
            <div className="relative h-[520px] bg-[#07070a] select-none" dir="ltr">
              <svg
                className="h-full w-full cursor-grab active:cursor-grabbing"
                onMouseDown={(e) => {
                  if (e.target === e.currentTarget) {
                    panningRef.current = { startX: e.clientX, startY: e.clientY, orig: pan };
                  }
                }}
                onMouseMove={handleMouseMove}
                onMouseUp={handleMouseUp}
                onMouseLeave={handleMouseUp}
              >
                <defs>
                  <pattern id="atlas-iso-grid" width="24" height="24" patternUnits="userSpaceOnUse">
                    <path d="M 24 0 L 0 0 0 24" fill="none" stroke="rgba(255,255,255,0.035)" strokeWidth="1" />
                  </pattern>
                </defs>
                <rect width="100%" height="100%" fill="url(#atlas-iso-grid)" />

                <g transform={`translate(${pan.x}, ${pan.y}) scale(${zoom})`}>
                  {/* Direct legacy routes (thin muted line) */}
                  {routes
                    .filter((rt) => !rt.link_id)
                    .map((rt) => {
                      const p1 = positions[rt.iran_node_id];
                      const p2 = positions[rt.foreign_node_id];
                      if (!p1 || !p2) return null;
                      return (
                        <g key={rt.id}>
                          <line
                            x1={p1.x + 85}
                            y1={p1.y + 34}
                            x2={p2.x + 85}
                            y2={p2.y + 34}
                            stroke="rgba(161,161,170,0.35)"
                            strokeWidth="1.5"
                            strokeDasharray="4 4"
                          />
                          <text
                            x={(p1.x + p2.x) / 2 + 85}
                            y={(p1.y + p2.y) / 2 + 26}
                            fill="#a1a1aa"
                            fontSize="10"
                            textAnchor="middle"
                          >
                            Direct :{rt.listen_port}
                          </text>
                        </g>
                      );
                    })}

                  {/* Tunnel links (distinct icons, line styles, double-track for Automatic, text + color) */}
                  {links.map((lk) => {
                    const p1 = positions[lk.edge_node_id];
                    const p2 = positions[lk.exit_node_id];
                    if (!p1 || !p2) return null;
                    const { color, dash } = linkStrokeStyle(lk);
                    const mx = (p1.x + p2.x) / 2 + 85;
                    const my = (p1.y + p2.y) / 2 + 34;
                    const isSelected = selectedLinkId === lk.id;
                    return (
                      <g
                        key={lk.id}
                        className="cursor-pointer"
                        onClick={(e) => {
                          e.stopPropagation();
                          setSelectedLinkId(lk.id);
                          setSelectedNodeId(null);
                        }}
                      >
                        {lk.mode === "automatic" && (
                          <line
                            x1={p1.x + 85}
                            y1={p1.y + 29}
                            x2={p2.x + 85}
                            y2={p2.y + 29}
                            stroke={color}
                            strokeOpacity="0.45"
                            strokeWidth="2"
                            strokeDasharray="8 4"
                          />
                        )}
                        <line
                          x1={p1.x + 85}
                          y1={p1.y + 36}
                          x2={p2.x + 85}
                          y2={p2.y + 36}
                          stroke={color}
                          strokeWidth={isSelected ? 3.5 : 2.2}
                          strokeDasharray={dash}
                        />
                        <rect x={mx - 64} y={my - 13} width="128" height="24" rx="7" fill="#09090b" stroke={color} strokeWidth={isSelected ? 1.6 : 0.9} />
                        <text x={mx} y={my + 2} fill="#e4e4e7" fontSize="10" fontWeight="600" textAnchor="middle">
                          {lk.mode.toUpperCase()} • {lk.last_health?.live_carriers ?? 0}/{lk.carrier_count}
                        </text>
                      </g>
                    );
                  })}

                  {/* Control Plane Isometric Card */}
                  {positions["control-plane"] && (
                    <g
                      transform={`translate(${positions["control-plane"].x}, ${positions["control-plane"].y})`}
                      className="cursor-move outline-none"
                      tabIndex={0}
                      onKeyDown={(e) => handleCardKeyDown("control-plane", e)}
                      onMouseDown={(e) => {
                        e.stopPropagation();
                        draggingRef.current = { id: "control-plane", startX: e.clientX, startY: e.clientY, orig: positions["control-plane"] };
                      }}
                    >
                      <polygon points="0,12 18,0 188,0 170,12" fill="rgba(56,189,248,0.18)" stroke="rgba(56,189,248,0.45)" />
                      <polygon points="170,12 188,0 188,54 170,66" fill="rgba(14,165,233,0.14)" stroke="rgba(56,189,248,0.35)" />
                      <rect x="0" y="12" width="170" height="54" rx="8" fill="#0d1117" stroke="#38bdf8" strokeWidth="1.2" />
                      <text x="14" y="34" fill="#f4f4f5" fontSize="12" fontWeight="700">Control Plane</text>
                      <text x="14" y="51" fill="#38bdf8" fontSize="10">AtlasVPN Fleet Controller</text>
                    </g>
                  )}

                  {/* Edge & Exit Isometric Server Cards */}
                  {nodes.map((node) => {
                    const pos = positions[node.id];
                    if (!pos) return null;
                    const isEdge = node.role === "iran_edge";
                    const isSelected = selectedNodeId === node.id;
                    const accent = node.is_killed ? "#f87171" : node.status === "online" ? (isEdge ? "#0ea5e9" : "#10b981") : "#f59e0b";
                    return (
                      <g
                        key={node.id}
                        transform={`translate(${pos.x}, ${pos.y})`}
                        className="cursor-move outline-none"
                        tabIndex={0}
                        role="button"
                        aria-label={`${node.name} (${node.role})`}
                        onKeyDown={(e) => handleCardKeyDown(node.id, e)}
                        onMouseDown={(e) => {
                          e.stopPropagation();
                          if (connectFromEdgeId && !isEdge) {
                            setEditingLink(null);
                            setDefaultEdgeId(connectFromEdgeId);
                            setDefaultExitId(node.id);
                            setConnectFromEdgeId(null);
                            setModalOpen(true);
                            return;
                          }
                          setSelectedNodeId(node.id);
                          setSelectedLinkId(null);
                          draggingRef.current = { id: node.id, startX: e.clientX, startY: e.clientY, orig: pos };
                        }}
                      >
                        {/* Isometric top & right bevel */}
                        <polygon points="0,12 18,0 188,0 170,12" fill={accent} fillOpacity="0.16" stroke={accent} strokeOpacity="0.4" />
                        <polygon points="170,12 188,0 188,62 170,74" fill={accent} fillOpacity="0.1" stroke={accent} strokeOpacity="0.3" />
                        <rect
                          x="0"
                          y="12"
                          width="170"
                          height="62"
                          rx="8"
                          fill="#101015"
                          stroke={isSelected ? "#ffffff" : accent}
                          strokeWidth={isSelected ? 1.8 : 1.1}
                        />
                        <circle cx="16" cy="30" r="4" fill={accent} />
                        <text x="27" y="34" fill="#fafafa" fontSize="11.5" fontWeight="700">
                          {node.name.slice(0, 18)}
                        </text>
                        <text x="14" y="50" fill="#a1a1aa" fontSize="10">
                          {isEdge ? "EDGE" : `EXIT (${node.region})`} • {node.public_ip}
                        </text>
                        <text x="14" y="65" fill="#71717a" fontSize="9.5">
                          {node.status.toUpperCase()} • {node.last_latency_ms}ms • CPU {Math.round(node.cpu_percent)}%
                        </text>
                      </g>
                    );
                  })}
                </g>
              </svg>
            </div>
          </Card>

          {/* Inspector & Two-Peer Job Progress Sidebar */}
          <div className="space-y-4">
            <Card>
              <CardHeader>
                <CardTitle>{locale === "fa" ? "جزئیات انتخاب‌شده" : "Selection Inspector"}</CardTitle>
              </CardHeader>
              <CardContent className="space-y-3 text-xs">
                {selectedLink ? (
                  <>
                    <div className="flex items-center justify-between">
                      <span className="font-bold text-white text-sm">{selectedLink.name}</span>
                      <Badge variant={selectedLink.state === "active" ? "success" : selectedLink.state === "failed" ? "danger" : "warning"}>
                        {selectedLink.state} (rev {selectedLink.revision})
                      </Badge>
                    </div>
                    <div className="space-y-1 text-zinc-400">
                      <div>Mode: <strong className="text-zinc-200 uppercase">{selectedLink.mode}</strong></div>
                      <div>Observed Active: <strong className="text-sky-300">{selectedLink.observed_active_direction || "—"}</strong></div>
                      <div>Redundancy: <strong className="text-zinc-200">{selectedLink.last_health?.redundancy_state || "unknown"}</strong></div>
                      <div dir="ltr" className="tabular">
                        Carriers: {selectedLink.last_health?.live_carriers ?? 0}/{selectedLink.carrier_count} • Streams: {selectedLink.last_health?.active_streams ?? 0}
                      </div>
                      <div dir="ltr" className="tabular">
                        Loopback: 127.0.0.1:{selectedLink.loopback_port}
                      </div>
                    </div>
                    <div className="flex flex-wrap gap-2 pt-2">
                      <Button
                        size="sm"
                        variant="outline"
                        onClick={() => {
                          setEditingLink(selectedLink);
                          setModalOpen(true);
                        }}
                      >
                        <ArrowLeftRight className="h-3.5 w-3.5" />
                        {locale === "fa" ? "ویرایش / تست" : "Edit / Test"}
                      </Button>
                      <Button size="sm" variant="destructive" onClick={() => setDeleteTarget(selectedLink)}>
                        <Trash2 className="h-3.5 w-3.5" />
                        {locale === "fa" ? "حذف" : "Delete"}
                      </Button>
                    </div>
                  </>
                ) : selectedNode ? (
                  <>
                    <div className="flex items-center justify-between">
                      <span className="font-bold text-white text-sm">{selectedNode.name}</span>
                      <StatusDot tone={selectedNode.status === "online" ? "online" : "danger"} label={selectedNode.status} />
                    </div>
                    <div className="text-zinc-400 space-y-1 tabular" dir="ltr">
                      <div>IP: {selectedNode.public_ip} • Role: {selectedNode.role}</div>
                      <div>Agent: {selectedNode.agent_version || "legacy"} • Xray: {selectedNode.xray_version || "—"}</div>
                      <div>Tunnel Engine: {selectedNode.capabilities?.tunnel_engine ? "Enabled" : "Disabled"}</div>
                    </div>
                    {selectedNode.role === "iran_edge" && (
                      <Button
                        size="sm"
                        variant="outline"
                        onClick={() => setConnectFromEdgeId((cur) => (cur === selectedNode.id ? null : selectedNode.id))}
                      >
                        <Plus className="h-3.5 w-3.5" />
                        {connectFromEdgeId === selectedNode.id
                          ? locale === "fa" ? "لغو حالت اتصال" : "Cancel Connect Mode"
                          : locale === "fa" ? "اتصال به یک یا چند سرور خارج" : "Connect to Foreign Exit(s)"}
                      </Button>
                    )}
                  </>
                ) : (
                  <div className="text-zinc-500">
                    {locale === "fa"
                      ? "روی یک سرور یا لینک در نمودار کلیک کنید (یا از کلیدهای جهت‌نما برای جابجایی کارت‌ها استفاده کنید)."
                      : "Select a server card or tunnel link on the canvas (use arrow keys to nudge cards)."}
                  </div>
                )}
              </CardContent>
            </Card>

            {/* Two-Peer Job Progress (Never shows green just for queued) */}
            <Card>
              <CardHeader>
                <CardTitle className="flex items-center gap-2">
                  <Activity className="h-4 w-4 text-sky-400" />
                  {locale === "fa" ? "وضعیت اعمال دوطرفه (Jobs)" : "Two-Peer Apply Progress"}
                </CardTitle>
              </CardHeader>
              <CardContent className="space-y-2 max-h-64 overflow-y-auto">
                {jobs.length === 0 ? (
                  <div className="text-xs text-zinc-500">{locale === "fa" ? "عملیاتی ثبت نشده است." : "No tunnel jobs yet."}</div>
                ) : (
                  jobs.slice(0, 8).map((j) => (
                    <div key={j.id} className="rounded-xl border border-white/[0.06] bg-zinc-950/60 p-2.5 text-[11px] space-y-1">
                      <div className="flex items-center justify-between">
                        <span className="font-semibold text-zinc-200 uppercase">{j.action} (rev {j.target_revision})</span>
                        <Badge variant={j.state === "active" || j.state === "removed" ? "success" : j.state === "failed" ? "danger" : "warning"}>
                          {j.state}
                        </Badge>
                      </div>
                      <div className="text-zinc-500 tabular" dir="ltr">
                        Edge: {j.edge_status} • Exit: {j.exit_status} • Try {j.attempts}/{j.max_attempts}
                      </div>
                      {j.last_error && (
                        <div className="text-red-400 flex items-start gap-1">
                          <AlertTriangle className="h-3.5 w-3.5 shrink-0 mt-0.5" />
                          <span className="truncate">{j.last_error}</span>
                        </div>
                      )}
                      {j.state === "failed" && (
                        <Button size="sm" variant="outline" className="h-6 text-[10px]" onClick={() => retryJobMut.mutate(j.id)}>
                          <RefreshCw className="h-3 w-3" />
                          {locale === "fa" ? "تلاش مجدد" : "Retry Failed Peer"}
                        </Button>
                      )}
                    </div>
                  ))
                )}
              </CardContent>
            </Card>
          </div>
        </div>
      ) : (
        /* Accessible Synchronized Table View for Touch / Keyboard / Small Screens */
        <Card>
          <CardHeader>
            <CardTitle>{locale === "fa" ? "فهرست لینک‌های تانل (نمای جدولی همگام)" : "Synchronized Tunnel Links Table"}</CardTitle>
          </CardHeader>
          <CardContent>
            <div className="overflow-x-auto">
              <table className="w-full text-xs">
                <thead>
                  <tr className="border-b border-white/[0.07] text-zinc-400">
                    <th className="py-2 text-start">{locale === "fa" ? "نام" : "Name"}</th>
                    <th className="py-2 text-start">Edge → Exit</th>
                    <th className="py-2 text-start">Mode</th>
                    <th className="py-2 text-start">Carriers</th>
                    <th className="py-2 text-start">State / Redundancy</th>
                    <th className="py-2 text-end">{locale === "fa" ? "عملیات" : "Actions"}</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-white/[0.05]">
                  {links.map((lk) => (
                    <tr key={lk.id} className="hover:bg-white/[0.02]">
                      <td className="py-2.5 font-medium text-zinc-100">{lk.name}</td>
                      <td className="py-2.5 text-zinc-400 tabular" dir="ltr">
                        {lk.edge_node_name} → {lk.exit_node_name} (:{lk.loopback_port})
                      </td>
                      <td className="py-2.5 uppercase">{lk.mode}</td>
                      <td className="py-2.5 tabular" dir="ltr">
                        {lk.last_health?.live_carriers ?? 0}/{lk.carrier_count}
                      </td>
                      <td className="py-2.5">
                        <Badge variant={lk.state === "active" ? "success" : lk.state === "failed" ? "danger" : "warning"}>
                          {lk.state} • {lk.last_health?.redundancy_state || "unknown"}
                        </Badge>
                      </td>
                      <td className="py-2.5 text-end space-x-1">
                        <Button
                          size="sm"
                          variant="outline"
                          onClick={() => {
                            setEditingLink(lk);
                            setModalOpen(true);
                          }}
                        >
                          {locale === "fa" ? "ویرایش" : "Edit"}
                        </Button>
                        <Button size="sm" variant="destructive" onClick={() => setDeleteTarget(lk)}>
                          {locale === "fa" ? "حذف" : "Delete"}
                        </Button>
                      </td>
                    </tr>
                  ))}
                  {links.length === 0 && (
                    <tr>
                      <td colSpan={6} className="py-8 text-center text-zinc-500">
                        {locale === "fa" ? "هنوز لینک تانلی ساخته نشده است." : "No tunnel links configured yet."}
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
            </div>
          </CardContent>
        </Card>
      )}

      <TunnelLinkFormModal
        open={modalOpen}
        onClose={() => setModalOpen(false)}
        nodes={nodes}
        flags={flags}
        initialLink={editingLink}
        defaultEdgeId={defaultEdgeId}
        defaultExitId={defaultExitId}
      />

      <ConfirmModal
        open={Boolean(deleteTarget)}
        onClose={() => setDeleteTarget(null)}
        onConfirm={() => deleteTarget && deleteLinkMut.mutate(deleteTarget.id)}
        title={locale === "fa" ? "حذف لینک تانل" : "Remove Tunnel Link"}
        description={
          locale === "fa"
            ? `آیا مطمئن هستید می‌خواهید لینک «${deleteTarget?.name}» را متوقف و حذف کنید؟`
            : `Stop and remove tunnel link "${deleteTarget?.name}" on both peers?`
        }
        confirmLabel={locale === "fa" ? "تایید حذف" : "Remove Link"}
        tone="danger"
      />
    </div>
  );
}
