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
  link_id?: string | null;
  traffic_multiplier: number;
  is_active: boolean;
  priority: number;
  last_latency_ms: number;
  last_checked_at: string | null;
  last_e2e_ok?: boolean | null;
  last_e2e_revision?: number;
  last_e2e_direction?: string;
  created_at: string;
  updated_at: string;
}

export interface AgentCapabilities {
  agent_version?: string;
  xray_version?: string;
  tunnel_engine: boolean;
  supported_modes?: string[];
  supported_transports?: string[];
  experimental_transports?: string[];
  kernel_helper_available?: boolean;
  supported_kernel_modes?: string[];
  supports_proxy_proto_v2?: boolean;
  supports_service_maps?: boolean;
  supports_tls_compat_profile?: boolean;
  host_arch?: string;
  host_os?: string;
  host_fingerprint?: string;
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
  agent_version?: string;
  xray_version?: string;
  capabilities?: AgentCapabilities;
  host_fingerprint?: string;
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

export type TunnelMode = "forward" | "reverse" | "automatic" | "kernel";
export type TunnelTransport =
  | "tls"
  | "ws"
  | "grpc"
  | "tcp"
  | "quic"
  | "kcp"
  | "ssh"
  | "stealth"
  | "dns_udp"
  | "icmp";

export interface TunnelFeatureFlags {
  tunnels_enabled: boolean;
  automatic_mode_enabled: boolean;
  experimental_transports_enabled: boolean;
  kernel_links_enabled: boolean;
  proxy_protocol_v2_enabled: boolean;
}

export interface TunnelEndpointItem {
  id?: string;
  direction: "forward" | "reverse";
  position: number;
  peer_address: string;
  port: number;
  transport: TunnelTransport;
  options?: Record<string, unknown>;
  credential_ref?: string;
  is_active?: boolean;
}

export interface TunnelDirectionHealth {
  direction: string;
  healthy: boolean;
  desired_carriers: number;
  live_carriers: number;
  active_streams: number;
  latency_ms: number;
  endpoint_id?: string;
  transport?: string;
  last_checked_at?: string | null;
  failure_class?: string;
}

export interface TunnelLinkHealth {
  revision: number;
  redundancy_state?: "both_healthy" | "degraded_redundancy" | "single_healthy" | "down" | "unknown";
  active_direction?: string;
  desired_carriers: number;
  live_carriers: number;
  active_streams: number;
  bytes_sent: number;
  bytes_received: number;
  overhead_bytes?: number;
  reconnects: number;
  stalls: number;
  age_seconds: number;
  rtt_ms?: number | null;
  last_success_at?: string | null;
  last_failure_class?: string;
  directions?: TunnelDirectionHealth[];
}

export interface TunnelLinkItem {
  id: string;
  name: string;
  edge_node_id: string;
  edge_node_name?: string;
  edge_public_ip?: string;
  exit_node_id: string;
  exit_node_name?: string;
  exit_public_ip?: string;
  exit_region?: string;
  mode: TunnelMode;
  preset: "balanced" | "low_latency" | "high_concurrency" | "throughput";
  carrier_count: number;
  forward_slots?: number;
  reverse_slots?: number;
  kernel_mode?: string | null;
  loopback_port: number;
  enabled: boolean;
  revision: number;
  state: "planned" | "prepared" | "verifying" | "active" | "draining" | "removed" | "failed";
  observed_active_direction: string;
  config_options?: {
    lab_mode?: boolean;
    tls_compat?: {
      enabled?: boolean;
      client_hello_fragment?: boolean;
      fragment_length?: number;
      fragment_delay_ms?: number;
      preset_name?: string;
    };
  };
  last_switch_at?: string | null;
  last_switch_reason?: string;
  switch_count: number;
  monthly_budget_bytes: number;
  monthly_used_bytes: number;
  budget_stop_on_cap: boolean;
  budget_warn_percent: number;
  budget_reset_day: number;
  budget_stopped_at?: string | null;
  last_health: TunnelLinkHealth;
  endpoints: TunnelEndpointItem[];
  attached_route_ids?: string[];
  created_at: string;
  updated_at: string;
}

export interface TunnelPlanPreview {
  plan_id: string;
  link_id?: string | null;
  action: string;
  base_revision: number;
  target_revision: number;
  edge_host: string;
  exit_host: string;
  mode: TunnelMode;
  forward_slots: number;
  reverse_slots: number;
  loopback_target: string;
  port_changes: string[];
  firewall_changes: string[];
  credentials_required: string[];
  affected_route_ids: string[];
  affected_route_names: string[];
  expected_interruption: string;
  rollback_steps: string[];
  warnings?: string[];
  expires_at: string;
}

export interface TunnelJobItem {
  id: string;
  link_id: string;
  action: string;
  target_revision: number;
  state: string;
  edge_node_id: string;
  exit_node_id: string;
  edge_ack_revision: number;
  exit_ack_revision: number;
  edge_status: string;
  exit_status: string;
  attempts: number;
  max_attempts: number;
  last_error?: string;
  created_at: string;
  updated_at: string;
}

export interface TopologyLayout {
  id: string;
  version: number;
  nodes_json: Record<string, { x: number; y: number }>;
  viewport_json: { x: number; y: number; zoom: number };
  updated_at?: string;
}

export interface DiagnosticFinding {
  id: string;
  category: string;
  severity: "info" | "warning" | "critical";
  target_type: string;
  target_id: string;
  target_name: string;
  summary: string;
  repairable: boolean;
  repair_kind?: string;
}

export interface AlertWebhookItem {
  id: string;
  name: string;
  url: string;
  enabled: boolean;
  min_severity: "info" | "warning" | "critical";
  last_status_code: number;
  last_error?: string;
  failure_count: number;
  last_sent_at?: string | null;
}

export interface FleetGrantItem {
  id: string;
  expected_host: string;
  role: "iran_edge" | "foreign_exit";
  region: string;
  node_name: string;
  expires_at: string;
  used_at?: string | null;
  revoked_at?: string | null;
  created_at: string;
}

export interface PathBenchmarkItem {
  id: string;
  source_node_id: string;
  target_node_id?: string | null;
  kind: "host" | "path";
  direction?: string;
  transport?: string;
  region?: string;
  auth_ms: number;
  ttfb_ms: number;
  loss_percent: number;
  cpu_percent: number;
  mem_mb: number;
  sample_count: number;
  status: string;
  error_message?: string;
  created_at: string;
}

export interface CertStatusItem {
  name: string;
  path: string;
  present: boolean;
  subject?: string;
  not_after?: string | null;
  days_remaining: number;
}
