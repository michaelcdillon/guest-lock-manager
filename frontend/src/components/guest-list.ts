/**
 * Guests: current and upcoming bookings from the calendars, their codes and
 * locks, with early check-in / late checkout and code changes.
 */

import { api, type Guest } from '../services/api';

function esc(s: unknown): string {
  return String(s ?? '').replace(/[&<>"']/g, (c) => (
    { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c] as string));
}

const st = {
  guests: [] as Guest[],
  showAll: false,
  reveal: new Set<string>(),
  editing: null as string | null,
  error: '' as string,
  message: '' as string,
  busy: null as string | null,
};
let pollTimer: number | undefined;

function when(iso: string): string {
  return new Date(iso).toLocaleString(undefined, { weekday: 'short', month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });
}
function timeOnly(iso: string): string {
  return new Date(iso).toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' });
}
function fmtHHMM(v: string): string {
  const [h, m] = v.split(':').map(Number);
  return new Date(2000, 0, 1, h, m).toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' });
}

function statusBadge(g: Guest): string {
  if (g.cancelled) return '<span class="badge bg-secondary">Cancelled</span>';
  switch (g.status) {
    case 'active': return '<span class="badge bg-success">Staying now</span>';
    case 'pending': return '<span class="badge bg-info text-dark">Upcoming</span>';
    case 'expired': return '<span class="badge bg-secondary">Checked out</span>';
  }
  return `<span class="badge bg-warning text-dark">${esc(g.status)}</span>`;
}

function lockLine(g: Guest, l: Guest['locks'][number]): string {
  let text: string, cls: string;
  if (l.sync_status === 'failed') {
    text = `Failed: ${l.error || 'unknown error'} (retrying)`;
    cls = 'text-danger';
  } else if (g.status === 'active') {
    [text, cls] = l.on_lock ? ['✓ On the lock', 'text-success'] : ['Writing to the lock…', 'text-info'];
  } else if (g.status === 'pending') {
    [text, cls] = [`Goes on at ${when(g.valid_from)}`, 'text-muted'];
  } else {
    [text, cls] = l.sync_status === 'removed' ? ['Removed', 'text-muted'] : ['Removing from the lock…', 'text-info'];
  }
  return `<div class="d-flex justify-content-between gap-2 small py-1 border-top">
    <span>${esc(l.lock_name)} <span class="text-muted">· slot ${l.slot_number}</span></span>
    <span class="${cls}">${esc(text)}</span></div>`;
}

function renderTimesForm(g: Guest): string {
  const lim = g.limits;
  const earliest = lim ? new Date(lim.earliest_checkin) : null;
  const latest = lim ? new Date(lim.latest_checkout) : null;
  const inVal = g.early_checkin || g.default_checkin;
  const outVal = g.late_checkout || g.default_checkout;
  const startOfDay = (d: Date) => d.getHours() === 0 && d.getMinutes() === 0;
  return `<div class="guest-times-form mt-2 p-2 border rounded">
    <div class="row g-2">
      <div class="col-sm-6">
        <label class="form-label small mb-1" for="gt-in-${esc(g.id)}">Check-in on ${esc(new Date(g.checkin_date + 'T12:00').toLocaleDateString(undefined, { weekday: 'short', month: 'short', day: 'numeric' }))}</label>
        <input type="time" class="form-control form-control-sm" id="gt-in-${esc(g.id)}" value="${esc(inVal)}">
        <div class="form-text">Default ${esc(fmtHHMM(g.default_checkin))}.
          ${earliest && !startOfDay(earliest) ? `Earliest ${esc(timeOnly(lim!.earliest_checkin))}${lim!.prev_guest ? ` (${esc(lim!.prev_guest)} checks out)` : ''}.` : ''}</div>
      </div>
      <div class="col-sm-6">
        <label class="form-label small mb-1" for="gt-out-${esc(g.id)}">Checkout on ${esc(new Date(g.checkout_date + 'T12:00').toLocaleDateString(undefined, { weekday: 'short', month: 'short', day: 'numeric' }))}</label>
        <input type="time" class="form-control form-control-sm" id="gt-out-${esc(g.id)}" value="${esc(outVal)}">
        <div class="form-text">Default ${esc(fmtHHMM(g.default_checkout))}.
          ${latest && !(latest.getHours() === 23 && latest.getMinutes() === 59) ? `Latest ${esc(timeOnly(lim!.latest_checkout))}${lim!.next_guest ? ` (${esc(lim!.next_guest)} checks in)` : ''}.` : ''}</div>
      </div>
    </div>
    <div class="d-flex gap-2 mt-2">
      <button type="button" class="btn btn-sm btn-primary" data-g-act="save-times" data-id="${esc(g.id)}">Save times</button>
      <button type="button" class="btn btn-sm btn-outline-secondary" data-g-act="reset-times" data-id="${esc(g.id)}">Use defaults</button>
      <button type="button" class="btn btn-sm btn-link" data-g-act="cancel-times">Cancel</button>
    </div>
  </div>`;
}

function codeSourceLabel(g: Guest): string {
  switch (g.code_source) {
    case 'phone': return 'check-in day + phone';
    case 'phone4': return 'phone last 4';
    case 'dates': return 'stay dates';
    case 'confirmation': return 'from confirmation code';
    case 'random': return 'random';
    case 'custom': return 'set by you';
  }
  return '';
}

function renderGuest(g: Guest): string {
  const editable = !g.cancelled && g.status !== 'expired';
  const shown = st.reveal.has(g.id);
  const busy = st.busy === g.id;
  return `<div class="col-md-6 col-xl-4">
    <div class="card h-100 ${g.cancelled || g.status === 'expired' ? 'opacity-75' : ''}">
      <div class="card-header d-flex justify-content-between align-items-center gap-2">
        <span class="text-truncate" title="${esc(g.event_summary)}">${esc(g.event_summary || 'Guest')}</span>
        ${statusBadge(g)}
      </div>
      <div class="card-body">
        <div class="small text-muted mb-2">${esc(g.calendar_name)}${g.confirmation_code
          ? ` · ${g.reservation_url ? `<a href="${esc(g.reservation_url)}" target="_blank" rel="noopener">${esc(g.confirmation_code)}</a>` : esc(g.confirmation_code)}` : ''}</div>
        <div class="mb-2">
          <div><span class="text-muted small">Code works from</span> ${esc(when(g.valid_from))}
            ${g.early_checkin ? '<span class="badge bg-warning text-dark ms-1">Early check-in</span>' : ''}</div>
          <div><span class="text-muted small">until</span> ${esc(when(g.valid_until))}
            ${g.late_checkout ? '<span class="badge bg-warning text-dark ms-1">Late checkout</span>' : ''}</div>
        </div>
        <div class="d-flex align-items-center gap-2 mb-2">
          <span class="pin-code">${shown ? esc(g.pin_code) : '•'.repeat(g.pin_code.length)}</span>
          <button type="button" class="btn btn-sm btn-link p-0" data-g-act="reveal" data-id="${esc(g.id)}">${shown ? 'Hide' : 'Show'}</button>
          <span class="small text-muted">${esc(codeSourceLabel(g))}</span>
        </div>
        ${g.code_note && g.code_source !== 'custom' ? `<div class="small text-warning mb-2">${esc(g.code_note)}.</div>` : ''}
        ${g.locks.length ? g.locks.map((l) => lockLine(g, l)).join('')
          : g.status === 'pending' && !g.cancelled
            ? '<div class="small text-muted">Gets a slot on each lock a day before check-in; the code goes on at check-in.</div>'
            : g.cancelled || g.status === 'expired' ? ''
            : '<div class="small text-warning">Not on any lock: no lock gets guest codes, or no guest slot is free.</div>'}
        ${editable ? `
        <div class="d-flex flex-wrap gap-2 mt-3">
          <button type="button" class="btn btn-sm btn-outline-primary" data-g-act="edit-times" data-id="${esc(g.id)}" ${busy ? 'disabled' : ''}>Early check-in / late checkout</button>
          <button type="button" class="btn btn-sm btn-outline-secondary" data-g-act="regenerate" data-id="${esc(g.id)}" ${busy ? 'disabled' : ''}>New code</button>
          <button type="button" class="btn btn-sm btn-outline-secondary" data-g-act="set-code" data-id="${esc(g.id)}" ${busy ? 'disabled' : ''}>Set code</button>
        </div>
        ${st.editing === g.id ? renderTimesForm(g) : ''}` : ''}
      </div>
    </div>
  </div>`;
}

function render(): string {
  const list = st.guests;
  return `
    <div class="d-flex flex-wrap justify-content-between align-items-end gap-2 mb-3">
      <div>
        <h1 class="mb-1">Guests</h1>
        <p class="text-muted mb-0">Bookings from your calendars. Each guest's code works on the locks from check-in
          to checkout; give a guest an early check-in or late checkout here.</p>
      </div>
      <label class="form-check-label d-flex align-items-center gap-2">
        <input type="checkbox" class="form-check-input m-0" data-g-act="show-all" ${st.showAll ? 'checked' : ''}> Show past and cancelled bookings
      </label>
    </div>
    ${st.error ? `<div class="alert alert-danger">${esc(st.error)}</div>` : ''}
    ${st.message ? `<div class="alert alert-success">${esc(st.message)}</div>` : ''}
    ${list.length === 0 ? `<div class="card"><div class="card-body text-muted">
        No current or upcoming bookings. <a href="#calendars" data-page="calendars">Add a calendar</a> to create guest codes from bookings.
      </div></div>` : `<div class="row g-3">${list.map(renderGuest).join('')}</div>`}`;
}

function rerender(): void {
  const root = document.getElementById('guestsRoot');
  if (!root) return;
  // Keep typed times while re-rendering from a poll.
  const inEl = st.editing ? (document.getElementById(`gt-in-${st.editing}`) as HTMLInputElement | null) : null;
  const outEl = st.editing ? (document.getElementById(`gt-out-${st.editing}`) as HTMLInputElement | null) : null;
  const keep = inEl && outEl ? [inEl.value, outEl.value] : null;
  root.innerHTML = render();
  if (keep && st.editing) {
    (document.getElementById(`gt-in-${st.editing}`) as HTMLInputElement).value = keep[0];
    (document.getElementById(`gt-out-${st.editing}`) as HTMLInputElement).value = keep[1];
  }
}

async function load(): Promise<void> {
  try {
    st.guests = await api.getGuests(st.showAll);
    st.error = '';
  } catch (e) {
    st.error = `Couldn't load guests: ${(e as Error).message}`;
  }
  rerender();
}

export async function GuestList(): Promise<string> {
  try {
    st.guests = await api.getGuests(st.showAll);
    st.error = '';
  } catch (e) {
    st.error = `Couldn't load guests: ${(e as Error).message}`;
  }
  st.message = '';
  return `<div id="guestsRoot">${render()}</div>`;
}

let bound = false;
export function initGuests(): void {
  stopGuests();
  pollTimer = window.setInterval(load, 15000);
  if (bound) return;
  bound = true;
  document.addEventListener('click', async (ev) => {
    const el = (ev.target as HTMLElement).closest<HTMLElement>('[data-g-act]');
    if (!el || !document.getElementById('guestsRoot')) return;
    const act = el.dataset.gAct!;
    const id = el.dataset.id || '';
    const g = st.guests.find((x) => x.id === id);
    const name = g?.event_summary || 'this guest';
    st.message = '';
    st.error = '';
    switch (act) {
      case 'show-all':
        st.showAll = (el as HTMLInputElement).checked;
        await load();
        return;
      case 'reveal':
        if (st.reveal.has(id)) st.reveal.delete(id); else st.reveal.add(id);
        rerender();
        return;
      case 'edit-times':
        st.editing = st.editing === id ? null : id;
        rerender();
        return;
      case 'cancel-times':
        st.editing = null;
        rerender();
        return;
      case 'save-times':
      case 'reset-times': {
        if (!g) return;
        let early = '', late = '';
        if (act === 'save-times') {
          const inV = (document.getElementById(`gt-in-${id}`) as HTMLInputElement).value;
          const outV = (document.getElementById(`gt-out-${id}`) as HTMLInputElement).value;
          early = inV && inV !== g.default_checkin ? inV : '';
          late = outV && outV !== g.default_checkout ? outV : '';
        }
        st.busy = id;
        rerender();
        try {
          await api.setGuestTimes(id, early, late);
          st.editing = null;
          st.message = act === 'reset-times' ? `${name}: back to the default times.` : `${name}: times updated.`;
        } catch (e) {
          st.error = (e as Error).message;
        }
        st.busy = null;
        await load();
        return;
      }
      case 'regenerate': {
        if (!g) return;
        const active = g.status === 'active';
        if (!confirm(`Give ${name} a new random code?${active ? '\n\nThey are staying now: the old code stops working as soon as the new one is written to the locks. Make sure they get the new code.' : ''}`)) return;
        st.busy = id;
        rerender();
        try {
          await api.regenerateGuestPin(id);
          st.reveal.add(id);
          st.message = `${name} has a new code${active ? '; it is being written to the locks' : ''}.`;
        } catch (e) {
          st.error = (e as Error).message;
        }
        st.busy = null;
        await load();
        return;
      }
      case 'set-code': {
        if (!g) return;
        const code = prompt(`New code for ${name} (${g.pin_code.length} digits${g.status === 'active' ? '; replaces the current code on the locks now' : ''}):`, '');
        if (code === null) return;
        st.busy = id;
        rerender();
        try {
          await api.updateGuestPin(id, { custom_pin: code.trim() });
          st.reveal.add(id);
          st.message = `${name}'s code was changed.`;
        } catch (e) {
          st.error = (e as Error).message;
        }
        st.busy = null;
        await load();
        return;
      }
    }
  });
}

export function stopGuests(): void {
  window.clearInterval(pollTimer);
  pollTimer = undefined;
}
