package handlers

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"iot-backend/backend/models"
)

const (
	ProvisioningModeHybrid     = "hybrid"
	ProvisioningModeTokenOnly  = "token_only"
	ProvisioningModeMTLSStrict = "mtls_strict"
)

func normalizeProvisioningMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ProvisioningModeTokenOnly, "token", "classic":
		return ProvisioningModeTokenOnly
	case ProvisioningModeMTLSStrict, "mtls", "strict":
		return ProvisioningModeMTLSStrict
	default:
		return ProvisioningModeHybrid
	}
}

// SetProvisioningSecurityMode switches between "hybrid" (token + mTLS CSR), "token_only" (classic), and "mtls_strict".
func (h *APIHandler) SetProvisioningSecurityMode(mode string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.provisioningMode = normalizeProvisioningMode(mode)
}

// GetProvisioningSecurityMode returns the active provisioning security mode.
func (h *APIHandler) GetProvisioningSecurityMode() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.provisioningMode == "" {
		return ProvisioningModeHybrid
	}
	return h.provisioningMode
}

// SetDeviceCADir sets the directory used to persist the auto-generated Device Root CA and CRL.
func (h *APIHandler) SetDeviceCADir(dir string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.deviceCADir = strings.TrimSpace(dir)
}

// SetDeviceCA configures an explicit PEM-encoded CA certificate and ECDSA private key (e.g. in tests or from secrets).
func (h *APIHandler) SetDeviceCA(certPEM, keyPEM string) error {
	cert, key, err := parseDeviceCAPEM(certPEM, keyPEM)
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.deviceCACert = cert
	h.deviceCAKey = key
	h.deviceCACertPEM = certPEM
	h.deviceCAKeyPEM = keyPEM
	h.mu.Unlock()
	return nil
}

func parseTrustedProxies(raw string) []*net.IPNet {
	var nets []*net.IPNet
	for _, entry := range strings.Split(raw, ",") {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			continue
		}
		if !strings.Contains(trimmed, "/") {
			if ip := net.ParseIP(trimmed); ip != nil {
				bits := 32
				if ip.To4() == nil {
					bits = 128
				}
				trimmed = fmt.Sprintf("%s/%d", ip.String(), bits)
			}
		}
		if _, cidr, err := net.ParseCIDR(trimmed); err == nil {
			nets = append(nets, cidr)
		}
	}
	return nets
}

func extractRemoteHost(remoteAddr string) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(remoteAddr))
	if err == nil {
		return strings.TrimSpace(host)
	}
	return strings.TrimSpace(remoteAddr)
}

func (h *APIHandler) isTrustedProxyRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	h.mu.RLock()
	cidrs := h.trustedProxyCIDRs
	h.mu.RUnlock()
	if len(cidrs) == 0 {
		return false
	}
	ip := net.ParseIP(extractRemoteHost(r.RemoteAddr))
	if ip == nil {
		return false
	}
	for _, cidr := range cidrs {
		if cidr.Contains(ip) {
			return true
		}
	}
	return false
}

func (h *APIHandler) checkClaimRateLimit(r *http.Request) bool {
	clientIP := h.resolveClientIP(r)
	h.mu.RLock()
	rc := h.redisCache
	h.mu.RUnlock()
	if rc != nil && rc.IsConnected() {
		allowed, _, err := rc.CheckRateLimit("claim:"+clientIP, 30, 1*time.Minute)
		if err == nil {
			return allowed
		}
	}
	if h.claimLimiter != nil {
		return h.claimLimiter.allow(clientIP)
	}
	return true
}

func parseDeviceCAPEM(certPEM, keyPEM string) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	cBlock, _ := pem.Decode([]byte(strings.TrimSpace(certPEM)))
	if cBlock == nil {
		return nil, nil, fmt.Errorf("invalid CA certificate PEM")
	}
	cert, err := x509.ParseCertificate(cBlock.Bytes)
	if err != nil {
		return nil, nil, fmt.Errorf("failed parsing CA certificate: %w", err)
	}

	kBlock, _ := pem.Decode([]byte(strings.TrimSpace(keyPEM)))
	if kBlock == nil {
		return nil, nil, fmt.Errorf("invalid CA private key PEM")
	}

	var parsedKey interface{}
	if k, err := x509.ParseECPrivateKey(kBlock.Bytes); err == nil {
		parsedKey = k
	} else if k, err := x509.ParsePKCS8PrivateKey(kBlock.Bytes); err == nil {
		parsedKey = k
	} else {
		return nil, nil, fmt.Errorf("unsupported CA private key format (ECDSA P-256/P-384 expected)")
	}

	ecKey, ok := parsedKey.(*ecdsa.PrivateKey)
	if !ok {
		return nil, nil, fmt.Errorf("CA private key must be ECDSA")
	}
	return cert, ecKey, nil
}

func (h *APIHandler) ensureDeviceCA() (*x509.Certificate, *ecdsa.PrivateKey, string, error) {
	h.mu.RLock()
	if h.deviceCACert != nil && h.deviceCAKey != nil && h.deviceCACertPEM != "" {
		cert, key, pemStr := h.deviceCACert, h.deviceCAKey, h.deviceCACertPEM
		h.mu.RUnlock()
		return cert, key, pemStr, nil
	}
	certEnv := strings.TrimSpace(h.deviceCACertPEM)
	keyEnv := strings.TrimSpace(h.deviceCAKeyPEM)
	certFile := strings.TrimSpace(h.deviceCACertFile)
	keyFile := strings.TrimSpace(h.deviceCAKeyFile)
	caDir := strings.TrimSpace(h.deviceCADir)
	h.mu.RUnlock()

	// 1. Load from explicit PEM env vars if present
	if certEnv != "" && keyEnv != "" {
		cert, key, err := parseDeviceCAPEM(certEnv, keyEnv)
		if err != nil {
			return nil, nil, "", err
		}
		h.mu.Lock()
		h.deviceCACert, h.deviceCAKey = cert, key
		h.mu.Unlock()
		return cert, key, certEnv, nil
	}

	// 2. Determine file paths when configured
	if certFile == "" && caDir != "" {
		certFile = filepath.Join(caDir, "device-ca.crt")
	}
	if keyFile == "" && caDir != "" {
		keyFile = filepath.Join(caDir, "device-ca.key")
	}

	if certFile != "" && keyFile != "" {
		cBytes, cErr := os.ReadFile(certFile)
		kBytes, kErr := os.ReadFile(keyFile)
		if cErr == nil && kErr == nil {
			cert, key, err := parseDeviceCAPEM(string(cBytes), string(kBytes))
			if err != nil {
				return nil, nil, "", err
			}
			h.mu.Lock()
			h.deviceCACert = cert
			h.deviceCAKey = key
			h.deviceCACertPEM = string(cBytes)
			h.deviceCAKeyPEM = string(kBytes)
			h.mu.Unlock()
			return cert, key, string(cBytes), nil
		}
	}

	// 3. Generate a fresh ECDSA P-256 Device Root CA
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, "", fmt.Errorf("failed generating device CA key: %w", err)
	}
	serialBytes := make([]byte, 16)
	if _, err := rand.Read(serialBytes); err != nil {
		return nil, nil, "", fmt.Errorf("failed generating CA serial: %w", err)
	}
	serialNum := new(big.Int).SetBytes(serialBytes)
	if serialNum.Sign() <= 0 {
		serialNum.SetInt64(1)
	}

	now := time.Now().UTC()
	caTemplate := x509.Certificate{
		SerialNumber: serialNum,
		Subject: pkix.Name{
			CommonName:   "IoT Platform Device Root CA",
			Organization: []string{"IoT Platform"},
		},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            1,
	}

	derBytes, err := x509.CreateCertificate(rand.Reader, &caTemplate, &caTemplate, &priv.PublicKey, priv)
	if err != nil {
		return nil, nil, "", fmt.Errorf("failed creating device CA certificate: %w", err)
	}
	parsedCA, err := x509.ParseCertificate(derBytes)
	if err != nil {
		return nil, nil, "", err
	}
	caCertPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: derBytes}))
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return nil, nil, "", err
	}
	caKeyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))

	// Persist CA to disk when a path/dir was explicitly configured
	if certFile != "" && keyFile != "" {
		if mkErr := os.MkdirAll(filepath.Dir(certFile), 0700); mkErr == nil {
			_ = os.WriteFile(certFile, []byte(caCertPEM), 0644)
			_ = os.WriteFile(keyFile, []byte(caKeyPEM), 0600)
			log.Printf("[PKI] Initialized and persisted Device Root CA to %s", certFile)
		}
	}

	h.mu.Lock()
	h.deviceCACert = parsedCA
	h.deviceCAKey = priv
	h.deviceCACertPEM = caCertPEM
	h.deviceCAKeyPEM = caKeyPEM
	h.mu.Unlock()

	return parsedCA, priv, caCertPEM, nil
}

// ParseAndValidateCSR decodes a PEM-encoded PKCS#10 CSR, verifies its signature, and enforces minimum key strength.
func ParseAndValidateCSR(csrPEM string) (*x509.CertificateRequest, error) {
	block, _ := pem.Decode([]byte(strings.TrimSpace(csrPEM)))
	if block == nil || (block.Type != "CERTIFICATE REQUEST" && block.Type != "NEW CERTIFICATE REQUEST") {
		return nil, fmt.Errorf("csr_pem must be a valid PEM-encoded CERTIFICATE REQUEST")
	}
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("malformed CSR: %w", err)
	}
	if err := csr.CheckSignature(); err != nil {
		return nil, fmt.Errorf("CSR proof-of-possession signature verification failed: %w", err)
	}

	switch pub := csr.PublicKey.(type) {
	case *ecdsa.PublicKey:
		if pub.Curve.Params().BitSize < 256 {
			return nil, fmt.Errorf("ECDSA key strength too weak (%d bits; minimum 256 bits required)", pub.Curve.Params().BitSize)
		}
	case ed25519.PublicKey:
		// Strong modern asymmetric key
	case *rsa.PublicKey:
		if pub.N.BitLen() < 2048 {
			return nil, fmt.Errorf("RSA key strength too weak (%d bits; minimum 2048 bits required)", pub.N.BitLen())
		}
	default:
		return nil, fmt.Errorf("unsupported CSR public key algorithm")
	}
	return csr, nil
}

func (h *APIHandler) issueDeviceCertificate(tenantID, deviceID string, csr *x509.CertificateRequest) (*models.DeviceCertificate, string, error) {
	caCert, caKey, caCertPEM, err := h.ensureDeviceCA()
	if err != nil {
		return nil, "", err
	}

	serialBytes := make([]byte, 16)
	if _, err := rand.Read(serialBytes); err != nil {
		return nil, "", fmt.Errorf("failed generating certificate serial: %w", err)
	}
	serialBytes[0] &= 0x7f // ensure positive ASN.1 integer
	serialNum := new(big.Int).SetBytes(serialBytes)
	if serialNum.Sign() <= 0 {
		serialNum.SetInt64(1)
	}
	serialHex := strings.ToLower(hex.EncodeToString(serialBytes))

	h.mu.RLock()
	ttlDays := h.deviceCertTTLDays
	h.mu.RUnlock()
	if ttlDays <= 0 {
		ttlDays = 90
	}

	now := time.Now().UTC()
	subjectCN := fmt.Sprintf("%s:%s", tenantID, deviceID)
	spkiBytes, _ := x509.MarshalPKIXPublicKey(csr.PublicKey)
	skidSum := sha256.Sum256(spkiBytes)

	leafTmpl := x509.Certificate{
		SerialNumber: serialNum,
		Subject: pkix.Name{
			CommonName:   subjectCN,
			Organization: []string{tenantID},
		},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.AddDate(0, 0, ttlDays),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		IsCA:                  false,
		SubjectKeyId:          skidSum[:20],
	}

	certDER, err := x509.CreateCertificate(rand.Reader, &leafTmpl, caCert, csr.PublicKey, caKey)
	if err != nil {
		return nil, "", fmt.Errorf("failed signing device client certificate: %w", err)
	}

	certPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER}))
	fpSum := sha256.Sum256(certDER)
	fingerprint := hex.EncodeToString(fpSum[:])

	idBytes := make([]byte, 6)
	_, _ = rand.Read(idBytes)

	rec := &models.DeviceCertificate{
		ID:                "cert-" + hex.EncodeToString(idBytes),
		TenantID:          tenantID,
		DeviceID:          deviceID,
		SerialNumber:      serialHex,
		FingerprintSHA256: fingerprint,
		SubjectCN:         subjectCN,
		CertPEM:           certPEM,
		Status:            "ACTIVE",
		NotBefore:         leafTmpl.NotBefore,
		NotAfter:          leafTmpl.NotAfter,
		CreatedAt:         now,
	}

	if h.isDBReady() {
		_, err := h.DB.Exec(`
			INSERT INTO device_certificates (id, tenant_id, device_id, serial_number, fingerprint_sha256, subject_cn, cert_pem, status, not_before, not_after, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, 'ACTIVE', $8, $9, $10);
		`, rec.ID, rec.TenantID, rec.DeviceID, rec.SerialNumber, rec.FingerprintSHA256, rec.SubjectCN, rec.CertPEM, rec.NotBefore, rec.NotAfter, rec.CreatedAt)
		if err != nil {
			return nil, "", fmt.Errorf("failed storing issued device certificate: %w", err)
		}
	}

	h.mu.Lock()
	h.memDeviceCerts[rec.SerialNumber] = *rec
	h.mu.Unlock()

	return rec, caCertPEM, nil
}

func (h *APIHandler) recordProvisioningAudit(tenantID, deviceID, eventType, actor, clientIP, hardwareID string, details map[string]interface{}) {
	if details == nil {
		details = map[string]interface{}{}
	}
	detailsJSON, _ := json.Marshal(details)
	idBytes := make([]byte, 6)
	_, _ = rand.Read(idBytes)
	now := time.Now().UTC()

	evt := models.ProvisioningAuditEvent{
		ID:         "pa-" + hex.EncodeToString(idBytes),
		TenantID:   strings.TrimSpace(tenantID),
		DeviceID:   strings.TrimSpace(deviceID),
		EventType:  eventType,
		Actor:      strings.TrimSpace(actor),
		ClientIP:   strings.TrimSpace(clientIP),
		HardwareID: strings.TrimSpace(hardwareID),
		Details:    detailsJSON,
		CreatedAt:  now,
	}

	if h.isDBReady() {
		_, _ = h.DB.Exec(`
			INSERT INTO provisioning_audit_logs (id, tenant_id, device_id, event_type, actor, client_ip, hardware_id, details, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);
		`, evt.ID, evt.TenantID, evt.DeviceID, evt.EventType, evt.Actor, evt.ClientIP, evt.HardwareID, string(evt.Details), evt.CreatedAt)
	}

	h.mu.Lock()
	h.memProvAudit = append([]models.ProvisioningAuditEvent{evt}, h.memProvAudit...)
	if len(h.memProvAudit) > 500 {
		h.memProvAudit = h.memProvAudit[:500]
	}
	h.mu.Unlock()
}

func (h *APIHandler) syncDeviceMTLSIdentity(tenantID, deviceID string) {
	h.mu.RLock()
	pub := h.mqttPub
	h.mu.RUnlock()
	if mtlsProv, ok := pub.(MTLSProvisioner); ok {
		if err := mtlsProv.SyncDeviceMTLSClient(tenantID, deviceID); err != nil {
			log.Printf("[MQTT DYNSEC] Failed syncing mTLS identity for %s/%s: %v", tenantID, deviceID, err)
		}
	}
}

func (h *APIHandler) disableDeviceMQTTCredentials(tenantID, deviceID string) {
	h.mu.RLock()
	pub := h.mqttPub
	h.mu.RUnlock()
	if mtlsProv, ok := pub.(MTLSProvisioner); ok {
		if err := mtlsProv.DisableDeviceCredentials(tenantID, deviceID); err != nil {
			log.Printf("[MQTT DYNSEC] Failed disabling client %s/%s: %v", tenantID, deviceID, err)
		}
	} else {
		h.revokeDeviceMQTTCredentials(tenantID, deviceID)
	}
}

func (h *APIHandler) enableDeviceMQTTCredentials(tenantID, deviceID string) {
	h.mu.RLock()
	pub := h.mqttPub
	h.mu.RUnlock()
	if mtlsProv, ok := pub.(MTLSProvisioner); ok {
		if err := mtlsProv.EnableDeviceCredentials(tenantID, deviceID); err != nil {
			log.Printf("[MQTT DYNSEC] Failed enabling client %s/%s: %v", tenantID, deviceID, err)
		}
	}
}

// ReconcileMQTTDynamicSecurity synchronizes all registered devices (token, mTLS, and revoked) to Mosquitto DynSec.
func (h *APIHandler) ReconcileMQTTDynamicSecurity() {
	h.mu.RLock()
	pub := h.mqttPub
	h.mu.RUnlock()
	if pub == nil {
		return
	}

	type devSyncEntry struct {
		tenantID     string
		deviceID     string
		authMode     string
		authTokenEnc string
		revoked      bool
	}
	entries := make([]devSyncEntry, 0)

	if h.isDBReady() {
		rows, err := h.DB.Query(`
			SELECT tenant_id::text, device_id, COALESCE(auth_mode, 'token'), COALESCE(auth_token_enc, ''), revoked_at IS NOT NULL OR status = 'revoked'
			FROM devices;
		`)
		if err == nil {
			for rows.Next() {
				var e devSyncEntry
				if scanErr := rows.Scan(&e.tenantID, &e.deviceID, &e.authMode, &e.authTokenEnc, &e.revoked); scanErr == nil {
					entries = append(entries, e)
				}
			}
			_ = rows.Close()
		}
	} else {
		h.mu.RLock()
		for _, d := range h.memDevices {
			entries = append(entries, devSyncEntry{
				tenantID:     d.TenantID,
				deviceID:     d.DeviceID,
				authMode:     d.AuthMode,
				authTokenEnc: d.AuthTokenEnc,
				revoked:      d.RevokedAt != nil || strings.EqualFold(d.Status, "revoked"),
			})
		}
		h.mu.RUnlock()
	}

	for _, e := range entries {
		if e.revoked {
			h.disableDeviceMQTTCredentials(e.tenantID, e.deviceID)
			continue
		}
		if strings.EqualFold(e.authMode, "mtls") {
			h.syncDeviceMTLSIdentity(e.tenantID, e.deviceID)
			continue
		}
		if e.authTokenEnc != "" {
			if rawTok, err := h.decryptDeviceToken(e.authTokenEnc); err == nil && rawTok != "" {
				h.syncDeviceMQTTCredentials(e.tenantID, e.deviceID, rawTok)
			}
		}
	}
	if len(entries) > 0 {
		log.Printf("[MQTT DYNSEC] Reconciled %d device identities with Mosquitto Dynamic Security", len(entries))
	}
}

func (h *APIHandler) isCertificateRevokedOrUnknown(tenantID, deviceID, fingerprintSHA256 string) bool {
	if h.isDBReady() {
		var status string
		err := h.DB.QueryRow(`
			SELECT status FROM device_certificates
			WHERE tenant_id::text = $1 AND device_id = $2 AND fingerprint_sha256 = $3
			LIMIT 1;
		`, tenantID, deviceID, fingerprintSHA256).Scan(&status)
		if err != nil {
			// If cert was created outside DB before connect or DB lacks row, check memory; otherwise reject unknown/revoked
			h.mu.RLock()
			defer h.mu.RUnlock()
			for _, c := range h.memDeviceCerts {
				if c.TenantID == tenantID && c.DeviceID == deviceID && c.FingerprintSHA256 == fingerprintSHA256 {
					return c.Status != "ACTIVE" || time.Now().UTC().After(c.NotAfter)
				}
			}
			return true
		}
		return status != "ACTIVE"
	}

	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, c := range h.memDeviceCerts {
		if c.TenantID == tenantID && c.DeviceID == deviceID && c.FingerprintSHA256 == fingerprintSHA256 {
			return c.Status != "ACTIVE" || time.Now().UTC().After(c.NotAfter)
		}
	}
	return true
}

func parseLeafCertFromProxyHeader(rawHeader string) (*x509.Certificate, error) {
	raw := strings.TrimSpace(rawHeader)
	if raw == "" {
		return nil, fmt.Errorf("empty client certificate header")
	}
	if unescaped, err := url.QueryUnescape(raw); err == nil && strings.Contains(unescaped, "BEGIN CERTIFICATE") {
		raw = unescaped
	}
	block, _ := pem.Decode([]byte(raw))
	if block == nil {
		return nil, fmt.Errorf("invalid proxy client certificate PEM")
	}
	return x509.ParseCertificate(block.Bytes)
}

func parseCNFromDN(dn string) string {
	for _, part := range strings.Split(dn, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) == 2 && strings.EqualFold(strings.TrimSpace(kv[0]), "CN") {
			return strings.TrimSpace(kv[1])
		}
	}
	return ""
}

func (h *APIHandler) authenticateDeviceCertRequest(r *http.Request, tenantHint, deviceID string) (*models.Device, int, string, bool) {
	var leafCert *x509.Certificate

	// 1. Direct mTLS termination on the Go server
	if r.TLS != nil && len(r.TLS.PeerCertificates) > 0 {
		caCert, _, _, err := h.ensureDeviceCA()
		if err != nil {
			return nil, http.StatusInternalServerError, "Device CA unavailable", true
		}
		pool := x509.NewCertPool()
		pool.AddCert(caCert)
		interPool := x509.NewCertPool()
		for _, ic := range r.TLS.PeerCertificates[1:] {
			interPool.AddCert(ic)
		}
		opts := x509.VerifyOptions{
			Roots:         pool,
			Intermediates: interPool,
			KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		}
		if _, err := r.TLS.PeerCertificates[0].Verify(opts); err != nil {
			return nil, http.StatusUnauthorized, "Unauthorized: invalid or untrusted device client certificate", true
		}
		leafCert = r.TLS.PeerCertificates[0]
	} else if h.isTrustedProxyRequest(r) && strings.EqualFold(strings.TrimSpace(r.Header.Get("X-SSL-Client-Verify")), "SUCCESS") {
		// 2. Trusted reverse proxy (Nginx) verified mTLS certificate
		if certHdr := r.Header.Get("X-SSL-Client-Cert"); certHdr != "" {
			parsed, err := parseLeafCertFromProxyHeader(certHdr)
			if err != nil {
				return nil, http.StatusUnauthorized, "Unauthorized: malformed forwarded client certificate", true
			}
			caCert, _, _, err := h.ensureDeviceCA()
			if err != nil {
				return nil, http.StatusInternalServerError, "Device CA unavailable", true
			}
			pool := x509.NewCertPool()
			pool.AddCert(caCert)
			if _, err := parsed.Verify(x509.VerifyOptions{
				Roots:     pool,
				KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
			}); err != nil {
				return nil, http.StatusUnauthorized, "Unauthorized: forwarded client certificate failed CA verification", true
			}
			leafCert = parsed
		} else if dn := r.Header.Get("X-SSL-Client-S-DN"); dn != "" {
			cn := parseCNFromDN(dn)
			parts := strings.SplitN(cn, ":", 2)
			if len(parts) != 2 {
				return nil, http.StatusUnauthorized, "Unauthorized: invalid client certificate CommonName", true
			}
			certTenant, certDev := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
			if deviceID != "" && certDev != deviceID {
				return nil, http.StatusForbidden, "Forbidden: certificate identity does not match target device", true
			}
			if tenantHint != "" && certTenant != tenantHint {
				return nil, http.StatusForbidden, "Forbidden: certificate workspace does not match target tenant", true
			}
			dev, err := h.resolveDeviceForTenant(certTenant, certDev)
			if err != nil {
				return nil, http.StatusUnauthorized, "Unauthorized: device is not provisioned", true
			}
			if dev.RevokedAt != nil || strings.EqualFold(dev.Status, "revoked") {
				return nil, http.StatusForbidden, "Forbidden: device provisioning has been revoked", true
			}
			return dev, http.StatusOK, "", true
		}
	}

	if leafCert == nil {
		return nil, 0, "", false
	}

	parts := strings.SplitN(strings.TrimSpace(leafCert.Subject.CommonName), ":", 2)
	if len(parts) != 2 {
		return nil, http.StatusUnauthorized, "Unauthorized: invalid device certificate CN format", true
	}
	certTenant := strings.TrimSpace(parts[0])
	certDev := strings.TrimSpace(parts[1])

	if deviceID != "" && certDev != deviceID {
		return nil, http.StatusForbidden, "Forbidden: certificate identity does not match target device", true
	}
	if tenantHint != "" && certTenant != tenantHint {
		return nil, http.StatusForbidden, "Forbidden: certificate workspace does not match target tenant", true
	}

	fpSum := sha256.Sum256(leafCert.Raw)
	fpHex := hex.EncodeToString(fpSum[:])
	if h.isCertificateRevokedOrUnknown(certTenant, certDev, fpHex) {
		return nil, http.StatusUnauthorized, "Unauthorized: device certificate has been revoked or is unknown", true
	}

	dev, err := h.resolveDeviceForTenant(certTenant, certDev)
	if err != nil {
		return nil, http.StatusUnauthorized, "Unauthorized: device is not provisioned", true
	}
	if dev.RevokedAt != nil || strings.EqualFold(dev.Status, "revoked") {
		return nil, http.StatusForbidden, "Forbidden: device provisioning has been revoked", true
	}
	return dev, http.StatusOK, "", true
}

func (h *APIHandler) buildCRLBytes() ([]byte, error) {
	caCert, caKey, _, err := h.ensureDeviceCA()
	if err != nil {
		return nil, err
	}

	revokedEntries := make([]x509.RevocationListEntry, 0)
	seenSerials := make(map[string]bool)

	if h.isDBReady() {
		rows, err := h.DB.Query(`
			SELECT serial_number, COALESCE(revoked_at, NOW())
			FROM device_certificates
			WHERE status = 'REVOKED';
		`)
		if err == nil {
			for rows.Next() {
				var serHex string
				var revAt time.Time
				if scanErr := rows.Scan(&serHex, &revAt); scanErr == nil {
					if sb, decErr := hex.DecodeString(serHex); decErr == nil {
						revokedEntries = append(revokedEntries, x509.RevocationListEntry{
							SerialNumber:   new(big.Int).SetBytes(sb),
							RevocationTime: revAt.UTC(),
						})
						seenSerials[serHex] = true
					}
				}
			}
			_ = rows.Close()
		}
	}

	h.mu.RLock()
	for _, c := range h.memDeviceCerts {
		if c.Status == "REVOKED" && !seenSerials[c.SerialNumber] {
			if sb, decErr := hex.DecodeString(c.SerialNumber); decErr == nil {
				revAt := time.Now().UTC()
				if c.RevokedAt != nil {
					revAt = c.RevokedAt.UTC()
				}
				revokedEntries = append(revokedEntries, x509.RevocationListEntry{
					SerialNumber:   new(big.Int).SetBytes(sb),
					RevocationTime: revAt,
				})
				seenSerials[c.SerialNumber] = true
			}
		}
	}
	crlFile := strings.TrimSpace(h.deviceCRLFile)
	caDir := strings.TrimSpace(h.deviceCADir)
	h.mu.RUnlock()

	now := time.Now().UTC()
	crlNum := big.NewInt(now.Unix())
	crlDER, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{
		RevokedCertificateEntries: revokedEntries,
		Number:                    crlNum,
		ThisUpdate:                now.Add(-1 * time.Minute),
		NextUpdate:                now.Add(24 * time.Hour),
	}, caCert, caKey)
	if err != nil {
		return nil, fmt.Errorf("failed generating CRL: %w", err)
	}

	crlPEM := pem.EncodeToMemory(&pem.Block{Type: "X509 CRL", Bytes: crlDER})
	if crlFile == "" && caDir != "" {
		crlFile = filepath.Join(caDir, "crl.pem")
	}
	if crlFile != "" {
		if mkErr := os.MkdirAll(filepath.Dir(crlFile), 0700); mkErr == nil {
			_ = os.WriteFile(crlFile, crlPEM, 0644)
		}
	}
	return crlPEM, nil
}

// GetProvisioningConfig handles GET /api/v1/provisioning/config
func (h *APIHandler) GetProvisioningConfig(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required")
		return
	}
	_, _, caPEM, err := h.ensureDeviceCA()
	caAvailable := err == nil && caPEM != ""
	var caFingerprint string
	if h.deviceCACert != nil {
		sum := sha256.Sum256(h.deviceCACert.Raw)
		caFingerprint = hex.EncodeToString(sum[:])
	}

	h.mu.RLock()
	ttlDays := h.deviceCertTTLDays
	h.mu.RUnlock()

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"provisioning_mode":    h.GetProvisioningSecurityMode(),
		"ca_available":         caAvailable,
		"ca_fingerprint":       caFingerprint,
		"cert_ttl_days":        ttlDays,
		"auto_provision":       h.isAutoProvisionEnabled(),
		"supports_csr_mtls":    h.GetProvisioningSecurityMode() != ProvisioningModeTokenOnly,
		"ca_download_url":      "/api/v1/provisioning/ca.crt",
		"crl_download_url":     "/api/v1/provisioning/crl.pem",
	})
}

// GetDeviceCACert handles GET /api/v1/provisioning/ca.crt
func (h *APIHandler) GetDeviceCACert(w http.ResponseWriter, r *http.Request) {
	_, _, caPEM, err := h.ensureDeviceCA()
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("Failed initializing Device CA: %v", err))
		return
	}
	w.Header().Set("Content-Type", "application/x-pem-file")
	w.Header().Set("Content-Disposition", `attachment; filename="device-ca.crt"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(caPEM))
}

// GetProvisioningCRL handles GET /api/v1/provisioning/crl.pem
func (h *APIHandler) GetProvisioningCRL(w http.ResponseWriter, r *http.Request) {
	crlPEM, err := h.buildCRLBytes()
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("Failed generating CRL: %v", err))
		return
	}
	w.Header().Set("Content-Type", "application/pkix-crl")
	w.Header().Set("Content-Disposition", `attachment; filename="crl.pem"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(crlPEM)
}

// RenewDeviceCertificate handles POST /api/v1/devices/renew-cert
// Authenticated devices (via active mTLS cert or device auth_token) can rotate their X.509 cert with a fresh CSR.
func (h *APIHandler) RenewDeviceCertificate(w http.ResponseWriter, r *http.Request) {
	if h.GetProvisioningSecurityMode() == ProvisioningModeTokenOnly {
		writeError(w, http.StatusBadRequest, "mTLS certificate renewal is disabled when PROVISIONING_SECURITY_MODE=token_only")
		return
	}

	var req struct {
		DeviceID string `json:"device_id"`
		TenantID string `json:"tenant_id"`
		CSRPEM   string `json:"csr_pem"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	if strings.TrimSpace(req.CSRPEM) == "" {
		writeError(w, http.StatusBadRequest, "csr_pem is required")
		return
	}

	dev, code, msg := h.authenticateDeviceRequest(r, strings.TrimSpace(req.TenantID), strings.TrimSpace(req.DeviceID))
	if code != http.StatusOK {
		writeError(w, code, msg)
		return
	}

	csr, err := ParseAndValidateCSR(req.CSRPEM)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	certRec, caCertPEM, err := h.issueDeviceCertificate(dev.TenantID, dev.DeviceID, csr)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("Failed renewing certificate: %v", err))
		return
	}

	now := time.Now().UTC()
	h.mu.Lock()
	k := deviceKey(dev.TenantID, dev.DeviceID)
	if memDev, ok := h.memDevices[k]; ok {
		memDev.AuthMode = "mtls"
		memDev.CertFingerprint = certRec.FingerprintSHA256
		exp := certRec.NotAfter
		memDev.CertExpiresAt = &exp
		memDev.UpdatedAt = now
		h.memDevices[k] = memDev
	}
	h.mu.Unlock()

	if h.isDBReady() {
		_, _ = h.DB.Exec(`UPDATE devices SET auth_mode = 'mtls', updated_at = NOW() WHERE tenant_id::text = $1 AND device_id = $2`, dev.TenantID, dev.DeviceID)
	}
	h.syncDeviceMTLSIdentity(dev.TenantID, dev.DeviceID)
	h.recordProvisioningAudit(dev.TenantID, dev.DeviceID, "device.cert_renewed", dev.DeviceID, h.resolveClientIP(r), "", map[string]interface{}{
		"serial_number": certRec.SerialNumber,
		"fingerprint":   certRec.FingerprintSHA256,
		"not_after":     certRec.NotAfter.Format(time.RFC3339),
	})

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":             "renewed",
		"tenant_id":          dev.TenantID,
		"device_id":          dev.DeviceID,
		"auth_mode":          "mtls",
		"certificate_pem":    certRec.CertPEM,
		"ca_certificate_pem": caCertPEM,
		"cert_serial":        certRec.SerialNumber,
		"cert_fingerprint":   certRec.FingerprintSHA256,
		"cert_expires_at":    certRec.NotAfter.Format(time.RFC3339),
	})
}

// ListDeviceCertificates handles GET /api/v1/devices/{id}/certificates
func (h *APIHandler) ListDeviceCertificates(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required")
		return
	}
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "Device ID is required")
		return
	}
	tenantHint := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	dev, code, msg := h.resolveDeviceForCaller(caller, tenantHint, id)
	if code != http.StatusOK {
		writeError(w, code, msg)
		return
	}

	certs := make([]models.DeviceCertificate, 0)
	if h.isDBReady() {
		rows, err := h.DB.Query(`
			SELECT id, tenant_id::text, device_id, serial_number, fingerprint_sha256, subject_cn, status, COALESCE(revoked_reason, ''), not_before, not_after, revoked_at, created_at
			FROM device_certificates
			WHERE tenant_id::text = $1 AND device_id = $2
			ORDER BY created_at DESC;
		`, dev.TenantID, dev.DeviceID)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var c models.DeviceCertificate
				var revAt sql.NullTime
				if scanErr := rows.Scan(&c.ID, &c.TenantID, &c.DeviceID, &c.SerialNumber, &c.FingerprintSHA256, &c.SubjectCN, &c.Status, &c.RevokedReason, &c.NotBefore, &c.NotAfter, &revAt, &c.CreatedAt); scanErr == nil {
					if revAt.Valid {
						t := revAt.Time
						c.RevokedAt = &t
					}
					certs = append(certs, c)
				}
			}
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"count":        len(certs),
				"certificates": certs,
			})
			return
		}
	}

	h.mu.RLock()
	for _, c := range h.memDeviceCerts {
		if c.TenantID == dev.TenantID && c.DeviceID == dev.DeviceID {
			copyC := c
			copyC.CertPEM = ""
			certs = append(certs, copyC)
		}
	}
	h.mu.RUnlock()
	sort.Slice(certs, func(i, j int) bool { return certs[i].CreatedAt.After(certs[j].CreatedAt) })

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"count":        len(certs),
		"certificates": certs,
	})
}

// RevokeDeviceCertificate handles POST /api/v1/devices/{id}/certificates/{serial}/revoke
func (h *APIHandler) RevokeDeviceCertificate(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required")
		return
	}
	id := r.PathValue("id")
	serial := strings.ToLower(strings.TrimSpace(r.PathValue("serial")))
	if id == "" || serial == "" {
		writeError(w, http.StatusBadRequest, "Device ID and certificate serial are required")
		return
	}
	tenantHint := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	dev, code, msg := h.resolveDeviceForCaller(caller, tenantHint, id)
	if code != http.StatusOK {
		writeError(w, code, msg)
		return
	}

	var req struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "Revoked by operator"
	}

	now := time.Now().UTC()
	updated := false
	if h.isDBReady() {
		res, err := h.DB.Exec(`
			UPDATE device_certificates
			SET status = 'REVOKED', revoked_reason = $1, revoked_at = $2
			WHERE tenant_id::text = $3 AND device_id = $4 AND serial_number = $5 AND status != 'REVOKED';
		`, reason, now, dev.TenantID, dev.DeviceID, serial)
		if err == nil {
			if aff, _ := res.RowsAffected(); aff > 0 {
				updated = true
			}
		}
	}

	h.mu.Lock()
	if c, ok := h.memDeviceCerts[serial]; ok && c.TenantID == dev.TenantID && c.DeviceID == dev.DeviceID {
		c.Status = "REVOKED"
		c.RevokedReason = reason
		c.RevokedAt = &now
		h.memDeviceCerts[serial] = c
		updated = true
	}
	h.mu.Unlock()

	if !updated {
		writeError(w, http.StatusNotFound, "Active certificate with matching serial not found for this device")
		return
	}

	_, _ = h.buildCRLBytes()
	h.recordProvisioningAudit(dev.TenantID, dev.DeviceID, "device.cert_revoked", caller.Username, h.resolveClientIP(r), "", map[string]interface{}{
		"serial_number": serial,
		"reason":        reason,
	})

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":        "success",
		"serial_number": serial,
		"message":       "Certificate revoked and CRL updated",
	})
}

// RevokeDevice handles POST /api/v1/devices/{id}/revoke
// Suspends device credentials, revokes active client certificates, and disables MQTT DynSec access without deleting telemetry.
func (h *APIHandler) RevokeDevice(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required")
		return
	}
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "Device ID is required")
		return
	}
	tenantHint := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	dev, code, msg := h.resolveDeviceForCaller(caller, tenantHint, id)
	if code != http.StatusOK {
		writeError(w, code, msg)
		return
	}

	var req struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "Quarantined / revoked by operator"
	}

	now := time.Now().UTC()
	if h.isDBReady() {
		_, _ = h.DB.Exec(`
			UPDATE devices
			SET status = 'revoked', revoked_at = $1, revoked_reason = $2, updated_at = $1
			WHERE tenant_id::text = $3 AND device_id = $4;
		`, now, reason, dev.TenantID, dev.DeviceID)
		_, _ = h.DB.Exec(`
			UPDATE device_certificates
			SET status = 'REVOKED', revoked_reason = $1, revoked_at = $2
			WHERE tenant_id::text = $3 AND device_id = $4 AND status = 'ACTIVE';
		`, reason, now, dev.TenantID, dev.DeviceID)
	}

	h.mu.Lock()
	k := deviceKey(dev.TenantID, dev.DeviceID)
	if memDev, ok := h.memDevices[k]; ok {
		memDev.Status = "revoked"
		memDev.RevokedAt = &now
		memDev.RevokedReason = reason
		memDev.UpdatedAt = now
		h.memDevices[k] = memDev
	} else {
		devCopy := *dev
		devCopy.Status = "revoked"
		devCopy.RevokedAt = &now
		devCopy.RevokedReason = reason
		devCopy.UpdatedAt = now
		h.memDevices[k] = devCopy
	}
	for ser, c := range h.memDeviceCerts {
		if c.TenantID == dev.TenantID && c.DeviceID == dev.DeviceID && c.Status == "ACTIVE" {
			c.Status = "REVOKED"
			c.RevokedReason = reason
			c.RevokedAt = &now
			h.memDeviceCerts[ser] = c
		}
	}
	h.mu.Unlock()

	_, _ = h.buildCRLBytes()
	h.disableDeviceMQTTCredentials(dev.TenantID, dev.DeviceID)
	h.recordProvisioningAudit(dev.TenantID, dev.DeviceID, "device.revoked", caller.Username, h.resolveClientIP(r), "", map[string]interface{}{
		"reason": reason,
	})

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":    "revoked",
		"device_id": dev.DeviceID,
		"tenant_id": dev.TenantID,
		"message":   "Device revoked and quarantined (historical telemetry preserved)",
	})
}

// RestoreDevice handles POST /api/v1/devices/{id}/restore
// Clears a device's revocation status and re-enables its DynSec MQTT client.
func (h *APIHandler) RestoreDevice(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required")
		return
	}
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "Device ID is required")
		return
	}
	tenantHint := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	dev, code, msg := h.resolveDeviceForCaller(caller, tenantHint, id)
	if code != http.StatusOK {
		writeError(w, code, msg)
		return
	}

	now := time.Now().UTC()
	if h.isDBReady() {
		_, _ = h.DB.Exec(`
			UPDATE devices
			SET status = 'offline', revoked_at = NULL, revoked_reason = '', updated_at = $1
			WHERE tenant_id::text = $2 AND device_id = $3;
		`, now, dev.TenantID, dev.DeviceID)
	}

	h.mu.Lock()
	k := deviceKey(dev.TenantID, dev.DeviceID)
	if memDev, ok := h.memDevices[k]; ok {
		memDev.Status = "offline"
		memDev.RevokedAt = nil
		memDev.RevokedReason = ""
		memDev.UpdatedAt = now
		h.memDevices[k] = memDev
	} else {
		devCopy := *dev
		devCopy.Status = "offline"
		devCopy.RevokedAt = nil
		devCopy.RevokedReason = ""
		devCopy.UpdatedAt = now
		h.memDevices[k] = devCopy
	}
	h.mu.Unlock()

	h.enableDeviceMQTTCredentials(dev.TenantID, dev.DeviceID)
	h.recordProvisioningAudit(dev.TenantID, dev.DeviceID, "device.restored", caller.Username, h.resolveClientIP(r), "", nil)

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":    "offline",
		"device_id": dev.DeviceID,
		"tenant_id": dev.TenantID,
		"message":   "Device restored. Re-claim or issue a fresh certificate if prior certificates were revoked.",
	})
}

// GetProvisioningAuditLogs handles GET /api/v1/provisioning/audit
func (h *APIHandler) GetProvisioningAuditLogs(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required")
		return
	}
	tenantID := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	deviceID := strings.TrimSpace(r.URL.Query().Get("device_id"))

	var userTenantMap map[string]bool
	if caller.Role != "admin" {
		userTenantIDs := h.getUserTenantIDs(caller)
		userTenantMap = make(map[string]bool)
		for _, tid := range userTenantIDs {
			userTenantMap[tid] = true
		}
		if tenantID != "" && !userTenantMap[tenantID] {
			writeError(w, http.StatusForbidden, "Forbidden: you do not have permission to view audit logs for this workspace")
			return
		}
	}

	events := make([]models.ProvisioningAuditEvent, 0)
	if h.isDBReady() {
		var rows *sql.Rows
		var err error
		if caller.Role == "admin" || tenantID != "" {
			rows, err = h.DB.Query(`
				SELECT id, COALESCE(tenant_id, ''), COALESCE(device_id, ''), event_type, COALESCE(actor, ''), COALESCE(client_ip, ''), COALESCE(hardware_id, ''), details, created_at
				FROM provisioning_audit_logs
				WHERE ($1 = '' OR tenant_id = $1) AND ($2 = '' OR device_id = $2)
				ORDER BY created_at DESC LIMIT 100;
			`, tenantID, deviceID)
		} else {
			rows, err = h.DB.Query(`
				SELECT id, COALESCE(tenant_id, ''), COALESCE(device_id, ''), event_type, COALESCE(actor, ''), COALESCE(client_ip, ''), COALESCE(hardware_id, ''), details, created_at
				FROM provisioning_audit_logs
				WHERE tenant_id IN (
					SELECT id::text FROM tenants WHERE owner_id = $1 OR owner_id = $2 OR (owner_email != '' AND owner_email = $3)
				) AND ($4 = '' OR device_id = $4)
				ORDER BY created_at DESC LIMIT 100;
			`, caller.UserID, caller.Username, caller.Email, deviceID)
		}
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var ev models.ProvisioningAuditEvent
				var detBytes []byte
				if scanErr := rows.Scan(&ev.ID, &ev.TenantID, &ev.DeviceID, &ev.EventType, &ev.Actor, &ev.ClientIP, &ev.HardwareID, &detBytes, &ev.CreatedAt); scanErr == nil {
					ev.Details = json.RawMessage(detBytes)
					events = append(events, ev)
				}
			}
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"count":  len(events),
				"events": events,
			})
			return
		}
	}

	h.mu.RLock()
	for _, ev := range h.memProvAudit {
		if caller.Role != "admin" && !userTenantMap[ev.TenantID] {
			continue
		}
		if tenantID != "" && ev.TenantID != tenantID {
			continue
		}
		if deviceID != "" && ev.DeviceID != deviceID {
			continue
		}
		events = append(events, ev)
		if len(events) >= 100 {
			break
		}
	}
	h.mu.RUnlock()

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"count":  len(events),
		"events": events,
	})
}
