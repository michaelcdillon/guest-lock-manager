/**
 * Static PIN List Component
 * 
 * Displays and manages static/recurring PINs for service personnel.
 */

import { api, type Lock, type StaticPin, type StaticPinLock, type VerifyResult, pinLengthText, requiredPinLength } from '../services/api';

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
        <h4>Couldn't load static PINs</h4>
        <p>${error}</p>
      </div>
    `;
  }

  return `
    <div class="static-pin-list">
      <div class="d-flex justify-content-between align-items-center mb-4">
        <h1>Static PINs</h1>
        <button class="btn btn-primary" onclick="showAddPinModal()">
          + Add static PIN
        </button>
      </div>

      ${pins.length === 0 ? `
        <div class="card">
          <div class="card-body">
            <div class="empty-state">
              <div class="empty-icon">🔢</div>
              <div class="empty-title">No static PINs yet</div>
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
              <h5 class="modal-title" id="pinModalTitle">Add static PIN</h5>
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
                             placeholder="For example: Cleaner Maria" required>
                    </div>
                    <div class="mb-3">
                      <label class="form-label" for="pinCode">PIN code</label>
                      <input type="text" class="form-control" id="pinCode" inputmode="numeric"
                             placeholder="4-8 digits" pattern="[0-9]{4,8}" required>
                      <div class="form-text">Must match the PIN length of every selected lock (shown next to each lock).</div>
                    </div>
                    <div class="mb-3">
                      <label class="form-label">Locks</label>
                      ${locks.length === 0 ? `
                        <div class="form-text text-warning">No managed locks yet. Discover locks on the Locks page first.</div>
                      ` : locks.map(l => `
                        <div class="form-check d-flex flex-wrap align-items-start gap-2 mb-2">
                          <input class="form-check-input lock-check mt-2" type="checkbox"
                                 id="lock-${esc(l.id)}" value="${esc(l.id)}"
                                 data-name="${esc(l.name)}" data-pin-length="${requiredPinLength(l)}"
                                 ${l.static_eligible === false ? 'disabled' : ''}>
                          <label class="form-check-label" for="lock-${esc(l.id)}">
                            ${esc(l.name)} <small class="text-muted">(${l.total_slots} slots${l.pin_length ? `, ${esc(pinLengthText(l))}` : ''}${l.online ? '' : ', offline'})</small>
                            ${l.static_eligible === false ? `<div class="form-text text-danger">${esc(l.eligibility_note || 'Not eligible for static PINs')}</div>` : ''}
                          </label>
                          ${l.static_eligible === false ? '' : `
                          <div class="ms-auto d-flex align-items-center gap-1">
                            <label class="small text-muted" for="slot-${esc(l.id)}">Slot</label>
                            <input type="number" class="form-control form-control-sm lock-slot" style="width:5rem"
                                   id="slot-${esc(l.id)}" data-lock="${esc(l.id)}" min="1" max="${l.total_slots}"
                                   data-gs="${l.guest_range_start ?? 0}" data-ge="${l.guest_range_end ?? 0}" disabled>
                          </div>
                          <div class="w-100 form-text lock-slot-note mt-0" id="slotnote-${esc(l.id)}"></div>`}
                        </div>
                      `).join('')}
                      <div class="form-text">Each lock gets the first free slot outside the guest range; change it if you
                        want a particular slot. Taken slots are flagged.
                        <a href="#slot-map" data-page="slot-map" data-bs-dismiss="modal">See every slot</a>.</div>
                    </div>
                    <div class="form-check mb-3">
                      <input class="form-check-input" type="checkbox" id="alwaysActive">
                      <label class="form-check-label" for="alwaysActive">
                        Always active (no time restrictions)
                      </label>
                    </div>
                  </div>
                  <div class="col-md-6">
                    <div id="scheduleSection">
                      <label class="form-label">Access schedule</label>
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
/** Cards ordered by slot number (PINs without one last, then by name). */
export function renderPinCards(pins: StaticPin[]): string {
  return [...pins]
    .sort((a, b) => (a.slot_number ?? Infinity) - (b.slot_number ?? Infinity) || a.name.localeCompare(b.name))
    .map(pin => renderPinCard(pin)).join('');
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
    ? 'Always active' 
    : formatSchedule(pin.schedules || []);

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
            ${pin.enabled && !pin.always_active ? `<div class="small mt-1">${pin.active_now
              ? `<span class="badge bg-success">⏰ On the locks now</span> <span class="text-muted">until ${esc(nextChange(pin, false))}</span>`
              : `<span class="badge bg-secondary">⏰ Scheduled · off the locks now</span>
                 <div class="text-muted mt-1">The code is put on the locks at ${esc(nextChange(pin, true))} and removed when the window ends. It won't open the door before then.</div>`}</div>` : ''}
          </div>
          <div class="mb-3">
            <div class="d-flex justify-content-between align-items-center">
              <small class="text-muted">Locks</small>
              ${interactive && (pin.locks || []).length ? `<button type="button" class="btn btn-link btn-sm p-0" id="verify-btn-${esc(pin.id)}"
                  onclick="verifyPin('${esc(pin.id)}')"
                  title="Read this PIN's slot back from each lock to check the code is really there (wakes the locks)">🔄 Check locks</button>` : ''}
            </div>
            ${renderLocks(pin.locks || [], interactive ? pin.id : '', scheduledOff(pin) ? nextChange(pin, true) : '')}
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
/** Results of the last "Check locks" per PIN|lock, kept across re-renders. */
export const verifyResults = new Map<string, VerifyResult>();

const verifyText: Record<VerifyResult['result'], [string, string]> = {
  ok: ['text-success', '✓ On the lock'],
  empty_ok: ['text-success', '✓ Empty, as scheduled (not on the lock until the schedule starts)'],
  hidden: ['text-success', '✓ Slot holds a code'],
  missing: ['text-danger', '✗ Missing'],
  different: ['text-danger', '✗ Different code'],
  should_be_empty: ['text-danger', '✗ Should be empty'],
  not_written: ['text-muted', 'Not written yet'],
  unreadable: ['text-warning', "Couldn't read"],
};

/** A scheduled PIN that is outside its window right now. */
function scheduledOff(pin: StaticPin): boolean {
  return pin.enabled && !pin.always_active && !pin.active_now && !pin.deleting;
}

const SHORT_DAYS = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'];

/** When the schedule next starts (start=true) or the current window ends, e.g. "Tue 8:00 AM". */
export function nextChange(pin: StaticPin, start: boolean): string {
  const now = new Date();
  const minsNow = now.getDay() * 1440 + now.getHours() * 60 + now.getMinutes();
  let best: number | null = null;
  for (const s of pin.schedules || []) {
    const [h, m] = (start ? s.start_time : s.end_time).split(':').map(Number);
    let t = s.day_of_week * 1440 + h * 60 + m;
    // An end at or before the start is on the next day.
    if (!start) {
      const [sh, sm] = s.start_time.split(':').map(Number);
      if (h * 60 + m <= sh * 60 + sm) t += 1440;
    }
    let d = t - minsNow;
    while (d <= 0) d += 7 * 1440;
    if (best === null || d < best) best = d;
  }
  if (best === null) return 'its next scheduled time';
  const at = new Date(now.getTime() + best * 60000);
  const time = at.toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' });
  const sameDay = at.toDateString() === now.toDateString();
  return sameDay ? `${time} today` : `${SHORT_DAYS[at.getDay()]} ${time}`;
}

function renderLocks(locks: StaticPinLock[], pinId = '', offUntil = ''): string {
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
    const cls0 = busy ? 'bg-info text-dark' : (badge[l.sync_status] || 'bg-secondary');
    let label = l.removing && !l.phase ? 'removing' : (l.phase ? lockStepText(l, false) : l.sync_status);
    let scheduledCls = '';
    if (offUntil && !busy && l.sync_status === 'synced' && !l.mismatch) {
      label = `⏰ off until ${offUntil}`;
      scheduledCls = 'bg-secondary';
    }
    const title = l.last_error ? 'Error: ' + l.last_error : (l.last_synced_at ? 'Last synced ' + l.last_synced_at : '');
    return `
    <div class="d-flex justify-content-between align-items-center gap-2 py-1">
      <span>${esc(l.lock_name)} <small class="text-muted">· slot ${l.slot_number}</small></span>
      <span class="badge ${scheduledCls || cls0}" style="white-space: normal; text-align: right" title="${esc(title)}">
        ${busy ? '<span class="spinner-border spinner-border-sm me-1" style="width: 0.7rem; height: 0.7rem" aria-hidden="true"></span>' : ''}${esc(l.mismatch && !busy ? 'mismatch' : label)}
      </span>
    </div>${pinId ? renderVerifyLine(pinId, l) : ''}`;
  }).join('');
}

/** The "Check locks" result and Re-write action under a lock line. */
function renderVerifyLine(pinId: string, l: StaticPinLock): string {
  const r = verifyResults.get(`${pinId}|${l.lock_id}`);
  if (!r && !l.mismatch) return '';
  const [cls, text] = r ? verifyText[r.result] : ['text-danger', '✗ Mismatch'];
  const detail = r?.detail || l.mismatch || '';
  return `<div class="small ps-2 pb-1 d-flex flex-wrap align-items-center gap-2">
    <span class="${cls}" title="${esc(detail)}">${esc(text)}</span>
    <span class="text-muted">${esc(r && r.result !== 'ok' ? detail : '')}</span>
    ${l.mismatch && !l.phase ? `<button type="button" class="btn btn-sm btn-outline-warning py-0"
        data-pin="${esc(pinId)}" data-lock="${esc(l.lock_id)}" data-lock-name="${esc(l.lock_name)}" data-slot="${l.slot_number}"
        onclick="rewritePin(this.dataset.pin, this.dataset.lock, this.dataset.lockName, Number(this.dataset.slot))">Re-write</button>` : ''}
  </div>`;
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

