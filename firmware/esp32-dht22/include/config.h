// ==============================================================================
// ESP32 Provisioning Config for IoT Platform
// Generated automatically from IoT Platform Dashboard
// ==============================================================================
#ifndef CONFIG_H
#define CONFIG_H

// WiFi Credentials (Replace with your local Wi-Fi network before flashing)
#define WIFI_SSID             "YOUR_WIFI_SSID"
#define WIFI_PASSWORD         "YOUR_WIFI_PASSWORD"

// MQTT Broker
#define MQTT_BROKER           "192.168.1.100"
#define MQTT_PORT             1883

// Authentication & Identity
#define TENANT_ID             "a0000000-0000-0000-0000-000000000001"
#define CHANNEL_ID            "chan-iot-lab-ev8904"
#define DEVICE_ID             "esp32-dht22-node1"
#define MQTT_USER             ""
#define MQTT_PASSWORD         ""

// MQTT Topics
#define MQTT_TOPIC_PREFIX     "devices"
#define MQTT_TELEMETRY_TOPIC  "devices/esp32-dht22-node1/telemetry"

// Hardware Pinout
#define DHT_PIN               4     // ESP32 GPIO connected to DHT22 DATA
#define DHT_TYPE              DHT22
#define STATUS_LED_PIN        2     // Built-in status LED on ESP32 DevKit (GPIO 2)
#define RELAY_PIN             26    // AC/DC Relay Module IN (Active HIGH)

// Polling & Reconnect Settings
#define PUBLISH_INTERVAL_MS   5000  // 5 seconds
#define INITIAL_BACKOFF_MS    8000  // 8 seconds minimum to allow DHCP negotiation
#define MAX_BACKOFF_MS        60000 // 60 seconds

#endif // CONFIG_H
