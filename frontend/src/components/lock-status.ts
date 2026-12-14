/**
 * Live lock status shared by the dashboard lock cards and the Locks page
 * details: state, battery, alerts, recent activity, and lock/unlock.
 */

import { api, type Lock, type LockEvent, type LockStatus } from '../services/api';

export function esc(s: unknown): string {
  return String(s ?? '').replace(/[&<>"']/g, (c) => (
    { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c] as string
  ));
}

/** Locks with a command in flight, and what was asked. */
const pending = new Map<string, { want: 'locked' | 'unlocked'; since: number }>();

export function timeAgo(iso: string): string {
  const s = Math.max(0, Math.round((Date.now() - new Date(iso).getTime()) / 1000));
  if (s < 60) return 'just now';
  if (s < 3600) return `${Math.round(s / 60)} min ago`;
  if (s < 86400) return `${Math.round(s / 3600)} h ago`;
  return new Date(iso).toLocaleDateString(undefined, { month: 'short', day: 'numeric' });
}

export function stateBadge(lockId: string, st?: LockStatus): string {
  const p = pending.get(lockId);
  if (p && st && st.state !== p.want && Date.now() - p.since < 30000) {
    return `<span class="badge lock-state pending"><span class="spinner-border spinner-border-sm me-1"></span>${p.want === 'locked' ? 'Locking…' : 'Unlocking…'}</span>`;
  }
  const state = st?.state ?? 'unknown';
  const map: Record<string, [string, string]> = {
    locked: ['locked', '🔒 Locked'],
    unlocked: ['unlocked', '🔓 Unlocked'],
    locking: ['pending', 'Locking…'],
    unlocking: ['pending', 'Unlocking…'],
    jammed: ['jammed', '⚠ Jammed'],
    open: ['unlocked', 'Open'],
    unavailable: ['offline', 'Unavailable'],
  };
  let [cls, text] = map[state] ?? ['offline', state || 'Unknown'];
  if (state === 'unknown' && st?.online) {
    cls = 'pending';
    text = st.bolt_status ? `? Unknown (bolt ${st.bolt_status})` : '? Unknown position';
  }
  return `<span class="badge lock-state ${cls}" ${st?.state_note ? `title="${esc(st.state_note)}"` : ''}>${esc(text)}</span>`;
}

export function batteryHtml(st?: LockStatus): string {
  if (st?.battery_level == null) return '<span class="text-muted">Battery unknown</span>';
  const lvl = st.battery_level;
  const cls = st.battery_low || lvl <= 20 ? 'low' : lvl <= 40 ? 'mid' : 'ok';
  return `<span class="lock-battery ${cls}" title="Battery ${lvl}%">
    <span class="lock-battery-bar"><span style="width:${Math.max(4, Math.min(100, lvl))}%"></span></span>
    ${lvl}%</span>`;
}

export function activityText(ev?: LockEvent): string {
  if (!ev) return 'No activity seen yet';
  const who = ev.pin_name ? ` · ${ev.pin_name}` : ev.slot ? ` · slot ${ev.slot}` : '';
  return `${ev.label}${who} · ${timeAgo(ev.at)}`;
}

export function alertsHtml(st?: LockStatus): string {
  if (!st?.alerts?.length) return '';
  return `<div class="lock-alerts">${st.alerts.map((a) => `<span class="badge bg-danger">${esc(a)}</span>`).join(' ')}</div>`;
}

export function controlButtons(lock: Lock, st?: LockStatus): string {
  const busy = pending.has(lock.id);
  const offline = !st || !st.online;
  return `<div class="d-flex gap-2">
    <button type="button" class="btn btn-sm btn-outline-success" data-lock-act="lock" data-lock-id="${esc(lock.id)}"
      data-lock-name="${esc(lock.name)}" ${busy || offline || st?.state === 'locked' ? 'disabled' : ''}>Lock</button>
    <button type="button" class="btn btn-sm btn-outline-warning" data-lock-act="unlock" data-lock-id="${esc(lock.id)}"
      data-lock-name="${esc(lock.name)}" ${busy || offline || st?.state === 'unlocked' ? 'disabled' : ''}>Unlock</button>
  </div>`;
}

/** A dashboard card for one lock. */
export function renderLockCard(lock: Lock, st?: LockStatus): string {
  return `<div class="col-12 col-md-6 col-xl-4">
    <div class="card lock-card h-100 ${st?.alerts?.length ? 'has-alert' : ''}" id="lock-card-${esc(lock.id)}">
      <div class="card-body d-flex flex-column gap-2">
        <div class="d-flex justify-content-between align-items-start gap-2">
          <div class="fw-semibold">${esc(lock.name)}</div>
          ${stateBadge(lock.id, st)}
        </div>
        <div class="small">${batteryHtml(st)}</div>
        ${alertsHtml(st)}
        ${st?.state_note ? `<div class="small lock-note">${esc(st.state_note)}</div>` : ''}
        <div class="small text-muted lock-activity">${esc(activityText(st?.last_activity))}</div>
        <div class="mt-auto pt-1">${controlButtons(lock, st)}</div>
      </div>
    </div>
  </div>`;
}

let pollTimer: number | undefined;
let fastUntil = 0;
let onStatus: ((st: Map<string, LockStatus>) => void) | null = null;
let clickBound = false;

/** Poll lock status (every 5 s, every 1 s right after a command). */
export function startLockStatus(render: (st: Map<string, LockStatus>) => void): void {
  stopLockStatus();
  onStatus = render;
  bindClicks();
  tick();
}

function polling(): boolean {
  return onStatus !== null;
}

export function stopLockStatus(): void {
  window.clearTimeout(pollTimer);
  pollTimer = undefined;
  onStatus = null;
}

async function tick(): Promise<void> {
  window.clearTimeout(pollTimer);
  if (!onStatus) return;
  try {
    const list = await api.getLockStatus();
    const m = new Map(list.map((s) => [s.lock_id, s]));
    for (const [id, p] of pending) {
      const s = m.get(id);
      if ((s && s.state === p.want) || Date.now() - p.since > 30000) pending.delete(id);
    }
    onStatus?.(m);
  } catch (e) {
    console.warn('Lock status failed', e);
  }
  // onStatus may have been cleared (page change) while awaiting.
  if (polling()) pollTimer = window.setTimeout(tick, Date.now() < fastUntil ? 1000 : 5000);
}

function bindClicks(): void {
  if (clickBound) return;
  clickBound = true;
  document.addEventListener('click', async (e) => {
    const btn = (e.target as HTMLElement).closest<HTMLButtonElement>('[data-lock-act]');
    if (!btn) return;
    e.preventDefault();
    const id = btn.dataset.lockId!;
    const name = btn.dataset.lockName || 'this lock';
    const doLock = btn.dataset.lockAct === 'lock';
    if (!window.confirm(`${doLock ? 'Lock' : 'Unlock'} ${name}?`)) return;
    btn.disabled = true;
    try {
      await (doLock ? api.lockLock(id) : api.unlockLock(id));
      pending.set(id, { want: doLock ? 'locked' : 'unlocked', since: Date.now() });
      fastUntil = Date.now() + 20000;
    } catch (err) {
      alert(`Couldn't ${doLock ? 'lock' : 'unlock'} ${name}: ${(err as Error).message}`);
    }
    tick();
  });
}
