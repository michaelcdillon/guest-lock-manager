# Quickstart: Guest Lock PIN Manager

**Feature**: 001-guest-lock-pins  
**Date**: 2025-12-07

## Prerequisites

### Development Environment

- **Go**: 1.22 or later
- **Node.js**: 20 LTS or later
- **Docker**: 24.0 or later (with BuildKit enabled)
- **Make**: For running build commands (optional but recommended)

### Home Assistant (for integration testing)

- Home Assistant OS 12.0+ or Supervised installation
- At least one lock entity configured (Z-Wave, Zigbee, or WiFi)
- Supervisor API access (automatic for addons)

## Repository Setup

```bash
# Clone the repository
git clone https://github.com/[org]/guest-lock-manager.git
cd guest-lock-manager

# Switch to feature branch
git checkout 001-guest-lock-pins
```

## Backend Development

### Initial Setup

```bash
cd backend

# Download dependencies
go mod download

# Verify build
go build ./...

# Run tests
go test ./...
```

### Running Locally

```bash
# Point at a Home Assistant instance
export HA_URL="http://homeassistant.local:8123"
export HA_TOKEN="your-long-lived-access-token"
# Optional, for direct Z-Wave. Without it the server is discovered: Home
# Assistant's Z-Wave JS integration is asked for its address, but an add-on
# hostname it reports only resolves inside Home Assistant, so set it here.
export ZWAVE_JS_UI_WS_URL="ws://homeassistant.local:3000"

# Treat requests from this machine like the HA sidebar (no API token needed).
# Only for local development: in the add-on only the Supervisor is trusted.
export GLM_INGRESS_PROXY_IP=127.0.0.1

# Run the server (database in ./data, UI from ../frontend/dist)
go run ./cmd/server -data ./data -addr :8099 -static ../frontend/dist

# Server starts on http://localhost:8099
```

### Environment Variables

| Variable | Required | Default | Description |
|----------|----------|---------|-------------|
| `HA_URL` | Outside the add-on | `http://supervisor/core` | Home Assistant base URL |
| `HA_TOKEN` | Outside the add-on | `SUPERVISOR_TOKEN` | Long-lived access token (the add-on uses the Supervisor token) |
| `ZWAVE_JS_UI_WS_URL` | No | discovered | Z-Wave JS server WebSocket URL, for direct Z-Wave reads/writes. Used when neither the add-on option nor Settings sets one; with none of the three, the address is discovered |
| `ZWAVE_JS_UI_CANDIDATES` | No | - | Comma-separated extra addresses for discovery to try, after the one Home Assistant reports and before `ws://core-zwave-js:3000` and `ws://localhost:3000` |
| `ZWAVE_JS_UI_API_KEY` | No | - | API key, if your Z-Wave JS server needs one |
| `ZIGBEE2MQTT_URL` | No | `http://localhost:8080` | Only used to detect Zigbee2MQTT |
| `GLM_INGRESS_PROXY_IP` | No | `172.30.32.2` | Peer address trusted as the HA sidebar (ingress); everything else needs an API token |

Command-line flags: `-addr` (default `:8099`), `-data` (database directory,
default `/data`), `-static` (built UI, default `./static`).

### Code Structure

```
backend/
├── cmd/server/main.go      # Entrypoint - start here
├── internal/
│   ├── api/                # HTTP handlers and routing
│   ├── calendar/           # iCal sync and parsing
│   ├── lock/               # Lock integrations
│   ├── pin/                # PIN generation logic
│   ├── storage/            # SQLite repository
│   └── websocket/          # Real-time updates
```

### Key Files to Understand First

1. `cmd/server/main.go` - Application bootstrap and dependency wiring
2. `internal/api/router.go` - All API routes defined here
3. `internal/storage/repository.go` - Data access patterns
4. `internal/pin/generator.go` - PIN generation strategies

## Frontend Development

### Initial Setup

```bash
cd frontend

# Install dependencies
npm install

# Start development server with HMR
npm run dev

# Frontend available at http://localhost:5173
```

### Connecting to Backend

The Vite dev server proxies `/api` (including the WebSocket) to
`http://localhost:8099`, so no configuration is needed. With
`GLM_INGRESS_PROXY_IP=127.0.0.1` on the backend, no API token is needed either;
otherwise the page asks for one.

### Code Structure

```
frontend/
├── src/
│   ├── index.html          # Single page entry
│   ├── main.ts             # Bootstrap and routing
│   ├── components/         # UI components
│   ├── services/           # API and WebSocket clients
│   └── styles/             # SCSS with Bootstrap
```

### Building for Production

```bash
npm run build
# Output in dist/ - copied to backend during Docker build
```

## Docker Development

### Building the Image

```bash
# From repository root
docker build -t guest-lock-manager:dev .

# Build for specific platform (e.g., Raspberry Pi)
docker build --platform linux/arm64 -t guest-lock-manager:dev-arm64 .
```

### Running Locally

```bash
docker run -d \
  --name glm-dev \
  -p 8099:8099 \
  -v $(pwd)/data:/data \
  -e HA_URL="http://host.docker.internal:8123" \
  -e HA_TOKEN="your-token" \
  guest-lock-manager:dev
# Outside Home Assistant there is no ingress, so the API needs a token. To
# create the first one, also pass -e GLM_INGRESS_PROXY_IP=<your machine's IP
# as seen by the container>, open Settings → API tokens, then remove it.
```

### Multi-arch Build (for release)

```bash
docker buildx build \
  --platform linux/amd64,linux/arm64 \
  -t ghcr.io/[org]/guest-lock-manager:latest \
  --push .
```

## Testing

### Backend Tests

```bash
cd backend

# Run all tests
go test ./...

# Run with coverage
go test -cover ./...

# Run specific package tests
go test ./internal/pin/...

# Run with race detector
go test -race ./...
```

### Frontend Tests

```bash
cd frontend

# Run Jest tests
npm test

# Run with coverage
npm run test:coverage
```

### Integration Tests

```bash
# Requires running Home Assistant instance
cd backend
HA_URL=http://localhost:8123 HA_TOKEN=xxx go test -tags=integration ./...
```

## Home Assistant Addon Development

### Local Addon Testing

1. Copy repository to HA `/addons/` directory:
   ```bash
   scp -r . root@homeassistant.local:/addons/guest-lock-manager
   ```

2. In Home Assistant:
   - Go to Settings → Add-ons → Add-on Store
   - Click ⋮ → Repositories → Check for updates
   - Find "Guest Lock Manager" under Local add-ons
   - Install and start

3. View logs:
   ```bash
   ha addons logs local_guest-lock-manager
   ```

Or use the dev loop, which copies the repo over SSH, rebuilds and restarts the
local add-on (needs the SSH add-on with key access):

```bash
HA_HOST=homeassistant.local make ha-deploy   # build, install/rebuild, restart
make ha-logs                                 # recent add-on logs
make ha-follow                               # follow logs
```

See `scripts/ha-dev.sh` for the other commands and settings.

### Addon Configuration

The addon is configured via `config.yaml` in the repository root:

```yaml
name: "Guest Lock Manager"
version: "0.1.0"
slug: "guest-lock-manager"
description: "Manage IOT lock PINs for short-term rentals"
arch:
  - amd64
  - aarch64
ingress: true
ingress_port: 8099
options:
  log_level: info
schema:
  log_level: str
```

## Development Workflow

### Making Changes

1. Create feature branch from `001-guest-lock-pins`
2. Make changes following [Constitution](/.specify/memory/constitution.md)
3. Run `go fmt` and `go vet` before committing
4. Write/update tests for changes
5. Update API docs if endpoints changed
6. Create PR with conventional commit message

### Code Quality Checks

```bash
# Backend
cd backend
go fmt ./...
go vet ./...
golangci-lint run

# Frontend
cd frontend
npm run lint
npm run type-check
```

## Troubleshooting

### Common Issues

**"Cannot connect to Home Assistant"**
- Verify `HA_URL` is accessible from your development machine
- Ensure token has correct permissions (long-lived access token)
- Check if HA is running and API is enabled

**"Database locked"**
- Only one process can write to SQLite at a time
- Stop other instances before starting development server

**"Lock not responding"**
- Check lock is online in Home Assistant
- Verify entity_id is correct
- For Z-Wave: check Z-Wave JS UI is running

**"Frontend not connecting to WebSocket"**
- Verify CORS is configured in backend for development origin
- Check browser console for WebSocket errors
- Ensure backend is running before starting frontend

## Next Steps

After setup is complete:

1. Review [spec.md](./spec.md) for feature requirements
2. Review [plan.md](./plan.md) for architecture decisions
3. Check [data-model.md](./data-model.md) for entity definitions
4. See [contracts/openapi.yaml](./contracts/openapi.yaml) for API specification
5. Run `/speckit.tasks` to generate implementation task list



