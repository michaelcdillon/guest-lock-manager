/**
 * Dashboard: who's staying, who's next, lock health, what needs attention,
 * upcoming stays, static PINs on now, recent lock activity, and lock cards.
 * Every card links to the page where it can be inspected.
 */

import {
  api, type StatusResponse, type Lock, type LockStatus, type StaticPin,
  type DashboardData, type DashStay,
} from '../services/api';
import { renderLockCard, esc, timeAgo, startLockStatus } from './lock-status';
import { nextChange } from './static-pin-list';

const st: {
  data: DashboardData | null;
  pins: StaticPin[];
  locks: Lock[];
  statuses: Map<string, LockStatus>;
  reveal: boolean;
  timer?: number;
} = { data: null, pins: [], locks: [], statuses: new Map(), reveal: false };

/** Render the dashboard's lock cards (also used to refresh them). */
export function renderDashboardLocks(locks: Lock[], statuses: Map<string, LockStatus>): string {
  if (!locks.length) {
    return `<div class="col-12"><div class="card"><div class="card-body text-muted">
      No locks yet. <a href="#locks" data-page="locks">Discover locks</a> to see them here.</div></div></div>`;
  }
  return locks.map((l) => renderLockCard(l, statuses.get(l.id))).join('');
}

// ---- formatting ----

function dayTime(iso: string): string {
  const d = new Date(iso);
  const today = new Date();
  const tomorrow = new Date(today.getTime() + 86400000);
  const time = d.toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' });
  if (d.toDateString() === today.toDateString()) return `today ${time}`;
  if (d.toDateString() === tomorrow.toDateString()) return `tomorrow ${time}`;
  return `${d.toLocaleDateString(undefined, { weekday: 'short', month: 'short', day: 'numeric' })} ${time}`;
}

function dateRange(s: DashStay): string {
  const f = (iso: string) => new Date(iso).toLocaleDateString(undefined, { month: 'short', day: 'numeric' });
  return `${f(s.valid_from)} – ${f(s.valid_until)}`;
}

function nights(s: DashStay): number {
  if (!s.checkin_date || !s.checkout_date) return 0;
  return Math.round((Date.parse(s.checkout_date) - Date.parse(s.checkin_date)) / 86400000);
}

function inHours(iso: string): string {
  const h = (new Date(iso).getTime() - Date.now()) / 3600000;
  if (h < 1) return `in ${Math.max(1, Math.round(h * 60))} min`;
  if (h < 48) return `in ${Math.round(h)} h`;
  return `in ${Math.round(h / 24)} days`;
}

function conf(s: DashStay): string {
  if (!s.confirmation_code) return '';
  return s.reservation_url
    ? `<a href="${esc(s.reservation_url)}" target="_blank" rel="noopener" data-stop>${esc(s.confirmation_code)}</a>`
    : esc(s.confirmation_code);
}

const SOURCE: Record<string, string> = {
  phone: 'check-in day + phone', phone4: 'phone last 4', dates: 'stay dates', confirmation: 'from confirmation code',
  random: 'random', custom: 'set by you',
};

/** A whole card that opens a page; links/buttons marked data-stop inside work on their own. */
function linkCard(page: string, title: string, body: string, cls = ''): string {
  return `<div class="card h-100 dash-card ${cls}" data-page="${page}" role="link" tabindex="0">
    <div class="card-header d-flex justify-content-between align-items-center">
      <span>${title}</span><span class="dash-open">›</span>
    </div>
    <div class="card-body">${body}</div>
  </div>`;
}

// ---- top cards ----

function currentCard(): string {
  const s = st.data?.current;
  if (!s) {
    const n = st.data?.next;
    return linkCard('guests', 'Current guest', `<div class="dash-big text-muted">Vacant</div>
      <div class="small text-muted">${n ? `Next arrival ${esc(dayTime(n.valid_from))}` : st.data?.calendars ? 'No upcoming bookings' : 'No calendar added yet'}</div>`);
  }
  const code = st.reveal ? esc(s.pin_code) : '•'.repeat(s.pin_code.length || 6);
  return linkCard('guests', 'Current guest', `
    <div class="dash-big text-truncate">${esc(s.name)}</div>
    <div class="small text-muted mb-2">${esc(s.calendar_name)}${s.confirmation_code ? ` · ${conf(s)}` : ''}</div>
    <div class="small">Code works until <strong>${esc(dayTime(s.valid_until))}</strong>
      ${s.late_checkout ? '<span class="badge bg-warning text-dark ms-1">Late checkout</span>' : ''}</div>
    <div class="d-flex align-items-center gap-2 mt-2">
      <span class="pin-code">${code}</span>
      <button type="button" class="btn btn-sm btn-link p-0" data-stop data-dash-act="reveal">${st.reveal ? 'Hide' : 'Show'}</button>
      <span class="small ${s.locks_on >= s.guest_locks ? 'text-success' : 'text-warning'}">on ${s.locks_on} of ${s.guest_locks} locks</span>
    </div>`, 'dash-current');
}

function nextCard(): string {
  const s = st.data?.next;
  if (!s) {
    return linkCard('guests', 'Next guest', `<div class="dash-big text-muted">None booked</div>
      <div class="small text-muted">${st.data?.calendars ? 'Nothing upcoming on your calendars' : '<a href="#calendars" data-page="calendars" data-stop>Add a calendar</a>'}</div>`);
  }
  const soon = new Date(s.valid_from).getTime() - Date.now() < 86400000;
  const ready = s.locks_assigned >= s.guest_locks && s.guest_locks > 0;
  const readiness = !soon
    ? '<span class="text-muted">Lock slots are assigned a day before check-in</span>'
    : ready
      ? '<span class="text-success">✓ Slots ready; the code goes on at check-in</span>'
      : `<span class="text-danger">✗ Slot on ${s.locks_assigned} of ${s.guest_locks} locks</span>`;
  return linkCard('guests', 'Next guest', `
    <div class="dash-big text-truncate">${esc(s.name)}</div>
    <div class="small text-muted mb-2">${esc(s.calendar_name)}${s.confirmation_code ? ` · ${conf(s)}` : ''}</div>
    <div class="small">Arrives <strong>${esc(dayTime(s.valid_from))}</strong> <span class="text-muted">(${esc(inHours(s.valid_from))})</span>
      ${s.early_checkin ? '<span class="badge bg-warning text-dark ms-1">Early check-in</span>' : ''}</div>
    <div class="small">${nights(s)} night${nights(s) === 1 ? '' : 's'} · code ${esc(SOURCE[s.code_source] ?? s.code_source)}</div>
    <div class="small mt-1">${readiness}</div>`);
}

function locksHealthCard(): string {
  const locks = st.locks;
  if (!locks.length) {
    return linkCard('locks', 'Locks', '<div class="dash-big text-muted">No locks</div><div class="small text-muted">Discover locks to manage them</div>');
  }
  const sts = locks.map((l) => ({ l, s: st.statuses.get(l.id) }));
  const offline = sts.filter((x) => x.s && !x.s.online);
  const unlocked = sts.filter((x) => x.s?.online && x.s.state === 'unlocked');
  const jammed = sts.filter((x) => x.s?.state === 'jammed');
  const batteries = sts.filter((x) => x.s?.battery_level != null).map((x) => ({ name: x.l.name, lvl: x.s!.battery_level!, low: x.s!.battery_low }));
  const lowest = batteries.sort((a, b) => a.lvl - b.lvl)[0];
  const lowBatt = batteries.filter((b) => b.low || b.lvl <= 20);
  const lockedAll = sts.every((x) => x.s?.state === 'locked');
  const problems: string[] = [];
  if (jammed.length) problems.push(`<span class="text-danger">Jammed: ${jammed.map((x) => esc(x.l.name)).join(', ')}</span>`);
  if (offline.length) problems.push(`<span class="text-danger">Offline: ${offline.map((x) => esc(x.l.name)).join(', ')}</span>`);
  if (unlocked.length) problems.push(`<span class="text-warning">Unlocked: ${unlocked.map((x) => esc(x.l.name)).join(', ')}</span>`);
  if (lowBatt.length) problems.push(`<span class="text-danger">Low battery: ${lowBatt.map((b) => `${esc(b.name)} ${b.lvl}%`).join(', ')}</span>`);
  const headline = !st.statuses.size ? 'Checking…'
    : jammed.length || offline.length || lowBatt.length ? 'Needs a look'
    : lockedAll ? 'All locked' : unlocked.length ? `${unlocked.length} unlocked` : 'OK';
  return linkCard('locks', 'Locks', `
    <div class="dash-big ${problems.length ? '' : 'text-success'}">${headline}</div>
    <div class="small text-muted mb-1">${locks.length} lock${locks.length === 1 ? '' : 's'}${lowest ? ` · lowest battery ${lowest.lvl}% (${esc(lowest.name)})` : ''}</div>
    ${problems.map((p) => `<div class="small">${p}</div>`).join('')}`);
}

function attentionCard(): string {
  const items = st.data?.attention ?? [];
  const body = items.length
    ? `<div class="dash-big text-danger">${items.length} item${items.length === 1 ? '' : 's'}</div>
       <ul class="list-unstyled mb-0 small dash-attn">${items.slice(0, 6).map((a) => `
        <li><a href="#${a.page}" data-page="${a.page}" data-stop class="${a.severity === 'danger' ? 'text-danger' : 'text-warning'}">${a.severity === 'danger' ? '✗' : '!'} ${esc(a.title)}</a>
          ${a.detail ? `<div class="text-muted text-truncate" title="${esc(a.detail)}">${esc(a.detail)}</div>` : ''}</li>`).join('')}
        ${items.length > 6 ? `<li class="text-muted">and ${items.length - 6} more</li>` : ''}</ul>`
    : '<div class="dash-big text-success">All good</div><div class="small text-muted">No failed writes, mismatches, pending clears or sync errors</div>';
  const page = items[0]?.page ?? 'slot-map';
  return linkCard(page, 'Needs attention', body, items.length ? 'border-danger' : '');
}

// ---- lower sections ----

function upcomingCard(): string {
  const list = st.data?.upcoming ?? [];
  return linkCard('guests', 'Upcoming stays', list.length ? `<div class="list-group list-group-flush">
    ${list.map((s) => `<div class="list-group-item px-0 d-flex justify-content-between align-items-center gap-2">
      <div class="text-truncate"><div>${esc(dateRange(s))} <span class="text-muted small">· ${nights(s)} night${nights(s) === 1 ? '' : 's'}</span></div>
        <div class="small text-muted text-truncate">${esc(s.name)}${s.confirmation_code ? ` · ${conf(s)}` : ''}</div></div>
      <div class="text-nowrap">${s.early_checkin ? '<span class="badge bg-warning text-dark">Early</span>' : ''}
        ${s.late_checkout ? '<span class="badge bg-warning text-dark">Late</span>' : ''}</div>
    </div>`).join('')}</div>` : '<div class="text-muted small">No upcoming stays.</div>');
}

function staticCard(): string {
  const pins = st.pins.filter((p) => p.enabled && !p.deleting)
    .sort((a, b) => (a.slot_number ?? 999) - (b.slot_number ?? 999));
  return linkCard('static-pins', 'Static PINs', pins.length ? `<div class="list-group list-group-flush">
    ${pins.map((p) => {
      const on = p.always_active || p.active_now;
      const when = p.always_active ? 'Always on' : on ? `On until ${esc(nextChange(p, false))}` : `Off until ${esc(nextChange(p, true))}`;
      const bad = (p.locks ?? []).filter((l) => l.sync_status === 'failed').length;
      return `<div class="list-group-item px-0 d-flex justify-content-between align-items-center gap-2">
        <div class="text-truncate"><span class="dash-dot ${on ? 'on' : 'off'}"></span>${esc(p.name)}
          <span class="text-muted small">· slot ${p.slot_number ?? '—'}</span></div>
        <div class="small text-nowrap ${on ? 'text-success' : 'text-muted'}">${when}${bad ? ` <span class="text-danger">· ${bad} failed</span>` : ''}</div>
      </div>`;
    }).join('')}</div>` : '<div class="text-muted small">No static PINs.</div>');
}

function eventsCard(): string {
  const evs = st.data?.events ?? [];
  return linkCard('locks', 'Recent activity', evs.length ? `<div class="list-group list-group-flush">
    ${evs.map((e) => `<div class="list-group-item px-0 d-flex justify-content-between gap-2">
      <div class="text-truncate"><span class="text-muted small">${esc(e.lock_name)}</span> · ${esc(e.label)}${e.pin_name ? ` · <strong>${esc(e.pin_name)}</strong>` : e.slot ? ` · slot ${e.slot}` : ''}</div>
      <div class="small text-muted text-nowrap" title="${esc(new Date(e.at).toLocaleString())}">${esc(timeAgo(e.at))}</div>
    </div>`).join('')}</div>` : '<div class="text-muted small">No lock activity seen yet.</div>');
}

function renderSections(): void {
  const set = (id: string, html: string) => { const el = document.getElementById(id); if (el) el.innerHTML = html; };
  set('dashCurrent', currentCard());
  set('dashNext', nextCard());
  set('dashLocksHealth', locksHealthCard());
  set('dashAttention', attentionCard());
  set('dashUpcoming', upcomingCard());
  set('dashStatic', staticCard());
  set('dashEvents', eventsCard());
}

async function load(): Promise<void> {
  const [data, pins] = await Promise.all([
    api.getDashboard(),
    api.getStaticPins().catch(() => st.pins),
  ]);
  st.data = data;
  st.pins = pins;
}

/** Render the dashboard page. */
export async function Dashboard(): Promise<string> {
  let status: StatusResponse;
  try {
    const [s, locks] = await Promise.all([api.getStatus(), api.getLocks().catch(() => [] as Lock[]), load()]);
    status = s;
    st.locks = locks;
  } catch (e) {
    return `<div class="alert alert-danger"><h4>Couldn't load the dashboard</h4><p>${esc(e instanceof Error ? e.message : 'Unknown error')}</p></div>`;
  }
  st.reveal = false;
  return `
    <div class="dashboard" id="dashRoot">
      <div class="d-flex justify-content-between align-items-center mb-4">
        <h1>Dashboard</h1>
        <div class="d-flex align-items-center gap-2">
          <span class="badge ${status.ha_connected ? 'bg-success' : 'bg-danger'}">Home Assistant ${status.ha_connected ? 'connected' : 'disconnected'}</span>
          ${status.zwave_js_ui_available ? '<span class="badge protocol-badge zwave">Z-Wave JS UI</span>' : ''}
          ${status.zigbee2mqtt_available ? '<span class="badge protocol-badge zigbee">Zigbee2MQTT</span>' : ''}
        </div>
      </div>
      <div class="row g-3 mb-3">
        <div class="col-md-6 col-xl-3" id="dashCurrent">${currentCard()}</div>
        <div class="col-md-6 col-xl-3" id="dashNext">${nextCard()}</div>
        <div class="col-md-6 col-xl-3" id="dashLocksHealth">${locksHealthCard()}</div>
        <div class="col-md-6 col-xl-3" id="dashAttention">${attentionCard()}</div>
      </div>
      <div class="row g-3 mb-3">
        <div class="col-lg-4" id="dashUpcoming">${upcomingCard()}</div>
        <div class="col-lg-4" id="dashStatic">${staticCard()}</div>
        <div class="col-lg-4" id="dashEvents">${eventsCard()}</div>
      </div>
      <div class="d-flex justify-content-between align-items-center mb-2">
        <h5 class="mb-0">Locks</h5>
        <a href="#locks" data-page="locks" class="small">Manage locks ›</a>
      </div>
      <div class="row g-3" id="lockCards">${renderDashboardLocks(st.locks, st.statuses)}</div>
    </div>`;
}

/** Start live updates (lock status every few seconds, the rest every 30 s). */
export function initDashboard(): void {
  stopDashboard();
  const root = document.getElementById('dashRoot');
  // Links and buttons inside a whole-card link do their own thing.
  root?.addEventListener('click', (e) => {
    const t = e.target as HTMLElement;
    const inner = t.closest<HTMLElement>('[data-stop]');
    if (!inner) return;
    if (inner.dataset.dashAct === 'reveal') {
      e.preventDefault();
      e.stopPropagation();
      st.reveal = !st.reveal;
      renderSections();
    } else if (inner.tagName === 'A' && !inner.dataset.page) {
      e.stopPropagation(); // external link (reservation)
    }
  });
  root?.addEventListener('keydown', (e) => {
    const card = (e.target as HTMLElement).closest<HTMLElement>('.dash-card');
    if (card && (e.key === 'Enter' || e.key === ' ') && e.target === card) {
      e.preventDefault();
      card.click();
    }
  });
  startLockStatus((statuses) => {
    st.statuses = statuses;
    const el = document.getElementById('lockCards');
    if (el) el.innerHTML = renderDashboardLocks(st.locks, statuses);
    const h = document.getElementById('dashLocksHealth');
    if (h) h.innerHTML = locksHealthCard();
  });
  const poll = async () => {
    try {
      await load();
      renderSections();
    } catch { /* keep the last view */ }
    st.timer = window.setTimeout(poll, 30000);
  };
  st.timer = window.setTimeout(poll, 30000);
}

export function stopDashboard(): void {
  window.clearTimeout(st.timer);
  st.timer = undefined;
}
