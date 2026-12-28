export interface Admin {
  id: string;
  username: string;
  role: string;
  is_active?: boolean;
  mfa_enabled?: boolean;
  last_login_at: string | null;
}

export interface RealityConfig {
  private_key?: string;
  public_key?: string;
  short_id?: string;
  sni?: string;
  dest?: string;
  fingerprint?: string;
  flow?: string;
  bridge_uuid?: string;
}

export interface NodeRouteItem {
  id: string;
  name: string;
  iran_node_id: string;
  iran_node_name?: string;
  iran_public_ip?: string;
  foreign_node_id: string;
  foreign_node_name?: string;
  foreign_region?: string;
  foreign_status?: "online" | "degraded" | "offline" | "killed";
  listen_port: number;
  traffic_multiplier: number;
  is_active: boolean;
  priority: number;
  last_latency_ms: number;
  last_checked_at: string | null;
  created_at: string;
  updated_at: string;
}

export interface NodeItem {
  id: string;
  name: string;
  role: "iran_edge" | "foreign_exit";
  region: string;
  public_ip: string;
  domain: string;
  listen_bind_ip?: string;
  agent_port: number;
  agent_token?: string;
  xray_port: number;
  protocol: string;
  protocol_config: RealityConfig;
  traffic_multiplier: number;
  upstream_node_id: string | null;
  upstream_node_name?: string;
  allow_direct_exit?: boolean;
  is_active: boolean;
  is_killed: boolean;
  status: "online" | "degraded" | "offline" | "killed";
  desired_revision?: number;
  applied_revision?: number;
  last_sync_at?: string | null;
  last_sync_error?: string;
  last_seen_at: string | null;
  last_latency_ms: number;
  cpu_percent: number;
  ram_percent: number;
  disk_percent: number;
  active_connections: number;
  total_traffic_bytes: number;
}

export interface SubscriptionItem {
  id: string;
  user_id: string;
  user_display_name?: string;
  name: string;
  sub_token: string;
  xray_uuid: string;
  status: "active" | "disabled" | "expired" | "limited" | "revoked";
  provisioning_state?: "pending" | "ready" | "failed";
  data_limit_bytes: number;
  raw_used_bytes: number;
  billed_used_bytes: number;
  traffic_multiplier: number;
  expires_at: string | null;
  max_connections: number;
  last_online_at: string | null;
  online_ip_count: number;
  iran_direct: boolean;
  support_ref?: string;
  note: string;
  sub_url: string;
  created_at: string;
}

export interface AlertEvent {
  id: number;
  severity: "info" | "warning" | "critical";
  event_type: string;
  node_id: string | null;
  message: string;
  created_at: string;
}

export interface DashboardStats {
  total_users: number;
  total_subscriptions: number;
  active_subscriptions: number;
  total_nodes: number;
  online_nodes: number;
  killed_nodes: number;
  total_raw_traffic_bytes: number;
  total_billed_bytes: number;
  iran_total_traffic_bytes: number;
  foreign_total_traffic_bytes: number;
  global_kill_switch: boolean;
  time_frozen: boolean;
  time_frozen_at: string | null;
  global_multiplier: number;
  recent_alerts: AlertEvent[];
}

export interface PlanItem {
  id: string;
  name: string;
  description: string;
  data_limit_bytes: number;
  duration_days: number;
  price: number;
  stars_price?: number;
  traffic_multiplier: number;
  max_connections: number;
  is_active: boolean;
}

export interface TrafficChartPoint {
  date: string;
  raw_bytes: number;
  billed_bytes: number;
}

export interface SupportContact {
  url?: string;
  label?: string;
  email?: string;
}

export interface PublicSubInfo {
  brand_name: string;
  name: string;
  status: "active" | "pending" | "frozen" | "disabled" | "expired" | "limited" | "revoked" | "unavailable";
  entitlement_reason?: string;
  provisioning_state?: string;
  time_frozen?: boolean;
  data_limit_bytes: number;
  raw_used_bytes?: number;
  billed_used_bytes: number;
  remaining_bytes: number;
  traffic_multiplier?: number;
  max_connections?: number;
  expires_at: string | null;
  last_synced_at?: string | null;
  support_ref?: string;
  support_contact?: SupportContact;
  iran_direct_enabled?: boolean;
  sub_url: string;
  v2ray_sub_url?: string;
  mihomo_sub_url?: string;
  v2raytun_link: string;
  hiddify_link?: string;
  clash_link?: string;
  usage_convention_note?: string;
  configs: {
    listener_id?: string;
    node_name: string;
    region: string;
    protocol: string;
    uri: string;
  }[];
}
