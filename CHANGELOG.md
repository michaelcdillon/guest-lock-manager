# Changelog

## 0.5.0

### Changed

- The app is now called Key Desk (formerly Guest Lock PIN Manager). Updating keeps settings, codes, calendars and API tokens; nothing needs to be reinstalled.
- New app, sidebar and browser tab icons.

## 0.4.0

### Changed

- The interface follows Home Assistant's design language: Home Assistant's default light and dark colors (following the device's light/dark setting), the Roboto font, a 56px top bar with tabs, 12px cards with a divider border and no shadow, pill-shaped buttons, and Home Assistant-style alerts, badges, switches, dialogs and toasts. Toasts now appear at the bottom of the page.
- Roboto is bundled with the add-on; the interface no longer loads fonts from Google.
- Wording follows Home Assistant's guidelines: sentence case for titles, labels and buttons (for example "Lock PIN management", "Discover locks"), "Home Assistant" instead of "HA", and error messages that say what failed and what to do.

### Fixed

- Opening a page while another was still loading could show one page's content with another page's tab highlighted.

## 0.3.1

### Fixed

- The status check on the Settings page no longer opens a separate connection to Z-Wave JS each time; it uses the shared connection's state. A connection opened only to check an address is closed cleanly, so Z-Wave JS no longer logs an abnormal close (1006) for it.
- Home Assistant's entity and device registries are no longer downloaded on every lock write batch (about once a minute). The lock-to-Z-Wave-node map is kept for 15 minutes (1 minute after a failed read) and re-read at once when locks are discovered.

## 0.3.0

### Added

- The Z-Wave JS server address is found automatically when `zwave_js_ui_ws_url` is blank (now the default). Home Assistant's Z-Wave JS integration is asked which server it uses, which covers the Z-Wave JS and Z-Wave JS UI add-ons whatever their hostname; `core-zwave-js:3000` and `localhost:3000` are tried if it can't say. Settings shows the address in use, whether it was discovered or configured, and whether it is connected.
- One websocket connection to Z-Wave JS is kept open and shared by every command and by the lock monitor, instead of a new connection per command. It is kept alive with pings and reconnects on its own, re-discovering the address in automatic mode.

### Fixed

- The Settings page no longer fills an empty Z-Wave JS URL with `ws://localhost:3000`, which saved that address on the next save. Clearing the field now returns to automatic discovery after a restart too.
- A URL set in the add-on configuration is no longer overridden by the Settings page until the next restart.

## 0.2.3

### Fixed

- Failed lock writes are no longer retried every minute. A lock that does not confirm a write is now left alone for a growing pause (5 minutes, 15 minutes, 45 minutes, 2 hours 15 minutes, then every 6 hours), with a single write tried at the end of each pause. Previously a static PIN on a lock that stopped answering was rewritten and read back about once a minute, which drains the lock's batteries. A write the lock refuses (for example a duplicate code) pauses only that slot. Refreshing the lock, retrying a slot clear or rewriting a static PIN tries again at once.
- Writes are read back at most twice instead of three times, and a lock in a pause is not read either.
- The "Not confirming code changes" message shows when the next attempt is due.

## 0.2.2

### Fixed

- A code write is no longer reported as synced when the lock does not confirm it. A Z-Wave lock that has lost its secure session acknowledges writes but ignores them and never answers when the slot is read back; such writes were previously assumed to have worked. They are now marked failed and retried, and the Home Assistant fallback is skipped for them, since it sends the same command without checking.
- Cancelled bookings are no longer listed on the Guests page next to the bookings that replaced them. They are shown with "Show past and cancelled bookings".

### Added

- A "Not confirming code changes" alert on the lock card and on Lock PIN Management for a lock whose recent writes got no answer when read back. The codes on such a lock, and the slots shown for it, may be out of date.

## 0.2.1

### Fixed

- Upcoming stays now move to the new guest slot range when it is changed on Lock PIN Management. Previously a stay that had been given a slot before the change kept it, even outside the new range, and its code could be written over a static PIN in that slot. A stay whose code is not on the lock yet is moved to a free slot in the current range; this also applies when a lock stops taking guest codes. Codes already on a lock and stays in progress are not moved.
- Saving a new guest range reassigns upcoming stays immediately instead of at the next background pass.

## 0.2.0

### Added

- A "Phone last 4 only" guest code method. The code is the last 4 digits of the booking's phone number, with no check-in day added, whatever the lock's code length. It suits locks with longer slots (for example 6 digits) that also accept 4-digit codes. A lock set to accept only one code length refuses it. A booking with no phone number gets a random code.

### Fixed

- "Replace battery soon" and "Replace battery now" alerts no longer remain after the batteries are changed. Many locks never send the report that clears this alert, so it is now hidden while the lock reports a battery level of 50% or more. The "Battery low" alert at 20% or less is unchanged.
- The "Unknown: 254" alert is no longer shown. The value 254 is the Z-Wave code for an unknown event and needs no action.

## 0.1.2

### Fixed

- PINs are now set and cleared on Z-Wave locks whose stored protocol was detected as "unknown". Locks whose entity ID differs from the device name (for example `lock.back_door_2`) were affected: writes were sent to `lock.set_usercode` and `lock.clear_usercode`, which Home Assistant does not provide, and failed with `400: Bad Request`. Any lock with a Z-Wave JS node ID is now written directly through Z-Wave JS UI.
- When a direct Z-Wave write fails, the fallback now uses the Z-Wave JS integration services (`zwave_js.set_lock_usercode` and `zwave_js.clear_lock_usercode`).
- Lock discovery records a lock with a Z-Wave JS node ID as Z-Wave with direct integration, so the stored protocol is corrected on the next discovery.

## 0.1.1

### Changed

- The sidebar panel is renamed to "Guest Lock Manager".
- The sidebar panel is shown to all Home Assistant users, not only administrators.

## 0.1.0

### Added

- Installation as a Home Assistant add-on repository.
- Guest stays, code methods, lock status, notifications and API tokens.
- Per-PIN lock selection for static PINs, reconciled against the codes written to each lock.
- Verification of Z-Wave user code writes and reads from the Z-Wave JS cache.
