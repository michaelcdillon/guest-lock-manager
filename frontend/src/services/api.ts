/**
 * API Client Service
 * 
 * Provides type-safe access to the REST API endpoints.
 */

// Resolve API base relative to current page so ingress prefixes are preserved
const API_BASE = new URL('./api', window.location.href).pathname;

/** Standard API error response */
interface ApiError {
  error: string;
  message: string;
  details?: unknown;
}

/** Health check response */
export interface HealthResponse {
  status: string;
  ha_connected: boolean;
  db_connected: boolean;
}

/** System status response */
export interface StatusResponse {
  ha_connected: boolean;
  ha_version?: string;
  zwave_js_ui_available: boolean;
  zigbee2mqtt_available: boolean;
  calendars_count: number;
  locks_count: number;
  active_guest_pins: number;
  active_static_pins: number;
  next_sync_at?: string;
  pending_operations: number;
}

/** Calendar subscription */
export interface Calendar {
  id: string;
  name: string;
  url: string;
  sync_interval_min: number;
  last_sync_at?: string;
  sync_status: 'pending' | 'syncing' | 'success' | 'error';
  sync_error?: string;
  enabled: boolean;
  /** How guest codes are made: phone | phone4 | dates | confirmation | random */
  code_method: CodeMethod;
}

/** A booking on the dashboard */
export interface DashStay {
  id: string;
  name: string;
  calendar_name: string;
  confirmation_code?: string;
  reservation_url?: string;
  pin_code: string;
  code_source: string;
  valid_from: string;
  valid_until: string;
  checkin_date: string;
  checkout_date: string;
  early_checkin?: string;
  late_checkout?: string;
  locks_assigned: number;
  locks_on: number;
  guest_locks: number;
}

export interface DashboardData {
  current?: DashStay;
  next?: DashStay;
  upcoming: DashStay[];
  attention: { severity: 'danger' | 'warning'; title: string; detail?: string; page: string }[];
  events: (LockEvent & { lock_id: string; lock_name: string })[];
  calendars: number;
}

/** An API token (the secret is only returned when created). */
export interface ApiToken {
  id: string;
  name: string;
  scope: 'read' | 'lock' | 'full';
  prefix: string;
  created_at: string;
  expires_at?: string;
  last_used_at?: string;
  last_used_ip?: string;
  expired: boolean;
}

export type CodeMethod = 'phone' | 'phone4' | 'dates' | 'confirmation' | 'random';

/** Code methods a calendar can use, for pickers. */
export const CODE_METHODS: { value: CodeMethod; label: string; help: string }[] = [
  { value: 'phone', label: 'Check-in day + phone last 4', help: "e.g. arriving on the 24th, phone ending 1234 → 241234 (4-digit locks: just 1234)." },
  { value: 'phone4', label: 'Phone last 4 only', help: 'The last 4 digits of the phone number, with no check-in day, e.g. phone ending 1234 → 1234. For locks with longer slots (e.g. 6 digits) that also accept 4-digit codes; a lock set to accept only one code length refuses it.' },
  { value: 'dates', label: 'Stay dates', help: 'Check-in month and day + checkout day, e.g. Dec 24–27 → 122427.' },
  { value: 'confirmation', label: 'From the confirmation code', help: "Digits derived from the booking's confirmation code: fixed for the booking, not guessable from it." },
  { value: 'random', label: 'Random', help: 'A random code.' },
];

/** Managed lock */
export interface Lock {
  id: string;
  entity_id: string;
  name: string;
  protocol: string;
  total_slots: number;
  /** @deprecated Old per-lock counts; slots are managed on Lock PIN management. */
  guest_slots: number;
  /** @deprecated */
  static_slots: number;
  /** Code length the lock accepts; absent when unknown. */
  pin_length?: number;
  /** 'config': the lock's own setting, enforced exactly. 'codes': inferred from codes on the lock. */
  pin_length_source?: 'config' | 'codes';
  /** Whether calendar guest PINs / static PINs may go on this lock. */
  guest_eligible?: boolean;
  static_eligible?: boolean;
  eligibility_note?: string;
  /** Shared length of guest codes across all locks (0 = Settings range). */
  guest_pin_length?: number;
  /** Slot summary: this lock's part of the shared guest range (0 when none fits). */
  guest_range_start?: number;
  guest_range_end?: number;
  guest_pins_in_use?: number;
  static_pins_in_use?: number;
  reserved_slots?: number;
  total_slots_source?: 'lock' | 'user';
  /** Calendar guest codes go to this lock. */
  guest_enabled?: boolean;
  online: boolean;
  state: string;
  battery_level?: number;
  last_seen_at?: string;
  direct_integration?: string;
}

/** Guest PIN */
export interface GuestPin {
  id: string;
  calendar_id: string;
  event_uid: string;
  event_summary?: string;
  pin_code: string;
  generation_method: string;
  valid_from: string;
  valid_until: string;
  status: 'pending' | 'active' | 'expired' | 'conflict';
}

/** A booking with its code, times and locks (Guests page). */
export interface Guest {
  id: string;
  calendar_id: string;
  calendar_name: string;
  event_summary?: string;
  pin_code: string;
  generation_method: string;
  valid_from: string;
  valid_until: string;
  status: 'pending' | 'active' | 'expired' | 'conflict';
  cancelled: boolean;
  checkin_date: string;
  checkout_date: string;
  early_checkin?: string;
  late_checkout?: string;
  default_checkin: string;
  default_checkout: string;
  locks: { lock_id: string; lock_name: string; slot_number: number; sync_status: string; on_lock: boolean; error?: string }[];
  limits?: { earliest_checkin: string; latest_checkout: string; prev_guest?: string; next_guest?: string };
  code_source: string;
  code_method: string;
  code_note?: string;
  confirmation_code?: string;
  reservation_url?: string;
  phone_last4?: string;
}

/** Static PIN */
export interface StaticPin {
  id: string;
  name: string;
  pin_code: string;
  enabled: boolean;
  always_active: boolean;
  slot_number?: number;
  /** True while its codes are being cleared from the locks before removal. */
  deleting?: boolean;
  schedules?: PinSchedule[];
  /** IDs of the locks this PIN is assigned to. Sent on create/update to choose locks. */
  lock_ids?: string[];
  /** Per-lock assignment details (read-only). */
  locks?: StaticPinLock[];
  /** The schedule has the code on the locks right now (it's cleared outside the schedule). */
  active_now?: boolean;
}

/** A static PIN's assignment to one lock */
export interface StaticPinLock {
  lock_id: string;
  lock_name: string;
  slot_number: number;
  sync_status: 'pending' | 'synced' | 'failed';
  last_synced_at?: string;
  last_error?: string;
  /** The lock was unassigned; its code is being cleared. */
  removing?: boolean;
  /** A refresh found the lock doesn't hold what was written (needs a re-write). */
  mismatch?: string;
  /** In-progress lock write: waiting for the batch window, or being written. */
  phase?: 'queued' | 'writing';
  phase_op?: 'set' | 'clear';
  phase_since?: string;
}

/** PIN schedule (day/time restriction) */
export interface PinSchedule {
  id?: string;
  day_of_week: number;
  start_time: string;
  end_time: string;
}

/** Settings */
export interface Settings {
  default_sync_interval_min: string;
  min_pin_length: string;
  max_pin_length: string;
  checkin_time: string;
  checkout_time: string;
  battery_efficient_mode: string;
  batch_window_seconds: string;
  /** Saved URL; "" = discover automatically. */
  zwave_js_ui_ws_url: string;
  /** Read-only: the Z-Wave JS server address in use and how it was chosen. */
  zwave_js_ui_ws_url_effective?: string;
  zwave_js_ui_ws_url_auto?: boolean;
  zwave_js_ui_ws_url_from_option?: boolean;
  zwave_connected?: boolean;
}

/** Lock activity */
export interface LockEvent {
  at: string;
  kind: 'access' | 'alarm' | 'power' | 'command';
  label: string;
  slot?: number;
  pin_name?: string;
}

/** Live lock status */
export interface LockStatus {
  lock_id: string;
  state: string;
  online: boolean;
  battery_level?: number;
  battery_low: boolean;
  alerts: string[];
  last_activity?: LockEvent;
  live: boolean;
  node_id?: number;
  node_status?: 'alive' | 'dead' | 'asleep' | 'awake' | 'unknown';
  node_ready: boolean;
  interviewing: boolean;
  bolt_status?: string;
  state_note?: string;
}

/** Slot map */
export type SlotKind = 'empty' | 'guestfree' | 'guest' | 'static' | 'unimported' | 'hidden' | 'reserved' | 'unknown';

export interface SlotOwner {
  type: 'static' | 'guest' | 'reserved' | 'import';
  id?: string;
  name: string;
  sync_status?: string;
  last_error?: string;
  note?: string;
  valid_from?: string;
  valid_until?: string;
}

export interface SlotCell {
  slot: number;
  kind: SlotKind;
  lock_state: 'empty' | 'code' | 'hidden' | 'unknown' | 'unreadable';
  code?: string;
  in_guest_range: boolean;
  owner?: SlotOwner;
  next?: { id: string; name: string; valid_from: string };
  badge?: string;
  conflict?: string;
  warning?: string;
  write?: boolean;
}

export interface ScanStatus {
  running: boolean;
  done: number;
  total: number;
  unanswered: number;
  error?: string;
  finished_at?: string;
}

export interface LockSlotMap {
  lock_id: string;
  name: string;
  entity_id: string;
  protocol: string;
  total_slots: number;
  /** "lock" when the lock reports its slot count (read-only), "user" when entered by hand. */
  total_slots_source?: 'lock' | 'user';
  guest_enabled: boolean;
  /** This lock's part of the shared guest range (start 0 / end -1 when none fits). */
  guest_slot_start: number;
  guest_slot_end: number;
  readable: boolean;
  read_error?: string;
  /** Recent writes got no answer on read-back: codes may not be on the lock. */
  write_warning?: string;
  known_slots: number;
  hides_codes: boolean;
  pin_length: number;
  pin_length_source?: 'config' | 'codes';
  has_pin_length_param: boolean;
  guest_eligible: boolean;
  static_eligible: boolean;
  eligibility_note?: string;
  guest_pin_length: number;
  scan?: ScanStatus;
  cells: SlotCell[];
  guest_range_issues: number;
  unknown_slots: number;
}

export interface GuestRange { start: number; end: number; default: boolean }

export interface SlotMap {
  locks: LockSlotMap[];
  fingerprint: string;
  guest_range: GuestRange;
}

export interface VerifyResult {
  lock_id: string;
  lock_name: string;
  slot_number: number;
  result: 'ok' | 'empty_ok' | 'hidden' | 'missing' | 'different' | 'should_be_empty' | 'not_written' | 'unreadable';
  detail: string;
  mismatch: boolean;
}

export interface SlotSuggestion {
  lock_id: string;
  slot: number;
  current: boolean;
  note?: string;
  taken: Record<string, string>;
}

export interface SlotRef { lock_id: string; slot: number; note?: string }

export interface SlotDecisions {
  imports: { name: string; source: SlotRef; code?: string; targets: SlotRef[] }[];
  reserves: SlotRef[];
  unreserves: SlotRef[];
  moves: { static_pin_id: string; lock_id: string; slot: number }[];
  allow_overwrite: { static_pin_id: string; lock_id: string }[];
  clears: SlotRef[];
}

export interface SlotConflict {
  lock_id: string;
  slot: number;
  name: string;
  reason: string;
  static_pin_id?: string;
  can_move: boolean;
  can_overwrite: boolean;
}

export interface SlotSummary {
  static_pins_created: number;
  slots_reserved: number;
  slots_unreserved: number;
  slots_cleared: number;
  lock_writes: number;
  conflicts: number;
  unknown_slots: number;
  guest_range_issues: number;
}

export interface SlotPreview {
  now: SlotMap;
  after: SlotMap;
  summary: SlotSummary;
  conflicts: SlotConflict[];
  errors: string[];
  fingerprint: string;
}

/** Error carrying the HTTP status and parsed body. */
export class ApiRequestError extends Error {
  constructor(message: string, public status: number, public body: any) {
    super(message);
  }
}

/**
 * Make an API request with error handling.
 */
const TOKEN_KEY = 'glm_api_token';

/** The API token saved in this browser (only needed outside the HA sidebar). */
export function getApiToken(): string | null {
  try { return localStorage.getItem(TOKEN_KEY); } catch { return null; }
}

let asking: Promise<boolean> | null = null;

/** Ask once (shared by parallel requests) for a token; true if one was given. */
function askForApiToken(hadToken: boolean): Promise<boolean> {
  if (!asking) {
    asking = Promise.resolve().then(() => {
      const t = window.prompt(
        (hadToken ? 'The saved API token was rejected (revoked or expired).\n\n' : '') +
        'This page was opened directly, not from the Home Assistant sidebar, so it needs an API token.\n' +
        'Create one in Settings → API tokens from the Home Assistant sidebar, then paste it here:');
      if (t && t.trim()) {
        localStorage.setItem(TOKEN_KEY, t.trim());
        return true;
      }
      localStorage.removeItem(TOKEN_KEY);
      return false;
    }).finally(() => { setTimeout(() => { asking = null; }, 0); });
  }
  return asking;
}

async function request<T>(
  method: string,
  path: string,
  body?: unknown
): Promise<T> {
  const url = `${API_BASE}${path}`;
  const headers: Record<string, string> = { 'Content-Type': 'application/json' };
  const token = getApiToken();
  if (token) headers.Authorization = `Bearer ${token}`;
  const options: RequestInit = { method, headers };

  if (body) {
    options.body = JSON.stringify(body);
  }

  const response = await fetch(url, options);

  if (response.status === 401 && path !== '/whoami') {
    // Opened directly on :8099 rather than through the HA sidebar.
    if (await askForApiToken(Boolean(token))) return request<T>(method, path, body);
  }

  if (!response.ok) {
    const error: ApiError = await response.json().catch(() => ({
      error: 'unknown_error',
      message: `HTTP ${response.status}: ${response.statusText}`,
    }));
    throw new ApiRequestError(error.message, response.status, error);
  }

  // Handle empty responses
  const text = await response.text();
  if (!text) {
    return {} as T;
  }

  return JSON.parse(text) as T;
}

/**
 * API client with methods for all endpoints.
 */
export const api = {
  // Health & Status
  getHealth: () => request<HealthResponse>('GET', '/health'),
  getStatus: () => request<StatusResponse>('GET', '/status'),

  // Calendars
  getCalendars: () => request<Calendar[]>('GET', '/calendars'),
  getCalendar: (id: string) => request<Calendar>('GET', `/calendars/${id}`),
  createCalendar: (data: Partial<Calendar>) =>
    request<Calendar>('POST', '/calendars', data),
  updateCalendar: (id: string, data: Partial<Calendar>) =>
    request<Calendar>('PUT', `/calendars/${id}`, data),
  deleteCalendar: (id: string) => request<void>('DELETE', `/calendars/${id}`),
  syncCalendar: (id: string) =>
    request<{ status: string }>('POST', `/calendars/${id}/sync`),
  getCalendarLocks: (id: string) => request<string[]>('GET', `/calendars/${id}/locks`),
  setCalendarCodeMethod: (id: string, method: CodeMethod) =>
    request<{ code_method: string; pins_updated?: number; sync_error?: string }>('PUT', `/calendars/${id}/code-method`, { code_method: method }),
  getDashboard: () => request<DashboardData>('GET', '/dashboard'),
  whoami: () => request<{ ingress: boolean; scope?: string; token_name?: string }>('GET', '/whoami'),
  listTokens: () => request<ApiToken[]>('GET', '/tokens'),
  createToken: (name: string, scope: string, expiresInDays: number) =>
    request<{ token: string; info: ApiToken }>('POST', '/tokens', { name, scope, expires_in_days: expiresInDays }),
  revokeToken: (id: string) => request<void>('DELETE', `/tokens/${id}`),
  updateCalendarLocks: (id: string, lockIds: string[]) =>
    request<void>('PUT', `/calendars/${id}/locks`, { lock_ids: lockIds }),

  // Locks
  getLocks: () => request<Lock[]>('GET', '/locks'),
  getLock: (id: string) => request<Lock>('GET', `/locks/${id}`),
  discoverLocks: () => request<Lock[]>('POST', '/locks/discover'),
  updateLock: (id: string, data: { name: string }) =>
    request<Lock>('PUT', `/locks/${id}`, data),
  deleteLock: (id: string) => request<void>('DELETE', `/locks/${id}`),
  getLockStatus: () => request<LockStatus[]>('GET', '/locks/status'),
  getLockEvents: (id: string, limit = 10) => request<LockEvent[]>('GET', `/locks/${id}/events?limit=${limit}`),
  refreshLock: (id: string) =>
    request<{ result: { responded: boolean; errors: string[] }; status: LockStatus[] }>('POST', `/locks/${id}/refresh`),
  lockLock: (id: string) => request<void>('POST', `/locks/${id}/lock`),
  unlockLock: (id: string) => request<void>('POST', `/locks/${id}/unlock`),

  // Guest PINs
  getGuestPins: (params?: { calendar_id?: string; status?: string }) => {
    const query = new URLSearchParams();
    if (params?.calendar_id) query.set('calendar_id', params.calendar_id);
    if (params?.status) query.set('status', params.status);
    const queryStr = query.toString();
    return request<GuestPin[]>('GET', `/guest-pins${queryStr ? `?${queryStr}` : ''}`);
  },
  getGuests: (all = false) => request<Guest[]>('GET', `/guest-pins${all ? '?scope=all' : ''}`),
  setGuestTimes: (id: string, early_checkin: string, late_checkout: string) =>
    request<Guest>('PUT', `/guest-pins/${id}/times`, { early_checkin, late_checkout }),
  getGuestPin: (id: string) => request<GuestPin>('GET', `/guest-pins/${id}`),
  updateGuestPin: (id: string, data: { custom_pin?: string }) =>
    request<GuestPin>('PATCH', `/guest-pins/${id}`, data),
  regenerateGuestPin: (id: string) =>
    request<GuestPin>('POST', `/guest-pins/${id}/regenerate`),

  // Static PINs
  getStaticPins: () => request<StaticPin[]>('GET', '/static-pins'),
  getStaticPin: (id: string) => request<StaticPin>('GET', `/static-pins/${id}`),
  createStaticPin: (data: Partial<StaticPin>) =>
    request<StaticPin>('POST', '/static-pins', data),
  updateStaticPin: (id: string, data: Partial<StaticPin>) =>
    request<StaticPin>('PUT', `/static-pins/${id}`, data),
  deleteStaticPin: (id: string, force = false) =>
    request<StaticPin | void>('DELETE', `/static-pins/${id}${force ? '?force=true' : ''}`),
  retryStaticPin: (id: string) => request<void>('POST', `/static-pins/${id}/retry`),

  // Slot map
  getSlotMapProgress: () =>
    request<{ active: boolean; step: number; total: number; text: string }>('GET', '/slot-map/progress'),
  getSlotMap: (reveal = false) => request<SlotMap>('GET', `/slot-map${reveal ? '?reveal=1' : ''}`),
  previewSlotMap: (decisions: SlotDecisions, reveal = false) =>
    request<SlotPreview>('POST', '/slot-map/preview', { decisions, reveal }),
  applySlotMap: (decisions: SlotDecisions, fingerprint: string) =>
    request<{ applied: boolean; summary: SlotSummary }>('POST', '/slot-map/apply', { decisions, fingerprint }),
  scanLock: (id: string) => request<ScanStatus>('POST', `/locks/${id}/scan`),
  cancelScan: (id: string) => request<void>('DELETE', `/locks/${id}/scan`),
  changePinLength: (id: string, length: number, confirm: string) =>
    request<{ pin_length: number }>('PUT', `/locks/${id}/pin-length`, { length, confirm }),
  retryClear: (lockId: string, slot: number) =>
    request<void>('POST', '/slot-map/clears/retry', { lock_id: lockId, slot }),
  cancelClear: (lockId: string, slot: number) =>
    request<void>('POST', '/slot-map/clears/cancel', { lock_id: lockId, slot }),
  setGuestRange: (start: number, end: number) =>
    request<void>('PUT', '/slot-map/guest-range', { start, end }),
  setGuestEnabled: (id: string, enabled: boolean) =>
    request<{ removing: { guest_pin_id: string; name: string; slot_number: number }[] | null; assigned: number }>(
      'PUT', `/locks/${id}/guest-codes`, { enabled }),
  getNotifications: () =>
    request<{ services: string[]; targets: { service: string; events: string[] }[]; error?: string }>('GET', '/notifications'),
  saveNotifications: (targets: { service: string; events: string[] }[]) =>
    request<{ targets: { service: string; events: string[] }[] }>('PUT', '/notifications', { targets }),
  testNotification: (service: string) => request<void>('POST', '/notifications/test', { service }),
  verifyStaticPin: (id: string) => request<VerifyResult[]>('POST', `/static-pins/${id}/verify`),
  rewriteStaticPin: (id: string, lockId: string) => request<void>('POST', `/static-pins/${id}/locks/${lockId}/rewrite`),
  setTotalSlots: (id: string, total: number) =>
    request<void>('PUT', `/locks/${id}/total-slots`, { total_slots: total }),
  suggestStaticSlots: (lockIds: string[], pinId?: string) =>
    request<SlotSuggestion[]>('GET', `/slot-map/suggest-static?locks=${encodeURIComponent(lockIds.join(','))}${pinId ? `&pin_id=${encodeURIComponent(pinId)}` : ''}`),

  // Settings
  getSettings: () => request<Settings>('GET', '/settings'),
  updateSettings: (data: Partial<Settings>) =>
    request<Settings>('PUT', '/settings', data),
};


/** The exact code length a lock enforces (its own setting), or 0. */
export function requiredPinLength(lock: Pick<Lock, 'pin_length' | 'pin_length_source'>): number {
  return lock.pin_length && lock.pin_length_source === 'config' ? lock.pin_length : 0;
}

/** Short description of a lock's PIN length, e.g. "6 digits" or "4 digits (from codes)". */
export function pinLengthText(lock: Pick<Lock, 'pin_length' | 'pin_length_source'>): string {
  if (!lock.pin_length) return 'unknown';
  return lock.pin_length_source === 'config'
    ? `${lock.pin_length} digits`
    : `${lock.pin_length} digits (from codes)`;
}
