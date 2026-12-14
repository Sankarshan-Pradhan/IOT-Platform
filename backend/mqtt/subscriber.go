package mqtt

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"
)

// IngestionProcessor interface allows MQTT service to ingest data and command acknowledgments
// into either memory cache or TimescaleDB without coupling to the database.
type IngestionProcessor interface {
	ProcessTelemetry(tenantID, channelID, deviceID string, telemetryTime time.Time, payloadData []byte) error
	ProcessCommandAck(deviceID string, payloadData []byte) error
	ProcessDeviceStatus(tenantID, deviceID, status string) error
}

// AuthenticatedIngestionProcessor optionally validates per-device auth tokens carried on MQTT payloads.
type AuthenticatedIngestionProcessor interface {
	ProcessTelemetryWithToken(tenantID, channelID, deviceID, authToken string, telemetryTime time.Time, payloadData []byte) error
}

// TenantCommandAckProcessor optionally handles tenant-scoped command acknowledgments.
type TenantCommandAckProcessor interface {
	ProcessCommandAckForTenant(tenantID, deviceID string, payloadData []byte) error
}

type MQTTService struct {
	client        paho.Client
	processor     IngestionProcessor
	dynsecEnabled bool
	onConnect     func()
}

// LoadMQTTTLSConfig constructs a TLS 1.2+ configuration for MQTTS broker connections.
// Supports a custom CA bundle (for self-signed/private CAs), optional client certificates (mTLS), and ServerName override.
func LoadMQTTTLSConfig(caFile, certFile, keyFile, serverName string, insecureSkipVerify bool) (*tls.Config, error) {
	tlsCfg := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: insecureSkipVerify,
	}
	if s := strings.TrimSpace(serverName); s != "" {
		tlsCfg.ServerName = s
	}

	caPath := strings.TrimSpace(caFile)
	if caPath != "" {
		caPEM, err := os.ReadFile(caPath)
		if err != nil {
			return nil, fmt.Errorf("failed to read MQTT CA certificate %q: %w", caPath, err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, fmt.Errorf("failed to parse PEM certificates from MQTT CA file %q", caPath)
		}
		tlsCfg.RootCAs = pool
	}

	cPath := strings.TrimSpace(certFile)
	kPath := strings.TrimSpace(keyFile)
	if cPath != "" || kPath != "" {
		if cPath == "" || kPath == "" {
			return nil, fmt.Errorf("both MQTT client cert and key files must be specified")
		}
		cert, err := tls.LoadX509KeyPair(cPath, kPath)
		if err != nil {
			return nil, fmt.Errorf("failed to load MQTT client certificate/key: %w", err)
		}
		tlsCfg.Certificates = []tls.Certificate{cert}
	}

	return tlsCfg, nil
}

func isTLSBrokerURL(brokerURL string) bool {
	lower := strings.ToLower(strings.TrimSpace(brokerURL))
	return strings.HasPrefix(lower, "ssl://") ||
		strings.HasPrefix(lower, "tls://") ||
		strings.HasPrefix(lower, "mqtts://") ||
		strings.HasPrefix(lower, "wss://")
}

func NewMQTTService(brokerURL, clientID string, processor IngestionProcessor) *MQTTService {
	return NewMQTTServiceWithAuth(brokerURL, clientID, "", "", false, processor)
}

func NewMQTTServiceWithAuth(brokerURL, clientID, username, password string, dynsecEnabled bool, processor IngestionProcessor) *MQTTService {
	return NewMQTTServiceWithTLS(brokerURL, clientID, username, password, dynsecEnabled, nil, processor)
}

func NewMQTTServiceWithTLS(brokerURL, clientID, username, password string, dynsecEnabled bool, tlsCfg *tls.Config, processor IngestionProcessor) *MQTTService {
	svc := &MQTTService{
		processor:     processor,
		dynsecEnabled: dynsecEnabled,
	}

	opts := paho.NewClientOptions()
	opts.AddBroker(brokerURL)
	opts.SetClientID(clientID)
	if strings.TrimSpace(username) != "" {
		opts.SetUsername(strings.TrimSpace(username))
		opts.SetPassword(password)
	}
	if tlsCfg != nil {
		opts.SetTLSConfig(tlsCfg)
	} else if isTLSBrokerURL(brokerURL) {
		opts.SetTLSConfig(&tls.Config{MinVersion: tls.VersionTLS12})
	}
	opts.SetAutoReconnect(true)
	opts.SetKeepAlive(60 * time.Second)
	opts.SetPingTimeout(10 * time.Second)
	opts.SetCleanSession(true)

	opts.OnConnect = func(c paho.Client) {
		log.Printf("[MQTT] Connected to broker: %s", brokerURL)
		svc.subscribe()
		if svc.onConnect != nil {
			go svc.onConnect()
		}
	}

	opts.OnConnectionLost = func(c paho.Client, err error) {
		log.Printf("[MQTT] Connection lost: %v. Reconnecting...", err)
	}

	svc.client = paho.NewClient(opts)
	return svc
}

// SetOnConnectCallback registers a hook invoked asynchronously whenever the MQTT client connects/reconnects.
func (s *MQTTService) SetOnConnectCallback(cb func()) {
	s.onConnect = cb
}

func (s *MQTTService) IsConnected() bool {
	return s.client != nil && s.client.IsConnected()
}

func (s *MQTTService) Start() error {
	if s.client == nil {
		return fmt.Errorf("mqtt client not initialized")
	}
	if s.client.IsConnected() {
		return nil
	}
	if token := s.client.Connect(); token.Wait() && token.Error() != nil {
		return token.Error()
	}
	return nil
}

func (s *MQTTService) Stop() {
	if s.client != nil && s.client.IsConnected() {
		s.client.Disconnect(250)
		log.Println("[MQTT] Disconnected from broker.")
	}
}

// PublishCommand sends a downlink command to the specific device on devices/{id}/commands
func (s *MQTTService) PublishCommand(deviceID string, cmdPayload []byte) error {
	if s.client == nil || !s.client.IsConnected() {
		return nil // Non-fatal if broker is not connected in resilient standalone mode
	}
	topic := "devices/" + deviceID + "/commands"
	token := s.client.Publish(topic, 1, false, cmdPayload)
	token.Wait()
	return token.Error()
}

// PublishCommandForTenant sends a downlink command strictly on the tenant-scoped command topic when tenantID is present.
func (s *MQTTService) PublishCommandForTenant(tenantID, deviceID string, cmdPayload []byte) error {
	if s.client == nil || !s.client.IsConnected() {
		return nil // Non-fatal if broker is not connected in resilient standalone mode
	}
	if tenantID != "" {
		tenantTopic := "tenants/" + tenantID + "/devices/" + deviceID + "/commands"
		t1 := s.client.Publish(tenantTopic, 1, false, cmdPayload)
		t1.Wait()
		return t1.Error()
	}
	legacyTopic := "devices/" + deviceID + "/commands"
	t2 := s.client.Publish(legacyTopic, 1, false, cmdPayload)
	t2.Wait()
	return t2.Error()
}

// MQTTDeviceUsername returns the deterministic per-tenant MQTT username for a device.
func MQTTDeviceUsername(tenantID, deviceID string) string {
	if tenantID == "" {
		tenantID = "a0000000-0000-0000-0000-000000000001"
	}
	return tenantID + ":" + deviceID
}

// MQTTDeviceRole returns the deterministic Mosquitto Dynamic Security role name for a device.
func MQTTDeviceRole(tenantID, deviceID string) string {
	if tenantID == "" {
		tenantID = "a0000000-0000-0000-0000-000000000001"
	}
	return "devrole-" + tenantID + "-" + deviceID
}

func buildDeviceRoleACLs(prefix string) []map[string]interface{} {
	return []map[string]interface{}{
		{"acltype": "publishClientSend", "topic": prefix + "/telemetry", "allow": true},
		{"acltype": "publishClientSend", "topic": prefix + "/status", "allow": true},
		{"acltype": "publishClientSend", "topic": prefix + "/command_ack", "allow": true},
		{"acltype": "subscribeLiteral", "topic": prefix + "/commands", "allow": true},
		{"acltype": "unsubscribeLiteral", "topic": prefix + "/commands", "allow": true},
		{"acltype": "publishClientReceive", "topic": prefix + "/commands", "allow": true},
	}
}

// BuildDynSecProvisionPayload constructs the Mosquitto Dynamic Security JSON batch creating/updating
// the device client credentials and strict per-tenant/per-device topic ACLs.
func BuildDynSecProvisionPayload(tenantID, deviceID, authToken string) ([]byte, error) {
	if tenantID == "" {
		tenantID = "a0000000-0000-0000-0000-000000000001"
	}
	username := MQTTDeviceUsername(tenantID, deviceID)
	roleName := MQTTDeviceRole(tenantID, deviceID)
	prefix := fmt.Sprintf("tenants/%s/devices/%s", tenantID, deviceID)
	acls := buildDeviceRoleACLs(prefix)

	payload := map[string]interface{}{
		"commands": []map[string]interface{}{
			{
				"command":  "createRole",
				"rolename": roleName,
				"acls":     acls,
			},
			{
				"command":  "modifyRole",
				"rolename": roleName,
				"acls":     acls,
			},
			{
				"command":  "createClient",
				"username": username,
				"password": authToken,
				"roles": []map[string]interface{}{
					{"rolename": roleName, "priority": 1},
				},
			},
			{
				"command":  "setClientPassword",
				"username": username,
				"password": authToken,
			},
			{
				"command":  "addClientRole",
				"username": username,
				"rolename": roleName,
				"priority": 1,
			},
			{
				"command":  "enableClient",
				"username": username,
			},
		},
	}
	return json.Marshal(payload)
}

// BuildDynSecMTLSProvisionPayload constructs the Mosquitto Dynamic Security batch for certificate-authenticated (mTLS)
// devices using use_identity_as_username=true (no static password is registered for the client).
func BuildDynSecMTLSProvisionPayload(tenantID, deviceID string) ([]byte, error) {
	if tenantID == "" {
		tenantID = "a0000000-0000-0000-0000-000000000001"
	}
	username := MQTTDeviceUsername(tenantID, deviceID)
	roleName := MQTTDeviceRole(tenantID, deviceID)
	prefix := fmt.Sprintf("tenants/%s/devices/%s", tenantID, deviceID)
	acls := buildDeviceRoleACLs(prefix)

	payload := map[string]interface{}{
		"commands": []map[string]interface{}{
			{
				"command":  "createRole",
				"rolename": roleName,
				"acls":     acls,
			},
			{
				"command":  "modifyRole",
				"rolename": roleName,
				"acls":     acls,
			},
			{
				"command":  "createClient",
				"username": username,
				"roles": []map[string]interface{}{
					{"rolename": roleName, "priority": 1},
				},
			},
			{
				"command":  "addClientRole",
				"username": username,
				"rolename": roleName,
				"priority": 1,
			},
			{
				"command":  "enableClient",
				"username": username,
			},
		},
	}
	return json.Marshal(payload)
}

// BuildDynSecDisablePayload constructs the Mosquitto Dynamic Security command to suspend a device without deleting its record.
func BuildDynSecDisablePayload(tenantID, deviceID string) ([]byte, error) {
	username := MQTTDeviceUsername(tenantID, deviceID)
	return json.Marshal(map[string]interface{}{
		"commands": []map[string]interface{}{
			{"command": "disableClient", "username": username},
		},
	})
}

// BuildDynSecEnablePayload constructs the Mosquitto Dynamic Security command to restore a suspended device.
func BuildDynSecEnablePayload(tenantID, deviceID string) ([]byte, error) {
	username := MQTTDeviceUsername(tenantID, deviceID)
	return json.Marshal(map[string]interface{}{
		"commands": []map[string]interface{}{
			{"command": "enableClient", "username": username},
		},
	})
}

// BuildDynSecRevokePayload constructs the Mosquitto Dynamic Security JSON batch to delete a device's client & role.
func BuildDynSecRevokePayload(tenantID, deviceID string) ([]byte, error) {
	username := MQTTDeviceUsername(tenantID, deviceID)
	roleName := MQTTDeviceRole(tenantID, deviceID)
	payload := map[string]interface{}{
		"commands": []map[string]interface{}{
			{"command": "deleteClient", "username": username},
			{"command": "deleteRole", "rolename": roleName},
		},
	}
	return json.Marshal(payload)
}

func (s *MQTTService) publishDynSec(payload []byte) error {
	if !s.dynsecEnabled {
		return nil
	}
	if s.client == nil || !s.client.IsConnected() {
		return fmt.Errorf("mqtt broker not connected for dynamic security sync")
	}
	tok := s.client.Publish("$CONTROL/dynamic-security/v1", 1, false, payload)
	tok.Wait()
	return tok.Error()
}

// SyncDeviceCredentials pushes per-device MQTT credentials and topic ACLs to Mosquitto Dynamic Security.
func (s *MQTTService) SyncDeviceCredentials(tenantID, deviceID, authToken string) error {
	if !s.dynsecEnabled || authToken == "" {
		return nil
	}
	payload, err := BuildDynSecProvisionPayload(tenantID, deviceID, authToken)
	if err != nil {
		return err
	}
	return s.publishDynSec(payload)
}

// SyncDeviceMTLSClient pushes a passwordless mTLS client identity (<tenant_id>:<device_id>) and topic ACLs to DynSec.
func (s *MQTTService) SyncDeviceMTLSClient(tenantID, deviceID string) error {
	if !s.dynsecEnabled {
		return nil
	}
	payload, err := BuildDynSecMTLSProvisionPayload(tenantID, deviceID)
	if err != nil {
		return err
	}
	return s.publishDynSec(payload)
}

// DisableDeviceCredentials suspends a device's MQTT client in DynSec without deleting historical data.
func (s *MQTTService) DisableDeviceCredentials(tenantID, deviceID string) error {
	if !s.dynsecEnabled {
		return nil
	}
	payload, err := BuildDynSecDisablePayload(tenantID, deviceID)
	if err != nil {
		return err
	}
	return s.publishDynSec(payload)
}

// EnableDeviceCredentials re-enables a suspended device's MQTT client in DynSec.
func (s *MQTTService) EnableDeviceCredentials(tenantID, deviceID string) error {
	if !s.dynsecEnabled {
		return nil
	}
	payload, err := BuildDynSecEnablePayload(tenantID, deviceID)
	if err != nil {
		return err
	}
	return s.publishDynSec(payload)
}

// RevokeDeviceCredentials removes a device's MQTT client & ACL role from Mosquitto Dynamic Security.
func (s *MQTTService) RevokeDeviceCredentials(tenantID, deviceID string) error {
	if !s.dynsecEnabled {
		return nil
	}
	payload, err := BuildDynSecRevokePayload(tenantID, deviceID)
	if err != nil {
		return err
	}
	return s.publishDynSec(payload)
}

func (s *MQTTService) subscribe() {
	topics := map[string]byte{
		"devices/+/telemetry":                      1,
		"tenants/+/devices/+/telemetry":            1,
		"channels/+/telemetry":                     1,
		"tenants/+/channels/+/devices/+/telemetry": 1,
		"iot/telemetry":                            1,
		"devices/+/command_ack":                    1,
		"tenants/+/devices/+/command_ack":          1,
		"devices/+/status":                         1,
		"tenants/+/devices/+/status":               1,
	}
	if s.dynsecEnabled {
		topics["$CONTROL/dynamic-security/v1/response"] = 1
	}

	for topic, qos := range topics {
		if token := s.client.Subscribe(topic, qos, s.handleMessage); token.Wait() && token.Error() != nil {
			log.Printf("[MQTT] Failed to subscribe to topic %s: %v", topic, token.Error())
		} else {
			log.Printf("[MQTT] Subscribed to topic: %s", topic)
		}
	}
}

func (s *MQTTService) handleMessage(client paho.Client, msg paho.Message) {
	topic := msg.Topic()
	payload := msg.Payload()

	if strings.HasPrefix(topic, "$CONTROL/") {
		var resp struct {
			Responses []struct {
				Command string `json:"command"`
				Error   string `json:"error"`
			} `json:"responses"`
		}
		if err := json.Unmarshal(payload, &resp); err == nil {
			for _, r := range resp.Responses {
				if r.Error != "" && !strings.Contains(strings.ToLower(r.Error), "already exists") {
					log.Printf("[MQTT DYNSEC] %s error: %s", r.Command, r.Error)
				}
			}
		}
		return
	}

	// Handle device online / offline status (LWT and status heartbeats)
	if strings.HasSuffix(topic, "/status") {
		parts := strings.Split(topic, "/")
		var devID, tID string
		if len(parts) >= 2 && parts[0] == "devices" {
			devID = parts[1]
		} else if len(parts) >= 4 && parts[0] == "tenants" {
			tID = parts[1]
			devID = parts[3]
		}
		statusStr := strings.TrimSpace(string(payload))
		if strings.HasPrefix(statusStr, "{") {
			var statusObj struct {
				Status string `json:"status"`
			}
			if err := json.Unmarshal(payload, &statusObj); err == nil && statusObj.Status != "" {
				statusStr = statusObj.Status
			}
		}
		statusStr = strings.ToLower(statusStr)
		if statusStr != "online" && statusStr != "offline" {
			statusStr = "offline"
		}
		if s.processor != nil && devID != "" {
			_ = s.processor.ProcessDeviceStatus(tID, devID, statusStr)
		}
		log.Printf("[MQTT] Ingested device status for %s: %s", devID, statusStr)
		return
	}

	// Handle command acknowledgments from hardware devices
	if strings.HasSuffix(topic, "/command_ack") {
		parts := strings.Split(topic, "/")
		var devID, tID string
		if len(parts) >= 2 && parts[0] == "devices" {
			devID = parts[1]
		} else if len(parts) >= 4 && parts[0] == "tenants" {
			tID = parts[1]
			devID = parts[3]
		}
		if s.processor != nil {
			if tenantAckProc, ok := s.processor.(TenantCommandAckProcessor); ok && tID != "" {
				_ = tenantAckProc.ProcessCommandAckForTenant(tID, devID, payload)
			} else {
				_ = s.processor.ProcessCommandAck(devID, payload)
			}
		}
		log.Printf("[MQTT] Ingested command acknowledgment from device: %s", devID)
		return
	}

	var tenantID string
	var channelID string
	var deviceID string

	parts := strings.Split(topic, "/")
	if len(parts) == 3 && parts[0] == "devices" && parts[2] == "telemetry" {
		deviceID = parts[1]
	} else if len(parts) == 5 && parts[0] == "tenants" && parts[2] == "devices" && parts[4] == "telemetry" {
		tenantID = parts[1]
		deviceID = parts[3]
	} else if len(parts) == 3 && parts[0] == "channels" && parts[2] == "telemetry" {
		channelID = parts[1]
	} else if len(parts) == 7 && parts[0] == "tenants" && parts[2] == "channels" && parts[4] == "devices" && parts[6] == "telemetry" {
		tenantID = parts[1]
		channelID = parts[3]
		deviceID = parts[5]
	}

	var rawObj map[string]interface{}
	if err := json.Unmarshal(payload, &rawObj); err != nil {
		log.Printf("[MQTT] Warning: Non-JSON payload received on topic %s: %s", topic, string(payload))
		return
	}

	// Read deviceID from payload if not in topic
	if deviceID == "" {
		if d, ok := rawObj["device_id"].(string); ok && d != "" {
			deviceID = d
		} else if d, ok := rawObj["id"].(string); ok && d != "" {
			deviceID = d
		}
	}

	if deviceID == "" {
		log.Printf("[MQTT] Warning: Missing device_id in topic %s and payload", topic)
		return
	}

	if tenantID == "" {
		if t, ok := rawObj["tenant_id"].(string); ok && t != "" {
			tenantID = t
		}
	}

	if channelID == "" {
		if c, ok := rawObj["channel_id"].(string); ok && c != "" {
			channelID = c
		}
	}

	// Parse timestamp if present
	telemetryTime := time.Now().UTC()
	for _, timeField := range []string{"time", "timestamp", "ts"} {
		if tVal, exists := rawObj[timeField]; exists {
			switch val := tVal.(type) {
			case string:
				if parsed, err := time.Parse(time.RFC3339, val); err == nil {
					telemetryTime = parsed
				}
			case float64:
				if val > 1e12 {
					telemetryTime = time.UnixMilli(int64(val)).UTC()
				} else {
					telemetryTime = time.Unix(int64(val), 0).UTC()
				}
			}
			break
		}
	}

	var authToken string
	if tok, ok := rawObj["auth_token"].(string); ok && tok != "" {
		authToken = strings.TrimSpace(tok)
	} else if tok, ok := rawObj["token"].(string); ok && tok != "" {
		authToken = strings.TrimSpace(tok)
	}

	// Determine sensor payload (strip credential fields so tokens are not stored in telemetry history)
	var sensorPayload []byte
	if wrapped, ok := rawObj["payload"]; ok {
		sensorPayload, _ = json.Marshal(wrapped)
	} else if data, ok := rawObj["data"]; ok {
		sensorPayload, _ = json.Marshal(data)
	} else if authToken != "" {
		delete(rawObj, "auth_token")
		delete(rawObj, "token")
		sensorPayload, _ = json.Marshal(rawObj)
	} else {
		sensorPayload = payload
	}

	// Process telemetry via decoupled ingestion processor
	if s.processor != nil {
		var err error
		if authProc, ok := s.processor.(AuthenticatedIngestionProcessor); ok {
			err = authProc.ProcessTelemetryWithToken(tenantID, channelID, deviceID, authToken, telemetryTime, sensorPayload)
		} else {
			err = s.processor.ProcessTelemetry(tenantID, channelID, deviceID, telemetryTime, sensorPayload)
		}
		if err != nil {
			log.Printf("[MQTT] Error processing telemetry for %s: %v", deviceID, err)
			return
		}
	}

	log.Printf("[MQTT] Ingested telemetry for device: %s (time: %s)", deviceID, telemetryTime.Format(time.RFC3339))
}
