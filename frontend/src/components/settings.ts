/**
 * Settings Component
 * 
 * System configuration and preferences.
 */

import { api, pinLengthText, type Lock, type Settings as SettingsType } from '../services/api';
import { NotificationSettingsCard } from './notification-settings';
import { TokenSettingsCard } from './token-settings';

/**
 * Render the settings page.
 */
export async function Settings(): Promise<string> {
  let settings: SettingsType | null = null;
  let error: string | null = null;

  let locks: Lock[] = [];
  try {
    [settings, locks] = await Promise.all([api.getSettings(), api.getLocks().catch(() => [] as Lock[])]);
  } catch (e) {
    error = e instanceof Error ? e.message : 'Failed to load settings';
  }

  if (error || !settings) {
    return `
      <div class="alert alert-danger">
        <h4>Couldn't load settings</h4>
        <p>${error || 'Unknown error'}</p>
      </div>
    `;
  }

  return `
    <div class="settings">
      <div class="d-flex justify-content-between align-items-center mb-4">
        <h1>Settings</h1>
      </div>

      <div class="row g-4">
        <!-- PIN length -->
        <div class="col-lg-6">
          <div class="card">
            <div class="card-header">PIN length</div>
            <div class="card-body">
              <form id="pinSettingsForm">
                <div class="row mb-3">
                  <div class="col-6">
                    <label class="form-label" for="minPinLength">Minimum guest PIN length</label>
                    <select class="form-select" id="minPinLength">
                      ${[4, 5, 6, 7, 8].map(n => `
                        <option value="${n}" ${settings.min_pin_length === String(n) ? 'selected' : ''}>
                          ${n} digits
                        </option>
                      `).join('')}
                    </select>
                  </div>
                  <div class="col-6">
                    <label class="form-label" for="maxPinLength">Maximum guest PIN length</label>
                    <select class="form-select" id="maxPinLength">
                      ${[4, 5, 6, 7, 8].map(n => `
                        <option value="${n}" ${settings.max_pin_length === String(n) ? 'selected' : ''}>
                          ${n} digits
                        </option>
                      `).join('')}
                    </select>
                  </div>
                </div>
                <p class="form-text">
                  Used for generated guest PINs only when no lock reports its PIN length.
                  A lock with a <em>User Code PIN Length</em> setting (most Schlage/Allegion locks) only accepts
                  codes of exactly that length. Guest codes use the shortest length among your locks (at least 4),
                  and the check-in day + phone method pads the phone last 4 to that length (the phone last 4 only method does not). Static and custom PINs must
                  match each lock's length too. Locks using fewer than 4 digits get no PINs from the add-on.
                </p>
                ${locks.length ? `
                <div class="small">
                  <div class="fw-semibold mb-1">Lock PIN lengths</div>
                  <p class="mb-1">${locks[0]?.guest_pin_length
                    ? `Guest codes are <strong>${locks[0].guest_pin_length} digits</strong>: the shortest length used by your locks. Every guest gets one code for all locks; a lock using a different length gets no guest PINs until you change its PIN length (Locks → Lock PIN management).`
                    : 'No lock reports a PIN length yet, so guest codes use the range above.'}</p>
                  <ul class="mb-0">
                    ${locks.map(l => `<li>${escapeHtml(l.name)}: ${escapeHtml(pinLengthText(l))}${l.pin_length_source === 'config' ? ' (lock setting)' : ''}${
                      l.static_eligible === false ? ' <span class="badge bg-danger">no guest or static PINs</span>'
                      : l.guest_eligible === false ? ' <span class="badge bg-warning text-dark">no guest PINs</span>' : ''}</li>`).join('')}
                  </ul>
                </div>` : ''}
              </form>
            </div>
          </div>
        </div>

        <!-- Timing Configuration -->
        <div class="col-lg-6">
          <div class="card">
            <div class="card-header">Timing</div>
            <div class="card-body">
              <form id="timingSettingsForm">
                <div class="row mb-3">
                  <div class="col-6">
                    <label class="form-label" for="checkinTime">Default check-in time</label>
                    <input type="time" class="form-control" id="checkinTime" 
                           value="${settings.checkin_time}">
                  </div>
                  <div class="col-6">
                    <label class="form-label" for="checkoutTime">Default checkout time</label>
                    <input type="time" class="form-control" id="checkoutTime" 
                           value="${settings.checkout_time}">
                  </div>
                </div>
                <div class="form-text mb-3">A guest's code works from check-in on the arrival day until checkout on the
                  departure day. Give one guest an early check-in or late checkout on the Guests page. Changes here
                  apply to existing bookings at their calendar's next sync.</div>
                <div class="mb-3">
                  <label class="form-label" for="syncInterval">Default sync interval</label>
                  <select class="form-select" id="syncInterval">
                    ${[15, 30, 60, 120].map(n => `
                      <option value="${n}" ${settings.default_sync_interval_min === String(n) ? 'selected' : ''}>
                        Every ${n} minutes
                      </option>
                    `).join('')}
                  </select>
                </div>
              </form>
            </div>
          </div>
        </div>

        <!-- Battery Efficiency -->
        <div class="col-lg-6">
          <div class="card">
            <div class="card-header">Battery efficiency</div>
            <div class="card-body">
              <form id="batterySettingsForm">
                <div class="form-check form-switch mb-3">
                  <input class="form-check-input" type="checkbox" id="batteryMode" 
                         ${settings.battery_efficient_mode === 'true' ? 'checked' : ''}>
                  <label class="form-check-label" for="batteryMode">
                    Battery efficient mode
                  </label>
                </div>
                <p class="form-text">
                  When enabled, PIN updates are batched to minimize lock wake-ups. 
                  This can significantly extend lock battery life.
                </p>
                <div class="mb-3">
                  <label class="form-label" for="batchWindow">Batch window</label>
                  <select class="form-select" id="batchWindow">
                    ${[15, 30, 60, 120].map(n => `
                      <option value="${n}" ${settings.batch_window_seconds === String(n) ? 'selected' : ''}>
                        ${n} seconds
                      </option>
                    `).join('')}
                  </select>
                  <div class="form-text">
                    How long to wait before sending batched PIN updates to locks.
                  </div>
                </div>
              </form>
            </div>
          </div>
        </div>

        <!-- Integrations -->
        <div class="col-lg-6">
          <div class="card">
            <div class="card-header">Integrations</div>
            <div class="card-body">
              <div class="mb-3">
                <div class="d-flex justify-content-between align-items-center mb-2">
                  <span>Home Assistant</span>
                  <span class="badge bg-success">Connected</span>
                </div>
                <p class="form-text mb-0">Required for lock control</p>
              </div>
              <hr>
              <div class="mb-3">
                <div class="d-flex justify-content-between align-items-center mb-2">
                  <span>Z-Wave JS UI</span>
                  <span class="badge bg-secondary" id="zwaveStatus">Detecting…</span>
                </div>
                <label class="form-label" for="zwaveWsUrl">WebSocket URL</label>
                <input type="text" class="form-control" id="zwaveWsUrl"
                  value="${escapeHtml(settings.zwave_js_ui_ws_url_from_option ? (settings.zwave_js_ui_ws_url_effective ?? '') : (settings.zwave_js_ui_ws_url || ''))}"
                  placeholder="Automatic"
                  ${settings.zwave_js_ui_ws_url_from_option ? 'disabled' : ''}>
                <div class="form-text">
                  ${settings.zwave_js_ui_ws_url_from_option
                    ? 'Set in the add-on configuration (<code>zwave_js_ui_ws_url</code>); clear it there and restart the add-on to change it here or use automatic discovery.'
                    : 'Leave blank to find the Z-Wave JS server automatically. Set a full websocket URL (for example <code>ws://host:3000</code>) only if Home Assistant\'s Z-Wave JS integration doesn\'t use the server you want.'}
                  ${settings.zwave_js_ui_ws_url_effective
                    ? `<br>In use: <code>${escapeHtml(settings.zwave_js_ui_ws_url_effective)}</code> (${settings.zwave_js_ui_ws_url_auto ? 'discovered' : 'configured'}, ${settings.zwave_connected ? 'connected' : 'not connected'})`
                    : ''}
                </div>
                <p class="form-text mb-0">Direct Z-Wave communication for battery efficiency</p>
              </div>
              <hr>
              <div class="mb-0">
                <div class="d-flex justify-content-between align-items-center mb-2">
                  <span>Zigbee2MQTT</span>
                  <span class="badge bg-secondary" id="zigbeeStatus">Detecting…</span>
                </div>
                <p class="form-text mb-0">Direct Zigbee communication for battery efficiency</p>
              </div>
            </div>
          </div>
        </div>

        ${NotificationSettingsCard()}
        ${TokenSettingsCard()}
      </div>

      <!-- Save Button -->
      <div class="mt-4 d-flex justify-content-end">
        <button class="btn btn-primary btn-lg" onclick="saveSettings()">
          Save Settings
        </button>
      </div>
    </div>
  `;
}


function escapeHtml(s: string): string {
  return s.replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c] as string));
}
