/**
 * Lock PIN management (the slot map): every user code slot on every lock, what the add-on has assigned
 * to it, and codes already on the lock that the add-on doesn't manage. The
 * user picks slots to import, reserve or move, checks the After view, and
 * applies. Preview and apply run the same server-side computation.
 */

import {
  api,
  ApiRequestError,
  type LockSlotMap,
  type SlotCell,
  type SlotConflict,
  type SlotDecisions,
  type SlotPreview,
} from '../services/api';

type View = 'now' | 'after' | 'diff';

interface State {
  view: View;
  reveal: boolean;
  sel: { lockId: string; slot: number } | null;
  decisions: SlotDecisions;
  preview: SlotPreview | null;
  error: string;
  message: string;
  applying: boolean;
  loading: { text: string; pct: number } | null;
  adoptOpen: boolean;
  editRange: boolean; // the shared guest range is being edited
  editTotal: string | null; // lock id whose slot count is being entered
  busyGuest: string | null; // lock id whose guest-code switch is being saved
  lengthForm: string | null; // lock id whose PIN length is being changed
  // Draft for importing the selected slot.
  draft: { key: string; name: string; targets: Record<string, { on: boolean; slot: number }> } | null;
}

const emptyDecisions = (): SlotDecisions => ({
  imports: [], reserves: [], unreserves: [], moves: [], allow_overwrite: [], clears: [],
});

const st: State = {
  view: 'now',
  reveal: false,
  sel: null,
  decisions: emptyDecisions(),
  preview: null,
  error: '',
  message: '',
  applying: false,
  loading: null,
  adoptOpen: false,
  editRange: false,
  editTotal: null,
  busyGuest: null,
  lengthForm: null,
  draft: null,
};

let pollTimer: number | undefined;
let previewSeq = 0;
let previewTimer: number | undefined;

function esc(s: unknown): string {
  return String(s ?? '').replace(/[&<>"']/g, (c) => (
    { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c] as string
  ));
}

function fmtDate(iso?: string): string {
  if (!iso) return '';
  const d = new Date(iso);
  return d.toLocaleDateString(undefined, { month: 'short', day: 'numeric' });
}

// ---------------------------------------------------------------------------
// Page entry points

export async function SlotMapPage(): Promise<string> {
  st.sel = null;
  st.message = '';
  st.error = '';
  st.draft = null;
  st.adoptOpen = false;
  st.preview = null;
  st.loading = { text: 'Starting…', pct: 5 };
  return `<div id="slotMapRoot" class="slot-map">${render()}</div>`;
}

/** Called after the page HTML is in the DOM. */
export function initSlotMap(): void {
  const root = document.getElementById('slotMapRoot');
  if (!root) return;
  root.addEventListener('click', onClick);
  root.addEventListener('change', onChange);
  root.addEventListener('input', onInput);
  refresh();
}

export function stopSlotMap(): void {
  window.clearTimeout(pollTimer);
  window.clearTimeout(previewTimer);
  pollTimer = undefined;
}

function rerender(): void {
  const root = document.getElementById('slotMapRoot');
  if (!root) return;
  // Keep focus and caret in text inputs across re-renders.
  const active = document.activeElement as HTMLInputElement | null;
  const focusId = active && root.contains(active) ? active.id : '';
  const caret = focusId && active && 'selectionStart' in active ? active.selectionStart : null;
  root.innerHTML = render();
  if (focusId) {
    const el = document.getElementById(focusId) as HTMLInputElement | null;
    if (el) {
      el.focus();
      if (caret !== null && el.type === 'text') el.setSelectionRange(caret, caret);
    }
  }
}

/**
 * Reload the map. While the request runs, poll the server for what it is
 * doing (asking Home Assistant, reading the Z-Wave JS cache, ...) and show it.
 * quiet: background refresh (scan polling) without the progress display.
 */
async function refresh(quiet = false): Promise<void> {
  const seq = ++previewSeq;
  let done = false;
  if (!quiet) {
    st.loading = { text: 'Requesting lock data', pct: 5 };
    rerender();
    const poll = async () => {
      while (!done && seq === previewSeq) {
        await new Promise((r) => setTimeout(r, 250));
        if (done || seq !== previewSeq) return;
        try {
          const p = await api.getSlotMapProgress();
          if (done || seq !== previewSeq || !p.active) continue;
          st.loading = { text: p.text, pct: Math.max(10, Math.round(((p.step + 0.5) / p.total) * 100)) };
          updateLoading();
        } catch {
          // Progress is best effort.
        }
      }
    };
    poll();
  }
  try {
    const pv = await api.previewSlotMap(st.decisions, st.reveal);
    if (seq !== previewSeq) return;
    st.preview = pv;
    st.error = '';
  } catch (e) {
    if (seq !== previewSeq) return;
    st.error = (e as Error).message;
  } finally {
    done = true;
  }
  if (seq !== previewSeq) return;
  st.loading = null;
  rerender();
  schedulePoll();
}

/** Update just the progress display, so typing elsewhere isn't disturbed. */
function updateLoading(): void {
  const el = document.getElementById('smLoading');
  if (el) el.outerHTML = renderLoading();
}

function renderLoading(): string {
  if (!st.loading) return '<div id="smLoading"></div>';
  const { text, pct } = st.loading;
  return `<div id="smLoading" class="sm-loading" role="status" aria-live="polite">
    <div class="d-flex justify-content-between small mb-1">
      <span>${esc(text)}…</span><span class="sm-muted">${pct}%</span>
    </div>
    <div class="progress" style="height: 6px" aria-label="Loading lock PIN map">
      <div class="progress-bar progress-bar-striped progress-bar-animated" style="width: ${pct}%"></div>
    </div>
  </div>`;
}

function refreshSoon(): void {
  window.clearTimeout(previewTimer);
  previewTimer = window.setTimeout(() => refresh(), 150);
}

function schedulePoll(): void {
  window.clearTimeout(pollTimer);
  if (!document.getElementById('slotMapRoot')) return;
  const scanning = st.preview?.now.locks.some((l) => l.scan?.running);
  pollTimer = window.setTimeout(() => refresh(true), scanning ? 2000 : 15000);
}

// ---------------------------------------------------------------------------
// Lookups

function lockOf(map: 'now' | 'after', id: string): LockSlotMap | undefined {
  return st.preview?.[map].locks.find((l) => l.lock_id === id);
}

function cellOf(map: 'now' | 'after', id: string, slot: number): SlotCell | undefined {
  return lockOf(map, id)?.cells[slot - 1];
}

function importAt(lockId: string, slot: number) {
  return st.decisions.imports.find((i) => i.source.lock_id === lockId && i.source.slot === slot);
}

function importTargeting(lockId: string, slot: number) {
  return st.decisions.imports.find((i) => i.targets.some((t) => t.lock_id === lockId && t.slot === slot));
}

function reserveAt(lockId: string, slot: number) {
  return st.decisions.reserves.find((r) => r.lock_id === lockId && r.slot === slot);
}

function unreserveAt(lockId: string, slot: number) {
  return st.decisions.unreserves.find((r) => r.lock_id === lockId && r.slot === slot);
}

function conflictAt(lockId: string, slot: number): SlotConflict | undefined {
  return st.preview?.conflicts.find((c) => c.lock_id === lockId && c.slot === slot);
}

function hasDecisions(): boolean {
  const d = st.decisions;
  return d.imports.length + d.reserves.length + d.unreserves.length + d.moves.length + d.allow_overwrite.length + d.clears.length > 0;
}

/** A free slot on a lock in the After map, outside the guest range if possible. */
function freeSlots(lockId: string, exclude: number[] = []): number[] {
  const l = lockOf('after', lockId);
  if (!l) return [];
  const free = l.cells.filter((c) => (c.kind === 'empty' || c.kind === 'guestfree') && !exclude.includes(c.slot));
  free.sort((a, b) => Number(a.in_guest_range) - Number(b.in_guest_range) || a.slot - b.slot);
  return free.map((c) => c.slot);
}

// ---------------------------------------------------------------------------
// Rendering

const LEGEND: [string, string][] = [
  ['guestfree', 'Guest range (free)'],
  ['guest', 'Guest PIN'],
  ['static', 'Static PIN'],
  ['unimported', 'Code on lock, not managed'],
  ['hidden', 'Code the lock hides'],
  ['reserved', 'Reserved'],
  ['unknown', 'Not read yet'],
  ['empty', 'Empty'],
];

function render(): string {
  const pv = st.preview;
  return `
    <div class="d-flex flex-wrap align-items-end justify-content-between gap-3 mb-3">
      <div>
        <div class="small mb-1"><a href="#locks" data-page="locks">Locks</a> <span class="sm-muted">›</span> <span class="sm-muted">Lock PIN management</span></div>
        <h1 class="mb-1">Lock PIN management</h1>
        <p class="sm-muted mb-0 sm-intro">Every slot on every lock: calendar guest slots, static PINs, and codes
        already on the lock that the add-on doesn't manage. Pick slots to import, reserve or move, then check
        the After view before applying.</p>
      </div>
      <div class="d-flex flex-wrap gap-3 align-items-center">
        <label class="form-check-label d-flex align-items-center gap-2">
          <input type="checkbox" class="form-check-input m-0" data-act="reveal" ${st.reveal ? 'checked' : ''}> Show codes
        </label>
        <div class="btn-group" role="group" aria-label="View">
          ${(['now', 'after', 'diff'] as View[]).map((v) => `
            <button type="button" class="btn btn-sm ${st.view === v ? 'btn-primary' : 'btn-outline-primary'}"
              data-act="view" data-view="${v}">${{ now: 'Now', after: 'After', diff: 'Now → After' }[v]}</button>`).join('')}
        </div>
      </div>
    </div>
    ${renderLoading()}
    ${st.error ? `<div class="alert alert-danger">${esc(st.error)}</div>` : ''}
    ${st.message ? `<div class="alert alert-success">${esc(st.message)}</div>` : ''}
    ${pv ? renderGuestRange(pv) : ''}
    <div class="sm-legend mb-3">
      ${LEGEND.map(([k, label]) => `<span><span class="sm-swatch sm-${k}"></span>${label}</span>`).join('')}
    </div>
    ${pv ? `
    <div class="d-flex flex-wrap gap-3 align-items-start">
      <div class="sm-grid-card">${renderGrid(pv)}</div>
      <div class="sm-side">
        ${renderLengthForm()}
        ${renderSelection()}
        ${renderSummary(pv)}
      </div>
    </div>` : ''}
  `;
}

/** The shared guest range control. */
function renderGuestRange(pv: SlotPreview): string {
  const gr = pv.now.guest_range;
  if (!gr) return '';
  const maxSlots = Math.max(1, ...pv.now.locks.map((l) => l.total_slots));
  const short = pv.now.locks.filter((l) => l.guest_slot_start > 0 && l.guest_slot_end < gr.end);
  const none = pv.now.locks.filter((l) => l.guest_slot_start <= 0);
  const notes = [
    ...short.map((l) => `${l.name} only has ${l.total_slots} slots, so it uses ${l.guest_slot_start}–${l.guest_slot_end}`),
    ...none.map((l) => `${l.name} has no slots in this range and gets no guest PINs`),
  ];
  const body = st.editRange
    ? `<span class="d-inline-flex gap-1 align-items-center">
        <input id="gr-start" type="number" class="form-control form-control-sm sm-num" min="1" max="${maxSlots}" value="${gr.start}" aria-label="Guest range start">–
        <input id="gr-end" type="number" class="form-control form-control-sm sm-num" min="1" max="${maxSlots}" value="${gr.end}" aria-label="Guest range end">
        <button type="button" class="btn btn-sm btn-primary" data-act="save-range">Save</button>
        <button type="button" class="btn btn-sm btn-link" data-act="cancel-range">Cancel</button>
      </span>`
    : `<strong>${gr.start}–${gr.end}</strong>${gr.default ? ' <span class="sm-muted">(default: the top 10 slots)</span>' : ''}
       <button type="button" class="btn btn-link btn-sm p-0 align-baseline ms-1" data-act="edit-range">change</button>`;
  const toggles = pv.now.locks.map((l) => `
    <label class="form-check form-switch d-inline-flex align-items-center gap-2 me-3 mb-0">
      <input type="checkbox" class="form-check-input m-0" data-act="guest-toggle" data-lock="${esc(l.lock_id)}"
        ${l.guest_enabled ? 'checked' : ''} ${st.busyGuest === l.lock_id ? 'disabled' : ''}>
      <span>${esc(l.name)}${l.guest_enabled && !l.guest_eligible ? ` <span class="badge sm-badge-warn" title="${esc(l.eligibility_note || '')}">can't take them</span>` : ''}</span>
    </label>`).join('');
  return `<div class="sm-range-card mb-3">
    <div class="mb-2"><span class="me-2">Locks that get calendar guest codes:</span>${toggles}</div>
    <div>Guest range on every lock: ${body}</div>
    <div class="small sm-muted">Calendar guest PINs use a free slot in this range on each lock; static PINs go outside it.
      Changing it doesn't move PINs already on the locks.</div>
    ${notes.length ? `<div class="small text-warning mt-1">${notes.map(esc).join('<br>')}</div>` : ''}
  </div>`;
}

function renderGrid(pv: SlotPreview): string {
  const locks = (st.view === 'now' ? pv.now : pv.after).locks;
  if (!locks.length) {
    return `<div class="p-4 sm-muted">No managed locks yet. Discover locks on the Locks page first.</div>`;
  }
  const cols = `52px repeat(${locks.length}, minmax(150px, 1fr))`;
  const maxSlots = Math.max(...locks.map((l) => l.total_slots));
  const gr = pv.now.guest_range;

  let rows = '';
  for (let n = 1; n <= maxSlots; n++) {
    if (gr && n === gr.start) {
      rows += `<div class="sm-band">Guest range ${gr.start}–${gr.end} · calendar PINs go here on every lock</div>`;
    }
    rows += `<div class="sm-row" style="grid-template-columns:${cols}">
      <div class="sm-slotno">${n}</div>
      ${locks.map((l) => renderCell(l, n)).join('')}
    </div>`;
  }
  return `<div class="sm-grid">
    <div class="sm-row sm-head" style="grid-template-columns:${cols}">
      <div class="sm-slotno align-self-end">Slot</div>
      ${locks.map(renderLockHead).join('')}
    </div>
    <div class="sm-body">${rows}</div>
  </div>`;
}

function renderLockHead(l: LockSlotMap): string {
  const now = lockOf('now', l.lock_id) ?? l;
  let status: string;
  if (!now.readable) {
    status = `<div class="small sm-muted">Can't read codes (${esc(now.read_error || 'not Z-Wave')})</div>`;
  } else if (now.scan?.running) {
    status = `<div class="small text-primary">Scanning… ${now.scan.done}/${now.scan.total}
      <button type="button" class="btn btn-link btn-sm p-0 ms-1" data-act="cancel-scan" data-lock="${esc(l.lock_id)}">stop</button></div>`;
  } else if (now.unknown_slots > 0) {
    status = `<button type="button" class="btn btn-sm sm-btn-scan" data-act="scan" data-lock="${esc(l.lock_id)}">
      Scan ${now.unknown_slots} unknown slot${now.unknown_slots === 1 ? '' : 's'}</button>
      ${now.scan?.unanswered ? `<div class="small sm-muted">${now.scan.unanswered} slots didn't answer last scan</div>` : ''}`;
  } else {
    status = `<div class="small sm-muted">All slots read${now.hides_codes ? ' · lock hides codes' : ''}</div>`;
  }
  if (now.write_warning) {
    status = `<div class="badge bg-danger text-wrap text-start mb-1" title="${esc(now.write_warning)}">Not confirming code changes</div>
      <div class="small text-danger">${esc(now.write_warning)}</div>${status}`;
  }
  const guestPart = l.guest_slot_start > 0
    ? `guest ${l.guest_slot_start}–${l.guest_slot_end}`
    : 'no guest slots (lock too small for the guest range)';
  const range = st.editTotal === l.lock_id
    ? `<div class="d-flex gap-1 align-items-center small">
        <input id="tot-slots" type="number" class="form-control form-control-sm sm-num" min="1" max="250" value="${l.total_slots}" aria-label="Total slots"> slots
        <button type="button" class="btn btn-sm btn-primary" data-act="save-total" data-lock="${esc(l.lock_id)}">Save</button>
        <button type="button" class="btn btn-sm btn-link" data-act="cancel-total">Cancel</button>
      </div>`
    : `<div class="small sm-muted">${l.total_slots} slots${l.total_slots_source === 'lock'
        ? ' <span title="Reported by the lock">(from lock)</span>'
        : ` <button type="button" class="btn btn-link btn-sm p-0 align-baseline" data-act="edit-total" data-lock="${esc(l.lock_id)}"
            title="This lock doesn't report its slot count">set</button>`} · ${guestPart}</div>`;
  let pinLen: string;
  if (now.pin_length && now.pin_length_source === 'config') {
    pinLen = `PIN length: <strong>${now.pin_length} digits</strong>`;
  } else if (now.pin_length) {
    pinLen = `PIN length: ${now.pin_length} digits <span title="Inferred from the codes on the lock${now.has_pin_length_param ? '; Z-Wave JS hasn\'t read the lock\'s length setting' : ''}">(from codes)</span>`;
  } else if (now.has_pin_length_param) {
    pinLen = `PIN length: not read yet`;
  } else {
    pinLen = now.readable ? 'PIN length: not reported' : '';
  }
  return `<div class="d-flex flex-column gap-1">
    <div class="fw-semibold">${esc(l.name)}</div>
    ${!now.static_eligible
      ? `<div><span class="badge bg-danger" title="${esc(now.eligibility_note || '')}">No guest or static PINs</span></div>`
      : !now.guest_eligible
        ? `<div><span class="badge sm-badge-warn" title="${esc(now.eligibility_note || '')}">No guest PINs</span></div>`
        : ''}
    ${now.readable && now.has_pin_length_param
      ? `<button type="button" class="btn btn-link btn-sm p-0 align-self-start" data-act="length-open" data-lock="${esc(l.lock_id)}">Change PIN length…</button>`
      : ''}
    ${pinLen ? `<div class="small sm-muted">${pinLen}</div>` : ''}
    ${range}
    ${status}
  </div>`;
}

function cellText(c: SlotCell): { label: string; sub: string } {
  const code = st.reveal && c.code ? c.code : '';
  switch (c.kind) {
    case 'guest':
      return { label: c.owner?.name || 'Guest', sub: `${fmtDate(c.owner?.valid_from)} – ${fmtDate(c.owner?.valid_until)}` };
    case 'static': {
      const isNew = c.owner?.type === 'import';
      const sub = [isNew ? 'new' : '', c.badge || '', code].filter(Boolean).join(' · ');
      return { label: c.owner?.name || 'Static PIN', sub };
    }
    case 'unimported':
      return { label: code || 'Code on lock', sub: c.badge || 'not managed' };
    case 'hidden':
      return { label: 'Hidden code', sub: c.badge || 'lock hides codes' };
    case 'reserved':
      return { label: 'Reserved', sub: c.owner?.note || '' };
    case 'unknown':
      return { label: 'Unknown', sub: 'not read yet' };
    case 'guestfree':
      return { label: 'Guest slot', sub: c.next ? `next: ${c.next.name} ${fmtDate(c.next.valid_from)}` : 'free' };
    default:
      return { label: 'Empty', sub: c.badge === 'will clear' ? 'will clear' : '' };
  }
}

function changed(a: SlotCell | undefined, b: SlotCell | undefined): boolean {
  if (!a || !b) return false;
  return a.kind !== b.kind || a.owner?.name !== b.owner?.name || !!b.write;
}

function renderCell(l: LockSlotMap, n: number): string {
  const c = l.cells[n - 1];
  if (!c) return `<div></div>`;
  const before = cellOf('now', l.lock_id, n);
  const after = cellOf('after', l.lock_id, n);
  const { label, sub } = cellText(c);
  const sel = st.sel?.lockId === l.lock_id && st.sel.slot === n;
  const cls = [
    'sm-cell', `sm-${c.kind}`,
    c.in_guest_range ? 'sm-in-guest' : '',
    sel ? 'sm-selected' : '',
    st.view !== 'now' && after?.conflict ? 'sm-conflict' : '',
    st.view === 'diff' && !changed(before, after) ? 'sm-dim' : '',
  ].filter(Boolean).join(' ');
  let extra = '';
  if (st.view === 'diff' && changed(before, after) && before) {
    extra = `<span class="sm-was">was: ${esc(cellText(before).label)}</span>`;
  }
  const mark = st.view !== 'now' && c.write ? '<span class="sm-write" title="Will be written">✎</span>' : '';
  const warn = (st.view === 'now' ? c.warning : after?.warning) ? '<span class="sm-warn" title="Warning">!</span>' : '';
  return `<button type="button" class="${cls}" data-act="pick" data-lock="${esc(l.lock_id)}" data-slot="${n}"
    aria-label="${esc(l.name)} slot ${n}: ${esc(label)} ${esc(sub)}">
    <span class="sm-label">${mark}${warn}${esc(label)}</span>
    <span class="sm-sub">${esc(sub)}</span>
    ${extra}
  </button>`;
}

function renderSelection(): string {
  if (!st.sel || !st.preview) {
    return `<div class="sm-panel">
      <div class="fw-semibold mb-1">Select a slot</div>
      <p class="small sm-muted mb-0">Click any slot to see what's in it. Orange slots are codes on the lock the
      add-on doesn't manage yet: import them as static PINs, reserve them, or leave them. Red outlines are conflicts
      that must be resolved before applying.</p>
    </div>`;
  }
  const { lockId, slot } = st.sel;
  const lock = lockOf('now', lockId);
  const now = cellOf('now', lockId, slot);
  const after = cellOf('after', lockId, slot);
  if (!lock || !now || !after) return '';
  const head = `<div class="small sm-muted">${esc(lock.name)} · slot ${slot}</div>`;
  const code = st.reveal && now.code ? ` <code>${esc(now.code)}</code>` : '';

  // Decisions already made for this slot.
  const imp = importAt(lockId, slot) || importTargeting(lockId, slot);
  const res = reserveAt(lockId, slot);
  const unres = unreserveAt(lockId, slot);
  const conflict = conflictAt(lockId, slot);
  const decided: string[] = [];
  if (imp) {
    decided.push(imp.source.lock_id === lockId && imp.source.slot === slot
      ? `Import as static PIN “${esc(imp.name)}”${imp.targets.length ? `, also on ${imp.targets.length} other lock${imp.targets.length === 1 ? '' : 's'}` : ''}.`
      : `“${esc(imp.name)}” will be written here (imported from another lock).`);
  }
  if (res) decided.push('Reserve this slot: the add-on will never write it.');
  if (unres) decided.push('Remove the reservation.');
  const ownerId = after.owner?.type === 'static' ? after.owner.id : now.owner?.type === 'static' ? now.owner.id : undefined;
  const mv = ownerId ? st.decisions.moves.find((m) => m.static_pin_id === ownerId && m.lock_id === lockId) : undefined;
  const ow = ownerId ? st.decisions.allow_overwrite.find((a) => a.static_pin_id === ownerId && a.lock_id === lockId) : undefined;
  if (mv) decided.push(`Move “${esc(after.owner?.name || now.owner?.name)}” to slot ${mv.slot}.`);
  if (ow) decided.push('Overwrite whatever is in this slot.');
  if (clearAt(lockId, slot)) {
    decided.push(now.kind === 'static'
      ? `Remove “${esc(now.owner?.name)}” from this lock and clear the slot. The static PIN stays on its other locks.`
      : now.lock_state === 'hidden'
        ? 'Clear this slot: the hidden code is deleted from the lock and can\'t be recovered.'
        : 'Clear this slot: the code is deleted from the lock.');
  }

  let body = '';
  if (decided.length) {
    body += `<div class="sm-decided">${decided.join('<br>')}</div>
      <button type="button" class="btn btn-outline-secondary" data-act="undo">Undo</button>`;
  }

  if (conflict && !decided.length) {
    body += renderConflict(conflict, lockId, slot);
  } else if (conflict) {
    body += `<div class="alert alert-danger small mt-2 mb-0">${esc(conflict.reason)}</div>`;
  }

  const clearBtn = (label = 'Clear slot') =>
    `<button type="button" class="btn sm-btn-danger" data-act="clear">${label}</button>`;
  if (!decided.length && (now.badge === 'clearing' || now.badge === 'clear failed')) {
    body += now.badge === 'clearing'
      ? `<p class="small">Clearing this slot on the lock<span class="spinner-border spinner-border-sm ms-2"></span></p>`
      : `<div class="alert alert-danger small">${esc(now.warning || 'Clearing failed')}</div>
         <div class="d-flex flex-wrap gap-2">
           <button type="button" class="btn sm-btn-danger" data-act="clear-retry">Retry clear</button>
           <button type="button" class="btn btn-outline-secondary" data-act="clear-cancel">Forget it (leave the code)</button>
         </div>`;
  } else if (!decided.length) {
    switch (now.kind) {
      case 'unimported':
        body += `<p class="small">A code${code} is on the lock in this slot, but the add-on doesn't manage it.
          Import it to keep it and optionally put it on other locks, or reserve the slot so nothing overwrites it.</p>
          ${renderImportForm(lockId, slot, false)}
          <hr><p class="small mb-2">Or delete it from the lock:</p>${clearBtn()}`;
        break;
      case 'hidden':
        body += `<p class="small">This lock reports a code here but hides its digits, so it can't be imported
          automatically. Reserve the slot to protect it, or type the code to take it over (it will be re-written once).</p>
          ${st.adoptOpen ? renderImportForm(lockId, slot, true) : `
          <div class="d-flex flex-wrap gap-2">
            <button type="button" class="btn sm-btn-reserve" data-act="reserve">Reserve slot</button>
            <button type="button" class="btn btn-outline-secondary" data-act="adopt-open">I know the code…</button>
            ${clearBtn()}
          </div>`}`;
        break;
      case 'unknown':
        body += `<p class="small">Z-Wave JS hasn't read this slot yet. Scanning reads each unknown slot once; the lock
          wakes for each read, which costs a little battery.</p>
          <button type="button" class="btn sm-btn-scan" data-act="scan" data-lock="${esc(lockId)}">Scan this lock</button>`;
        break;
      case 'reserved':
        body += `<p class="small">Reserved${now.owner?.note ? `: ${esc(now.owner.note)}` : ''}. The add-on won't write this slot
          or assign guest PINs to it.</p>
          <div class="d-flex flex-wrap gap-2">
            <button type="button" class="btn btn-outline-secondary" data-act="unreserve">Remove reservation</button>
            ${now.lock_state === 'code' || now.lock_state === 'hidden' ? clearBtn('Clear the code in it') : ''}
          </div>`;
        break;
      case 'static': {
        const o = now.owner!;
        body += `<p class="small mb-2">Static PIN <strong>${esc(o.name)}</strong>${code} · ${esc(now.badge || o.sync_status || '')}</p>
          ${now.badge?.startsWith('scheduled') ? `<p class="small sm-muted">This PIN has a schedule and is outside it right now,
            so the slot is kept empty. The add-on writes the code when the schedule starts and clears it when it ends.
            See the PIN's card on the Static PINs page for the next time.</p>` : ''}
          ${o.last_error ? `<div class="alert alert-warning small">${esc(o.last_error)}</div>` : ''}
          ${now.warning ? `<div class="alert alert-warning small">${esc(now.warning)}</div>` : ''}
          ${o.last_error?.startsWith('blocked') ? renderMoveOrOverwrite(o.id!, lockId, slot, true) : ''}
          ${now.badge !== 'clearing' ? `<div class="mt-2">${clearBtn('Remove from this lock')}</div>` : ''}`;
        break;
      }
      case 'guest':
        body += `<p class="small mb-0">Guest PIN <strong>${esc(now.owner?.name)}</strong>${code},
          ${fmtDate(now.owner?.valid_from)} – ${fmtDate(now.owner?.valid_until)}.</p>`;
        break;
      default:
        body += `<p class="small">${now.in_guest_range ? 'Free guest slot: calendar PINs are assigned here.' : 'Empty slot.'}
          ${now.next ? `Next guest: ${esc(now.next.name)} on ${fmtDate(now.next.valid_from)}.` : ''}</p>
          <button type="button" class="btn sm-btn-reserve" data-act="reserve">Reserve slot</button>`;
    }
  }

  const title = after.owner?.name || cellText(now).label;
  return `<div class="sm-panel">${head}<div class="fw-bold fs-5 mb-2">${esc(title)}</div>${body}</div>`;
}

function clearAt(lockId: string, slot: number) {
  return st.decisions.clears.find((c) => c.lock_id === lockId && c.slot === slot);
}

/** Guarded form to change a lock's PIN length (deletes every code on it). */
function renderLengthForm(): string {
  if (!st.lengthForm) return '';
  const l = lockOf('now', st.lengthForm);
  if (!l) return '';
  const inUse = l.cells.filter((c) => c.lock_state === 'code' || c.lock_state === 'hidden').length;
  const suggested = l.guest_pin_length || 4;
  return `<div class="sm-panel sm-danger-panel">
    <div class="small sm-muted">${esc(l.name)}</div>
    <div class="fw-bold fs-5 mb-2">Change PIN length</div>
    <p class="small">Currently ${l.pin_length ? `${l.pin_length} digits` : 'unknown'}${l.guest_pin_length ? `; guest codes are ${l.guest_pin_length} digits` : ''}.</p>
    <div class="alert alert-danger small">
      <strong>The lock deletes every code on it when its PIN length changes</strong>
      ${inUse ? `: ${inUse} code${inUse === 1 ? '' : 's'} in use now${l.hides_codes ? ', which this lock hides and can never be recovered' : ''}` : ''}.
      Static and guest PINs the add-on manages are written again afterwards at the new length; codes it doesn't manage are lost.
      Import or note any you need first.
    </div>
    <label for="lenNew" class="form-label small fw-semibold">New PIN length</label>
    <select id="lenNew" class="form-select mb-2">
      ${[4, 5, 6, 7, 8].map((n) => `<option value="${n}" ${n === suggested ? 'selected' : ''} ${n === l.pin_length ? 'disabled' : ''}>${n} digits${n === l.pin_length ? ' (current)' : ''}</option>`).join('')}
    </select>
    <label for="lenConfirm" class="form-label small fw-semibold">Type <code>${esc(l.name)}</code> to confirm</label>
    <input id="lenConfirm" type="text" class="form-control mb-3" autocomplete="off">
    <div class="d-flex flex-wrap gap-2">
      <button type="button" class="btn sm-btn-danger" data-act="length-apply" data-lock="${esc(l.lock_id)}">Change length and delete all codes</button>
      <button type="button" class="btn btn-outline-secondary" data-act="length-cancel">Cancel</button>
    </div>
  </div>`;
}

function renderConflict(c: SlotConflict, lockId: string, slot: number): string {
  let html = `<div class="alert alert-danger small">${esc(c.reason)}</div>`;
  if (c.static_pin_id) {
    html += renderMoveOrOverwrite(c.static_pin_id, lockId, slot, c.can_overwrite, c.name);
  }
  return html;
}

function renderMoveOrOverwrite(pinId: string, lockId: string, slot: number, canOverwrite: boolean, name = ''): string {
  const free = freeSlots(lockId, [slot]).slice(0, 40);
  return `
    <label for="moveSlot" class="form-label small fw-semibold">Move ${esc(name || 'this PIN')} on this lock to</label>
    <select id="moveSlot" class="form-select mb-2" data-act="move" data-pin="${esc(pinId)}">
      <option value="">Choose a free slot…</option>
      ${free.map((n) => `<option value="${n}">Slot ${n}${lockOf('after', lockId)?.cells[n - 1]?.in_guest_range ? ' (guest range)' : ''}</option>`).join('')}
    </select>
    ${canOverwrite ? `<button type="button" class="btn sm-btn-danger" data-act="overwrite" data-pin="${esc(pinId)}">Overwrite this slot anyway</button>` : ''}`;
}

function ensureDraft(lockId: string, slot: number): NonNullable<State['draft']> {
  const key = `${lockId}|${slot}`;
  if (st.draft?.key === key) return st.draft;
  const targets: Record<string, { on: boolean; slot: number }> = {};
  for (const l of st.preview?.now.locks ?? []) {
    if (l.lock_id === lockId) continue;
    const same = l.cells[slot - 1];
    const sameFree = same && (same.kind === 'empty' || same.kind === 'guestfree') && !same.in_guest_range;
    targets[l.lock_id] = { on: false, slot: sameFree ? slot : (freeSlots(l.lock_id)[0] ?? slot) };
  }
  st.draft = { key, name: '', targets };
  return st.draft;
}

function slotHint(lockId: string, slot: number): string {
  const c = cellOf('after', lockId, slot);
  if (!c) return 'no such slot';
  switch (c.kind) {
    case 'empty': return 'empty';
    case 'guestfree': return 'guest range';
    case 'unknown': return 'not read yet';
    case 'unimported': return 'holds a code';
    case 'hidden': return 'hidden code';
    case 'reserved': return 'reserved';
    default: return `used: ${c.owner?.name ?? c.kind}`;
  }
}

function renderImportForm(lockId: string, slot: number, adopt: boolean): string {
  const d = ensureDraft(lockId, slot);
  const lock = lockOf('now', lockId)!;
  const others = (st.preview?.now.locks ?? []).filter((l) => l.lock_id !== lockId);
  return `
    <label for="pinName" class="form-label small fw-semibold">Static PIN name</label>
    <input id="pinName" type="text" class="form-control mb-2" value="${esc(d.name)}" data-act="draft-name"
      placeholder="For example: Garage keypad, family">
    ${adopt ? `<label for="adoptCode" class="form-label small fw-semibold">Code on the lock</label>
      <input id="adoptCode" type="password" inputmode="numeric" autocomplete="off" class="form-control mb-2" placeholder="${lock.pin_length_source === 'config' ? `${lock.pin_length} digits` : '4-8 digits'}">` : ''}
    <div class="small fw-semibold mb-1">Locks and slots</div>
    <div class="d-flex align-items-center gap-2 sm-target">
      <input type="checkbox" class="form-check-input m-0" checked disabled id="t-src">
      <label for="t-src" class="flex-fill">${esc(lock.name)}</label>
      <input type="number" class="form-control form-control-sm sm-num" value="${slot}" disabled aria-label="Slot on ${esc(lock.name)}">
      <span class="sm-hint">${adopt ? 'rewrite once' : 'already there'}</span>
    </div>
    ${others.map((l) => {
      const t = d.targets[l.lock_id];
      return `<div class="d-flex align-items-center gap-2 sm-target">
        <input type="checkbox" class="form-check-input m-0" id="t-${esc(l.lock_id)}" data-act="draft-on" data-lock="${esc(l.lock_id)}" ${t.on ? 'checked' : ''}>
        <label for="t-${esc(l.lock_id)}" class="flex-fill">${esc(l.name)}</label>
        <input id="ts-${esc(l.lock_id)}" type="number" class="form-control form-control-sm sm-num" min="1" max="${l.total_slots}" value="${t.slot}"
          data-act="draft-slot" data-lock="${esc(l.lock_id)}" ${t.on ? '' : 'disabled'} aria-label="Slot on ${esc(l.name)}">
        <span class="sm-hint">${t.on ? esc(slotHint(l.lock_id, t.slot)) : ''}</span>
      </div>`;
    }).join('')}
    <div class="d-flex flex-wrap gap-2 mt-3">
      <button type="button" class="btn sm-btn-import" data-act="${adopt ? 'adopt' : 'import'}">Import as static PIN</button>
      <button type="button" class="btn sm-btn-reserve" data-act="reserve">Reserve</button>
    </div>`;
}

function renderSummary(pv: SlotPreview): string {
  const s = pv.summary;
  const rows: [string, string | number, string][] = [
    ['Static PINs created', s.static_pins_created, ''],
    ['Slots reserved', s.slots_reserved, ''],
    ['Slots cleared', s.slots_cleared, s.slots_cleared ? 'text-danger fw-semibold' : ''],
    ['Reservations removed', s.slots_unreserved, ''],
    ['Lock writes queued', s.lock_writes, s.lock_writes ? 'text-primary fw-semibold' : ''],
    ['Conflicts', s.conflicts, s.conflicts ? 'text-danger fw-semibold' : ''],
    ['Slots not read yet', s.unknown_slots, s.unknown_slots ? 'sm-muted' : ''],
    ['Guest-range slots not free', s.guest_range_issues, s.guest_range_issues ? 'text-warning fw-semibold' : ''],
  ];
  const blocked = s.conflicts > 0 || pv.errors.length > 0;
  const disabled = !hasDecisions() || blocked || st.applying;
  return `<div class="sm-panel">
    <div class="fw-bold mb-2">After applying</div>
    ${rows.map(([label, v, cls]) => `<div class="d-flex justify-content-between sm-sumrow">
      <span>${label}</span><span class="${cls}">${v}</span></div>`).join('')}
    ${pv.errors.map((e) => `<p class="small text-danger mt-2 mb-0">${esc(e)}</p>`).join('')}
    ${s.conflicts ? `<p class="small text-danger mt-2 mb-0">Resolve the red slots in the After view before applying.</p>` : ''}
    <p class="small sm-muted mt-2 mb-0">Imported codes are recorded as already on their lock, so they cause no write.
      Only the writes counted above are queued.</p>
    <div class="d-flex gap-2 mt-3">
      <button type="button" class="btn btn-primary" data-act="apply" ${disabled ? 'disabled' : ''}>
        ${st.applying ? '<span class="spinner-border spinner-border-sm me-1"></span>' : ''}Apply changes</button>
      ${hasDecisions() ? `<button type="button" class="btn btn-outline-secondary" data-act="reset">Discard</button>` : ''}
    </div>
  </div>`;
}

// ---------------------------------------------------------------------------
// Events

function data(el: HTMLElement, k: string): string {
  return el.dataset[k] ?? '';
}

async function onClick(ev: Event): Promise<void> {
  const el = (ev.target as HTMLElement).closest<HTMLElement>('[data-act]');
  if (!el || el.tagName === 'INPUT' || el.tagName === 'SELECT') return;
  const act = data(el, 'act');
  const sel = st.sel;
  switch (act) {
    case 'view':
      st.view = data(el, 'view') as View;
      rerender();
      return;
    case 'pick':
      st.sel = { lockId: data(el, 'lock'), slot: Number(data(el, 'slot')) };
      st.adoptOpen = false;
      st.message = '';
      rerender();
      return;
    case 'scan':
      try {
        await api.scanLock(data(el, 'lock'));
      } catch (e) {
        st.error = (e as Error).message;
      }
      refresh();
      return;
    case 'cancel-scan':
      await api.cancelScan(data(el, 'lock')).catch(() => undefined);
      refresh();
      return;
    case 'clear':
      if (!sel) return;
      st.decisions.clears.push({ lock_id: sel.lockId, slot: sel.slot });
      refreshSoon();
      return;
    case 'clear-retry':
    case 'clear-cancel':
      if (!sel) return;
      try {
        await (act === 'clear-retry' ? api.retryClear(sel.lockId, sel.slot) : api.cancelClear(sel.lockId, sel.slot));
      } catch (e) {
        st.error = (e as Error).message;
      }
      refresh();
      return;
    case 'length-open':
      st.lengthForm = data(el, 'lock');
      rerender();
      return;
    case 'length-cancel':
      st.lengthForm = null;
      rerender();
      return;
    case 'length-apply': {
      const lockId = data(el, 'lock');
      const length = Number((document.getElementById('lenNew') as HTMLSelectElement).value);
      const confirmText = (document.getElementById('lenConfirm') as HTMLInputElement).value;
      const name = lockOf('now', lockId)?.name ?? '';
      if (confirmText.trim() !== name) {
        st.error = `Type the lock's name (${name}) exactly to confirm.`;
        rerender();
        return;
      }
      st.loading = { text: `Changing ${name} to ${length}-digit codes (the lock deletes its codes)`, pct: 30 };
      rerender();
      try {
        await api.changePinLength(lockId, length, confirmText);
        st.lengthForm = null;
        st.error = '';
        st.message = `${name} now uses ${length}-digit codes. Its old codes are deleted; every slot is being re-read, `
          + 'then managed PINs are written again.';
      } catch (e) {
        st.error = (e as Error).message;
      }
      refresh();
      return;
    }
    case 'edit-range':
      st.editRange = true;
      rerender();
      return;
    case 'cancel-range':
      st.editRange = false;
      rerender();
      return;
    case 'save-range': {
      const start = Number((document.getElementById('gr-start') as HTMLInputElement).value);
      const end = Number((document.getElementById('gr-end') as HTMLInputElement).value);
      try {
        await api.setGuestRange(start, end);
        st.editRange = false;
      } catch (e) {
        st.error = (e as Error).message;
      }
      refresh();
      return;
    }
    case 'edit-total':
      st.editTotal = data(el, 'lock');
      rerender();
      return;
    case 'cancel-total':
      st.editTotal = null;
      rerender();
      return;
    case 'save-total': {
      const total = Number((document.getElementById('tot-slots') as HTMLInputElement).value);
      try {
        await api.setTotalSlots(data(el, 'lock'), total);
        st.editTotal = null;
      } catch (e) {
        st.error = (e as Error).message;
      }
      refresh();
      return;
    }
    case 'reserve':
      if (!sel) return;
      st.decisions.reserves.push({ lock_id: sel.lockId, slot: sel.slot });
      refreshSoon();
      return;
    case 'unreserve':
      if (!sel) return;
      st.decisions.unreserves.push({ lock_id: sel.lockId, slot: sel.slot });
      refreshSoon();
      return;
    case 'adopt-open':
      st.adoptOpen = true;
      rerender();
      return;
    case 'import':
    case 'adopt': {
      if (!sel || !st.draft) return;
      const name = st.draft.name.trim();
      if (!name) {
        st.error = 'Give the static PIN a name.';
        rerender();
        return;
      }
      let code: string | undefined;
      if (act === 'adopt') {
        code = (document.getElementById('adoptCode') as HTMLInputElement)?.value.trim();
        const need = lockOf('now', sel.lockId)?.pin_length_source === 'config' ? lockOf('now', sel.lockId)!.pin_length : 0;
        if (!/^\d{4,8}$/.test(code || '') || (need && code!.length !== need)) {
          st.error = need ? `Type the ${need}-digit code that is on the lock.` : 'Type the 4-8 digit code that is on the lock.';
          rerender();
          return;
        }
      }
      st.error = '';
      st.decisions.imports.push({
        name,
        source: { lock_id: sel.lockId, slot: sel.slot },
        code,
        targets: Object.entries(st.draft.targets)
          .filter(([, t]) => t.on)
          .map(([lock_id, t]) => ({ lock_id, slot: t.slot })),
      });
      st.draft = null;
      st.adoptOpen = false;
      refreshSoon();
      return;
    }
    case 'overwrite':
      if (!sel) return;
      st.decisions.allow_overwrite.push({ static_pin_id: data(el, 'pin'), lock_id: sel.lockId });
      refreshSoon();
      return;
    case 'undo':
      if (sel) undoAt(sel.lockId, sel.slot);
      refreshSoon();
      return;
    case 'reset':
      st.decisions = emptyDecisions();
      st.draft = null;
      refreshSoon();
      return;
    case 'apply':
      await apply();
      return;
  }
}

function undoAt(lockId: string, slot: number): void {
  const d = st.decisions;
  const at = (r: { lock_id: string; slot: number }) => r.lock_id === lockId && r.slot === slot;
  d.imports = d.imports.filter((i) => !at(i.source) && !i.targets.some(at));
  d.reserves = d.reserves.filter((r) => !at(r));
  d.unreserves = d.unreserves.filter((r) => !at(r));
  const ids = new Set<string>();
  for (const m of ['now', 'after'] as const) {
    const c = cellOf(m, lockId, slot);
    if (c?.owner?.type === 'static' && c.owner.id) ids.add(c.owner.id);
  }
  d.moves = d.moves.filter((m) => !(m.lock_id === lockId && (ids.has(m.static_pin_id) || m.slot === slot)));
  d.allow_overwrite = d.allow_overwrite.filter((a) => !(a.lock_id === lockId && ids.has(a.static_pin_id)));
  d.clears = d.clears.filter((c) => !at(c));
}

/** Turn calendar guest codes on or off for a lock (after confirming). */
async function onGuestToggle(el: HTMLInputElement): Promise<void> {
  const lockId = data(el, 'lock');
  const lk = st.preview?.now.locks.find((x) => x.lock_id === lockId);
  const name = lk?.name ?? 'this lock';
  const enable = el.checked;
  let ok: boolean;
  if (enable) {
    ok = confirm(`Send calendar guest codes to ${name}?\n\nCurrent and upcoming guests get a slot in the guest range on it, and their codes are written when their stay starts.`);
  } else {
    const guests = (lk?.cells || []).filter((c) => c.kind === 'guest' && c.owner);
    const list = guests.map((c) => `  • slot ${c.slot}: ${c.owner!.name}`).join('\n');
    ok = confirm(`Stop sending guest codes to ${name}?\n\n${guests.length
      ? `These guest codes are cleared from the lock now:\n${list}`
      : 'It has no guest codes right now.'}\n\nNew guests won't get a code on this lock.`);
  }
  if (!ok) {
    el.checked = !enable;
    return;
  }
  st.busyGuest = lockId;
  rerender();
  try {
    const res = await api.setGuestEnabled(lockId, enable);
    st.message = enable
      ? `Guest codes on for ${name}${res.assigned ? `: ${res.assigned} guest PIN${res.assigned === 1 ? '' : 's'} assigned` : ''}.`
      : `Guest codes off for ${name}${res.removing?.length ? `: clearing ${res.removing.length} slot${res.removing.length === 1 ? '' : 's'}` : ''}.`;
  } catch (e) {
    st.error = (e as Error).message;
  }
  st.busyGuest = null;
  refresh();
  return;
}

function onChange(ev: Event): void {
  const el = ev.target as HTMLInputElement;
  const act = el.dataset.act;
  if (act === 'reveal') {
    st.reveal = el.checked;
    refresh();
  } else if (act === 'guest-toggle') {
    onGuestToggle(el);
  } else if (act === 'draft-on' && st.draft) {
    st.draft.targets[el.dataset.lock!].on = el.checked;
    rerender();
  } else if (act === 'move' && st.sel && el.value) {
    st.decisions.moves = st.decisions.moves.filter((m) => !(m.static_pin_id === el.dataset.pin && m.lock_id === st.sel!.lockId));
    st.decisions.moves.push({ static_pin_id: el.dataset.pin!, lock_id: st.sel.lockId, slot: Number(el.value) });
    refreshSoon();
  } else if (act === 'draft-slot') {
    rerender();
  }
}

function onInput(ev: Event): void {
  const el = ev.target as HTMLInputElement;
  const act = el.dataset.act;
  if (act === 'draft-name' && st.draft) {
    st.draft.name = el.value;
  } else if (act === 'draft-slot' && st.draft) {
    st.draft.targets[el.dataset.lock!].slot = Number(el.value);
  }
}

async function apply(): Promise<void> {
  if (!st.preview) return;
  if (st.decisions.clears.length) {
    const lines = st.decisions.clears.map((c) => {
      const lk = lockOf('now', c.lock_id);
      const cell = cellOf('now', c.lock_id, c.slot);
      const what = cell?.kind === 'static' ? `static PIN “${cell.owner?.name}” (removed from this lock)`
        : cell?.lock_state === 'hidden' ? 'hidden code (can\'t be recovered)'
          : 'code the add-on doesn\'t manage';
      return `• ${lk?.name ?? c.lock_id}, slot ${c.slot}: ${what}`;
    });
    if (!window.confirm(`Clear ${lines.length} slot${lines.length === 1 ? '' : 's'}? The codes are deleted from the locks.\n\n${lines.join('\n')}`)) {
      return;
    }
  }
  st.applying = true;
  rerender();
  try {
    const res = await api.applySlotMap(st.decisions, st.preview.fingerprint);
    const s = res.summary;
    st.decisions = emptyDecisions();
    st.sel = null;
    st.draft = null;
    st.message = `Applied: ${s.static_pins_created} static PIN(s) created, ${s.slots_reserved} slot(s) reserved, `
      + `${s.slots_cleared} slot(s) cleared, `
      + `${s.lock_writes} lock write(s) queued.`;
    st.view = 'now';
  } catch (e) {
    if (e instanceof ApiRequestError && e.status === 409) {
      st.error = e.body?.error === 'stale'
        ? 'The locks changed since this preview (a scan or sync updated them). Check the After view again, then apply.'
        : e.message;
    } else {
      st.error = (e as Error).message;
    }
  } finally {
    st.applying = false;
  }
  await refresh();
}
