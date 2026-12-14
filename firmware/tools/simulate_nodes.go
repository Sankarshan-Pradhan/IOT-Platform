package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	cryptoRand "crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"flag"
	"fmt"
	"log"
	"math/rand"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"
)

type TelemetryPayload struct {
	DeviceID     string  `json:"device_id"`
	TenantID     string  `json:"tenant_id"`
	AuthToken    string  `json:"auth_token,omitempty"`
	TemperatureC float64 `json:"temperature_c"`
	HumidityPct  float64 `json:"humidity_pct"`
	Seq          uint64  `json:"seq"`
	UptimeS      int64   `json:"uptime_s"`
	WifiRSSI     int     `json:"wifi_rssi"`
}

type simNode struct {
	DeviceID   string
	TenantID   string
	AuthMode   string
	AuthToken  string
	CertPEM    string
	KeyPEM     string
	CACertPEM  string
	CertSerial string
}

func generateECDSACSR(deviceID string) (csrPEM string, keyPEM string, err error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), cryptoRand.Reader)
	if err != nil {
		return "", "", err
	}
	csrDER, err := x509.CreateCertificateRequest(cryptoRand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: deviceID},
	}, priv)
	if err != nil {
		return "", "", err
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return "", "", err
	}
	csrBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER})
	keyBytes := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	return string(csrBytes), string(keyBytes), nil
}

func claimSimNode(backendURL, claimToken, deviceID string, useMTLS bool, httpClient *http.Client) (*simNode, error) {
	reqPayload := map[string]string{
		"claim_token":      claimToken,
		"device_id":        deviceID,
		"hardware_id":      "sim-" + deviceID,
		"device_type":      "ESP32 + DHT22",
		"firmware_version": "v1.0.0",
	}

	var privKeyPEM string
	if useMTLS {
		csrPEM, kPEM, err := generateECDSACSR(deviceID)
		if err != nil {
			return nil, fmt.Errorf("failed generating ECDSA CSR: %w", err)
		}
		privKeyPEM = kPEM
		reqPayload["csr_pem"] = csrPEM
	}

	reqBody, _ := json.Marshal(reqPayload)
	url := strings.TrimRight(backendURL, "/") + "/api/v1/devices/claim"
	resp, err := httpClient.Post(url, "application/json", bytes.NewBuffer(reqBody))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var result struct {
		AuthMode   string `json:"auth_mode"`
		TenantID   string `json:"tenant_id"`
		DeviceID   string `json:"device_id"`
		AuthToken  string `json:"auth_token"`
		CertPEM    string `json:"certificate_pem"`
		CACertPEM  string `json:"ca_certificate_pem"`
		CertSerial string `json:"cert_serial"`
		Error      string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, result.Error)
	}
	return &simNode{
		DeviceID:   result.DeviceID,
		TenantID:   result.TenantID,
		AuthMode:   result.AuthMode,
		AuthToken:  result.AuthToken,
		CertPEM:    result.CertPEM,
		KeyPEM:     privKeyPEM,
		CACertPEM:  result.CACertPEM,
		CertSerial: result.CertSerial,
	}, nil
}

func main() {
	broker := flag.String("broker", "tcp://localhost:1883", "MQTT Broker URL (use ssl://host:8883 for mTLS)")
	backendURL := flag.String("backend", "http://localhost:8080", "Backend API URL for zero-touch claiming")
	claimToken := flag.String("claim-token", "", "Provisioning claim token (prov_...) for automatic onboarding")
	useMTLS := flag.Bool("mtls", false, "Use AWS-style ECDSA CSR + X.509 mTLS certificate provisioning")
	caFile := flag.String("ca-file", "", "Optional CA certificate file for HTTPS/MQTTS TLS verification")
	tlsInsecure := flag.Bool("insecure", false, "Skip TLS server certificate verification (local dev only)")
	authToken := flag.String("token", "", "Pre-registered device auth_token (when not using -claim-token)")
	mqttUser := flag.String("mqtt-user", "", "Optional override MQTT username (defaults to <tenant_id>:<device_id> when token is set)")
	mqttPass := flag.String("mqtt-pass", "", "Optional override MQTT password (defaults to device auth_token)")
	numNodes := flag.Int("nodes", 2, "Number of ESP32 nodes to simulate")
	interval := flag.Duration("interval", 5*time.Second, "Publish interval (default 5s)")
	tenantID := flag.String("tenant", "a0000000-0000-0000-0000-000000000001", "Tenant UUID")
	flag.Parse()

	httpTLS := &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: *tlsInsecure}
	if *caFile != "" {
		if pemBytes, err := os.ReadFile(*caFile); err == nil {
			pool := x509.NewCertPool()
			if pool.AppendCertsFromPEM(pemBytes) {
				httpTLS.RootCAs = pool
			}
		}
	}
	httpClient := &http.Client{
		Timeout:   15 * time.Second,
		Transport: &http.Transport{TLSClientConfig: httpTLS},
	}

	nodes := make([]simNode, *numNodes)
	for i := 0; i < *numNodes; i++ {
		devID := fmt.Sprintf("esp32-dht22-%02d", i+1)
		if *claimToken != "" {
			claimed, err := claimSimNode(*backendURL, *claimToken, devID, *useMTLS, httpClient)
			if err != nil {
				log.Fatalf("Failed claiming node %s via %s: %v", devID, *backendURL, err)
			}
			nodes[i] = *claimed
			if claimed.AuthMode == "mtls" {
				log.Printf("[CLAIM-mTLS] Provisioned %s in tenant %s (cert serial: %s)", claimed.DeviceID, claimed.TenantID, claimed.CertSerial)
			} else {
				tokPreview := claimed.AuthToken
				if len(tokPreview) > 12 {
					tokPreview = tokPreview[:12]
				}
				log.Printf("[CLAIM] Provisioned %s in tenant %s (token: %s...)", claimed.DeviceID, claimed.TenantID, tokPreview)
			}
		} else {
			nodes[i] = simNode{
				DeviceID:  devID,
				TenantID:  *tenantID,
				AuthMode:  "token",
				AuthToken: *authToken,
			}
		}
	}

	log.Println("==================================================")
	log.Printf("Starting Simulated ESP32 + DHT22 Nodes: %d node(s)\n", *numNodes)
	log.Printf("Broker: %s | Interval: %v | mTLS: %v\n", *broker, *interval, *useMTLS)
	log.Println("==================================================")

	clients := make([]paho.Client, len(nodes))
	for i, n := range nodes {
		opts := paho.NewClientOptions()
		opts.AddBroker(*broker)
		opts.SetClientID(fmt.Sprintf("sim-%s-%s-%d", n.TenantID, n.DeviceID, time.Now().UnixNano()%10000))
		opts.SetAutoReconnect(true)

		if n.AuthMode == "mtls" && n.CertPEM != "" && n.KeyPEM != "" {
			cert, err := tls.X509KeyPair([]byte(n.CertPEM), []byte(n.KeyPEM))
			if err != nil {
				log.Fatalf("Failed loading mTLS cert/key for %s: %v", n.DeviceID, err)
			}
			pool := x509.NewCertPool()
			if *caFile != "" {
				if pemBytes, rErr := os.ReadFile(*caFile); rErr == nil {
					pool.AppendCertsFromPEM(pemBytes)
				}
			} else if n.CACertPEM != "" {
				pool.AppendCertsFromPEM([]byte(n.CACertPEM))
			}
			opts.SetTLSConfig(&tls.Config{
				MinVersion:         tls.VersionTLS12,
				Certificates:       []tls.Certificate{cert},
				RootCAs:            pool,
				InsecureSkipVerify: *tlsInsecure,
			})
		} else if *mqttUser != "" {
			opts.SetUsername(*mqttUser)
			opts.SetPassword(*mqttPass)
		} else if n.AuthToken != "" {
			opts.SetUsername(n.TenantID + ":" + n.DeviceID)
			opts.SetPassword(n.AuthToken)
		}

		statusTopic := fmt.Sprintf("tenants/%s/devices/%s/status", n.TenantID, n.DeviceID)
		opts.SetWill(statusTopic, `{"status":"offline"}`, 1, true)

		client := paho.NewClient(opts)
		if token := client.Connect(); token.Wait() && token.Error() != nil {
			log.Fatalf("Failed to connect node %s to MQTT broker: %v", n.DeviceID, token.Error())
		}
		clients[i] = client
		defer client.Disconnect(250)

		nodeCopy := n
		cmdTopic := fmt.Sprintf("tenants/%s/devices/%s/commands", nodeCopy.TenantID, nodeCopy.DeviceID)
		client.Subscribe(cmdTopic, 1, func(c paho.Client, m paho.Message) {
			topic := m.Topic()
			payload := m.Payload()

			var cmd struct {
				CommandID string                 `json:"command_id"`
				DeviceID  string                 `json:"device_id"`
				Action    string                 `json:"action"`
				Payload   map[string]interface{} `json:"payload"`
			}
			if err := json.Unmarshal(payload, &cmd); err == nil {
				log.Printf("[DOWNLINK COMMAND] %s -> Action: %s, Payload: %v", topic, cmd.Action, cmd.Payload)

				result := fmt.Sprintf("Simulated action '%s' executed successfully", cmd.Action)
				if cmd.Action == "set_relay" {
					result = fmt.Sprintf("Relay switched to state=%v", cmd.Payload["state"])
				} else if cmd.Action == "toggle_led" {
					result = fmt.Sprintf("Status LED switched to state=%v", cmd.Payload["state"])
				} else if cmd.Action == "set_interval" {
					result = fmt.Sprintf("Telemetry interval adjusted to %v ms", cmd.Payload["interval_ms"])
				} else if cmd.Action == "reboot" {
					result = "Simulated ESP32 rebooted and reconnected"
				} else if cmd.Action == "ota_update" {
					result = fmt.Sprintf("Simulated node successfully flashed OTA firmware %v from %v and rebooted", cmd.Payload["version"], cmd.Payload["url"])
				}

				ackTopic := fmt.Sprintf("tenants/%s/devices/%s/command_ack", nodeCopy.TenantID, nodeCopy.DeviceID)
				ackPayload, _ := json.Marshal(map[string]interface{}{
					"command_id": cmd.CommandID,
					"device_id":  nodeCopy.DeviceID,
					"status":     "ACKNOWLEDGED",
					"result":     result,
				})
				c.Publish(ackTopic, 1, false, ackPayload)
				log.Printf("[COMMAND ACK] Published ACK to %s", ackTopic)
			}
		})
		log.Printf("[MQTT] Node %s connected & subscribed to %s", n.DeviceID, cmdTopic)
	}

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)

	ticker := time.NewTicker(*interval)
	defer ticker.Stop()

	seqCounters := make([]uint64, *numNodes)
	startTimes := make([]time.Time, *numNodes)
	for i := 0; i < *numNodes; i++ {
		startTimes[i] = time.Now()
	}

	baseTemp := []float64{23.5, 26.2}
	baseHum := []float64{52.0, 58.5}

	publishAll := func() {
		for i, n := range nodes {
			topic := fmt.Sprintf("tenants/%s/devices/%s/telemetry", n.TenantID, n.DeviceID)

			seqCounters[i]++
			tempDrift := (rand.Float64() - 0.5) * 0.8
			humDrift := (rand.Float64() - 0.5) * 1.5

			temp := float64(int((baseTemp[i%2]+tempDrift)*10)) / 10.0
			hum := float64(int((baseHum[i%2]+humDrift)*10)) / 10.0
			rssi := -55 - rand.Intn(15)

			payload := TelemetryPayload{
				DeviceID:     n.DeviceID,
				TenantID:     n.TenantID,
				TemperatureC: temp,
				HumidityPct:  hum,
				Seq:          seqCounters[i],
				UptimeS:      int64(time.Since(startTimes[i]).Seconds()),
				WifiRSSI:     rssi,
			}
			if n.AuthMode != "mtls" && n.AuthToken != "" {
				payload.AuthToken = n.AuthToken
			}

			data, _ := json.Marshal(payload)
			token := clients[i].Publish(topic, 1, false, data)
			token.Wait()

			log.Printf("[PUB] %s -> (%.1f °C, %.1f %%)", topic, temp, hum)
		}
	}

	publishAll()

	for i, n := range nodes {
		statusTopic := fmt.Sprintf("tenants/%s/devices/%s/status", n.TenantID, n.DeviceID)
		clients[i].Publish(statusTopic, 1, true, []byte(`{"status":"online"}`)).Wait()
		log.Printf("[STATUS] Published online status to %s", statusTopic)
	}

	for {
		select {
		case <-ticker.C:
			publishAll()
		case <-sigChan:
			log.Println("\nStopping ESP32 simulation, marking devices offline...")
			for i, n := range nodes {
				statusTopic := fmt.Sprintf("tenants/%s/devices/%s/status", n.TenantID, n.DeviceID)
				clients[i].Publish(statusTopic, 1, true, []byte(`{"status":"offline"}`)).Wait()
				log.Printf("[STATUS] Published offline status to %s", statusTopic)
			}
			return
		}
	}
}
