/**
 * Settings → Notifications: pick Home Assistant notify services and which
 * events each receives. Messages never include PIN codes.
 */

import { api } from '../services/api';

interface Target { service: string; events: string[] }

const EVENTS: [string, string, string][] = [
  ['guest', 'Guest codes', 'A guest code is ready on the locks, or removed after checkout'],
  ['static', 'Static PINs', 'A static PIN is added to or removed from locks (not each scheduled on/off)'],
  ['failure', 'Problems', "A code couldn't be written or cleared, or Check locks found a mismatch"],
];

function esc(s: unknown): string {
  return String(s ?? '').replace(/[&<>"']/g, (c) => (
    { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c] as string));
}

/** "mobile_app_pats_iphone" -> "Pats iPhone (mobile app)". */
function label(service: string): string {
  if (service === 'persistent_notification') return 'Home Assistant notifications panel';
  const m = service.match(/^mobile_app_(.+)$/);
  const words = (m ? m[1] : service).split('_').map((w) =>
    w.toLowerCase() === 'iphone' ? 'iPhone' : w.toLowerCase() === 'ipad' ? 'iPad' : w.charAt(0).toUpperCase() + w.slice(1));
  return `${words.join(' ')}${m ? ' (mobile app)' : ''}`;
}

export function NotificationSettingsCard(): string {
  return `<div class="col-12">
    <div class="card">
      <div class="card-header">Notifications</div>
      <div class="card-body" id="notifySettings">
        <div class="text-muted small">Loading Home Assistant notify services…</div>
      </div>
    </div>
  </div>`;
}

export async function initNotificationSettings(): Promise<void> {
  const root = document.getElementById('notifySettings');
  if (!root) return;
  let services: string[] = [];
  let targets: Target[] = [];
  try {
    const res = await api.getNotifications();
    services = res.services;
    targets = res.targets;
    if (res.error) root.insertAdjacentHTML('afterbegin', `<div class="alert alert-warning small">${esc(res.error)}</div>`);
  } catch (e) {
    root.innerHTML = `<div class="alert alert-danger small">Couldn't load notification settings: ${esc((e as Error).message)}</div>`;
    return;
  }
  // Keep configured services that HA no longer lists, so they can be removed.
  for (const t of targets) if (!services.includes(t.service)) services.push(t.service);
  const has = (svc: string, ev: string) => targets.some((t) => t.service === svc && t.events.includes(ev));

  root.innerHTML = `
    <p class="form-text mt-0">Send a Home Assistant notification when codes go on or come off the locks.
      One message per PIN, after every lock has finished. Messages never include the code.</p>
    ${services.length === 0 ? '<div class="text-muted small">Home Assistant has no notify services. Install the Home Assistant app on a phone to get one.</div>' : `
    <div class="table-responsive">
      <table class="table table-sm align-middle mb-2">
        <thead><tr><th>Send to</th>${EVENTS.map(([, name, help]) => `<th class="text-center" title="${esc(help)}">${name}</th>`).join('')}<th></th></tr></thead>
        <tbody>
          ${services.map((svc) => `<tr>
            <td>${esc(label(svc))}<div class="small text-muted">notify.${esc(svc)}</div></td>
            ${EVENTS.map(([ev]) => `<td class="text-center"><input type="checkbox" class="form-check-input notify-ev"
              data-service="${esc(svc)}" data-event="${ev}" ${has(svc, ev) ? 'checked' : ''} aria-label="${esc(label(svc))}: ${ev}"></td>`).join('')}
            <td class="text-end"><button type="button" class="btn btn-sm btn-outline-secondary notify-test" data-service="${esc(svc)}">Send test</button></td>
          </tr>`).join('')}
        </tbody>
      </table>
    </div>
    <div class="small text-muted mb-2">${EVENTS.map(([, name, help]) => `<div><strong>${name}:</strong> ${esc(help)}</div>`).join('')}</div>
    <div class="d-flex align-items-center gap-2">
      <button type="button" class="btn btn-primary" id="notifySave">Save notifications</button>
      <span class="small" id="notifyMsg"></span>
    </div>`}`;

  const msg = (text: string, ok = true) => {
    const el = document.getElementById('notifyMsg');
    if (el) {
      el.textContent = text;
      el.className = `small ${ok ? 'text-success' : 'text-danger'}`;
    }
  };
  document.getElementById('notifySave')?.addEventListener('click', async () => {
    const by: Record<string, string[]> = {};
    root.querySelectorAll<HTMLInputElement>('.notify-ev:checked').forEach((cb) => {
      (by[cb.dataset.service!] ||= []).push(cb.dataset.event!);
    });
    try {
      await api.saveNotifications(Object.entries(by).map(([service, events]) => ({ service, events })));
      msg('Saved.');
    } catch (e) {
      msg(`Save failed: ${(e as Error).message}`, false);
    }
  });
  root.querySelectorAll<HTMLButtonElement>('.notify-test').forEach((btn) => btn.addEventListener('click', async () => {
    const svc = btn.dataset.service!;
    btn.disabled = true;
    try {
      await api.testNotification(svc);
      msg(`Test sent to ${label(svc)}.`);
    } catch (e) {
      msg(`Test to ${label(svc)} failed: ${(e as Error).message}`, false);
    }
    btn.disabled = false;
  }));
}
