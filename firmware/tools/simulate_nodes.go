package main

import (
	"bytes"
	"encoding/json"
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
	DeviceID  string
	TenantID  string
	AuthToken string
}

func claimSimNode(backendURL, claimToken, deviceID string) (*simNode, error) {
	reqBody, _ := json.Marshal(map[string]string{
		"claim_token":      claimToken,
		"device_id":        deviceID,
		"hardware_id":      "sim-" + deviceID,
		"device_type":      "ESP32 + DHT22",
		"firmware_version": "v1.0.0",
	})
	url := strings.TrimRight(backendURL, "/") + "/api/v1/devices/claim"
	resp, err := http.Post(url, "application/json", bytes.NewBuffer(reqBody))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var result struct {
		TenantID  string `json:"tenant_id"`
		DeviceID  string `json:"device_id"`
		AuthToken string `json:"auth_token"`
		Error     string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, result.Error)
	}
	return &simNode{
		DeviceID:  result.DeviceID,
		TenantID:  result.TenantID,
		AuthToken: result.AuthToken,
	}, nil
}

func main() {
	broker := flag.String("broker", "tcp://localhost:1883", "MQTT Broker URL")
	backendURL := flag.String("backend", "http://localhost:8080", "Backend API URL for zero-touch claiming")
	claimToken := flag.String("claim-token", "", "Provisioning claim token (prov_...) for automatic onboarding")
	authToken := flag.String("token", "", "Pre-registered device auth_token (when not using -claim-token)")
	mqttUser := flag.String("mqtt-user", "", "Optional override MQTT username (defaults to <tenant_id>:<device_id> when token is set)")
	mqttPass := flag.String("mqtt-pass", "", "Optional override MQTT password (defaults to device auth_token)")
	numNodes := flag.Int("nodes", 2, "Number of ESP32 nodes to simulate")
	interval := flag.Duration("interval", 5*time.Second, "Publish interval (default 5s)")
	tenantID := flag.String("tenant", "a0000000-0000-0000-0000-000000000001", "Tenant UUID")
	flag.Parse()

	nodes := make([]simNode, *numNodes)
	for i := 0; i < *numNodes; i++ {
		devID := fmt.Sprintf("esp32-dht22-%02d", i+1)
		if *claimToken != "" {
			claimed, err := claimSimNode(*backendURL, *claimToken, devID)
			if err != nil {
				log.Fatalf("Failed claiming node %s via %s: %v", devID, *backendURL, err)
			}
			nodes[i] = *claimed
			tokPreview := claimed.AuthToken
			if len(tokPreview) > 12 {
				tokPreview = tokPreview[:12]
			}
			log.Printf("[CLAIM] Provisioned %s in tenant %s (token: %s...)", claimed.DeviceID, claimed.TenantID, tokPreview)
		} else {
			nodes[i] = simNode{
				DeviceID:  devID,
				TenantID:  *tenantID,
				AuthToken: *authToken,
			}
		}
	}

	log.Println("==================================================")
	log.Printf("Starting Simulated ESP32 + DHT22 Nodes: %d node(s)\n", *numNodes)
	log.Printf("Broker: %s | Interval: %v\n", *broker, *interval)
	log.Println("==================================================")

	clients := make([]paho.Client, len(nodes))
	for i, n := range nodes {
		opts := paho.NewClientOptions()
		opts.AddBroker(*broker)
		opts.SetClientID(fmt.Sprintf("sim-%s-%s-%d", n.TenantID, n.DeviceID, time.Now().UnixNano()%10000))
		opts.SetAutoReconnect(true)
		if *mqttUser != "" {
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

	// Channel for graceful termination
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)

	ticker := time.NewTicker(*interval)
	defer ticker.Stop()

	seqCounters := make([]uint64, *numNodes)
	startTimes := make([]time.Time, *numNodes)
	for i := 0; i < *numNodes; i++ {
		startTimes[i] = time.Now()
	}

	// Base temperatures & humidities for variety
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
				AuthToken:    n.AuthToken,
				TemperatureC: temp,
				HumidityPct:  hum,
				Seq:          seqCounters[i],
				UptimeS:      int64(time.Since(startTimes[i]).Seconds()),
				WifiRSSI:     rssi,
			}

			data, _ := json.Marshal(payload)
			token := clients[i].Publish(topic, 1, false, data)
			token.Wait()

			log.Printf("[PUB] %s -> (%.1f °C, %.1f %%)", topic, temp, hum)
		}
	}

	// First immediate publish
	publishAll()

	// Broadcast initial online status for simulated devices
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
