/**
 * ==============================================================================
 * IoT Platform - ESP32 + DHT22 Production Firmware
 * ==============================================================================
 * Features:
 *  - Zero-Touch Provisioning:
 *      * Built-in SoftAP Captive Portal (IoT-Setup-XXXX -> http://192.168.4.1)
 *      * NVS Persistent Storage (Preferences) for Wi-Fi, Server, Keys & Credentials
 *      * Claim-Token Exchange (POST /api/v1/devices/claim) -> auth_token OR on-chip ECDSA CSR -> X.509 mTLS certificate
 *      * Factory Reset via BOOT button (GPIO 0 held 3s) or downlink "factory_reset"
 *  - Authenticated MQTT (Token or X.509 mTLS over WiFiClientSecure)
 *  - Tenant-Scoped Topics: tenants/<tenant_id>/devices/<device_id>/...
 *  - Authenticated HTTP/HTTPS Fallback
 *  - Two-Way Downlink Actuation (set_relay, toggle_led, set_interval, reboot, ota_update, factory_reset)
 * ==============================================================================
 */

#include <Arduino.h>
#include <WiFi.h>
#include <WiFiClientSecure.h>
#include <WebServer.h>
#include <DNSServer.h>
#include <HTTPClient.h>
#include <HTTPUpdate.h>
#include <PubSubClient.h>
#include <DHT.h>
#include <ArduinoJson.h>
#include <Preferences.h>
#include <mbedtls/pk.h>
#include <mbedtls/ecp.h>
#include <mbedtls/x509_csr.h>
#include <mbedtls/entropy.h>
#include <mbedtls/ctr_drbg.h>
#include "config.h"

#ifndef MQTT_USER
#define MQTT_USER ""
#endif
#ifndef MQTT_PASSWORD
#define MQTT_PASSWORD ""
#endif
#ifndef MQTT_TOPIC_PREFIX
#define MQTT_TOPIC_PREFIX "devices"
#endif
#ifndef BACKEND_HOST
#define BACKEND_HOST MQTT_BROKER
#endif
#ifndef BACKEND_PORT
#define BACKEND_PORT 8080
#endif
#ifndef CLAIM_TOKEN
#define CLAIM_TOKEN ""
#endif
#ifndef DEVICE_AUTH_TOKEN
#define DEVICE_AUTH_TOKEN ""
#endif
#ifndef FIRMWARE_VERSION
#define FIRMWARE_VERSION "v1.0.0"
#endif
#ifndef FACTORY_RESET_PIN
#define FACTORY_RESET_PIN 0
#endif
#ifndef SETUP_AP_PASSWORD
#define SETUP_AP_PASSWORD "iot-setup-2026"
#endif
#ifndef USE_TLS
#define USE_TLS false
#endif
#ifndef USE_MTLS_PROVISIONING
#define USE_MTLS_PROVISIONING false
#endif
#ifndef TLS_ROOT_CA_PEM
#define TLS_ROOT_CA_PEM ""
#endif

// ------------------------------------------------------------------------------
// Global Instances & Objects
// ------------------------------------------------------------------------------
WiFiClient espClient;
WiFiClientSecure espSecureClient;
PubSubClient mqttClient(espClient);
DHT dht(DHT_PIN, DHT_TYPE);
Preferences prefs;
WebServer portalServer(80);
DNSServer dnsServer;

// Runtime Provisioned Configuration (loaded from NVS, falling back to config.h)
static String runtimeWifiSSID;
static String runtimeWifiPass;
static String runtimeMqttBroker;
static uint16_t runtimeMqttPort = MQTT_PORT;
static String runtimeBackendHost;
static uint16_t runtimeBackendPort = BACKEND_PORT;
static String runtimeClaimToken;
static String runtimeDeviceName;
static String runtimeDeviceID;
static String runtimeTenantID;
static String runtimeAuthToken;
static String runtimePrivKeyPEM;
static String runtimeClientCertPEM;
static String runtimeCaCertPEM;
static bool   runtimeUseTLS  = USE_TLS;
static bool   runtimeUseMTLS = USE_MTLS_PROVISIONING;

static bool isPortalActive = false;
static bool isProvisioned  = false;

// ------------------------------------------------------------------------------
// Timing & Backoff State Variables
// ------------------------------------------------------------------------------
static unsigned long lastPublishMillis    = 0;
static unsigned long lastWifiRetryMillis  = 0;
static unsigned long wifiBackoffMs        = INITIAL_BACKOFF_MS;
static unsigned long wifiDisconnectedAt   = 0;
static unsigned long lastMqttRetryMillis  = 0;
static unsigned long mqttBackoffMs        = INITIAL_BACKOFF_MS;
static unsigned long lastClaimRetryMillis = 0;
static unsigned long resetBtnPressedAt    = 0;
static uint32_t      messageSequence      = 0;
static unsigned long publishIntervalMs    = PUBLISH_INTERVAL_MS;

// Actuation & Hardware State
static bool relayState = false;
static bool ledState   = false;

// Topic buffers
static char telemetryTopic[192];
static char statusTopic[192];
static char commandTopic[192];
static char ackTopic[192];

// ------------------------------------------------------------------------------
// Function Declarations
// ------------------------------------------------------------------------------
void loadProvisioningFromNVS();
void clearProvisioningNVS();
void rebuildTopics();
void startCaptivePortal();
void handleCaptivePortal();
void setupWiFi();
void maintainWiFiConnection();
bool provisionViaClaimToken();
void maintainMQTTConnection();
void publishTelemetry();
void checkFactoryResetButton();
void blinkLED(uint8_t count, unsigned int durationMs);
void onMqttMessage(char* topic, byte* payload, unsigned int length);

static String htmlEscape(const String& in) {
    String out = in;
    out.replace("&", "&amp;");
    out.replace("<", "&lt;");
    out.replace(">", "&gt;");
    out.replace("\"", "&quot;");
    return out;
}

void loadProvisioningFromNVS() {
    prefs.begin("iot_prov", false);
    runtimeWifiSSID      = prefs.getString("wifi_ssid", WIFI_SSID);
    runtimeWifiPass      = prefs.getString("wifi_pass", WIFI_PASSWORD);
    runtimeMqttBroker    = prefs.getString("mqtt_broker", MQTT_BROKER);
    runtimeMqttPort      = (uint16_t)prefs.getUInt("mqtt_port", MQTT_PORT);
    runtimeBackendHost   = prefs.getString("backend_host", BACKEND_HOST);
    runtimeBackendPort   = (uint16_t)prefs.getUInt("backend_port", BACKEND_PORT);
    runtimeClaimToken    = prefs.getString("claim_token", CLAIM_TOKEN);
    runtimeDeviceName    = prefs.getString("device_name", "");
    runtimeDeviceID      = prefs.getString("device_id", DEVICE_ID);
    runtimeTenantID      = prefs.getString("tenant_id", TENANT_ID);
    runtimeAuthToken     = prefs.getString("auth_token", DEVICE_AUTH_TOKEN);
    runtimePrivKeyPEM    = prefs.getString("priv_key_pem", "");
    runtimeClientCertPEM = prefs.getString("client_cert_pem", "");
    runtimeCaCertPEM     = prefs.getString("ca_cert_pem", TLS_ROOT_CA_PEM);
    runtimeUseTLS        = prefs.getBool("use_tls", USE_TLS);
    runtimeUseMTLS       = prefs.getBool("use_mtls", USE_MTLS_PROVISIONING);
    prefs.end();

    if (runtimeMqttBroker.length() == 0)  runtimeMqttBroker = MQTT_BROKER;
    if (runtimeBackendHost.length() == 0) runtimeBackendHost = runtimeMqttBroker;
    if (runtimeMqttPort == 0)             runtimeMqttPort = MQTT_PORT;
    if (runtimeBackendPort == 0)          runtimeBackendPort = BACKEND_PORT;
    if (runtimeDeviceID.length() == 0)    runtimeDeviceID = DEVICE_ID;
    if (runtimeTenantID.length() == 0)    runtimeTenantID = TENANT_ID;
    if (runtimeUseMTLS)                   runtimeUseTLS = true;

    isProvisioned = (runtimeAuthToken.length() > 0) ||
                    (runtimeClientCertPEM.length() > 0 && runtimePrivKeyPEM.length() > 0);
}

void configureTLSClient(WiFiClientSecure& tlsClient) {
    if (runtimeCaCertPEM.length() > 0) {
        tlsClient.setCACert(runtimeCaCertPEM.c_str());
    } else {
        // Note: Set TLS_ROOT_CA_PEM in config.h or provision via CA endpoint for strict server cert pinning
        tlsClient.setInsecure();
    }
    if (runtimeClientCertPEM.length() > 0 && runtimePrivKeyPEM.length() > 0) {
        tlsClient.setCertificate(runtimeClientCertPEM.c_str());
        tlsClient.setPrivateKey(runtimePrivKeyPEM.c_str());
    }
}

bool generateECDSAKeyAndCSR(const String& commonName, String& outKeyPEM, String& outCSRPEM) {
    mbedtls_pk_context key;
    mbedtls_x509write_csr req;
    mbedtls_entropy_context entropy;
    mbedtls_ctr_drbg_context ctr_drbg;

    mbedtls_pk_init(&key);
    mbedtls_x509write_csr_init(&req);
    mbedtls_entropy_init(&entropy);
    mbedtls_ctr_drbg_init(&ctr_drbg);

    bool ok = false;
    const char* pers = "iot_esp32_csr";
    unsigned char keyBuf[1024];
    unsigned char csrBuf[2048];
    memset(keyBuf, 0, sizeof(keyBuf));
    memset(csrBuf, 0, sizeof(csrBuf));

    if (mbedtls_ctr_drbg_seed(&ctr_drbg, mbedtls_entropy_func, &entropy,
                              (const unsigned char*)pers, strlen(pers)) != 0) {
        goto cleanup;
    }
    if (mbedtls_pk_setup(&key, mbedtls_pk_info_from_type(MBEDTLS_PK_ECKEY)) != 0) {
        goto cleanup;
    }
    if (mbedtls_ecp_gen_key(MBEDTLS_ECP_DP_SECP256R1, mbedtls_pk_ec(key),
                            mbedtls_ctr_drbg_random, &ctr_drbg) != 0) {
        goto cleanup;
    }
    if (mbedtls_pk_write_key_pem(&key, keyBuf, sizeof(keyBuf)) != 0) {
        goto cleanup;
    }

    mbedtls_x509write_csr_set_md_alg(&req, MBEDTLS_MD_SHA256);
    mbedtls_x509write_csr_set_key(&req, &key);
    {
        String subj = "CN=" + commonName;
        if (mbedtls_x509write_csr_set_subject_name(&req, subj.c_str()) != 0) {
            goto cleanup;
        }
    }
    if (mbedtls_x509write_csr_pem(&req, csrBuf, sizeof(csrBuf),
                                  mbedtls_ctr_drbg_random, &ctr_drbg) != 0) {
        goto cleanup;
    }

    outKeyPEM = String((const char*)keyBuf);
    outCSRPEM = String((const char*)csrBuf);
    ok = true;

cleanup:
    mbedtls_x509write_csr_free(&req);
    mbedtls_pk_free(&key);
    mbedtls_ctr_drbg_free(&ctr_drbg);
    mbedtls_entropy_free(&entropy);
    return ok;
}

void clearProvisioningNVS() {
    prefs.begin("iot_prov", false);
    prefs.clear();
    prefs.end();
    Serial.println("[NVS] Provisioning storage cleared (factory reset).");
}

void rebuildTopics() {
    if (runtimeTenantID.length() > 0) {
        snprintf(telemetryTopic, sizeof(telemetryTopic), "tenants/%s/devices/%s/telemetry", runtimeTenantID.c_str(), runtimeDeviceID.c_str());
        snprintf(statusTopic, sizeof(statusTopic), "tenants/%s/devices/%s/status", runtimeTenantID.c_str(), runtimeDeviceID.c_str());
        snprintf(commandTopic, sizeof(commandTopic), "tenants/%s/devices/%s/commands", runtimeTenantID.c_str(), runtimeDeviceID.c_str());
        snprintf(ackTopic, sizeof(ackTopic), "tenants/%s/devices/%s/command_ack", runtimeTenantID.c_str(), runtimeDeviceID.c_str());
    } else {
        snprintf(telemetryTopic, sizeof(telemetryTopic), "%s/%s/telemetry", MQTT_TOPIC_PREFIX, runtimeDeviceID.c_str());
        snprintf(statusTopic, sizeof(statusTopic), "%s/%s/status", MQTT_TOPIC_PREFIX, runtimeDeviceID.c_str());
        snprintf(commandTopic, sizeof(commandTopic), "%s/%s/commands", MQTT_TOPIC_PREFIX, runtimeDeviceID.c_str());
        snprintf(ackTopic, sizeof(ackTopic), "%s/%s/command_ack", MQTT_TOPIC_PREFIX, runtimeDeviceID.c_str());
    }
}

bool needsCaptivePortalSetup() {
    if (runtimeWifiSSID.length() == 0 || runtimeWifiSSID == "YOUR_WIFI_SSID") {
        return true;
    }
    if (!isProvisioned && runtimeClaimToken.length() == 0) {
        return true;
    }
    return false;
}

String buildPortalPage() {
    int n = WiFi.scanNetworks();
    String optionsHtml;
    for (int i = 0; i < n && i < 15; i++) {
        String ssid = WiFi.SSID(i);
        if (ssid.length() == 0) continue;
        optionsHtml += "<option value='" + htmlEscape(ssid) + "'>" + htmlEscape(ssid) + " (" + String(WiFi.RSSI(i)) + " dBm)</option>";
    }

    String defaultHost = (runtimeBackendHost == "192.168.1.100") ? "" : runtimeBackendHost;
    String defaultSsid = (runtimeWifiSSID == "YOUR_WIFI_SSID") ? "" : runtimeWifiSSID;

    String html = F(
        "<!DOCTYPE html><html><head><meta name='viewport' content='width=device-width,initial-scale=1'>"
        "<title>IoT Node Provisioning</title>"
        "<style>"
        "body{font-family:-apple-system,BlinkMacSystemFont,Segoe UI,Roboto,sans-serif;background:#0f172a;color:#e2e8f0;margin:0;padding:18px}"
        ".card{max-width:440px;margin:0 auto;background:#1e293b;border:1px solid #334155;border-radius:14px;padding:20px}"
        "h1{font-size:18px;margin:0 0 6px;color:#34d399}p{font-size:12px;color:#94a3b8;margin:0 0 16px}"
        "label{display:block;font-size:11px;font-weight:700;text-transform:uppercase;color:#94a3b8;margin:10px 0 4px}"
        "input,select{width:100%;box-sizing:border-box;padding:10px;border-radius:8px;border:1px solid #475569;background:#0f172a;color:#f8fafc;font-size:13px}"
        "button{width:100%;margin-top:16px;padding:12px;border:0;border-radius:10px;background:#10b981;color:#022c22;font-weight:700;font-size:14px;cursor:pointer}"
        ".row{display:flex;gap:10px}.row>div{flex:1}"
        "details{margin-top:12px;border-top:1px solid #334155;padding-top:10px}summary{font-size:12px;color:#38bdf8;cursor:pointer}"
        "</style></head><body><div class='card'>"
        "<h1>IoT Node Provisioning</h1>"
        "<p>Configure Wi-Fi and your IoT Platform claim token. MAC: "
    );
    html += WiFi.macAddress() + F("</p><form method='POST' action='/save'>");
    if (optionsHtml.length() > 0) {
        html += F("<label>Nearby Wi-Fi Networks</label><select onchange=\"document.getElementById('ssid').value=this.value\"><option value=''>-- Select network --</option>");
        html += optionsHtml + F("</select>");
    }
    html += F("<label>Wi-Fi SSID *</label><input id='ssid' name='wifi_ssid' required value='");
    html += htmlEscape(defaultSsid) + F("' placeholder='Office_WiFi'>");
    html += F("<label>Wi-Fi Password</label><input name='wifi_pass' type='password' placeholder='Leave blank if open network'>");
    html += F("<label>Server / Host IP *</label><input name='backend_host' required value='");
    html += htmlEscape(defaultHost) + F("' placeholder='192.168.1.50'>");
    html += F("<div class='row'><div><label>API Port</label><input name='backend_port' type='number' value='");
    html += String(runtimeBackendPort) + F("'></div><div><label>MQTT Port</label><input name='mqtt_port' type='number' value='");
    html += String(runtimeMqttPort) + F("'></div></div>");
    html += F("<label>Claim Token (from Dashboard)</label><input name='claim_token' value='");
    html += htmlEscape(runtimeClaimToken) + F("' placeholder='prov_...'>");
    html += F("<label>Device Name (optional)</label><input name='device_name' value='");
    html += htmlEscape(runtimeDeviceName) + F("' placeholder='Cold Room Sensor 01'>");
    html += F("<label style='display:flex;align-items:center;gap:8px;text-transform:none;margin-top:12px'>"
              "<input style='width:auto' type='checkbox' name='use_mtls' value='1'");
    if (runtimeUseMTLS) html += F(" checked");
    html += F("> Use X.509 mTLS Certificate Provisioning (ECDSA CSR)</label>");
    html += F("<details><summary>Manual Credentials (if not using Claim Token)</summary>"
              "<label>Device ID</label><input name='device_id' placeholder='esp32-dht22-01'>"
              "<label>Tenant ID</label><input name='tenant_id' placeholder='a0000000-...'>"
              "<label>Device Auth Token</label><input name='auth_token' placeholder='dev_tok_...'>"
              "</details>"
              "<button type='submit'>Save &amp; Provision Device</button></form></div></body></html>");
    return html;
}

void startCaptivePortal() {
    if (isPortalActive) return;

    WiFi.disconnect(true);
    delay(100);
    WiFi.mode(WIFI_AP_STA);

    String mac = WiFi.macAddress();
    mac.replace(":", "");
    String apName = "IoT-Setup-" + mac.substring(max(0, (int)mac.length() - 4));

    if (strlen(SETUP_AP_PASSWORD) >= 8) {
        WiFi.softAP(apName.c_str(), SETUP_AP_PASSWORD);
    } else {
        WiFi.softAP(apName.c_str());
    }
    delay(200);
    IPAddress apIP = WiFi.softAPIP();

    dnsServer.start(53, "*", apIP);

    portalServer.on("/", HTTP_GET, []() {
        portalServer.send(200, "text/html", buildPortalPage());
    });

    portalServer.on("/save", HTTP_POST, []() {
        String ssid      = portalServer.arg("wifi_ssid");
        String pass      = portalServer.arg("wifi_pass");
        String host      = portalServer.arg("backend_host");
        uint16_t bPort   = (uint16_t)portalServer.arg("backend_port").toInt();
        uint16_t mPort   = (uint16_t)portalServer.arg("mqtt_port").toInt();
        String cTok      = portalServer.arg("claim_token");
        String dName     = portalServer.arg("device_name");
        String dId       = portalServer.arg("device_id");
        String tId       = portalServer.arg("tenant_id");
        String aTok      = portalServer.arg("auth_token");
        bool   useMTLS   = portalServer.hasArg("use_mtls");

        ssid.trim(); host.trim(); cTok.trim(); dName.trim(); dId.trim(); tId.trim(); aTok.trim();
        if (bPort == 0) bPort = useMTLS ? 443 : 8080;
        if (mPort == 0) mPort = useMTLS ? 8883 : 1883;

        if (ssid.length() == 0 || host.length() == 0 || (cTok.length() == 0 && aTok.length() == 0)) {
            portalServer.send(400, "text/html", "<h3>Missing required Wi-Fi SSID, Server Host, or Claim/Auth Token.</h3><a href='/'>Go Back</a>");
            return;
        }

        prefs.begin("iot_prov", false);
        prefs.putString("wifi_ssid", ssid);
        prefs.putString("wifi_pass", pass);
        prefs.putString("backend_host", host);
        prefs.putUInt("backend_port", bPort);
        prefs.putString("mqtt_broker", host);
        prefs.putUInt("mqtt_port", mPort);
        prefs.putString("claim_token", cTok);
        prefs.putString("device_name", dName);
        prefs.putBool("use_mtls", useMTLS);
        prefs.putBool("use_tls", useMTLS);
        if (dId.length() > 0) prefs.putString("device_id", dId);
        if (tId.length() > 0) prefs.putString("tenant_id", tId);
        if (aTok.length() > 0) {
            prefs.putString("auth_token", aTok);
            prefs.putString("claim_token", "");
        } else {
            prefs.putString("auth_token", "");
        }
        prefs.putString("priv_key_pem", "");
        prefs.putString("client_cert_pem", "");
        prefs.end();

        portalServer.send(200, "text/html",
            "<html><body style='font-family:sans-serif;background:#0f172a;color:#e2e8f0;padding:24px;text-align:center'>"
            "<h2 style='color:#34d399'>Settings Saved!</h2>"
            "<p>Rebooting node to connect and claim credentials...</p></body></html>");
        delay(1200);
        ESP.restart();
    });

    portalServer.onNotFound([]() {
        portalServer.sendHeader("Location", String("http://") + WiFi.softAPIP().toString() + "/", true);
        portalServer.send(302, "text/plain", "");
    });

    portalServer.begin();
    isPortalActive = true;

    Serial.println("==================================================");
    Serial.println("   PROVISIONING CAPTIVE PORTAL ACTIVE");
    Serial.printf("   Wi-Fi AP SSID: %s\n", apName.c_str());
    if (strlen(SETUP_AP_PASSWORD) >= 8) {
        Serial.printf("   Wi-Fi AP Pass: %s\n", SETUP_AP_PASSWORD);
    }
    Serial.printf("   Portal URL:   http://%s\n", apIP.toString().c_str());
    Serial.println("==================================================");
}

void handleCaptivePortal() {
    dnsServer.processNextRequest();
    portalServer.handleClient();
    static unsigned long lastBlink = 0;
    if (millis() - lastBlink >= 400) {
        lastBlink = millis();
        digitalWrite(STATUS_LED_PIN, !digitalRead(STATUS_LED_PIN));
    }
}

bool provisionViaClaimToken() {
    if (runtimeClaimToken.length() == 0) {
        return isProvisioned;
    }

    HTTPClient http;
    String scheme = runtimeUseTLS ? "https://" : "http://";
    String claimUrl = scheme + runtimeBackendHost + ":" + String(runtimeBackendPort) + "/api/v1/devices/claim";
    if (runtimeUseTLS) {
        configureTLSClient(espSecureClient);
        http.begin(espSecureClient, claimUrl);
    } else {
        http.begin(claimUrl);
    }
    http.addHeader("Content-Type", "application/json");

    JsonDocument reqDoc;
    reqDoc["claim_token"]      = runtimeClaimToken;
    reqDoc["hardware_id"]      = WiFi.macAddress();
    if (runtimeDeviceName.length() > 0) {
        reqDoc["name"] = runtimeDeviceName;
    }
    reqDoc["device_type"]      = "ESP32 + DHT22";
    reqDoc["firmware_version"] = FIRMWARE_VERSION;

    String generatedPrivKey;
    String generatedCSR;
    if (runtimeUseMTLS) {
        String cnHint = runtimeDeviceID.length() > 0 ? runtimeDeviceID : WiFi.macAddress();
        if (!generateECDSAKeyAndCSR(cnHint, generatedPrivKey, generatedCSR)) {
            Serial.println("[PROVISION] Failed generating on-chip ECDSA keypair/CSR!");
            http.end();
            return false;
        }
        reqDoc["csr_pem"] = generatedCSR;
        Serial.println("[PROVISION] Generated on-chip ECDSA P-256 keypair and CSR for mTLS onboarding.");
    }

    String reqBody;
    serializeJson(reqDoc, reqBody);

    Serial.printf("[PROVISION] Claiming device at %s (MAC: %s, mTLS: %s)...\n",
                  claimUrl.c_str(), WiFi.macAddress().c_str(), runtimeUseMTLS ? "ON" : "OFF");
    int code = http.POST(reqBody);
    if (code >= 200 && code < 300) {
        String respStr = http.getString();
        JsonDocument respDoc;
        if (!deserializeJson(respDoc, respStr)) {
            const char* tId      = respDoc["tenant_id"] | "";
            const char* dId      = respDoc["device_id"] | "";
            const char* aTok     = respDoc["auth_token"] | "";
            const char* certPem  = respDoc["certificate_pem"] | "";
            const char* caPem    = respDoc["ca_certificate_pem"] | "";

            bool gotMTLS = (strlen(dId) > 0 && strlen(certPem) > 0 && generatedPrivKey.length() > 0);
            bool gotTok  = (strlen(dId) > 0 && strlen(aTok) > 0);

            if (gotMTLS || gotTok) {
                runtimeTenantID   = tId;
                runtimeDeviceID   = dId;
                runtimeAuthToken  = aTok;
                runtimeClaimToken = "";
                if (gotMTLS) {
                    runtimePrivKeyPEM    = generatedPrivKey;
                    runtimeClientCertPEM = certPem;
                    if (strlen(caPem) > 0) {
                        runtimeCaCertPEM = caPem;
                    }
                    configureTLSClient(espSecureClient);
                    mqttClient.setClient(espSecureClient);
                }

                prefs.begin("iot_prov", false);
                prefs.putString("tenant_id", runtimeTenantID);
                prefs.putString("device_id", runtimeDeviceID);
                prefs.putString("auth_token", runtimeAuthToken);
                prefs.putString("priv_key_pem", runtimePrivKeyPEM);
                prefs.putString("client_cert_pem", runtimeClientCertPEM);
                prefs.putString("ca_cert_pem", runtimeCaCertPEM);
                prefs.putString("claim_token", "");
                prefs.end();

                isProvisioned = true;
                rebuildTopics();
                Serial.printf("[PROVISION] Success! Claimed device_id='%s' in tenant='%s' (mode: %s)\n",
                              runtimeDeviceID.c_str(), runtimeTenantID.c_str(), gotMTLS ? "mTLS X.509" : "token");
                http.end();
                return true;
            }
        }
    } else {
        Serial.printf("[PROVISION] Claim failed (HTTP %d): %s\n", code, http.getString().c_str());
        if (code == 401 || code == 400 || code == 403) {
            prefs.begin("iot_prov", false);
            prefs.putString("claim_token", "");
            prefs.end();
            runtimeClaimToken = "";
            http.end();
            startCaptivePortal();
            return false;
        }
    }
    http.end();
    return false;
}

void checkFactoryResetButton() {
    if (digitalRead(FACTORY_RESET_PIN) == LOW) {
        if (resetBtnPressedAt == 0) {
            resetBtnPressedAt = millis();
        } else if (millis() - resetBtnPressedAt >= 3000) {
            Serial.println("[RESET] Factory reset button held 3s! Clearing NVS and restarting...");
            blinkLED(6, 80);
            clearProvisioningNVS();
            delay(300);
            ESP.restart();
        }
    } else {
        resetBtnPressedAt = 0;
    }
}

// ------------------------------------------------------------------------------
// Setup
// ------------------------------------------------------------------------------
void setup() {
    Serial.begin(115200);
    delay(500);

    pinMode(STATUS_LED_PIN, OUTPUT);
    digitalWrite(STATUS_LED_PIN, LOW);
    pinMode(FACTORY_RESET_PIN, INPUT_PULLUP);
#ifdef RELAY_PIN
    pinMode(RELAY_PIN, OUTPUT);
    digitalWrite(RELAY_PIN, LOW);
#endif

    // Load provisioned identity & network settings from NVS (falling back to config.h)
    loadProvisioningFromNVS();
    rebuildTopics();

    Serial.println();
    Serial.println("==================================================");
    Serial.println("   IoT Platform: ESP32 + DHT22 Firmware Node");
    Serial.println("==================================================");
    Serial.printf("Device ID:      %s\n", runtimeDeviceID.c_str());
    Serial.printf("Tenant ID:      %s\n", runtimeTenantID.c_str());
    Serial.printf("Server Host:    %s (HTTP:%u / MQTT:%u)\n",
                  runtimeBackendHost.c_str(), runtimeBackendPort, runtimeMqttPort);
    Serial.printf("Provisioned:    %s\n", isProvisioned ? "YES" : (runtimeClaimToken.length() > 0 ? "PENDING (Claim Token)" : "UNCONFIGURED (Captive Portal)"));
    Serial.printf("DHT Pin:        GPIO %d (Type: DHT22)\n", DHT_PIN);
    Serial.printf("Telemetry Topic:%s\n", telemetryTopic);
    Serial.printf("Command Topic:  %s\n", commandTopic);
    Serial.println("==================================================");

    dht.begin();
    Serial.println("[DHT22] Sensor initialized.");

    if (needsCaptivePortalSetup()) {
        startCaptivePortal();
        return;
    }

    if (runtimeUseTLS || (runtimeClientCertPEM.length() > 0 && runtimePrivKeyPEM.length() > 0)) {
        configureTLSClient(espSecureClient);
        mqttClient.setClient(espSecureClient);
    }
    mqttClient.setServer(runtimeMqttBroker.c_str(), runtimeMqttPort);
    mqttClient.setCallback(onMqttMessage);
    mqttClient.setBufferSize(768);

    setupWiFi();
}

// ------------------------------------------------------------------------------
// Main Loop (Non-blocking)
// ------------------------------------------------------------------------------
void loop() {
    checkFactoryResetButton();

    if (isPortalActive) {
        handleCaptivePortal();
        return;
    }

    // 1. Maintain WiFi with backoff
    maintainWiFiConnection();
    if (WiFi.status() != WL_CONNECTED) {
        return;
    }

    // 1.5 If not yet provisioned and claim token is present, claim credentials once
    if (!isProvisioned && runtimeClaimToken.length() > 0) {
        unsigned long now = millis();
        if (lastClaimRetryMillis == 0 || now - lastClaimRetryMillis >= 10000) {
            lastClaimRetryMillis = now;
            provisionViaClaimToken();
        }
        return;
    }

    // 2. Maintain MQTT with backoff
    maintainMQTTConnection();
    if (!mqttClient.connected()) {
        return;
    }

    // 3. Process MQTT incoming packets / keep-alive pings
    mqttClient.loop();

    // 4. Publish telemetry on dynamically configured interval
    unsigned long currentMillis = millis();
    if (currentMillis - lastPublishMillis >= publishIntervalMs) {
        lastPublishMillis = currentMillis;
        publishTelemetry();
    }
}

// ------------------------------------------------------------------------------
// WiFi Initialization & Maintenance
// ------------------------------------------------------------------------------
void setupWiFi() {
    Serial.printf("[WiFi] Initiating connection to SSID: '%s'...\n", runtimeWifiSSID.c_str());
    WiFi.mode(WIFI_STA);
    WiFi.begin(runtimeWifiSSID.c_str(), runtimeWifiPass.c_str());
    lastWifiRetryMillis = millis();
    wifiDisconnectedAt = millis();
}

void maintainWiFiConnection() {
    if (WiFi.status() == WL_CONNECTED) {
        wifiDisconnectedAt = 0;
        if (wifiBackoffMs != INITIAL_BACKOFF_MS) {
            Serial.printf("[WiFi] Connected! IP Address: %s (RSSI: %d dBm)\n",
                          WiFi.localIP().toString().c_str(), WiFi.RSSI());
            wifiBackoffMs = INITIAL_BACKOFF_MS;
        }
        return;
    }

    if (wifiDisconnectedAt == 0) {
        wifiDisconnectedAt = millis();
    } else if (!isProvisioned && millis() - wifiDisconnectedAt >= 45000) {
        Serial.println("[WiFi] Initial Wi-Fi connection timed out (45s). Opening Captive Portal...");
        startCaptivePortal();
        return;
    }

    unsigned long currentMillis = millis();
    if (currentMillis - lastWifiRetryMillis >= wifiBackoffMs) {
        lastWifiRetryMillis = currentMillis;
        Serial.printf("[WiFi] Reconnecting to '%s' (backoff: %lu ms)...\n",
                      runtimeWifiSSID.c_str(), wifiBackoffMs);
        WiFi.disconnect();
        WiFi.begin(runtimeWifiSSID.c_str(), runtimeWifiPass.c_str());
        wifiBackoffMs = min(wifiBackoffMs * 2, (unsigned long)MAX_BACKOFF_MS);
    }
}

// ------------------------------------------------------------------------------
// MQTT Broker Maintenance with Exponential Backoff
// ------------------------------------------------------------------------------
void maintainMQTTConnection() {
    if (mqttClient.connected()) {
        return;
    }

    unsigned long currentMillis = millis();
    if (currentMillis - lastMqttRetryMillis >= mqttBackoffMs) {
        lastMqttRetryMillis = currentMillis;

        Serial.printf("[MQTT] Connecting to broker %s:%u as '%s' (backoff: %lu ms)...\n",
                      runtimeMqttBroker.c_str(), runtimeMqttPort, runtimeDeviceID.c_str(), mqttBackoffMs);

        bool connected = false;
        String mqttUsername = runtimeTenantID + ":" + runtimeDeviceID;
        if (runtimeClientCertPEM.length() > 0 && runtimePrivKeyPEM.length() > 0) {
            // mTLS mode: Mosquitto use_identity_as_username maps cert CN (<tenant>:<device>)
            connected = mqttClient.connect(mqttUsername.c_str(), nullptr, nullptr,
                                           statusTopic, 1, true, "offline");
        } else if (runtimeAuthToken.length() > 0) {
            connected = mqttClient.connect(mqttUsername.c_str(), mqttUsername.c_str(), runtimeAuthToken.c_str(),
                                           statusTopic, 1, true, "offline");
        } else if (strlen(MQTT_USER) > 0) {
            connected = mqttClient.connect(runtimeDeviceID.c_str(), MQTT_USER, MQTT_PASSWORD,
                                           statusTopic, 1, true, "offline");
        } else {
            connected = mqttClient.connect(runtimeDeviceID.c_str(), nullptr, nullptr,
                                           statusTopic, 1, true, "offline");
        }

        if (connected) {
            Serial.println("[MQTT] Connected to Mosquitto broker successfully!");
            mqttBackoffMs = INITIAL_BACKOFF_MS;

            mqttClient.publish(statusTopic, "online", true);
            mqttClient.subscribe(commandTopic, 1);
            Serial.printf("[MQTT] Subscribed to downlink commands: %s\n", commandTopic);
            blinkLED(2, 60);
        } else {
            Serial.printf("[MQTT] Connection failed (rc=%d). Retrying in %lu ms...\n",
                          mqttClient.state(), mqttBackoffMs);
            mqttBackoffMs = min(mqttBackoffMs * 2, (unsigned long)MAX_BACKOFF_MS);
        }
    }
}

// ------------------------------------------------------------------------------
// Downlink MQTT Message Callback (Two-Way Device Control & Actuation)
// ------------------------------------------------------------------------------
void onMqttMessage(char* topic, byte* payload, unsigned int length) {
    char payloadStr[768];
    const size_t copyLen = (length < sizeof(payloadStr) - 1) ? (size_t)length : (sizeof(payloadStr) - 1);
    if (copyLen > 0 && payload != nullptr) {
        memcpy(payloadStr, payload, copyLen);
    }
    payloadStr[copyLen] = '\0';

    Serial.printf("[COMMAND] Received on %s: %s\n", topic, payloadStr);

    JsonDocument doc;
    DeserializationError error = deserializeJson(doc, payloadStr);
    if (error) {
        Serial.printf("[COMMAND] JSON Parse failed: %s\n", error.c_str());
        return;
    }

    const char* cmdId = doc["command_id"] | "unknown";
    const char* action = doc["action"] | "";
    char resultMsg[128] = "Executed";
    bool success = true;

    if (strcmp(action, "set_relay") == 0) {
        relayState = doc["payload"]["state"] | false;
#ifdef RELAY_PIN
        digitalWrite(RELAY_PIN, relayState ? HIGH : LOW);
        snprintf(resultMsg, sizeof(resultMsg), "Relay set to %s (GPIO %d)", relayState ? "ON" : "OFF", RELAY_PIN);
#else
        snprintf(resultMsg, sizeof(resultMsg), "Relay set to %s", relayState ? "ON" : "OFF");
#endif
        Serial.printf("[ACTUATION] %s\n", resultMsg);
        blinkLED(1, 150);
    } else if (strcmp(action, "toggle_led") == 0) {
        ledState = doc["payload"]["state"] | false;
        digitalWrite(STATUS_LED_PIN, ledState ? HIGH : LOW);
        snprintf(resultMsg, sizeof(resultMsg), "Status LED set to %s", ledState ? "ON" : "OFF");
        Serial.printf("[ACTUATION] %s\n", resultMsg);
    } else if (strcmp(action, "set_interval") == 0) {
        unsigned long newInterval = doc["payload"]["interval_ms"] | 5000;
        publishIntervalMs = max(1000UL, newInterval);
        snprintf(resultMsg, sizeof(resultMsg), "Sampling rate set to %lu ms", publishIntervalMs);
        Serial.printf("[ACTUATION] %s\n", resultMsg);
        blinkLED(3, 40);
    } else if (strcmp(action, "reboot") == 0) {
        snprintf(resultMsg, sizeof(resultMsg), "Rebooting node in 500ms");
        Serial.printf("[ACTUATION] %s\n", resultMsg);
        JsonDocument ackDoc;
        ackDoc["command_id"] = cmdId;
        ackDoc["device_id"]  = runtimeDeviceID;
        ackDoc["status"]     = "ACKNOWLEDGED";
        ackDoc["result"]     = resultMsg;
        char ackBuffer[256];
        serializeJson(ackDoc, ackBuffer);
        mqttClient.publish(ackTopic, ackBuffer);
        delay(500);
        ESP.restart();
        return;
    } else if (strcmp(action, "factory_reset") == 0) {
        snprintf(resultMsg, sizeof(resultMsg), "Clearing NVS provisioning & rebooting into setup portal");
        Serial.printf("[ACTUATION] %s\n", resultMsg);
        JsonDocument ackDoc;
        ackDoc["command_id"] = cmdId;
        ackDoc["device_id"]  = runtimeDeviceID;
        ackDoc["status"]     = "ACKNOWLEDGED";
        ackDoc["result"]     = resultMsg;
        char ackBuffer[256];
        serializeJson(ackDoc, ackBuffer);
        mqttClient.publish(ackTopic, ackBuffer);
        delay(400);
        clearProvisioningNVS();
        ESP.restart();
        return;
    } else if (strcmp(action, "ota_update") == 0) {
        const char* otaUrl = doc["payload"]["url"] | "";
        const char* newVer = doc["payload"]["version"] | "latest";
        if (strlen(otaUrl) == 0) {
            snprintf(resultMsg, sizeof(resultMsg), "OTA Failed: missing firmware download URL");
            success = false;
        } else {
            snprintf(resultMsg, sizeof(resultMsg), "OTA Flash started: version %s from %s", newVer, otaUrl);
            Serial.printf("[OTA] %s\n", resultMsg);

            JsonDocument preAck;
            preAck["command_id"] = cmdId;
            preAck["device_id"]  = runtimeDeviceID;
            preAck["status"]     = "IN_PROGRESS";
            preAck["result"]     = resultMsg;
            char preAckBuf[256];
            serializeJson(preAck, preAckBuf);
            mqttClient.publish(ackTopic, preAckBuf);

            blinkLED(5, 50);

            httpUpdate.setLedPin(STATUS_LED_PIN, HIGH);
            httpUpdate.rebootOnUpdate(true);
            String authOtaUrl = String(otaUrl);
            if (runtimeAuthToken.length() > 0 && authOtaUrl.indexOf("device_token=") == -1) {
                authOtaUrl += (authOtaUrl.indexOf('?') == -1 ? "?device_token=" : "&device_token=") + runtimeAuthToken;
            }
            t_httpUpdate_return ret;
            if (authOtaUrl.startsWith("https://") || (runtimeClientCertPEM.length() > 0 && runtimePrivKeyPEM.length() > 0)) {
                WiFiClientSecure otaTLSClient;
                configureTLSClient(otaTLSClient);
                ret = httpUpdate.update(otaTLSClient, authOtaUrl);
            } else {
                WiFiClient updateClient;
                ret = httpUpdate.update(updateClient, authOtaUrl);
            }

            switch (ret) {
                case HTTP_UPDATE_FAILED:
                    snprintf(resultMsg, sizeof(resultMsg), "OTA Failed (code %d): %s",
                             httpUpdate.getLastError(), httpUpdate.getLastErrorString().c_str());
                    Serial.printf("[OTA] %s\n", resultMsg);
                    success = false;
                    break;
                case HTTP_UPDATE_NO_UPDATES:
                    snprintf(resultMsg, sizeof(resultMsg), "OTA Warning: no updates available");
                    Serial.printf("[OTA] %s\n", resultMsg);
                    break;
                case HTTP_UPDATE_OK:
                    Serial.println("[OTA] Firmware updated successfully! Board restarting...");
                    return;
            }
        }
    } else {
        snprintf(resultMsg, sizeof(resultMsg), "Unknown or unsupported action '%s'", action);
        success = false;
    }

    JsonDocument ackDoc;
    ackDoc["command_id"] = cmdId;
    ackDoc["device_id"]  = runtimeDeviceID;
    ackDoc["status"]     = success ? "ACKNOWLEDGED" : "FAILED";
    ackDoc["result"]     = resultMsg;

    char ackBuffer[256];
    serializeJson(ackDoc, ackBuffer);
    mqttClient.publish(ackTopic, ackBuffer);
    Serial.printf("[ACK] Published to %s: %s\n", ackTopic, ackBuffer);
}

// ------------------------------------------------------------------------------
// Sensor Read & Telemetry Publish
// ------------------------------------------------------------------------------
void publishTelemetry() {
    float humidity = dht.readHumidity();
    float temperature = dht.readTemperature();

    if (isnan(humidity) || isnan(temperature)) {
        Serial.println("[DHT22] Warning: Failed to read from sensor! Check wiring and 4.7k-10k pull-up resistor.");
        return;
    }

    temperature = roundf(temperature * 10.0f) / 10.0f;
    humidity = roundf(humidity * 10.0f) / 10.0f;

    JsonDocument doc;
    doc["device_id"]     = runtimeDeviceID;
    doc["tenant_id"]     = runtimeTenantID;
    if (runtimeAuthToken.length() > 0) {
        doc["auth_token"] = runtimeAuthToken;
    }
    doc["temperature_c"]    = temperature;
    doc["humidity_pct"]     = humidity;
    doc["firmware_version"] = FIRMWARE_VERSION;
    doc["seq"]              = ++messageSequence;
    doc["uptime_s"]      = millis() / 1000;
    doc["wifi_rssi"]     = WiFi.RSSI();

    String payloadBuffer;
    serializeJson(doc, payloadBuffer);

    bool success = false;
    if (mqttClient.connected()) {
        success = mqttClient.publish(telemetryTopic, payloadBuffer.c_str());
        if (success) {
            Serial.printf("[MQTT] [%lu s] Temp: %.1f C | Humidity: %.1f %% | RSSI: %d dBm | Topic: %s\n",
                          millis() / 1000, temperature, humidity, WiFi.RSSI(), telemetryTopic);
        }
    } else if (WiFi.status() == WL_CONNECTED) {
        HTTPClient http;
        String scheme = runtimeUseTLS ? "https://" : "http://";
        String backendUrl = scheme + runtimeBackendHost + ":" + String(runtimeBackendPort) + "/api/v1/devices/" + runtimeDeviceID + "/telemetry";
        if (runtimeUseTLS) {
            configureTLSClient(espSecureClient);
            http.begin(espSecureClient, backendUrl);
        } else {
            http.begin(backendUrl);
        }
        http.addHeader("Content-Type", "application/json");
        if (runtimeAuthToken.length() > 0) {
            http.addHeader("X-Device-Token", runtimeAuthToken);
        }
        if (runtimeTenantID.length() > 0) {
            http.addHeader("X-Tenant-ID", runtimeTenantID);
        }
        int httpCode = http.POST(payloadBuffer);
        if (httpCode >= 200 && httpCode < 300) {
            success = true;
            Serial.printf("[HTTP] [%lu s] Telemetry posted to backend: %d OK | Temp: %.1f C | Hum: %.1f %%\n",
                          millis() / 1000, httpCode, temperature, humidity);
        } else {
            Serial.printf("[HTTP] Notice: Could not post to %s (code: %d)\n", backendUrl.c_str(), httpCode);
        }
        http.end();
    }

    if (success) {
        digitalWrite(STATUS_LED_PIN, HIGH);
        delay(35);
        digitalWrite(STATUS_LED_PIN, LOW);
    } else {
        Serial.printf("[PUB] Waiting for broker or backend connection...\n");
    }
}

void blinkLED(uint8_t count, unsigned int durationMs) {
    for (uint8_t i = 0; i < count; i++) {
        digitalWrite(STATUS_LED_PIN, HIGH);
        delay(durationMs);
        digitalWrite(STATUS_LED_PIN, LOW);
        if (i < count - 1) {
            delay(durationMs);
        }
    }
}
