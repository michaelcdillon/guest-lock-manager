/**
 * Page Handlers Service
 * 
 * Registers global functions and initializes page-specific event handlers.
 * This bridges the gap between inline HTML event handlers and ES modules.
 */

import { Modal } from 'bootstrap';
import { api } from './api';
import { renderPinCards, pinsBusy } from '../components/static-pin-list';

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
    });

    hideModal('addCalendarModal');
    location.reload();
  } catch (error) {
    alert('Error: ' + (error instanceof Error ? error.message : 'Failed to add calendar'));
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

function editLock(id: string, name: string, totalSlots: number, guestSlots: number, staticSlots: number): void {
  (document.getElementById('editLockId') as HTMLInputElement).value = id;
  (document.getElementById('lockName') as HTMLInputElement).value = name;
  (document.getElementById('totalSlots') as HTMLInputElement).value = String(totalSlots || 0);
  (document.getElementById('guestSlots') as HTMLInputElement).value = String(guestSlots);
  (document.getElementById('staticSlots') as HTMLInputElement).value = String(staticSlots);
  showModal('editLockModal');
}

async function saveLock(): Promise<void> {
  const id = (document.getElementById('editLockId') as HTMLInputElement).value;
  const name = (document.getElementById('lockName') as HTMLInputElement).value;
  const totalSlots = parseInt((document.getElementById('totalSlots') as HTMLInputElement).value, 10);
  const guestSlots = parseInt((document.getElementById('guestSlots') as HTMLInputElement).value, 10);
  const staticSlots = parseInt((document.getElementById('staticSlots') as HTMLInputElement).value, 10);

  if (!Number.isFinite(totalSlots) || !Number.isFinite(guestSlots) || !Number.isFinite(staticSlots)) {
    alert('Please provide valid numbers for slots.');
    return;
  }

  if (guestSlots + staticSlots > totalSlots) {
    alert('Guest slots + Static slots cannot exceed Total slots.');
    return;
  }

  try {
    await api.updateLock(id, { name, total_slots: totalSlots, guest_slots: guestSlots, static_slots: staticSlots });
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

function setLockChecks(lockIds: string[] | null): void {
  document.querySelectorAll<HTMLInputElement>('.lock-check').forEach(cb => {
    cb.checked = lockIds === null ? true : lockIds.includes(cb.value);
  });
}

function showAddPinModal(): void {
  (document.getElementById('pinModalTitle') as HTMLElement).textContent = 'Add Static PIN';
  (document.getElementById('pinForm') as HTMLFormElement).reset();
  (document.getElementById('pinId') as HTMLInputElement).value = '';
  (document.getElementById('scheduleSection') as HTMLElement).style.display = 'block';
  // New PINs default to every lock; the user can untick any.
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
  (document.getElementById('pinSlot') as HTMLInputElement).value = String(pin.slot_number ?? 1);
  (document.getElementById('alwaysActive') as HTMLInputElement).checked = pin.always_active;
  (document.getElementById('scheduleSection') as HTMLElement).style.display = pin.always_active ? 'none' : 'block';
  setLockChecks(pin.lock_ids || []);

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
  const slotNumber = parseInt((document.getElementById('pinSlot') as HTMLInputElement).value, 10);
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
  if (!Number.isFinite(slotNumber) || slotNumber <= 0) {
    alert('Slot number must be a positive number.');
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
    slot_number: slotNumber,
    schedules,
    lock_ids: lockIds,
  };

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
  (window as any).deleteCalendar = deleteCalendar;

  // Lock handlers
  (window as any).discoverLocks = discoverLocks;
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

  // Page-specific initialization
  switch (pageName) {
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

