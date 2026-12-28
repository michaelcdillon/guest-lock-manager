<img src="icon.png" alt="Key Desk icon" width="96" height="96">

# Key Desk

Guest door codes from your booking calendar, plus codes for owners, maintenance and more.

Key Desk is a Home Assistant app for short-term rental properties. It was
formerly called Guest Lock PIN Manager. The GitHub repository and the app slug
(`guest-lock-manager`) keep the old name, so existing installs update in place
and keep their settings, codes, calendars and API tokens.

## Features

- **Calendar guest codes**: Subscribe to Airbnb, VRBO, or any iCal calendar. Each stay's code goes on the locks at check-in and comes off at checkout, with per-booking early check-in and late checkout
- **Code choices per calendar**: check-in day + phone last 4, phone last 4 only, stay dates, derived from the confirmation code, or random (always unique)
- **Static PINs**: Codes for family, cleaners and maintenance, always on or on a weekly schedule, with a per-lock slot and a "Check locks" read-back
- **Lock PIN management**: every slot on every lock, a shared guest range, and which locks get guest codes
- **Dashboard**: current and next guest, lock health, things needing attention, upcoming stays and recent lock activity
- **Live lock status**: state, battery, Z-Wave node status, lock/unlock and refresh, and an alert for a lock that stops confirming code changes
- **Notifications**: Home Assistant notifications when codes go on or come off, or something fails (never including the code)
- **API tokens**: access outside the Home Assistant sidebar needs a token with read, lock-control or full scope
- **Battery efficient**: direct Z-Wave JS integration batches writes and reads cached values instead of waking locks, and failing writes are retried on a growing schedule instead of every minute (Zigbee locks are written through Home Assistant)

## Appearance

The interface follows Home Assistant's design language
(https://contributors.home-assistant.io/design/): Home Assistant's default
light and dark colors, Roboto (bundled, no external font requests), 12px cards,
pill-shaped buttons and sentence case. Light or dark follows the device's
setting, not the Home Assistant profile or a custom Home Assistant theme.

## Architecture

```
┌─────────────────────────────────────────────────────────────────┐
│                     Home Assistant Supervisor                     │
├─────────────────────────────────────────────────────────────────┤
│  ┌─────────────────────────────────────────────────────────┐    │
│  │                       Key Desk app                       │    │
│  │  ┌─────────────┐  ┌─────────────┐  ┌─────────────────┐  │    │
│  │  │  Frontend   │  │   Go API    │  │    SQLite DB    │  │    │
│  │  │ (Bootstrap) │◄─┤ (REST + WS) │◄─┤   (Metadata)    │  │    │
│  │  └─────────────┘  └──────┬──────┘  └─────────────────┘  │    │
│  └──────────────────────────┼──────────────────────────────┘    │
│                             │                                    │
│  ┌──────────────────────────▼──────────────────────────────┐    │
│  │                   Home Assistant Core                    │    │
│  │  ┌─────────────┐  ┌─────────────┐  ┌─────────────────┐  │    │
│  │  │ Lock Entity │  │ Lock Entity │  │  Lock Entity    │  │    │
│  │  │  (Z-Wave)   │  │  (Zigbee)   │  │    (WiFi)       │  │    │
│  │  └─────────────┘  └─────────────┘  └─────────────────┘  │    │
│  └─────────────────────────────────────────────────────────┘    │
└─────────────────────────────────────────────────────────────────┘
```

## Quick Start

### Installation

1. In Home Assistant go to **Settings → Add-ons → Add-on Store → ⋮ → Repositories**
   and add `https://github.com/michaelcdillon/guest-lock-manager`
2. Install **Key Desk**. Home Assistant builds it on the box from
   the `Dockerfile`; the first build takes a few minutes (longer on a Raspberry Pi)
3. Leave `zwave_js_ui_ws_url` in the add-on's **Configuration** tab blank: the
   Z-Wave JS server is found automatically. The add-on asks Home Assistant's
   Z-Wave JS integration which server it uses (this covers the Z-Wave JS and
   Z-Wave JS UI add-ons whatever their hostname), and falls back to
   `ws://core-zwave-js:3000` and `ws://localhost:3000`. Set the option only for a
   server Home Assistant's integration doesn't use. The startup log says which
   address was found, and **Settings** shows the address in use
4. Start the add-on and open **Key Desk** in the sidebar

The sidebar entry is shown to every Home Assistant user, not only
administrators (`panel_admin: false` in `config.yaml`). The add-on has no
per-user permissions: any user who can open it can change codes and lock or
unlock doors.

Updates appear in Home Assistant when `version` in `config.yaml` is raised. The
update dialog shows the matching entry from `CHANGELOG.md`, so each version bump
gets an entry there.

### Configure a Calendar

1. In **Locks → Lock PIN management**, turn on **guest codes** for the locks guests should use (new locks start off)
2. Navigate to **Calendars** and click **Add calendar**
3. Paste your iCal URL from Airbnb/VRBO and choose how guest codes are made
4. Save; the calendar syncs on its interval (or click **Sync now**)

All calendars share the locks that have guest codes turned on. Blocked dates
("Airbnb (Not available)", "Blocked") are ignored.

### Guest codes

Each calendar has a **Guest codes** setting:

- **Check-in day + phone last 4** (default): e.g. arriving on the 24th with a phone ending 1234 gives `241234` on 6-digit locks, `1234` on 4-digit locks
- **Phone last 4 only**: the last 4 digits of the phone, with no check-in day, whatever the lock's code length (e.g. `1234` on 6-digit locks). For locks whose longer slots also accept 4-digit codes; a lock set to accept only one length refuses it
- **Stay dates**: e.g. Dec 24–27 gives `122427`
- **From the confirmation code**: digits derived from the booking's confirmation code; fixed for the booking, not guessable from it
- **Random**

A code is never the same as another current guest's or a static PIN's. When a
booking can't produce a code by its method (no phone number, or the code is
taken) it gets a random code and the Guests page says why. Changing the method
re-codes bookings that haven't checked in; guests staying now, and codes you set
with **New code** / **Set code**, keep theirs.

**Airbnb's suggested door code does not match the phone methods.** Airbnb's
"Suggested door code" on a reservation is the last 4 digits of the guest's real
phone number. Since late October 2026 Airbnb gives US and Canadian guests
temporary phone numbers, and the calendar feed's `Phone Number (Last 4 Digits)`
differs from the suggested code (it appears to be the temporary number). The
suggested code is not in the feed or available to the add-on. Guests who rely
on Airbnb's suggestion should either get Airbnb's code copied into the booking
with **Set code**, or be sent the add-on's code (for example with the
confirmation code or random method) with Airbnb's suggestion turned off in the
listing's check-in instructions.

### PIN Length

Many locks enforce an exact code length. Schlage/Allegion locks, for example, have a
**User Code PIN Length** setting (4-8 digits) and silently refuse codes of any
other length. The addon reads each lock's length from Z-Wave JS, without waking
the lock, and shows it on the **Locks** page and in **Lock PIN management**.

- All calendars share one group of locks, and each guest gets one code for
  every lock. Guest codes use the **shortest PIN length among your locks**
  (at least 4). A lock that uses a different length is flagged and gets no
  guest PINs until you change its PIN length.
- Locks that use fewer than 4 digits are flagged and get no guest or static PINs.
- Static and custom PINs are rejected if they don't match the length of every
  lock they're assigned to.
- **Settings → Minimum/Maximum guest PIN length** only applies while no lock
  reports a PIN length.
- **Change PIN length** (Lock PIN management, per lock) writes the lock's
  length setting. The lock deletes **every** code on it when the length
  changes, so you must type the lock's name to confirm. Afterwards the addon
  re-reads every slot and writes its managed PINs again at the new length.

### Slots

All slot settings live on **Locks → Lock PIN management**:

- **Locks that get guest codes**: a switch per lock. Newly discovered locks start off. Turning a lock off clears its guest codes from the lock (after a confirmation); turning it on gives current and upcoming guests a slot on it. The guest code length is the shortest length among the locks that get guest codes.
- **Guest range**: one range of slots (default: the top 10) used for calendar guest PINs on every lock. A lock with fewer slots uses the part of the range that fits; a lock with none in range gets no guest PINs. Changing the range moves upcoming stays whose codes aren't on the locks yet into the new range at once (also when a lock stops taking guest codes); codes already on a lock, and stays in progress, keep their slots.
- **Static PINs** go outside the guest range. The static PIN form suggests the first free slot on each selected lock and flags slots that are taken; you can pick a different slot per lock.
- **Total slots** is read from Z-Wave locks. For a lock that doesn't report it, set it on Lock PIN management.
- **Checking static PINs**: "Check locks" on a static PIN card reads its slot back from each lock (this wakes the locks). A missing or different code marks that lock *mismatch*, and the add-on leaves it alone until you press **Re-write**. Locks that hide codes can only confirm the slot holds *a* code.
- The Locks page shows a summary per lock (slots, guest range, PINs in use) and only lets you rename a lock.

### Guests, early check-in and late checkout

The **Guests** page lists current and upcoming bookings from your calendars: the booking with its confirmation code (linked to the reservation), its code (hidden until you click Show) and how it was made, when it works, and whether it's on each lock. Airbnb's feed has no guest names; bookings show as "Reserved".

- A guest's code works from the default check-in time (Settings) on the arrival day until the default checkout time on the departure day. Airbnb/VRBO dates are read in the add-on's time zone.
- **Early check-in / late checkout**: set a different check-in or checkout time for one booking. It can't overlap the guest before or after (the form shows the earliest and latest times allowed and who limits them). Calendar syncs keep these times. If the booking's dates change, they're reset to the defaults.
- **New code** / **Set code** replace a guest's code. If they're staying now, the new code replaces the old one on the locks right away.
- A booking gets a slot on each guest lock a day before check-in, so bookings months away don't use up the guest range. Codes are written to the locks when a stay starts and cleared when it ends.
- A booking that disappears from its calendar is marked cancelled, and its code is removed. If a feed suddenly comes back empty, nothing is cancelled. Deleting a calendar also clears its guests' codes from the locks. Cancelled bookings are left off the Guests page; **Show past and cancelled bookings** lists them.
- Changes to the default check-in/checkout times in Settings reach existing bookings at their calendar's next sync.
- With notifications on, changed times send a "Guest times changed" message to the Guest codes targets.

### Notifications

**Settings → Notifications** lists Home Assistant's notify services (each phone with the Home Assistant app, and the HA notifications panel). For each one, choose what it receives:

- **Guest codes**: a guest's code is ready on the locks (written and read back), or removed after checkout.
- **Static PINs**: a static PIN is added to its locks for the first time, or removed (deleted or unassigned). Scheduled PINs going on and off each day don't notify.
- **Problems**: a code couldn't be written or cleared, or *Check locks* found a mismatch. A failure that repeats on retries is sent once.

There is one message per PIN, sent when every lock has finished (or after two quiet minutes), e.g. "The code for Smith (Fri Dec 20 4:00 PM – Mon Dec 23 11:00 AM) is ready to use on Front Door and Back Door." Messages never include the code. Use **Send test** to check a target.

### Dashboard

The dashboard shows the **current guest** (or Vacant), the **next guest** and whether their lock slots are ready, **lock health** (locked, battery, offline/jammed/low), and **needs attention** (calendar sync errors, failed writes, Check locks mismatches, slots waiting to be cleared, stays without a slot). Below are upcoming stays, static PINs on now or scheduled off, recent lock activity across all locks, and the lock cards with lock/unlock. Every card opens the page where it can be inspected.

### API access and tokens

Opened from the Home Assistant sidebar (ingress), the add-on needs no login: Home Assistant has already signed you in. Port 8099 is also reachable on your network (the add-on uses host networking), and everything that reaches it there needs an **API token**:

- Create tokens in **Settings → API tokens**, only from the sidebar. Give each a name, a scope and an expiry (never, 30 days, 90 days, 1 year). The token is shown once; only a hash is stored. The list shows when and from where each was last used, and **Revoke** stops it immediately.
- **Read**: everything you can view; PIN codes, phone digits and calendar feed URLs come back as `••••`.
- **Lock control**: read, plus lock, unlock and refresh.
- **Full**: everything except managing tokens.
- Send it as `Authorization: Bearer <token>` (or `X-API-Key: <token>`; `?token=` for the WebSocket). Opened directly in a browser on port 8099, the UI asks for a token and keeps it in that browser.
- `GET /api/health` needs no token.

For example, a Home Assistant `rest_command` that locks the front door:

```yaml
rest_command:
  front_door_lock:
    url: "http://localhost:8099/api/locks/<lock id>/lock"
    method: post
    headers:
      Authorization: !secret guest_lock_token
```

with `guest_lock_token: "Bearer glm_..."` (a Lock control token) in `secrets.yaml`.

### Connection to Z-Wave JS

The add-on keeps one websocket connection to the Z-Wave JS server open and uses
it for every command and for live lock events, instead of connecting for each
command. It sends a ping every 30 seconds and reconnects with a growing delay
(1 to 30 seconds) when the connection drops. With no URL set, the server
address is discovered at startup and again after repeated failed connections.
The address comes from, in order: the add-on option `zwave_js_ui_ws_url`, the
**Settings** page, the `ZWAVE_JS_UI_WS_URL` environment variable, then
discovery. Availability checks (the Settings page status, lock discovery)
answer from the shared connection while it is up.

Which Home Assistant lock entity belongs to which Z-Wave node is read from
Home Assistant's entity and device registries and kept for 15 minutes; **Discover
locks** re-reads it at once, e.g. after a lock is re-included. A URL set in the add-on option can't be changed on the Settings
page; clearing the Settings field returns to discovery.

### Writing codes to locks

- **Z-Wave locks** (any lock with a Z-Wave JS node in Home Assistant's device
  registry) are written directly through Z-Wave JS, whatever protocol the Locks
  page shows. If a direct write fails, it is sent through Home Assistant's
  `zwave_js.set_lock_usercode` / `zwave_js.clear_lock_usercode` instead.
- **Other locks** are written with the `lock.set_usercode` /
  `lock.clear_usercode` services. Home Assistant core does not provide these,
  so such locks need an integration that adds them; without one the write fails
  with `400: Bad Request`.
- **Every Z-Wave write is read back** (at most twice). A code is marked on the
  lock only when the lock confirms it. A lock that acknowledges a write but
  never answers the read-back is *not confirming*: the write is marked failed,
  not synced.
- **Failed writes are spaced out** to save the lock's batteries. A lock that
  isn't confirming is left alone for 5 minutes, then 15 minutes, 45 minutes,
  2 hours 15 minutes, and every 6 hours after that, with one write tried at the
  end of each pause; a confirmed write ends the pause. A write the lock refuses
  (for example a code already in another slot) pauses only that slot.
  **Refresh** on the lock, retrying a slot clear, or **Re-write** on a static PIN
  tries again at once.

### Lock alerts

The lock cards and Lock PIN management show alerts for a lock:

- **Not confirming code changes**: recent writes got no answer when read back,
  so codes may not be on the lock and its slots on Lock PIN management may be
  out of date. The alert says when the next attempt is due. See
  *Troubleshooting*.
- **Replace battery soon / now**: shown only while the lock reports a battery
  level below 50%. Many locks never clear this status after new batteries go
  in, so it is ignored once the battery level is healthy. **Battery low** still
  appears at 20% or less.
- Notification values the lock reports as an unknown event (Z-Wave value 254)
  are not shown.

### Clearing slots

In **Lock PIN management**, *Clear slot* deletes a code from a lock: a code the
addon doesn't manage (including one the lock hides, which can't be recovered),
or a static PIN on that one lock. Clears are part of the reviewed changes and
are listed for confirmation when you apply. Guest PIN slots are managed by
their calendar and can't be cleared there.

## Troubleshooting

### A lock isn't confirming code changes

The usual cause is a Z-Wave lock that has lost its secure (S0) session: it
answers unencrypted messages but ignores every encrypted one, including all
user code commands. With Z-Wave JS UI's log level set to debug, a single
battery refresh shows it: the lock answers `SecurityCCNonceGet` with a
`SecurityCCNonceReport` and acknowledges the encrypted request, but never sends
the `SecurityCCNonceGet` it needs to reply.

1. Try the code at the keypad to confirm it isn't on the lock.
2. On site, take the batteries out for about 30 seconds (fresh batteries if
   possible), then refresh one value (e.g. Battery) in Z-Wave JS UI. If the lock
   answers, re-interview it with *Reset security classes* unticked, then press
   **Refresh** on the lock in the add-on to write its codes.
3. If it still doesn't answer, exclude the lock, factory reset it and include it
   again with S0 security, close to the controller, between guests. It comes
   back as a new node, so the add-on's lock may need to be discovered again.

Remotely, avoid re-interviewing the node, *Failed Nodes* remove/replace,
clearing associations, firmware updates and the lock's factory reset
configuration parameter: none of them can fix the secure session, and several
need someone at the lock to recover.

### A guest's code doesn't match what Airbnb suggested

See the note on Airbnb's suggested door code under *Guest codes*.

## Development

### Prerequisites

- Go 1.22+
- Node.js 20+
- Docker (for building container)

### Local Development

```bash
# Backend: point it at Home Assistant, and trust this machine like the HA
# sidebar so no API token is needed (local development only)
cd backend
export HA_URL=http://homeassistant.local:8123 HA_TOKEN=<long-lived token>
GLM_INGRESS_PROXY_IP=127.0.0.1 go run ./cmd/server -data ./data -static ../frontend/dist

# Frontend (separate terminal; proxies /api to :8099)
cd frontend
npm install
npm run dev

# Tests
cd backend && go test ./...
cd frontend && npx tsc --noEmit
```

### Developing against a Home Assistant box

`scripts/ha-dev.sh` (via `make ha-deploy`, `make ha-logs`, `make ha-follow`)
copies the repo over SSH into `/addons`, rebuilds the local add-on on the box
and restarts it. Set `HA_HOST` (default `homeassistant.local`); it needs the SSH
add-on with your key.

`backend/cmd/zwtest` talks to the Z-Wave JS server directly, through the same
shared connection as the add-on. Built for the box (`CGO_ENABLED=0 GOOS=linux
GOARCH=arm64 go build ./cmd/zwtest`) and run from the SSH add-on with
`SUPERVISOR_TOKEN` exported, `zwtest discover` shows the address Home
Assistant's Z-Wave JS integration reports and the one discovery picks, and
`zwtest info` connects to it. Neither contacts a lock; `get`, `set` and `clear`
do.

### Building Docker Image

```bash
docker build -t guest-lock-manager:dev .
```

### Project Structure

```
├── backend/
│   ├── cmd/server/          # Application entrypoint
│   └── internal/
│       ├── api/             # REST handlers and middleware (incl. token auth)
│       ├── auth/            # API tokens
│       ├── calendar/        # iCal parsing, sync, stays, code methods
│       ├── lock/            # HA integration, Z-Wave JS, lock monitor
│       ├── notify/          # Home Assistant notifications
│       ├── pin/             # Guest and static PIN reconcilers
│       ├── slotmap/         # Lock PIN management (slots, checks, clears)
│       ├── storage/         # SQLite repositories and migrations
│       └── websocket/       # Real-time updates
├── frontend/
│   └── src/
│       ├── components/      # UI components
│       ├── services/        # API and WebSocket clients
│       └── styles/          # Bootstrap customization
├── config.yaml              # Home Assistant addon config
├── Dockerfile               # Multi-stage distroless build
├── scripts/ha-dev.sh        # Dev loop against a Home Assistant box
└── specs/                   # Feature specifications
```

## API Documentation

See [contracts/openapi.yaml](specs/001-guest-lock-pins/contracts/openapi.yaml) for the complete REST API specification, [contracts/websocket.md](specs/001-guest-lock-pins/contracts/websocket.md) for live events, and [data-model.md](specs/001-guest-lock-pins/data-model.md) for the database.

## License

MIT
