package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"iot-backend/backend/models"
	"iot-backend/backend/redis"
)

func TestGetTenants(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")

	// Unauthenticated request should fail with 401
	unauthReq := httptest.NewRequest("GET", "/api/v1/tenants", nil)
	unauthRec := httptest.NewRecorder()
	api.GetTenants(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected status 401 for unauthenticated GetTenants, got %d", unauthRec.Code)
	}

	req := httptest.NewRequest("GET", "/api/v1/tenants", nil)
	req.Header.Set("X-API-Key", "test_secret_key")
	rec := httptest.NewRecorder()

	api.GetTenants(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", rec.Code)
	}

	var res map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("failed to parse JSON response: %v", err)
	}

	count, ok := res["count"].(float64)
	if !ok || count < 1 {
		t.Fatalf("expected at least 1 default tenant, got %v", count)
	}
}

func TestCreateTenant(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")

	payload := map[string]string{
		"name":        "Test Aerospace Org",
		"description": "Satellite and ground station telemetry workspace",
	}
	body, _ := json.Marshal(payload)

	req := httptest.NewRequest("POST", "/api/v1/tenants", bytes.NewBuffer(body))
	req.Header.Set("X-API-Key", "test_secret_key")
	rec := httptest.NewRecorder()

	api.CreateTenant(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected status 201, got %d: %s", rec.Code, rec.Body.String())
	}

	var res map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("failed to parse response: %v", err)
	}

	tenant, ok := res["tenant"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected 'tenant' object in response")
	}

	if tenant["name"] != "Test Aerospace Org" {
		t.Errorf("expected tenant name 'Test Aerospace Org', got %v", tenant["name"])
	}

	if tenant["id"] == "" || tenant["slug"] == "" {
		t.Errorf("expected generated id and slug, got id=%v slug=%v", tenant["id"], tenant["slug"])
	}
}

func TestGetAndCreateChannels(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")

	// 1. Get default channels
	getReq := httptest.NewRequest("GET", "/api/v1/channels", nil)
	getReq.Header.Set("X-API-Key", "test_secret_key")
	getRec := httptest.NewRecorder()
	api.GetChannels(getRec, getReq)

	if getRec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", getRec.Code)
	}

	// 2. Create new channel
	chPayload := map[string]string{
		"name":        "Cryogenic Storage Bay",
		"tenant_id":   "a0000000-0000-0000-0000-000000000001",
		"group":       "Storage Systems",
		"description": "Liquid nitrogen tank monitoring",
	}
	chBody, _ := json.Marshal(chPayload)
	createReq := httptest.NewRequest("POST", "/api/v1/channels", bytes.NewBuffer(chBody))
	createReq.Header.Set("X-API-Key", "test_secret_key")
	createRec := httptest.NewRecorder()
	api.CreateChannel(createRec, createReq)

	if createRec.Code != http.StatusCreated {
		t.Fatalf("expected status 201, got %d: %s", createRec.Code, createRec.Body.String())
	}
}

func provisionTestDevice(t *testing.T, api *APIHandler, tenantID, deviceID string) string {
	t.Helper()
	if tenantID == "" {
		tenantID = "a0000000-0000-0000-0000-000000000001"
	}
	payload, _ := json.Marshal(map[string]string{
		"device_id": deviceID,
		"tenant_id": tenantID,
		"name":      deviceID,
	})
	req := httptest.NewRequest("POST", "/api/v1/devices", bytes.NewBuffer(payload))
	req.Header.Set("X-API-Key", api.AdminAPIKey)
	rec := httptest.NewRecorder()
	api.CreateDevice(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("failed provisioning test device %s: HTTP %d: %s", deviceID, rec.Code, rec.Body.String())
	}
	var dev map[string]interface{}
	_ = json.Unmarshal(rec.Body.Bytes(), &dev)
	tok, _ := dev["auth_token"].(string)
	if tok == "" {
		t.Fatalf("expected auth_token when provisioning %s", deviceID)
	}
	return tok
}

func TestDeviceTelemetryLifecycle(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")

	// 0. Unprovisioned / unauthenticated telemetry MUST be rejected with 401
	telemetryData := map[string]interface{}{
		"temperature_c": 24.8,
		"humidity_pct":  56.2,
		"seq":           1,
	}
	body, _ := json.Marshal(telemetryData)

	unauthIngest := httptest.NewRequest("POST", "/api/v1/devices/esp32-test-node/telemetry", bytes.NewBuffer(body))
	unauthIngest.SetPathValue("id", "esp32-test-node")
	unauthRec := httptest.NewRecorder()
	api.IngestDeviceTelemetry(unauthRec, unauthIngest)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated telemetry, got %d", unauthRec.Code)
	}

	// 1. Provision device and ingest authenticated telemetry
	devToken := provisionTestDevice(t, api, "", "esp32-test-node")

	ingestReq := httptest.NewRequest("POST", "/api/v1/devices/esp32-test-node/telemetry", bytes.NewBuffer(body))
	ingestReq.SetPathValue("id", "esp32-test-node")
	ingestReq.Header.Set("X-Device-Token", devToken)
	ingestRec := httptest.NewRecorder()

	api.IngestDeviceTelemetry(ingestRec, ingestReq)

	if ingestRec.Code != http.StatusCreated {
		t.Fatalf("expected status 201, got %d: %s", ingestRec.Code, ingestRec.Body.String())
	}

	// 2. Verify device is present in registry
	devReq := httptest.NewRequest("GET", "/api/v1/devices", nil)
	devReq.Header.Set("X-API-Key", "test_secret_key")
	devRec := httptest.NewRecorder()
	api.GetDevices(devRec, devReq)

	if devRec.Code != http.StatusOK {
		t.Fatalf("expected status 200 for GetDevices, got %d", devRec.Code)
	}

	var devRes map[string]interface{}
	_ = json.Unmarshal(devRec.Body.Bytes(), &devRes)
	if devRes["count"].(float64) != 1 {
		t.Errorf("expected 1 device registered, got %v", devRes["count"])
	}

	// 3. Fetch latest telemetry
	latestReq := httptest.NewRequest("GET", "/api/v1/devices/esp32-test-node/telemetry/latest", nil)
	latestReq.SetPathValue("id", "esp32-test-node")
	latestReq.Header.Set("X-API-Key", "test_secret_key")
	latestRec := httptest.NewRecorder()

	api.GetLatestTelemetry(latestRec, latestReq)

	if latestRec.Code != http.StatusOK {
		t.Fatalf("expected status 200 for latest telemetry, got %d", latestRec.Code)
	}

	// 4. Fetch telemetry history
	histReq := httptest.NewRequest("GET", "/api/v1/devices/esp32-test-node/telemetry/history?limit=10&order=ASC", nil)
	histReq.SetPathValue("id", "esp32-test-node")
	histReq.Header.Set("X-API-Key", "test_secret_key")
	histRec := httptest.NewRecorder()

	api.GetTelemetryHistory(histRec, histReq)

	if histRec.Code != http.StatusOK {
		t.Fatalf("expected status 200 for history, got %d", histRec.Code)
	}

	var histRes map[string]interface{}
	_ = json.Unmarshal(histRec.Body.Bytes(), &histRes)
	if histRes["count"].(float64) != 1 {
		t.Errorf("expected 1 record in history, got %v", histRes["count"])
	}
}

func TestAuthMiddleware(t *testing.T) {
	apiKey := "secure_admin_key_123"
	api := NewAPIHandler(nil, apiKey)

	// Provision and ingest a device to test deletion
	devToken := provisionTestDevice(t, api, "", "esp32-auth-test")
	ingestReq := httptest.NewRequest("POST", "/api/v1/devices/esp32-auth-test/telemetry", bytes.NewBuffer([]byte(`{"temp": 20}`)))
	ingestReq.SetPathValue("id", "esp32-auth-test")
	ingestReq.Header.Set("X-Device-Token", devToken)
	api.IngestDeviceTelemetry(httptest.NewRecorder(), ingestReq)

	protectedDelete := api.AuthMiddleware(api.DeleteDevice)

	// 1. Unauthorized request (missing key)
	unauthReq := httptest.NewRequest("DELETE", "/api/v1/devices/esp32-auth-test", nil)
	unauthReq.SetPathValue("id", "esp32-auth-test")
	unauthRec := httptest.NewRecorder()

	protectedDelete(unauthRec, unauthReq)

	if unauthRec.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 Unauthorized for missing key, got %d", unauthRec.Code)
	}

	// 2. Unauthorized request (wrong key)
	wrongKeyReq := httptest.NewRequest("DELETE", "/api/v1/devices/esp32-auth-test", nil)
	wrongKeyReq.SetPathValue("id", "esp32-auth-test")
	wrongKeyReq.Header.Set("X-API-Key", "wrong_key")
	wrongKeyRec := httptest.NewRecorder()

	protectedDelete(wrongKeyRec, wrongKeyReq)

	if wrongKeyRec.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 Unauthorized for wrong key, got %d", wrongKeyRec.Code)
	}

	// 3. Authorized request (correct X-API-Key)
	authReq := httptest.NewRequest("DELETE", "/api/v1/devices/esp32-auth-test", nil)
	authReq.SetPathValue("id", "esp32-auth-test")
	authReq.Header.Set("X-API-Key", apiKey)
	authRec := httptest.NewRecorder()

	protectedDelete(authRec, authReq)

	if authRec.Code != http.StatusOK {
		t.Errorf("expected 200 OK for valid API key, got %d", authRec.Code)
	}

	// 4. Authorized request using Bearer authorization header
	authBearerReq := httptest.NewRequest("POST", "/api/v1/devices/reset", nil)
	authBearerReq.Header.Set("Authorization", "Bearer "+apiKey)
	authBearerRec := httptest.NewRecorder()

	protectedReset := api.AuthMiddleware(api.ResetDevices)
	protectedReset(authBearerRec, authBearerReq)

	if authBearerRec.Code != http.StatusOK {
		t.Errorf("expected 200 OK for valid Bearer token, got %d", authBearerRec.Code)
	}
}

func TestDeleteTenantAndChannel(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")

	// 1. Create and delete tenant
	createTenantReq := httptest.NewRequest("POST", "/api/v1/tenants", bytes.NewBuffer([]byte(`{"name": "Temporary Workspace"}`)))
	createTenantReq.Header.Set("X-API-Key", "test_secret_key")
	createTenantRec := httptest.NewRecorder()
	api.CreateTenant(createTenantRec, createTenantReq)

	var res map[string]interface{}
	_ = json.Unmarshal(createTenantRec.Body.Bytes(), &res)
	tenantObj := res["tenant"].(map[string]interface{})
	tenantID := tenantObj["id"].(string)

	delTenantReq := httptest.NewRequest("DELETE", "/api/v1/tenants/"+tenantID, nil)
	delTenantReq.SetPathValue("id", tenantID)
	delTenantReq.Header.Set("X-API-Key", "test_secret_key")
	delTenantRec := httptest.NewRecorder()
	api.DeleteTenant(delTenantRec, delTenantReq)

	if delTenantRec.Code != http.StatusOK {
		t.Fatalf("expected status 200 for DeleteTenant, got %d", delTenantRec.Code)
	}

	// 2. Create and delete channel
	createChanReq := httptest.NewRequest("POST", "/api/v1/channels", bytes.NewBuffer([]byte(`{"name": "Temporary Channel"}`)))
	createChanReq.Header.Set("X-API-Key", "test_secret_key")
	createChanRec := httptest.NewRecorder()
	api.CreateChannel(createChanRec, createChanReq)

	var chanRes map[string]interface{}
	_ = json.Unmarshal(createChanRec.Body.Bytes(), &chanRes)
	chanObj := chanRes["channel"].(map[string]interface{})
	channelID := chanObj["id"].(string)

	delChanReq := httptest.NewRequest("DELETE", "/api/v1/channels/"+channelID, nil)
	delChanReq.SetPathValue("id", channelID)
	delChanReq.Header.Set("X-API-Key", "test_secret_key")
	delChanRec := httptest.NewRecorder()
	api.DeleteChannel(delChanRec, delChanReq)

	if delChanRec.Code != http.StatusOK {
		t.Fatalf("expected status 200 for DeleteChannel, got %d", delChanRec.Code)
	}
}

func TestJWTAuthentication(t *testing.T) {
	api := NewAPIHandler(nil, "test_admin_key")

	// 1. Valid login
	loginBody, _ := json.Marshal(map[string]string{
		"username": "admin",
		"password": "admin123",
	})
	loginReq := httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewBuffer(loginBody))
	loginRec := httptest.NewRecorder()
	api.Login(loginRec, loginReq)

	if loginRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on valid login, got %d: %s", loginRec.Code, loginRec.Body.String())
	}

	var loginRes map[string]interface{}
	if err := json.Unmarshal(loginRec.Body.Bytes(), &loginRes); err != nil {
		t.Fatalf("failed to parse login response: %v", err)
	}
	token, ok := loginRes["token"].(string)
	if !ok || token == "" {
		t.Fatalf("expected token string in login response")
	}

	// 2. Invalid credentials login
	badLoginBody, _ := json.Marshal(map[string]string{
		"username": "admin",
		"password": "wrongpassword",
	})
	badLoginReq := httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewBuffer(badLoginBody))
	badLoginRec := httptest.NewRecorder()
	api.Login(badLoginRec, badLoginReq)

	if badLoginRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized on bad credentials, got %d", badLoginRec.Code)
	}

	// 3. Test AuthMiddleware with Bearer JWT
	protectedHandler := api.AuthMiddleware(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"message": "access granted"}`))
	})

	validAuthReq := httptest.NewRequest("GET", "/protected", nil)
	validAuthReq.Header.Set("Authorization", "Bearer "+token)
	validAuthRec := httptest.NewRecorder()
	protectedHandler(validAuthRec, validAuthReq)

	if validAuthRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK with valid JWT token, got %d", validAuthRec.Code)
	}

	// 4. Test AuthMiddleware with invalid token
	invalidAuthReq := httptest.NewRequest("GET", "/protected", nil)
	invalidAuthReq.Header.Set("Authorization", "Bearer invalid.token.signature")
	invalidAuthRec := httptest.NewRecorder()
	protectedHandler(invalidAuthRec, invalidAuthReq)

	if invalidAuthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized with invalid JWT, got %d", invalidAuthRec.Code)
	}
}

func TestGuardrailRuleEvaluation(t *testing.T) {
	api := NewAPIHandler(nil, "test_admin_key")

	// 1. Initial state: verify default overheat rule exists (temperature_c > 35.0)
	rulesReq := httptest.NewRequest("GET", "/api/v1/rules", nil)
	rulesReq.Header.Set("X-API-Key", "test_admin_key")
	rulesRec := httptest.NewRecorder()
	api.GetRules(rulesRec, rulesReq)

	if rulesRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for GetRules, got %d", rulesRec.Code)
	}

	// 2. Normal temperature telemetry (25.0°C <= 35.0°C): No alarm should trigger
	provisionTestDevice(t, api, "", "test-node-safe")
	provisionTestDevice(t, api, "", "test-node-hot")
	provisionTestDevice(t, api, "", "test-node-humid")

	normalPayload := []byte(`{"temperature_c": 25.0, "humidity_pct": 50.0}`)
	if err := api.ProcessTelemetry("a0000000-0000-0000-0000-000000000001", "", "test-node-safe", time.Now().UTC(), normalPayload); err != nil {
		t.Fatalf("ProcessTelemetry failed: %v", err)
	}

	alarmsReq := httptest.NewRequest("GET", "/api/v1/alarms?device_id=test-node-safe", nil)
	alarmsReq.Header.Set("X-API-Key", "test_admin_key")
	alarmsRec := httptest.NewRecorder()
	api.GetAlarms(alarmsRec, alarmsReq)

	var safeAlarmsRes map[string]interface{}
	_ = json.Unmarshal(alarmsRec.Body.Bytes(), &safeAlarmsRes)
	if count := safeAlarmsRes["count"].(float64); count != 0 {
		t.Fatalf("expected 0 alarms for safe temperature, got %v", count)
	}

	// 3. Overheat temperature telemetry (38.5°C > 35.0°C): OPEN alarm MUST trigger dynamically!
	overheatPayload := []byte(`{"temperature_c": 38.5, "humidity_pct": 45.0}`)
	if err := api.ProcessTelemetry("a0000000-0000-0000-0000-000000000001", "", "test-node-hot", time.Now().UTC(), overheatPayload); err != nil {
		t.Fatalf("ProcessTelemetry failed: %v", err)
	}

	hotAlarmsReq := httptest.NewRequest("GET", "/api/v1/alarms?device_id=test-node-hot&status=OPEN", nil)
	hotAlarmsReq.Header.Set("X-API-Key", "test_admin_key")
	hotAlarmsRec := httptest.NewRecorder()
	api.GetAlarms(hotAlarmsRec, hotAlarmsReq)

	var hotAlarmsRes map[string]interface{}
	_ = json.Unmarshal(hotAlarmsRec.Body.Bytes(), &hotAlarmsRes)
	if count := hotAlarmsRes["count"].(float64); count != 1 {
		t.Fatalf("expected 1 OPEN alarm for overheat condition, got %v", count)
	}

	alarmsList := hotAlarmsRes["alarms"].([]interface{})
	firstAlarm := alarmsList[0].(map[string]interface{})
	alarmID := firstAlarm["id"].(string)

	if firstAlarm["status"] != "OPEN" {
		t.Errorf("expected alarm status 'OPEN', got %v", firstAlarm["status"])
	}
	if triggerVal := firstAlarm["trigger_value"].(float64); triggerVal != 38.5 {
		t.Errorf("expected trigger value 38.5, got %v", triggerVal)
	}

	// 4. Acknowledge alarm
	ackReq := httptest.NewRequest("POST", "/api/v1/alarms/"+alarmID+"/acknowledge", nil)
	ackReq.SetPathValue("id", alarmID)
	ackReq.Header.Set("X-API-Key", "test_admin_key")
	ackRec := httptest.NewRecorder()
	api.AcknowledgeAlarm(ackRec, ackReq)

	if ackRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for AcknowledgeAlarm, got %d", ackRec.Code)
	}

	// 5. Create a dynamic custom threshold rule (humidity_pct > 80.0)
	customRuleJSON, _ := json.Marshal(map[string]interface{}{
		"name":      "High Humidity Mold Alert",
		"field":     "humidity_pct",
		"operator":  ">",
		"threshold": 80.0,
		"severity":  "WARNING",
	})
	createRuleReq := httptest.NewRequest("POST", "/api/v1/rules", bytes.NewBuffer(customRuleJSON))
	createRuleReq.Header.Set("X-API-Key", "test_admin_key")
	createRuleRec := httptest.NewRecorder()
	api.CreateRule(createRuleRec, createRuleReq)

	if createRuleRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created for CreateRule, got %d: %s", createRuleRec.Code, createRuleRec.Body.String())
	}

	// 6. Ingest humidity exceeding custom rule (86.0% > 80.0%)
	humPayload := []byte(`{"temperature_c": 22.0, "humidity_pct": 86.0}`)
	_ = api.ProcessTelemetry("a0000000-0000-0000-0000-000000000001", "", "test-node-humid", time.Now().UTC(), humPayload)

	humAlarmsReq := httptest.NewRequest("GET", "/api/v1/alarms?device_id=test-node-humid&status=OPEN", nil)
	humAlarmsReq.Header.Set("X-API-Key", "test_admin_key")
	humAlarmsRec := httptest.NewRecorder()
	api.GetAlarms(humAlarmsRec, humAlarmsReq)

	var humAlarmsRes map[string]interface{}
	_ = json.Unmarshal(humAlarmsRec.Body.Bytes(), &humAlarmsRes)
	if count := humAlarmsRes["count"].(float64); count != 1 {
		t.Fatalf("expected 1 OPEN alarm for custom humidity rule, got %v", count)
	}

	// 7. Auto-resolution: Telemetry drops below threshold (humidity_pct = 65.0)
	normalHumPayload := []byte(`{"temperature_c": 22.0, "humidity_pct": 65.0}`)
	_ = api.ProcessTelemetry("a0000000-0000-0000-0000-000000000001", "", "test-node-humid", time.Now().UTC(), normalHumPayload)

	resolvedAlarmsReq := httptest.NewRequest("GET", "/api/v1/alarms?device_id=test-node-humid&status=RESOLVED", nil)
	resolvedAlarmsReq.Header.Set("X-API-Key", "test_admin_key")
	resolvedAlarmsRec := httptest.NewRecorder()
	api.GetAlarms(resolvedAlarmsRec, resolvedAlarmsReq)

	var resHumAlarms map[string]interface{}
	_ = json.Unmarshal(resolvedAlarmsRec.Body.Bytes(), &resHumAlarms)
	if count := resHumAlarms["count"].(float64); count != 1 {
		t.Fatalf("expected alarm to auto-resolve when reading normalized, got %v", count)
	}
}

func TestUserRegistrationAndUserScopedWorkspaces(t *testing.T) {
	api := NewAPIHandler(nil, "test_admin_key")

	// 1. Initiate registration (sends mobile OTP, does not activate account until verified)
	regPayload, _ := json.Marshal(models.RegisterRequest{
		Name:     "Alexander Wright",
		Mobile:   "+1-555-0199",
		Email:    "alex@plant.local",
		Username: "alex_wright",
		Password: "password123",
	})
	regReq := httptest.NewRequest("POST", "/api/v1/auth/register", bytes.NewBuffer(regPayload))
	regRec := httptest.NewRecorder()
	api.Register(regRec, regReq)

	if regRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted on registration OTP challenge, got %d: %s", regRec.Code, regRec.Body.String())
	}

	var otpChallenge models.RegisterOTPChallengeResponse
	if err := json.Unmarshal(regRec.Body.Bytes(), &otpChallenge); err != nil {
		t.Fatalf("failed to parse registration OTP challenge: %v", err)
	}
	if !otpChallenge.OTPRequired || otpChallenge.ChallengeID == "" || len(otpChallenge.DevOTP) != 6 {
		t.Fatalf("unexpected OTP challenge response: %+v", otpChallenge)
	}

	// Unverified user must NOT be able to sign in before verifying mobile OTP
	preVerifyLoginBody, _ := json.Marshal(models.LoginRequest{
		Username: "alex_wright",
		Password: "password123",
	})
	preVerifyReq := httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewBuffer(preVerifyLoginBody))
	preVerifyRec := httptest.NewRecorder()
	api.Login(preVerifyRec, preVerifyReq)
	if preVerifyRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 before OTP verification, got %d", preVerifyRec.Code)
	}

	// 1b. Verify mobile OTP to finalize registration
	verifyPayload, _ := json.Marshal(models.VerifyRegisterOTPRequest{
		ChallengeID: otpChallenge.ChallengeID,
		OTP:         otpChallenge.DevOTP,
	})
	verifyReq := httptest.NewRequest("POST", "/api/v1/auth/register/verify-otp", bytes.NewBuffer(verifyPayload))
	verifyRec := httptest.NewRecorder()
	api.VerifyRegisterOTP(verifyRec, verifyReq)
	if verifyRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created after OTP verification, got %d: %s", verifyRec.Code, verifyRec.Body.String())
	}

	var regRes models.LoginResponse
	if err := json.Unmarshal(verifyRec.Body.Bytes(), &regRes); err != nil {
		t.Fatalf("failed to parse registration response: %v", err)
	}
	if regRes.User.Username != "alex_wright" || regRes.Token == "" || !regRes.User.MobileVerified {
		t.Fatalf("unexpected verified registered user: %+v", regRes.User)
	}
	userToken := regRes.Token

	// 2. Login with email
	emailLoginPayload, _ := json.Marshal(models.LoginRequest{
		Username: "alex@plant.local",
		Password: "password123",
	})
	loginReq := httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewBuffer(emailLoginPayload))
	loginRec := httptest.NewRecorder()
	api.Login(loginRec, loginReq)

	if loginRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on email login, got %d: %s", loginRec.Code, loginRec.Body.String())
	}

	// 3. User initially has 0 workspaces upon registration
	userTenantsReq := httptest.NewRequest("GET", "/api/v1/tenants", nil)
	userTenantsReq.Header.Set("Authorization", "Bearer "+userToken)
	userTenantsRec := httptest.NewRecorder()
	api.GetTenants(userTenantsRec, userTenantsReq)

	var userTenantsRes map[string]interface{}
	_ = json.Unmarshal(userTenantsRec.Body.Bytes(), &userTenantsRes)
	tenantsList := userTenantsRes["tenants"].([]interface{})
	if len(tenantsList) != 0 {
		t.Fatalf("expected regular user to initially have 0 workspaces, got %d", len(tenantsList))
	}

	// 3b. User creates their first workspace via POST /api/v1/tenants
	createWSPayload, _ := json.Marshal(models.Tenant{
		Name: "Alexander Wright's Workspace",
		Slug: "alex-workspace",
	})
	createWSReq := httptest.NewRequest("POST", "/api/v1/tenants", bytes.NewBuffer(createWSPayload))
	createWSReq.Header.Set("Authorization", "Bearer "+userToken)
	createWSRec := httptest.NewRecorder()
	api.CreateTenant(createWSRec, createWSReq)
	if createWSRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created on workspace creation, got %d: %s", createWSRec.Code, createWSRec.Body.String())
	}

	// 3c. User fetches workspaces again: should now see 1 workspace
	userTenantsRec2 := httptest.NewRecorder()
	userTenantsReq2 := httptest.NewRequest("GET", "/api/v1/tenants", nil)
	userTenantsReq2.Header.Set("Authorization", "Bearer "+userToken)
	api.GetTenants(userTenantsRec2, userTenantsReq2)

	var userTenantsRes2 map[string]interface{}
	_ = json.Unmarshal(userTenantsRec2.Body.Bytes(), &userTenantsRes2)
	tenantsList2 := userTenantsRes2["tenants"].([]interface{})
	if len(tenantsList2) != 1 {
		t.Fatalf("expected regular user to now see 1 created workspace, got %d", len(tenantsList2))
	}
	firstWS := tenantsList2[0].(map[string]interface{})
	if firstWS["name"] != "Alexander Wright's Workspace" {
		t.Fatalf("unexpected workspace name: %v", firstWS["name"])
	}

	// 4. Admin logs in and fetches workspaces: should see ALL workspaces (default org + alex's workspace)
	adminLoginPayload, _ := json.Marshal(models.LoginRequest{
		Username: "admin",
		Password: "admin123",
	})
	adminLoginReq := httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewBuffer(adminLoginPayload))
	adminLoginRec := httptest.NewRecorder()
	api.Login(adminLoginRec, adminLoginReq)

	var adminLoginRes models.LoginResponse
	_ = json.Unmarshal(adminLoginRec.Body.Bytes(), &adminLoginRes)
	adminToken := adminLoginRes.Token

	adminTenantsReq := httptest.NewRequest("GET", "/api/v1/tenants", nil)
	adminTenantsReq.Header.Set("Authorization", "Bearer "+adminToken)
	adminTenantsRec := httptest.NewRecorder()
	api.GetTenants(adminTenantsRec, adminTenantsReq)

	var adminTenantsRes map[string]interface{}
	_ = json.Unmarshal(adminTenantsRec.Body.Bytes(), &adminTenantsRes)
	adminList := adminTenantsRes["tenants"].([]interface{})
	if len(adminList) < 2 {
		t.Fatalf("expected admin to see all workspaces (at least 2), got %d", len(adminList))
	}

	// 5. Admin lists all users via GET /api/v1/users
	usersReq := httptest.NewRequest("GET", "/api/v1/users", nil)
	usersReq.Header.Set("Authorization", "Bearer "+adminToken)
	usersRec := httptest.NewRecorder()
	api.GetUsers(usersRec, usersReq)

	if usersRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on GET /api/v1/users, got %d", usersRec.Code)
	}

	var usersRes map[string]interface{}
	_ = json.Unmarshal(usersRec.Body.Bytes(), &usersRes)
	usersCount := usersRes["count"].(float64)
	if usersCount < 2 { // admin + alex_wright
		t.Fatalf("expected at least 2 users in admin users list, got %v", usersCount)
	}

	// 6. Regular user cannot access GET /api/v1/users
	unauthUsersReq := httptest.NewRequest("GET", "/api/v1/users", nil)
	unauthUsersReq.Header.Set("Authorization", "Bearer "+userToken)
	unauthUsersRec := httptest.NewRecorder()
	api.GetUsers(unauthUsersRec, unauthUsersReq)

	if unauthUsersRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for regular user on /api/v1/users, got %d", unauthUsersRec.Code)
	}

	// 7. Regular user cannot DELETE user
	unauthDelReq := httptest.NewRequest("DELETE", "/api/v1/users/"+regRes.User.ID, nil)
	unauthDelReq.SetPathValue("id", regRes.User.ID)
	unauthDelReq.Header.Set("Authorization", "Bearer "+userToken)
	unauthDelRec := httptest.NewRecorder()
	api.AuthMiddleware(api.DeleteUser)(unauthDelRec, unauthDelReq)
	if unauthDelRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for regular user deleting account, got %d", unauthDelRec.Code)
	}

	// 8. Admin cannot delete primary admin
	adminDelSelfReq := httptest.NewRequest("DELETE", "/api/v1/users/usr-admin-system-001", nil)
	adminDelSelfReq.SetPathValue("id", "usr-admin-system-001")
	adminDelSelfReq.Header.Set("Authorization", "Bearer "+adminToken)
	adminDelSelfRec := httptest.NewRecorder()
	api.AuthMiddleware(api.DeleteUser)(adminDelSelfRec, adminDelSelfReq)
	if adminDelSelfRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request deleting admin account, got %d", adminDelSelfRec.Code)
	}

	// 9. Admin successfully deletes user alex_wright
	adminDelReq := httptest.NewRequest("DELETE", "/api/v1/users/"+regRes.User.ID, nil)
	adminDelReq.SetPathValue("id", regRes.User.ID)
	adminDelReq.Header.Set("Authorization", "Bearer "+adminToken)
	adminDelRec := httptest.NewRecorder()
	api.AuthMiddleware(api.DeleteUser)(adminDelRec, adminDelReq)
	if adminDelRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK deleting alex_wright, got %d: %s", adminDelRec.Code, adminDelRec.Body.String())
	}

	// 10. Verify alex_wright is gone from user directory
	usersReq2 := httptest.NewRequest("GET", "/api/v1/users", nil)
	usersReq2.Header.Set("Authorization", "Bearer "+adminToken)
	usersRec2 := httptest.NewRecorder()
	api.GetUsers(usersRec2, usersReq2)

	var usersRes2 map[string]interface{}
	_ = json.Unmarshal(usersRec2.Body.Bytes(), &usersRes2)
	users2 := usersRes2["users"].([]interface{})
	for _, uItem := range users2 {
		uMap := uItem.(map[string]interface{})
		if uMap["id"] == regRes.User.ID {
			t.Fatalf("expected user %s to be deleted, but still found in list", regRes.User.ID)
		}
	}
}

type mockPublisher struct {
	lastTopic   string
	lastPayload []byte
}

func (m *mockPublisher) PublishCommand(deviceID string, payload []byte) error {
	m.lastTopic = "devices/" + deviceID + "/commands"
	m.lastPayload = payload
	return nil
}

func TestDownlinkDeviceCommands(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")
	pub := &mockPublisher{}
	api.SetMQTTPublisher(pub)

	// Provision a device first
	provisionTestDevice(t, api, "", "test-node-downlink")
	_ = api.ProcessTelemetry("a0000000-0000-0000-0000-000000000001", "", "test-node-downlink", time.Now().UTC(), []byte(`{"temperature_c": 22.5}`))

	// 1. Dispatch SendCommand (set_relay)
	cmdBody := []byte(`{"action":"set_relay","payload":{"relay_id":1,"state":true}}`)
	req := httptest.NewRequest("POST", "/api/v1/devices/test-node-downlink/commands", bytes.NewBuffer(cmdBody))
	req.SetPathValue("id", "test-node-downlink")
	req.Header.Set("X-API-Key", api.AdminAPIKey)
	rec := httptest.NewRecorder()

	api.SendCommand(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected status 202 Accepted, got %d: %s", rec.Code, rec.Body.String())
	}

	var res map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}

	cmdMap, ok := res["command"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected command in response")
	}
	cmdID := cmdMap["id"].(string)

	if pub.lastTopic != "devices/test-node-downlink/commands" {
		t.Fatalf("expected MQTT topic 'devices/test-node-downlink/commands', got '%s'", pub.lastTopic)
	}

	// 2. Fetch commands for device
	getReq := httptest.NewRequest("GET", "/api/v1/devices/test-node-downlink/commands", nil)
	getReq.SetPathValue("id", "test-node-downlink")
	getReq.Header.Set("X-API-Key", api.AdminAPIKey)
	getRec := httptest.NewRecorder()
	api.GetDeviceCommands(getRec, getReq)

	if getRec.Code != http.StatusOK {
		t.Fatalf("expected status 200 OK, got %d", getRec.Code)
	}

	// 3. Process Command Acknowledgment from device
	ackPayload := []byte(fmt.Sprintf(`{"command_id":"%s","device_id":"test-node-downlink","status":"ACKNOWLEDGED","result":"Relay 1 energized"}`, cmdID))
	err := api.ProcessCommandAck("test-node-downlink", ackPayload)
	if err != nil {
		t.Fatalf("failed to process command ack: %v", err)
	}

	// 4. Verify command status is updated to ACKNOWLEDGED
	getReq2 := httptest.NewRequest("GET", "/api/v1/devices/test-node-downlink/commands", nil)
	getReq2.SetPathValue("id", "test-node-downlink")
	getReq2.Header.Set("X-API-Key", api.AdminAPIKey)
	getRec2 := httptest.NewRecorder()
	api.GetDeviceCommands(getRec2, getReq2)

	var getRes2 map[string]interface{}
	_ = json.Unmarshal(getRec2.Body.Bytes(), &getRes2)
	cmds := getRes2["commands"].([]interface{})
	if len(cmds) != 1 {
		t.Fatalf("expected 1 command, got %d", len(cmds))
	}
	c0 := cmds[0].(map[string]interface{})
	if c0["status"] != "ACKNOWLEDGED" {
		t.Fatalf("expected status ACKNOWLEDGED, got %v", c0["status"])
	}
	if c0["response"] != "Relay 1 energized" {
		t.Fatalf("expected response 'Relay 1 energized', got %v", c0["response"])
	}
}

func TestNotificationChannels(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")

	// 1. Create notification channel
	chPayload := []byte(`{"name":"Discord Ops Room","type":"discord","target_url":"https://discord.com/api/webhooks/test","severity":"CRITICAL"}`)
	req := httptest.NewRequest("POST", "/api/v1/notifications/channels", bytes.NewBuffer(chPayload))
	req.Header.Set("X-API-Key", api.AdminAPIKey)
	rec := httptest.NewRecorder()
	api.CreateNotificationChannel(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d: %s", rec.Code, rec.Body.String())
	}

	var res map[string]interface{}
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	chMap := res["channel"].(map[string]interface{})
	chID := chMap["id"].(string)

	// 2. List notification channels
	listReq := httptest.NewRequest("GET", "/api/v1/notifications/channels", nil)
	listReq.Header.Set("X-API-Key", api.AdminAPIKey)
	listRec := httptest.NewRecorder()
	api.GetNotificationChannels(listRec, listReq)

	if listRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", listRec.Code)
	}

	// 3. Delete channel
	delReq := httptest.NewRequest("DELETE", "/api/v1/notifications/channels/"+chID, nil)
	delReq.SetPathValue("id", chID)
	delReq.Header.Set("X-API-Key", api.AdminAPIKey)
	delRec := httptest.NewRecorder()
	api.DeleteNotificationChannel(delRec, delReq)

	if delRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", delRec.Code)
	}
}

func TestContinuousAggregatesAndDownsampling(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")
	devID := "node-rollup-test"
	provisionTestDevice(t, api, "", devID)
	baseTime := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)

	// Ingest 6 data points across 3 minutes
	_ = api.ProcessTelemetry("a0000000-0000-0000-0000-000000000001", "", devID, baseTime, []byte(`{"temperature_c": 20.0, "humidity_pct": 50.0, "wifi_rssi": -65}`))
	_ = api.ProcessTelemetry("a0000000-0000-0000-0000-000000000001", "", devID, baseTime.Add(30*time.Second), []byte(`{"temperature_c": 24.0, "humidity_pct": 54.0, "wifi_rssi": -63}`))
	_ = api.ProcessTelemetry("a0000000-0000-0000-0000-000000000001", "", devID, baseTime.Add(65*time.Second), []byte(`{"temperature_c": 30.0, "humidity_pct": 60.0, "wifi_rssi": -70}`))
	_ = api.ProcessTelemetry("a0000000-0000-0000-0000-000000000001", "", devID, baseTime.Add(90*time.Second), []byte(`{"temperature_c": 32.0, "humidity_pct": 62.0, "wifi_rssi": -72}`))
	_ = api.ProcessTelemetry("a0000000-0000-0000-0000-000000000001", "", devID, baseTime.Add(125*time.Second), []byte(`{"temperature_c": 40.0, "humidity_pct": 70.0, "wifi_rssi": -60}`))
	_ = api.ProcessTelemetry("a0000000-0000-0000-0000-000000000001", "", devID, baseTime.Add(150*time.Second), []byte(`{"temperature_c": 42.0, "humidity_pct": 72.0, "wifi_rssi": -58}`))

	// 1. Query raw telemetry
	rawReq := httptest.NewRequest("GET", "/api/v1/devices/"+devID+"/telemetry/history?resolution=raw", nil)
	rawReq.SetPathValue("id", devID)
	rawReq.Header.Set("X-API-Key", "test_secret_key")
	rawRec := httptest.NewRecorder()
	api.GetTelemetryHistory(rawRec, rawReq)
	if rawRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on raw telemetry, got %d", rawRec.Code)
	}
	var rawRes map[string]interface{}
	_ = json.Unmarshal(rawRec.Body.Bytes(), &rawRes)
	if rawRes["count"].(float64) != 6 {
		t.Fatalf("expected 6 raw records, got %v", rawRes["count"])
	}

	// 2. Query 1-minute downsampled continuous aggregate
	downReq := httptest.NewRequest("GET", "/api/v1/devices/"+devID+"/telemetry/history?resolution=1m", nil)
	downReq.SetPathValue("id", devID)
	downReq.Header.Set("X-API-Key", "test_secret_key")
	downRec := httptest.NewRecorder()
	api.GetTelemetryHistory(downRec, downReq)
	if downRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on 1m downsampled telemetry, got %d", downRec.Code)
	}
	var downRes map[string]interface{}
	_ = json.Unmarshal(downRec.Body.Bytes(), &downRes)
	// 3 buckets (minute 0, 1, 2)
	if downRes["count"].(float64) != 3 {
		t.Fatalf("expected 3 rollup buckets for 1m, got %v", downRes["count"])
	}
	history := downRes["history"].([]interface{})
	firstBucket := history[0].(map[string]interface{})
	pMap := firstBucket["payload"].(map[string]interface{})
	if pMap["temperature_c"].(float64) != 22.0 {
		t.Fatalf("expected avg temp 22.0 in first bucket, got %v", pMap["temperature_c"])
	}
	if pMap["temperature_c_min"].(float64) != 20.0 || pMap["temperature_c_max"].(float64) != 24.0 {
		t.Fatalf("expected min=20.0, max=24.0 in first bucket, got min=%v, max=%v", pMap["temperature_c_min"], pMap["temperature_c_max"])
	}
}

func TestTelemetryExport(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")
	devID := "node-export-test"
	provisionTestDevice(t, api, "", devID)
	now := time.Now().UTC()

	_ = api.ProcessTelemetry("a0000000-0000-0000-0000-000000000001", "", devID, now, []byte(`{"temperature_c": 25.5, "humidity_pct": 55.0, "wifi_rssi": -65}`))

	// 1. Export as CSV
	csvReq := httptest.NewRequest("GET", "/api/v1/devices/"+devID+"/telemetry/export?format=csv", nil)
	csvReq.SetPathValue("id", devID)
	csvReq.Header.Set("X-API-Key", "test_secret_key")
	csvRec := httptest.NewRecorder()
	api.ExportTelemetry(csvRec, csvReq)

	if csvRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on CSV export, got %d", csvRec.Code)
	}
	if !strings.Contains(csvRec.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("expected text/csv Content-Type, got %s", csvRec.Header().Get("Content-Type"))
	}
	csvBody := csvRec.Body.String()
	if !strings.Contains(csvBody, "timestamp_iso8601,tenant_id,device_id") || !strings.Contains(csvBody, "25.50") {
		t.Fatalf("expected CSV content with header and data, got:\n%s", csvBody)
	}

	// 2. Export as JSON
	jsonReq := httptest.NewRequest("GET", "/api/v1/devices/"+devID+"/telemetry/export?format=json", nil)
	jsonReq.SetPathValue("id", devID)
	jsonReq.Header.Set("X-API-Key", "test_secret_key")
	jsonRec := httptest.NewRecorder()
	api.ExportTelemetry(jsonRec, jsonReq)

	if jsonRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on JSON export, got %d", jsonRec.Code)
	}
	if !strings.Contains(jsonRec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("expected application/json Content-Type, got %s", jsonRec.Header().Get("Content-Type"))
	}
}

func TestDeviceProvisioningAndOTA(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")
	pub := &mockPublisher{}
	api.SetMQTTPublisher(pub)
	devID := "node-ota-test"
	provisionTestDevice(t, api, "", devID)
	now := time.Now().UTC()

	_ = api.ProcessTelemetry("a0000000-0000-0000-0000-000000000001", "", devID, now, []byte(`{"temperature_c": 21.0}`))

	// 1. Regenerate Device Auth Token
	tokReq := httptest.NewRequest("POST", "/api/v1/devices/"+devID+"/token", nil)
	tokReq.SetPathValue("id", devID)
	tokReq.Header.Set("X-API-Key", api.AdminAPIKey)
	tokRec := httptest.NewRecorder()
	api.RegenerateDeviceToken(tokRec, tokReq)

	if tokRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on RegenerateDeviceToken, got %d", tokRec.Code)
	}
	var tokRes map[string]interface{}
	_ = json.Unmarshal(tokRec.Body.Bytes(), &tokRes)
	tokenStr, ok := tokRes["auth_token"].(string)
	if !ok || !strings.HasPrefix(tokenStr, "tok_node-ota-test_") {
		t.Fatalf("expected generated token with prefix, got %v", tokRes["auth_token"])
	}

	// 2. Trigger Device OTA
	otaPayload := []byte(`{"version":"v1.2.0","filename":"esp32_firmware_v1.2.0.bin"}`)
	otaReq := httptest.NewRequest("POST", "/api/v1/devices/"+devID+"/ota", bytes.NewBuffer(otaPayload))
	otaReq.SetPathValue("id", devID)
	otaReq.Header.Set("X-API-Key", api.AdminAPIKey)
	otaRec := httptest.NewRecorder()
	api.TriggerDeviceOTA(otaRec, otaReq)

	if otaRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on TriggerDeviceOTA, got %d: %s", otaRec.Code, otaRec.Body.String())
	}
	if pub.lastTopic != "devices/node-ota-test/commands" {
		t.Fatalf("expected MQTT publish to devices/node-ota-test/commands, got %s", pub.lastTopic)
	}
	if !strings.Contains(string(pub.lastPayload), "ota_update") || !strings.Contains(string(pub.lastPayload), "v1.2.0") {
		t.Fatalf("expected payload to contain ota_update and v1.2.0, got %s", string(pub.lastPayload))
	}
}

func TestTelemetryRetentionAndPruning(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")
	dev1 := "node-retention-01"
	dev2 := "node-retention-02"
	provisionTestDevice(t, api, "", dev1)
	provisionTestDevice(t, api, "", dev2)

	// 1. Configure Retention Policy with max 5 records
	api.SetTelemetryRetention(5, 30)
	if api.GetMaxTelemetryRecords() != 5 {
		t.Fatalf("expected maxTelemetryRecords=5, got %d", api.GetMaxTelemetryRecords())
	}
	if api.GetPruneIntervalSec() != 30 {
		t.Fatalf("expected pruneIntervalSec=30, got %d", api.GetPruneIntervalSec())
	}

	baseTime := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)

	// 2. Ingest 10 records (5 for dev1, 5 for dev2) with incrementing timestamps
	for i := 1; i <= 5; i++ {
		t1 := baseTime.Add(time.Duration(i*2) * time.Minute)
		payload1 := []byte(fmt.Sprintf(`{"temperature_c": %f}`, float64(20+i)))
		if err := api.ProcessTelemetry("a0000000-0000-0000-0000-000000000001", "", dev1, t1, payload1); err != nil {
			t.Fatalf("failed ingesting for dev1: %v", err)
		}

		t2 := baseTime.Add(time.Duration(i*2+1) * time.Minute)
		payload2 := []byte(fmt.Sprintf(`{"temperature_c": %f}`, float64(30+i)))
		if err := api.ProcessTelemetry("a0000000-0000-0000-0000-000000000001", "", dev2, t2, payload2); err != nil {
			t.Fatalf("failed ingesting for dev2: %v", err)
		}
	}

	// 3. Verify total records is 10 before prune
	statsReq := httptest.NewRequest("GET", "/api/v1/telemetry/stats", nil)
	statsRec := httptest.NewRecorder()
	api.GetTelemetryStats(statsRec, statsReq)
	if statsRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on GetTelemetryStats, got %d", statsRec.Code)
	}
	var statsRes map[string]interface{}
	_ = json.Unmarshal(statsRec.Body.Bytes(), &statsRes)
	if statsRes["total_records"].(float64) != 10 {
		t.Fatalf("expected 10 total records before pruning, got %v", statsRes["total_records"])
	}

	// 4. Run PruneOldTelemetry(5)
	pruned, err := api.PruneOldTelemetry(5)
	if err != nil {
		t.Fatalf("unexpected error pruning telemetry: %v", err)
	}
	if pruned != 5 {
		t.Fatalf("expected 5 pruned records, got %d", pruned)
	}

	// 5. Verify total records is now 5
	statsRec2 := httptest.NewRecorder()
	api.GetTelemetryStats(statsRec2, statsReq)
	_ = json.Unmarshal(statsRec2.Body.Bytes(), &statsRes)
	if statsRes["total_records"].(float64) != 5 {
		t.Fatalf("expected exactly 5 records remaining after pruning, got %v", statsRes["total_records"])
	}

	// 6. Running prune again when count <= max should prune 0 records
	prunedAgain, err := api.PruneOldTelemetry(5)
	if err != nil {
		t.Fatalf("unexpected error on second prune: %v", err)
	}
	if prunedAgain != 0 {
		t.Fatalf("expected 0 pruned records when table <= max, got %d", prunedAgain)
	}

	// 7. Test HTTP prune endpoint: Ingest 3 more records
	for i := 6; i <= 8; i++ {
		tNew := baseTime.Add(time.Duration(i*3) * time.Minute)
		payload := []byte(fmt.Sprintf(`{"temperature_c": %f}`, float64(40+i)))
		_ = api.ProcessTelemetry("a0000000-0000-0000-0000-000000000001", "", dev1, tNew, payload)
	}

	pruneReq := httptest.NewRequest("POST", "/api/v1/telemetry/prune", bytes.NewBuffer([]byte(`{"max_records": 5}`)))
	pruneRec := httptest.NewRecorder()
	api.PruneTelemetryHTTP(pruneRec, pruneReq)
	if pruneRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on PruneTelemetryHTTP, got %d: %s", pruneRec.Code, pruneRec.Body.String())
	}

	var pruneRes map[string]interface{}
	_ = json.Unmarshal(pruneRec.Body.Bytes(), &pruneRes)
	if pruneRes["pruned_records"].(float64) != 3 {
		t.Fatalf("expected 3 pruned records via HTTP endpoint, got %v", pruneRes["pruned_records"])
	}
}

func TestLoginRateLimiting(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")
	api.loginLimiter = newIPRateLimiter(3, 1*time.Minute)

	loginBody := []byte(`{"username":"admin","password":"wrongpassword"}`)

	// First 3 requests should reach handler logic (returns 401 Unauthorized for wrong password)
	for i := 0; i < 3; i++ {
		req := httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewBuffer(loginBody))
		req.RemoteAddr = "192.168.1.100:12345"
		rec := httptest.NewRecorder()
		api.Login(rec, req)

		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("request %d was unexpectedly rate limited", i+1)
		}
	}

	// 4th request must be rate limited with 429 Too Many Requests
	req := httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewBuffer(loginBody))
	req.RemoteAddr = "192.168.1.100:12345"
	rec := httptest.NewRecorder()
	api.Login(rec, req)

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 Too Many Requests on 4th attempt, got %d", rec.Code)
	}

	// Different IP should still be allowed
	reqDiff := httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewBuffer(loginBody))
	reqDiff.RemoteAddr = "192.168.1.101:12345"
	recDiff := httptest.NewRecorder()
	api.Login(recDiff, reqDiff)

	if recDiff.Code == http.StatusTooManyRequests {
		t.Fatalf("different IP should not be rate limited")
	}
}

// TestSecurityFix_JWTPriorityOverAdminKey validates that a regular user's JWT token
// cannot be accidentally or maliciously elevated by passing an X-API-Key header.
func TestSecurityFix_JWTPriorityOverAdminKey(t *testing.T) {
	api := NewAPIHandler(nil, "master_admin_secret_key")

	// 1. Register and verify regular user
	userToken, _ := registerTestOperator(t, api, "bob", "bob@example.com", "password123")

	// 2. Make a request providing BOTH the user's Bearer JWT and the Master Admin API Key
	req := httptest.NewRequest("GET", "/api/v1/auth/me", nil)
	req.Header.Set("Authorization", "Bearer "+userToken)
	req.Header.Set("X-API-Key", "master_admin_secret_key")

	caller := api.getCaller(req)
	if caller == nil {
		t.Fatalf("expected non-nil caller")
	}

	// Must resolve to Bob (user role), NOT System Administrator (admin role)
	if caller.Role != "user" {
		t.Errorf("expected caller role 'user', got %s", caller.Role)
	}
	if caller.Username != "bob" {
		t.Errorf("expected caller username 'bob', got %s", caller.Username)
	}
}

// TestSecurityFix_UnauthenticatedAccessBlocked validates that sensitive endpoints
// return 401 Unauthorized when accessed without valid credentials.
func TestSecurityFix_UnauthenticatedAccessBlocked(t *testing.T) {
	api := NewAPIHandler(nil, "master_admin_secret_key")

	endpoints := []struct {
		name    string
		handler http.HandlerFunc
		method  string
		url     string
	}{
		{"GetDevices", api.GetDevices, "GET", "/api/v1/devices"},
		{"GetTenants", api.GetTenants, "GET", "/api/v1/tenants"},
		{"GetChannels", api.GetChannels, "GET", "/api/v1/channels"},
		{"GetRules", api.GetRules, "GET", "/api/v1/rules"},
		{"GetAlarms", api.GetAlarms, "GET", "/api/v1/alarms"},
		{"GetLatestTelemetry", api.GetLatestTelemetry, "GET", "/api/v1/devices/any-dev/telemetry/latest"},
		{"GetTelemetryHistory", api.GetTelemetryHistory, "GET", "/api/v1/devices/any-dev/telemetry/history"},
		{"ExportTelemetry", api.ExportTelemetry, "GET", "/api/v1/devices/any-dev/telemetry/export"},
	}

	for _, ep := range endpoints {
		t.Run(ep.name, func(t *testing.T) {
			req := httptest.NewRequest(ep.method, ep.url, nil)
			req.SetPathValue("id", "any-dev")
			rec := httptest.NewRecorder()
			ep.handler(rec, req)

			if rec.Code != http.StatusUnauthorized {
				t.Errorf("%s: expected 401 Unauthorized for unauthenticated request, got %d", ep.name, rec.Code)
			}
		})
	}
}

// TestSecurityFix_TenantDeletionGuard validates that regular users cannot delete
// the default organization workspace or workspaces owned by others.
func TestSecurityFix_TenantDeletionGuard(t *testing.T) {
	api := NewAPIHandler(nil, "master_admin_secret_key")

	// 1. Register and verify regular user Alice
	aliceToken, _ := registerTestOperator(t, api, "alice", "alice@example.com", "password123")

	// 2. Alice tries to delete the system Default Organization -> MUST BE 403 FORBIDDEN
	delDefaultReq := httptest.NewRequest("DELETE", "/api/v1/tenants/default-org", nil)
	delDefaultReq.SetPathValue("id", "default-org")
	delDefaultReq.Header.Set("Authorization", "Bearer "+aliceToken)
	delDefaultRec := httptest.NewRecorder()
	api.DeleteTenant(delDefaultRec, delDefaultReq)

	if delDefaultRec.Code != http.StatusForbidden {
		t.Errorf("expected 403 Forbidden when regular user attempts to delete default-org, got %d", delDefaultRec.Code)
	}

	// 3. Alice creates her own workspace
	wsPayload, _ := json.Marshal(models.Tenant{
		Name: "Alice Personal Lab",
		Slug: "alice-lab",
	})
	createReq := httptest.NewRequest("POST", "/api/v1/tenants", bytes.NewBuffer(wsPayload))
	createReq.Header.Set("Authorization", "Bearer "+aliceToken)
	createRec := httptest.NewRecorder()
	api.CreateTenant(createRec, createReq)

	var createRes map[string]interface{}
	_ = json.Unmarshal(createRec.Body.Bytes(), &createRes)
	tenantObj := createRes["tenant"].(map[string]interface{})
	aliceTenantID := tenantObj["id"].(string)

	// 4. Bob registers (with OTP verification) and tries to delete Alice's workspace -> MUST BE 403 FORBIDDEN
	bobToken, _ := registerTestOperator(t, api, "bob_hacker", "bob_hacker@example.com", "password123")

	delOtherReq := httptest.NewRequest("DELETE", "/api/v1/tenants/"+aliceTenantID, nil)
	delOtherReq.SetPathValue("id", aliceTenantID)
	delOtherReq.Header.Set("Authorization", "Bearer "+bobToken)
	delOtherRec := httptest.NewRecorder()
	api.DeleteTenant(delOtherRec, delOtherReq)

	if delOtherRec.Code != http.StatusForbidden {
		t.Errorf("expected 403 Forbidden when user attempts to delete another user's workspace, got %d", delOtherRec.Code)
	}

	// 5. Alice deletes her own workspace -> MUST SUCCEED (200 OK)
	delAliceReq := httptest.NewRequest("DELETE", "/api/v1/tenants/"+aliceTenantID, nil)
	delAliceReq.SetPathValue("id", aliceTenantID)
	delAliceReq.Header.Set("Authorization", "Bearer "+aliceToken)
	delAliceRec := httptest.NewRecorder()
	api.DeleteTenant(delAliceRec, delAliceReq)

	if delAliceRec.Code != http.StatusOK {
		t.Errorf("expected 200 OK when owner deletes their own workspace, got %d", delAliceRec.Code)
	}
}

func TestRedisCacheAndStats(t *testing.T) {
	api := NewAPIHandler(nil, "test_admin_key")
	rc := redis.NewCacheService("localhost:6379", "", 0)
	api.SetRedisCache(rc)

	// Ingest telemetry record
	devID := "node-redis-01"
	tenantID := "a0000000-0000-0000-0000-000000000001"
	provisionTestDevice(t, api, tenantID, devID)
	payload := []byte(`{"temperature_c": 28.5, "humidity_pct": 55.0}`)
	if err := api.ProcessTelemetry(tenantID, "", devID, time.Now().UTC(), payload); err != nil {
		t.Fatalf("failed ingesting telemetry: %v", err)
	}

	// 1. Fetch Latest Telemetry - should hit cache
	req := httptest.NewRequest("GET", "/api/v1/devices/"+devID+"/telemetry/latest", nil)
	req.SetPathValue("id", devID)
	req.Header.Set("X-API-Key", "test_admin_key")
	rec := httptest.NewRecorder()
	api.GetLatestTelemetry(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Cache") != "HIT-REDIS" {
		t.Logf("Notice: Cache header was %s", rec.Header().Get("X-Cache"))
	}

	// 2. Query System Cache Stats
	statsReq := httptest.NewRequest("GET", "/api/v1/system/cache-stats", nil)
	statsRec := httptest.NewRecorder()
	api.GetSystemCacheStats(statsRec, statsReq)
	if statsRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on GetSystemCacheStats, got %d", statsRec.Code)
	}
	var stats map[string]interface{}
	_ = json.Unmarshal(statsRec.Body.Bytes(), &stats)
	if stats["storage_mode"] == nil {
		t.Fatalf("expected storage_mode in cache stats")
	}

	// 3. Flush Cache
	flushReq := httptest.NewRequest("POST", "/api/v1/system/cache-flush", nil)
	flushReq.Header.Set("X-API-Key", "test_admin_key")
	flushRec := httptest.NewRecorder()
	api.FlushSystemCache(flushRec, flushReq)
	if flushRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on FlushSystemCache, got %d", flushRec.Code)
	}
}

func TestFirebaseCloudMessaging(t *testing.T) {
	api := NewAPIHandler(nil, "test_admin_key")

	// 1. FCM Config
	cfgReq := httptest.NewRequest("GET", "/api/v1/notifications/fcm/config", nil)
	cfgRec := httptest.NewRecorder()
	api.GetFCMConfig(cfgRec, cfgReq)
	if cfgRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on GetFCMConfig, got %d", cfgRec.Code)
	}

	// 2. Register FCM Token
	tokPayload, _ := json.Marshal(map[string]interface{}{
		"tenant_id":   "a0000000-0000-0000-0000-000000000001",
		"device_name": "Operator iPhone 15 Pro",
		"fcm_token":   "fcm_sample_device_token_xyz_12345",
		"platform":    "ios",
	})
	regReq := httptest.NewRequest("POST", "/api/v1/notifications/fcm/token", bytes.NewBuffer(tokPayload))
	regReq.Header.Set("X-API-Key", "test_admin_key")
	regRec := httptest.NewRecorder()
	api.RegisterFCMToken(regRec, regReq)

	if regRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created on RegisterFCMToken, got %d: %s", regRec.Code, regRec.Body.String())
	}
	var regRes map[string]interface{}
	_ = json.Unmarshal(regRec.Body.Bytes(), &regRes)
	tokMap := regRes["token"].(map[string]interface{})
	tokID := tokMap["id"].(string)

	// 3. Query FCM Tokens list
	listReq := httptest.NewRequest("GET", "/api/v1/notifications/fcm/tokens", nil)
	listReq.Header.Set("X-API-Key", "test_admin_key")
	listRec := httptest.NewRecorder()
	api.GetFCMTokens(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on GetFCMTokens, got %d", listRec.Code)
	}
	var listRes map[string]interface{}
	_ = json.Unmarshal(listRec.Body.Bytes(), &listRes)
	if listRes["count"].(float64) < 1 {
		t.Fatalf("expected at least 1 registered token, got %v", listRes["count"])
	}

	// 4. Test FCM Push Dispatch
	testPushPayload, _ := json.Marshal(map[string]interface{}{
		"tenant_id":   "a0000000-0000-0000-0000-000000000001",
		"device_name": "esp32-node1",
		"title":       "🚨 CRITICAL HIGH TEMP",
		"body":        "Sensor temperature 42.1°C exceeds safety limit 35.0°C",
	})
	pushReq := httptest.NewRequest("POST", "/api/v1/notifications/fcm/test", bytes.NewBuffer(testPushPayload))
	pushReq.Header.Set("X-API-Key", "test_admin_key")
	pushRec := httptest.NewRecorder()
	api.TestFCMPush(pushRec, pushReq)
	if pushRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on TestFCMPush, got %d: %s", pushRec.Code, pushRec.Body.String())
	}

	// 5. Delete FCM Token
	delReq := httptest.NewRequest("DELETE", "/api/v1/notifications/fcm/token/"+tokID, nil)
	delReq.SetPathValue("id", tokID)
	delReq.Header.Set("X-API-Key", "test_admin_key")
	delRec := httptest.NewRecorder()
	api.DeleteFCMToken(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on DeleteFCMToken, got %d", delRec.Code)
	}
}

func TestMultiTenantSecurityAndBOLAIsolation(t *testing.T) {
	api := NewAPIHandler(nil, "secure_jwt_secret_12345")
	pub := &mockPublisher{}
	api.SetMQTTPublisher(pub)

	now := time.Now().UTC()

	// 1. Setup Tenant Alice and Tenant Bob
	tAlice := models.Tenant{
		ID:        "t-alice-uuid-001",
		Name:      "Alice Lab",
		Slug:      "alice-lab",
		OwnerID:   "usr-alice-001",
		CreatedAt: now,
		UpdatedAt: now,
	}
	tBob := models.Tenant{
		ID:        "t-bob-uuid-002",
		Name:      "Bob Enterprise",
		Slug:      "bob-enterprise",
		OwnerID:   "usr-bob-002",
		CreatedAt: now,
		UpdatedAt: now,
	}
	api.memTenants[tAlice.ID] = tAlice
	api.memTenants[tBob.ID] = tBob

	// Setup Devices
	devAlice := models.Device{
		ID:        "d-uuid-alice-01",
		TenantID:  tAlice.ID,
		DeviceID:  "dev-alice-01",
		Name:      "Alice Sensor",
		Status:    "online",
		CreatedAt: now,
		UpdatedAt: now,
	}
	devBob := models.Device{
		ID:        "d-uuid-bob-01",
		TenantID:  tBob.ID,
		DeviceID:  "dev-bob-01",
		Name:      "Bob Critical Relay",
		Status:    "online",
		CreatedAt: now,
		UpdatedAt: now,
	}
	api.memDevices[deviceKey(devAlice.TenantID, devAlice.DeviceID)] = devAlice
	api.memDevices[deviceKey(devBob.TenantID, devBob.DeviceID)] = devBob

	// Generate JWTs
	uAlice := models.User{ID: "usr-alice-001", Username: "alice", Role: "user"}
	aliceToken, _, _ := api.GenerateJWT(uAlice, tAlice.ID, 2*time.Hour)

	uBob := models.User{ID: "usr-bob-002", Username: "bob", Role: "user"}
	bobToken, _, _ := api.GenerateJWT(uBob, tBob.ID, 2*time.Hour)

	// ---------------------------------------------------------
	// A. BOLA: Alice attempts to SendCommand to Bob's device
	// ---------------------------------------------------------
	cmdPayload := []byte(`{"action":"set_relay","payload":{"state":true}}`)
	cmdReq := httptest.NewRequest("POST", "/api/v1/devices/"+devBob.DeviceID+"/commands", bytes.NewBuffer(cmdPayload))
	cmdReq.SetPathValue("id", devBob.DeviceID)
	cmdReq.Header.Set("Authorization", "Bearer "+aliceToken)
	cmdRec := httptest.NewRecorder()
	api.SendCommand(cmdRec, cmdReq)
	if cmdRec.Code != http.StatusForbidden {
		t.Fatalf("BOLA vulnerability! Expected 403 Forbidden for cross-tenant SendCommand, got %d: %s", cmdRec.Code, cmdRec.Body.String())
	}

	// ---------------------------------------------------------
	// B. BOLA: Alice attempts to Trigger OTA on Bob's device
	// ---------------------------------------------------------
	otaPayload := []byte(`{"version":"v9.9.9","filename":"malicious.bin"}`)
	otaReq := httptest.NewRequest("POST", "/api/v1/devices/"+devBob.DeviceID+"/ota", bytes.NewBuffer(otaPayload))
	otaReq.SetPathValue("id", devBob.DeviceID)
	otaReq.Header.Set("Authorization", "Bearer "+aliceToken)
	otaRec := httptest.NewRecorder()
	api.TriggerDeviceOTA(otaRec, otaReq)
	if otaRec.Code != http.StatusForbidden {
		t.Fatalf("BOLA vulnerability! Expected 403 Forbidden for cross-tenant TriggerDeviceOTA, got %d: %s", otaRec.Code, otaRec.Body.String())
	}

	// ---------------------------------------------------------
	// C. BOLA: Alice attempts to Regenerate Token on Bob's device
	// ---------------------------------------------------------
	tokReq := httptest.NewRequest("POST", "/api/v1/devices/"+devBob.DeviceID+"/token", nil)
	tokReq.SetPathValue("id", devBob.DeviceID)
	tokReq.Header.Set("Authorization", "Bearer "+aliceToken)
	tokRec := httptest.NewRecorder()
	api.RegenerateDeviceToken(tokRec, tokReq)
	if tokRec.Code != http.StatusForbidden {
		t.Fatalf("BOLA vulnerability! Expected 403 Forbidden for cross-tenant RegenerateDeviceToken, got %d: %s", tokRec.Code, tokRec.Body.String())
	}

	// ---------------------------------------------------------
	// D. BOLA: Alice attempts to Delete Bob's device
	// ---------------------------------------------------------
	delDevReq := httptest.NewRequest("DELETE", "/api/v1/devices/"+devBob.DeviceID, nil)
	delDevReq.SetPathValue("id", devBob.DeviceID)
	delDevReq.Header.Set("Authorization", "Bearer "+aliceToken)
	delDevRec := httptest.NewRecorder()
	api.DeleteDevice(delDevRec, delDevReq)
	if delDevRec.Code != http.StatusForbidden {
		t.Fatalf("BOLA vulnerability! Expected 403 Forbidden for cross-tenant DeleteDevice, got %d: %s", delDevRec.Code, delDevRec.Body.String())
	}

	// ---------------------------------------------------------
	// E. Notification Channel Isolation
	// ---------------------------------------------------------
	bobChannelPayload := []byte(fmt.Sprintf(`{"tenant_id":"%s","name":"Bob Slack","type":"slack","target_url":"https://hooks.slack.com/services/SECRET_BOB_TOKEN","severity":"CRITICAL"}`, tBob.ID))
	bobChReq := httptest.NewRequest("POST", "/api/v1/notifications/channels", bytes.NewBuffer(bobChannelPayload))
	bobChReq.Header.Set("Authorization", "Bearer "+bobToken)
	bobChRec := httptest.NewRecorder()
	api.CreateNotificationChannel(bobChRec, bobChReq)
	if bobChRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created for Bob channel, got %d: %s", bobChRec.Code, bobChRec.Body.String())
	}
	var bobChRes map[string]interface{}
	_ = json.Unmarshal(bobChRec.Body.Bytes(), &bobChRes)
	bobChID := bobChRes["channel"].(map[string]interface{})["id"].(string)

	// Alice tries to list Bob's channels by specifying Bob's tenant_id
	probeReq := httptest.NewRequest("GET", "/api/v1/notifications/channels?tenant_id="+tBob.ID, nil)
	probeReq.Header.Set("Authorization", "Bearer "+aliceToken)
	probeRec := httptest.NewRecorder()
	api.GetNotificationChannels(probeRec, probeReq)
	if probeRec.Code != http.StatusForbidden {
		t.Fatalf("Cross-tenant leak! Expected 403 Forbidden when requesting other tenant's channels, got %d", probeRec.Code)
	}

	// Alice tries to delete Bob's channel
	delChReq := httptest.NewRequest("DELETE", "/api/v1/notifications/channels/"+bobChID, nil)
	delChReq.SetPathValue("id", bobChID)
	delChReq.Header.Set("Authorization", "Bearer "+aliceToken)
	delChRec := httptest.NewRecorder()
	api.DeleteNotificationChannel(delChRec, delChReq)
	if delChRec.Code != http.StatusForbidden {
		t.Fatalf("Cross-tenant deletion! Expected 403 Forbidden when deleting other tenant's channel, got %d", delChRec.Code)
	}

	// ---------------------------------------------------------
	// F. Real-time SSE Isolation
	// ---------------------------------------------------------
	broker := NewSSEBroker()
	aliceCh := broker.AddClientWithTenant(tAlice.ID, false)
	bobCh := broker.AddClientWithTenant(tBob.ID, false)

	// Broadcast Bob event
	broker.BroadcastTenant(tBob.ID, "telemetry", map[string]string{"device": "bob-node"})
	select {
	case <-aliceCh:
		t.Fatalf("SSE Leak! Alice received Bob's telemetry event across workspace boundary")
	case <-time.After(50 * time.Millisecond):
		// Expected: Alice did not receive Bob's message
	}

	select {
	case msg := <-bobCh:
		if !strings.Contains(string(msg), "bob-node") {
			t.Fatalf("Bob expected to receive his telemetry event, got %s", string(msg))
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatalf("Bob failed to receive his own telemetry event")
	}

	broker.RemoveClient(aliceCh)
	broker.RemoveClient(bobCh)
}

func TestProvisioningTokenAndDeviceClaimFlow(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")

	// Setup User Alice & Tenant
	tAlice := models.Tenant{
		ID:      "11111111-1111-1111-1111-111111111111",
		Name:    "Alice Lab",
		Slug:    "alice-lab",
		OwnerID: "usr-alice-claim",
	}
	api.memTenants[tAlice.ID] = tAlice
	uAlice := models.User{ID: "usr-alice-claim", Username: "alice", Role: "user"}
	aliceJWT, _, _ := api.GenerateJWT(uAlice, tAlice.ID, 2*time.Hour)

	// 1. Alice generates a single-use claim token
	ptReqBody, _ := json.Marshal(map[string]interface{}{
		"tenant_id":   tAlice.ID,
		"device_type": "ESP32 + DHT22",
		"name_prefix": "Greenhouse Node",
		"max_uses":    1,
		"ttl_minutes": 60,
	})
	ptReq := httptest.NewRequest("POST", "/api/v1/devices/provision-tokens", bytes.NewBuffer(ptReqBody))
	ptReq.Header.Set("Authorization", "Bearer "+aliceJWT)
	ptRec := httptest.NewRecorder()
	api.CreateProvisioningToken(ptRec, ptReq)
	if ptRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created for provisioning token, got %d: %s", ptRec.Code, ptRec.Body.String())
	}

	var ptRes map[string]interface{}
	_ = json.Unmarshal(ptRec.Body.Bytes(), &ptRes)
	rawClaimToken, _ := ptRes["provisioning_token"].(string)
	if !strings.HasPrefix(rawClaimToken, "prov_") {
		t.Fatalf("expected prov_ prefix on claim token, got %q", rawClaimToken)
	}

	// 2. ESP32 claims device using MAC address
	claimBody, _ := json.Marshal(map[string]string{
		"claim_token":      rawClaimToken,
		"hardware_id":      "AA:BB:CC:DD:EE:FF",
		"firmware_version": "v1.2.0",
	})
	claimReq := httptest.NewRequest("POST", "/api/v1/devices/claim", bytes.NewBuffer(claimBody))
	claimRec := httptest.NewRecorder()
	api.ClaimDevice(claimRec, claimReq)
	if claimRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created on ClaimDevice, got %d: %s", claimRec.Code, claimRec.Body.String())
	}

	var claimRes map[string]interface{}
	_ = json.Unmarshal(claimRec.Body.Bytes(), &claimRes)
	claimedDevID, _ := claimRes["device_id"].(string)
	claimedAuthToken, _ := claimRes["auth_token"].(string)
	if claimedDevID != "esp32-aabbccddeeff" {
		t.Fatalf("expected derived device_id 'esp32-aabbccddeeff', got %q", claimedDevID)
	}
	if !strings.HasPrefix(claimedAuthToken, "dev_tok_") {
		t.Fatalf("expected dev_tok_ prefix on claimed auth_token, got %q", claimedAuthToken)
	}

	// 3. Reusing the single-use claim token MUST fail
	claimReq2 := httptest.NewRequest("POST", "/api/v1/devices/claim", bytes.NewBuffer(claimBody))
	claimRec2 := httptest.NewRecorder()
	api.ClaimDevice(claimRec2, claimReq2)
	if claimRec2.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on reused single-use claim token, got %d", claimRec2.Code)
	}

	// 4. Claimed device can ingest telemetry using its issued auth_token
	teleReq := httptest.NewRequest("POST", "/api/v1/devices/"+claimedDevID+"/telemetry", bytes.NewBuffer([]byte(`{"temperature_c": 23.1, "humidity_pct": 51.0}`)))
	teleReq.SetPathValue("id", claimedDevID)
	teleReq.Header.Set("X-Device-Token", claimedAuthToken)
	teleRec := httptest.NewRecorder()
	api.IngestDeviceTelemetry(teleRec, teleReq)
	if teleRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created for claimed device telemetry, got %d: %s", teleRec.Code, teleRec.Body.String())
	}

	// 5. Wrong token MUST fail with 401
	badTeleReq := httptest.NewRequest("POST", "/api/v1/devices/"+claimedDevID+"/telemetry", bytes.NewBuffer([]byte(`{"temperature_c": 99.9}`)))
	badTeleReq.SetPathValue("id", claimedDevID)
	badTeleReq.Header.Set("X-Device-Token", "dev_tok_wrong_secret")
	badTeleRec := httptest.NewRecorder()
	api.IngestDeviceTelemetry(badTeleRec, badTeleReq)
	if badTeleRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong device token, got %d", badTeleRec.Code)
	}
}

func TestCrossTenantSameDeviceIDIsolation(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")

	tAlice := models.Tenant{ID: "22222222-2222-2222-2222-222222222222", Name: "Alice", Slug: "alice", OwnerID: "usr-a"}
	tBob := models.Tenant{ID: "33333333-3333-3333-3333-333333333333", Name: "Bob", Slug: "bob", OwnerID: "usr-b"}
	api.memTenants[tAlice.ID] = tAlice
	api.memTenants[tBob.ID] = tBob

	aliceJWT, _, _ := api.GenerateJWT(models.User{ID: "usr-a", Username: "a", Role: "user"}, tAlice.ID, time.Hour)
	bobJWT, _, _ := api.GenerateJWT(models.User{ID: "usr-b", Username: "b", Role: "user"}, tBob.ID, time.Hour)

	// Both Alice and Bob register a device with identical device_id "esp32-dht22-01"
	tokAlice := provisionTestDevice(t, api, tAlice.ID, "esp32-dht22-01")
	tokBob := provisionTestDevice(t, api, tBob.ID, "esp32-dht22-01")

	// Each ingests different temperatures
	reqA := httptest.NewRequest("POST", "/api/v1/devices/esp32-dht22-01/telemetry", bytes.NewBuffer([]byte(`{"temperature_c": 21.5}`)))
	reqA.SetPathValue("id", "esp32-dht22-01")
	reqA.Header.Set("X-Device-Token", tokAlice)
	reqA.Header.Set("X-Tenant-ID", tAlice.ID)
	recA := httptest.NewRecorder()
	api.IngestDeviceTelemetry(recA, reqA)
	if recA.Code != http.StatusCreated {
		t.Fatalf("Alice ingest failed: %d %s", recA.Code, recA.Body.String())
	}

	reqB := httptest.NewRequest("POST", "/api/v1/devices/esp32-dht22-01/telemetry", bytes.NewBuffer([]byte(`{"temperature_c": 44.5}`)))
	reqB.SetPathValue("id", "esp32-dht22-01")
	reqB.Header.Set("X-Device-Token", tokBob)
	reqB.Header.Set("X-Tenant-ID", tBob.ID)
	recB := httptest.NewRecorder()
	api.IngestDeviceTelemetry(recB, reqB)
	if recB.Code != http.StatusCreated {
		t.Fatalf("Bob ingest failed: %d %s", recB.Code, recB.Body.String())
	}

	// Alice reads her device's latest telemetry -> must see 21.5, not 44.5
	getA := httptest.NewRequest("GET", "/api/v1/devices/esp32-dht22-01/telemetry/latest", nil)
	getA.SetPathValue("id", "esp32-dht22-01")
	getA.Header.Set("Authorization", "Bearer "+aliceJWT)
	getARec := httptest.NewRecorder()
	api.GetLatestTelemetry(getARec, getA)
	if !strings.Contains(getARec.Body.String(), "21.5") || strings.Contains(getARec.Body.String(), "44.5") {
		t.Fatalf("Cross-tenant telemetry collision! Alice got: %s", getARec.Body.String())
	}

	// Bob reads his device's latest telemetry -> must see 44.5, not 21.5
	getB := httptest.NewRequest("GET", "/api/v1/devices/esp32-dht22-01/telemetry/latest", nil)
	getB.SetPathValue("id", "esp32-dht22-01")
	getB.Header.Set("Authorization", "Bearer "+bobJWT)
	getBRec := httptest.NewRecorder()
	api.GetLatestTelemetry(getBRec, getB)
	if !strings.Contains(getBRec.Body.String(), "44.5") || strings.Contains(getBRec.Body.String(), "21.5") {
		t.Fatalf("Cross-tenant telemetry collision! Bob got: %s", getBRec.Body.String())
	}

	// Bob cannot use Alice's token
	spoofReq := httptest.NewRequest("POST", "/api/v1/devices/esp32-dht22-01/telemetry", bytes.NewBuffer([]byte(`{"temperature_c": 99.0}`)))
	spoofReq.SetPathValue("id", "esp32-dht22-01")
	spoofReq.Header.Set("X-Device-Token", tokAlice)
	spoofReq.Header.Set("X-Tenant-ID", tBob.ID)
	spoofRec := httptest.NewRecorder()
	api.IngestDeviceTelemetry(spoofRec, spoofReq)
	if spoofRec.Code != http.StatusUnauthorized && spoofRec.Code != http.StatusForbidden {
		t.Fatalf("expected 401/403 when using Alice token against Bob tenant, got %d", spoofRec.Code)
	}
}

func TestGetDevicesMasksAuthToken(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")
	rawTok := provisionTestDevice(t, api, "", "masked-tok-node")

	req := httptest.NewRequest("GET", "/api/v1/devices", nil)
	req.Header.Set("X-API-Key", api.AdminAPIKey)
	rec := httptest.NewRecorder()
	api.GetDevices(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, rawTok) {
		t.Fatalf("GET /api/v1/devices leaked raw auth_token in response!")
	}
	if !strings.Contains(body, "••••") {
		t.Fatalf("expected masked auth_token hint in GetDevices response, got %s", body)
	}
}

type mockTenantMQTTProvisioner struct {
	mockPublisher
	lastSyncedTenant  string
	lastSyncedDevice  string
	lastSyncedToken   string
	syncCount         int
	lastRevokedTenant string
	lastRevokedDevice string
	revokeCount       int
}

func (m *mockTenantMQTTProvisioner) PublishCommandForTenant(tenantID, deviceID string, payload []byte) error {
	m.lastTopic = fmt.Sprintf("tenants/%s/devices/%s/commands", tenantID, deviceID)
	m.lastPayload = payload
	return nil
}

func (m *mockTenantMQTTProvisioner) SyncDeviceCredentials(tenantID, deviceID, authToken string) error {
	m.lastSyncedTenant = tenantID
	m.lastSyncedDevice = deviceID
	m.lastSyncedToken = authToken
	m.syncCount++
	return nil
}

func (m *mockTenantMQTTProvisioner) RevokeDeviceCredentials(tenantID, deviceID string) error {
	m.lastRevokedTenant = tenantID
	m.lastRevokedDevice = deviceID
	m.revokeCount++
	return nil
}

func TestMQTTDynamicSecuritySyncOnLifecycle(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")
	prov := &mockTenantMQTTProvisioner{}
	api.SetMQTTPublisher(prov)

	tenantID := "a0000000-0000-0000-0000-000000000001"
	devID := "esp32-dynsec-01"

	// 1. Creating device syncs MQTT credentials & ACLs
	rawTok := provisionTestDevice(t, api, tenantID, devID)
	if prov.syncCount != 1 || prov.lastSyncedDevice != devID || prov.lastSyncedToken != rawTok {
		t.Fatalf("expected SyncDeviceCredentials on CreateDevice, got count=%d dev=%q", prov.syncCount, prov.lastSyncedDevice)
	}

	// 2. Sending command publishes strictly to tenant-scoped topic
	cmdReq := httptest.NewRequest("POST", "/api/v1/devices/"+devID+"/commands", bytes.NewBuffer([]byte(`{"action":"toggle_led","payload":{"state":true}}`)))
	cmdReq.SetPathValue("id", devID)
	cmdReq.Header.Set("X-API-Key", api.AdminAPIKey)
	cmdRec := httptest.NewRecorder()
	api.SendCommand(cmdRec, cmdReq)
	if cmdRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted, got %d: %s", cmdRec.Code, cmdRec.Body.String())
	}
	expectedTopic := fmt.Sprintf("tenants/%s/devices/%s/commands", tenantID, devID)
	if prov.lastTopic != expectedTopic {
		t.Fatalf("expected command published to %q, got %q", expectedTopic, prov.lastTopic)
	}

	// 3. Rotating token re-syncs new MQTT password
	rotReq := httptest.NewRequest("POST", "/api/v1/devices/"+devID+"/token", nil)
	rotReq.SetPathValue("id", devID)
	rotReq.Header.Set("X-API-Key", api.AdminAPIKey)
	rotRec := httptest.NewRecorder()
	api.RegenerateDeviceToken(rotRec, rotReq)
	if rotRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on RegenerateDeviceToken, got %d", rotRec.Code)
	}
	var rotRes map[string]interface{}
	_ = json.Unmarshal(rotRec.Body.Bytes(), &rotRes)
	newTok, _ := rotRes["auth_token"].(string)
	if prov.syncCount != 2 || prov.lastSyncedToken != newTok {
		t.Fatalf("expected SyncDeviceCredentials on token rotation, got count=%d", prov.syncCount)
	}

	// 4. Deleting device revokes MQTT credentials & role
	delReq := httptest.NewRequest("DELETE", "/api/v1/devices/"+devID, nil)
	delReq.SetPathValue("id", devID)
	delReq.Header.Set("X-API-Key", api.AdminAPIKey)
	delRec := httptest.NewRecorder()
	api.DeleteDevice(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on DeleteDevice, got %d", delRec.Code)
	}
	if prov.revokeCount != 1 || prov.lastRevokedTenant != tenantID || prov.lastRevokedDevice != devID {
		t.Fatalf("expected RevokeDeviceCredentials on DeleteDevice, got count=%d dev=%q", prov.revokeCount, prov.lastRevokedDevice)
	}
}

func TestProcessTelemetryWithTokenVerification(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")
	tenantID := "a0000000-0000-0000-0000-000000000001"
	devID := "esp32-mqtt-auth-01"
	rawTok := provisionTestDevice(t, api, tenantID, devID)

	// Valid token passes
	if err := api.ProcessTelemetryWithToken(tenantID, "", devID, rawTok, time.Now().UTC(), []byte(`{"temperature_c":24.0}`)); err != nil {
		t.Fatalf("expected valid auth_token to succeed, got: %v", err)
	}

	// Wrong token rejected
	if err := api.ProcessTelemetryWithToken(tenantID, "", devID, "dev_tok_invalid", time.Now().UTC(), []byte(`{"temperature_c":24.0}`)); err == nil {
		t.Fatalf("expected wrong auth_token to be rejected")
	}

	// Empty token rejected when REQUIRE_MQTT_DEVICE_TOKEN=true
	t.Setenv("REQUIRE_MQTT_DEVICE_TOKEN", "true")
	if err := api.ProcessTelemetryWithToken(tenantID, "", devID, "", time.Now().UTC(), []byte(`{"temperature_c":24.0}`)); err == nil {
		t.Fatalf("expected empty auth_token to be rejected when REQUIRE_MQTT_DEVICE_TOKEN=true")
	}
}

func TestGetFirmwareBinaryRequiresAuth(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")
	devTok := provisionTestDevice(t, api, "", "ota-auth-node")

	// 1. Unauthenticated download must be rejected with 401
	req1 := httptest.NewRequest("GET", "/api/v1/ota/firmware/esp32_v1.bin", nil)
	req1.SetPathValue("filename", "esp32_v1.bin")
	rec1 := httptest.NewRecorder()
	api.GetFirmwareBinary(rec1, req1)
	if rec1.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized for unauthenticated firmware download, got %d", rec1.Code)
	}

	// 2. Invalid device token must be rejected with 401
	req2 := httptest.NewRequest("GET", "/api/v1/ota/firmware/esp32_v1.bin?device_token=invalid_tok", nil)
	req2.SetPathValue("filename", "esp32_v1.bin")
	rec2 := httptest.NewRecorder()
	api.GetFirmwareBinary(rec2, req2)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized for invalid device token, got %d", rec2.Code)
	}

	// 3. Valid device token passes auth gate (404 because file doesn't exist on disk)
	req3 := httptest.NewRequest("GET", "/api/v1/ota/firmware/missing_firmware.bin?device_token="+devTok, nil)
	req3.SetPathValue("filename", "missing_firmware.bin")
	rec3 := httptest.NewRecorder()
	api.GetFirmwareBinary(rec3, req3)
	if rec3.Code != http.StatusNotFound {
		t.Fatalf("expected valid device token to pass auth gate and reach 404, got %d", rec3.Code)
	}
}

func TestClaimDevicePreventsHardwareHijack(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")
	tenantID := "a0000000-0000-0000-0000-000000000001"

	// Create a batch claim token with 3 uses
	ptBody, _ := json.Marshal(map[string]interface{}{
		"tenant_id": tenantID,
		"max_uses":  3,
	})
	ptReq := httptest.NewRequest("POST", "/api/v1/devices/provision-tokens", bytes.NewBuffer(ptBody))
	ptReq.Header.Set("X-API-Key", api.AdminAPIKey)
	ptRec := httptest.NewRecorder()
	api.CreateProvisioningToken(ptRec, ptReq)
	if ptRec.Code != http.StatusCreated {
		t.Fatalf("failed creating batch claim token: %d", ptRec.Code)
	}
	var ptRes map[string]interface{}
	_ = json.Unmarshal(ptRec.Body.Bytes(), &ptRes)
	claimTok := ptRes["provisioning_token"].(string)

	// Board A claims explicit device_id with hardware_id MAC-A
	c1Body, _ := json.Marshal(map[string]string{
		"claim_token": claimTok,
		"device_id":   "shared-slot-01",
		"hardware_id": "AA:BB:CC:00:00:01",
	})
	c1Req := httptest.NewRequest("POST", "/api/v1/devices/claim", bytes.NewBuffer(c1Body))
	c1Rec := httptest.NewRecorder()
	api.ClaimDevice(c1Rec, c1Req)
	if c1Rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for Board A claim, got %d: %s", c1Rec.Code, c1Rec.Body.String())
	}

	// Board B attempts to hijack same device_id with different hardware_id MAC-B -> 409 Conflict
	c2Body, _ := json.Marshal(map[string]string{
		"claim_token": claimTok,
		"device_id":   "shared-slot-01",
		"hardware_id": "AA:BB:CC:00:00:02",
	})
	c2Req := httptest.NewRequest("POST", "/api/v1/devices/claim", bytes.NewBuffer(c2Body))
	c2Rec := httptest.NewRecorder()
	api.ClaimDevice(c2Rec, c2Req)
	if c2Rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict when different hardware tries to hijack device_id, got %d: %s", c2Rec.Code, c2Rec.Body.String())
	}

	// Board A re-claiming its own device_id with matching MAC-A succeeds
	c3Req := httptest.NewRequest("POST", "/api/v1/devices/claim", bytes.NewBuffer(c1Body))
	c3Rec := httptest.NewRecorder()
	api.ClaimDevice(c3Rec, c3Req)
	if c3Rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 when same hardware re-claims its device_id, got %d: %s", c3Rec.Code, c3Rec.Body.String())
	}
}

func uniqueTestMobile(seed string) string {
	var sum uint32
	for _, r := range seed {
		sum = sum*31 + uint32(r)
	}
	return fmt.Sprintf("+1555%07d", sum%10000000)
}

func registerTestOperatorJWT(t *testing.T, api *APIHandler, username string) (string, string) {
	t.Helper()
	regBody, _ := json.Marshal(models.RegisterRequest{
		Name:     username + " Operator",
		Mobile:   uniqueTestMobile(username),
		Email:    username + "@example.com",
		Username: username,
		Password: "password123",
	})
	req := httptest.NewRequest("POST", "/api/v1/auth/register", bytes.NewBuffer(regBody))
	rec := httptest.NewRecorder()
	api.Register(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("failed initiating test user %s OTP: HTTP %d: %s", username, rec.Code, rec.Body.String())
	}
	var challenge models.RegisterOTPChallengeResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &challenge)

	verifyBody, _ := json.Marshal(models.VerifyRegisterOTPRequest{
		ChallengeID: challenge.ChallengeID,
		OTP:         challenge.DevOTP,
	})
	vReq := httptest.NewRequest("POST", "/api/v1/auth/register/verify-otp", bytes.NewBuffer(verifyBody))
	vRec := httptest.NewRecorder()
	api.VerifyRegisterOTP(vRec, vReq)
	if vRec.Code != http.StatusCreated {
		t.Fatalf("failed verifying OTP for test user %s: HTTP %d: %s", username, vRec.Code, vRec.Body.String())
	}
	var res map[string]interface{}
	_ = json.Unmarshal(vRec.Body.Bytes(), &res)
	tok, _ := res["token"].(string)

	// Verify brand-new user with 0 workspaces gets 0 rules/alarms (does NOT leak default org)
	zeroRulesReq := httptest.NewRequest("GET", "/api/v1/rules", nil)
	zeroRulesReq.Header.Set("Authorization", "Bearer "+tok)
	zeroRulesRec := httptest.NewRecorder()
	api.GetRules(zeroRulesRec, zeroRulesReq)
	var zeroRulesRes map[string]interface{}
	_ = json.Unmarshal(zeroRulesRec.Body.Bytes(), &zeroRulesRes)
	if zeroRulesRes["count"].(float64) != 0 {
		t.Fatalf("expected 0-workspace user %s to see 0 rules, got %v", username, zeroRulesRes["count"])
	}

	// Create user's isolated workspace tenant
	tBody, _ := json.Marshal(map[string]string{
		"name": username + " Workspace",
	})
	tReq := httptest.NewRequest("POST", "/api/v1/tenants", bytes.NewBuffer(tBody))
	tReq.Header.Set("Authorization", "Bearer "+tok)
	tRec := httptest.NewRecorder()
	api.CreateTenant(tRec, tReq)
	if tRec.Code != http.StatusCreated {
		t.Fatalf("failed creating tenant for %s: HTTP %d: %s", username, tRec.Code, tRec.Body.String())
	}
	var tRes map[string]interface{}
	_ = json.Unmarshal(tRec.Body.Bytes(), &tRes)
	tenantObj, _ := tRes["tenant"].(map[string]interface{})
	tid, _ := tenantObj["id"].(string)
	return tok, tid
}

func TestRulesAlarmsAndFCMTenantIsolation(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")

	// Register Alice and Bob (each receives an isolated default workspace)
	aliceTok, aliceTenant := registerTestOperatorJWT(t, api, "alice_sec")
	bobTok, bobTenant := registerTestOperatorJWT(t, api, "bob_sec")

	// 1. Unauthenticated access to Rules, Alarms, FCM endpoints MUST return 401
	unauthRuleReq := httptest.NewRequest("POST", "/api/v1/rules", bytes.NewBufferString(`{"name":"X","field":"temperature_c","operator":">","threshold":10}`))
	unauthRuleRec := httptest.NewRecorder()
	api.CreateRule(unauthRuleRec, unauthRuleReq)
	if unauthRuleRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated CreateRule, got %d", unauthRuleRec.Code)
	}

	unauthFCMReq := httptest.NewRequest("GET", "/api/v1/notifications/fcm/tokens", nil)
	unauthFCMRec := httptest.NewRecorder()
	api.GetFCMTokens(unauthFCMRec, unauthFCMReq)
	if unauthFCMRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated GetFCMTokens, got %d", unauthFCMRec.Code)
	}

	// 2. Alice creates a rule and triggers an alarm in her workspace
	ruleBody, _ := json.Marshal(map[string]interface{}{
		"tenant_id": aliceTenant,
		"name":      "Alice Thermal Rule",
		"field":     "temperature_c",
		"operator":  ">",
		"threshold": 30.0,
		"severity":  "CRITICAL",
	})
	crReq := httptest.NewRequest("POST", "/api/v1/rules", bytes.NewBuffer(ruleBody))
	crReq.Header.Set("Authorization", "Bearer "+aliceTok)
	crRec := httptest.NewRecorder()
	api.CreateRule(crRec, crReq)
	if crRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating Alice rule, got %d: %s", crRec.Code, crRec.Body.String())
	}
	var crRes map[string]interface{}
	_ = json.Unmarshal(crRec.Body.Bytes(), &crRes)
	aliceRuleID := crRes["rule"].(map[string]interface{})["id"].(string)

	// Provision device and trigger alarm in Alice's workspace
	_ = provisionTestDevice(t, api, aliceTenant, "alice-node-1")
	if err := api.ProcessTelemetry(aliceTenant, "", "alice-node-1", time.Now().UTC(), []byte(`{"temperature_c": 42.0}`)); err != nil {
		t.Fatalf("ProcessTelemetry failed: %v", err)
	}
	alListReq := httptest.NewRequest("GET", "/api/v1/alarms?tenant_id="+aliceTenant, nil)
	alListReq.Header.Set("Authorization", "Bearer "+aliceTok)
	alListRec := httptest.NewRecorder()
	api.GetAlarms(alListRec, alListReq)
	var alListRes map[string]interface{}
	_ = json.Unmarshal(alListRec.Body.Bytes(), &alListRes)
	alarms := alListRes["alarms"].([]interface{})
	if len(alarms) == 0 {
		t.Fatalf("expected Alice alarm to trigger")
	}
	aliceAlarmID := alarms[0].(map[string]interface{})["id"].(string)

	// Bob MUST NOT see Alice's or default tenant's rules/alarms in his workspace
	bobRulesReq := httptest.NewRequest("GET", "/api/v1/rules?tenant_id="+bobTenant, nil)
	bobRulesReq.Header.Set("Authorization", "Bearer "+bobTok)
	bobRulesRec := httptest.NewRecorder()
	api.GetRules(bobRulesRec, bobRulesReq)
	var bobRulesRes map[string]interface{}
	_ = json.Unmarshal(bobRulesRec.Body.Bytes(), &bobRulesRes)
	if bobRulesRes["count"].(float64) != 0 {
		t.Fatalf("expected Bob to see 0 rules in his new workspace, got %v", bobRulesRes["count"])
	}

	// Bob MUST NOT be able to create a rule in Alice's tenant, delete Alice's rule, or ack/resolve/delete Alice's alarm
	bobCrossRuleReq := httptest.NewRequest("POST", "/api/v1/rules", bytes.NewBuffer(ruleBody))
	bobCrossRuleReq.Header.Set("Authorization", "Bearer "+bobTok)
	bobCrossRuleRec := httptest.NewRecorder()
	api.CreateRule(bobCrossRuleRec, bobCrossRuleReq)
	if bobCrossRuleRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when Bob creates rule in Alice workspace, got %d", bobCrossRuleRec.Code)
	}

	delRuleReq := httptest.NewRequest("DELETE", "/api/v1/rules/"+aliceRuleID, nil)
	delRuleReq.SetPathValue("id", aliceRuleID)
	delRuleReq.Header.Set("Authorization", "Bearer "+bobTok)
	delRuleRec := httptest.NewRecorder()
	api.DeleteRule(delRuleRec, delRuleReq)
	if delRuleRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when Bob deletes Alice rule, got %d", delRuleRec.Code)
	}

	for _, ep := range []struct {
		method string
		fn     func(http.ResponseWriter, *http.Request)
	}{
		{"POST", api.AcknowledgeAlarm},
		{"POST", api.ResolveAlarm},
		{"DELETE", api.DeleteAlarm},
	} {
		req := httptest.NewRequest(ep.method, "/api/v1/alarms/"+aliceAlarmID, nil)
		req.SetPathValue("id", aliceAlarmID)
		req.Header.Set("Authorization", "Bearer "+bobTok)
		rec := httptest.NewRecorder()
		ep.fn(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for cross-tenant alarm %s, got %d", ep.method, rec.Code)
		}
	}

	// 3. FCM Isolation: Alice registers token, Bob cannot list/delete it or send test push to Alice's tenant
	fcmBody, _ := json.Marshal(map[string]string{
		"tenant_id":   aliceTenant,
		"device_name": "Alice Phone",
		"fcm_token":   "fcm_alice_secret_tok",
		"platform":    "android",
	})
	fcmRegReq := httptest.NewRequest("POST", "/api/v1/notifications/fcm/token", bytes.NewBuffer(fcmBody))
	fcmRegReq.Header.Set("Authorization", "Bearer "+aliceTok)
	fcmRegRec := httptest.NewRecorder()
	api.RegisterFCMToken(fcmRegRec, fcmRegReq)
	if fcmRegRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 registering Alice FCM token, got %d", fcmRegRec.Code)
	}
	var fcmRegRes map[string]interface{}
	_ = json.Unmarshal(fcmRegRec.Body.Bytes(), &fcmRegRes)
	fcmID := fcmRegRes["token"].(map[string]interface{})["id"].(string)

	bobDelFCMReq := httptest.NewRequest("DELETE", "/api/v1/notifications/fcm/token/"+fcmID, nil)
	bobDelFCMReq.SetPathValue("id", fcmID)
	bobDelFCMReq.Header.Set("Authorization", "Bearer "+bobTok)
	bobDelFCMRec := httptest.NewRecorder()
	api.DeleteFCMToken(bobDelFCMRec, bobDelFCMReq)
	if bobDelFCMRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when Bob deletes Alice FCM token, got %d", bobDelFCMRec.Code)
	}

	bobPushReq := httptest.NewRequest("POST", "/api/v1/notifications/fcm/test", bytes.NewBufferString(fmt.Sprintf(`{"tenant_id":%q}`, aliceTenant)))
	bobPushReq.Header.Set("Authorization", "Bearer "+bobTok)
	bobPushRec := httptest.NewRecorder()
	api.TestFCMPush(bobPushRec, bobPushReq)
	if bobPushRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when Bob dispatches test FCM push to Alice tenant, got %d", bobPushRec.Code)
	}
}

func TestDeleteTenantSlugCleanupAndChannelDeviceCountIsolation(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")
	prov := &mockTenantMQTTProvisioner{}
	api.SetMQTTPublisher(prov)

	// 1. Create two tenants and register matching channel ID "chan-shared" in each
	t1Body, _ := json.Marshal(map[string]string{"name": "Alpha Plant", "slug": "alpha-plant"})
	t1Req := httptest.NewRequest("POST", "/api/v1/tenants", bytes.NewBuffer(t1Body))
	t1Req.Header.Set("X-API-Key", api.AdminAPIKey)
	t1Rec := httptest.NewRecorder()
	api.CreateTenant(t1Rec, t1Req)
	var t1Res map[string]interface{}
	_ = json.Unmarshal(t1Rec.Body.Bytes(), &t1Res)
	t1ID := t1Res["tenant"].(map[string]interface{})["id"].(string)

	t2Body, _ := json.Marshal(map[string]string{"name": "Beta Plant", "slug": "beta-plant"})
	t2Req := httptest.NewRequest("POST", "/api/v1/tenants", bytes.NewBuffer(t2Body))
	t2Req.Header.Set("X-API-Key", api.AdminAPIKey)
	t2Rec := httptest.NewRecorder()
	api.CreateTenant(t2Rec, t2Req)
	var t2Res map[string]interface{}
	_ = json.Unmarshal(t2Rec.Body.Bytes(), &t2Res)
	t2ID := t2Res["tenant"].(map[string]interface{})["id"].(string)

	// Seed channels with same ID across distinct tenants in memChannels
	api.mu.Lock()
	api.memChannels["chan-shared-t1"] = models.Channel{ID: "chan-shared", TenantID: t1ID, Name: "Alpha Env"}
	api.memChannels["chan-shared-t2"] = models.Channel{ID: "chan-shared", TenantID: t2ID, Name: "Beta Env"}
	api.mu.Unlock()

	// Provision 1 device assigned to chan-shared ONLY in t1ID
	dBody, _ := json.Marshal(map[string]string{
		"device_id":  "alpha-sensor-01",
		"tenant_id":  t1ID,
		"channel_id": "chan-shared",
	})
	dReq := httptest.NewRequest("POST", "/api/v1/devices", bytes.NewBuffer(dBody))
	dReq.Header.Set("X-API-Key", api.AdminAPIKey)
	dRec := httptest.NewRecorder()
	api.CreateDevice(dRec, dReq)
	if dRec.Code != http.StatusCreated {
		t.Fatalf("failed creating device in t1: %d", dRec.Code)
	}

	// Verify GetChannels for t2ID reports 0 devices (not 1 from t1ID)
	chReq := httptest.NewRequest("GET", "/api/v1/channels?tenant_id="+t2ID, nil)
	chReq.Header.Set("X-API-Key", api.AdminAPIKey)
	chRec := httptest.NewRecorder()
	api.GetChannels(chRec, chReq)
	var chRes map[string]interface{}
	_ = json.Unmarshal(chRec.Body.Bytes(), &chRes)
	chList := chRes["channels"].([]interface{})
	if len(chList) != 1 || chList[0].(map[string]interface{})["devices_count"].(float64) != 0 {
		t.Fatalf("expected t2 channel devices_count=0, got %v", chList)
	}

	// Delete t1 by SLUG ("alpha-plant") and verify device cleanup & MQTT credential revocation
	delReq := httptest.NewRequest("DELETE", "/api/v1/tenants/alpha-plant", nil)
	delReq.SetPathValue("id", "alpha-plant")
	delReq.Header.Set("X-API-Key", api.AdminAPIKey)
	delRec := httptest.NewRecorder()
	api.DeleteTenant(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("expected 200 deleting tenant by slug, got %d: %s", delRec.Code, delRec.Body.String())
	}
	if prov.revokeCount != 1 || prov.lastRevokedTenant != t1ID || prov.lastRevokedDevice != "alpha-sensor-01" {
		t.Fatalf("expected MQTT credentials revoked on tenant deletion, got count=%d tenant=%q dev=%q", prov.revokeCount, prov.lastRevokedTenant, prov.lastRevokedDevice)
	}

	api.mu.RLock()
	_, tenantStillExists := api.memTenants[t1ID]
	_, deviceStillExists := api.memDevices[deviceKey(t1ID, "alpha-sensor-01")]
	api.mu.RUnlock()
	if tenantStillExists || deviceStillExists {
		t.Fatalf("expected tenant and its devices removed from memory when deleted by slug")
	}
}

func TestDeleteFirmwareAndTelemetryVersionSync(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")
	devID := "node-fw-sync"
	tenantID := "a0000000-0000-0000-0000-000000000001"
	provisionTestDevice(t, api, tenantID, devID)

	// 1. Seed a firmware package and test DeleteFirmware
	api.mu.Lock()
	api.memFirmwares["fw-v2-test"] = models.Firmware{
		ID:       "fw-v2-test",
		Version:  "v2.0.0",
		Filename: "nonexistent_test_fw.bin",
	}
	api.mu.Unlock()

	delReq := httptest.NewRequest("DELETE", "/api/v1/ota/firmware/fw-v2-test", nil)
	delReq.SetPathValue("id", "fw-v2-test")
	delReq.Header.Set("X-API-Key", api.AdminAPIKey)
	delRec := httptest.NewRecorder()
	api.DeleteFirmware(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("expected 200 deleting firmware, got %d: %s", delRec.Code, delRec.Body.String())
	}

	delMissing := httptest.NewRequest("DELETE", "/api/v1/ota/firmware/fw-v2-test", nil)
	delMissing.SetPathValue("id", "fw-v2-test")
	delMissing.Header.Set("X-API-Key", api.AdminAPIKey)
	missRec := httptest.NewRecorder()
	api.DeleteFirmware(missRec, delMissing)
	if missRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 deleting missing firmware, got %d", missRec.Code)
	}

	// 2. Simulate OTA flashing state and verify telemetry payload updates firmware_version
	otaBody := []byte(`{"version":"v2.0.0"}`)
	otaReq := httptest.NewRequest("POST", "/api/v1/devices/"+devID+"/ota", bytes.NewBuffer(otaBody))
	otaReq.SetPathValue("id", devID)
	otaReq.Header.Set("X-API-Key", api.AdminAPIKey)
	otaRec := httptest.NewRecorder()
	api.TriggerDeviceOTA(otaRec, otaReq)
	if otaRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on TriggerDeviceOTA, got %d", otaRec.Code)
	}

	_ = api.ProcessTelemetry(tenantID, "", devID, time.Now().UTC(), []byte(`{"temperature_c":24.5,"firmware_version":"v2.0.0"}`))

	api.mu.RLock()
	updatedDev := api.memDevices[deviceKey(tenantID, devID)]
	api.mu.RUnlock()
	if updatedDev.FirmwareVersion != "v2.0.0" {
		t.Fatalf("expected firmware_version to sync to v2.0.0 after telemetry, got %q", updatedDev.FirmwareVersion)
	}
}

func TestSendCommandBroadcastsSSE(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")
	pub := &mockPublisher{}
	api.SetMQTTPublisher(pub)
	tenantID := "a0000000-0000-0000-0000-000000000001"
	devID := "node-sse-cmd"
	provisionTestDevice(t, api, tenantID, devID)

	subCh := api.sseBroker.AddClientWithTenant(tenantID, false)
	defer api.sseBroker.RemoveClient(subCh)

	cmdBody := []byte(`{"action":"set_relay","payload":{"state":true}}`)
	req := httptest.NewRequest("POST", "/api/v1/devices/"+devID+"/commands", bytes.NewBuffer(cmdBody))
	req.SetPathValue("id", devID)
	req.Header.Set("X-API-Key", api.AdminAPIKey)
	rec := httptest.NewRecorder()
	api.SendCommand(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted on SendCommand, got %d", rec.Code)
	}

	select {
	case msg := <-subCh:
		if !strings.Contains(string(msg), "event: command_sent") || !strings.Contains(string(msg), "set_relay") {
			t.Fatalf("unexpected SSE command_sent event: %s", string(msg))
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("timed out waiting for SSE command_sent event")
	}
}

func TestOTATenantIsolation(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")
	pub := &mockPublisher{}
	api.SetMQTTPublisher(pub)

	jwtA, tenantA := registerTestOperatorJWT(t, api, "ota_alice")
	jwtB, tenantB := registerTestOperatorJWT(t, api, "ota_bob")

	tokDevA := provisionTestDevice(t, api, tenantA, "dev-ota-a")
	tokDevB := provisionTestDevice(t, api, tenantB, "dev-ota-b")

	// Tenant A uploads firmware .bin
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fwPart, err := mw.CreateFormFile("binary", "sensor_update.bin")
	if err != nil {
		t.Fatalf("failed creating multipart file: %v", err)
	}
	_, _ = fwPart.Write([]byte("ESP32_BINARY_PAYLOAD_V1"))
	_ = mw.WriteField("tenant_id", tenantA)
	_ = mw.WriteField("version", "v1.4.2")
	_ = mw.WriteField("device_type", "esp32")
	_ = mw.Close()

	upReq := httptest.NewRequest("POST", "/api/v1/ota/firmware", &body)
	upReq.Header.Set("Authorization", "Bearer "+jwtA)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upRec := httptest.NewRecorder()
	api.UploadFirmware(upRec, upReq)
	if upRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created uploading firmware for Tenant A, got %d: %s", upRec.Code, upRec.Body.String())
	}

	var upRes struct {
		Firmware models.Firmware `json:"firmware"`
	}
	_ = json.Unmarshal(upRec.Body.Bytes(), &upRes)
	fw := upRes.Firmware
	if fw.TenantID != tenantA || fw.ID == "" || fw.Filename == "" {
		t.Fatalf("expected firmware scoped to tenantA (%s), got %+v", tenantA, fw)
	}
	t.Cleanup(func() {
		_ = os.Remove(filepath.Join(firmwareStorageDir, fw.Filename))
		_ = os.Remove("./data/firmware")
		_ = os.Remove("./data")
	})

	// Tenant B cannot upload into Tenant A's workspace
	var badBody bytes.Buffer
	bmw := multipart.NewWriter(&badBody)
	bfw, _ := bmw.CreateFormFile("binary", "hijack.bin")
	_, _ = bfw.Write([]byte("BAD"))
	_ = bmw.WriteField("tenant_id", tenantA)
	_ = bmw.Close()
	badUpReq := httptest.NewRequest("POST", "/api/v1/ota/firmware", &badBody)
	badUpReq.Header.Set("Authorization", "Bearer "+jwtB)
	badUpReq.Header.Set("Content-Type", bmw.FormDataContentType())
	badUpRec := httptest.NewRecorder()
	api.UploadFirmware(badUpRec, badUpReq)
	if badUpRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 uploading firmware into another user's workspace, got %d", badUpRec.Code)
	}

	// Tenant A sees its firmware; Tenant B sees 0 packages
	listAReq := httptest.NewRequest("GET", "/api/v1/ota/firmware?tenant_id="+tenantA, nil)
	listAReq.Header.Set("Authorization", "Bearer "+jwtA)
	listARec := httptest.NewRecorder()
	api.ListFirmwares(listARec, listAReq)
	if listARec.Code != http.StatusOK || !strings.Contains(listARec.Body.String(), fw.ID) {
		t.Fatalf("expected Tenant A ListFirmwares to include %s, got %d: %s", fw.ID, listARec.Code, listARec.Body.String())
	}

	listBReq := httptest.NewRequest("GET", "/api/v1/ota/firmware", nil)
	listBReq.Header.Set("Authorization", "Bearer "+jwtB)
	listBRec := httptest.NewRecorder()
	api.ListFirmwares(listBRec, listBReq)
	if listBRec.Code != http.StatusOK || strings.Contains(listBRec.Body.String(), fw.ID) {
		t.Fatalf("expected Tenant B ListFirmwares not to expose Tenant A firmware, got %d: %s", listBRec.Code, listBRec.Body.String())
	}

	// Tenant B operator and Tenant B device cannot download Tenant A's firmware binary
	dlBReq := httptest.NewRequest("GET", "/api/v1/ota/firmware/"+fw.Filename, nil)
	dlBReq.SetPathValue("filename", fw.Filename)
	dlBReq.Header.Set("Authorization", "Bearer "+jwtB)
	dlBRec := httptest.NewRecorder()
	api.GetFirmwareBinary(dlBRec, dlBReq)
	if dlBRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 downloading Tenant A binary with Tenant B JWT, got %d", dlBRec.Code)
	}

	dlDevBReq := httptest.NewRequest("GET", "/api/v1/ota/firmware/"+fw.Filename+"?device_token="+tokDevB, nil)
	dlDevBReq.SetPathValue("filename", fw.Filename)
	dlDevBRec := httptest.NewRecorder()
	api.GetFirmwareBinary(dlDevBRec, dlDevBReq)
	if dlDevBRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 downloading Tenant A binary with Tenant B device token, got %d", dlDevBRec.Code)
	}

	// Tenant A's own device downloads cleanly
	dlDevAReq := httptest.NewRequest("GET", "/api/v1/ota/firmware/"+fw.Filename+"?device_token="+tokDevA, nil)
	dlDevAReq.SetPathValue("filename", fw.Filename)
	dlDevARec := httptest.NewRecorder()
	api.GetFirmwareBinary(dlDevARec, dlDevAReq)
	if dlDevARec.Code != http.StatusOK || dlDevARec.Body.String() != "ESP32_BINARY_PAYLOAD_V1" {
		t.Fatalf("expected 200 with payload for Tenant A device, got %d (%q)", dlDevARec.Code, dlDevARec.Body.String())
	}

	// Tenant B cannot delete Tenant A's firmware; Tenant A can
	delBReq := httptest.NewRequest("DELETE", "/api/v1/ota/firmware/"+fw.ID, nil)
	delBReq.SetPathValue("id", fw.ID)
	delBReq.Header.Set("Authorization", "Bearer "+jwtB)
	delBRec := httptest.NewRecorder()
	api.DeleteFirmware(delBRec, delBReq)
	if delBRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 deleting another tenant's firmware, got %d", delBRec.Code)
	}

	delAReq := httptest.NewRequest("DELETE", "/api/v1/ota/firmware/"+fw.ID, nil)
	delAReq.SetPathValue("id", fw.ID)
	delAReq.Header.Set("Authorization", "Bearer "+jwtA)
	delARec := httptest.NewRecorder()
	api.DeleteFirmware(delARec, delAReq)
	if delARec.Code != http.StatusOK {
		t.Fatalf("expected 200 deleting own firmware, got %d: %s", delARec.Code, delARec.Body.String())
	}
}

func TestFCMFrontendBaseURL(t *testing.T) {
	t.Setenv("FRONTEND_URL", "")
	t.Setenv("PUBLIC_SERVER_URL", "")
	if got := getFrontendBaseURL(); got != "http://localhost:3000" {
		t.Fatalf("expected fallback http://localhost:3000, got %q", got)
	}

	t.Setenv("PUBLIC_SERVER_URL", "https://api.iot.example.com/")
	if got := getFrontendBaseURL(); got != "https://api.iot.example.com" {
		t.Fatalf("expected PUBLIC_SERVER_URL fallback without trailing slash, got %q", got)
	}

	t.Setenv("FRONTEND_URL", "https://app.iot.example.com/")
	if got := getFrontendBaseURL(); got != "https://app.iot.example.com" {
		t.Fatalf("expected FRONTEND_URL override without trailing slash, got %q", got)
	}
}

func TestAlarmAcknowledgedNotDuplicated(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")
	tenantID := "a0000000-0000-0000-0000-000000000001"
	devID := "node-ack-dedup"
	provisionTestDevice(t, api, tenantID, devID)

	// Trigger initial default rule (temperature_c > 32.0)
	_ = api.ProcessTelemetry(tenantID, "", devID, time.Now().UTC(), []byte(`{"temperature_c": 36.5}`))

	api.mu.Lock()
	var triggeredID string
	for k, al := range api.memAlarms {
		if al.DeviceID == devID {
			al.Status = "ACKNOWLEDGED"
			api.memAlarms[k] = al
			triggeredID = al.ID
		}
	}
	api.mu.Unlock()
	if triggeredID == "" {
		t.Fatalf("expected initial alarm to trigger")
	}

	// Subsequent high reading while ACKNOWLEDGED must not insert a duplicate OPEN alarm
	_ = api.ProcessTelemetry(tenantID, "", devID, time.Now().UTC(), []byte(`{"temperature_c": 38.0}`))

	api.mu.RLock()
	count := 0
	for _, al := range api.memAlarms {
		if al.DeviceID == devID {
			count++
			if al.Status != "ACKNOWLEDGED" {
				t.Fatalf("expected ACKNOWLEDGED status to remain intact, got %s", al.Status)
			}
		}
	}
	api.mu.RUnlock()
	if count != 1 {
		t.Fatalf("expected 1 alarm record, got %d", count)
	}
}

func registerTestOperator(t *testing.T, api *APIHandler, username, email, password string) (string, models.User) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{
		"name":     username,
		"mobile":   uniqueTestMobile(username + ":" + email),
		"email":    email,
		"username": username,
		"password": password,
	})
	req := httptest.NewRequest("POST", "/api/v1/auth/register", bytes.NewBuffer(body))
	rec := httptest.NewRecorder()
	api.Register(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("failed initiating OTP for %s: HTTP %d: %s", username, rec.Code, rec.Body.String())
	}
	var challenge models.RegisterOTPChallengeResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &challenge); err != nil {
		t.Fatalf("invalid OTP challenge response: %v", err)
	}

	verifyBody, _ := json.Marshal(models.VerifyRegisterOTPRequest{
		ChallengeID: challenge.ChallengeID,
		OTP:         challenge.DevOTP,
	})
	vReq := httptest.NewRequest("POST", "/api/v1/auth/register/verify-otp", bytes.NewBuffer(verifyBody))
	vRec := httptest.NewRecorder()
	api.VerifyRegisterOTP(vRec, vReq)
	if vRec.Code != http.StatusCreated {
		t.Fatalf("failed verifying OTP for %s: HTTP %d: %s", username, vRec.Code, vRec.Body.String())
	}
	var res models.LoginResponse
	if err := json.Unmarshal(vRec.Body.Bytes(), &res); err != nil {
		t.Fatalf("invalid register response: %v", err)
	}
	return res.Token, res.User
}

func TestRevealDeviceTokenAndTenantIsolation(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")

	aliceJWT, _ := registerTestOperator(t, api, "alice_tok", "alice_tok@example.com", "Pass1234")
	bobJWT, _ := registerTestOperator(t, api, "bob_tok", "bob_tok@example.com", "Pass1234")
	adminJWT, _, err := api.GenerateJWT(models.User{
		ID:       "usr-admin-system-001",
		Username: api.AdminUsername,
		Role:     "admin",
	}, "", time.Hour)
	if err != nil {
		t.Fatalf("failed generating admin JWT: %v", err)
	}

	tenantPayload, _ := json.Marshal(map[string]string{"name": "Alice Token Lab", "slug": "alice-tok-lab"})
	tReq := httptest.NewRequest("POST", "/api/v1/tenants", bytes.NewBuffer(tenantPayload))
	tReq.Header.Set("Authorization", "Bearer "+aliceJWT)
	tRec := httptest.NewRecorder()
	api.CreateTenant(tRec, tReq)
	if tRec.Code != http.StatusCreated {
		t.Fatalf("failed creating tenant: HTTP %d: %s", tRec.Code, tRec.Body.String())
	}
	var tRes struct {
		Tenant models.Tenant `json:"tenant"`
	}
	_ = json.Unmarshal(tRec.Body.Bytes(), &tRes)
	tAlice := tRes.Tenant

	devID := "esp32-reveal-01"
	devPayload, _ := json.Marshal(map[string]string{
		"device_id": devID,
		"tenant_id": tAlice.ID,
		"name":      "Alice Reveal Node",
	})
	dReq := httptest.NewRequest("POST", "/api/v1/devices", bytes.NewBuffer(devPayload))
	dReq.Header.Set("Authorization", "Bearer "+aliceJWT)
	dRec := httptest.NewRecorder()
	api.CreateDevice(dRec, dReq)
	if dRec.Code != http.StatusCreated {
		t.Fatalf("failed creating device: HTTP %d: %s", dRec.Code, dRec.Body.String())
	}
	var createdDev map[string]interface{}
	_ = json.Unmarshal(dRec.Body.Bytes(), &createdDev)
	rawTok, _ := createdDev["auth_token"].(string)
	if rawTok == "" {
		t.Fatalf("expected raw auth_token on CreateDevice")
	}

	// 1. Listing devices must still mask auth_token and never serialize AuthTokenEnc
	listReq := httptest.NewRequest("GET", "/api/v1/devices?tenant_id="+tAlice.ID, nil)
	listReq.Header.Set("Authorization", "Bearer "+aliceJWT)
	listRec := httptest.NewRecorder()
	api.GetDevices(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("expected 200 listing devices, got %d", listRec.Code)
	}
	if strings.Contains(listRec.Body.String(), rawTok) {
		t.Fatalf("GET /api/v1/devices must not leak raw token")
	}

	// 2. Unauthenticated reveal -> 401
	unauthReq := httptest.NewRequest("GET", "/api/v1/devices/"+devID+"/token?tenant_id="+tAlice.ID, nil)
	unauthReq.SetPathValue("id", devID)
	unauthRec := httptest.NewRecorder()
	api.RevealDeviceToken(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without auth, got %d", unauthRec.Code)
	}

	// 3. Different tenant user (Bob) -> 403
	bobReq := httptest.NewRequest("GET", "/api/v1/devices/"+devID+"/token?tenant_id="+tAlice.ID, nil)
	bobReq.SetPathValue("id", devID)
	bobReq.Header.Set("Authorization", "Bearer "+bobJWT)
	bobRec := httptest.NewRecorder()
	api.RevealDeviceToken(bobRec, bobReq)
	if bobRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-tenant reveal, got %d", bobRec.Code)
	}

	// 4. Owner (Alice) -> 200 with exact raw token
	aliceReq := httptest.NewRequest("GET", "/api/v1/devices/"+devID+"/token?tenant_id="+tAlice.ID, nil)
	aliceReq.SetPathValue("id", devID)
	aliceReq.Header.Set("Authorization", "Bearer "+aliceJWT)
	aliceRec := httptest.NewRecorder()
	api.RevealDeviceToken(aliceRec, aliceReq)
	if aliceRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for owner reveal, got %d: %s", aliceRec.Code, aliceRec.Body.String())
	}
	var revealRes map[string]string
	if err := json.Unmarshal(aliceRec.Body.Bytes(), &revealRes); err != nil {
		t.Fatalf("invalid reveal JSON: %v", err)
	}
	if revealRes["auth_token"] != rawTok {
		t.Fatalf("expected revealed token %q, got %q", rawTok, revealRes["auth_token"])
	}
	if revealRes["mqtt_username"] != tAlice.ID+":"+devID {
		t.Fatalf("expected mqtt_username %q, got %q", tAlice.ID+":"+devID, revealRes["mqtt_username"])
	}

	// 5. Admin -> 200
	adminReq := httptest.NewRequest("GET", "/api/v1/devices/"+devID+"/token?tenant_id="+tAlice.ID, nil)
	adminReq.SetPathValue("id", devID)
	adminReq.Header.Set("Authorization", "Bearer "+adminJWT)
	adminRec := httptest.NewRecorder()
	api.RevealDeviceToken(adminRec, adminReq)
	if adminRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for admin reveal, got %d", adminRec.Code)
	}

	// 6. Rotating token updates revealed token
	rotReq := httptest.NewRequest("POST", "/api/v1/devices/"+devID+"/token?tenant_id="+tAlice.ID, nil)
	rotReq.SetPathValue("id", devID)
	rotReq.Header.Set("Authorization", "Bearer "+aliceJWT)
	rotRec := httptest.NewRecorder()
	api.RegenerateDeviceToken(rotRec, rotReq)
	if rotRec.Code != http.StatusOK {
		t.Fatalf("expected 200 rotating token, got %d", rotRec.Code)
	}
	var rotRes map[string]string
	_ = json.Unmarshal(rotRec.Body.Bytes(), &rotRes)
	newTok := rotRes["auth_token"]
	if newTok == "" || newTok == rawTok {
		t.Fatalf("expected distinct new token on rotate, got %q", newTok)
	}

	afterRotReq := httptest.NewRequest("GET", "/api/v1/devices/"+devID+"/token?tenant_id="+tAlice.ID, nil)
	afterRotReq.SetPathValue("id", devID)
	afterRotReq.Header.Set("Authorization", "Bearer "+aliceJWT)
	afterRotRec := httptest.NewRecorder()
	api.RevealDeviceToken(afterRotRec, afterRotReq)
	var afterRotRes map[string]string
	_ = json.Unmarshal(afterRotRec.Body.Bytes(), &afterRotRes)
	if afterRotRes["auth_token"] != newTok {
		t.Fatalf("expected revealed token %q after rotation, got %q", newTok, afterRotRes["auth_token"])
	}

	// 7. Legacy device without AuthTokenEnc -> 404
	api.mu.Lock()
	k := deviceKey(tAlice.ID, devID)
	d := api.memDevices[k]
	d.AuthTokenEnc = ""
	api.memDevices[k] = d
	api.mu.Unlock()

	legacyReq := httptest.NewRequest("GET", "/api/v1/devices/"+devID+"/token?tenant_id="+tAlice.ID, nil)
	legacyReq.SetPathValue("id", devID)
	legacyReq.Header.Set("Authorization", "Bearer "+aliceJWT)
	legacyRec := httptest.NewRecorder()
	api.RevealDeviceToken(legacyRec, legacyReq)
	if legacyRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for legacy device without encrypted token, got %d", legacyRec.Code)
	}
}

func TestAdminGetUsersListsAllRegisteredUsers(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")

	userJWT, _ := registerTestOperator(t, api, "op_one", "op_one@example.com", "Pass1234")
	_, _ = registerTestOperator(t, api, "op_two", "op_two@example.com", "Pass1234")

	// Regular user cannot list all users
	userReq := httptest.NewRequest("GET", "/api/v1/users", nil)
	userReq.Header.Set("Authorization", "Bearer "+userJWT)
	userRec := httptest.NewRecorder()
	api.GetUsers(userRec, userReq)
	if userRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin GetUsers, got %d", userRec.Code)
	}

	// Admin logs in with admin credentials and receives all registered users
	loginBody := fmt.Sprintf(`{"username": %q, "password": %q}`, api.AdminUsername, api.AdminPassword)
	loginReq := httptest.NewRequest("POST", "/api/v1/auth/login", strings.NewReader(loginBody))
	loginRec := httptest.NewRecorder()
	api.Login(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on admin login, got %d: %s", loginRec.Code, loginRec.Body.String())
	}
	var loginRes models.LoginResponse
	if err := json.Unmarshal(loginRec.Body.Bytes(), &loginRes); err != nil {
		t.Fatalf("failed parsing login response: %v", err)
	}

	adminReq := httptest.NewRequest("GET", "/api/v1/users", nil)
	adminReq.Header.Set("Authorization", "Bearer "+loginRes.Token)
	adminRec := httptest.NewRecorder()
	api.GetUsers(adminRec, adminReq)
	if adminRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for admin GetUsers, got %d: %s", adminRec.Code, adminRec.Body.String())
	}
	var res struct {
		Count int           `json:"count"`
		Users []models.User `json:"users"`
	}
	if err := json.Unmarshal(adminRec.Body.Bytes(), &res); err != nil {
		t.Fatalf("failed decoding GetUsers JSON: %v", err)
	}
	found := map[string]bool{}
	for _, u := range res.Users {
		found[u.Username] = true
	}
	if !found["admin"] || !found["op_one"] || !found["op_two"] {
		t.Fatalf("expected admin, op_one, op_two in GetUsers result, got %+v", found)
	}
}

