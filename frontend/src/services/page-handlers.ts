/**
 * Page Handlers Service
 * 
 * Registers global functions and initializes page-specific event handlers.
 * This bridges the gap between inline HTML event handlers and ES modules.
 */

import { initSlotMap, stopSlotMap } from '../components/slot-map';
import { startLockStatus, stopLockStatus } from '../components/lock-status';
import { initGuests, stopGuests } from '../components/guest-list';
import { initNotificationSettings } from '../components/notification-settings';
import { initTokenSettings } from '../components/token-settings';
import { initDashboard, stopDashboard } from '../components/dashboard';
import { refreshLock, refreshLockRows, toggleLockDetails } from '../components/lock-list';
import { Modal } from 'bootstrap';
import { api, CODE_METHODS, type CodeMethod } from './api';
import { renderPinCards, pinsBusy, verifyResults } from '../components/static-pin-list';

// Store modal instances for reuse
const modals = new Map<string, Modal>();

/**
 * Get or create a Bootstrap Modal instance.
 */
function getModal(id: string): Modal | null {
  const element = document.getElementById(id);
  if (!element) return null;

  if (!modals.has(id)) {
    modals.set(id, new Modal(element));
  }
  return modals.get(id)!;
}

/**
 * Show a modal by ID.
 */
function showModal(id: string): void {
  const modal = getModal(id);
  if (modal) modal.show();
}

/**
 * Hide a modal by ID.
 */
function hideModal(id: string): void {
  const modal = getModal(id);
  if (modal) modal.hide();
}

// ============================================================================
// Calendar Page Handlers
// ============================================================================

function showAddCalendarModal(): void {
  const form = document.getElementById('addCalendarForm') as HTMLFormElement | null;
  if (form) form.reset();
  showModal('addCalendarModal');
}

async function submitAddCalendar(): Promise<void> {
  const name = (document.getElementById('calendarName') as HTMLInputElement).value;
  const url = (document.getElementById('calendarUrl') as HTMLInputElement).value;
  const interval = parseInt((document.getElementById('syncInterval') as HTMLSelectElement).value);

  try {
    await api.createCalendar({
      name,
      url,
      sync_interval_min: interval,
      enabled: true,
      code_method: (document.getElementById('calendarCodeMethod') as HTMLSelectElement).value as CodeMethod,
    });

    hideModal('addCalendarModal');
    location.reload();
  } catch (error) {
    alert('Error: ' + (error instanceof Error ? error.message : 'Failed to add calendar'));
  }
}

async function setCalendarCodeMethod(id: string, method: string): Promise<void> {
  const label = CODE_METHODS.find((m) => m.value === method)?.label ?? method;
  if (!confirm(`Use "${label}" for this calendar's guest codes?\n\nBookings that haven't checked in get new codes now (codes you set by hand stay). Guests staying now keep theirs.`)) {
    location.reload();
    return;
  }
  try {
    const r = await api.setCalendarCodeMethod(id, method as CodeMethod);
    if (r.sync_error) alert('Saved, but the sync failed: ' + r.sync_error);
    location.reload();
  } catch (error) {
    alert('Error: ' + (error instanceof Error ? error.message : 'Failed to change guest codes'));
    location.reload();
  }
}

async function syncCalendar(id: string): Promise<void> {
  const btn = event?.target as HTMLButtonElement;
  if (btn) {
    btn.disabled = true;
    btn.innerHTML = '<span class="spinner-border spinner-border-sm"></span> Syncing...';
  }

  try {
    await api.syncCalendar(id);
    location.reload();
  } catch (error) {
    alert('Sync failed: ' + (error instanceof Error ? error.message : 'Unknown error'));
    if (btn) {
      btn.disabled = false;
      btn.textContent = 'Sync Now';
    }
  }
}

async function deleteCalendar(id: string, name: string): Promise<void> {
  if (!confirm(`Delete calendar "${name}"? This will also remove all associated guest PINs.`)) {
    return;
  }

  try {
    await api.deleteCalendar(id);
    location.reload();
  } catch (error) {
    alert('Delete failed: ' + (error instanceof Error ? error.message : 'Unknown error'));
  }
}

// ============================================================================
// Lock Page Handlers
// ============================================================================

async function discoverLocks(): Promise<void> {
  const btn = event?.target as HTMLButtonElement;
  if (btn) {
    btn.disabled = true;
    btn.innerHTML = '<span class="spinner-border spinner-border-sm"></span> Discovering...';
  }

  try {
    await api.discoverLocks();
    location.reload();
  } catch (error) {
    alert('Discovery failed: ' + (error instanceof Error ? error.message : 'Unknown error'));
    if (btn) {
      btn.disabled = false;
      btn.textContent = '🔍 Discover Locks';
    }
  }
}

function editLock(id: string, name: string): void {
  (document.getElementById('editLockId') as HTMLInputElement).value = id;
  (document.getElementById('lockName') as HTMLInputElement).value = name;
  showModal('editLockModal');
}

async function saveLock(): Promise<void> {
  const id = (document.getElementById('editLockId') as HTMLInputElement).value;
  const name = (document.getElementById('lockName') as HTMLInputElement).value.trim();
  if (!name) {
    alert('Please enter a name.');
    return;
  }
  try {
    await api.updateLock(id, { name });
    hideModal('editLockModal');
    location.reload();
  } catch (error) {
    alert('Error: ' + (error instanceof Error ? error.message : 'Failed to update lock'));
  }
}

async function deleteLock(id: string, name: string): Promise<void> {
  if (!confirm(`Remove lock "${name}" from management?`)) {
    return;
  }

  try {
    await api.deleteLock(id);
    location.reload();
  } catch (error) {
    alert('Delete failed: ' + (error instanceof Error ? error.message : 'Unknown error'));
  }
}

// ============================================================================
// Static PIN Page Handlers
// ============================================================================

/** Slots already in use per lock (from the last suggestion), with why. */
let slotTaken: Record<string, Record<string, string>> = {};
let editingPinId = '';

function setLockChecks(lockIds: string[] | null, slots: Record<string, number> = {}): void {
  document.querySelectorAll<HTMLInputElement>('.lock-check').forEach(cb => {
    cb.checked = lockIds === null ? !cb.disabled : lockIds.includes(cb.value);
  });
  document.querySelectorAll<HTMLInputElement>('.lock-slot').forEach(inp => {
    const lockId = inp.dataset.lock!;
    inp.value = slots[lockId] ? String(slots[lockId]) : '';
    inp.dataset.dirty = slots[lockId] ? '1' : '';
    const note = document.getElementById(`slotnote-${lockId}`);
    if (note) note.textContent = '';
  });
  slotTaken = {};
  syncSlotInputs();
}

/** Enable slot inputs for ticked locks and fetch suggestions for them. */
async function syncSlotInputs(): Promise<void> {
  const ids: string[] = [];
  document.querySelectorAll<HTMLInputElement>('.lock-check').forEach(cb => {
    const inp = document.getElementById(`slot-${cb.value}`) as HTMLInputElement | null;
    if (!inp) return;
    inp.disabled = !cb.checked;
    if (cb.checked) ids.push(cb.value);
    else {
      const note = document.getElementById(`slotnote-${cb.value}`);
      if (note) note.textContent = '';
    }
  });
  if (!ids.length) return;
  try {
    const sugg = await api.suggestStaticSlots(ids, editingPinId || undefined);
    for (const sg of sugg) {
      slotTaken[sg.lock_id] = sg.taken || {};
      const inp = document.getElementById(`slot-${sg.lock_id}`) as HTMLInputElement | null;
      if (!inp || inp.disabled) continue;
      if (!inp.dataset.dirty && sg.slot) inp.value = String(sg.slot);
      checkSlotInput(inp, sg.note || (sg.current ? '' : inp.dataset.dirty ? '' : 'Suggested: first free slot outside the guest range'));
    }
  } catch (e) {
    console.warn('Slot suggestions failed', e);
  }
}

/** Flag a slot that's taken or in the guest range. */
function checkSlotInput(inp: HTMLInputElement, fallback = ''): void {
  const lockId = inp.dataset.lock!;
  const note = document.getElementById(`slotnote-${lockId}`);
  if (!note) return;
  const n = Number(inp.value);
  const gs = Number(inp.dataset.gs), ge = Number(inp.dataset.ge);
  let msg = '', warn = false;
  if (inp.value && (!Number.isInteger(n) || n < 1 || n > Number(inp.max))) {
    msg = `Pick a slot from 1 to ${inp.max}`; warn = true;
  } else if (n && gs && n >= gs && n <= ge) {
    msg = `Slot ${n} is in the guest range (${gs}–${ge})`; warn = true;
  } else if (n && slotTaken[lockId]?.[String(n)]) {
    msg = `Slot ${n} is taken: ${slotTaken[lockId][String(n)]}`; warn = true;
  } else {
    msg = fallback;
  }
  note.textContent = msg;
  note.classList.toggle('text-warning', warn);
}

let slotListenersBound = false;
function bindSlotListeners(): void {
  if (slotListenersBound) return;
  slotListenersBound = true;
  document.addEventListener('change', (e) => {
    if ((e.target as HTMLElement).classList?.contains('lock-check')) syncSlotInputs();
  });
  document.addEventListener('input', (e) => {
    const t = e.target as HTMLInputElement;
    if (t.classList?.contains('lock-slot')) {
      t.dataset.dirty = '1';
      checkSlotInput(t);
    }
  });
}

function showAddPinModal(): void {
  (document.getElementById('pinModalTitle') as HTMLElement).textContent = 'Add Static PIN';
  (document.getElementById('pinForm') as HTMLFormElement).reset();
  (document.getElementById('pinId') as HTMLInputElement).value = '';
  (document.getElementById('scheduleSection') as HTMLElement).style.display = 'block';
  // New PINs default to every lock; the user can untick any.
  editingPinId = '';
  bindSlotListeners();
  setLockChecks(null);
  showModal('pinModal');
}

interface Schedule {
  day_of_week: number;
  start_time: string;
  end_time: string;
}

function findStaticPin(id: string): import('./api').StaticPin | undefined {
  const pins: import('./api').StaticPin[] = (window as any).__staticPins || [];
  return pins.find(p => p.id === id);
}

function editPin(id: string): void {
  const pin = findStaticPin(id);
  if (!pin) {
    alert('PIN not found; reload the page.');
    return;
  }
  (document.getElementById('pinForm') as HTMLFormElement).reset();
  (document.getElementById('pinModalTitle') as HTMLElement).textContent = 'Edit Static PIN';
  (document.getElementById('pinId') as HTMLInputElement).value = pin.id;
  (document.getElementById('pinName') as HTMLInputElement).value = pin.name;
  (document.getElementById('pinCode') as HTMLInputElement).value = pin.pin_code;
  (document.getElementById('alwaysActive') as HTMLInputElement).checked = pin.always_active;
  (document.getElementById('scheduleSection') as HTMLElement).style.display = pin.always_active ? 'none' : 'block';
  editingPinId = pin.id;
  bindSlotListeners();
  const slots: Record<string, number> = {};
  (pin.locks || []).forEach(l => { slots[l.lock_id] = l.slot_number; });
  setLockChecks(pin.lock_ids || [], slots);

  document.querySelectorAll<HTMLInputElement>('.day-check').forEach(cb => cb.checked = false);
  (pin.schedules || []).forEach(s => {
    (document.getElementById('day' + s.day_of_week) as HTMLInputElement).checked = true;
    (document.getElementById('start' + s.day_of_week) as HTMLInputElement).value = s.start_time;
    (document.getElementById('end' + s.day_of_week) as HTMLInputElement).value = s.end_time;
  });

  showModal('pinModal');
}

async function savePin(): Promise<void> {
  const id = (document.getElementById('pinId') as HTMLInputElement).value;
  const name = (document.getElementById('pinName') as HTMLInputElement).value.trim();
  const code = (document.getElementById('pinCode') as HTMLInputElement).value.trim();
  const alwaysActive = (document.getElementById('alwaysActive') as HTMLInputElement).checked;
  const lockIds = Array.from(document.querySelectorAll<HTMLInputElement>('.lock-check:checked')).map(cb => cb.value);

  if (!name) {
    alert('Name is required.');
    return;
  }
  if (!/^[0-9]{4,8}$/.test(code)) {
    alert('PIN code must be 4-8 digits.');
    return;
  }
  // Locks with a User Code PIN Length setting reject codes of any other length.
  const wrongLength = Array.from(document.querySelectorAll<HTMLInputElement>('.lock-check:checked'))
    .filter(cb => Number(cb.dataset.pinLength) > 0 && Number(cb.dataset.pinLength) !== code.length)
    .map(cb => `${cb.dataset.name} only accepts ${cb.dataset.pinLength}-digit codes`);
  if (wrongLength.length) {
    alert(`This code has ${code.length} digits:\n${wrongLength.join('\n')}`);
    return;
  }
  const lockSlots: { lock_id: string; slot_number: number }[] = [];
  const badSlots: string[] = [];
  for (const id of lockIds) {
    const inp = document.getElementById(`slot-${id}`) as HTMLInputElement | null;
    const n = Number(inp?.value);
    const name = (document.getElementById(`lock-${id}`) as HTMLInputElement | null)?.dataset.name || id;
    if (!inp || !Number.isInteger(n) || n < 1 || n > Number(inp.max)) badSlots.push(`${name}: pick a slot from 1 to ${inp?.max ?? '?'}`);
    else lockSlots.push({ lock_id: id, slot_number: n });
  }
  if (badSlots.length) {
    alert(badSlots.join('\n'));
    return;
  }

  const schedules: Schedule[] = [];
  if (!alwaysActive) {
    document.querySelectorAll<HTMLInputElement>('.day-check:checked').forEach(cb => {
      const day = parseInt(cb.dataset.day || '0', 10);
      schedules.push({
        day_of_week: day,
        start_time: (document.getElementById('start' + day) as HTMLInputElement).value,
        end_time: (document.getElementById('end' + day) as HTMLInputElement).value,
      });
    });
    if (schedules.length === 0) {
      alert('Pick at least one day, or tick Always Active.');
      return;
    }
  }

  if (lockIds.length === 0 && !confirm('This PIN is not assigned to any lock, so it will not be programmed anywhere. Save anyway?')) {
    return;
  }

  const data: Partial<import('./api').StaticPin> = {
    name,
    pin_code: code,
    always_active: alwaysActive,
    schedules,
    lock_ids: lockIds,
  };
  // Per-lock slots (the server checks each for conflicts).
  (data as any).locks = lockSlots;

  try {
    if (id) {
      await api.updateStaticPin(id, data);
    } else {
      await api.createStaticPin({ ...data, enabled: true });
    }
    hideModal('pinModal');
    location.reload();
  } catch (error) {
    alert('Error: ' + (error instanceof Error ? error.message : 'Failed to save PIN'));
  }
}

async function togglePin(id: string, enabled: boolean): Promise<void> {
  try {
    await api.updateStaticPin(id, { enabled });
  } catch (error) {
    alert('Failed to update PIN: ' + (error instanceof Error ? error.message : 'Unknown error'));
    location.reload();
  }
}

async function deletePin(id: string): Promise<void> {
  const pin = findStaticPin(id);
  const name = pin?.name ?? 'this PIN';
  const locks = (pin?.locks || []).map(l => `  • ${l.lock_name} (slot ${l.slot_number})`).join('\n');
  const msg = locks
    ? `Delete static PIN "${name}"?\n\nIts code will be cleared from:\n${locks}\n\nThe card stays, blurred, until every lock confirms.`
    : `Delete static PIN "${name}"? It isn't on any lock.`;
  if (!confirm(msg)) {
    return;
  }

  try {
    await api.deleteStaticPin(id);
    await refreshStaticPins();
  } catch (error) {
    alert('Delete failed: ' + (error instanceof Error ? error.message : 'Unknown error'));
  }
}

/** Read a static PIN's slots back from its locks and show what each holds. */
async function verifyPin(id: string): Promise<void> {
  const btn = document.getElementById(`verify-btn-${id}`) as HTMLButtonElement | null;
  if (btn) {
    btn.disabled = true;
    btn.innerHTML = '<span class="spinner-border spinner-border-sm"></span> Checking…';
  }
  try {
    const results = await api.verifyStaticPin(id);
    for (const r of results) verifyResults.set(`${id}|${r.lock_id}`, r);
  } catch (error) {
    alert('Check failed: ' + (error instanceof Error ? error.message : 'Unknown error'));
  }
  await refreshStaticPins();
}

/** Write a static PIN to a lock again after a check found it wrong. */
async function rewritePin(id: string, lockId: string, lockName: string, slot: number): Promise<void> {
  const pin = findStaticPin(id);
  if (!confirm(`Re-write "${pin?.name ?? 'this PIN'}" to ${lockName} slot ${slot}?\n\nWhatever is in that slot now is replaced.`)) {
    return;
  }
  try {
    await api.rewriteStaticPin(id, lockId);
    verifyResults.delete(`${id}|${lockId}`);
    await refreshStaticPins();
  } catch (error) {
    alert('Re-write failed: ' + (error instanceof Error ? error.message : 'Unknown error'));
  }
}

async function retryPin(id: string): Promise<void> {
  try {
    await api.retryStaticPin(id);
    await refreshStaticPins();
  } catch (error) {
    alert('Retry failed: ' + (error instanceof Error ? error.message : 'Unknown error'));
  }
}

async function forceDeletePin(id: string): Promise<void> {
  const name = findStaticPin(id)?.name ?? 'this PIN';
  if (!confirm(`Remove "${name}" without clearing it from the locks?\n\nIts code may stay on the lock(s) until you clear it there.`)) {
    return;
  }
  try {
    await api.deleteStaticPin(id, true);
    await refreshStaticPins();
  } catch (error) {
    alert('Remove failed: ' + (error instanceof Error ? error.message : 'Unknown error'));
  }
}

// Live refresh of the static PIN cards: every 2s while lock work is in
// progress, every 10s otherwise. Only the cards are re-rendered, so an open
// modal is left alone.
let pinPollTimer: number | null = null;
let lastPinsJson = '';

function stopPinPolling(): void {
  if (pinPollTimer !== null) {
    window.clearTimeout(pinPollTimer);
    pinPollTimer = null;
  }
}

async function refreshStaticPins(): Promise<void> {
  const container = document.getElementById('pinCards');
  let busy = false;
  try {
    const pins = await api.getStaticPins();
    busy = pinsBusy(pins);
    const json = JSON.stringify(pins);
    if (json !== lastPinsJson) {
      const hadPins = ((window as any).__staticPins || []).length > 0;
      lastPinsJson = json;
      (window as any).__staticPins = pins;
      if (!container || (pins.length === 0) !== !hadPins) {
        // Switching between the empty state and the card grid: re-render the page.
        location.reload();
        return;
      }
      container.innerHTML = renderPinCards(pins);
    }
  } catch {
    // Keep polling; the connection badge shows outages.
  }
  stopPinPolling();
  if (document.getElementById('pinCards') || document.querySelector('.static-pin-list')) {
    pinPollTimer = window.setTimeout(refreshStaticPins, busy ? 2000 : 10000);
  }
}

// ============================================================================
// Settings Page Handlers
// ============================================================================

async function saveSettings(): Promise<void> {
  const settings = {
    min_pin_length: (document.getElementById('minPinLength') as HTMLSelectElement).value,
    max_pin_length: (document.getElementById('maxPinLength') as HTMLSelectElement).value,
    checkin_time: (document.getElementById('checkinTime') as HTMLInputElement).value,
    checkout_time: (document.getElementById('checkoutTime') as HTMLInputElement).value,
    default_sync_interval_min: (document.getElementById('syncInterval') as HTMLSelectElement).value,
    battery_efficient_mode: (document.getElementById('batteryMode') as HTMLInputElement).checked ? 'true' : 'false',
    batch_window_seconds: (document.getElementById('batchWindow') as HTMLSelectElement).value,
    zwave_js_ui_ws_url: (document.getElementById('zwaveWsUrl') as HTMLInputElement)?.value || '',
  };

  try {
    await api.updateSettings(settings);

    // Show success message
    const btn = event?.target as HTMLButtonElement;
    if (btn) {
      const original = btn.textContent;
      btn.textContent = '✓ Saved!';
      btn.classList.add('btn-success');
      btn.classList.remove('btn-primary');

      setTimeout(() => {
        btn.textContent = original;
        btn.classList.remove('btn-success');
        btn.classList.add('btn-primary');
      }, 2000);
    }
  } catch (error) {
    alert('Error: ' + (error instanceof Error ? error.message : 'Failed to save settings'));
  }
}

// ============================================================================
// Register Global Functions
// ============================================================================

/**
 * Initialize page handlers by exposing functions to the global window object.
 * This allows inline onclick handlers to work with ES modules.
 */
export function initializePageHandlers(): void {
  // Calendar handlers
  (window as any).showAddCalendarModal = showAddCalendarModal;
  (window as any).submitAddCalendar = submitAddCalendar;
  (window as any).syncCalendar = syncCalendar;
  (window as any).setCalendarCodeMethod = setCalendarCodeMethod;
  (window as any).deleteCalendar = deleteCalendar;

  // Lock handlers
  (window as any).discoverLocks = discoverLocks;
  (window as any).toggleLockDetails = toggleLockDetails;
  (window as any).refreshLock = refreshLock;
  (window as any).editLock = editLock;
  (window as any).saveLock = saveLock;
  (window as any).deleteLock = deleteLock;

  // Static PIN handlers
  (window as any).showAddPinModal = showAddPinModal;
  (window as any).editPin = editPin;
  (window as any).savePin = savePin;
  (window as any).togglePin = togglePin;
  (window as any).deletePin = deletePin;
  (window as any).retryPin = retryPin;
  (window as any).verifyPin = verifyPin;
  (window as any).rewritePin = rewritePin;
  (window as any).forceDeletePin = forceDeletePin;

  // Settings handlers
  (window as any).saveSettings = saveSettings;

  console.log('Page handlers initialized');
}

/**
 * Initialize page-specific event listeners.
 * Called after page content is loaded.
 */
export function initializePageListeners(pageName: string): void {
  // Clean up old modal instances when changing pages
  modals.forEach((modal) => {
    try {
      modal.dispose();
    } catch {
      // Ignore disposal errors
    }
  });
  modals.clear();
  stopPinPolling();
  stopSlotMap();
  stopLockStatus();
  stopGuests();
  stopDashboard();

  // Page-specific initialization
  switch (pageName) {
    case 'slot-map':
      initSlotMap();
      break;

    case 'guests':
      initGuests();
      break;

    case 'dashboard':
      initDashboard();
      break;

    case 'locks':
      startLockStatus(refreshLockRows);
      break;

    case 'static-pins':
      lastPinsJson = JSON.stringify((window as any).__staticPins || []);
      pinPollTimer = window.setTimeout(refreshStaticPins, 2000);
      // Set up always-active toggle
      const alwaysActiveCheckbox = document.getElementById('alwaysActive');
      if (alwaysActiveCheckbox) {
        alwaysActiveCheckbox.addEventListener('change', function(this: HTMLInputElement) {
          const section = document.getElementById('scheduleSection');
          if (section) {
            section.style.display = this.checked ? 'none' : 'block';
          }
        });
      }
      break;

    case 'settings':
      initNotificationSettings();
      initTokenSettings();
      // Check integration status
      api.getStatus().then(status => {
        const zwaveStatus = document.getElementById('zwaveStatus');
        const zigbeeStatus = document.getElementById('zigbeeStatus');

        if (zwaveStatus) {
          zwaveStatus.textContent = status.zwave_js_ui_available ? 'Available' : 'Not Found';
          zwaveStatus.className = 'badge ' + (status.zwave_js_ui_available ? 'bg-success' : 'bg-secondary');
        }

        if (zigbeeStatus) {
          zigbeeStatus.textContent = status.zigbee2mqtt_available ? 'Available' : 'Not Found';
          zigbeeStatus.className = 'badge ' + (status.zigbee2mqtt_available ? 'bg-success' : 'bg-secondary');
        }
      }).catch(() => {
        // Ignore status check errors
      });
      break;
  }
}

