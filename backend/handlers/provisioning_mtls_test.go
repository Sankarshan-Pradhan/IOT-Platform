package handlers

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"iot-backend/backend/models"
)

type mockMTLSDynSecProvisioner struct {
	mockTenantMQTTProvisioner
	mtlsSyncCount int
	disableCount  int
	enableCount   int
	lastDisabled  string
	lastEnabled   string
}

func (m *mockMTLSDynSecProvisioner) SyncDeviceMTLSClient(tenantID, deviceID string) error {
	m.lastSyncedTenant = tenantID
	m.lastSyncedDevice = deviceID
	m.mtlsSyncCount++
	return nil
}

func (m *mockMTLSDynSecProvisioner) DisableDeviceCredentials(tenantID, deviceID string) error {
	m.lastDisabled = tenantID + ":" + deviceID
	m.disableCount++
	return nil
}

func (m *mockMTLSDynSecProvisioner) EnableDeviceCredentials(tenantID, deviceID string) error {
	m.lastEnabled = tenantID + ":" + deviceID
	m.enableCount++
	return nil
}

func generateTestECDSACSR(t *testing.T, cn string) (*ecdsa.PrivateKey, string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("failed generating ECDSA key: %v", err)
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: cn},
	}, priv)
	if err != nil {
		t.Fatalf("failed creating CSR: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})
	return priv, string(pemBytes)
}

func parseLeafCertPEM(t *testing.T, certPEM string) *x509.Certificate {
	t.Helper()
	blk, _ := pem.Decode([]byte(certPEM))
	if blk == nil {
		t.Fatalf("invalid certificate PEM")
	}
	cert, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		t.Fatalf("failed parsing X.509 cert: %v", err)
	}
	return cert
}

func TestAWSStyleCSRClaimAndMTLSAuth(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")
	prov := &mockMTLSDynSecProvisioner{}
	api.SetMQTTPublisher(prov)

	tAlice := models.Tenant{
		ID:      "aaaa1111-1111-1111-1111-111111111111",
		Name:    "Alice Industrial",
		Slug:    "alice-ind",
		OwnerID: "usr-alice-mtls",
	}
	api.memTenants[tAlice.ID] = tAlice
	aliceJWT, _, _ := api.GenerateJWT(models.User{ID: "usr-alice-mtls", Username: "alice", Role: "user"}, tAlice.ID, time.Hour)

	// 1. Weak RSA 1024 CSR must be rejected without consuming token uses
	weakKey, _ := rsa.GenerateKey(rand.Reader, 1024)
	weakCSRDER, _ := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "weak"}}, weakKey)
	weakCSRPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: weakCSRDER}))

	// Create mTLS-required claim token
	ptBody, _ := json.Marshal(map[string]interface{}{
		"tenant_id":     tAlice.ID,
		"max_uses":      1,
		"require_mtls":  true,
		"allow_reclaim": false,
	})
	ptReq := httptest.NewRequest("POST", "/api/v1/devices/provision-tokens", bytes.NewBuffer(ptBody))
	ptReq.Header.Set("Authorization", "Bearer "+aliceJWT)
	ptRec := httptest.NewRecorder()
	api.CreateProvisioningToken(ptRec, ptReq)
	if ptRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating mTLS token, got %d: %s", ptRec.Code, ptRec.Body.String())
	}
	var ptRes map[string]interface{}
	_ = json.Unmarshal(ptRec.Body.Bytes(), &ptRes)
	claimTok := ptRes["provisioning_token"].(string)

	// Missing CSR on require_mtls token -> 400
	noCSRReq := httptest.NewRequest("POST", "/api/v1/devices/claim", bytes.NewBufferString(`{"claim_token":"`+claimTok+`","hardware_id":"AA:BB:CC:11:22:33"}`))
	noCSRRec := httptest.NewRecorder()
	api.ClaimDevice(noCSRRec, noCSRReq)
	if noCSRRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when CSR missing for require_mtls token, got %d", noCSRRec.Code)
	}

	// Weak CSR -> 400 (and MUST NOT burn the 1-use token)
	weakBody, _ := json.Marshal(map[string]string{
		"claim_token": claimTok,
		"hardware_id": "AA:BB:CC:11:22:33",
		"csr_pem":     weakCSRPEM,
	})
	weakReq := httptest.NewRequest("POST", "/api/v1/devices/claim", bytes.NewBuffer(weakBody))
	weakRec := httptest.NewRecorder()
	api.ClaimDevice(weakRec, weakReq)
	if weakRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for weak 1024-bit RSA CSR, got %d", weakRec.Code)
	}

	// 2. Valid ECDSA P-256 CSR with spoofed CN -> backend enforces CN = <tenant_id>:<device_id>
	_, csrPEM := generateTestECDSACSR(t, "spoofed-evil-cn")
	claimBody, _ := json.Marshal(map[string]string{
		"claim_token":      claimTok,
		"hardware_id":      "AA:BB:CC:11:22:33",
		"device_id":        "esp32-mtls-01",
		"firmware_version": "v2.0.0",
		"csr_pem":          csrPEM,
	})
	claimReq := httptest.NewRequest("POST", "/api/v1/devices/claim", bytes.NewBuffer(claimBody))
	claimRec := httptest.NewRecorder()
	api.ClaimDevice(claimRec, claimReq)
	if claimRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 on mTLS CSR ClaimDevice, got %d: %s", claimRec.Code, claimRec.Body.String())
	}

	var claimRes map[string]interface{}
	_ = json.Unmarshal(claimRec.Body.Bytes(), &claimRes)
	if claimRes["auth_mode"] != "mtls" {
		t.Fatalf("expected auth_mode 'mtls', got %v", claimRes["auth_mode"])
	}
	if _, hasTok := claimRes["auth_token"]; hasTok {
		t.Fatalf("expected no static auth_token password when claimed via mTLS CSR")
	}
	certPEM, _ := claimRes["certificate_pem"].(string)
	caPEM, _ := claimRes["ca_certificate_pem"].(string)
	if certPEM == "" || caPEM == "" {
		t.Fatalf("expected certificate_pem and ca_certificate_pem in claim response")
	}

	leafCert := parseLeafCertPEM(t, certPEM)
	expectedCN := tAlice.ID + ":esp32-mtls-01"
	if leafCert.Subject.CommonName != expectedCN {
		t.Fatalf("expected signed cert CN %q (ignoring spoofed CSR CN), got %q", expectedCN, leafCert.Subject.CommonName)
	}

	caCert := parseLeafCertPEM(t, caPEM)
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	if _, err := leafCert.Verify(x509.VerifyOptions{
		Roots:     pool,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}); err != nil {
		t.Fatalf("signed device cert failed CA verification: %v", err)
	}

	if prov.mtlsSyncCount != 1 || prov.syncCount != 0 {
		t.Fatalf("expected SyncDeviceMTLSClient=1 and password sync=0, got mtls=%d pw=%d", prov.mtlsSyncCount, prov.syncCount)
	}

	// 3. HTTP Telemetry Ingestion authenticated purely by mTLS PeerCertificate
	teleReq := httptest.NewRequest("POST", "/api/v1/devices/esp32-mtls-01/telemetry", bytes.NewBufferString(`{"temperature_c":22.8,"humidity_pct":49.0}`))
	teleReq.SetPathValue("id", "esp32-mtls-01")
	teleReq.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{leafCert}}
	teleRec := httptest.NewRecorder()
	api.IngestDeviceTelemetry(teleRec, teleReq)
	if teleRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for mTLS-authenticated telemetry, got %d: %s", teleRec.Code, teleRec.Body.String())
	}

	// Cross-device cert spoofing must fail with 403
	spoofReq := httptest.NewRequest("POST", "/api/v1/devices/other-device/telemetry", bytes.NewBufferString(`{"temperature_c":99.0}`))
	spoofReq.SetPathValue("id", "other-device")
	spoofReq.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{leafCert}}
	spoofRec := httptest.NewRecorder()
	api.IngestDeviceTelemetry(spoofRec, spoofReq)
	if spoofRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when device cert CN tries posting to another device_id, got %d", spoofRec.Code)
	}

	// 4. MQTT ingestion with REQUIRE_MQTT_DEVICE_TOKEN=true allows mTLS device without payload auth_token
	t.Setenv("REQUIRE_MQTT_DEVICE_TOKEN", "true")
	if err := api.ProcessTelemetryWithToken(tAlice.ID, "", "esp32-mtls-01", "", time.Now().UTC(), []byte(`{"temperature_c":23.0}`)); err != nil {
		t.Fatalf("expected mTLS device to ingest MQTT telemetry when REQUIRE_MQTT_DEVICE_TOKEN=true, got: %v", err)
	}

	// 5. Reusing exhausted single-use token must fail with 401
	reuseReq := httptest.NewRequest("POST", "/api/v1/devices/claim", bytes.NewBuffer(claimBody))
	reuseRec := httptest.NewRecorder()
	api.ClaimDevice(reuseRec, reuseReq)
	if reuseRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on reused single-use claim token, got %d", reuseRec.Code)
	}
}

func TestCertificateRenewalRevocationAndCRL(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")
	prov := &mockMTLSDynSecProvisioner{}
	api.SetMQTTPublisher(prov)

	tenantID := "bbbb2222-2222-2222-2222-222222222222"
	api.memTenants[tenantID] = models.Tenant{ID: tenantID, Name: "Cert Lab", Slug: "cert-lab", OwnerID: "usr-cert"}
	jwtTok, _, _ := api.GenerateJWT(models.User{ID: "usr-cert", Username: "certop", Role: "user"}, tenantID, time.Hour)

	// Create token & claim with CSR
	ptReq := httptest.NewRequest("POST", "/api/v1/devices/provision-tokens", bytes.NewBufferString(`{"tenant_id":"`+tenantID+`","max_uses":1}`))
	ptReq.Header.Set("Authorization", "Bearer "+jwtTok)
	ptRec := httptest.NewRecorder()
	api.CreateProvisioningToken(ptRec, ptReq)
	var ptRes map[string]interface{}
	_ = json.Unmarshal(ptRec.Body.Bytes(), &ptRes)
	claimTok := ptRes["provisioning_token"].(string)

	_, csr1 := generateTestECDSACSR(t, "node-1")
	cBody, _ := json.Marshal(map[string]string{"claim_token": claimTok, "device_id": "esp32-cert-01", "hardware_id": "11:22:33:44:55:66", "csr_pem": csr1})
	cReq := httptest.NewRequest("POST", "/api/v1/devices/claim", bytes.NewBuffer(cBody))
	cRec := httptest.NewRecorder()
	api.ClaimDevice(cRec, cReq)
	if cRec.Code != http.StatusCreated {
		t.Fatalf("claim failed: %d %s", cRec.Code, cRec.Body.String())
	}
	var cRes map[string]interface{}
	_ = json.Unmarshal(cRec.Body.Bytes(), &cRes)
	cert1 := parseLeafCertPEM(t, cRes["certificate_pem"].(string))
	serial1 := cRes["cert_serial"].(string)

	// Renew cert using active mTLS cert + new CSR
	_, csr2 := generateTestECDSACSR(t, "node-1-renewed")
	renBody, _ := json.Marshal(map[string]string{"tenant_id": tenantID, "device_id": "esp32-cert-01", "csr_pem": csr2})
	renReq := httptest.NewRequest("POST", "/api/v1/devices/renew-cert", bytes.NewBuffer(renBody))
	renReq.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert1}}
	renRec := httptest.NewRecorder()
	api.RenewDeviceCertificate(renRec, renReq)
	if renRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on RenewDeviceCertificate, got %d: %s", renRec.Code, renRec.Body.String())
	}
	var renRes map[string]interface{}
	_ = json.Unmarshal(renRec.Body.Bytes(), &renRes)
	cert2 := parseLeafCertPEM(t, renRes["certificate_pem"].(string))
	if cert2.SerialNumber.Cmp(cert1.SerialNumber) == 0 {
		t.Fatalf("expected renewed cert to have a distinct serial number")
	}

	// Revoke cert1
	revReq := httptest.NewRequest("POST", "/api/v1/devices/esp32-cert-01/certificates/"+serial1+"/revoke?tenant_id="+tenantID, bytes.NewBufferString(`{"reason":"rotated"}`))
	revReq.SetPathValue("id", "esp32-cert-01")
	revReq.SetPathValue("serial", serial1)
	revReq.Header.Set("Authorization", "Bearer "+jwtTok)
	revRec := httptest.NewRecorder()
	api.RevokeDeviceCertificate(revRec, revReq)
	if revRec.Code != http.StatusOK {
		t.Fatalf("expected 200 revoking cert, got %d: %s", revRec.Code, revRec.Body.String())
	}

	// Revoked cert1 must now be rejected on telemetry, while cert2 still works
	badReq := httptest.NewRequest("POST", "/api/v1/devices/esp32-cert-01/telemetry", bytes.NewBufferString(`{"temperature_c":20.0}`))
	badReq.SetPathValue("id", "esp32-cert-01")
	badReq.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert1}}
	badRec := httptest.NewRecorder()
	api.IngestDeviceTelemetry(badRec, badReq)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for revoked cert1, got %d: %s", badRec.Code, badRec.Body.String())
	}

	okReq := httptest.NewRequest("POST", "/api/v1/devices/esp32-cert-01/telemetry", bytes.NewBufferString(`{"temperature_c":21.0}`))
	okReq.SetPathValue("id", "esp32-cert-01")
	okReq.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert2}}
	okRec := httptest.NewRecorder()
	api.IngestDeviceTelemetry(okRec, okReq)
	if okRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for renewed active cert2, got %d: %s", okRec.Code, okRec.Body.String())
	}

	// CRL endpoint contains cert1's serial
	crlReq := httptest.NewRequest("GET", "/api/v1/provisioning/crl.pem", nil)
	crlRec := httptest.NewRecorder()
	api.GetProvisioningCRL(crlRec, crlReq)
	if crlRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from CRL endpoint, got %d", crlRec.Code)
	}
	crlBlk, _ := pem.Decode(crlRec.Body.Bytes())
	if crlBlk == nil {
		t.Fatalf("expected PEM CRL block")
	}
	parsedCRL, err := x509.ParseRevocationList(crlBlk.Bytes)
	if err != nil {
		t.Fatalf("failed parsing generated CRL: %v", err)
	}
	foundRevoked := false
	for _, entry := range parsedCRL.RevokedCertificateEntries {
		if entry.SerialNumber.Cmp(cert1.SerialNumber) == 0 {
			foundRevoked = true
			break
		}
	}
	if !foundRevoked {
		t.Fatalf("expected revoked certificate serial in generated CRL")
	}
}

func TestDeviceQuarantineRevokeAndRestorePreservesTelemetry(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")
	prov := &mockMTLSDynSecProvisioner{}
	api.SetMQTTPublisher(prov)

	tenantID := "a0000000-0000-0000-0000-000000000001"
	devID := "esp32-quarantine-01"
	tok := provisionTestDevice(t, api, tenantID, devID)

	// 1. Ingest telemetry while active
	ing1 := httptest.NewRequest("POST", "/api/v1/devices/"+devID+"/telemetry", bytes.NewBufferString(`{"temperature_c":25.5}`))
	ing1.SetPathValue("id", devID)
	ing1.Header.Set("X-Device-Token", tok)
	rec1 := httptest.NewRecorder()
	api.IngestDeviceTelemetry(rec1, ing1)
	if rec1.Code != http.StatusCreated {
		t.Fatalf("expected 201 before revoke, got %d", rec1.Code)
	}

	// 2. Revoke / quarantine device
	revReq := httptest.NewRequest("POST", "/api/v1/devices/"+devID+"/revoke", bytes.NewBufferString(`{"reason":"suspected tampering"}`))
	revReq.SetPathValue("id", devID)
	revReq.Header.Set("X-API-Key", api.AdminAPIKey)
	revRec := httptest.NewRecorder()
	api.RevokeDevice(revRec, revReq)
	if revRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on RevokeDevice, got %d: %s", revRec.Code, revRec.Body.String())
	}
	if prov.disableCount != 1 {
		t.Fatalf("expected DisableDeviceCredentials called once, got %d", prov.disableCount)
	}

	// 3. Telemetry ingestion and OTA downloads are blocked while revoked
	ing2 := httptest.NewRequest("POST", "/api/v1/devices/"+devID+"/telemetry", bytes.NewBufferString(`{"temperature_c":99.0}`))
	ing2.SetPathValue("id", devID)
	ing2.Header.Set("X-Device-Token", tok)
	rec2 := httptest.NewRecorder()
	api.IngestDeviceTelemetry(rec2, ing2)
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on telemetry from revoked device, got %d", rec2.Code)
	}

	if err := api.ProcessTelemetryWithToken(tenantID, "", devID, tok, time.Now().UTC(), []byte(`{"temperature_c":99.0}`)); err == nil {
		t.Fatalf("expected MQTT telemetry from revoked device to be rejected")
	}

	// 4. Historical telemetry MUST be preserved
	histReq := httptest.NewRequest("GET", "/api/v1/devices/"+devID+"/telemetry/history", nil)
	histReq.SetPathValue("id", devID)
	histReq.Header.Set("X-API-Key", api.AdminAPIKey)
	histRec := httptest.NewRecorder()
	api.GetTelemetryHistory(histRec, histReq)
	if histRec.Code != http.StatusOK || !strings.Contains(histRec.Body.String(), "25.5") {
		t.Fatalf("expected historical telemetry to be preserved after quarantine, got %d: %s", histRec.Code, histRec.Body.String())
	}

	// 5. Restore device
	restReq := httptest.NewRequest("POST", "/api/v1/devices/"+devID+"/restore", nil)
	restReq.SetPathValue("id", devID)
	restReq.Header.Set("X-API-Key", api.AdminAPIKey)
	restRec := httptest.NewRecorder()
	api.RestoreDevice(restRec, restReq)
	if restRec.Code != http.StatusOK || prov.enableCount != 1 {
		t.Fatalf("expected 200 and EnableDeviceCredentials=1, got code=%d enable=%d", restRec.Code, prov.enableCount)
	}
}

func TestStrictAllowReclaimAndCreateDeviceConflict(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")
	tenantID := "a0000000-0000-0000-0000-000000000001"

	// 1. Duplicate CreateDevice must return 409 Conflict instead of overwriting credentials
	_ = provisionTestDevice(t, api, tenantID, "dup-node-01")
	dupReq := httptest.NewRequest("POST", "/api/v1/devices", bytes.NewBufferString(`{"device_id":"dup-node-01","tenant_id":"`+tenantID+`"}`))
	dupReq.Header.Set("X-API-Key", api.AdminAPIKey)
	dupRec := httptest.NewRecorder()
	api.CreateDevice(dupRec, dupReq)
	if dupRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on duplicate CreateDevice, got %d: %s", dupRec.Code, dupRec.Body.String())
	}

	// 2. Token with allow_reclaim=false must block same-hardware re-claim without burning token uses
	ptReq := httptest.NewRequest("POST", "/api/v1/devices/provision-tokens", bytes.NewBufferString(`{"tenant_id":"`+tenantID+`","max_uses":2,"allow_reclaim":false}`))
	ptReq.Header.Set("X-API-Key", api.AdminAPIKey)
	ptRec := httptest.NewRecorder()
	api.CreateProvisioningToken(ptRec, ptReq)
	var ptRes map[string]interface{}
	_ = json.Unmarshal(ptRec.Body.Bytes(), &ptRes)
	claimTok := ptRes["provisioning_token"].(string)

	c1 := httptest.NewRequest("POST", "/api/v1/devices/claim", bytes.NewBufferString(`{"claim_token":"`+claimTok+`","device_id":"strict-slot-01","hardware_id":"AA:11:22:33:44:55"}`))
	r1 := httptest.NewRecorder()
	api.ClaimDevice(r1, c1)
	if r1.Code != http.StatusCreated {
		t.Fatalf("expected 201 on initial claim, got %d", r1.Code)
	}

	// Even same hardware_id cannot re-claim strict-slot-01
	c2 := httptest.NewRequest("POST", "/api/v1/devices/claim", bytes.NewBufferString(`{"claim_token":"`+claimTok+`","device_id":"strict-slot-01","hardware_id":"AA:11:22:33:44:55"}`))
	r2 := httptest.NewRecorder()
	api.ClaimDevice(r2, c2)
	if r2.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on re-claim with allow_reclaim=false, got %d", r2.Code)
	}

	// Use #2 must NOT have been burned by the failed 409 attempt, so a different device can still claim!
	c3 := httptest.NewRequest("POST", "/api/v1/devices/claim", bytes.NewBufferString(`{"claim_token":"`+claimTok+`","device_id":"strict-slot-02","hardware_id":"AA:11:22:33:44:66"}`))
	r3 := httptest.NewRecorder()
	api.ClaimDevice(r3, c3)
	if r3.Code != http.StatusCreated {
		t.Fatalf("expected 201 for unused second slot after failed 409, got %d: %s", r3.Code, r3.Body.String())
	}
}

func TestProvisioningModeRollbackSwitch(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")
	tenantID := "a0000000-0000-0000-0000-000000000001"

	// 1. Switch to token_only (classic mode rollback)
	api.SetProvisioningSecurityMode(ProvisioningModeTokenOnly)
	ptReq := httptest.NewRequest("POST", "/api/v1/devices/provision-tokens", bytes.NewBufferString(`{"tenant_id":"`+tenantID+`","max_uses":2}`))
	ptReq.Header.Set("X-API-Key", api.AdminAPIKey)
	ptRec := httptest.NewRecorder()
	api.CreateProvisioningToken(ptRec, ptReq)
	var ptRes map[string]interface{}
	_ = json.Unmarshal(ptRec.Body.Bytes(), &ptRes)
	tok := ptRes["provisioning_token"].(string)

	_, csr := generateTestECDSACSR(t, "rollback-node")
	csrBody, _ := json.Marshal(map[string]string{"claim_token": tok, "hardware_id": "22:33:44:55:66:77", "csr_pem": csr})
	csrReq := httptest.NewRequest("POST", "/api/v1/devices/claim", bytes.NewBuffer(csrBody))
	csrRec := httptest.NewRecorder()
	api.ClaimDevice(csrRec, csrReq)
	if csrRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting CSR in token_only mode, got %d", csrRec.Code)
	}

	// Classic token claim still works cleanly
	classicReq := httptest.NewRequest("POST", "/api/v1/devices/claim", bytes.NewBufferString(`{"claim_token":"`+tok+`","hardware_id":"22:33:44:55:66:77"}`))
	classicRec := httptest.NewRecorder()
	api.ClaimDevice(classicRec, classicReq)
	if classicRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for classic token claim in token_only mode, got %d: %s", classicRec.Code, classicRec.Body.String())
	}

	// 2. Switch to mtls_strict -> rejects claims without csr_pem
	api.SetProvisioningSecurityMode(ProvisioningModeMTLSStrict)
	noCSRReq := httptest.NewRequest("POST", "/api/v1/devices/claim", bytes.NewBufferString(`{"claim_token":"`+tok+`","hardware_id":"22:33:44:55:66:88"}`))
	noCSRRec := httptest.NewRecorder()
	api.ClaimDevice(noCSRRec, noCSRReq)
	if noCSRRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting passwordless token claim in mtls_strict mode, got %d", noCSRRec.Code)
	}
}

func TestTrustedProxyClientIPAndKeySeparation(t *testing.T) {
	api := NewAPIHandler(nil, "test_secret_key")

	// Untrusted RemoteAddr cannot spoof X-Forwarded-For
	untrustedReq := httptest.NewRequest("POST", "/api/v1/devices/claim", nil)
	untrustedReq.RemoteAddr = "203.0.113.50:54321"
	untrustedReq.Header.Set("X-Forwarded-For", "10.0.0.99")
	if got := api.resolveClientIP(untrustedReq); got != "203.0.113.50" {
		t.Fatalf("expected untrusted proxy to ignore X-Forwarded-For and return 203.0.113.50, got %q", got)
	}

	// Trusted proxy CIDR honors X-Forwarded-For
	api.trustedProxyCIDRs = parseTrustedProxies("172.16.0.0/12")
	trustedReq := httptest.NewRequest("POST", "/api/v1/devices/claim", nil)
	trustedReq.RemoteAddr = "172.18.0.5:443"
	trustedReq.Header.Set("X-Forwarded-For", "198.51.100.42, 172.18.0.5")
	if got := api.resolveClientIP(trustedReq); got != "198.51.100.42" {
		t.Fatalf("expected trusted proxy to resolve client IP 198.51.100.42, got %q", got)
	}

	// Dedicated DEVICE_TOKEN_ENC_KEY isolates token encryption from JWTSecret while supporting legacy decryption fallback
	legacyEnc := api.encryptDeviceToken("dev_tok_legacy_123")
	api.deviceTokenEncKey = "separate_device_enc_key_32_bytes_!!"
	if dec, err := api.decryptDeviceToken(legacyEnc); err != nil || dec != "dev_tok_legacy_123" {
		t.Fatalf("expected legacy JWT-encrypted token to remain decryptable via fallback, got %q (err=%v)", dec, err)
	}
	newEnc := api.encryptDeviceToken("dev_tok_new_456")
	api.JWTSecret = "rotated_jwt_secret_key_that_changed"
	if dec, err := api.decryptDeviceToken(newEnc); err != nil || dec != "dev_tok_new_456" {
		t.Fatalf("expected token encrypted with DEVICE_TOKEN_ENC_KEY to survive JWT_SECRET rotation, got %q (err=%v)", dec, err)
	}
}
