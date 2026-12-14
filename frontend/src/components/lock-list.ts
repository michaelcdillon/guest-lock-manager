/**
 * Lock List Component
 * 
 * Displays and manages IoT locks.
 */

import { api, type Lock, type LockStatus, pinLengthText } from '../services/api';
import { esc, stateBadge, batteryHtml, alertsHtml, controlButtons, activityText, timeAgo } from './lock-status';

/** Badge for the lock's Z-Wave node status. */
function nodeBadge(s?: LockStatus): string {
  if (!s) return '<span class="badge status-badge offline">Unknown</span>';
  if (s.interviewing) return '<span class="badge lock-state pending" title="Z-Wave JS is re-interviewing this lock">Interviewing…</span>';
  if (s.node_status) {
    const ok = s.node_status === 'alive' || s.node_status === 'awake' || s.node_status === 'asleep';
    const text = { alive: 'Online', awake: 'Online (awake)', asleep: 'Asleep', dead: 'Dead', unknown: 'Unknown' }[s.node_status];
    return `<span class="badge status-badge ${ok ? 'online' : 'offline'}" title="Z-Wave node ${s.node_id ?? ''}: ${s.node_status}">${text}</span>`;
  }
  return `<span class="badge status-badge ${s.online ? 'online' : 'offline'}">${s.online ? 'Online' : 'Offline'}</span>`;
}

/** Last refresh message per lock. */
const refreshMsg = new Map<string, string>();
let lastStatuses = new Map<string, LockStatus>();

/** Ask a lock for its current state (wakes it), then update its row. */
export async function refreshLock(lockId: string): Promise<void> {
  const btn = document.getElementById(`lock-refresh-btn-${lockId}`) as HTMLButtonElement | null;
  if (btn) {
    btn.disabled = true;
    btn.innerHTML = '<span class="spinner-border spinner-border-sm"></span>';
  }
  try {
    const { result, status } = await api.refreshLock(lockId);
    const when = new Date().toLocaleTimeString();
    refreshMsg.set(lockId, result.responded
      ? `Refreshed at ${when}: the lock answered${result.errors.length ? `, but ${result.errors.join('; ')}` : ''}.`
      : `Refreshed at ${when}: the lock did not answer a Z-Wave ping${result.errors.length ? ` (${result.errors.join('; ')})` : ''}.`);
    refreshLockRows(new Map(status.map((x) => [x.lock_id, x])));
  } catch (e) {
    refreshMsg.set(lockId, `Refresh failed: ${(e as Error).message}`);
    refreshLockRows(lastStatuses);
  } finally {
    if (btn) {
      btn.disabled = false;
      btn.innerHTML = '🔄';
    }
  }
  // Show the result.
  const row = document.getElementById(`lock-details-${lockId}`);
  if (row?.classList.contains('d-none')) toggleLockDetails(lockId);
}

/** The Slots cell: what the add-on uses on this lock, linking to Lock PIN Management. */
function slotSummary(lock: Lock): string {
  const total = `${lock.total_slots} slots${lock.total_slots_source === 'lock' ? '' : lock.total_slots_source === 'user' ? ' (set by hand)' : ' (not read yet)'}`;
  const guest = lock.guest_enabled === false
    ? 'guest codes off'
    : lock.guest_eligible === false
    ? 'no guest PINs'
    : lock.guest_range_start
      ? `guests ${lock.guest_range_start}–${lock.guest_range_end}${lock.guest_pins_in_use ? ` (${lock.guest_pins_in_use} in use)` : ''}`
      : 'no guest slots';
  const extra = [
    `${lock.static_pins_in_use ?? 0} static`,
    lock.reserved_slots ? `${lock.reserved_slots} reserved` : '',
  ].filter(Boolean).join(' · ');
  return `<div class="small">${esc(total)}</div>
    <div class="small text-muted">${esc(guest)} · ${esc(extra)}</div>
    <a class="small" href="#slot-map" data-page="slot-map">Manage slots</a>`;
}

/** Lock details rows that are expanded. */
const openDetails = new Set<string>();

/** Update the live parts of each lock row (called on every status poll). */
export function refreshLockRows(st: Map<string, LockStatus>): void {
  lastStatuses = st;
  const locks: Lock[] = (window as any).__locksPage || [];
  for (const lock of locks) {
    const s = st.get(lock.id);
    const set = (id: string, html: string) => {
      const el = document.getElementById(id);
      if (el) el.innerHTML = html;
    };
    set(`lock-state-${lock.id}`, `${stateBadge(lock.id, s)}${s?.alerts?.length ? ' <span class="badge bg-danger">!</span>' : ''}`);
    set(`lock-battery-${lock.id}`, batteryHtml(s));
    set(`lock-node-${lock.id}`, nodeBadge(s));
    set(`lock-live-${lock.id}`, `
      <div class="d-flex flex-wrap gap-4 align-items-start">
        <div><div class="small text-muted mb-1">State</div>${stateBadge(lock.id, s)}</div>
        <div><div class="small text-muted mb-1">Battery</div>${batteryHtml(s)}</div>
        <div><div class="small text-muted mb-1">Control</div>${controlButtons(lock, s)}</div>
        <div class="flex-fill"><div class="small text-muted mb-1">Alerts</div>${alertsHtml(s) || '<span class="small text-muted">None</span>'}</div>
      </div>
      ${s?.state_note ? `<div class="small lock-note mt-2">${esc(s.state_note)}</div>` : ''}
      <div class="small text-muted mt-2">Z-Wave: ${s?.node_id != null
        ? `node ${s.node_id}, ${esc(s.node_status || 'unknown')}${s.interviewing ? ', being interviewed' : s.node_ready ? ', ready' : ', not ready'}`
        : 'not a Z-Wave lock, or not mapped to a node'}</div>
      ${refreshMsg.has(lock.id) ? `<div class="small mt-1">${esc(refreshMsg.get(lock.id))}</div>` : ''}
      <div class="small text-muted mt-2">Last activity: ${esc(activityText(s?.last_activity))}${s && !s.live ? ' · battery and alerts not live (Z-Wave JS not connected for this lock)' : ''}</div>`);
    if (openDetails.has(lock.id)) loadEvents(lock.id);
  }
}

async function loadEvents(lockId: string): Promise<void> {
  const el = document.getElementById(`lock-events-${lockId}`);
  if (!el) return;
  try {
    const events = await api.getLockEvents(lockId, 10);
    el.innerHTML = events.length
      ? `<ul class="list-unstyled small mb-0 lock-event-list">${events.map((e) => `
          <li><span class="text-muted">${esc(timeAgo(e.at))}</span> · ${esc(e.label)}${
            e.pin_name ? ` · <strong>${esc(e.pin_name)}</strong>` : e.slot ? ` · slot ${e.slot}` : ''}</li>`).join('')}</ul>`
      : '<div class="small text-muted">No activity seen since the add-on started listening.</div>';
  } catch {
    el.innerHTML = '<div class="small text-danger">Could not load activity.</div>';
  }
}

/** Toggle a lock's details row. */
export function toggleLockDetails(lockId: string): void {
  const row = document.getElementById(`lock-details-${lockId}`);
  if (!row) return;
  const open = row.classList.toggle('d-none') === false;
  if (open) {
    openDetails.add(lockId);
    loadEvents(lockId);
  } else {
    openDetails.delete(lockId);
  }
}

/**
 * Render the lock list page.
 */
export async function LockList(): Promise<string> {
  let locks: Lock[] = [];
  let error: string | null = null;

  try {
    locks = await api.getLocks();
    (window as any).__locksPage = locks;
  } catch (e) {
    error = e instanceof Error ? e.message : 'Failed to load locks';
  }

  if (error) {
    return `
      <div class="alert alert-danger">
        <h4>Error Loading Locks</h4>
        <p>${error}</p>
      </div>
    `;
  }

  return `
    <div class="lock-list">
      <div class="d-flex justify-content-between align-items-center mb-4">
        <h1>Locks</h1>
        <div class="d-flex flex-wrap gap-2">
          ${locks.length ? `<a href="#slot-map" class="btn btn-outline-primary" data-page="slot-map">
            🔢 Lock PIN Management
          </a>` : ''}
          <button class="btn btn-primary" onclick="discoverLocks()">
            🔍 Discover Locks
          </button>
        </div>
      </div>

      ${locks.length === 0 ? `
        <div class="card">
          <div class="card-body">
            <div class="empty-state">
              <div class="empty-icon">🔒</div>
              <div class="empty-title">No Locks Configured</div>
              <div class="empty-description">
                Discover locks from your Home Assistant installation to start managing PINs.
              </div>
              <button class="btn btn-primary" onclick="discoverLocks()">
                Discover Locks Now
              </button>
            </div>
          </div>
        </div>
      ` : `
        <div class="table-responsive">
          <table class="table">
            <thead>
              <tr>
                <th>Name</th>
                <th>Protocol</th>
                <th>Status</th>
                <th>Battery</th>
                <th>PIN Length</th>
                <th>Slots</th>
                <th>Actions</th>
              </tr>
            </thead>
            <tbody>
              ${locks.map(lock => renderLockRow(lock)).join('')}
            </tbody>
          </table>
        </div>
      `}

      <!-- Edit Lock Modal -->
      <div class="modal fade" id="editLockModal" tabindex="-1">
        <div class="modal-dialog">
          <div class="modal-content">
            <div class="modal-header">
              <h5 class="modal-title">Rename Lock</h5>
              <button type="button" class="btn-close" data-bs-dismiss="modal"></button>
            </div>
            <div class="modal-body">
              <form id="editLockForm">
                <input type="hidden" id="editLockId">
                <div class="mb-3">
                  <label class="form-label" for="lockName">Display Name</label>
                  <input type="text" class="form-control" id="lockName" required>
                </div>
                <div class="form-text">Slots (the guest range, reservations, imports and clears) are managed on
                  <a href="#slot-map" data-page="slot-map" data-bs-dismiss="modal">Lock PIN Management</a>.</div>
              </form>
            </div>
            <div class="modal-footer">
              <button type="button" class="btn btn-secondary" data-bs-dismiss="modal">Cancel</button>
              <button type="button" class="btn btn-primary" id="saveLockBtn">Save Changes</button>
            </div>
          </div>
        </div>
      </div>
    </div>
  `;
}

/**
 * Render a single lock table row.
 */
function renderLockRow(lock: Lock): string {
  const batteryDisplay = lock.battery_level != null 
    ? `${lock.battery_level}%` 
    : 'N/A';
  
  const batteryClass = lock.battery_level != null && lock.battery_level < 20 
    ? 'text-danger' 
    : '';

  const directIntegration = lock.direct_integration
    ? `<span class="badge bg-success ms-1">${lock.direct_integration}</span>`
    : '';

  return `
    <tr>
      <td>
        <div>
          <strong>${lock.name}</strong>
          <br>
          <small class="text-muted">${lock.entity_id}</small>
        </div>
      </td>
      <td>
        <span class="badge protocol-badge ${lock.protocol}">${lock.protocol}</span>
        ${directIntegration}
      </td>
      <td>
        <div class="d-flex gap-1">
          <span id="lock-node-${esc(lock.id)}">
            <span class="badge status-badge ${lock.online ? 'online' : 'offline'}">
              ${lock.online ? 'Online' : 'Offline'}
            </span>
          </span>
          <span id="lock-state-${esc(lock.id)}">
            <span class="badge ${lock.state === 'locked' ? 'bg-success' : lock.state === 'unlocked' ? 'bg-warning text-dark' : 'bg-secondary'}">
              ${lock.state ? lock.state : 'unknown'}
            </span>
          </span>
        </div>
      </td>
      <td class="${batteryClass}" id="lock-battery-${esc(lock.id)}">
        ${lock.battery_level != null ? '🔋' : ''} ${batteryDisplay}
      </td>
      <td>
        <span title="${lock.pin_length_source === 'config'
          ? 'Set on the lock (User Code PIN Length); the lock only accepts codes of exactly this length'
          : lock.pin_length ? 'Inferred from the codes on the lock; the lock does not report a length setting'
          : 'Not known yet; open Lock PIN Management to read it'}">${pinLengthText(lock)}</span>
        ${lock.static_eligible === false
          ? `<br><span class="badge bg-danger" title="${lock.eligibility_note ?? ''}">No guest or static PINs</span>`
          : lock.guest_eligible === false
            ? `<br><span class="badge bg-warning text-dark" title="${lock.eligibility_note ?? ''}">No guest PINs</span>`
            : ''}
      </td>
      <td>${slotSummary(lock)}</td>
      <td class="text-nowrap">
        <button class="btn btn-sm btn-outline-secondary me-1" id="lock-refresh-btn-${esc(lock.id)}"
                onclick="refreshLock('${esc(lock.id)}')"
                title="Ask the lock for its current state, battery and Z-Wave status (wakes the lock)">🔄</button>
        <button class="btn btn-sm btn-outline-secondary me-1" onclick="toggleLockDetails('${esc(lock.id)}')"
                title="State, battery, lock/unlock and activity">Details</button>
        <button class="btn btn-sm btn-outline-primary me-1"
                data-id="${esc(lock.id)}" data-name="${esc(lock.name)}" onclick="editLock(this.dataset.id, this.dataset.name)" title="Rename">
          ⚙️
        </button>
        <button class="btn btn-sm btn-outline-danger" 
                onclick="deleteLock('${lock.id}', '${lock.name}')">
          🗑
        </button>
      </td>
    </tr>
    <tr class="lock-details d-none" id="lock-details-${esc(lock.id)}">
      <td colspan="7">
        <div id="lock-live-${esc(lock.id)}"><span class="small text-muted">Loading live status…</span></div>
        <div class="small fw-semibold mt-3 mb-1">Recent activity</div>
        <div id="lock-events-${esc(lock.id)}"><span class="small text-muted">Loading…</span></div>
      </td>
    </tr>
  `;
}

