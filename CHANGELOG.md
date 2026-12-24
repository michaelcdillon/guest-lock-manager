# Changelog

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
