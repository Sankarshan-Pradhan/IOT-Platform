package mqtt

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type mockMQTTMessage struct {
	topic   string
	payload []byte
}

func (m *mockMQTTMessage) Duplicate() bool   { return false }
func (m *mockMQTTMessage) Qos() byte         { return 1 }
func (m *mockMQTTMessage) Retained() bool    { return false }
func (m *mockMQTTMessage) Topic() string     { return m.topic }
func (m *mockMQTTMessage) MessageID() uint16 { return 1 }
func (m *mockMQTTMessage) Payload() []byte   { return m.payload }
func (m *mockMQTTMessage) Ack()              {}

type mockProcessor struct {
	lastTenantID       string
	lastChannelID      string
	lastDeviceID       string
	lastTelemetryTime  time.Time
	lastPayload        []byte
	lastAckDeviceID    string
	lastAckPayload     []byte
	lastStatusTenantID string
	lastStatusDeviceID string
	lastStatus         string
	callCount          int
	ackCount           int
	statusCount        int
}

func (m *mockProcessor) ProcessTelemetry(tenantID, channelID, deviceID string, telemetryTime time.Time, payloadData []byte) error {
	m.lastTenantID = tenantID
	m.lastChannelID = channelID
	m.lastDeviceID = deviceID
	m.lastTelemetryTime = telemetryTime
	m.lastPayload = payloadData
	m.callCount++
	return nil
}

func (m *mockProcessor) ProcessCommandAck(deviceID string, payloadData []byte) error {
	m.lastAckDeviceID = deviceID
	m.lastAckPayload = payloadData
	m.ackCount++
	return nil
}

func (m *mockProcessor) ProcessDeviceStatus(tenantID, deviceID, status string) error {
	m.lastStatusTenantID = tenantID
	m.lastStatusDeviceID = deviceID
	m.lastStatus = status
	m.statusCount++
	return nil
}

func TestMQTTMessageParsing_StandardTopic(t *testing.T) {
	proc := &mockProcessor{}
	svc := &MQTTService{processor: proc}

	rawPayload := []byte(`{"temperature_c": 23.4, "humidity_pct": 52.1, "time": "2026-11-04T05:30:00Z"}`)
	msg := &mockMQTTMessage{
		topic:   "devices/esp32-dht22-node1/telemetry",
		payload: rawPayload,
	}

	svc.handleMessage(nil, msg)

	if proc.callCount != 1 {
		t.Fatalf("expected 1 call to ProcessTelemetry, got %d", proc.callCount)
	}

	if proc.lastDeviceID != "esp32-dht22-node1" {
		t.Errorf("expected device ID 'esp32-dht22-node1', got '%s'", proc.lastDeviceID)
	}

	expectedTime, _ := time.Parse(time.RFC3339, "2026-11-04T05:30:00Z")
	if !proc.lastTelemetryTime.Equal(expectedTime) {
		t.Errorf("expected parsed time %v, got %v", expectedTime, proc.lastTelemetryTime)
	}
}

func TestMQTTMessageParsing_TenantAndChannelTopic(t *testing.T) {
	proc := &mockProcessor{}
	svc := &MQTTService{processor: proc}

	rawPayload := []byte(`{"temperature_c": 21.0}`)
	msg := &mockMQTTMessage{
		topic:   "tenants/org-tenant-uuid/channels/chan-cleanroom/devices/esp32-cr-01/telemetry",
		payload: rawPayload,
	}

	svc.handleMessage(nil, msg)

	if proc.callCount != 1 {
		t.Fatalf("expected 1 call to ProcessTelemetry, got %d", proc.callCount)
	}

	if proc.lastTenantID != "org-tenant-uuid" {
		t.Errorf("expected tenant 'org-tenant-uuid', got '%s'", proc.lastTenantID)
	}

	if proc.lastChannelID != "chan-cleanroom" {
		t.Errorf("expected channel 'chan-cleanroom', got '%s'", proc.lastChannelID)
	}

	if proc.lastDeviceID != "esp32-cr-01" {
		t.Errorf("expected device 'esp32-cr-01', got '%s'", proc.lastDeviceID)
	}
}

func TestMQTTMessageParsing_GenericTopicWithEmbeddedDeviceID(t *testing.T) {
	proc := &mockProcessor{}
	svc := &MQTTService{processor: proc}

	rawPayload := []byte(`{"device_id": "esp32-generic-99", "tenant_id": "tenant-custom", "temperature_c": 19.5}`)
	msg := &mockMQTTMessage{
		topic:   "iot/telemetry",
		payload: rawPayload,
	}

	svc.handleMessage(nil, msg)

	if proc.callCount != 1 {
		t.Fatalf("expected 1 call, got %d", proc.callCount)
	}

	if proc.lastDeviceID != "esp32-generic-99" {
		t.Errorf("expected device ID 'esp32-generic-99', got '%s'", proc.lastDeviceID)
	}

	if proc.lastTenantID != "tenant-custom" {
		t.Errorf("expected tenant ID 'tenant-custom', got '%s'", proc.lastTenantID)
	}
}

func TestMQTTMessageParsing_WrappedPayload(t *testing.T) {
	proc := &mockProcessor{}
	svc := &MQTTService{processor: proc}

	rawPayload := []byte(`{
		"device_id": "esp32-wrapped-01",
		"payload": {
			"temperature_c": 26.5,
			"humidity_pct": 45.0
		}
	}`)
	msg := &mockMQTTMessage{
		topic:   "devices/esp32-wrapped-01/telemetry",
		payload: rawPayload,
	}

	svc.handleMessage(nil, msg)

	var extracted map[string]interface{}
	if err := json.Unmarshal(proc.lastPayload, &extracted); err != nil {
		t.Fatalf("failed to unmarshal extracted payload: %v", err)
	}

	if extracted["temperature_c"].(float64) != 26.5 {
		t.Errorf("expected temperature 26.5, got %v", extracted["temperature_c"])
	}
}

func TestMQTTCommandAck(t *testing.T) {
	proc := &mockProcessor{}
	svc := &MQTTService{processor: proc}

	rawAck := []byte(`{"command_id":"cmd-101","status":"ACKNOWLEDGED","result":"Relay energized"}`)
	msg := &mockMQTTMessage{
		topic:   "devices/esp32-dht22-node1/command_ack",
		payload: rawAck,
	}

	svc.handleMessage(nil, msg)

	if proc.ackCount != 1 {
		t.Fatalf("expected 1 call to ProcessCommandAck, got %d", proc.ackCount)
	}

	if proc.lastAckDeviceID != "esp32-dht22-node1" {
		t.Errorf("expected device ID 'esp32-dht22-node1', got '%s'", proc.lastAckDeviceID)
	}
}

func TestMQTTDeviceStatus_LWT(t *testing.T) {
	proc := &mockProcessor{}
	svc := &MQTTService{processor: proc}

	msg := &mockMQTTMessage{
		topic:   "devices/esp32-sensor-99/status",
		payload: []byte("offline"),
	}

	svc.handleMessage(nil, msg)

	if proc.statusCount != 1 {
		t.Fatalf("expected 1 call to ProcessDeviceStatus, got %d", proc.statusCount)
	}

	if proc.lastStatusDeviceID != "esp32-sensor-99" {
		t.Errorf("expected device ID 'esp32-sensor-99', got '%s'", proc.lastStatusDeviceID)
	}

	if proc.lastStatus != "offline" {
		t.Errorf("expected status 'offline', got '%s'", proc.lastStatus)
	}
}

func TestMQTTDeviceStatus_JSON(t *testing.T) {
	proc := &mockProcessor{}
	svc := &MQTTService{processor: proc}

	msg := &mockMQTTMessage{
		topic:   "tenants/t-corp-01/devices/esp32-sensor-42/status",
		payload: []byte(`{"status":"online"}`),
	}

	svc.handleMessage(nil, msg)

	if proc.statusCount != 1 {
		t.Fatalf("expected 1 call to ProcessDeviceStatus, got %d", proc.statusCount)
	}

	if proc.lastStatusTenantID != "t-corp-01" {
		t.Errorf("expected tenant ID 't-corp-01', got '%s'", proc.lastStatusTenantID)
	}

	if proc.lastStatusDeviceID != "esp32-sensor-42" {
		t.Errorf("expected device ID 'esp32-sensor-42', got '%s'", proc.lastStatusDeviceID)
	}

	if proc.lastStatus != "online" {
		t.Errorf("expected status 'online', got '%s'", proc.lastStatus)
	}
}

type mockAuthAckProcessor struct {
	mockProcessor
	lastAuthToken      string
	lastAckTenantID    string
	authTelemetryCalls int
	tenantAckCalls     int
}

func (m *mockAuthAckProcessor) ProcessTelemetryWithToken(tenantID, channelID, deviceID, authToken string, telemetryTime time.Time, payloadData []byte) error {
	m.lastAuthToken = authToken
	m.authTelemetryCalls++
	return m.ProcessTelemetry(tenantID, channelID, deviceID, telemetryTime, payloadData)
}

func (m *mockAuthAckProcessor) ProcessCommandAckForTenant(tenantID, deviceID string, payloadData []byte) error {
	m.lastAckTenantID = tenantID
	m.tenantAckCalls++
	return m.ProcessCommandAck(deviceID, payloadData)
}

func TestBuildDynSecProvisionAndRevokePayloads(t *testing.T) {
	provBytes, err := BuildDynSecProvisionPayload("t-111", "esp32-01", "dev_tok_secret123")
	if err != nil {
		t.Fatalf("BuildDynSecProvisionPayload failed: %v", err)
	}
	provStr := string(provBytes)
	if !strings.Contains(provStr, `"username":"t-111:esp32-01"`) {
		t.Errorf("expected tenant-scoped username in dynsec payload, got %s", provStr)
	}
	if !strings.Contains(provStr, `"topic":"tenants/t-111/devices/esp32-01/telemetry"`) {
		t.Errorf("expected tenant-scoped telemetry ACL in dynsec payload, got %s", provStr)
	}
	if !strings.Contains(provStr, `"topic":"tenants/t-111/devices/esp32-01/commands"`) {
		t.Errorf("expected tenant-scoped commands ACL in dynsec payload, got %s", provStr)
	}
	if !strings.Contains(provStr, `"command":"setClientPassword"`) {
		t.Errorf("expected setClientPassword for idempotent rotation in dynsec payload, got %s", provStr)
	}

	revBytes, err := BuildDynSecRevokePayload("t-111", "esp32-01")
	if err != nil {
		t.Fatalf("BuildDynSecRevokePayload failed: %v", err)
	}
	revStr := string(revBytes)
	if !strings.Contains(revStr, `"command":"deleteClient"`) || !strings.Contains(revStr, `"command":"deleteRole"`) {
		t.Errorf("expected deleteClient and deleteRole in revoke payload, got %s", revStr)
	}

	mtlsBytes, err := BuildDynSecMTLSProvisionPayload("t-111", "esp32-mtls-01")
	if err != nil {
		t.Fatalf("BuildDynSecMTLSProvisionPayload failed: %v", err)
	}
	mtlsStr := string(mtlsBytes)
	if !strings.Contains(mtlsStr, `"username":"t-111:esp32-mtls-01"`) {
		t.Errorf("expected mTLS username in dynsec payload, got %s", mtlsStr)
	}
	if strings.Contains(mtlsStr, `"password"`) {
		t.Errorf("expected passwordless client in mTLS dynsec payload, got %s", mtlsStr)
	}
	if !strings.Contains(mtlsStr, `"command":"modifyRole"`) || !strings.Contains(mtlsStr, `"command":"enableClient"`) {
		t.Errorf("expected modifyRole and enableClient in mTLS dynsec payload, got %s", mtlsStr)
	}

	disBytes, err := BuildDynSecDisablePayload("t-111", "esp32-mtls-01")
	if err != nil || !strings.Contains(string(disBytes), `"command":"disableClient"`) {
		t.Errorf("expected disableClient in disable payload, got %s (err=%v)", string(disBytes), err)
	}
}

func TestMQTTAuthenticatedIngestionAndTenantAck(t *testing.T) {
	proc := &mockAuthAckProcessor{}
	svc := &MQTTService{processor: proc}

	// 1. Telemetry carrying auth_token should invoke ProcessTelemetryWithToken and strip token from stored payload
	rawPayload := []byte(`{"auth_token":"dev_tok_abc","temperature_c":22.5,"humidity_pct":48.0}`)
	svc.handleMessage(nil, &mockMQTTMessage{
		topic:   "tenants/t-corp-01/devices/esp32-01/telemetry",
		payload: rawPayload,
	})

	if proc.authTelemetryCalls != 1 {
		t.Fatalf("expected 1 ProcessTelemetryWithToken call, got %d", proc.authTelemetryCalls)
	}
	if proc.lastAuthToken != "dev_tok_abc" {
		t.Errorf("expected auth_token 'dev_tok_abc', got %q", proc.lastAuthToken)
	}
	if strings.Contains(string(proc.lastPayload), "dev_tok_abc") {
		t.Errorf("expected auth_token to be stripped from stored sensor payload, got %s", string(proc.lastPayload))
	}

	// 2. Tenant-scoped command ACK should invoke ProcessCommandAckForTenant
	svc.handleMessage(nil, &mockMQTTMessage{
		topic:   "tenants/t-corp-01/devices/esp32-01/command_ack",
		payload: []byte(`{"command_id":"cmd-1","status":"ACKNOWLEDGED"}`),
	})
	if proc.tenantAckCalls != 1 {
		t.Fatalf("expected 1 ProcessCommandAckForTenant call, got %d", proc.tenantAckCalls)
	}
	if proc.lastAckTenantID != "t-corp-01" || proc.lastAckDeviceID != "esp32-01" {
		t.Errorf("unexpected tenant/device on ACK: tenant=%q device=%q", proc.lastAckTenantID, proc.lastAckDeviceID)
	}
}

func TestLoadMQTTTLSConfigAndSchemeDetection(t *testing.T) {
	if !isTLSBrokerURL("ssl://mosquitto:8883") || !isTLSBrokerURL("mqtts://broker.example.com:8883") {
		t.Fatalf("expected ssl:// and mqtts:// URLs to be detected as TLS")
	}
	if isTLSBrokerURL("tcp://mosquitto:1883") {
		t.Fatalf("did not expect tcp:// URL to be detected as TLS")
	}

	// Generate a temporary self-signed CA certificate PEM for testing
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("failed to generate test ECDSA key: %v", err)
	}
	tmpl := x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "iot-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("failed to create test CA cert: %v", err)
	}
	caPath := filepath.Join(t.TempDir(), "ca.crt")
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(caPath, caPEM, 0600); err != nil {
		t.Fatalf("failed to write test CA file: %v", err)
	}

	tlsCfg, err := LoadMQTTTLSConfig(caPath, "", "", "mqtt.iot.example.com", false)
	if err != nil {
		t.Fatalf("expected valid CA PEM to load cleanly, got error: %v", err)
	}
	if tlsCfg == nil || tlsCfg.RootCAs == nil {
		t.Fatalf("expected non-nil TLS config and RootCAs pool")
	}
	if tlsCfg.ServerName != "mqtt.iot.example.com" {
		t.Errorf("expected ServerName mqtt.iot.example.com, got %q", tlsCfg.ServerName)
	}

	if _, err := LoadMQTTTLSConfig(filepath.Join(t.TempDir(), "missing.crt"), "", "", "", false); err == nil {
		t.Fatalf("expected missing CA file to return an error")
	}
	if _, err := LoadMQTTTLSConfig("", "/tmp/client.crt", "", "", false); err == nil {
		t.Fatalf("expected mismatched client cert without key to return an error")
	}
}
