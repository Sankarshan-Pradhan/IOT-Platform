#ifndef CONFIG_H
#define CONFIG_H

// ==============================================================================
// Arduino IDE - Days 3–4: ESP32 + DHT22 Firmware Configuration
// ==============================================================================

// ------------------------------------------------------------------------------
// 1. WiFi Settings
// ------------------------------------------------------------------------------
#define WIFI_SSID             "YOUR_WIFI_SSID"
#define WIFI_PASSWORD         "YOUR_WIFI_PASSWORD"

// ------------------------------------------------------------------------------
// 2. MQTT Broker & Backend API Settings
// ------------------------------------------------------------------------------
// Host running Mosquitto & Go Backend (use your local LAN IP e.g. 192.168.1.15; do NOT use localhost on ESP32)
#define MQTT_BROKER           "192.168.1.100"
#define MQTT_PORT             1883
#define BACKEND_HOST          MQTT_BROKER
#define BACKEND_PORT          8080

// Credentials (leave empty if using per-device auth_token / claim_token)
#define MQTT_USER             ""
#define MQTT_PASSWORD         ""

// ------------------------------------------------------------------------------
// 3. Device Identification & Provisioning
// Option A (Recommended - Zero-Touch Captive Portal / Claim Token):
//   Leave WIFI_SSID as "YOUR_WIFI_SSID" or set CLAIM_TOKEN from Dashboard -> Add Device -> Claim Token.
// Option B (Manual Pre-Registration):
//   Register the device in the dashboard and paste DEVICE_ID, TENANT_ID, and DEVICE_AUTH_TOKEN below.
// ------------------------------------------------------------------------------
#define CLAIM_TOKEN           ""
#define DEVICE_AUTH_TOKEN     ""
#define SETUP_AP_PASSWORD     "iot-setup-2026" // WPA2 passphrase (>= 8 chars) for IoT-Setup-XXXX captive portal AP
#define DEVICE_ID             "esp32-dht22-01"
#define TENANT_ID             "a0000000-0000-0000-0000-000000000001"
#define FIRMWARE_VERSION      "v1.0.0"

// Topic structure fallback prefix
#define MQTT_TOPIC_PREFIX     "devices"

// ------------------------------------------------------------------------------
// 4. Hardware Pinout
// ------------------------------------------------------------------------------
#define DHT_PIN               4     // ESP32 GPIO connected to DHT22 DATA (Recommended: GPIO 4 or GPIO 22)
#define DHT_TYPE              DHT22 // DHT22 / AM2302
#define STATUS_LED_PIN        2     // Built-in status LED on ESP32 DevKit (GPIO 2)
#define RELAY_PIN             26    // AC/DC Relay Module IN (GPIO 26, Active HIGH)
#define FACTORY_RESET_PIN     0     // Hold BOOT button (GPIO 0) for 3s to clear NVS & reopen setup AP

// ------------------------------------------------------------------------------
// 5. Intervals & Reconnect Backoff Configuration
// ------------------------------------------------------------------------------
#define PUBLISH_INTERVAL_MS   5000  // 5 seconds publish interval (Days 3-4 requirement)
#define INITIAL_BACKOFF_MS    8000  // Initial reconnect backoff: 8,000 ms (8s minimum for DHCP)
#define MAX_BACKOFF_MS        60000 // Maximum reconnect backoff cap: 60,000 ms (60s)

#endif // CONFIG_H
