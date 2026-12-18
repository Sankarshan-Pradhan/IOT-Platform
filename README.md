# 🌐 Industrial IoT Platform Mono-Repo

[![Go Version](https://img.shields.io/badge/Go-1.24+-00ADD8?style=flat&logo=go)](https://golang.org)
[![React](https://img.shields.io/badge/React-18-61DAFB?style=flat&logo=react)](https://react.dev)
[![Vite](https://img.shields.io/badge/Vite-6-646CFF?style=flat&logo=vite)](https://vitejs.dev)
[![TimescaleDB](https://img.shields.io/badge/TimescaleDB-PostgreSQL_16-FDB515?style=flat&logo=postgresql)](https://timescale.com)
[![Redis](https://img.shields.io/badge/Redis-7_Alpine-DC382D?style=flat&logo=redis)](https://redis.io)
[![MQTT](https://img.shields.io/badge/MQTT-Mosquitto_2.1_DynSec-660066?style=flat&logo=eclipsemosquitto)](https://mosquitto.org)
[![Firebase](https://img.shields.io/badge/FCM-HTTP_v1_Push-FFCA28?style=flat&logo=firebase)](https://firebase.google.com)
[![ESP32](https://img.shields.io/badge/Firmware-ESP32_+_DHT22-E7352C?style=flat&logo=espressif)](https://espressif.com)
[![Docker](https://img.shields.io/badge/Docker-Compose_Ready-2496ED?style=flat&logo=docker)](https://docker.com)
[![Tailwind CSS](https://img.shields.io/badge/Tailwind-v3-38B2AC?style=flat&logo=tailwind-css)](https://tailwindcss.com)
[![Tests](https://img.shields.io/badge/Unit_Tests-58_Passing-success?style=flat&logo=go)](https://golang.org)

A high-performance, enterprise-grade multi-tenant IoT platform designed for high-throughput time-series telemetry ingestion, distributed Redis L1 caching, zero-latency SSE streaming, Google Firebase Cloud Messaging (FCM) mobile push alerts, two-way hardware actuation, auto-scaling radial gauges, TimescaleDB continuous aggregates, data exports, remote OTA firmware updates, and single-command containerization.

---

## 📚 Subsystem Documentation Directory (Internal Guides)

If you are new to the platform or exploring specific subsystems, each component includes its own dedicated, in-depth documentation:

| Subsystem / Module | Deep-Dive Documentation | Key Topics Covered |
| :--- | :--- | :--- |
| **📖 Complete User Guide** | **[`USER_GUIDE.md`](./USER_GUIDE.md)** | Step-by-step walkthrough for end users: Docker/local setup, workspaces, channels, claim tokens, ESP32/simulator onboarding, Live Dashboard, OTA updates, alerts & troubleshooting. |
| **⚙️ Backend API & Ingestion** | **[`backend/README.md`](./backend/README.md)** | Go 1.24 REST API, Paho MQTT subscriber, Mosquitto DynSec provisioning, internal Device CA / mTLS CSR onboarding, tenant-scoped SSE, Redis L1 cache, BOLA security, and unit tests. |
| **📊 Frontend Dashboard** | **[`frontend/README.md`](./frontend/README.md)** | React 18 + Vite 6 UI, Operator Cockpit, auto-scaling radial gauges, Chart.js trends, FCM push manager, and Nginx reverse proxy. |
| **📡 Edge Firmware (Root)** | **[`firmware/README.md`](./firmware/README.md)** | ESP32 + DHT22 architecture, 8s DHCP reconnect backoff, MQTT LWT status, two-way downlink actuation, and offline node simulator. |
| **⚡ ESP32 PlatformIO Node** | **[`firmware/esp32-dht22/README.md`](./firmware/esp32-dht22/README.md)** | PlatformIO build setup, ArduinoJson 7 migration, compile-time `config.h` provisioning, and fail-safe dual-partition OTA. |
| **🐳 Container Infrastructure** | **[`infra/README.md`](./infra/README.md)** | Docker Compose services (TimescaleDB, Mosquitto, Redis, Backend, Frontend), volumes, healthchecks, and `init.sql` migrations. |
| **🔔 FCM Mobile Push Alerts** | **[`infra/fcm/README.md`](./infra/fcm/README.md)** | Google Cloud Firebase service account setup, HTTP v1 API OAuth2 RS256 token minting, and mobile lockscreen notifications. |
| **📑 Engineering Docs Hub** | **[`docs/README.md`](./docs/README.md)** | System architecture overview, API specifications, database design index, and hardware pinout index. |
| **🗄️ Database Schema & Rollups** | **[`docs/database_schema.md`](./docs/database_schema.md)** | TimescaleDB hypertable partitioning, continuous aggregates (`1m`/`5m`/`1h`), and 10k retention engine. |
| **🔌 Hardware Wiring Guide** | **[`docs/esp32_dht22_wiring_guide.md`](./docs/esp32_dht22_wiring_guide.md)** | ESP32 DevKit pinout schematics, DHT22 pull-up resistor wiring, AC/DC relay connections, and status LEDs. |

---

## 📑 Table of Contents

- [📚 Subsystem Documentation Directory](#-subsystem-documentation-directory-internal-guides)
- [⚡ Quick Start for New Users (1-Command Boot)](#-quick-start-for-new-users-1-command-boot)
- [🧭 Complete End-to-End User Journey](#-complete-end-to-end-user-journey)
- [📡 What is Over-The-Air (OTA) Update?](#-what-is-over-the-air-ota-update-simple-explanation)
- [🏛️ System Architecture](#️-system-architecture)
- [🚀 Enterprise Production Features](#-enterprise-production-features)
- [🔌 API Reference Summary](#-api-reference-summary)
- [🛠️ Services Breakdown](#️-services-breakdown)
- [💻 Local Development Setup (Without Docker)](#-local-development-setup-without-docker)
- [🔌 Firmware Flashing Guide (Physical ESP32)](#-firmware-flashing-guide-physical-esp32)
- [💡 Troubleshooting & FAQ](#-troubleshooting--faq)
- [📂 Repository Structure & Quick Links](#-repository-structure)

---

## ⚡ Quick Start for New Users (1-Command Boot)

You can run the **entire platform** (Database, MQTT Broker, Backend API, and Frontend Dashboard) with a single command:

### 1. Prerequisites
- [Docker Desktop](https://www.docker.com/products/docker-desktop/) installed and running.
- [Git](https://git-scm.com/) installed.

### 2. Launch Stack
```bash
git clone <repository-url>
cd iot-platform
docker compose up -d --build
```

### 3. Open Application
* **Web Dashboard:** [`http://localhost:3000`](http://localhost:3000)
* **Backend Healthcheck:** [`http://localhost:8080/health`](http://localhost:8080/health)

**Default Superuser Credentials:**
| Field | Value |
|---|---|
| **Username** | `admin` |
| **Password** | `admin123` |

### 4. Optional: Stream Demo Data Without Hardware
To simulate virtual ESP32 sensor nodes streaming live telemetry into your dashboard:
```bash
go run firmware/tools/simulate_nodes.go
```

> **To stop all services later:** Run `docker compose down`.

---

## 🧭 Complete End-to-End User Journey

```mermaid
flowchart LR
    A["1. Sign Up & Login"] --> B["2. Create Workspace"]
    B --> C["3. Groups & Channels"]
    C --> D["4. Add / Assign Devices"]
    D --> E["5. Flash ESP32 Hardware"]
    E --> F["6. Live Monitoring & Alerts"]
```

### Step 1: Sign Up & Login
1. Open [`http://localhost:3000`](http://localhost:3000).
2. Switch to the **Register New User** tab on the login screen.
3. Enter your **Full Name**, **Mobile Number**, **Email**, **User ID / Username**, and **Password**.
4. Log into your dedicated operator session.

### Step 2: Create Your Workspace (Multi-Tenant Isolation)
1. On initial login, new users are greeted by the **Step 1: Workspace Setup** onboarding card.
2. Enter a **Workspace Name** (e.g. *Smart Factory Alpha*, *Greenhouse Zone 1*) and slug.
3. Click **Create Workspace & Continue**.
4. All telemetry, channels, devices, guardrails, and alarms are isolated strictly to your workspace.
5. Users can also delete workspaces (including their default workspace) anytime. When 0 workspaces remain, the view seamlessly resets to the setup card.

### Step 3: Groups & Telemetry Channels
1. In the sidebar, click **Groups & Channels**.
2. Click **+ Add Channel**:
   - **Channel Name**: e.g., *Deep Freeze Units*
   - **Group Name**: e.g., *Refrigeration*, *HVAC*, *Assembly Line*
   - **Topic Route**: e.g., `channels/chan-cold-01/telemetry`
3. Channels organize edge devices into logical zones and unified MQTT topics.

### Step 4: Register or Provision Sensor Devices
Click **Add Device** to open the 3-tab device modal (`AddDeviceModal.jsx`):

- **Claim Token (Zero-Touch Onboarding — Recommended)**:
  - Open the **Claim Token** tab, configure **Name Prefix**, **Device Type**, **Channel**, **Max Uses** (`1` for a single node or `>1` for multi-device fleets), **Expires**, and optional security policies (**Require X.509 mTLS (CSR)** and **Allow Re-Claim by Same Hardware**), then click **Generate Claim Token**.
  - Copy the generated bootstrap claim token (`prov_...`). Depending on `PROVISIONING_SECURITY_MODE` (`hybrid` default, `token_only`, or `mtls_strict`):
    - **Token Mode**: The device exchanges `prov_...` via `POST /api/v1/devices/claim` for a permanent `auth_token` (`dev_tok_...`) persisted into NVS.
    - **AWS-Style X.509 mTLS Mode (`csr_pem`)**: The device generates an on-chip ECDSA P-256 keypair + CSR (private key never leaves the node) and exchanges `prov_...` + `csr_pem` for a CA-signed client certificate (`CN = <tenant_id>:<device_id>`).
- **Register New (Direct Registration)**:
  - Open the **Register New** tab, enter a **Device Identifier** (e.g. `esp32-dht22-01`) and **Device Display Name**, and click **Register Device**.
  - Copy the **Device Auth Token** (`dev_tok_...`) and **MQTT Username** (`<tenant_id>:<device_id>`). You can reveal, copy, or rotate tokens, inspect/revoke X.509 certificates, or quarantine/restore a device without deleting its telemetry from **Clients / Devices**.
- **Existing (Channel Assignment)**:
  - On any channel card, click **Add Device**, pick an existing workspace sensor under the **Existing** tab, and click **Assign Device to Channel** (or click `x` on a channel badge to unlink).

### Step 5: Connect Physical Hardware (ESP32 via PlatformIO) or Simulator
1. Connect your ESP32 via USB and open `firmware/esp32-dht22` in **PlatformIO** (or use your own firmware targeting the platform's HTTP/MQTT/Claim protocol).
2. Set `MQTT_BROKER` in `config.h` to your host machine's LAN IP (`192.168.x.x`), and optionally enable `USE_TLS` / `USE_MTLS_PROVISIONING` for encrypted HTTPS/MQTTS + ECDSA CSR onboarding.
3. Upload the firmware, then either:
   - Connect to the ESP32 SoftAP **`IoT-Setup-XXXX`** (default pass: `iot-setup-2026`), open `http://192.168.4.1`, enter Wi-Fi + Server IP + your **Claim Token** (`prov_...`) or manual device token (and optionally check **Use X.509 mTLS Certificate Provisioning**), and click **Save & Provision Device**; **or**
   - Hardcode `WIFI_SSID`, `WIFI_PASSWORD`, and `CLAIM_TOKEN` (or `DEVICE_ID`, `TENANT_ID`, `DEVICE_AUTH_TOKEN`) directly in `config.h`.
4. Once provisioned, the ESP32 authenticates to Mosquitto via `<tenant_id>:<device_id>` (token or mTLS client certificate) and streams telemetry every 5s over Wi-Fi without needing USB.
5. **Simulator testing (no hardware needed):**
   - Classic token claim: `go run firmware/tools/simulate_nodes.go -claim-token <prov_...>`
   - AWS-style ECDSA CSR + mTLS claim: `go run firmware/tools/simulate_nodes.go -mtls -broker ssl://localhost:8883 -insecure -claim-token <prov_...>`

### Step 6: Live Telemetry Visualization
- Navigate to **Live Dashboard**.
- Pick any device in the top **Active Sensors** selector strip.
- **Offline Privacy Guard:** When a device is `offline` (no hardware connected), previously stored readings are hidden (`No Device Connected (Offline)`) so stale metrics are never presented as live data. Click **View Stored History** anytime to inspect archived database records, or connect your ESP32 to stream live metrics automatically.
- View **Live Metric Cards** or switch to **Auto-Scaling Radial Gauges** (Temperature, Humidity, Signal Reception with dynamic headroom padding).
- Your visualization preferences (Card vs Gauge, and Line vs Area vs Stepped vs Bar chart) **persist in `localStorage`**.
- Analyze **Interactive Charts** (continuous 5s updates + zero-latency SSE).
- Toggle **Compare Mode** to evaluate two online sensors side-by-side with synchronized historical telemetry downsampling and zero-latency SSE live updates.
- Export sensor datasets to **CSV** or **JSON** with one click.

---

## 📡 What is Over-The-Air (OTA) Update? (Simple Explanation)

**Over-The-Air (OTA)** means updating your ESP32's software **wirelessly over Wi-Fi without needing a USB cable**.

### The Problem It Solves
Imagine an ESP32 mounted 15 feet high on a factory ceiling or sealed inside a waterproof box. If you need to fix a bug or change calculation logic:
- **Without OTA**: You have to bring a ladder and a laptop, climb up, plug in a USB cable, and re-flash the board.
- **With OTA**: You compile your code on your laptop, upload the `.bin` file in **Live Dashboard → Device Actuation & Downlink Control → Flash OTA** (enter **Version**, **Device Type** e.g. `esp32`, optional **Release Notes**, choose your `.bin` file, click **Upload .bin**), select the uploaded package, and click **Flash**. The ESP32 downloads the update over Wi-Fi, flashes its own memory, and restarts automatically!

> **LAN Reachability Tip:** Set `PUBLIC_SERVER_URL` in `.env` / `docker-compose.yml` to your host PC's LAN IP (e.g., `http://192.168.1.50:8080`) or browse the dashboard via `http://<YOUR_LAN_IP>:3000` so the ESP32 receives a reachable download URL rather than `localhost`.

### Fail-Safe "Two-Room" Partitioning
The ESP32 flash memory is split into two slots (**OTA_0** and **OTA_1**):
1. While your device runs in Slot A, it downloads the new code into Slot B.
2. Only after the file is 100% verified does it switch to Slot B and reboot.
3. If Wi-Fi drops midway through downloading, the device safely discards the download and keeps running in Slot A — **it never bricks or dies**.

---

## 🏛️ System Architecture

```
                                  +---------------------------------------+
                                  |   ESP32 Microcontroller Nodes         |
                                  |   (DHT22 Temp, Humidity, Relays, LED) |
                                  +---------------------------------------+
                                           |                      ^
            Upstream Telemetry (Every 5s)  |                      | Downlink Commands
            Topic: devices/<id>/telemetry  |                      | Topic: devices/<id>/commands
            QoS 1, LWT: "offline"          v                      | ACK: devices/<id>/command_ack
                                  +---------------------------------------+
                                  |   Eclipse Mosquitto Broker (:1883)    |
                                  |   - Native TCP MQTT on Port 1883      |
                                  |   - WebSocket MQTT on Port 9001       |
                                  +---------------------------------------+
                                                       |
                                                       | Paho MQTT Subscriber / Publisher
                                                       v
                                  +---------------------------------------+
                                  |         Go Backend Server (:8080)     |
                                  |  - Dual Mode (TimescaleDB + In-Memory)|
                                  |  - SSE Broker (:stream, 0ms latency)  |
                                  |  - Device Registry & CRUD Handlers    |
                                  |  - Dynamic Channel Aggregation Engine |
                                  |  - Outbound Alert Dispatchers         |
                                  |  - Continuous Rollups & Downsampler   |
                                  |  - CSV/JSON Data Streaming Exporter   |
                                  |  - OTA Firmware Binary Server         |
                                  +---------------------------------------+
                                           |                      |
             SQL Writes & Continuous Aggs  |                      | Real-Time SSE Stream / REST API
                                           v                      v
        +-------------------------------------+        +-------------------------------------+
        |     TimescaleDB (PostgreSQL 16)     |        |   React 18 + Vite Dashboard (:3000) |
        |  ├── users, tenants, channels       |        |  ├── Workspaces & Tenancy Manager   |
        |  ├── devices (channel_id FK)        |        |  ├── Groups & Telemetry Channels    |
        |  ├── notification_channels (Alerts) |        |  ├── Assign Existing Device Modal   |
        |  ├── firmware_packages (OTA .bin)   |        |  ├── Live 0ms SSE Telemetry Stream  |
        |  ├── rules & alarms                 |        |  ├── Storage Meter Badge & Prune    |
        |  ├── telemetry (Hypertable)         |        |  ├── Device Control Panel (Relays)  |
        |  ├── telemetry_1m/5m/1h (Rollups)   |        |  ├── Rollup Downsampling (1m/5m/1h) |
        |  ├── device_commands & logs         |        |  └── CSV/JSON Data Export Trigger   |
        |  └── 10k FIFO + 30-Day Retention    |        +-------------------------------------+
        +-------------------------------------+
```

---

## 🚀 Enterprise Production Features

### 1. Two-Way Downlink Device Control & Actuation
- **MQTT Topics:** Dispatches to `devices/{id}/commands`, receives ACKs on `devices/{id}/command_ack`.
- **Supported Actions:**
  - `set_relay`: Turn physical AC/DC equipment ON/OFF (`state: true | false`) with direct GPIO 26 pin switching on hardware nodes.
  - `toggle_led`: Control onboard status LED.
  - `set_interval`: Adjust sensor sampling frequency remotely (1s to 60s).
  - `reboot`: Trigger remote microcontroller reboot via `ESP.restart()`.
- **UI:** Interactive controls in [`DeviceControlPanel.jsx`](frontend/src/components/DeviceControlPanel.jsx).

### 2. Zero-Latency Real-Time Streaming (Server-Sent Events)
- **SSE Broker:** [`backend/handlers/sse.go`](backend/handlers/sse.go) on `GET /api/v1/telemetry/stream`.
- **Events Broadcasted:** `telemetry` (0ms push), `alarm` (guardrail violations), `command_ack` (device receipts).
- **UI:** Animated pulse badge with automatic fallback to 5s polling.

### 3. Hierarchical Groups, Channels & Device Linking
- **Relational Schema:** `tenants` → `channels` → `devices`.
- **Channel Assignment:** Assign, move, or unlink previously created devices with 1 click.
- **Dynamic Node Counting:** Channels report real connected devices count via `devices_count` subqueries.

### 4. Outbound Alert Notification Channels
- **Supported Providers:** **Discord** Webhooks, **Slack** Incoming Webhooks, and custom **HTTP POST Webhooks**.
- **Automated Dispatch:** Triggers instant alert payloads whenever a `CRITICAL` alarm fires.

### 5. TimescaleDB Continuous Aggregates & Downsampling
- **Continuous Views:** 1-minute (`telemetry_1m`), 5-minute (`telemetry_5m`), and 1-hour (`telemetry_1h`) rollups.
- **Data Retention Policy:** Automatically drops raw hypertable data older than 30 days.

### 6. Historical Data Export & Reporting (CSV & JSON)
- **Streaming Exporter:** [`backend/handlers/export.go`](backend/handlers/export.go) on `GET /api/v1/devices/{id}/telemetry/export`.
- **Formats:** Download CSV or JSON formatted history straight from the chart toolbar.

### 7. Zero-Touch Device Provisioning (Switchable Token & AWS-Style mTLS CSR), OTA & MQTT ACLs
- **Switchable Provisioning Security Mode (`PROVISIONING_SECURITY_MODE`)**:
  - `hybrid` (default): Supports both classic `auth_token` onboarding and AWS IoT Core–style **X.509 mTLS (`CreateCertificateFromCsr`)** onboarding side-by-side.
  - `token_only`: Instant rollback switch to classic `auth_token` provisioning only (disables CSR certificate issuance).
  - `mtls_strict`: Enforces CSR-based mTLS certificates on `/api/v1/devices/claim` and disables silent same-hardware re-claiming by default.
- **Internal ECDSA Device CA & CSR Signing (`backend/handlers/provisioning_ca.go`)**: Devices generate an ECDSA P-256 keypair + PKCS#10 CSR locally (on ESP32 via `mbedtls` or in `simulate_nodes.go`), keeping private keys off the server and network. `ClaimDevice` verifies the CSR signature, enforces `Subject.CommonName = <tenant_id>:<device_id>`, signs an X.509 client certificate (`DEVICE_CERT_TTL_DAYS`, default `90`), and tracks serials/fingerprints in `device_certificates`.
- **Transactional Claim-Token Bootstrap (`POST /api/v1/devices/claim`)**: Operators generate expiring, single-use or batch claim tokens (`prov_...`) with optional `require_mtls` and `allow_reclaim` flags. Claims execute inside an atomic PostgreSQL transaction (`SELECT ... FOR UPDATE`), prevent duplicate `device_id` overwrites/hijacking (`409 Conflict`), honor `TRUSTED_PROXIES` for accurate client IP resolution, and enforce Redis-backed rate limiting.
- **Certificate Renewal, CRL & Non-Destructive Quarantine**: Devices renew expiring certs via `POST /api/v1/devices/renew-cert`; operators can revoke individual certificates (`POST /api/v1/devices/{id}/certificates/{serial}/revoke`, updating `GET /api/v1/provisioning/crl.pem`) or quarantine/restore an entire device (`POST /api/v1/devices/{id}/revoke`, `/restore`) to block MQTT/HTTP/OTA access immediately while preserving historical telemetry and recording events in `provisioning_audit_logs`.
- **Enforced Per-Device Authentication, Token Hashing & Dedicated Encryption Key**: HTTP ingestion (`POST /api/v1/devices/{id}/telemetry`, `/command_ack`) and OTA binary downloads (`GET /api/v1/ota/firmware/{file}`) accept verified mTLS client certs or validate `X-Device-Token` / `Authorization: Bearer` against SHA-256 `auth_token_hash`. Encrypted reveal tokens (`auth_token_enc`) support a dedicated `DEVICE_TOKEN_ENC_KEY` decoupled from `JWT_SECRET` (with legacy fallback decryption).
- **Mosquitto Dynamic Security & Auto-Reconciliation**: Anonymous MQTT is disabled (`allow_anonymous false`); the Go backend syncs `<tenant_id>:<device_id>` credentials (or passwordless mTLS identities for `use_identity_as_username=true` via [`infra/mosquitto-mtls.conf.example`](infra/mosquitto-mtls.conf.example)) and strict `tenants/<tenant_id>/devices/<device_id>/...` ACLs via `$CONTROL/dynamic-security/v1`, automatically reconciling all devices on MQTT connect and DB startup.
- **Persistent Firmware Storage & Integrity**: Dedicated Docker volume (`firmware_data:/app/data/firmware`) preserves uploaded `.bin` firmware packages with SHA-256 checksums (`checksum_sha`) included in OTA commands.
- **Production Safety Guardrails**: Set `APP_ENV=production` with [`.env.example`](.env.example), [`docker-compose.prod.yml`](docker-compose.prod.yml), [`infra/mosquitto-mtls.conf.example`](infra/mosquitto-mtls.conf.example), and [`frontend/nginx-mtls.conf.example`](frontend/nginx-mtls.conf.example) to enforce non-default secrets, restricted `CORS_ALLOWED_ORIGINS`, HTTPS/mTLS termination, and MQTTS (`8883`) TLS/mTLS configuration.

### 8. End-to-End Multi-Stage Containerization
- **Backend:** `golang:1.24-alpine` → `alpine:3.20` with integrated healthchecks and persistent firmware volumes.
- **Frontend:** `node:20-alpine` → `nginx:alpine` with reverse proxy and SSE buffering disabled.
- **Orchestration:** Single root [`docker-compose.yml`](docker-compose.yml) managing explicit startup dependencies (`mosquitto: condition: service_started`, `postgres: condition: service_healthy`, `redis: condition: service_started`).

### 9. Resilient MQTT Ingestion & Auto-Healing Worker
- **Zero-Drop Auto-Reconnect:** The Go backend features an asynchronous 5-second health worker that continuously verifies broker connectivity via `MQTTService.IsConnected()`.
- **Cold-Boot Fault Tolerance:** If Mosquitto boots after the backend or restarts dynamically, the worker automatically re-establishes the connection and re-subscribes to all telemetry channels.
- **Stable DHCP Reconnection Backoff:** Microcontroller firmware starts with an 8,000 ms backoff (`INITIAL_BACKOFF_MS = 8000`) ensuring the ESP32 never aborts during DHCP negotiation.
- **Unlimited Fleet Provisioning:** Workspaces have **zero artificial device caps**. Unprovisioned nodes are rejected by default (`ALLOW_AUTO_PROVISION=false`); use multi-use claim tokens (`max_uses`) in the **Claim Token** tab to onboard fleets of concurrent ESP32 boards securely.
- **High-Throughput Write Path:** Warm in-memory device auth cache, unlocked Redis L1 writes, debounced device online heartbeats, 5-second per-tenant guardrail rule cache, and Postgres pool tuning (`SetMaxOpenConns(20)`) push concurrent HTTP telemetry ingestion past `~1,900–2,130 req/s` with Redis read hits at `~3,500+ req/s`.

### 10. Automated Global Telemetry Retention & Pruning (10,000 Record Cap)
- **Automatic Pruning Worker:** An asynchronous 30-second background worker periodically checks if total telemetry rows exceed `MAX_TELEMETRY_RECORDS` (default: 10,000).
- **Fast Time-Cutoff Deletion:** Efficiently finds the 10,000th newest record timestamp and removes all older records without blocking real-time telemetry ingestion or adding latency to edge nodes.
- **Storage Protection:** Prevents storage unbounded growth on persistent TimescaleDB hypertables while preserving continuous aggregate views (`telemetry_1m`, `telemetry_5m`, `telemetry_1h`) for historical analytics.
- **On-Demand & Monitoring APIs:** Real-time storage stats via `GET /api/v1/telemetry/stats` and manual pruning triggers via `POST /api/v1/telemetry/prune`.

### 11. Real-Time Device Offline & Stale Timeout Detection
- **MQTT Last Will and Testament (LWT):** Mosquitto automatically dispatches `"offline"` to `devices/{id}/status` upon unexpected edge node disconnections, immediately updating the database and broadcasting via SSE.
- **60-Second Silence Heartbeat Worker:** Go backend continuously monitors telemetry transmission timestamps, automatically transitioning silent nodes to `"offline"` state.
- **Dynamic SSE Status Badges & Offline Archive Guard:** The React dashboard listens to `device_status` events, clears live snapshots when a node goes `offline`, hides previously stored telemetry behind an explicit **View Stored History** toggle while disconnected, and renders `—` / `Offline` on device selector and inventory cards.

### 12. Enterprise Security, Tenant Scoping & BOLA Immunity
- **Broken Object Level Authorization (BOLA) Prevention:** Strict caller ownership checks (`h.userOwnsTenant`) protect all device actuation commands (`POST /commands`), OTA updates (`POST /ota`), token regeneration (`POST /token`), device deletions (`DELETE /devices/{id}`), and telemetry exports. All dashboard telemetry, export, and device-delete requests pass explicit `?tenant_id=` scoping so even admin impersonation views stay strictly isolated to the inspected workspace.
- **Tenant-Scoped SSE Streaming Broker:** Real-time Server-Sent Events broker (`/api/v1/telemetry/stream`) enforces workspace isolation via `BroadcastTenant()`. Subscribers with `?tenant_id=` (including admin impersonation sessions) receive events exclusively for that workspace, and in-memory fallbacks never leak `Default Organization` data across tenants.
- **Cascaded Device & Cache Deletions:** Deleting a device purges all corresponding entries from `devices`, `latest_telemetry`, `telemetry`, `device_commands`, and Redis L1 cache (`DeleteLatestTelemetry`), preventing dangling or stale readings on re-registered IDs.
- **JWT Authorization Precedence:** Go backend strictly prioritizes user JWT session claims (`Authorization: Bearer <jwt>` and `?token=<jwt>`) over static admin API keys, preventing privilege escalation.
- **Client-Side Secret Elimination:** Removed static admin fallback secrets from frontend bundles; all web UI interactions are authenticated via signed JWT tokens.
- **Workspace Deletion Guards:** System workspaces (such as `default-org` or UUID `a0000000-0000-0000-0000-000000000001`) and workspaces owned by other users cannot be deleted by regular users.
- **IP-Based Login Rate Limiting:** Sliding-window rate limiter prevents automated brute-force attacks on `/api/v1/auth/login`.

### 13. Distributed Redis L1 Caching & Session Management
- **Sub-Millisecond Read Acceleration:** Dedicated Redis 7 container caches latest telemetry snapshots (`GET /api/v1/devices/{id}/telemetry/latest`), continuous aggregate queries, and user sessions.
- **Smart Cache Invalidation:** Real-time cache eviction triggers upon device deletion or new telemetry ingestion.
- **Cache Health & Operator Widget:** Live hit/miss ratios, key counts, and memory usage are visible in the dashboard via `RedisCacheWidget.jsx`, with an admin 1-click cache purge button (`POST /api/v1/system/cache-flush`).

### 14. Google Cloud Firebase Cloud Messaging (FCM) HTTP v1 Push Delivery
- **Modern HTTP v1 Standard:** Replaced deprecated legacy endpoints with Google's secure HTTP v1 API (`https://fcm.googleapis.com/v1/projects/{project_id}/messages:send`).
- **OAuth2 RS256 JWT Token Minting:** Signs service account credentials natively in Go using PKCS#8 / PKCS#1 private keys with automated 5-minute safety caching.
- **Background Operator Alerting:** Operators register browser or mobile tokens to receive real-time push alerts on their phones when away from the console.
- **Automatic Stale Token Pruning:** Backend automatically catches Google `UNREGISTERED` / `404` error responses and cleans up expired tokens from PostgreSQL.

### 15. Dynamic Auto-Scaling Radial Gauges & View Persistence
- **Adaptive Sensor Range Detection:** Gauges compute min/max limits dynamically with 15% headroom padding and clean steps for extreme conditions (cryogenic chillers, high-temp ovens, industrial pressures).
- **Dynamic 4-Color Threshold Zones:** Optimal, Normal, Warning, and Critical zones adjust automatically to the computed scale with an emerald `[AUTO]` indicator badge.
- **localStorage Preference Persistence:** Toggle between digital cards and radial gauges, as well as chart styles (Line, Area, Stepped, Bar), persists in the browser across sessions.

---

## 🔌 API Reference Summary

| Method | Endpoint | Auth Required | Description |
|---|---|---|---|
| `POST` | `/api/v1/auth/register` | Public | Register new user account (with mobile OTP verification) |
| `POST` | `/api/v1/auth/login` | Public (Rate-Limited) | Authenticate and obtain JWT token + HttpOnly refresh session |
| `GET` | `/api/v1/auth/google/config` | Public | Check if Google OAuth Sign-In is enabled on the backend |
| `GET` | `/api/v1/auth/google/start` | Public | Start Google OAuth 2.0 PKCE login redirect flow |
| `GET` | `/api/v1/auth/google/callback` | Public | Handle Google OAuth callback and issue one-time exchange code |
| `POST` | `/api/v1/auth/google/exchange` | Public (Rate-Limited) | Exchange one-time `google_code` for platform JWT + refresh session |
| `POST` | `/api/v1/auth/google/token` | Public (Rate-Limited) | Exchange verified Google OIDC `id_token` for platform session |
| `POST` | `/api/v1/auth/refresh` | Public (Cookie / Token) | Rotate refresh session and issue a fresh JWT access token |
| `POST` | `/api/v1/auth/logout` | Public (Session) | Revoke current refresh session and clear refresh cookie |
| `GET` | `/api/v1/system/cache-stats` | Protected | Live Redis cache hit ratio, memory & key statistics |
| `POST` | `/api/v1/system/cache-flush` | Protected (Admin Only) | Flush distributed Redis cache keys |
| `GET` | `/api/v1/notifications/fcm/config` | Protected | Firebase Cloud Messaging public configuration |
| `GET` | `/api/v1/notifications/fcm/tokens` | Protected (Scoped) | Query registered FCM mobile push device tokens |
| `POST` | `/api/v1/notifications/fcm/token` | Protected | Register mobile/browser device token for FCM push alerts |
| `DELETE` | `/api/v1/notifications/fcm/token/{id}` | Protected | Unregister FCM mobile device token |
| `POST` | `/api/v1/notifications/fcm/test` | Protected | Dispatch instant simulated FCM push notification |
| `GET` | `/api/v1/auth/me` | Protected | Fetch current authenticated user profile |
| `GET` | `/api/v1/users` | Protected (Admin Only) | User directory and workspace counts |
| `GET` | `/api/v1/tenants` | Protected (Scoped) | List workspaces owned by caller (or all for Admin) |
| `POST` | `/api/v1/tenants` | Protected | Create new workspace (locked to caller ID) |
| `DELETE` | `/api/v1/tenants/{id}` | Protected | Delete workspace (ownership guarded; system protected) |
| `GET` | `/api/v1/channels` | Protected (Scoped) | List channels for caller's workspaces |
| `POST` | `/api/v1/channels` | Protected | Create telemetry channel in caller's workspace |
| `DELETE` | `/api/v1/channels/{id}` | Protected | Delete channel (ownership guarded) |
| `GET` | `/api/v1/devices` | Protected (Scoped) | Query devices in caller's workspaces |
| `POST` | `/api/v1/devices` | Protected | Register new device in caller's workspace |
| `PATCH` | `/api/v1/devices/{id}` | Protected | Update device (assign/unlink channel, name, type) |
| `DELETE` | `/api/v1/devices/{id}` | Protected | Delete device and purge its telemetry |
| `POST` | `/api/v1/devices/reset` | Protected (Admin Only) | Wipe all devices across platform |
| `GET` | `/api/v1/rules` | Protected (Scoped) | List guardrail threshold safety rules |
| `POST` | `/api/v1/rules` | Protected | Create dynamic threshold safety rule |
| `DELETE` | `/api/v1/rules/{id}` | Protected | Delete guardrail rule |
| `GET` | `/api/v1/alarms` | Protected (Scoped) | List active/historical guardrail alarms |
| `POST` | `/api/v1/alarms/{id}/acknowledge` | Protected | Acknowledge active alarm |
| `POST` | `/api/v1/alarms/{id}/resolve` | Protected | Manually resolve active alarm |
| `DELETE` | `/api/v1/alarms/{id}` | Protected | Delete alarm record |
| `POST` | `/api/v1/devices/provision-tokens` | Protected | Generate single-use or batch claim token (`prov_...`, supports `require_mtls` & `allow_reclaim`) |
| `GET` | `/api/v1/devices/provision-tokens` | Protected (Scoped) | List active provisioning claim tokens |
| `DELETE` | `/api/v1/devices/provision-tokens/{id}` | Protected | Revoke provisioning claim token |
| `POST` | `/api/v1/devices/claim` | Public (Rate-Limited) | Exchange claim token + MAC (and optional `csr_pem`) for token or X.509 mTLS cert |
| `POST` | `/api/v1/devices/renew-cert` | Device Token / mTLS | Renew device X.509 client certificate using a fresh CSR |
| `GET` | `/api/v1/devices/{id}/certificates` | Protected (Scoped) | List issued X.509 certificates for a device |
| `POST` | `/api/v1/devices/{id}/certificates/{serial}/revoke` | Protected (Scoped) | Revoke a specific device certificate and update CRL |
| `POST` | `/api/v1/devices/{id}/revoke` | Protected (Scoped) | Quarantine/revoke device access (MQTT + HTTP + OTA) without deleting telemetry |
| `POST` | `/api/v1/devices/{id}/restore` | Protected (Scoped) | Restore quarantined device access in registry & DynSec |
| `GET` | `/api/v1/provisioning/config` | Protected | View active `PROVISIONING_SECURITY_MODE`, CA status, and cert TTL |
| `GET` | `/api/v1/provisioning/ca.crt` | Public | Download internal Device Root CA PEM certificate |
| `GET` | `/api/v1/provisioning/crl.pem` | Public | Download signed X.509 Certificate Revocation List (CRL) |
| `GET` | `/api/v1/provisioning/audit` | Protected (Scoped) | Query immutable provisioning and certificate lifecycle audit events |
| `POST` | `/api/v1/devices/{id}/telemetry` | Device Token (`X-Device-Token`) | Authenticated HTTP telemetry ingestion from edge nodes |
| `GET` | `/api/v1/devices/{id}/telemetry/latest` | Protected (Scoped) | Fetch latest telemetry record (`O(1)` snapshot) |
| `GET` | `/api/v1/devices/{id}/telemetry/history` | Protected (Scoped) | Query time-series telemetry (raw or 1m/5m/1h rollups) |
| `GET` | `/api/v1/devices/{id}/telemetry/export` | Protected (Scoped) | Stream CSV or JSON historical dataset |
| `GET` | `/api/v1/telemetry/stats` | Public / Protected | Query total telemetry storage count & retention stats |
| `POST` | `/api/v1/telemetry/prune` | Protected | Trigger on-demand retention pruning to cap |
| `GET` | `/api/v1/telemetry/stream` | Protected | Real-Time Server-Sent Events (SSE) stream (`?token=`) |
| `POST` | `/api/v1/devices/{id}/commands` | Protected | Dispatch downlink hardware actuation command |
| `GET` | `/api/v1/devices/{id}/commands` | Protected (Scoped) | Query recent downlink command audit trail |
| `POST` | `/api/v1/devices/{id}/command_ack` | Device Token (`X-Device-Token`) | Authenticated downlink command acknowledgment receipt |
| `GET` | `/api/v1/devices/{id}/token` | Protected (Scoped) | Decrypt and reveal device auth token & MQTT username to workspace owner/admin |
| `POST` | `/api/v1/devices/{id}/token` | Protected | Generate / rotate device authentication token |
| `POST` | `/api/v1/ota/firmware` | Protected | Upload `.bin` firmware binary (<= 10 MB) for OTA distribution |
| `GET` | `/api/v1/ota/firmware` | Protected | List uploaded OTA firmware packages and SHA-256 checksums |
| `DELETE` | `/api/v1/ota/firmware/{id}` | Protected | Delete an uploaded OTA firmware package |
| `GET` | `/api/v1/ota/firmware/{filename}` | Protected / Device Token | Serve compiled firmware binary to authenticated edge ESP32 |
| `POST` | `/api/v1/devices/{id}/ota` | Protected | Trigger wireless Over-The-Air flashing sequence |
| `GET` | `/api/v1/notifications/channels` | Protected | List alert notification webhook channels |
| `POST` | `/api/v1/notifications/channels` | Protected | Register Slack, Discord, or generic webhook channel |
| `DELETE` | `/api/v1/notifications/channels/{id}` | Protected | Remove alert notification channel |
| `POST` | `/api/v1/notifications/test` | Protected | Dispatch test ping to notification channel |

---

## 🛠️ Services Breakdown

| Service | Technology | Port | Purpose |
|---|---|---|---|
| **Database** | TimescaleDB (Postgres 16) | `5433` | Time-series hypertables, continuous aggregates, multi-tenancy |
| **MQTT Broker** | Eclipse Mosquitto 2.1 | `1883`, `9001` | Dynamic Security auth, tenant topic ACLs & LWT |
| **Redis Cache** | Redis 7 Alpine | `6379` | Sub-millisecond telemetry cache, rate limiting, distributed session state |
| **Backend API** | Go 1.24 | `8080` | REST API, SSE streaming, downsampler, FCM push, alert dispatcher |
| **Frontend UI** | React 18 + Vite + Tailwind | `3000` | Cockpit, native TimescaleDB analytics & rollups, device control, FCM |
| **Edge Firmware** | ESP32 (C++ / PlatformIO) | — | Hardware sensor sampling, relay actuation, OTA flashing |
| **Simulator** | Go CLI | — | Virtual sensor nodes for testing without hardware |

---

## 💻 Local Development Setup (Without Docker)

```bash
# 1. Backend Service (Auto-falls back to in-memory mode if DB is offline)
cd backend
go run main.go

# 2. Frontend Dashboard
cd frontend
npm install
npm run dev
```

---

## ☁️ Cloud Deployment Notes (e.g. Render + PostgreSQL)

1. **Shared Persistent Database (`DATABASE_URL`):**
   - Set `DATABASE_URL` (and optionally `POSTGRES_SSLMODE=require`) on the backend service, or supply `POSTGRES_HOST`, `POSTGRES_PORT`, `POSTGRES_USER`, `POSTGRES_PASSWORD`, and `POSTGRES_DB`.
   - On startup, `ensureSchemaMigrations()` automatically initializes all core tables (`users`, `tenants`, `channels`, `devices`, `provisioning_tokens`, `device_certificates`, `provisioning_audit_logs`, `telemetry`, `latest_telemetry`, `rules`, `alarms`, `device_commands`, `notification_channels`, `firmware_packages`, `fcm_tokens`) on standard PostgreSQL 16 (no TimescaleDB extension required) so users created on any device appear in **Admin Console** (`admin`) across all systems.
   - If no database is connected, **Admin Console** displays a **Temporary In-Memory Mode** banner warning that accounts and devices only live in server RAM.
2. **Frontend Backend URL (`VITE_API_URL`):**
   - Set `VITE_API_URL` to your deployed backend URL (without a trailing `/`) in your frontend build environment, and redeploy the frontend whenever `VITE_API_URL` changes.
3. **Keep `JWT_SECRET`, `DEVICE_TOKEN_ENC_KEY` & `DEVICE_CA_DIR` Stable:**
   - Generate a strong random `JWT_SECRET` (32+ characters, e.g., `openssl rand -hex 32`) in your Render backend **Environment** settings (never commit real secrets into Git or `.env.example`), and keep it constant across redeploys so user sessions and OAuth state cookies remain valid.
   - Set a dedicated `DEVICE_TOKEN_ENC_KEY` (decoupled from `JWT_SECRET`; legacy `JWT_SECRET`-encrypted tokens remain decryptable via fallback) and persist `DEVICE_CA_DIR` (`ca_data:/app/data/certs` in Docker) so issued device tokens and Device CA certificates survive redeploys.
4. **Google OAuth 2.0 Sign-In on Render:**
   - **Google Cloud Console (Credentials & Consent Screen):**
     - Add `https://<your-frontend>.onrender.com` (no trailing `/`) to **Authorized JavaScript origins**.
     - Add `https://<your-backend>.onrender.com/api/v1/auth/google/callback` (exact match) to **Authorized redirect URIs**.
     - Under **OAuth consent screen / Audience**, either add allowed Gmail accounts under **Test users** (if status is *Testing*) or click **Publish App** (*In production*) so any Google user can sign in (`openid email profile` scopes only).
   - **Render Backend Environment Variables:**
     - `GOOGLE_CLIENT_ID=<your-google-client-id>.apps.googleusercontent.com`
     - `GOOGLE_CLIENT_SECRET=<your-google-client-secret>`
     - `GOOGLE_REDIRECT_URL=https://<your-backend>.onrender.com/api/v1/auth/google/callback`
     - `FRONTEND_URL=https://<your-frontend>.onrender.com` *(Required so `/api/v1/auth/google/callback` redirects back to your React UI `/?google_code=...` rather than the backend `/` JSON root)*
     - `PUBLIC_SERVER_URL=https://<your-backend>.onrender.com`
     - `CORS_ALLOWED_ORIGINS=https://<your-frontend>.onrender.com` *(Exact origin without trailing `/`, or comma-separated origins)*
     - `COOKIE_SECURE=true` *(Marks `iot_oauth_state` and `iot_refresh_token` cookies `Secure` over HTTPS)*
     - `JWT_SECRET=<generated-32+-char-random-secret>`
     - `DATABASE_URL=<render-postgres-internal-url>` *(Persists Google accounts and sessions)*
   - **Production Guardrails (`APP_ENV=production`):**
     - When `APP_ENV=production` is set, `ValidateProductionSecurity` and `ValidateProductionHosting` require non-default values for `JWT_SECRET` (≥16 chars), `ADMIN_API_KEY` (≥16 chars), `ADMIN_PASSWORD` (≥8 chars), `MQTT_PASSWORD` (≥12 chars, even if MQTT is unused on Render), `CORS_ALLOWED_ORIGINS` (non-wildcard), and `REDIS_PASSWORD` (≥12 chars, because `REDIS_HOST` defaults to `localhost` when unset). Note also that SMS OTP flows (password registration/reset) require Twilio or `SMS_WEBHOOK_URL` when `APP_ENV=production`, whereas Google Sign-In works directly via verified Google OIDC tokens.
   - **Verify:** After deploying both services (and rebuilding the frontend whenever `VITE_API_URL` changes), open `https://<your-backend>.onrender.com/api/v1/auth/google/config` and confirm it returns `"enabled": true`.

---

## 🔌 Firmware Flashing Guide (Physical ESP32)

1. Review the [Hardware Wiring Guide](docs/esp32_dht22_wiring_guide.md):
   - **DHT22 DATA** → GPIO 4
   - **Relay IN** → GPIO 26
   - **Status LED** → GPIO 2
2. Edit Wi-Fi credentials and your computer's LAN IP in `firmware/esp32-dht22/include/config.h` (or use the `IoT-Setup-XXXX` SoftAP captive portal at `http://192.168.4.1` on first boot).
3. **Option A — PlatformIO (Recommended):**
   ```bash
   cd firmware/esp32-dht22
   pio run --target upload
   pio device monitor -b 115200
   ```
   For OTA updates, run `pio run` and upload `.pio/build/esp32dev/firmware.bin` via **Live Dashboard → Device Control Panel → Flash OTA**.
4. **Option B — Arduino IDE (Including `.bin` Export for OTA):**
   1. Install the **esp32** board package (Espressif) and libraries: `ArduinoJson` (**v7+**), `PubSubClient`, `DHT sensor library`, and `Adafruit Unified Sensor`.
   2. Copy `firmware/esp32-dht22/src/main.cpp` as `esp32_dht22.ino` alongside `config.h` in an `esp32_dht22/` sketch folder.
   3. Under **Tools → Partition Scheme**, choose an OTA-capable scheme (e.g., **Default 4MB with spiffs** — do *not* choose `Huge APP (No OTA)`).
   4. Flash once via USB (**Sketch → Upload**). For future wireless updates, bump `FIRMWARE_VERSION` in `config.h`, run **Sketch → Export Compiled Binary**, and upload the generated `<sketch>.ino.bin` (not `.bootloader.bin` or `.merged.bin`) in **Flash OTA**.

---

## 💡 Troubleshooting & FAQ

### 1. Why does my dashboard display "Paused" in the top bar?
* The top navigation bar includes an interactive **Polling Controller**:
  * `{isPolling ? 'Poll: 5s' : 'Paused'}`
  * If the **Pause** icon was clicked, the 5-second countdown ticker stops.
  * **Solution:** Click the green **Play (▶)** button in the header to resume live auto-polling.

### 2. Can devices connect from a different Wi-Fi or across the internet?
* In default local development, `config.h` points to your computer's local LAN IP (e.g. `192.168.x.x:1883`).
* To stream telemetry from any Wi-Fi network globally:
  1. Forward port `1883` using a tunnel tool (e.g. `ngrok tcp 1883`), or
  2. Deploy the stack to a cloud VPS using the included `docker-compose.yml`.

### 3. How many devices can a single workspace hold?
* There is **no hardcoded device limit** per workspace. The PostgreSQL/TimescaleDB schema enforces only unique `(tenant_id, device_id)` pairs, supporting fleets of hundreds or thousands of concurrent nodes.

---

## 📂 Repository Structure

```
iot-platform/
├── docker-compose.yml             # Single-command orchestration for entire stack
├── docker-compose.prod.yml        # Production TLS/MQTTS & strict secret overrides
├── .env.example                   # Environment & security configuration template
├── go.mod / go.sum                # Go root module definition
├── README.md                      # Comprehensive project guide & documentation
│
├── backend/                       # Go REST API & Ingestion Service
│   ├── handlers/                  # Route handlers, auth, SSE broker, OTA, alerts, export, FCM
│   │   ├── auth.go                # Hardened JWT + rotating refresh sessions, OTP verification & RBAC
│   │   ├── auth_test.go           # Auth, session rotation, OTP & security tests
│   │   ├── google_auth.go         # Google OAuth 2.0 PKCE + OIDC ID token verification handlers
│   │   ├── google_auth_test.go    # Google OAuth PKCE, JWKS & user linking tests
│   │   ├── export.go              # CSV & JSON streaming data export
│   │   ├── ota.go                 # Authenticated firmware binary server & OTA dispatch
│   │   ├── notifications.go       # Slack, Discord, Webhooks & FCM HTTP v1 push engine
│   │   ├── sse.go                 # Zero-latency Server-Sent Events broker
│   │   ├── handlers.go            # Provisioning, device CRUD, rules/alarms, commands
│   │   ├── provisioning_ca.go     # Internal Device CA, CSR signing, CRL, revocation & audit
│   │   ├── provisioning_mtls_test.go # mTLS CSR, CRL, quarantine, rollback & proxy tests
│   │   └── handlers_test.go       # Comprehensive unit tests (58 Go tests across packages)
│   ├── redis/                     # Redis L1 high-speed caching & rate limiting client
│   ├── models/                    # Data transfer objects & models
│   ├── mqtt/                      # Paho MQTT subscriber, publisher & DynSec ACL manager
│   │   ├── subscriber.go          # MQTT client + Dynamic Security JSON control commands
│   │   └── subscriber_test.go     # Topic parsing & DynSec payload tests
│   ├── Dockerfile                 # Multi-stage production container
│   ├── main_test.go               # Production security config validation tests
│   └── main.go                    # Server entry point, DB pool & auto-reconnect loop
│
├── frontend/                      # React 18 + Vite Management Dashboard
│   ├── src/
│   │   ├── components/            # UI components
│   │   │   ├── AccountSecurityModal.jsx # Profile, password, active sessions & auth audit modal
│   │   │   ├── AuthScreen.jsx         # Sign In, Mobile OTP Registration, Recovery & Google Login
│   │   │   ├── AddDeviceModal.jsx     # 3-tab modal: Existing, Register New, Claim Token (Token + mTLS CSR)
│   │   │   ├── ChannelsView.jsx       # Groups & channels with linked device badges & unlinking
│   │   │   ├── DevicesView.jsx        # Device inventory, token reveal/rotate, X.509 certs & quarantine/restore
│   │   │   ├── DeviceSelector.jsx     # Live dashboard device selector with channel labels
│   │   │   ├── DeviceControlPanel.jsx # Two-way relay, LED, reboot, OTA & token reveal/rotation
│   │   │   ├── MetricGauges.jsx       # Auto-scaling radial gauges with dynamic headroom
│   │   │   ├── RedisCacheWidget.jsx   # Live Redis hit ratio, memory & 1-click purge
│   │   │   ├── FCMMobileAlerts.jsx    # Real-time mobile phone push notification management
│   │   │   ├── TelemetryChart.jsx     # Dual Y-axis charts with 1m/5m/1h rollups & export
│   │   │   ├── GuardrailsModal.jsx    # Threshold safety rules & Alert Channels
│   │   │   ├── UserDashboard.jsx      # Operator cockpit with live SSE push & onboarding
│   │   │   └── AdminDashboard.jsx     # Supervisory monitoring & user management
│   │   ├── api.js                 # Unified API client with device & claim endpoints
│   │   └── App.jsx                # Core application routing
│   ├── nginx.conf                 # Production Nginx reverse proxy with SSE buffering off
│   ├── nginx-mtls.conf.example    # Production HTTPS + optional mTLS client cert forwarding template
│   └── Dockerfile                 # Multi-stage production Nginx container
│
├── firmware/                      # Edge Microcontroller Firmware
│   ├── esp32-dht22/               # PlatformIO C++ firmware project
│   └── tools/
│       └── simulate_nodes.go      # Multi-node simulated sensor & claim-token CLI
│
├── infra/                         # Infrastructure Configurations
│   ├── fcm/                       # Google Firebase service account credentials directory
│   ├── Dockerfile.mosquitto       # Custom Mosquitto image with DynSec entrypoint
│   ├── init.sql                   # Hypertables, continuous rollups, provisioning_tokens, FKs
│   ├── mosquitto.conf             # Mosquitto Dynamic Security & listener configuration
│   ├── mosquitto-entrypoint.sh    # Bootstraps admin & backend DynSec credentials
│   ├── mosquitto-tls.conf.example # Production TLS/MQTTS (8883) Mosquitto template
│   └── mosquitto-mtls.conf.example# AWS-style mTLS (use_identity_as_username) + DynSec template
│
└── docs/                          # Architecture & Wiring Documentation
    ├── database_schema.md         # TimescaleDB hypertable schema design
    └── esp32_dht22_wiring_guide.md# Hardware pinout & wiring schematics
```

### Quick Links to Internal Guides:
* ⚙️ **Backend REST API & Ingestion Engine:** [`backend/README.md`](backend/README.md)
* 📊 **Frontend React & Vite Cockpit:** [`frontend/README.md`](frontend/README.md)
* 📡 **Edge Firmware Architecture & Downlink:** [`firmware/README.md`](firmware/README.md)
* ⚡ **ESP32 + DHT22 PlatformIO Project:** [`firmware/esp32-dht22/README.md`](firmware/esp32-dht22/README.md)
* 🐳 **Docker Infrastructure & Multi-Container Setup:** [`infra/README.md`](infra/README.md)
* 🔔 **Firebase Cloud Messaging (FCM) Credentials:** [`infra/fcm/README.md`](infra/fcm/README.md)
* 📑 **Engineering Specifications & Schematics Hub:** [`docs/README.md`](docs/README.md)
* 🗄️ **TimescaleDB Database Schema & Aggregates:** [`docs/database_schema.md`](docs/database_schema.md)
* 🔌 **ESP32 & DHT22 Hardware Wiring Guide:** [`docs/esp32_dht22_wiring_guide.md`](docs/esp32_dht22_wiring_guide.md)

---

## 📄 License

This project is licensed under the MIT License — see the repository for details.
