# Feature Specification: Guest Lock PIN Manager

**Feature Branch**: `001-guest-lock-pins`  
**Created**: 2025-12-07  
**Status**: Implemented (updated 2026-12 to match the code; see "Changes from the original draft")  
**Input**: User description: "Home Assistant addon for managing IOT lock PINs via short-term rental calendars with static PIN scheduling and battery-efficient lock communication"

## Changes from the original draft

The add-on now behaves as follows where it differs from the first draft below
(requirements have been edited to match):

- **Guest codes per calendar**: each calendar chooses how its guests' codes are
  made: check-in day + phone last 4 (default), stay dates, derived from the
  confirmation code, or random. When a booking can't produce one (no phone, or
  the code is already used), it gets a random code and the reason is shown. The
  old priority chain (custom → phone → description → dates) is gone.
- **One shared set of guest locks**: calendars are not routed to particular
  locks. Every lock with guest codes turned on gets every guest's code, in a slot
  from one shared guest range (User Story 4's per-calendar routing is not
  implemented).
- **Codes are unique**: a new guest code never matches another current guest's
  or a static PIN, so collisions are prevented rather than reported.
- **Stays**: each booking has a window (default check-in/checkout times from
  Settings), optional per-booking early check-in / late checkout that can't
  overlap the neighbouring stays, and is cancelled (code removed) when it leaves
  its calendar. Blocked dates are ignored.
- **Added since the draft**: Guests page, dashboard, live lock status and
  lock/unlock, Check locks for static PINs, scheduled static PINs cleared outside
  their windows, Home Assistant notifications, API tokens for non-sidebar access.
- **Changes on 2026-12-23 to 2026-12-27** (versions 0.1.1 to 0.3.1):
  - The sidebar panel is named "Guest Lock Manager" and shown to every Home
    Assistant user, not only administrators.
  - A "phone last 4 only" code method gives the phone last 4 without the
    check-in day, whatever the lock's code length.
  - Any lock with a Z-Wave JS node is written directly through Z-Wave JS; the
    Home Assistant fallback uses the `zwave_js` services.
  - A Z-Wave write counts as done only when the lock confirms it on read-back.
    Failing writes are retried on a growing schedule (5 min to 6 h) instead of
    on every scheduler pass, and a lock that stops confirming writes is flagged.
  - Changing the guest range moves upcoming stays whose codes aren't written yet.
  - Cancelled bookings are hidden from the Guests page by default.
  - A lock's "replace battery" status is ignored while its battery level is 50%
    or more, and unknown-event notifications (value 254) are not shown.
  - The Z-Wave JS server address is discovered when no URL is set: Home
    Assistant's Z-Wave JS integration is asked which server it uses, then
    `ws://core-zwave-js:3000` and `ws://localhost:3000` are tried. One shared,
    kept-alive websocket connection carries every Z-Wave JS command and the
    lock monitor's events (0.3.0). Availability checks answer from that
    connection, and the lock-to-node map from Home Assistant's registries is
    cached for 15 minutes and re-read on lock discovery (0.3.1).
  - Airbnb's "suggested door code" is the guest's real phone last 4, which the
    calendar feed doesn't carry since Airbnb introduced temporary phone numbers
    (late October 2026); the phone methods can't reproduce it.
- **Not implemented**: estimated battery impact (FR-021), direct Zigbee2MQTT
  writes (Zigbee locks are written through Home Assistant), configurable phone
  patterns (FR-003 reads Airbnb's format).

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Calendar Guest PIN Automation (Priority: P1)

A short-term rental host wants to automatically provision door lock PINs for guests 
based on their rental calendar, without manually programming codes for each booking.

The host subscribes their Airbnb/VRBO calendar to the addon. When a new booking 
appears, the system makes the guest's code by the calendar's method (by default
the check-in day plus the last 4 digits of the guest's phone from the event
details) and programs it on every lock that takes guest codes. The code works
from check-in time until checkout.

**Why this priority**: This is the core value proposition—automating the most tedious
and error-prone task for rental hosts. Without this, the addon provides no unique value.

**Independent Test**: Can be fully tested by adding a calendar with a test event 
containing guest phone data, and verifying the lock receives the correct PIN with 
proper validity windows.

**Acceptance Scenarios**:

1. **Given** a subscribed calendar (method: phone) with a booking event containing
   "Last 4 Digits: 4567" for Dec 15-18 and 6-digit locks, **When** the system syncs
   the calendar, **Then** the guest's code is "154567" and it is programmed on the
   guest locks from Dec 15 check-in to Dec 18 checkout (4-digit locks: "4567").

2. **Given** a booking event without phone digits in description for Dec 20-23, 
   **When** the system syncs, **Then** a random unique code is generated, the
   Guests page says why, and it is programmed automatically.

3. **Given** an active guest PIN on a lock, **When** the checkout time passes, 
   **Then** the PIN is removed from the lock within 15 minutes.

4. **Given** overlapping bookings (same-day turnover), **When** both events exist, 
   **Then** the outgoing guest's PIN is removed at checkout and incoming guest's 
   PIN activates at check-in, with no overlap period.

5. **Given** a future reservation with a generated PIN, **When** the host triggers 
   PIN regeneration, **Then** a new PIN is generated and the lock is updated.

6. **Given** two back-to-back bookings with an 11:00 checkout, **When** the host
   gives the incoming guest a 10:00 early check-in, **Then** it is refused because
   it overlaps the outgoing guest's stay; 11:30 is accepted.

7. **Given** a booking that disappears from its calendar before it ends, **When**
   the calendar syncs, **Then** the booking is marked cancelled and its code is
   removed from the locks.

---

### User Story 2 - Static Recurring PINs (Priority: P2)

A host needs permanent or recurring access codes for cleaners, maintenance workers, 
or property managers who need regular access on specific days/times.

The host creates a "Cleaning Service" static PIN that only works on Saturdays 
from 10am-2pm. They create a "Property Manager" PIN that works 24/7. Each PIN 
has a friendly name for identification.

**Why this priority**: Static PINs complement guest PINs by handling the other 
major access use case. Many hosts need both automated guest codes and permanent 
service codes.

**Independent Test**: Can be fully tested by creating a time-restricted PIN and 
verifying it only grants access during the configured windows.

**Acceptance Scenarios**:

1. **Given** a static PIN configured for "Saturdays 10:00-14:00", **When** it is 
   Saturday at 11:00, **Then** the PIN is active on the lock.

2. **Given** a static PIN configured for "Saturdays 10:00-14:00", **When** it is 
   Friday at 11:00, **Then** the PIN is not active on the lock.

3. **Given** a static PIN with no time restrictions, **When** any time/day occurs, 
   **Then** the PIN remains continuously active.

4. **Given** an active static PIN, **When** the host edits the schedule, **Then** 
   the lock is updated to reflect new valid times within 5 minutes.

5. **Given** an existing static PIN named "Cleaner - Maria", **When** the host 
   attempts to create another PIN with the same name (case-insensitive), **Then** 
   the system rejects the request with a conflict error.

6. **Given** an existing static PIN named "Cleaner - Maria" with code "5678", 
   **When** the host creates a PIN named "Backup Cleaner" with code "5678", 
   **Then** the system allows it (same code, different name is permitted).

---

### User Story 3 - Lock Discovery and Management (Priority: P3)

A host with multiple properties or locks needs to see all compatible locks in their 
Home Assistant installation and assign them to the PIN management system.

The host opens the addon UI, sees a list of discovered locks, selects which locks 
should receive guest PINs and/or static PINs, and configures the PIN slot allocation 
for each lock.

**Why this priority**: Without lock discovery, the host cannot use the core features. 
However, this is foundational infrastructure rather than direct user value.

**Independent Test**: Can be fully tested by connecting to a Home Assistant instance 
with configured locks and verifying they appear in the UI with correct status.

**Acceptance Scenarios**:

1. **Given** Home Assistant has 3 locks configured (2 Z-Wave, 1 Zigbee), **When** 
   the user opens the addon, **Then** all 3 locks appear in the device list with 
   their protocol type displayed.

2. **Given** a discovered lock, **When** the user selects it for management, 
   **Then** they can see how many PIN slots the lock supports and allocate slots 
   between guest and static PINs.

3. **Given** a managed lock goes offline, **When** the user views the dashboard, 
   **Then** the lock shows an offline status with last-seen timestamp.

---

### User Story 4 - Multi-Calendar Support (Priority: P4)

> **Status**: multiple calendars are supported, but all of them feed the same
> guest locks (the locks with guest codes turned on). Per-calendar routing
> (scenario 1) and cross-platform deduplication (scenario 2) are not
> implemented.

A host with multiple rental units (or multiple platforms for one unit) needs to 
subscribe to several calendars and route each to the appropriate lock(s).

The host adds their Airbnb calendar for Unit A, VRBO calendar for Unit A, and 
Airbnb calendar for Unit B. They configure Unit A's lock to receive PINs from 
both Unit A calendars, and Unit B's lock from its calendar.

**Why this priority**: Many hosts have multiple units or list on multiple platforms. 
This extends P1's value to real-world multi-property scenarios.

**Independent Test**: Can be fully tested by adding two calendars and verifying 
each calendar's events generate PINs only on the assigned lock(s).

**Acceptance Scenarios**:

1. **Given** calendars A and B assigned to Lock 1, calendar C assigned to Lock 2, 
   **When** events appear in all calendars, **Then** Lock 1 receives PINs from 
   A and B only, Lock 2 receives PINs from C only.

2. **Given** the same guest books on both Airbnb and VRBO (duplicate booking), 
   **When** both events sync, **Then** the system creates only one PIN (deduplication 
   by phone number or date range).

---

### User Story 5 - Battery-Efficient Direct Protocol Integration (Priority: P5)

A technically-oriented host running Z-Wave JS UI or Zigbee2MQTT wants the addon 
to use direct protocol communication for maximum battery efficiency.

When the addon detects Z-Wave JS UI is installed, it uses the Z-Wave JS websocket 
API directly instead of going through Home Assistant's abstraction layer. This 
batches PIN operations and minimizes lock wake-ups.

**Why this priority**: Battery efficiency is explicitly critical per requirements, 
but this optimization layer can be added after core functionality works through 
standard Home Assistant APIs.

**Independent Test**: Can be fully tested by comparing lock battery drain and 
communication frequency between standard HA mode and direct protocol mode over 
a 1-week period.

**Acceptance Scenarios**:

1. **Given** Z-Wave JS UI is detected, **When** multiple PIN changes are queued 
   within 30 seconds, **Then** they are batched into a single lock communication.

2. **Given** Zigbee2MQTT is detected, **When** PIN operations occur, **Then** 
   the addon uses MQTT directly rather than HA entity services.

3. **Given** neither Z-Wave JS UI nor Zigbee2MQTT is detected, **When** PIN 
   operations occur, **Then** the addon falls back to standard HA services gracefully.

---

### Edge Cases

- **Duplicate PINs**: Two different guests would get the same PIN (e.g., same last-4 
  or same check-in/out pattern). The system never writes a code another current
  guest or a static PIN uses: the later booking gets a random code instead, and
  the reason is shown.
- **Lock at PIN capacity**: All slots full when new guest booking arrives—system 
  must alert host and suggest cleanup of expired codes.
- **Calendar sync failure**: Calendar URL becomes unreachable—system must retain 
  existing PINs, retry with backoff, and alert host after sustained failure.
- **Lock offline during PIN change**: Lock unavailable when PIN update needed—system 
  must queue change and apply when lock reconnects.
- **Timezone handling**: Calendar in different timezone than property location—system 
  must normalize all times to property's local timezone.
- **Event changes**: Dates or phone digits change after the code was made—
  bookings that haven't started get a new code by their calendar's method; a guest
  already checked in keeps theirs; codes set by hand are never changed.
  Early/late times are reset if the dates change.
- **Phone pattern not found**: Event description lacks "(Last 4 Digits): XXXX" 
  pattern—the booking gets a random code without error.
- **Blocked dates**: Events such as "Airbnb (Not available)" or "Blocked" are not
  bookings and get no code.
- **Calendar feed returns nothing**: an empty feed doesn't cancel upcoming stays
  (more likely an outage).

## Requirements *(mandatory)*

### Functional Requirements

**Calendar Management**
- **FR-001**: System MUST accept iCal/ICS calendar URLs for subscription
- **FR-002**: System MUST sync calendars at a configurable interval (default: 15 minutes)
- **FR-003**: System MUST extract the guest's phone last 4, confirmation code and
  reservation link from calendar event descriptions (Airbnb's format)
- **FR-004**: System MUST support multiple calendars; all of them feed the locks
  that have guest codes turned on
- **FR-004a**: System MUST give each booking a window from the default check-in and
  checkout times (Settings) and let the host set early check-in / late checkout per
  booking, refusing times that overlap the neighbouring stays
- **FR-004b**: System MUST mark a booking cancelled and remove its code when it
  disappears from its calendar, and ignore blocked dates. Cancelled bookings
  MUST be left out of the Guests page's default list

**PIN Generation**
- **FR-005**: Each calendar MUST choose one method for its guests' codes:
  1. **Phone**: check-in day + phone last 4, filled to the code length (default)
  2. **Phone last 4 only**: the phone last 4 as-is, whatever the code length
  3. **Stay dates**: e.g. 6 digits = check-in month, check-in day, checkout day
  4. **Confirmation code**: digits derived from the booking's confirmation code
  5. **Random**
  A code set by the host (Set code / New code) overrides the method and is kept.
- **FR-006**: System MUST fall back to a random code, and say why, when the method
  can't produce one or its code is already in use
- **FR-007**: System MUST allow regenerating or setting a guest's code until the
  stay ends; changing a calendar's method re-codes bookings that haven't started
- **FR-008**: System MUST NOT give a guest a code used by another current guest or
  a static PIN
- **FR-009**: System MUST allow configuring the guest PIN length range (default: 4-8
  digits, configurable within 4-8) for locks that don't enforce their own length
- **FR-009a**: System MUST read each lock's code length from Z-Wave JS (e.g. the
  Configuration CC parameter "User Code PIN Length" on Schlage/Allegion locks) and
  reject static or custom PINs of any other length before writing them
- **FR-009b**: All calendars share one group of locks and each guest gets one code
  for every lock. Guest codes MUST use the shortest PIN length (>= 4) among the
  locks; locks using another length are flagged and get no guest PINs. Locks using
  fewer than 4 digits MUST get no guest or static PINs
- **FR-009c**: System MUST let the user change a lock's PIN length, after
  confirming that the lock deletes every code on it, and then re-read the lock and
  rewrite managed PINs
- **FR-009d**: System MUST let the user clear a slot (an unmanaged or hidden code,
  or a static PIN on one lock) as part of the reviewed slot map changes
- **FR-010**: System MUST support creating named static PINs with user-defined codes
- **FR-011**: System MUST support time-of-day restrictions (start time, end time)
- **FR-012**: System MUST support day-of-week restrictions (any combination of days)
- **FR-013**: System MUST support "always active" static PINs with no restrictions
- **FR-013a**: System MUST enforce unique static PIN names (case-insensitive) to prevent 
  confusion. Duplicate PIN codes are allowed across different names to support use cases 
  like giving multiple people the same code with different tracking names.

**Lock Integration**
- **FR-014**: System MUST discover locks through Home Assistant's device registry
- **FR-015**: System MUST support any lock exposing standard Home Assistant lock 
  entity services (protocol-agnostic via HA)
- **FR-016**: System MUST track available PIN slots per lock and prevent over-allocation
- **FR-017**: System MUST detect and utilize Z-Wave JS UI when present for direct 
  Z-Wave communication, discovering the server address (from Home Assistant's
  Z-Wave JS integration, then the usual addresses) when none is configured, and
  keeping one shared connection open for all commands and events
- **FR-017a**: System MUST write every lock with a Z-Wave JS node directly through
  Z-Wave JS, read each write back, and treat a write the lock doesn't confirm as
  failed
- **FR-018**: System MUST detect Zigbee2MQTT when present (Zigbee lock codes are
  written through Home Assistant; direct MQTT writes are not implemented)

**Battery Efficiency**
- **FR-019**: System MUST batch PIN operations when multiple changes are pending 
  for the same lock
- **FR-020**: System MUST minimize lock wake-ups by scheduling non-urgent updates 
  during optimal windows (when lock is already awake for other operations, or 
  batched with other pending changes within a 30-second window)
- **FR-020a**: System MUST space out retries of failing writes: a lock that
  doesn't confirm writes is paused for 5 min, 15 min, 45 min, 2 h 15, then every
  6 h, with one write at the end of each pause; any other failure pauses only its
  slot. A user retry (refresh, retry clear, re-write) MUST try again at once
- **FR-021**: *(Not implemented)* System MUST track and display estimated battery
  impact of operations

**User Interface**
- **FR-022**: System MUST provide a web-based configuration UI accessible from 
  Home Assistant's addon panel, shown in the sidebar to every Home Assistant user
- **FR-023**: System MUST display current PIN status for all managed locks
- **FR-024**: System MUST provide notifications for errors and required actions
- **FR-025**: System MUST allow manual override/addition of PINs for edge cases
- **FR-026**: System MUST show live lock status (state, battery, Z-Wave node
  status, recent activity) and allow lock/unlock and refresh. It MUST flag a
  lock that stops confirming code changes, and MUST NOT show a "replace battery"
  status while the lock reports a battery level of 50% or more
- **FR-027**: System MUST let the host check that a static PIN is on its locks and
  re-write a lock that doesn't match
- **FR-028**: System MUST send Home Assistant notifications, per chosen notify
  service and event type (guest codes, static PINs, problems), never including codes
- **FR-029**: System MUST require an API token for any access that doesn't come
  through the Home Assistant sidebar; tokens have read, lock-control or full
  scope, optional expiry, are shown once and stored hashed
- **FR-030**: System MUST provide a dashboard with the current and next guest,
  lock health, items needing attention, upcoming stays, static PINs on now and
  recent lock activity, each linking to where it can be inspected

### Assumptions

- The random fallback ensures every reservation can receive a PIN even without 
  phone data
- Locks support at least 4 programmable PIN slots (industry standard for smart locks)
- Home Assistant installation is version 2023.1 or newer (for current entity services)
- Property timezone is configured correctly in Home Assistant
- Calendar events contain check-in and check-out dates (required for date-based 
  PIN generation and validity windows)

### Key Entities

- **Calendar Subscription**: Represents a subscribed rental calendar (URL, name, 
  sync status, code method, last sync timestamp)
- **Guest PIN (stay)**: A booking and its code (source event, dates, window,
  early/late times, code and how it was made, confirmation code, lock slots,
  status, cancelled)
- **Code Method**: How a calendar makes codes (phone, phone4, dates,
  confirmation, random), with random as the fallback and "custom" for codes set by hand
- **API Token**: Named credential with a scope and optional expiry, stored hashed
- **Static PIN**: User-defined recurring PIN (name, code, day/time restrictions, 
  assigned locks, enabled status)
- **Managed Lock**: A lock under addon management (HA entity reference, protocol 
  type, total slots, allocated slots, online status, battery level)
- **PIN Slot**: A specific code position on a lock (slot number, assigned PIN 
  reference, current state)

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: Hosts can configure a calendar subscription and see guest PINs 
  auto-provisioned within 20 minutes of calendar sync
- **SC-002**: 95% of guest check-ins have correct PIN programmed before arrival 
  (measured as PIN active at check-in time)
- **SC-003**: Lock battery consumption increases by no more than 20% compared to 
  baseline with no PIN management activity
- **SC-004**: Static PIN schedule changes take effect within 5 minutes of configuration
- **SC-005**: System handles 10 calendars and 20 locks without performance degradation 
  for typical vacation rental operations
- **SC-006**: Host setup from addon install to first working guest PIN takes under 
  15 minutes for users familiar with Home Assistant
- **SC-007**: System achieves 99% uptime for PIN management (excluding Home Assistant 
  or lock hardware failures)
- **SC-008**: PIN conflicts and errors are surfaced to the user within 1 minute 
  of detection
