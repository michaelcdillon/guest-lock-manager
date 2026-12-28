# Data Model: Guest Lock PIN Manager

**Feature**: 001-guest-lock-pins  
**Date**: 2025-12-07  
**Storage**: SQLite 3

## Entity Relationship Diagram

The diagram shows the core columns; the tables below list every column. Lock
slot reservations, slot clears, lock events and API tokens are described after
the junction tables.

```
┌─────────────────────┐       ┌─────────────────────┐
│  CalendarSubscription│       │    ManagedLock      │
├─────────────────────┤       ├─────────────────────┤
│ id (PK)             │       │ id (PK)             │
│ name                │       │ entity_id           │
│ url                 │       │ name                │
│ sync_interval_min   │       │ protocol            │
│ last_sync_at        │       │ total_slots         │
│ sync_status         │       │ online              │
│ enabled             │       │ battery_level       │
│ created_at          │       │ last_seen_at        │
│ updated_at          │       │ created_at          │
└─────────┬───────────┘       │ updated_at          │
          │                   └──────────┬──────────┘
          │ M:N                          │
          ▼                              │ 1:N
┌─────────────────────┐                  │
│ CalendarLockMapping │                  │
├─────────────────────┤                  │
│ calendar_id (FK)    │                  │
│ lock_id (FK)        │                  │
└─────────────────────┘                  │
                                         │
┌─────────────────────┐                  │
│      GuestPIN       │◄─────────────────┤
├─────────────────────┤                  │
│ id (PK)             │                  │
│ calendar_id (FK)    │                  │
│ event_uid           │                  │
│ event_summary       │                  │
│ pin_code            │                  │
│ generation_method   │                  │
│ valid_from          │                  │
│ valid_until         │                  │
│ status              │                  │
│ regeneration_eligible│                 │
│ created_at          │                  │
│ updated_at          │                  │
└─────────┬───────────┘                  │
          │                              │
          │ M:N                          │
          ▼                              │
┌─────────────────────┐                  │
│   GuestPINLock      │                  │
├─────────────────────┤                  │
│ guest_pin_id (FK)   │                  │
│ lock_id (FK)        │                  │
│ slot_number         │                  │
│ sync_status         │                  │
│ last_synced_at      │                  │
└─────────────────────┘                  │
                                         │
┌─────────────────────┐                  │
│     StaticPIN       │◄─────────────────┘
├─────────────────────┤
│ id (PK)             │
│ name                │
│ pin_code            │
│ enabled             │
│ always_active       │
│ created_at          │
│ updated_at          │
└─────────┬───────────┘
          │
          │ 1:N
          ▼
┌─────────────────────┐
│  StaticPINSchedule  │
├─────────────────────┤
│ id (PK)             │
│ static_pin_id (FK)  │
│ day_of_week         │
│ start_time          │
│ end_time            │
└─────────────────────┘
          │
          │ (StaticPIN → Lock is also M:N)
          ▼
┌─────────────────────┐
│   StaticPINLock     │
├─────────────────────┤
│ static_pin_id (FK)  │
│ lock_id (FK)        │
│ slot_number         │
│ sync_status         │
│ last_synced_at      │
└─────────────────────┘
```

## Entity Definitions

### CalendarSubscription

Represents a subscribed rental calendar (iCal feed).

| Field | Type | Constraints | Description |
|-------|------|-------------|-------------|
| id | TEXT | PK, UUID | Unique identifier |
| name | TEXT | NOT NULL | Display name (e.g., "Airbnb Unit A") |
| url | TEXT | NOT NULL, UNIQUE | iCal feed URL |
| sync_interval_min | INTEGER | NOT NULL, DEFAULT 15 | Sync frequency in minutes |
| last_sync_at | DATETIME | NULL | Last successful sync timestamp |
| sync_status | TEXT | NOT NULL | 'pending', 'syncing', 'success', 'error' |
| sync_error | TEXT | NULL | Error message if sync_status='error' |
| enabled | BOOLEAN | NOT NULL, DEFAULT 1 | Whether calendar is active |
| code_method | TEXT | NOT NULL, DEFAULT 'phone' | How guest codes are made: 'phone' (check-in day + phone last 4), 'phone4' (phone last 4 only), 'dates', 'confirmation', 'random' |
| created_at | DATETIME | NOT NULL | Creation timestamp |
| updated_at | DATETIME | NOT NULL | Last modification timestamp |

**Validation Rules**:
- URL must be valid HTTP/HTTPS URL (it is a secret: masked for API tokens below full scope)
- sync_interval_min must be >= 5 (prevent excessive polling)
- name must be 1-100 characters

### ManagedLock

A lock device under addon management.

| Field | Type | Constraints | Description |
|-------|------|-------------|-------------|
| id | TEXT | PK, UUID | Unique identifier |
| entity_id | TEXT | NOT NULL, UNIQUE | Home Assistant entity ID (e.g., lock.front_door) |
| name | TEXT | NOT NULL | Display name from HA or user-defined |
| protocol | TEXT | NOT NULL | 'zwave', 'zigbee', 'wifi', 'unknown' |
| total_slots | INTEGER | NOT NULL | Available PIN code slots (read from the lock when it reports them) |
| guest_enabled | INTEGER | NOT NULL, DEFAULT 1 | Calendar guest codes go to this lock (newly discovered locks start at 0). All calendars share the locks that have it on |
| total_slots_source | TEXT | NULL | 'lock' = reported by the lock (read-only), 'user' = entered on Lock PIN management |
| guest_slots | INTEGER | NOT NULL, DEFAULT 0 | Deprecated, unused (superseded by the shared guest range) |
| static_slots | INTEGER | NOT NULL, DEFAULT 0 | Deprecated, unused |
| online | BOOLEAN | NOT NULL, DEFAULT 0 | Current online status |
| state | TEXT | NULL | Last lock state seen from Home Assistant (locked, unlocked, …); live status comes from the lock monitor |
| battery_level | INTEGER | NULL | Battery percentage (0-100), null if mains powered |
| last_seen_at | DATETIME | NULL | Last communication timestamp |
| direct_integration | TEXT | NULL | 'zwave_js_ui', 'zigbee2mqtt', null for HA-only |
| guest_slot_start | INTEGER | NULL | Deprecated, unused: the guest range is shared (settings `guest_slot_start`/`guest_slot_end`) |
| guest_slot_end | INTEGER | NULL | Deprecated, unused |
| pin_length | INTEGER | NULL | Code length the lock accepts, read from Z-Wave JS; NULL = unknown |
| pin_length_source | TEXT | NULL | 'config' = the lock's own setting (enforced exactly), 'codes' = inferred from codes on the lock |
| created_at | DATETIME | NOT NULL | Creation timestamp |
| updated_at | DATETIME | NOT NULL | Last modification timestamp |

**Validation Rules**:
- entity_id must match pattern `lock\.[a-z0-9_]+`
- total_slots must be >= 1
- Guest range: one range for every lock, stored in settings `guest_slot_start` / `guest_slot_end` (default: the top 10 slots of the smallest lock). Each lock uses the part that fits; a lock with no slot in the range gets no guest PINs.
- A static PIN may not be given a new slot inside the guest range, or a slot still being cleared.
- battery_level must be 0-100 or null

**State Transitions**:
- `online`: Updated via HA WebSocket state changes
- `battery_level`: Updated on each lock communication

### GuestPIN

Auto-generated temporary PIN derived from calendar event.

| Field | Type | Constraints | Description |
|-------|------|-------------|-------------|
| id | TEXT | PK, UUID | Unique identifier |
| calendar_id | TEXT | FK → CalendarSubscription | Source calendar |
| event_uid | TEXT | NOT NULL | iCal event UID for deduplication |
| event_summary | TEXT | NULL | Event title for display |
| pin_code | TEXT | NOT NULL | The guest's code (the guest code length; unique among current guests and static PINs) |
| generation_method | TEXT | NOT NULL | Legacy: 'custom', 'phone_last4', 'description_random', 'date_based' (kept for the CHECK constraint; see code_source) |
| custom_pin | TEXT | NULL | Code set by hand (Set code / New code) |
| valid_from | DATETIME | NOT NULL | When the code starts working (UTC): check-in date at the default check-in time, or early_checkin |
| valid_until | DATETIME | NOT NULL | When it stops working (UTC): checkout date at the default checkout time, or late_checkout |
| checkin_date | TEXT | NULL | Arrival date (YYYY-MM-DD, add-on's time zone) |
| checkout_date | TEXT | NULL | Departure date |
| early_checkin | TEXT | NULL | HH:MM on the arrival day, or NULL for the default |
| late_checkout | TEXT | NULL | HH:MM on the departure day, or NULL for the default |
| cancelled | INTEGER | NOT NULL, DEFAULT 0 | The booking left its calendar before it ended |
| code_method | TEXT | NULL | The calendar's method when the code was made |
| code_source | TEXT | NULL | How the code was actually made: a method, 'random' (fallback) or 'custom' |
| code_note | TEXT | NULL | Why a random code was used instead of the method |
| confirmation_code | TEXT | NULL | From the booking's reservation link (Airbnb) |
| reservation_url | TEXT | NULL | Link to the reservation |
| phone_last4 | TEXT | NULL | Guest's phone last 4, from the booking description (for Airbnb bookings since late October 2026 this differs from Airbnb's suggested door code) |
| status | TEXT | NOT NULL | 'pending', 'active', 'expired' ('conflict' is allowed by the schema but not used) |
| regeneration_eligible | BOOLEAN | NOT NULL | Unused |
| created_at | DATETIME | NOT NULL | Creation timestamp |
| updated_at | DATETIME | NOT NULL | Last modification timestamp |

**Validation Rules**:
- pin_code must be 4-8 digits only, and exactly pin_length digits for every
  assigned lock whose pin_length_source is 'config'
- valid_from must be before valid_until
- generation_method must be one of enum values
- Unique constraint on (calendar_id, event_uid)

**State Transitions** (computed from the window and `cancelled` every 30 s):
```
pending → active      (valid_from reached; the reconciler writes the code)
active → expired      (valid_until reached; the reconciler clears the code)
any → expired         (cancelled = 1)
expired → pending/active (a cancelled booking reappears on its calendar)
```

Calendar events whose summary says "Not available", "Blocked" or
"Unavailable" are blocked dates, not bookings, and get no row.

### StaticPIN

User-defined recurring PIN for service personnel.

| Field | Type | Constraints | Description |
|-------|------|-------------|-------------|
| id | TEXT | PK, UUID | Unique identifier |
| name | TEXT | NOT NULL | Display name (e.g., "Cleaner - Maria") |
| pin_code | TEXT | NOT NULL | User-defined PIN (4-8 digits; must match each assigned lock's enforced pin_length) |
| enabled | BOOLEAN | NOT NULL, DEFAULT 1 | Whether PIN is active |
| always_active | BOOLEAN | NOT NULL, DEFAULT 0 | True = no schedule restrictions |
| slot_number | INTEGER | NULL | Default slot (per-lock slots are in StaticPINLock) |
| deleting | INTEGER | NOT NULL, DEFAULT 0 | Being cleared from its locks before the row is removed |
| created_at | DATETIME | NOT NULL | Creation timestamp |
| updated_at | DATETIME | NOT NULL | Last modification timestamp |

**Validation Rules**:
- pin_code must be 4-8 digits only, and exactly pin_length digits for every
  assigned lock whose pin_length_source is 'config'
- name must be 1-100 characters
- If always_active=false, must have at least one schedule entry

### StaticPINSchedule

Time restriction for a static PIN.

| Field | Type | Constraints | Description |
|-------|------|-------------|-------------|
| id | TEXT | PK, UUID | Unique identifier |
| static_pin_id | TEXT | FK → StaticPIN | Parent static PIN |
| day_of_week | INTEGER | NOT NULL | 0=Sunday, 6=Saturday |
| start_time | TEXT | NOT NULL | Time in HH:MM format (24h) |
| end_time | TEXT | NOT NULL | Time in HH:MM format (24h) |

**Validation Rules**:
- day_of_week must be 0-6
- start_time and end_time must be valid HH:MM
- start_time must be before end_time (or handle overnight spans)

### Junction Tables

#### CalendarLockMapping
Deprecated: kept for compatibility, no longer used. Guest codes go on every
lock with `guest_enabled = 1`.

| Field | Type | Constraints |
|-------|------|-------------|
| calendar_id | TEXT | FK → CalendarSubscription, PK |
| lock_id | TEXT | FK → ManagedLock, PK |

#### GuestPINLock
Maps guest PINs to locks with sync status.

| Field | Type | Constraints | Description |
|-------|------|-------------|-------------|
| guest_pin_id | TEXT | FK → GuestPIN, PK | |
| lock_id | TEXT | FK → ManagedLock, PK | |
| slot_number | INTEGER | NOT NULL | Assigned slot on lock |
| sync_status | TEXT | NOT NULL | 'pending', 'synced', 'failed', 'removed' ('synced' only after the lock confirms the write on read-back) |
| last_synced_at | DATETIME | NULL | Last successful sync |
| error_message | TEXT | NULL | Error details if failed |
| applied_code | TEXT | NULL | The code last confirmed in the slot (NULL = empty / never written) |

Slots are assigned a day before check-in (and released again for stays more
than two days out). A slot that was never written for a stay that hasn't
started is also released, and reassigned, when it falls outside the lock's
guest range or the lock stops taking guest codes. The guest PIN reconciler compares the code the stay
should have on the lock (`pin_code` while active, nothing otherwise) with
`applied_code` and writes or clears the difference.

#### StaticPINLock
Maps static PINs to locks with sync status.

| Field | Type | Constraints | Description |
|-------|------|-------------|-------------|
| static_pin_id | TEXT | FK → StaticPIN, PK | |
| lock_id | TEXT | FK → ManagedLock, PK | |
| slot_number | INTEGER | NOT NULL | Assigned slot on lock |
| sync_status | TEXT | NOT NULL | 'pending', 'synced', 'failed' |
| last_synced_at | DATETIME | NULL | Last successful sync |
| applied_state | TEXT | NULL | What was last written: 'set:<slot>:<code>' or 'clear:<slot>' (scheduled PINs are cleared outside their windows) |
| removing | INTEGER | NOT NULL, DEFAULT 0 | Being cleared from this lock |
| last_error | TEXT | NULL | Last write error |
| overwrite_ok | INTEGER | NOT NULL, DEFAULT 0 | The owner allowed overwriting an unknown code in the slot |
| mismatch | TEXT | NULL | Set by Check locks when the lock doesn't hold what was written; the scheduler leaves the lock alone until Re-write |

### Lock slots

#### LockSlotReservation (`lock_slot_reservations`)
Slots the owner reserved on Lock PIN management (not used by the add-on).

| Field | Type | Constraints |
|-------|------|-------------|
| lock_id | TEXT | FK → ManagedLock, PK |
| slot_number | INTEGER | PK |
| note | TEXT | NULL |
| created_at | DATETIME | NOT NULL |

#### LockSlotClear (`lock_slot_clears`)
Slots queued to be erased on a lock (Clear slot, guest codes turned off, a
deleted calendar's guests).

| Field | Type | Constraints | Description |
|-------|------|-------------|-------------|
| lock_id | TEXT | FK → ManagedLock, PK | |
| slot_number | INTEGER | PK | |
| status | TEXT | NOT NULL, DEFAULT 'pending' | 'pending', 'failed' |
| last_error | TEXT | NULL | |
| created_at | DATETIME | NOT NULL | |

#### LockEvent (`lock_events`)
Lock activity from Z-Wave JS (keypad/manual/RF lock and unlock, alarms,
power), shown on the dashboard and lock details.

| Field | Type | Constraints | Description |
|-------|------|-------------|-------------|
| id | INTEGER | PK AUTOINCREMENT | |
| lock_id | TEXT | FK → ManagedLock | |
| at | DATETIME | NOT NULL | |
| kind | TEXT | NOT NULL | 'access', 'alarm', 'power', 'command' |
| label | TEXT | NOT NULL | e.g. "Keypad unlock operation" |
| slot | INTEGER | NULL | User code slot, when reported |

### ApiToken (`api_tokens`)
Tokens for direct (non-ingress) API access. Only a SHA-256 hash is stored.

| Field | Type | Constraints | Description |
|-------|------|-------------|-------------|
| id | TEXT | PK | |
| name | TEXT | NOT NULL | |
| scope | TEXT | NOT NULL | 'read', 'lock', 'full' |
| token_hash | TEXT | NOT NULL, UNIQUE | SHA-256 of the token |
| prefix | TEXT | NOT NULL | First characters, to tell tokens apart |
| created_at | DATETIME | NOT NULL | |
| expires_at | DATETIME | NULL | NULL = never |
| last_used_at | DATETIME | NULL | Updated at most once a minute |
| last_used_ip | TEXT | NULL | |

### Settings (`settings`)
Key/value strings: `default_sync_interval_min`, `min_pin_length`,
`max_pin_length` (only while no lock reports a length), `checkin_time`,
`checkout_time` (defaults 15:00 / 11:00), `battery_efficient_mode`,
`batch_window_seconds`, `zwave_js_ui_ws_url` (absent = discover the Z-Wave JS
server; the add-on option overrides it), `guest_slot_start` /
`guest_slot_end` (the shared guest range), `notify_targets` (JSON list of
`{service, events}`).

## Indexes

```sql
-- Fast calendar sync lookups
CREATE INDEX idx_calendar_next_sync ON CalendarSubscription(enabled, last_sync_at);

-- Fast PIN validity checks
CREATE INDEX idx_guest_pin_validity ON GuestPIN(status, valid_from, valid_until);

-- Fast lock entity lookups
CREATE INDEX idx_lock_entity ON ManagedLock(entity_id);

-- Event deduplication
CREATE UNIQUE INDEX idx_guest_pin_event ON GuestPIN(calendar_id, event_uid);

-- Schedule lookups by day
CREATE INDEX idx_schedule_day ON StaticPINSchedule(day_of_week, start_time);
```

## Migration Strategy

All migrations stored in `backend/internal/storage/migrations/` as numbered SQL files:

```
001_initial_schema.sql        008_slot_clears.sql
002_add_lock_state.sql        009_lock_events.sql
003_add_static_pin_slot.sql   010_shared_guest_range.sql
004_static_pin_applied_state.sql  011_guest_locks_verify.sql
005_static_pin_removal_state.sql  012_guest_stays.sql
006_slot_map.sql              013_guest_code_methods.sql
007_lock_pin_length.sql       014_api_tokens.sql
```

SQLite can't change CHECK constraints in place, so new states are added as
columns rather than new enum values.

Migration runner executes on startup, tracks applied migrations in `_migrations` table.



