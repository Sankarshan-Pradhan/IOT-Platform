# IoT Telemetry Platform — Step-by-Step User Guide

This guide explains **how to start, configure, and use every part of the IoT Telemetry Platform**, written step by step for anyone operating the application — whether you are testing with virtual sensors on your computer or connecting physical ESP32 + DHT22 hardware over Wi-Fi.

> For architecture diagrams, REST API endpoint tables, and deep-dive engineering references, see [README.md](README.md) and the [docs/](docs/README.md) directory.

---

## Table of Contents

- [1. Overview: What You Can Do With This Application](#1-overview-what-you-can-do-with-this-application)
- [2. Prerequisites & Network Ports](#2-prerequisites--network-ports)
- [3. Step 1 — Start the Application](#3-step-1--start-the-application)
  - [Option A: Docker Compose (Recommended)](#option-a-docker-compose-recommended)
  - [Option B: Local Development Without Docker](#option-b-local-development-without-docker)
- [4. Step 2 — Register an Account & Sign In](#4-step-2--register-an-account--sign-in)
- [5. Step 3 — Create & Manage Workspaces](#5-step-3--create--manage-workspaces)
- [6. Step 4 — Organize Sensors with Groups & Channels](#6-step-4--organize-sensors-with-groups--channels)
- [7. Step 5 — Register or Provision Sensor Devices](#7-step-5--register-or-provision-sensor-devices)
- [8. Step 6 — Stream Sensor Data (Simulator, Physical ESP32, or HTTP/MQTT)](#8-step-6--stream-sensor-data-simulator-physical-esp32-or-httpmqtt)
  - [Path A: Stream Demo Data Without Hardware (Go Simulator)](#path-a-stream-demo-data-without-hardware-go-simulator)
  - [Path B: Wire, Flash & Connect Physical ESP32 + DHT22 Hardware](#path-b-wire-flash--connect-physical-esp32--dht22-hardware)
  - [Path C: Send a Quick Test Packet via HTTP (No Hardware or Go Required)](#path-c-send-a-quick-test-packet-via-http-no-hardware-or-go-required)
  - [Custom MQTT Client Cheat Sheet (Topics, Auth & Payloads)](#custom-mqtt-client-cheat-sheet-topics-auth--payloads)
- [9. Step 7 — Monitor Live Data on the Live Dashboard](#9-step-7--monitor-live-data-on-the-live-dashboard)
- [10. Step 8 — Manage Your Device Inventory (Clients / Devices)](#10-step-8--manage-your-device-inventory-clients--devices)
- [11. Step 9 — Remotely Control Hardware & Run Wireless OTA Updates](#11-step-9--remotely-control-hardware--run-wireless-ota-updates)
- [12. Step 10 — Configure Safety Guardrails, Webhooks & Mobile Push Alerts](#12-step-10--configure-safety-guardrails-webhooks--mobile-push-alerts)
- [13. Step 11 — Using the Administrator Console (Admin Role Only)](#13-step-11--using-the-administrator-console-admin-role-only)
- [14. Step 12 — Deploying to Production (TLS & Hardened Secrets)](#14-step-12--deploying-to-production-tls--hardened-secrets)
- [15. Troubleshooting & Common Questions](#15-troubleshooting--common-questions)

---

## 1. Overview: What You Can Do With This Application

Once running, the IoT Telemetry Platform gives you a complete web cockpit at `http://localhost:3000`:

1. **Multi-Tenant Workspaces:** Create isolated workspaces so your devices, channels, sensor data, rules, and alarms stay strictly separated from other users.
2. **Zero-Touch Device Onboarding:** Generate short-lived **Claim Tokens** (`prov_...`) so ESP32 boards (via their built-in Wi-Fi setup portal) or the Go simulator automatically claim per-device credentials.
3. **Real-Time Telemetry Monitoring:** Watch live Temperature (°C / °F), Relative Humidity (% RH), and Wi-Fi Signal (`dBm`) update instantaneously via **Server-Sent Events (`Live SSE 0ms`)** with a 5-second sync ticker.
4. **Cards, Gauges, Charts & Exports:** Switch between **Digital Cards** and **Auto-Scaling Radial Gauges**, plot **Line / Area / Stepped / Bar** charts, compare two sensors side-by-side, inspect **1m / 5m / 1h** TimescaleDB rollups, and download **CSV** or **JSON** datasets.
5. **Two-Way Hardware Control & OTA:** Remotely switch a physical relay (`GPIO 26`), toggle the onboard LED (`GPIO 2`), adjust the sampling interval (`1s`–`10s`), reboot or factory-reset a board, rotate device auth tokens, and deploy **Over-The-Air (OTA)** `.bin` firmware updates over Wi-Fi.
6. **Guardrail Alarms & Outbound Alerts:** Set custom threshold rules that automatically trigger alarms and forward alerts to **Discord**, **Slack**, **HTTP Webhooks**, and **Firebase Cloud Messaging (FCM)** mobile push notifications.

---

## 2. Prerequisites & Network Ports

### Software Prerequisites
- **To run the complete stack (Recommended):**
  - [Docker Desktop](https://www.docker.com/products/docker-desktop/) (with Docker Compose v2)
  - [Git](https://git-scm.com/)
- **Optional (depending on what you want to run locally):**
  - **Go** (module targets Go `1.26.0` in [go.mod](go.mod)) — required if you want to run the virtual sensor simulator (`firmware/tools/simulate_nodes.go`) or run the backend without Docker.
  - **Node.js 20+ & npm** — required only if you want to run the React frontend dev server outside Docker.
  - **PlatformIO** (VS Code extension or CLI) or **Arduino IDE** — required only if you are flashing a physical ESP32 microcontroller.

### Ports Used by the Platform
Ensure these ports are available on your machine:

| Port | Service | Purpose |
| :--- | :--- | :--- |
| **`3000`** | Web Dashboard (Nginx / Vite) | Browser UI at `http://localhost:3000` |
| **`8080`** | Go Backend API | REST API, SSE stream, device claiming, HTTP telemetry, OTA binary downloads |
| **`1883`** | Eclipse Mosquitto MQTT | Device MQTT telemetry, commands, and status (`8883` in TLS production mode) |
| **`9001`** | Mosquitto WebSockets | MQTT over WebSockets |
| **`5433`** | TimescaleDB (PostgreSQL 16) | Time-series database (host port `5433` → container port `5432`) |
| **`6379`** | Redis 7 | Sub-millisecond L1 telemetry cache and login rate limiting |

---

## 3. Step 1 — Start the Application

### Option A: Docker Compose (Recommended)

This starts all 5 services (`postgres`, `mosquitto`, `redis`, `backend`, and `frontend`) with one command.

1. **Open a terminal inside the project root (`iot-platform`):**
   ```bash
   cd iot-platform
   ```

2. **Create your `.env` configuration file (important if using physical ESP32 hardware):**
   ```bash
   # Windows PowerShell
   Copy-Item .env.example .env

   # macOS / Linux / Git Bash
   cp .env.example .env
   ```
   > **Important Tip for Physical ESP32 & Wireless OTA Updates:**  
   > In `.env.example`, `PUBLIC_SERVER_URL` defaults to `http://localhost:8080`. A physical ESP32 on Wi-Fi cannot connect to `localhost` (on the ESP32, `localhost` points to the board itself!).  
   > If you will flash real ESP32 hardware or test wireless OTA updates over Wi-Fi, open `.env` and update `PUBLIC_SERVER_URL` to your computer's local LAN IP, for example:
   > ```env
   > PUBLIC_SERVER_URL=http://192.168.1.50:8080
   > ```
   > *(Find your LAN IP using `ipconfig` on Windows, or `ip a` / `ifconfig` on Linux/macOS.)*

3. **Build and launch all containers in the background:**
   ```bash
   docker compose up -d --build
   ```

4. **Verify all containers are running and healthy:**
   ```bash
   docker compose ps
   ```
   Wait until the backend and database report healthy, then verify in your browser:
   - **Web Dashboard:** `http://localhost:3000`
   - **Backend Health Check:** `http://localhost:8080/health` (returns `"status": "ok"` and `"database": "connected"`).

5. **Stopping or Resetting Later:**
   - Stop containers while keeping all saved data:
     ```bash
     docker compose down
     ```
   - Stop containers **and delete all database, MQTT, Redis, and uploaded firmware volumes** (full clean reset):
     ```bash
     docker compose down -v
     ```

---

### Option B: Local Development Without Docker

If you prefer running the Go backend and Vite React UI directly on your computer:

1. **(Optional) Start TimescaleDB, Mosquitto, and Redis via Docker:**
   ```bash
   cd infra
   cp .env.example .env
   docker compose up -d postgres mosquitto redis
   cd ..
   ```
   > **Note on Environment Files & Fallback Mode:**  
   > When running locally (`go run backend/main.go`), the backend automatically checks `infra/.env`, `../infra/.env`, and `.env`.  
   > Even if TimescaleDB, Redis, or Mosquitto are stopped, the Go backend automatically switches to an **in-memory fallback mode** so you can still register users, create workspaces/devices, and inspect the dashboard — and a background worker reconnects every 5 seconds as soon as the databases start.

2. **Start the Go Backend (Terminal 1):**
   ```bash
   go run backend/main.go
   ```

3. **Start the React Frontend (Terminal 2):**
   ```bash
   cd frontend
   npm install
   npm run dev
   ```
   Open `http://localhost:3000`. Vite proxies `/api` and `/health` requests automatically to `http://localhost:8080`.

---

## 4. Step 2 — Register an Account & Sign In

1. Open **`http://localhost:3000`** in your browser.
2. You will land on the **IoT Telemetry Platform** login gate with two tabs: **Sign In** and **Register New User**.

### Choosing Your Account Type

- **Standard Operator Account (Recommended for normal device & dashboard usage):**
  1. Click the **Register New User** tab.
  2. Fill out the form:
     - **Full Name** *(required)* — e.g., `Alex Wright`
     - **Mobile Number** *(required, at least 7 characters)* — e.g., `+1-555-0199`
     - **Email Address** *(required, valid email)* — e.g., `alex@plant.com`
     - **User ID (Unique Username)** *(required, at least 3 characters; lowercase letters, numbers, `-`, `_` only)* — e.g., `alex_wright`
     - **Password** *(minimum 6 characters)* and **Confirm Password**
  3. Click **Register & Launch My Workspace**.
  4. The backend hashes your password with `bcrypt`, issues a signed 24-hour HS256 JWT token stored in your browser session, and opens your operator dashboard.

- **Default Platform Administrator Account (`admin` / `admin123`):**
  - On the **Sign In** tab, you can click **Fill Admin (`admin` / `admin123`)** and sign in (unless you customized `ADMIN_USERNAME` / `ADMIN_PASSWORD` in `.env`).
  - **What to expect:** Logging in as `admin` opens **Administrator Mission Control** (a user management & supervisory console — see [Step 11](#13-step-11--using-the-administrator-console-admin-role-only)), not a regular device dashboard. From there, click **Open Dashboard** on your `System Administrator` row (or any user's row) to view and operate workspaces.

> **Signing In Later:** On the **Sign In** tab, you can log in with either your **Username** or your **Email Address**. Login attempts are rate-limited to **20 requests per minute per IP**.

---

## 5. Step 3 — Create & Manage Workspaces

Why workspaces? Every workspace (`tenant`) provides strict multi-tenant data isolation — devices, channels, telemetry history, rules, alarms, and notification webhooks are completely private to the workspace owner.

### First-Time User Setup (Step 1: Workspace Setup)
When you register a brand-new regular user account, you start with **zero workspaces**. Because a workspace is required to hold devices and channels, the **Live Dashboard**, **Clients / Devices**, **Groups & Channels**, and **Safety Guardrails** tabs in the left sidebar show a lock icon until you create your first workspace:

1. On the **Step 1: Workspace Setup** card:
   - **Workspace Name** *(required)* — e.g., `Smart Factory Zone 1` or `Home Lab`
   - **Identifier Slug** *(auto-generated from the name, editable)* — e.g., `smart-factory-zone-1`
   - **Description** *(optional)* — Notes about the facility or purpose
2. Click **Create Workspace & Continue**.
3. Immediately, all navigation tabs in the left sidebar unlock and your new workspace is active in the **Current Workspace** dropdown.

### Creating, Switching & Deleting Workspaces Later
- **Create another workspace:** Click **+ New** next to **Current Workspace** in the sidebar, or click **Create New Workspace** on the **Workspaces** tab.
- **Switch active workspace:** Choose a workspace from the **Current Workspace** dropdown in the sidebar, or click **Select** on any workspace card.
- **Copy Workspace UUID:** Click the **Copy** icon on a workspace card if you need the exact `tenant_id` UUID for scripts or manual device configs.
- **Delete a workspace:** Click the **Trash** icon on a workspace card and confirm. This cascades and removes all devices, channels, rules, alarms, and telemetry in that workspace (and revokes MQTT broker credentials for its devices). *(Regular users cannot delete the system `Default Organization`.)*

---

## 6. Step 4 — Organize Sensors with Groups & Channels

Channels are optional logical groups (such as *HVAC*, *Cold Storage*, or *Greenhouse*) that help organize devices and define channel topic routes.

1. Click **Groups & Channels** in the left sidebar.
2. Click **+ Add Channel**.
3. Fill in the modal:
   - **Channel Name** *(required)* — e.g., `Lab Zone 1 (ESP32 + DHT22)`
   - **Channel ID** — Auto-generated (e.g., `chan-lab-zone--xxxxxx`); click **Regenerate** or customize it.
   - **Group Classification** — Pick from `Environmental Monitoring`, `Cleanroom Facility`, `Server Room HVAC`, `Greenhouse & Agriculture`, or `Industrial Automation`.
   - **Description / Notes** *(optional)*
4. Click **Create Channel**.

### Using Channel Cards
- **Copy Channel ID / View Topic:** Each card shows the copyable `Channel ID` and its `MQTT` topic (`channels/<channel_id>/telemetry`).
- **Jump to Linked Sensor:** Any device assigned to the channel appears under **Linked Sensor Nodes**; click its pill to jump straight to that sensor on the **Live Dashboard**.
- **Unlink a Device:** Click the **`×`** next to a device pill to unlink it from the channel (it becomes a standalone sensor without losing any telemetry).
- **Add Device to Channel:** Click **+ Add Device** at the bottom of a channel card to assign an existing device or register/claim a new one straight into that channel.
- **Delete Channel:** Click the **Trash** icon on the card to remove the channel (devices inside it become standalone).

---

## 7. Step 5 — Register or Provision Sensor Devices

By default, anonymous MQTT (`ALLOW_ANONYMOUS_MQTT=false`) and unprovisioned auto-registration (`ALLOW_AUTO_PROVISION=false`) are **disabled** for security. This ensures no unknown device can push unauthorized data into your workspace.

Click **Register New Device** (bottom of the sidebar, bottom bar of the Live Dashboard, or top-right of **Clients / Devices**) — or click **+ Add Device** on a channel card.

Inside the modal, choose one of the **3 tabs**:

### Method A: `Claim Token` (Zero-Touch Onboarding — Recommended)
Best for **physical ESP32 boards** (using the built-in Wi-Fi Captive Portal) and the **Go simulator**.

1. Click the **Claim Token** tab.
2. Configure your bootstrap token:
   - **Name Prefix:** Prefix for auto-created device names (default `ESP32 Sensor`).
   - **Device Type:** `ESP32 + DHT22`, `ESP32 + BME280`, or `Generic Sensor Node`.
   - **Channel:** Assign claimed devices automatically to a channel, or keep `Standalone`.
   - **Max Uses:** Set to `1` for a single device, or `2`–`100` if onboarding multiple physical boards or running multiple simulated nodes with the same token.
   - **Expires:** `1 Hour`, `24 Hours`, or `7 Days`.
3. Click **Generate Claim Token**.
4. **Copy the `prov_...` token immediately.** Under **Active Workspace Claim Tokens**, you can check usage (`Uses: 0/2`), expiration date, or click the **Trash** icon to revoke an unused token.

### Method B: `Register New` (Manual Direct Registration)
Best if you want to specify an exact `device_id` ahead of time and copy permanent credentials yourself.

1. Click the **Register New** tab.
2. Fill in:
   - **Device Identifier (Unique ID):** e.g., `esp32-dht22-01`
   - **Device Display Name:** e.g., `Server Room HVAC Sensor`
   - **Assign to Channel / Group:** Optional channel assignment
   - **Device / Hardware Type:** `ESP32 + DHT22`, `ESP32 + BME280`, or `Generic IoT Telemetry Node`
3. Click **Register Device**.
4. **Save the One-Time Credentials screen immediately:**
   - **Device ID** (e.g., `esp32-dht22-01`)
   - **Workspace Tenant ID** (your workspace UUID)
   - **Device Auth Token** (`dev_tok_...` — used as your MQTT password and HTTP `X-Device-Token`)
   - **MQTT Username** (`<tenant_id>:<device_id>` — required by Mosquitto Dynamic Security)
   > **Important:** After you close this screen, the raw token is masked for security. If you misplace it, click **Rotate** in the Device Control Panel on the Live Dashboard to issue a fresh token.

### Method C: `Existing` (Assign or Move an Existing Device)
1. Click the **Existing** tab.
2. Pick a **Target Channel / Group** and select an existing device in your workspace.
3. Click **Assign Device to Channel** (or **Move Device to Channel**).

---

## 8. Step 6 — Stream Sensor Data (Simulator, Physical ESP32, or HTTP/MQTT)

### Path A: Stream Demo Data Without Hardware (Go Simulator)

Use `firmware/tools/simulate_nodes.go` to simulate virtual ESP32 + DHT22 boards that stream temperature, humidity, and Wi-Fi RSSI every 5 seconds and respond to remote relay, LED, interval, reboot, and OTA commands.

1. Generate a **Claim Token** in **Add Device → Claim Token** (Step 5):
   - If you plan to simulate 2 nodes, set **Max Uses** to **`2`** (or higher) before clicking **Generate Claim Token**.
   - Copy the `prov_...` token.
2. Run the simulator from the repository root (`iot-platform`):
   ```bash
   go run firmware/tools/simulate_nodes.go -claim-token prov_YOUR_TOKEN_HERE -nodes 2
   ```
   **What happens behind the scenes:**
   - Nodes `esp32-dht22-01` and `esp32-dht22-02` exchange your claim token via `POST http://localhost:8080/api/v1/devices/claim` for permanent per-device credentials.
   - Each node connects to Mosquitto using `<tenant_id>:<device_id>` + `dev_tok_...`, configures a Last Will (`"offline"`), publishes `"online"`, subscribes to `commands`, and starts streaming telemetry every 5 seconds.
   - Open **Live Dashboard** in your browser to watch live metrics and charts immediately!

> **Using a Manually Registered Device Instead?**  
> If you used the **Register New** tab instead of a Claim Token, register a device with Device ID `esp32-dht22-01`, copy its `Workspace Tenant ID` and `Device Auth Token`, and run:
> ```bash
> go run firmware/tools/simulate_nodes.go -nodes 1 -tenant YOUR_TENANT_UUID -token dev_tok_YOUR_TOKEN
> ```

**Useful Simulator Options:**
- `-nodes 2` — Number of simulated boards (default `2`)
- `-interval 5s` — How often each board publishes (default `5s`)
- `-broker tcp://localhost:1883` — MQTT broker URL
- `-backend http://localhost:8080` — Backend API URL for claiming

Press `Ctrl + C` when finished to cleanly publish `"offline"` status and disconnect.

---

### Path B: Wire, Flash & Connect Physical ESP32 + DHT22 Hardware

#### 1. Wire the DHT22 Sensor (and Optional Relay)
Connect the components to your ESP32 DevKit board:

| Component Pin | ESP32 Pin | Notes |
| :--- | :--- | :--- |
| **DHT22 `VCC` (`+` / Pin 1)** | **`3V3`** (3.3V) | **Always connect to `3V3`, NOT `VIN` (5V)**, so the data line remains safe for 3.3V ESP32 GPIO logic. |
| **DHT22 `DATA` (`out`/`S` / Pin 2)** | **`GPIO 4`** (`D4`) | If using a **bare 4-pin DHT22**, place a **4.7kΩ–10kΩ pull-up resistor** between `3V3` and `GPIO 4`. (3-pin breakout PCBs already have this resistor soldered on.) |
| **DHT22 `NC` (Pin 3, 4-pin only)** | *Leave disconnected* | No connection needed. |
| **DHT22 `GND` (`-` / Pin 4)** | **`GND`** | Common ground. |
| **Relay Module `IN` (Optional)** | **`GPIO 26`** (`D26`) | Active HIGH digital output controlled from the dashboard. |
| **Status LED** | **`GPIO 2`** (`D2`) | Built-in LED on most ESP32 DevKits; blinks on telemetry send and toggles from the dashboard. |
| **Factory Reset Button** | **`GPIO 0`** (`BOOT`) | Hold the onboard **`BOOT`** button for **3 seconds** at any time to clear saved credentials and reopen setup mode. |

See [docs/esp32_dht22_wiring_guide.md](docs/esp32_dht22_wiring_guide.md) for ASCII breadboard diagrams for both 3-pin modules and 4-pin bare sensors.

#### 2. Flash the Firmware via USB
- **Option 1 — PlatformIO (Recommended):**
  1. Connect the ESP32 to your PC using a **data-capable USB cable** (not charge-only).
  2. Open a terminal in `firmware/esp32-dht22` (or open the folder in VS Code with the PlatformIO extension):
     ```bash
     cd firmware/esp32-dht22
     pio run --target upload
     pio device monitor -b 115200
     ```
- **Option 2 — Arduino IDE:**
  1. Install the **esp32** board package (Espressif) via Boards Manager.
  2. Install libraries via Library Manager: `ArduinoJson` (**v7+**), `PubSubClient`, `DHT sensor library`, and `Adafruit Unified Sensor`.
  3. Create an `esp32_dht22/` sketch folder, copy `firmware/esp32-dht22/src/main.cpp` as `esp32_dht22.ino`, and copy `firmware/esp32-dht22/include/config.h` into the same folder.
  4. Under **Tools → Partition Scheme**, select an OTA-capable scheme (e.g., **Default 4MB with spiffs** — do **not** pick `Huge APP (No OTA)`).
  5. Click **Sketch → Upload**.

#### 3. Provision Wi-Fi & Credentials Using the Built-In Captive Portal
The default `firmware/esp32-dht22/include/config.h` ships with `"YOUR_WIFI_SSID"` and no device auth token, which causes the ESP32 to automatically boot into **Setup Captive Portal Mode** (its blue status LED blinks steadily):

1. On your phone or laptop, connect to the Wi-Fi hotspot named **`IoT-Setup-XXXX`** (where `XXXX` is the last 4 characters of the board's MAC address).
   - **Wi-Fi Password:** `iot-setup-2026`
2. Open **`http://192.168.4.1`** in your browser.
3. Fill in the setup form:
   - **Nearby Wi-Fi Networks / Wi-Fi SSID** *(must be 2.4 GHz)* & **Wi-Fi Password**
   - **Server / Host IP**: Enter your computer's local LAN IP (e.g., `192.168.1.50` — never `localhost`)
   - **API Port**: `8080` | **MQTT Port**: `1883`
   - **Claim Token**: Paste your `prov_...` token from Step 5
   - **Device Name** *(optional)*: Friendly label (e.g., `Cold Room Sensor 01`)
   - *(Or expand **Manual Credentials** to paste `Device ID`, `Tenant ID`, and `Device Auth Token` if you used the Register New tab.)*
4. Click **Save & Provision Device**.
5. The ESP32 saves your settings to NVS flash (`Preferences`), reboots, connects to your Wi-Fi, calls `POST http://<Server_IP>:8080/api/v1/devices/claim` with its hardware MAC address, stores its permanent `dev_tok_...` token in NVS, and streams telemetry every 5 seconds via MQTT (automatically falling back to authenticated HTTP POST if MQTT is unreachable).

> **Alternative (Hardcode in `config.h`):** You can copy `firmware/esp32-dht22/include/config.h.example` to `config.h` and fill in `WIFI_SSID`, `WIFI_PASSWORD`, `MQTT_BROKER`, and `CLAIM_TOKEN` (or `DEVICE_ID` + `TENANT_ID` + `DEVICE_AUTH_TOKEN`) before flashing.

---

### Path C: Send a Quick Test Packet via HTTP (No Hardware or Go Required)

If you registered a device manually using the **Register New** tab (Step 5, Method B) and want to push a single test reading right away from your terminal:

1. Keep the **Device ID**, **Workspace Tenant ID**, and **Device Auth Token** (`dev_tok_...`) you copied when registering the device.
2. Send an authenticated `POST` request to `/api/v1/devices/{device_id}/telemetry`:

**macOS / Linux / Git Bash (`curl`):**
```bash
curl -X POST "http://localhost:8080/api/v1/devices/YOUR_DEVICE_ID/telemetry" \
  -H "Content-Type: application/json" \
  -H "X-Device-Token: dev_tok_YOUR_TOKEN" \
  -H "X-Tenant-ID: YOUR_TENANT_UUID" \
  -d '{
    "tenant_id": "YOUR_TENANT_UUID",
    "temperature_c": 25.4,
    "humidity_pct": 54.0,
    "wifi_rssi": -55,
    "uptime_s": 60,
    "seq": 1
  }'
```

**Windows PowerShell (`Invoke-RestMethod`):**
```powershell
$headers = @{
  "Content-Type"   = "application/json"
  "X-Device-Token" = "dev_tok_YOUR_TOKEN"
  "X-Tenant-ID"    = "YOUR_TENANT_UUID"
}
$body = @{
  tenant_id     = "YOUR_TENANT_UUID"
  temperature_c = 25.4
  humidity_pct  = 54.0
  wifi_rssi     = -55
  uptime_s      = 60
  seq           = 1
} | ConvertTo-Json

Invoke-RestMethod -Method Post -Uri "http://localhost:8080/api/v1/devices/YOUR_DEVICE_ID/telemetry" -Headers $headers -Body $body
```
The device immediately turns `online` on the **Live Dashboard**, updates cards/gauges/charts via SSE, and evaluates your guardrail rules. *(Note: if no further packets arrive for 60 seconds, the inactivity worker marks the device `offline` again.)*

---

### Custom MQTT Client Cheat Sheet (Topics, Auth & Payloads)

If you are writing your own Python, Node.js, or microcontroller MQTT client instead of using the included ESP32 firmware or Go simulator:

1. **Broker Authentication (Mosquitto Dynamic Security):**
   - **Broker Host / Port:** `<HOST_IP>:1883` (`8883` when using TLS in production)
   - **MQTT Username:** `<tenant_id>:<device_id>`
   - **MQTT Password:** `<dev_tok_...>` (the device auth token from **Register New**, **Claim**, or **Rotate**)
   - *Important:* Mosquitto Dynamic Security scopes each device strictly to its own `tenants/<tenant_id>/devices/<device_id>/...` topics.

2. **Allowed Tenant-Scoped MQTT Topics:**

| Direction | Topic | QoS / Retain | Payload Example |
| :--- | :--- | :--- | :--- |
| **Device → Server (Telemetry)** | `tenants/<tenant_id>/devices/<device_id>/telemetry` | QoS `1` | `{"device_id":"...","tenant_id":"...","temperature_c":24.3,"humidity_pct":55.4,"wifi_rssi":-58,"uptime_s":120,"seq":1,"firmware_version":"v1.0.0"}` |
| **Device → Server (Status / LWT)** | `tenants/<tenant_id>/devices/<device_id>/status` | QoS `1`, Retain `true` | `"online"` or `"offline"` (or `{"status":"online"}` / `{"status":"offline"}`) — configure `"offline"` as your MQTT Last Will & Testament |
| **Server → Device (Commands)** | `tenants/<tenant_id>/devices/<device_id>/commands` | QoS `1` | `{"command_id":"cmd-1234","device_id":"...","action":"set_relay","payload":{"state":true,"relay_id":1}}` |
| **Device → Server (Command ACK)** | `tenants/<tenant_id>/devices/<device_id>/command_ack` | QoS `1` | `{"command_id":"cmd-1234","device_id":"...","status":"ACKNOWLEDGED","result":"Relay ON"}` |

> **If `REQUIRE_MQTT_DEVICE_TOKEN=true` is enabled in `.env`:** Include `"auth_token": "dev_tok_..."` inside the JSON telemetry payload as well (the backend strips credential fields before saving telemetry).

---

## 9. Step 7 — Monitor Live Data on the Live Dashboard

Click **Live Dashboard** in the left sidebar to monitor your sensors.

### Top Bar Controls (`Header`)
- **`Live SSE (0ms)` Badge:** Shows an active Server-Sent Events connection pushing live telemetry, alarms, command acknowledgments, and online/offline changes immediately without waiting for polling.
- **`Backend` & `TimescaleDB` Badges:** Confirm API and database connectivity (`Online` / `Ready`).
- **`Storage: X / 10,000` + `Prune`:** Shows total raw telemetry rows stored against the configured retention cap (`MAX_TELEMETRY_RECORDS=10000`). A background worker automatically trims older raw rows every 30 seconds, or you can click **Prune** to prune on demand. *(TimescaleDB continuous rollups `1m`, `5m`, and `1h` are preserved.)*
- **`Guardrails` Button:** Displays open alarm count and opens the Guardrails modal.
- **`°C` / `°F` Toggle:** Switches all cards, radial gauges, charts, and tables between Celsius and Fahrenheit.
- **Polling Controller (`Poll: 5s` / `Paused`):** Click **Pause/Play** to pause or resume the 5-second sync ticker, or click the **Refresh** button to fetch immediately.

### Active Sensors Selector & Compare Mode
- Click any card under **Active Sensors** to inspect that device.
- When your workspace has 2 or more devices, toggle between **`Single Focus`** and **`Compare Both`**, and pick the second sensor from the **`Compare with:`** dropdown to overlay both sensors on the chart.

### Offline Privacy Guard (`View Stored History`)
- When a selected device is **`offline`**, the dashboard displays **`No Device Connected (Offline)`** instead of presenting stale database readings as live metrics.
- Click **View Stored History** to inspect archived charts and tables while offline; click **Hide Stored History** to return. Once the device connects again, live metrics appear automatically.

### Digital Cards vs. Auto-Scaling Radial Gauges
Use the switcher above the metrics area to toggle between:
- **Digital Cards:** Shows **Live Temperature** (comfort badge, delta trend, session Min/Max), **Relative Humidity** (comfort badge, delta trend, Min/Max), and **Signal & Node Health** (Wi-Fi RSSI `dBm`, signal quality rating, ESP32 uptime, packet `#seq`, and last seen timestamp).
- **Radial Gauges:** Semicircular speedometer gauges with needle, Min/Max pin markers, and color threshold arcs. If readings go outside standard bounds (e.g., `-20°C` freezers or `120°C` ovens), gauges automatically expand with 15% headroom padding and display an **`AUTO`** badge.
- Your selected mode is saved in `localStorage` across browser reloads.

### Historical Charts, Rollups & Data Export
- **Visualization Styles:** Switch between **Line**, **Area**, **Stepped**, and **Bar** charts (saved in `localStorage`).
- **Series Toggles:** Click **Temp** or **Humidity** to hide/show either series.
- **Rollup Selector:** Choose **`Raw`** (every 5s packet) or TimescaleDB continuous aggregates **`1m`**, **`5m`**, **`1h`** (`avg` / `min` / `max` buckets).
- **Sample Window:** Choose `10 pts`, `20 pts`, `50 pts`, or `100 pts`.
- **One-Click Export:** Click **CSV** or **JSON** in the chart toolbar to download up to 5,000 historical telemetry records.

### Redis L1 Cache Widget & Recent Telemetry Table
- **Redis L1 Cache Engine:** Displays `Active :6379` (or `In-Memory Fallback`), **Hit Ratio**, **Cached Keys**, **RAM Used**, refresh button, and **Flush Cache** button (clears L1 cache keys without affecting TimescaleDB records).
- **Recent Telemetry Ingestions:** Shows a live table of the 10 most recent telemetry packets.

---

## 10. Step 8 — Manage Your Device Inventory (Clients / Devices)

Click **Clients / Devices** in the left sidebar to manage all sensors in your active workspace:

- Check real-time **`online` / `offline`** status badges (updated by MQTT Last Will & Testament and a 60-second inactivity watchdog).
- Inspect linked **Channel & Group** badges, hardware type, firmware version, and latest temperature/humidity preview.
- **Copy Device ID:** Click the copy icon next to the device name.
- **Edit Device:** Click the **Pencil** icon to update a device's **Display Name** or **Hardware Type**.
- **View Telemetry →:** Open that device directly in **Live Dashboard**.
- **Delete Device / Clear All Devices:** Delete an individual device (trash icon) or wipe all devices in the workspace (**Clear All Devices**). Deletion cascades through telemetry, command history, Redis L1 cache, and Mosquitto Dynamic Security credentials.

---

## 11. Step 9 — Remotely Control Hardware & Run Wireless OTA Updates

At the bottom of **Live Dashboard**, the **Device Actuation & Downlink Control** panel lets you send **MQTT QoS 1** commands directly to the selected node:

### Hardware Actuation & Token Controls
1. **Relay Switch 1 (`set_relay`):** Click **Turn ON** / **Turn OFF** to energize or open `GPIO 26` on your ESP32.
2. **Status Indicator LED (`toggle_led`):** Click **Illuminate** / **Extinguish** to toggle the onboard LED (`GPIO 2`).
3. **Telemetry Interval (`set_interval`):** Select **`1s`**, **`2s`**, **`5s`**, or **`10s`** to adjust sensor sampling frequency remotely.
4. **Device Reset:**
   - **Reboot (`reboot`):** Remotely restarts the ESP32 (`ESP.restart()`).
   - **Factory Reset (`factory_reset`):** Clears saved Wi-Fi and provisioning credentials from NVS and reboots the ESP32 into its `IoT-Setup-XXXX` setup portal.
5. **Token Management:**
   - Click **Copy Token** (available right after creation or rotation) or click **Rotate** to generate a new `tok_...` device auth token (copies to clipboard and updates Mosquitto credentials automatically).
6. **Downlink Command Dispatch Log (Recent 10):** Live table showing every command sent and its status (`SENT` → `IN_PROGRESS` → `ACKNOWLEDGED` / `FAILED`) plus hardware confirmation messages.

### How to Perform an Over-The-Air (OTA) Firmware Update

**What is OTA?** Instead of taking down an installed ESP32 and connecting a USB cable, you upload a compiled `.bin` file in the dashboard. The ESP32 downloads it over Wi-Fi into its secondary flash partition (`OTA_0` / `OTA_1`) and reboots into the new firmware. If Wi-Fi drops during download, it safely keeps running its existing firmware.

1. **Check LAN Reachability:**
   - In `.env`, set `PUBLIC_SERVER_URL=http://<YOUR_PC_LAN_IP>:8080` (for example `http://192.168.1.50:8080`, **not** `http://localhost:8080`), or leave `PUBLIC_SERVER_URL` empty and open the dashboard via `http://<YOUR_PC_LAN_IP>:3000`.
   - Ensure your OS firewall allows inbound TCP on port `8080`.
2. **Build your updated `.bin` binary:**
   - *(Optional)* Increment `#define FIRMWARE_VERSION "v1.1.0"` in `config.h`.
   - **PlatformIO:** Run `pio run` inside `firmware/esp32-dht22`. The file is generated at:
     `firmware/esp32-dht22/.pio/build/esp32dev/firmware.bin`
   - **Arduino IDE:** Run **Sketch → Export Compiled Binary** and locate `<sketch>.ino.bin` (do **not** pick `.bootloader.bin` or `.merged.bin`).
3. **Upload & Flash from the Dashboard:**
   - Click **Flash OTA** in **Device Actuation & Downlink Control**.
   - In **Upload New Firmware Binary**, fill in **Version** (e.g., `v1.1.0`), **Device type** (`esp32`), optional **Release notes**, choose your `.bin` file (<= 10 MB), and click **Upload `.bin`**.
   - Select the uploaded package from the list (verified by SHA-256 checksum) and click **Flash `<version>`**.
   - Monitor the **Downlink Command Dispatch Log** as the node acknowledges `OTA Flash started` and reconnects with its updated firmware version.

---

## 12. Step 10 — Configure Safety Guardrails, Webhooks & Mobile Push Alerts

Open the 4-tab safety center by clicking **Guardrails** in the top header or **Safety Guardrails** in the left sidebar:

### Tab 1: `Triggered Alarms`
- View alarms triggered by your workspace rules, filtered by `ALL`, `OPEN`, `ACKNOWLEDGED`, or `RESOLVED`.
- Click **Acknowledge** while investigating, **Resolve** to close manually, or the **Trash** icon to delete an alarm.
- **Auto-Resolution:** When incoming telemetry returns inside the safe threshold, any `OPEN` alarm automatically transitions to `RESOLVED`.

### Tab 2: `Threshold Rules`
1. Click **+ Add Rule**.
2. Define the rule:
   - **Rule Name:** e.g., `Critical Server Overheat`
   - **Telemetry Field:** `temperature_c` (°C), `humidity_pct` (% RH), or `wifi_rssi` (dBm)
   - **Comparison Operator:** `>`, `>=`, `<`, `<=`, `==`, or `!=`
   - **Threshold Value:** e.g., `35.0`
   - **Target Device:** `All Workspace Devices` or a specific device
   - **Severity Level:** `CRITICAL` (also fires Discord/Slack/Webhooks & FCM push alerts), `WARNING`, or `INFO`
   - **Description** *(optional)*
3. Click **Save Guardrail Rule**.

### Tab 3: `Webhooks & Integrations`
1. Click **+ Add Channel**.
2. Enter a **Channel Name** (e.g., `#ops-alarms`), choose **Channel Platform** (`Discord Webhook`, `Slack Incoming Webhook`, or `Generic HTTP POST Webhook`), paste your **Target Webhook URL**, and pick **Severity Trigger** (`CRITICAL Alarms Only` or `All Alarms`).
3. Click **Save Alert Channel**.
4. Click **Test Ping** on any saved channel to dispatch a test payload and confirm delivery.

### Tab 4: `Mobile Push (FCM)`
1. **Test Immediately (Simulation Mode):**
   - Click **+ Register This Device** (or **Manual Token Setup** to add an Android/iOS/Web device token).
   - Click **Send Test Push Alert** to preview the lockscreen alert in **Operator Phone Preview** and see the live toast notification on the dashboard.
2. **Enable Real Google Cloud FCM HTTP v1 Delivery (Optional):**
   - In the [Firebase Console](https://console.firebase.google.com/), go to **Project Settings → Service accounts → Generate new private key**.
   - Save the JSON file as `infra/fcm/service-account.json` (or paste its JSON into `FCM_SERVICE_ACCOUNT_JSON` in `.env`).
   - Restart the backend (`docker compose restart backend`). The badge switches to **Google Cloud HTTP v1 (Production)** and expired tokens are automatically pruned if Google returns `404` / `UNREGISTERED`.

---

## 13. Step 11 — Using the Administrator Console (Admin Role Only)

Logging in with an administrator account (default: `admin` / `admin123`) opens **Administrator Mission Control**:

- **System Overview:** Monitor **Total Registered Accounts**, **Standard Operators**, **Platform Administrators**, API/DB health badges, and global `Storage: X / 10,000` with a manual **Prune** button and **Refresh** button.
- **Search & Filter Accounts:** Search by name, `@username`, email, mobile, or user ID, and filter by `All`, `Users`, or `Admins`.
- **Inspect Any User's Dashboard (`Open Dashboard`):** Click any user row or **Open Dashboard** to enter that user's dashboard view (marked with an amber **`ADMIN ACCESS`** top banner). Click **← Return to Admin Console** to exit back to the admin directory.
- **Delete Non-Admin Accounts (`Remove`):** Click **Remove** on any regular user account to permanently remove that user and cascade-delete all of their workspaces, devices, telemetry, and MQTT credentials. *(System admin and your active session are protected.)*

---

## 14. Step 12 — Deploying to Production (TLS & Hardened Secrets)

For production hosting (requires Docker Compose v2.20+), use the override compose file [docker-compose.prod.yml](docker-compose.prod.yml):

1. Copy `.env.example` to `.env` and replace **all** default secrets (`APP_ENV=production` causes the Go backend to refuse startup if default/weak secrets, wildcard CORS, or an empty Redis password are active):
   ```env
   APP_ENV=production
   CORS_ALLOWED_ORIGINS=https://your-domain.com
   PUBLIC_SERVER_URL=https://your-domain.com
   FRONTEND_URL=https://your-domain.com
   JWT_SECRET=<at-least-32-random-characters>
   ADMIN_API_KEY=<at-least-32-random-characters>
   ADMIN_PASSWORD=<strong-password>
   MQTT_PASSWORD=<strong-password>
   REDIS_PASSWORD=<strong-password-at-least-12-chars>
   # Set MQTT_TLS_SERVER_NAME if server.crt SAN only covers your public domain (not "mosquitto")
   MQTT_TLS_SERVER_NAME=your-domain.com
   ```
2. Place your TLS certificates (`ca.crt`, `server.crt`, `server.key`) inside `./infra/certs/`:
   - `frontend` mounts `./infra/certs:/etc/nginx/certs:ro` with [frontend/nginx-tls.conf.example](frontend/nginx-tls.conf.example) to serve HTTPS on port `443` (and redirect port `80` → HTTPS).
   - `mosquitto` mounts `./infra/certs:/mosquitto/certs:ro` with [infra/mosquitto-tls.conf.example](infra/mosquitto-tls.conf.example) for MQTTS (`8883`) and WSS (`9001`).
   - `backend` mounts `./infra/certs:/etc/mqtt-certs:ro` and connects internally via `ssl://mosquitto:8883` verifying `ca.crt`.
3. Launch with production overrides:
   ```bash
   docker compose -f docker-compose.yml -f docker-compose.prod.yml up -d --build
   ```
   This closes direct host access to internal ports (`5433`, `6379`, `8080`, plaintext `1883`, dev `3000`), exposing only HTTPS (`80`/`443`), MQTTS (`8883`), and WSS (`9001`), while enforcing `APP_ENV=production`, `ALLOW_AUTO_PROVISION=false`, `REQUIRE_MQTT_DEVICE_TOKEN=true`, and `MQTT_DYNSEC_ENABLED=true`.

> [!NOTE]
> The reference ESP32 sketch ([firmware/esp32-dht22/src/main.cpp](firmware/esp32-dht22/src/main.cpp)) uses unencrypted `WiFiClient` (ports `8080`/`1883`) for local LAN setups. Before connecting physical ESP32 boards directly over the public internet to a production host (`443`/`8883`), switch the sketch to `WiFiClientSecure` configured with your TLS root CA certificate (or terminate TLS at an internal LAN gateway).

---

## 15. Troubleshooting & Common Questions

### 1. My ESP32 or Simulator fails to connect to MQTT ("not authorised" / `rc=5`)
- Anonymous MQTT connections are disabled by default (`ALLOW_ANONYMOUS_MQTT=false`).
- **Fix:** Generate a **Claim Token** (`prov_...`) in **Add Device → Claim Token** and pass `-claim-token` to the simulator (or enter it in the ESP32 captive portal), or authenticate using the exact `<tenant_id>:<device_id>` username and `dev_tok_...` password from **Register New**.

### 2. Why does the Live Dashboard show "No Device Connected (Offline)"?
- While a device is `offline`, the dashboard hides previously stored telemetry so old data is never confused with live sensor readings.
- **Fix:** Start your ESP32 or simulator, or click **View Stored History** on that card to inspect archived telemetry. *(Devices that send no telemetry for 60 seconds are automatically marked `offline`.)*

### 3. Why does the top bar display "Paused" instead of "Poll: 5s"?
- The **Pause** icon in the top-right polling controller was clicked.
- **Fix:** Click the green **Play** icon to resume the 5-second countdown ticker.

### 4. My physical ESP32 cannot reach the backend or OTA fails
- **Use 2.4 GHz Wi-Fi:** ESP32 boards cannot connect to 5 GHz Wi-Fi networks.
- **Never use `localhost` on the ESP32:** Always enter your computer's LAN IP (e.g., `192.168.1.50`) in the captive portal or `config.h`.
- **Check `PUBLIC_SERVER_URL` for OTA:** Set `PUBLIC_SERVER_URL=http://<YOUR_PC_LAN_IP>:8080` in `.env` (do not leave it as `http://localhost:8080`), or leave it blank and browse the UI via `http://<YOUR_PC_LAN_IP>:3000`.
- **Check Firewall:** Allow inbound TCP connections on ports **`8080`** and **`1883`** on your private network.
- **Reopen Wi-Fi Setup Portal:** Hold the **`BOOT` (`GPIO 0`)** button on the ESP32 for **3 seconds** to clear NVS and relaunch `IoT-Setup-XXXX` at `http://192.168.4.1`.

### 5. Serial Monitor prints `Failed to read from sensor!` or `nan`
- Confirm DHT22 `VCC` is connected to **`3V3`** (not `VIN`), `DATA` is connected to **`GPIO 4`**, and `GND` is connected to **`GND`**.
- If using a bare 4-pin DHT22 sensor, verify a **4.7kΩ–10kΩ pull-up resistor** is installed between `3V3` and `GPIO 4`.

### 6. How do I wipe all data and start completely fresh?
```bash
docker compose down -v
docker compose up -d --build
```
