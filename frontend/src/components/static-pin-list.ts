/**
 * Static PIN List Component
 * 
 * Displays and manages static/recurring PINs for service personnel.
 */

import { api, type Lock, type StaticPin, type StaticPinLock } from '../services/api';

const DAYS = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'];

/**
 * Render the static PIN list page.
 */
export async function StaticPinList(): Promise<string> {
  let pins: StaticPin[] = [];
  let locks: Lock[] = [];
  let error: string | null = null;

  try {
    [pins, locks] = await Promise.all([api.getStaticPins(), api.getLocks()]);
  } catch (e) {
    error = e instanceof Error ? e.message : 'Failed to load static PINs';
  }

  // Page handlers read these to fill the edit form.
  (window as any).__staticPins = pins;
  (window as any).__locks = locks;

  if (error) {
    return `
      <div class="alert alert-danger">
        <h4>Error Loading Static PINs</h4>
        <p>${error}</p>
      </div>
    `;
  }

  return `
    <div class="static-pin-list">
      <div class="d-flex justify-content-between align-items-center mb-4">
        <h1>Static PINs</h1>
        <button class="btn btn-primary" onclick="showAddPinModal()">
          + Add Static PIN
        </button>
      </div>

      ${pins.length === 0 ? `
        <div class="card">
          <div class="card-body">
            <div class="empty-state">
              <div class="empty-icon">🔢</div>
              <div class="empty-title">No Static PINs</div>
              <div class="empty-description">
                Create static PINs for cleaners, maintenance staff, or family members with optional time restrictions.
              </div>
              <button class="btn btn-primary" onclick="showAddPinModal()">
                Create Static PIN
              </button>
            </div>
          </div>
        </div>
      ` : `
        <div class="row g-4" id="pinCards">
          ${renderPinCards(pins)}
        </div>
      `}

      <!-- Add/Edit PIN Modal -->
      <div class="modal fade" id="pinModal" tabindex="-1">
        <div class="modal-dialog modal-lg">
          <div class="modal-content">
            <div class="modal-header">
              <h5 class="modal-title" id="pinModalTitle">Add Static PIN</h5>
              <button type="button" class="btn-close" data-bs-dismiss="modal"></button>
            </div>
            <div class="modal-body">
              <form id="pinForm">
                <input type="hidden" id="pinId">
                <div class="row">
                  <div class="col-md-6">
                    <div class="mb-3">
                      <label class="form-label" for="pinName">Name</label>
                      <input type="text" class="form-control" id="pinName" 
                             placeholder="e.g., Cleaner - Maria" required>
                    </div>
                    <div class="mb-3">
                      <label class="form-label" for="pinCode">PIN Code</label>
                      <input type="text" class="form-control" id="pinCode" 
                             placeholder="4-8 digits" pattern="[0-9]{4,8}" required>
                    </div>
                  <div class="mb-3">
                    <label class="form-label" for="pinSlot">Slot Number</label>
                    <input type="number" class="form-control" id="pinSlot" min="1" max="50" value="1">
                    <div class="form-text">PIN slot to program on each managed lock.</div>
                  </div>
                    <div class="mb-3">
                      <label class="form-label">Locks</label>
                      ${locks.length === 0 ? `
                        <div class="form-text text-warning">No managed locks yet. Discover locks on the Locks page first.</div>
                      ` : locks.map(l => `
                        <div class="form-check">
                          <input class="form-check-input lock-check" type="checkbox"
                                 id="lock-${esc(l.id)}" value="${esc(l.id)}">
                          <label class="form-check-label" for="lock-${esc(l.id)}">
                            ${esc(l.name)} <small class="text-muted">(${l.total_slots} slots${l.online ? '' : ', offline'})</small>
                          </label>
                        </div>
                      `).join('')}
                      <div class="form-text">The PIN is programmed into the slot above on each selected lock.</div>
                    </div>
                    <div class="form-check mb-3">
                      <input class="form-check-input" type="checkbox" id="alwaysActive">
                      <label class="form-check-label" for="alwaysActive">
                        Always Active (no time restrictions)
                      </label>
                    </div>
                  </div>
                  <div class="col-md-6">
                    <div id="scheduleSection">
                      <label class="form-label">Access Schedule</label>
                      <div class="form-text mb-2">Select days and times when this PIN is valid</div>
                      ${DAYS.map((day, i) => `
                        <div class="d-flex align-items-center mb-2">
                          <div class="form-check me-3" style="width: 100px;">
                            <input class="form-check-input day-check" type="checkbox" 
                                   id="day${i}" data-day="${i}">
                            <label class="form-check-label" for="day${i}">${day.substring(0, 3)}</label>
                          </div>
                          <input type="time" class="form-control form-control-sm me-2" 
                                 id="start${i}" value="08:00" style="width: 110px;">
                          <span class="me-2">-</span>
                          <input type="time" class="form-control form-control-sm" 
                                 id="end${i}" value="17:00" style="width: 110px;">
                        </div>
                      `).join('')}
                    </div>
                  </div>
                </div>
              </form>
            </div>
            <div class="modal-footer">
              <button type="button" class="btn btn-secondary" data-bs-dismiss="modal">Cancel</button>
              <button type="button" class="btn btn-primary" onclick="savePin()">Save PIN</button>
            </div>
          </div>
        </div>
      </div>
    </div>
  `;
}

/**
 * Render all PIN cards (also used to refresh them in place).
 */
export function renderPinCards(pins: StaticPin[]): string {
  return pins.map(pin => renderPinCard(pin)).join('');
}

/**
 * True when any PIN has lock work in progress, so the page should refresh quickly.
 */
export function pinsBusy(pins: StaticPin[]): boolean {
  return pins.some(p => p.deleting || (p.locks || []).some(l =>
    l.phase || l.removing || l.sync_status === 'pending'));
}

/**
 * Card shown while a PIN is being deleted: the normal card, blurred, under
 * per-lock progress.
 */
function renderDeletingCard(pin: StaticPin): string {
  const locks = pin.locks || [];
  const failed = locks.some(l => l.sync_status === 'failed' && !l.phase);
  return `
    <div class="col-md-6 col-lg-4">
      <div class="position-relative h-100" aria-live="polite">
        <div aria-hidden="true" style="filter: blur(3px); opacity: 0.45; pointer-events: none; height: 100%">
          ${renderCardBody(pin, false)}
        </div>
        <div class="position-absolute top-0 start-0 w-100 h-100 d-flex flex-column justify-content-center p-3"
             style="background: rgba(255,255,255,0.55)">
          <div class="fw-bold mb-1">${failed ? 'Delete stuck' : 'Deleting'} “${esc(pin.name)}”…</div>
          <div class="small text-muted mb-2">The PIN is removed once its code is cleared from every lock.</div>
          ${locks.length === 0 ? '<div class="small">Finishing up…</div>' : locks.map(l => `
            <div class="d-flex justify-content-between align-items-center small py-1 border-top">
              <span>${esc(l.lock_name)} · slot ${l.slot_number}</span>
              <span class="${l.sync_status === 'failed' && !l.phase ? 'text-danger' : ''}">${esc(lockStepText(l, true))}</span>
            </div>
          `).join('')}
          ${failed ? `
            <div class="d-flex gap-2 mt-2">
              <button class="btn btn-sm btn-primary" onclick="retryPin('${esc(pin.id)}')">Retry</button>
              <button class="btn btn-sm btn-outline-danger" onclick="forceDeletePin('${esc(pin.id)}')">Remove anyway</button>
            </div>` : ''}
        </div>
      </div>
    </div>
  `;
}

/**
 * Human text for where a lock write is.
 */
function lockStepText(l: StaticPinLock, deleting: boolean): string {
  const verb = l.phase_op === 'clear' || deleting || l.removing ? 'clearing' : 'writing';
  if (l.phase === 'queued') return `waiting to batch (≤30s), then ${verb}`;
  if (l.phase === 'writing') return verb === 'clearing' ? 'clearing from lock…' : 'writing to lock…';
  if (l.sync_status === 'failed') return 'failed' + (l.last_error ? ': ' + l.last_error.slice(0, 80) : '');
  if (deleting || l.removing) return 'cleared';
  if (l.sync_status === 'pending') return 'pending';
  return l.sync_status;
}

/**
 * Render a single static PIN card.
 */
function renderPinCard(pin: StaticPin): string {
  if (pin.deleting) {
    return renderDeletingCard(pin);
  }
  return `<div class="col-md-6 col-lg-4">${renderCardBody(pin, true)}</div>`;
}

function renderCardBody(pin: StaticPin, interactive: boolean): string {
  const scheduleText = pin.always_active 
    ? 'Always Active' 
    : formatSchedule(pin.schedules || []);

  const slotText = pin.slot_number ? `Slot ${pin.slot_number}` : 'Slot not set';

  return `
      <div class="card h-100 ${!pin.enabled ? 'opacity-50' : ''}">
        <div class="card-header d-flex justify-content-between align-items-center">
          <span>${esc(pin.name)}</span>
          <span class="badge ${pin.enabled ? 'bg-success' : 'bg-secondary'}">
            ${pin.enabled ? 'Active' : 'Disabled'}
          </span>
        </div>
        <div class="card-body">
          <div class="text-center mb-3">
            <span class="pin-code">${esc(pin.pin_code)}</span>
          </div>
          <div class="mb-3">
            <small class="text-muted d-block">Schedule</small>
            <span>${scheduleText}</span>
          </div>
          <div class="mb-3">
            <small class="text-muted d-block">Slot</small>
            <span>${slotText}</span>
          </div>
          <div class="mb-3">
            <small class="text-muted d-block">Locks</small>
            ${renderLocks(pin.locks || [])}
          </div>
          ${!interactive ? '' : `<div class="d-flex gap-2">
            <button class="btn btn-sm btn-outline-primary flex-grow-1"
                    onclick="editPin('${esc(pin.id)}')">
              Edit
            </button>
            <button class="btn btn-sm btn-outline-danger"
                    onclick="deletePin('${esc(pin.id)}')" aria-label="Delete ${esc(pin.name)}">
              Delete
            </button>
          </div>`}
        </div>
        <div class="card-footer">
          <div class="form-check form-switch">
            <input class="form-check-input" type="checkbox" id="enabled-${esc(pin.id)}"
                   ${pin.enabled ? 'checked' : ''}
                   onchange="togglePin('${esc(pin.id)}', this.checked)">
            <label class="form-check-label" for="enabled-${esc(pin.id)}">
              Enabled
            </label>
          </div>
        </div>
      </div>
  `;
}

/**
 * Render a PIN's lock assignments with their sync status.
 */
function renderLocks(locks: StaticPinLock[]): string {
  if (locks.length === 0) {
    return '<span class="text-warning">Not assigned to any lock</span>';
  }
  const badge: Record<string, string> = {
    synced: 'bg-success',
    pending: 'bg-warning text-dark',
    failed: 'bg-danger',
  };
  return locks.map(l => {
    const busy = !!l.phase || l.removing;
    const cls = busy ? 'bg-info text-dark' : (badge[l.sync_status] || 'bg-secondary');
    const label = l.removing && !l.phase ? 'removing' : (l.phase ? lockStepText(l, false) : l.sync_status);
    const title = l.last_error ? 'Error: ' + l.last_error : (l.last_synced_at ? 'Last synced ' + l.last_synced_at : '');
    return `
    <div class="d-flex justify-content-between align-items-center gap-2 py-1">
      <span>${esc(l.lock_name)} <small class="text-muted">· slot ${l.slot_number}</small></span>
      <span class="badge ${cls}" style="white-space: normal; text-align: right" title="${esc(title)}">
        ${busy ? '<span class="spinner-border spinner-border-sm me-1" style="width: 0.7rem; height: 0.7rem" aria-hidden="true"></span>' : ''}${esc(label)}
      </span>
    </div>`;
  }).join('');
}

/**
 * Escape text for HTML (including attributes).
 */
function esc(value: unknown): string {
  return String(value ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

/**
 * Format schedule for display.
 */
function formatSchedule(schedules: { day_of_week: number; start_time: string; end_time: string }[]): string {
  if (schedules.length === 0) {
    return 'No schedule configured';
  }

  // Group by time range
  const timeGroups = new Map<string, number[]>();
  schedules.forEach(s => {
    const key = `${s.start_time}-${s.end_time}`;
    if (!timeGroups.has(key)) {
      timeGroups.set(key, []);
    }
    timeGroups.get(key)!.push(s.day_of_week);
  });

  const parts: string[] = [];
  timeGroups.forEach((days, time) => {
    const dayStr = days.map(d => DAYS[d].substring(0, 3)).join(', ');
    parts.push(`${dayStr}: ${time.replace('-', ' - ')}`);
  });

  return parts.join('; ');
}

