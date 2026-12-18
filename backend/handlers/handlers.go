package handlers

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"iot-backend/backend/models"
	"iot-backend/backend/redis"

	"golang.org/x/crypto/bcrypt"
)

// MQTTPublisher allows decoupled publishing of downlink commands via MQTT
type MQTTPublisher interface {
	PublishCommand(deviceID string, cmdPayload []byte) error
}

// TenantMQTTPublisher extends MQTTPublisher with tenant-scoped command topics
type TenantMQTTPublisher interface {
	PublishCommandForTenant(tenantID, deviceID string, cmdPayload []byte) error
}

// MQTTProvisioner syncs per-device MQTT credentials and topic ACLs to the broker.
type MQTTProvisioner interface {
	SyncDeviceCredentials(tenantID, deviceID, authToken string) error
	RevokeDeviceCredentials(tenantID, deviceID string) error
}

// MTLSProvisioner optionally supports passwordless mTLS client provisioning and disable/enable in DynSec.
type MTLSProvisioner interface {
	SyncDeviceMTLSClient(tenantID, deviceID string) error
	DisableDeviceCredentials(tenantID, deviceID string) error
	EnableDeviceCredentials(tenantID, deviceID string) error
}

type cachedRulesEntry struct {
	rules     []models.Rule
	fetchedAt time.Time
}

type APIHandler struct {
	DB            *sql.DB
	AdminAPIKey   string
	JWTSecret     string
	AdminUsername string
	AdminPassword string
	mu            sync.RWMutex
	memTenants    map[string]models.Tenant
	memChannels   map[string]models.Channel
	memDevices    map[string]models.Device
	memProvTokens map[string]models.ProvisioningToken
	memDeviceCerts map[string]models.DeviceCertificate
	memProvAudit  []models.ProvisioningAuditEvent
	memLatest     map[string]models.LatestTelemetry
	memHistory    map[string][]models.TelemetryRecord
	memRules      map[string]models.Rule
	memRuleCache  map[string]cachedRulesEntry
	memAlarms     map[string]models.Alarm
	memUsers      map[string]models.User
	memRegOTPs            map[string]*regOTPEntry
	memResetOTPs          map[string]*passwordResetOTPEntry
	memUserIDRecoveryOTPs map[string]*passwordResetOTPEntry
	memGoogleCodes map[string]*googleExchangeEntry
	memSessions    map[string]*models.UserSession
	memRevokedJTIs map[string]time.Time
	memSSETickets map[string]*sseTicketEntry
	memAuthAudit  []models.AuthAuditEvent
	memCommands   map[string]models.DeviceCommand
	mqttPub       MQTTPublisher
	sseBroker     *SSEBroker
	memNotificationChannels map[string]NotificationChannel
	memFirmwares  map[string]models.Firmware
	memFCMTokens  map[string]FCMDeviceToken
	redisCache    *redis.CacheService
	fcmServerKey          string
	fcmCredentialsFile    string
	fcmServiceAccountJSON string
	fcmAccessToken        string
	fcmTokenExpiry        time.Time
	fcmProjectID          string
	maxTelemetryRecords   int
	pruneIntervalSec      int
	accessTokenTTL        time.Duration
	googleAuthBaseURL     string
	googleTokenEndpoint   string
	googleJWKSURL         string
	googleJWKSCache       map[string]*rsa.PublicKey
	googleJWKSCacheExpiry time.Time
	allowAutoProvision    bool
	provisioningMode      string
	deviceCertTTLDays     int
	deviceTokenEncKey     string
	trustedProxyCIDRs     []*net.IPNet
	deviceCACert          *x509.Certificate
	deviceCAKey           *ecdsa.PrivateKey
	deviceCACertPEM       string
	deviceCAKeyPEM        string
	deviceCADir           string
	deviceCACertFile      string
	deviceCAKeyFile       string
	deviceCRLFile         string
	loginLimiter          *ipRateLimiter
	registerLimiter       *ipRateLimiter
	otpLimiter            *ipRateLimiter
	claimLimiter          *ipRateLimiter
}

type ipRateLimiter struct {
	mu       sync.Mutex
	attempts map[string][]time.Time
	limit    int
	window   time.Duration
}

func newIPRateLimiter(limit int, window time.Duration) *ipRateLimiter {
	return &ipRateLimiter{
		attempts: make(map[string][]time.Time),
		limit:    limit,
		window:   window,
	}
}

func (rl *ipRateLimiter) allow(ip string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := time.Now()
	cutoff := now.Add(-rl.window)

	valid := make([]time.Time, 0, len(rl.attempts[ip]))
	for _, t := range rl.attempts[ip] {
		if t.After(cutoff) {
			valid = append(valid, t)
		}
	}

	if len(valid) >= rl.limit {
		rl.attempts[ip] = valid
		return false
	}

	rl.attempts[ip] = append(valid, now)
	return true
}

func getClientIP(r *http.Request) string {
	ip := r.RemoteAddr
	if host, _, err := net.SplitHostPort(ip); err == nil {
		return host
	}
	return ip
}

func (h *APIHandler) resolveClientIP(r *http.Request) string {
	if h.isTrustedProxyRequest(r) {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			if len(parts) > 0 && strings.TrimSpace(parts[0]) != "" {
				return strings.TrimSpace(parts[0])
			}
		}
		if xri := r.Header.Get("X-Real-IP"); xri != "" {
			return strings.TrimSpace(xri)
		}
	}
	return getClientIP(r)
}

func NewAPIHandler(db *sql.DB, adminAPIKey string) *APIHandler {
	now := time.Now().UTC()

	jwtSecret := os.Getenv("JWT_SECRET")
	if jwtSecret == "" {
		jwtSecret = "iot_jwt_super_secret_key_2026"
	}
	adminUser := os.Getenv("ADMIN_USERNAME")
	if adminUser == "" {
		adminUser = "admin"
	}
	adminPass := os.Getenv("ADMIN_PASSWORD")
	if adminPass == "" {
		adminPass = "admin123"
	}

	adminHash, _ := bcrypt.GenerateFromPassword([]byte(adminPass), bcrypt.DefaultCost)
	verifiedAt := now
	adminUserObj := models.User{
		ID:               "usr-admin-system-001",
		Username:         adminUser,
		Name:             "System Administrator",
		Email:            "admin@iot-platform.local",
		Mobile:           "+15550100",
		MobileVerified:   true,
		MobileVerifiedAt: &verifiedAt,
		AuthProvider:     "local",
		PasswordHash:     string(adminHash),
		Role:             "admin",
		Status:           "active",
		TokenVersion:     1,
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	accessTTL := 15 * time.Minute
	if envAccessMin := strings.TrimSpace(os.Getenv("ACCESS_TOKEN_TTL_MIN")); envAccessMin != "" {
		if parsed, err := strconv.Atoi(envAccessMin); err == nil && parsed >= 1 && parsed <= 1440 {
			accessTTL = time.Duration(parsed) * time.Minute
		}
	}

	h := &APIHandler{
		DB:            db,
		AdminAPIKey:   adminAPIKey,
		JWTSecret:     jwtSecret,
		AdminUsername: adminUser,
		AdminPassword: adminPass,
		memTenants: map[string]models.Tenant{
			"a0000000-0000-0000-0000-000000000001": {
				ID:          "a0000000-0000-0000-0000-000000000001",
				Name:        "Default Organization",
				Slug:        "default-org",
				Description: "Default multi-tenant workspace with TimescaleDB hypertable isolation.",
				OwnerID:     "usr-admin-system-001",
				OwnerName:   "System Administrator",
				OwnerEmail:  "admin@iot-platform.local",
				CreatedAt:   now,
				UpdatedAt:   now,
			},
		},
		memChannels: map[string]models.Channel{
			"chan-dht22-alpha": {
				ID:          "chan-dht22-alpha",
				TenantID:    "a0000000-0000-0000-0000-000000000001",
				Name:        "Laboratory Environmental Sensors",
				Group:       "Environmental Monitoring",
				Topic:       "devices/+/telemetry",
				Description: "DHT22 sensors streaming temperature and humidity every 5s.",
				CreatedAt:   now,
				UpdatedAt:   now,
			},
			"chan-hvac-zone1": {
				ID:          "chan-hvac-zone1",
				TenantID:    "a0000000-0000-0000-0000-000000000001",
				Name:        "Server Room HVAC Control",
				Group:       "Server Room HVAC",
				Topic:       "channels/chan-hvac-zone1/telemetry",
				Description: "Critical cooling and humidity threshold telemetry.",
				CreatedAt:   now,
				UpdatedAt:   now,
			},
		},
		memDevices:     make(map[string]models.Device),
		memProvTokens:  make(map[string]models.ProvisioningToken),
		memDeviceCerts: make(map[string]models.DeviceCertificate),
		memProvAudit:   make([]models.ProvisioningAuditEvent, 0),
		memLatest:      make(map[string]models.LatestTelemetry),
		memHistory:    make(map[string][]models.TelemetryRecord),
		memRules: map[string]models.Rule{
			"rule-temp-overheat": {
				ID:          "rule-temp-overheat",
				TenantID:    "a0000000-0000-0000-0000-000000000001",
				Name:        "High Temperature Overheat Guardrail",
				Description: "Triggers an OPEN alarm when ambient temperature exceeds 35.0°C safety threshold.",
				Field:       "temperature_c",
				Operator:    ">",
				Threshold:   35.0,
				Severity:    "CRITICAL",
				Enabled:     true,
				CreatedAt:   now,
				UpdatedAt:   now,
			},
		},
		memRuleCache: make(map[string]cachedRulesEntry),
		memAlarms:    make(map[string]models.Alarm),
		memUsers: map[string]models.User{
			"usr-admin-system-001": adminUserObj,
		},
		memRegOTPs:            make(map[string]*regOTPEntry),
		memResetOTPs:          make(map[string]*passwordResetOTPEntry),
		memUserIDRecoveryOTPs: make(map[string]*passwordResetOTPEntry),
		memGoogleCodes: make(map[string]*googleExchangeEntry),
		memSessions:    make(map[string]*models.UserSession),
		memRevokedJTIs: make(map[string]time.Time),
		memSSETickets:  make(map[string]*sseTicketEntry),
		memAuthAudit:   make([]models.AuthAuditEvent, 0),
		memCommands:    make(map[string]models.DeviceCommand),
		sseBroker:   NewSSEBroker(),
		memNotificationChannels: make(map[string]NotificationChannel),
		memFirmwares:            make(map[string]models.Firmware),
		memFCMTokens:            make(map[string]FCMDeviceToken),
		fcmServerKey:            os.Getenv("FCM_SERVER_KEY"),
		maxTelemetryRecords:     10000,
		pruneIntervalSec:        30,
		accessTokenTTL:          accessTTL,
		googleAuthBaseURL:       "https://accounts.google.com/o/oauth2/v2/auth",
		googleTokenEndpoint:     "https://oauth2.googleapis.com/token",
		googleJWKSURL:           "https://www.googleapis.com/oauth2/v3/certs",
		googleJWKSCache:         make(map[string]*rsa.PublicKey),
		allowAutoProvision:      strings.EqualFold(os.Getenv("ALLOW_AUTO_PROVISION"), "true"),
		provisioningMode:        normalizeProvisioningMode(os.Getenv("PROVISIONING_SECURITY_MODE")),
		deviceCertTTLDays:       90,
		deviceTokenEncKey:       strings.TrimSpace(os.Getenv("DEVICE_TOKEN_ENC_KEY")),
		trustedProxyCIDRs:       parseTrustedProxies(os.Getenv("TRUSTED_PROXIES")),
		deviceCACertPEM:         os.Getenv("DEVICE_CA_CERT_PEM"),
		deviceCAKeyPEM:          os.Getenv("DEVICE_CA_KEY_PEM"),
		deviceCADir:             strings.TrimSpace(os.Getenv("DEVICE_CA_DIR")),
		deviceCACertFile:        strings.TrimSpace(os.Getenv("DEVICE_CA_CERT_FILE")),
		deviceCAKeyFile:         strings.TrimSpace(os.Getenv("DEVICE_CA_KEY_FILE")),
		deviceCRLFile:           strings.TrimSpace(os.Getenv("DEVICE_CRL_FILE")),
		loginLimiter:            newIPRateLimiter(20, 1*time.Minute),
		registerLimiter:         newIPRateLimiter(10, 1*time.Minute),
		otpLimiter:              newIPRateLimiter(15, 1*time.Minute),
		claimLimiter:            newIPRateLimiter(30, 1*time.Minute),
	}

	if envTTL := os.Getenv("DEVICE_CERT_TTL_DAYS"); envTTL != "" {
		if parsed, err := strconv.Atoi(envTTL); err == nil && parsed >= 1 && parsed <= 3650 {
			h.deviceCertTTLDays = parsed
		}
	}

	if envMax := os.Getenv("MAX_TELEMETRY_RECORDS"); envMax != "" {
		if parsed, err := strconv.Atoi(envMax); err == nil && parsed > 0 {
			h.maxTelemetryRecords = parsed
		}
	}
	if envInterval := os.Getenv("TELEMETRY_PRUNE_INTERVAL_SEC"); envInterval != "" {
		if parsed, err := strconv.Atoi(envInterval); err == nil && parsed > 0 {
			h.pruneIntervalSec = parsed
		}
	}

	if db != nil {
		h.ensureSchemaMigrations()
	}

	return h
}

func (h *APIHandler) SetAutoProvision(enabled bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.allowAutoProvision = enabled
}

func (h *APIHandler) isAutoProvisionEnabled() bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.allowAutoProvision
}

func (h *APIHandler) syncDeviceMQTTCredentials(tenantID, deviceID, rawToken string) {
	h.mu.RLock()
	pub := h.mqttPub
	h.mu.RUnlock()
	if prov, ok := pub.(MQTTProvisioner); ok && rawToken != "" {
		if err := prov.SyncDeviceCredentials(tenantID, deviceID, rawToken); err != nil {
			log.Printf("[MQTT DYNSEC] Failed syncing credentials for %s/%s: %v", tenantID, deviceID, err)
		}
	}
}

func (h *APIHandler) revokeDeviceMQTTCredentials(tenantID, deviceID string) {
	h.mu.RLock()
	pub := h.mqttPub
	h.mu.RUnlock()
	if prov, ok := pub.(MQTTProvisioner); ok {
		if err := prov.RevokeDeviceCredentials(tenantID, deviceID); err != nil {
			log.Printf("[MQTT DYNSEC] Failed revoking credentials for %s/%s: %v", tenantID, deviceID, err)
		}
	}
}

func (h *APIHandler) SetMQTTPublisher(pub MQTTPublisher) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.mqttPub = pub
}

func (h *APIHandler) SetRedisCache(rc *redis.CacheService) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.redisCache = rc
}

func (h *APIHandler) SetFCMServerKey(key string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.fcmServerKey = strings.TrimSpace(key)
}

func (h *APIHandler) SetFCMServiceAccount(credsFile, jsonContent string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.fcmCredentialsFile = strings.TrimSpace(credsFile)
	h.fcmServiceAccountJSON = strings.TrimSpace(jsonContent)
}

// GetSystemCacheStats handles GET /api/v1/system/cache-stats
func (h *APIHandler) GetSystemCacheStats(w http.ResponseWriter, r *http.Request) {
	if h.redisCache == nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"connected":         false,
			"server_address":    "none",
			"storage_mode":      "memory_fallback",
			"total_keys":        0,
			"memory_used_human": "N/A",
			"cache_hits":        0,
			"cache_misses":      0,
			"total_requests":    0,
			"hit_ratio_percent": "0.0%",
			"uptime_seconds":    0,
		})
		return
	}
	stats := h.redisCache.GetStats()
	writeJSON(w, http.StatusOK, stats)
}

// FlushSystemCache handles POST /api/v1/system/cache-flush
func (h *APIHandler) FlushSystemCache(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if h.redisCache != nil {
		_ = h.redisCache.FlushAll()
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":    "success",
		"message":   "Redis L1 in-memory cache flushed successfully",
		"timestamp": time.Now().UTC(),
	})
}


func (h *APIHandler) ensureSchemaMigrations() {
	if h.DB == nil {
		return
	}

	// Optional extension (PG 13+ provides gen_random_uuid() natively even without pgcrypto)
	_, _ = h.DB.Exec(`CREATE EXTENSION IF NOT EXISTS "pgcrypto";`)

	migrations := []string{
		`CREATE TABLE IF NOT EXISTS users (
			id VARCHAR(64) PRIMARY KEY,
			username VARCHAR(64) UNIQUE NOT NULL,
			name VARCHAR(128) NOT NULL,
			email VARCHAR(128) UNIQUE NOT NULL,
			mobile VARCHAR(32) NOT NULL,
			mobile_verified BOOLEAN NOT NULL DEFAULT FALSE,
			mobile_verified_at TIMESTAMPTZ,
			auth_provider VARCHAR(32) NOT NULL DEFAULT 'local',
			provider_subject VARCHAR(255),
			password_hash VARCHAR(255) NOT NULL,
			role VARCHAR(32) NOT NULL DEFAULT 'user',
			status VARCHAR(32) NOT NULL DEFAULT 'active',
			token_version INTEGER NOT NULL DEFAULT 1,
			failed_login_attempts INTEGER NOT NULL DEFAULT 0,
			locked_until TIMESTAMPTZ,
			last_login_at TIMESTAMPTZ,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		ALTER TABLE users ADD COLUMN IF NOT EXISTS mobile_verified BOOLEAN NOT NULL DEFAULT FALSE;
		ALTER TABLE users ADD COLUMN IF NOT EXISTS mobile_verified_at TIMESTAMPTZ;
		ALTER TABLE users ADD COLUMN IF NOT EXISTS auth_provider VARCHAR(32) NOT NULL DEFAULT 'local';
		ALTER TABLE users ADD COLUMN IF NOT EXISTS provider_subject VARCHAR(255);
		ALTER TABLE users ADD COLUMN IF NOT EXISTS status VARCHAR(32) NOT NULL DEFAULT 'active';
		ALTER TABLE users ADD COLUMN IF NOT EXISTS token_version INTEGER NOT NULL DEFAULT 1;
		ALTER TABLE users ADD COLUMN IF NOT EXISTS failed_login_attempts INTEGER NOT NULL DEFAULT 0;
		ALTER TABLE users ADD COLUMN IF NOT EXISTS locked_until TIMESTAMPTZ;
		ALTER TABLE users ADD COLUMN IF NOT EXISTS last_login_at TIMESTAMPTZ;
		CREATE INDEX IF NOT EXISTS idx_users_username ON users(username);
		CREATE INDEX IF NOT EXISTS idx_users_email ON users(email);
		CREATE INDEX IF NOT EXISTS idx_users_mobile ON users(mobile);`,

		`CREATE TABLE IF NOT EXISTS registration_otps (
			challenge_id VARCHAR(64) PRIMARY KEY,
			mobile VARCHAR(32) NOT NULL,
			username VARCHAR(64) NOT NULL,
			email VARCHAR(128) NOT NULL,
			name VARCHAR(128) NOT NULL,
			password_hash VARCHAR(255) NOT NULL,
			otp_hash VARCHAR(128) NOT NULL,
			attempts INTEGER NOT NULL DEFAULT 0,
			max_attempts INTEGER NOT NULL DEFAULT 5,
			resend_count INTEGER NOT NULL DEFAULT 0,
			resend_available_at TIMESTAMPTZ NOT NULL,
			expires_at TIMESTAMPTZ NOT NULL,
			verified_at TIMESTAMPTZ,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		CREATE INDEX IF NOT EXISTS idx_registration_otps_mobile ON registration_otps(mobile);
		CREATE INDEX IF NOT EXISTS idx_registration_otps_expires_at ON registration_otps(expires_at);`,

		`CREATE TABLE IF NOT EXISTS password_reset_otps (
			challenge_id VARCHAR(64) PRIMARY KEY,
			user_id VARCHAR(64) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			mobile VARCHAR(32) NOT NULL,
			otp_hash VARCHAR(128) NOT NULL,
			attempts INTEGER NOT NULL DEFAULT 0,
			max_attempts INTEGER NOT NULL DEFAULT 5,
			resend_count INTEGER NOT NULL DEFAULT 0,
			resend_available_at TIMESTAMPTZ NOT NULL,
			expires_at TIMESTAMPTZ NOT NULL,
			used_at TIMESTAMPTZ,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		CREATE INDEX IF NOT EXISTS idx_password_reset_otps_user ON password_reset_otps(user_id);
		CREATE INDEX IF NOT EXISTS idx_password_reset_otps_expires_at ON password_reset_otps(expires_at);`,

		`CREATE TABLE IF NOT EXISTS user_id_recovery_otps (
			challenge_id VARCHAR(64) PRIMARY KEY,
			user_id VARCHAR(64) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			mobile VARCHAR(32) NOT NULL,
			otp_hash VARCHAR(128) NOT NULL,
			attempts INTEGER NOT NULL DEFAULT 0,
			max_attempts INTEGER NOT NULL DEFAULT 5,
			resend_count INTEGER NOT NULL DEFAULT 0,
			resend_available_at TIMESTAMPTZ NOT NULL,
			expires_at TIMESTAMPTZ NOT NULL,
			used_at TIMESTAMPTZ,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		CREATE INDEX IF NOT EXISTS idx_user_id_recovery_otps_user ON user_id_recovery_otps(user_id);
		CREATE INDEX IF NOT EXISTS idx_user_id_recovery_otps_expires_at ON user_id_recovery_otps(expires_at);`,

		`CREATE TABLE IF NOT EXISTS user_sessions (
			id VARCHAR(64) PRIMARY KEY,
			family_id VARCHAR(64) NOT NULL,
			user_id VARCHAR(64) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			refresh_token_hash VARCHAR(128) NOT NULL UNIQUE,
			user_agent TEXT,
			client_ip VARCHAR(64),
			remember_me BOOLEAN NOT NULL DEFAULT FALSE,
			expires_at TIMESTAMPTZ NOT NULL,
			revoked_at TIMESTAMPTZ,
			revoked_reason VARCHAR(128),
			last_used_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		CREATE INDEX IF NOT EXISTS idx_user_sessions_user ON user_sessions(user_id);
		CREATE INDEX IF NOT EXISTS idx_user_sessions_family ON user_sessions(family_id);`,

		`CREATE TABLE IF NOT EXISTS auth_audit_logs (
			id VARCHAR(64) PRIMARY KEY,
			user_id VARCHAR(64),
			username VARCHAR(64),
			event_type VARCHAR(64) NOT NULL,
			client_ip VARCHAR(64),
			user_agent TEXT,
			details JSONB NOT NULL DEFAULT '{}'::jsonb,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		CREATE INDEX IF NOT EXISTS idx_auth_audit_created ON auth_audit_logs(created_at DESC);
		CREATE INDEX IF NOT EXISTS idx_auth_audit_user ON auth_audit_logs(user_id);`,

		`CREATE TABLE IF NOT EXISTS tenants (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			name VARCHAR(255) NOT NULL,
			slug VARCHAR(100) NOT NULL UNIQUE,
			description TEXT,
			owner_id VARCHAR(64),
			owner_name VARCHAR(128),
			owner_email VARCHAR(128),
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		ALTER TABLE tenants ADD COLUMN IF NOT EXISTS owner_id VARCHAR(64);
		ALTER TABLE tenants ADD COLUMN IF NOT EXISTS owner_name VARCHAR(128);
		ALTER TABLE tenants ADD COLUMN IF NOT EXISTS owner_email VARCHAR(128);
		CREATE INDEX IF NOT EXISTS idx_tenants_owner_id ON tenants(owner_id);`,

		`CREATE TABLE IF NOT EXISTS channels (
			id VARCHAR(100) PRIMARY KEY,
			tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
			name VARCHAR(255) NOT NULL,
			group_name VARCHAR(100) NOT NULL DEFAULT 'General',
			topic VARCHAR(255) NOT NULL,
			description TEXT,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		CREATE INDEX IF NOT EXISTS idx_channels_tenant_id ON channels(tenant_id);`,

		`CREATE TABLE IF NOT EXISTS devices (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
			channel_id VARCHAR(100) REFERENCES channels(id) ON DELETE SET NULL,
			device_id VARCHAR(100) NOT NULL,
			name VARCHAR(255) NOT NULL,
			device_type VARCHAR(100) DEFAULT 'generic',
			status VARCHAR(50) NOT NULL DEFAULT 'offline',
			auth_token VARCHAR(128),
			auth_token_hash VARCHAR(128),
			auth_token_enc TEXT,
			firmware_version VARCHAR(64) DEFAULT 'v1.0.0',
			metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			CONSTRAINT uq_tenant_device_id UNIQUE (tenant_id, device_id)
		);
		ALTER TABLE devices ADD COLUMN IF NOT EXISTS channel_id VARCHAR(100) REFERENCES channels(id) ON DELETE SET NULL;
		ALTER TABLE devices ADD COLUMN IF NOT EXISTS auth_token VARCHAR(128);
		ALTER TABLE devices ADD COLUMN IF NOT EXISTS auth_token_hash VARCHAR(128);
		ALTER TABLE devices ADD COLUMN IF NOT EXISTS auth_token_enc TEXT;
		ALTER TABLE devices ADD COLUMN IF NOT EXISTS auth_mode VARCHAR(32) NOT NULL DEFAULT 'token';
		ALTER TABLE devices ADD COLUMN IF NOT EXISTS revoked_at TIMESTAMPTZ;
		ALTER TABLE devices ADD COLUMN IF NOT EXISTS revoked_reason TEXT;
		ALTER TABLE devices ADD COLUMN IF NOT EXISTS firmware_version VARCHAR(64) DEFAULT 'v1.0.0';
		CREATE INDEX IF NOT EXISTS idx_devices_tenant_id ON devices(tenant_id);
		CREATE INDEX IF NOT EXISTS idx_devices_channel_id ON devices(channel_id);
		CREATE INDEX IF NOT EXISTS idx_devices_status ON devices(status);
		CREATE INDEX IF NOT EXISTS idx_devices_auth_token_hash ON devices(auth_token_hash);`,

		`CREATE TABLE IF NOT EXISTS provisioning_tokens (
			id VARCHAR(64) PRIMARY KEY,
			token_hash VARCHAR(128) NOT NULL UNIQUE,
			token_prefix VARCHAR(32) NOT NULL,
			tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
			channel_id VARCHAR(100) REFERENCES channels(id) ON DELETE SET NULL,
			device_type VARCHAR(100) NOT NULL DEFAULT 'ESP32 + DHT22',
			name_prefix VARCHAR(128) DEFAULT 'ESP32 Sensor',
			max_uses INTEGER NOT NULL DEFAULT 1,
			uses_count INTEGER NOT NULL DEFAULT 0,
			allow_reclaim BOOLEAN NOT NULL DEFAULT TRUE,
			require_mtls BOOLEAN NOT NULL DEFAULT FALSE,
			expires_at TIMESTAMPTZ NOT NULL,
			created_by VARCHAR(64),
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		ALTER TABLE provisioning_tokens ADD COLUMN IF NOT EXISTS allow_reclaim BOOLEAN NOT NULL DEFAULT TRUE;
		ALTER TABLE provisioning_tokens ADD COLUMN IF NOT EXISTS require_mtls BOOLEAN NOT NULL DEFAULT FALSE;
		CREATE INDEX IF NOT EXISTS idx_provisioning_tokens_tenant ON provisioning_tokens(tenant_id);
		CREATE INDEX IF NOT EXISTS idx_provisioning_tokens_hash ON provisioning_tokens(token_hash);`,

		`CREATE TABLE IF NOT EXISTS device_certificates (
			id VARCHAR(64) PRIMARY KEY,
			tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
			device_id VARCHAR(100) NOT NULL,
			serial_number VARCHAR(128) NOT NULL UNIQUE,
			fingerprint_sha256 VARCHAR(128) NOT NULL,
			subject_cn VARCHAR(255) NOT NULL,
			cert_pem TEXT NOT NULL,
			status VARCHAR(32) NOT NULL DEFAULT 'ACTIVE',
			revoked_reason TEXT,
			not_before TIMESTAMPTZ NOT NULL,
			not_after TIMESTAMPTZ NOT NULL,
			revoked_at TIMESTAMPTZ,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		CREATE INDEX IF NOT EXISTS idx_device_certs_tenant_device ON device_certificates(tenant_id, device_id);
		CREATE INDEX IF NOT EXISTS idx_device_certs_status ON device_certificates(status);`,

		`CREATE TABLE IF NOT EXISTS provisioning_audit_logs (
			id VARCHAR(64) PRIMARY KEY,
			tenant_id VARCHAR(64),
			device_id VARCHAR(100),
			event_type VARCHAR(64) NOT NULL,
			actor VARCHAR(128),
			client_ip VARCHAR(64),
			hardware_id VARCHAR(128),
			details JSONB NOT NULL DEFAULT '{}'::jsonb,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		CREATE INDEX IF NOT EXISTS idx_prov_audit_tenant_time ON provisioning_audit_logs(tenant_id, created_at DESC);`,

		`CREATE TABLE IF NOT EXISTS telemetry (
			time TIMESTAMPTZ NOT NULL,
			tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
			device_id VARCHAR(100) NOT NULL,
			payload JSONB NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		CREATE INDEX IF NOT EXISTS idx_telemetry_tenant_device_time ON telemetry (tenant_id, device_id, time DESC);
		CREATE INDEX IF NOT EXISTS idx_telemetry_payload ON telemetry USING GIN (payload);
		CREATE INDEX IF NOT EXISTS idx_telemetry_time_created ON telemetry (time DESC, created_at DESC);`,

		`CREATE TABLE IF NOT EXISTS latest_telemetry (
			tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
			device_id VARCHAR(100) NOT NULL,
			time TIMESTAMPTZ NOT NULL,
			payload JSONB NOT NULL,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			PRIMARY KEY (tenant_id, device_id)
		);
		CREATE INDEX IF NOT EXISTS idx_latest_telemetry_time ON latest_telemetry(time DESC);`,

		`CREATE OR REPLACE FUNCTION update_latest_telemetry_trigger()
		RETURNS TRIGGER AS $$
		BEGIN
			INSERT INTO latest_telemetry (tenant_id, device_id, time, payload, updated_at)
			VALUES (NEW.tenant_id, NEW.device_id, NEW.time, NEW.payload, NOW())
			ON CONFLICT (tenant_id, device_id)
			DO UPDATE SET
				time = CASE
					WHEN EXCLUDED.time >= latest_telemetry.time THEN EXCLUDED.time
					ELSE latest_telemetry.time
				END,
				payload = CASE
					WHEN EXCLUDED.time >= latest_telemetry.time THEN EXCLUDED.payload
					ELSE latest_telemetry.payload
				END,
				updated_at = NOW();
			RETURN NEW;
		END;
		$$ LANGUAGE plpgsql;
		DO $$
		BEGIN
			IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'trg_update_latest_telemetry') THEN
				CREATE TRIGGER trg_update_latest_telemetry
				AFTER INSERT ON telemetry
				FOR EACH ROW
				EXECUTE FUNCTION update_latest_telemetry_trigger();
			END IF;
		END $$;`,

		`CREATE TABLE IF NOT EXISTS rules (
			id VARCHAR(100) PRIMARY KEY,
			tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
			name VARCHAR(255) NOT NULL,
			description TEXT,
			device_id VARCHAR(100),
			field VARCHAR(100) NOT NULL,
			operator VARCHAR(10) NOT NULL,
			threshold DOUBLE PRECISION NOT NULL,
			severity VARCHAR(50) NOT NULL DEFAULT 'CRITICAL',
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		CREATE INDEX IF NOT EXISTS idx_rules_tenant_id ON rules(tenant_id);`,

		`CREATE TABLE IF NOT EXISTS alarms (
			id VARCHAR(100) PRIMARY KEY,
			tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
			rule_id VARCHAR(100) REFERENCES rules(id) ON DELETE SET NULL,
			device_id VARCHAR(100) NOT NULL,
			rule_name VARCHAR(255) NOT NULL,
			severity VARCHAR(50) NOT NULL DEFAULT 'CRITICAL',
			status VARCHAR(50) NOT NULL DEFAULT 'OPEN',
			trigger_value DOUBLE PRECISION NOT NULL,
			threshold DOUBLE PRECISION NOT NULL,
			message TEXT NOT NULL,
			triggered_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			resolved_at TIMESTAMPTZ
		);
		CREATE INDEX IF NOT EXISTS idx_alarms_tenant_status ON alarms(tenant_id, status);
		CREATE INDEX IF NOT EXISTS idx_alarms_triggered_at ON alarms(triggered_at DESC);`,

		`CREATE TABLE IF NOT EXISTS device_commands (
			id VARCHAR(64) PRIMARY KEY,
			device_id VARCHAR(64) NOT NULL,
			tenant_id VARCHAR(64),
			action VARCHAR(64) NOT NULL,
			payload JSONB,
			status VARCHAR(32) NOT NULL DEFAULT 'PENDING',
			response TEXT,
			sent_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			ack_at TIMESTAMPTZ
		);
		CREATE INDEX IF NOT EXISTS idx_commands_device ON device_commands(device_id, sent_at DESC);`,

		`CREATE TABLE IF NOT EXISTS notification_channels (
			id VARCHAR(64) PRIMARY KEY,
			tenant_id VARCHAR(64) NOT NULL,
			name VARCHAR(255) NOT NULL,
			type VARCHAR(32) NOT NULL DEFAULT 'webhook',
			target_url TEXT NOT NULL,
			severity VARCHAR(32) NOT NULL DEFAULT 'CRITICAL',
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		CREATE INDEX IF NOT EXISTS idx_notification_channels_tenant ON notification_channels(tenant_id);`,

		`CREATE TABLE IF NOT EXISTS firmware_packages (
			id VARCHAR(64) PRIMARY KEY,
			tenant_id VARCHAR(64),
			version VARCHAR(64) NOT NULL,
			device_type VARCHAR(64) NOT NULL DEFAULT 'ESP32',
			filename VARCHAR(255) NOT NULL,
			size_bytes BIGINT NOT NULL,
			checksum_sha VARCHAR(128) NOT NULL,
			description TEXT,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		ALTER TABLE firmware_packages ADD COLUMN IF NOT EXISTS tenant_id VARCHAR(64);
		CREATE INDEX IF NOT EXISTS idx_firmware_version ON firmware_packages(version);
		CREATE INDEX IF NOT EXISTS idx_firmware_tenant ON firmware_packages(tenant_id);`,

		`CREATE TABLE IF NOT EXISTS fcm_tokens (
			id VARCHAR(64) PRIMARY KEY,
			user_id VARCHAR(64) NOT NULL,
			tenant_id VARCHAR(64),
			device_name VARCHAR(128) NOT NULL,
			fcm_token TEXT NOT NULL UNIQUE,
			platform VARCHAR(32) NOT NULL DEFAULT 'web',
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			last_used_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		CREATE INDEX IF NOT EXISTS idx_fcm_tokens_user ON fcm_tokens(user_id);
		CREATE INDEX IF NOT EXISTS idx_fcm_tokens_tenant ON fcm_tokens(tenant_id);`,
	}

	for _, stmt := range migrations {
		if _, err := h.DB.Exec(stmt); err != nil {
			log.Printf("[DB] Migration notice: %v", err)
		}
	}

	adminHash, _ := bcrypt.GenerateFromPassword([]byte(h.AdminPassword), bcrypt.DefaultCost)
	if _, err := h.DB.Exec(`
		INSERT INTO users (id, username, name, email, mobile, mobile_verified, mobile_verified_at, auth_provider, password_hash, role, status, token_version)
		VALUES ('usr-admin-system-001', $1, 'System Administrator', 'admin@iot-platform.local', '+15550100', TRUE, NOW(), 'local', $2, 'admin', 'active', 1)
		ON CONFLICT (username) DO UPDATE SET
			password_hash = EXCLUDED.password_hash,
			role = 'admin',
			mobile_verified = TRUE,
			mobile_verified_at = COALESCE(users.mobile_verified_at, NOW()),
			status = 'active';
	`, h.AdminUsername, string(adminHash)); err != nil {
		log.Printf("[DB] Seed admin user notice: %v", err)
	}

	if _, err := h.DB.Exec(`
		INSERT INTO tenants (id, name, slug, description, owner_id, owner_name, owner_email)
		VALUES (
			'a0000000-0000-0000-0000-000000000001',
			'Default Organization',
			'default-org',
			'Default multi-tenant workspace with PostgreSQL/TimescaleDB isolation.',
			'usr-admin-system-001',
			'System Administrator',
			'admin@iot-platform.local'
		)
		ON CONFLICT (slug) DO NOTHING;

		UPDATE tenants SET owner_id = 'usr-admin-system-001', owner_name = 'System Administrator', owner_email = 'admin@iot-platform.local'
		WHERE id = 'a0000000-0000-0000-0000-000000000001' AND (owner_id IS NULL OR owner_id = '');

		INSERT INTO channels (id, tenant_id, name, group_name, topic, description)
		VALUES
		('chan-dht22-alpha', 'a0000000-0000-0000-0000-000000000001', 'Laboratory Environmental Sensors', 'Environmental Monitoring', 'devices/+/telemetry', 'DHT22 sensors streaming temperature and humidity every 5s.'),
		('chan-hvac-zone1', 'a0000000-0000-0000-0000-000000000001', 'Server Room HVAC Control', 'Server Room HVAC', 'channels/chan-hvac-zone1/telemetry', 'Critical cooling and humidity threshold telemetry.')
		ON CONFLICT (id) DO NOTHING;

		INSERT INTO rules (id, tenant_id, name, description, field, operator, threshold, severity, enabled)
		VALUES ('rule-temp-overheat', 'a0000000-0000-0000-0000-000000000001', 'High Temperature Overheat Guardrail', 'Triggers an OPEN alarm when ambient temperature exceeds 35.0°C safety threshold.', 'temperature_c', '>', 35.0, 'CRITICAL', TRUE)
		ON CONFLICT (id) DO NOTHING;
	`); err != nil {
		log.Printf("[DB] Seed default workspace notice: %v", err)
	}
}

func (h *APIHandler) SetDB(db *sql.DB) {
	h.mu.Lock()
	h.DB = db
	h.mu.Unlock()
	h.ensureSchemaMigrations()
	go h.ReconcileMQTTDynamicSecurity()
}

func (h *APIHandler) isDBReady() bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.DB != nil && h.DB.Ping() == nil
}

func writeJSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

// GenerateJWT creates a standard HMAC-SHA256 (HS256) JWT signed with JWTSecret.
func (h *APIHandler) GenerateJWT(user models.User, tenantID string, duration time.Duration) (string, time.Time, error) {
	return h.GenerateJWTWithSession(user, tenantID, "", duration)
}

// GenerateJWTWithSession creates a standard HS256 JWT bound to an optional session ID and token version.
func (h *APIHandler) GenerateJWTWithSession(user models.User, tenantID, sessionID string, duration time.Duration) (string, time.Time, error) {
	now := time.Now().UTC()
	exp := now.Add(duration)

	headerJSON := `{"alg":"HS256","typ":"JWT"}`
	headerB64 := base64.RawURLEncoding.EncodeToString([]byte(headerJSON))

	jtiBytes := make([]byte, 12)
	_, _ = rand.Read(jtiBytes)
	jti := "jti_" + hex.EncodeToString(jtiBytes)

	claims := models.JWTClaims{
		JTI:          jti,
		SID:          sessionID,
		Sub:          user.ID,
		UserID:       user.ID,
		Username:     user.Username,
		Name:         user.Name,
		Email:        user.Email,
		Role:         user.Role,
		TokenVersion: user.TokenVersion,
		TenantID:     tenantID,
		Iss:          "iot-platform",
		Aud:          "iot-platform-api",
		Nbf:          now.Unix(),
		Exp:          exp.Unix(),
		Iat:          now.Unix(),
	}
	claimsBytes, err := json.Marshal(claims)
	if err != nil {
		return "", exp, err
	}
	claimsB64 := base64.RawURLEncoding.EncodeToString(claimsBytes)

	signingInput := headerB64 + "." + claimsB64
	mac := hmac.New(sha256.New, []byte(h.JWTSecret))
	mac.Write([]byte(signingInput))
	sigB64 := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))

	return signingInput + "." + sigB64, exp, nil
}

// ValidateJWT verifies algorithm, signature, validity window, and revocation status of an HS256 JWT.
func (h *APIHandler) ValidateJWT(tokenStr string) (*models.JWTClaims, error) {
	parts := strings.Split(tokenStr, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("invalid token format")
	}

	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, fmt.Errorf("invalid header encoding")
	}
	var header struct {
		Alg string `json:"alg"`
		Typ string `json:"typ"`
	}
	if err := json.Unmarshal(headerBytes, &header); err != nil || header.Alg != "HS256" {
		return nil, fmt.Errorf("unsupported jwt algorithm")
	}

	signingInput := parts[0] + "." + parts[1]
	mac := hmac.New(sha256.New, []byte(h.JWTSecret))
	mac.Write([]byte(signingInput))
	expectedSig := mac.Sum(nil)

	actualSig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, fmt.Errorf("invalid signature encoding")
	}

	if !hmac.Equal(actualSig, expectedSig) {
		return nil, fmt.Errorf("invalid signature")
	}

	claimsBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("invalid claims encoding")
	}

	var claims models.JWTClaims
	if err := json.Unmarshal(claimsBytes, &claims); err != nil {
		return nil, fmt.Errorf("invalid claims json")
	}

	nowUnix := time.Now().UTC().Unix()
	if nowUnix > claims.Exp {
		return nil, fmt.Errorf("token expired")
	}
	if claims.Nbf > 0 && nowUnix < claims.Nbf-30 {
		return nil, fmt.Errorf("token not active yet")
	}
	if claims.Iss != "" && claims.Iss != "iot-platform" {
		return nil, fmt.Errorf("invalid token issuer")
	}
	if claims.JTI != "" && h.isJTIRevoked(claims.JTI) {
		return nil, fmt.Errorf("token revoked")
	}

	return &claims, nil
}

func constantTimeStringEqual(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// getCaller extracts authenticated user claims from the incoming request.
// User JWT credentials take strict precedence over any static API key.
func (h *APIHandler) getCaller(r *http.Request) *models.JWTClaims {
	validateActiveClaims := func(claims *models.JWTClaims) *models.JWTClaims {
		if claims == nil {
			return nil
		}
		if !h.isCallerSessionActive(claims) {
			return nil
		}
		return claims
	}

	// 1. Check Authorization header first (Bearer <token>)
	authHeader := r.Header.Get("Authorization")
	if authHeader != "" {
		rawToken := strings.TrimSpace(authHeader)
		if strings.HasPrefix(rawToken, "Bearer ") {
			rawToken = strings.TrimSpace(strings.TrimPrefix(rawToken, "Bearer "))
		}
		if claims, err := h.ValidateJWT(rawToken); err == nil && claims != nil {
			return validateActiveClaims(claims)
		}
		// Allow Admin API Key via Bearer header as well
		if constantTimeStringEqual(rawToken, h.AdminAPIKey) {
			return &models.JWTClaims{
				Sub:      "usr-admin-system-001",
				UserID:   "usr-admin-system-001",
				Username: h.AdminUsername,
				Name:     "System Administrator",
				Role:     "admin",
			}
		}
	}

	// 2. Check X-API-Key header second
	apiKey := strings.TrimSpace(r.Header.Get("X-API-Key"))
	if apiKey != "" {
		if claims, err := h.ValidateJWT(apiKey); err == nil && claims != nil {
			return validateActiveClaims(claims)
		}
		if constantTimeStringEqual(apiKey, h.AdminAPIKey) {
			return &models.JWTClaims{
				Sub:      "usr-admin-system-001",
				UserID:   "usr-admin-system-001",
				Username: h.AdminUsername,
				Name:     "System Administrator",
				Role:     "admin",
			}
		}
	}

	// 3. Check short-lived single-use SSE ticket (?ticket=...) or legacy ?token=... / ?api_key=...
	qTicket := strings.TrimSpace(r.URL.Query().Get("ticket"))
	if qTicket != "" {
		if claims := h.consumeSSETicket(qTicket); claims != nil {
			return validateActiveClaims(claims)
		}
	}
	qToken := strings.TrimSpace(r.URL.Query().Get("token"))
	if qToken != "" {
		if claims, err := h.ValidateJWT(qToken); err == nil && claims != nil {
			return validateActiveClaims(claims)
		}
	}
	qKey := strings.TrimSpace(r.URL.Query().Get("api_key"))
	if constantTimeStringEqual(qKey, h.AdminAPIKey) {
		return &models.JWTClaims{
			Sub:      "usr-admin-system-001",
			UserID:   "usr-admin-system-001",
			Username: h.AdminUsername,
			Name:     "System Administrator",
			Role:     "admin",
		}
	}

	return nil
}

// AuthMiddleware protects management endpoints using either a signed JWT Token or an API Key.
func (h *APIHandler) AuthMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		caller := h.getCaller(r)
		if caller == nil {
			writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required (JWT token or API key)")
			return
		}
		next(w, r)
	}
}

// userOwnsTenant checks whether the authenticated caller has ownership of the given tenant workspace.
func (h *APIHandler) userOwnsTenant(caller *models.JWTClaims, tenantID string) bool {
	if caller == nil || tenantID == "" {
		return false
	}
	if caller.Role == "admin" {
		return true
	}
	if h.isDBReady() {
		var ownerID, ownerEmail string
		err := h.DB.QueryRow(
			"SELECT COALESCE(owner_id, ''), COALESCE(owner_email, '') FROM tenants WHERE id::text = $1 OR slug = $1",
			tenantID,
		).Scan(&ownerID, &ownerEmail)
		if err == nil {
			if (ownerID == caller.UserID || ownerID == caller.Username) && ownerID != "" {
				return true
			}
			if caller.Email != "" && ownerEmail == caller.Email {
				return true
			}
		}
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for tid, t := range h.memTenants {
		if tid == tenantID || t.Slug == tenantID {
			if (t.OwnerID == caller.UserID || t.OwnerID == caller.Username) && t.OwnerID != "" {
				return true
			}
			if caller.Email != "" && t.OwnerEmail == caller.Email {
				return true
			}
		}
	}
	return false
}

// getUserTenantIDs returns all tenant IDs accessible to the caller.
func (h *APIHandler) getUserTenantIDs(caller *models.JWTClaims) []string {
	if caller == nil {
		return nil
	}
	ids := make([]string, 0)
	if h.isDBReady() {
		rows, err := h.DB.Query(
			"SELECT id::text FROM tenants WHERE owner_id = $1 OR owner_id = $2 OR (owner_email != '' AND owner_email = $3)",
			caller.UserID, caller.Username, caller.Email,
		)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var tid string
				if err := rows.Scan(&tid); err == nil && tid != "" {
					ids = append(ids, tid)
				}
			}
			return ids
		}
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for tid, t := range h.memTenants {
		if (t.OwnerID == caller.UserID || t.OwnerID == caller.Username || (caller.Email != "" && t.OwnerEmail == caller.Email)) && t.OwnerID != "" {
			ids = append(ids, tid)
		}
	}
	return ids
}

func deviceKey(tenantID, deviceID string) string {
	t := strings.TrimSpace(tenantID)
	if t == "" {
		t = "a0000000-0000-0000-0000-000000000001"
	}
	return t + "::" + strings.TrimSpace(deviceID)
}

func hashDeviceToken(token string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return hex.EncodeToString(sum[:])
}

func maskDeviceToken(token string) string {
	t := strings.TrimSpace(token)
	if t == "" {
		return ""
	}
	if strings.Contains(t, "••••") {
		return t
	}
	if len(t) <= 12 {
		return "••••"
	}
	return t[:8] + "••••" + t[len(t)-4:]
}

func (h *APIHandler) tokenCipherKey() []byte {
	secret := strings.TrimSpace(h.deviceTokenEncKey)
	if secret == "" {
		secret = strings.TrimSpace(h.JWTSecret)
	}
	if secret == "" {
		secret = "iot_jwt_super_secret_key_2026"
	}
	sum := sha256.Sum256([]byte("device-token-enc:" + secret))
	return sum[:]
}

func (h *APIHandler) legacyJWTCipherKey() []byte {
	secret := strings.TrimSpace(h.JWTSecret)
	if secret == "" {
		secret = "iot_jwt_super_secret_key_2026"
	}
	sum := sha256.Sum256([]byte("device-token-enc:" + secret))
	return sum[:]
}

func (h *APIHandler) encryptDeviceToken(rawToken string) string {
	t := strings.TrimSpace(rawToken)
	if t == "" {
		return ""
	}
	block, err := aes.NewCipher(h.tokenCipherKey())
	if err != nil {
		return ""
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return ""
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return ""
	}
	sealed := gcm.Seal(nonce, nonce, []byte(t), nil)
	return base64.StdEncoding.EncodeToString(sealed)
}

func decryptWithKey(key []byte, data []byte) (string, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonceSize := gcm.NonceSize()
	if len(data) < nonceSize {
		return "", fmt.Errorf("corrupted encrypted token")
	}
	plain, err := gcm.Open(nil, data[:nonceSize], data[nonceSize:], nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func (h *APIHandler) decryptDeviceToken(enc string) (string, error) {
	enc = strings.TrimSpace(enc)
	if enc == "" {
		return "", fmt.Errorf("empty encrypted token")
	}
	data, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return "", err
	}
	plain, err := decryptWithKey(h.tokenCipherKey(), data)
	if err == nil {
		return plain, nil
	}
	if strings.TrimSpace(h.deviceTokenEncKey) != "" {
		if fallbackPlain, fbErr := decryptWithKey(h.legacyJWTCipherKey(), data); fbErr == nil {
			return fallbackPlain, nil
		}
	}
	return "", err
}

func sanitizeDeviceID(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else if r == ' ' || r == ':' || r == '.' {
			b.WriteRune('-')
		}
	}
	res := strings.Trim(b.String(), "-")
	if len(res) > 96 {
		res = res[:96]
	}
	return res
}

func (h *APIHandler) tenantExists(tenantID string) bool {
	if tenantID == "" {
		return false
	}
	if h.isDBReady() {
		var exists bool
		err := h.DB.QueryRow("SELECT EXISTS(SELECT 1 FROM tenants WHERE id::text = $1 OR slug = $1)", tenantID).Scan(&exists)
		if err == nil && exists {
			return true
		}
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if _, ok := h.memTenants[tenantID]; ok {
		return true
	}
	for _, t := range h.memTenants {
		if t.Slug == tenantID {
			return true
		}
	}
	return false
}

// resolveDeviceForTenant finds a device strictly within a tenant (if tenantID != "")
func (h *APIHandler) resolveDeviceForTenant(tenantID, identifier string) (*models.Device, error) {
	tenantID = strings.TrimSpace(tenantID)
	identifier = strings.TrimSpace(identifier)
	if identifier == "" {
		return nil, sql.ErrNoRows
	}

	if h.isDBReady() {
		var row *sql.Row
		if tenantID != "" {
			query := `
				SELECT id, tenant_id, COALESCE(channel_id::text, ''), device_id, name, device_type, status,
				       COALESCE(auth_mode, 'token'), COALESCE(auth_token, ''), COALESCE(auth_token_hash, ''), COALESCE(auth_token_enc, ''),
				       revoked_at, COALESCE(revoked_reason, ''), COALESCE(firmware_version, 'v1.0.0'),
				       metadata, created_at, updated_at
				FROM devices
				WHERE tenant_id::text = $1 AND (id::text = $2 OR device_id = $2)
				LIMIT 1;
			`
			row = h.DB.QueryRow(query, tenantID, identifier)
		} else {
			query := `
				SELECT id, tenant_id, COALESCE(channel_id::text, ''), device_id, name, device_type, status,
				       COALESCE(auth_mode, 'token'), COALESCE(auth_token, ''), COALESCE(auth_token_hash, ''), COALESCE(auth_token_enc, ''),
				       revoked_at, COALESCE(revoked_reason, ''), COALESCE(firmware_version, 'v1.0.0'),
				       metadata, created_at, updated_at
				FROM devices
				WHERE id::text = $1 OR device_id = $1
				LIMIT 1;
			`
			row = h.DB.QueryRow(query, identifier)
		}

		var d models.Device
		var metadataBytes []byte
		var revAt sql.NullTime
		err := row.Scan(
			&d.ID, &d.TenantID, &d.ChannelID, &d.DeviceID, &d.Name, &d.DeviceType, &d.Status,
			&d.AuthMode, &d.AuthToken, &d.AuthTokenHash, &d.AuthTokenEnc,
			&revAt, &d.RevokedReason, &d.FirmwareVersion,
			&metadataBytes, &d.CreatedAt, &d.UpdatedAt,
		)
		if err == nil {
			if revAt.Valid {
				t := revAt.Time
				d.RevokedAt = &t
			}
			d.Metadata = json.RawMessage(metadataBytes)
			return &d, nil
		}
	}

	// In-memory fallback
	h.mu.RLock()
	defer h.mu.RUnlock()
	if tenantID != "" {
		if d, ok := h.memDevices[deviceKey(tenantID, identifier)]; ok {
			return &d, nil
		}
	}
	for _, d := range h.memDevices {
		if tenantID != "" && d.TenantID != tenantID {
			continue
		}
		if d.DeviceID == identifier || d.ID == identifier {
			dc := d
			return &dc, nil
		}
	}

	return nil, sql.ErrNoRows
}

// resolveDeviceForCaller resolves a device scoped to caller's authorized workspaces first, preventing cross-tenant collisions.
func (h *APIHandler) resolveDeviceForCaller(caller *models.JWTClaims, tenantHint, identifier string) (*models.Device, int, string) {
	if tenantHint != "" {
		if caller != nil && caller.Role != "admin" && !h.userOwnsTenant(caller, tenantHint) {
			return nil, http.StatusForbidden, "Forbidden: you do not have permission to access devices in this workspace"
		}
		dev, err := h.resolveDeviceForTenant(tenantHint, identifier)
		if err != nil {
			return nil, http.StatusNotFound, "Device not found"
		}
		return dev, http.StatusOK, ""
	}

	if caller != nil && caller.Role != "admin" {
		for _, tid := range h.getUserTenantIDs(caller) {
			if dev, err := h.resolveDeviceForTenant(tid, identifier); err == nil {
				return dev, http.StatusOK, ""
			}
		}
		// Check if device exists in another tenant to enforce explicit 403 BOLA response
		if _, err := h.resolveDeviceForTenant("", identifier); err == nil {
			return nil, http.StatusForbidden, "Forbidden: you do not have permission to access this device"
		}
		return nil, http.StatusNotFound, "Device not found"
	}

	dev, err := h.resolveDeviceForTenant("", identifier)
	if err != nil {
		return nil, http.StatusNotFound, "Device not found"
	}
	return dev, http.StatusOK, ""
}

// resolveDevice finds a device by either internal UUID or business device_id
func (h *APIHandler) resolveDevice(identifier string) (*models.Device, error) {
	return h.resolveDeviceForTenant("", identifier)
}

// GetTenants handles GET /api/v1/tenants
// Admin sees ALL workspaces across all users (or filters by owner_id/user_id); regular users only see their own workspaces.
func (h *APIHandler) GetTenants(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required to view workspaces")
		return
	}

	isAdmin := caller.Role == "admin"
	callerID := caller.UserID
	callerUsername := caller.Username
	callerEmail := caller.Email

	filterOwner := strings.TrimSpace(r.URL.Query().Get("owner_id"))
	if filterOwner == "" {
		filterOwner = strings.TrimSpace(r.URL.Query().Get("user_id"))
	}

	if h.isDBReady() {
		var query string
		var rows *sql.Rows
		var err error

		if isAdmin {
			if filterOwner != "" {
				query = `
					SELECT id, name, slug, COALESCE(description, ''), 
					       COALESCE(owner_id, ''), COALESCE(owner_name, ''), COALESCE(owner_email, ''),
					       created_at, updated_at 
					FROM tenants 
					WHERE owner_id = $1 OR owner_id = $2 OR owner_name = $1 OR owner_email = $1
					ORDER BY created_at ASC;
				`
				rows, err = h.DB.Query(query, filterOwner, filterOwner)
			} else {
				query = `
					SELECT id, name, slug, COALESCE(description, ''), 
					       COALESCE(owner_id, ''), COALESCE(owner_name, ''), COALESCE(owner_email, ''),
					       created_at, updated_at 
					FROM tenants 
					ORDER BY created_at ASC;
				`
				rows, err = h.DB.Query(query)
			}
		} else {
			// Regular user: strictly restrict to caller's own identity
			query = `
				SELECT id, name, slug, COALESCE(description, ''), 
				       COALESCE(owner_id, ''), COALESCE(owner_name, ''), COALESCE(owner_email, ''),
				       created_at, updated_at 
				FROM tenants 
				WHERE owner_id = $1 OR owner_id = $2 OR (owner_email != '' AND owner_email = $3)
				ORDER BY created_at ASC;
			`
			rows, err = h.DB.Query(query, callerID, callerUsername, callerEmail)
		}

		if err == nil {
			defer rows.Close()
			tenants := make([]models.Tenant, 0)
			for rows.Next() {
				var t models.Tenant
				if err := rows.Scan(&t.ID, &t.Name, &t.Slug, &t.Description, &t.OwnerID, &t.OwnerName, &t.OwnerEmail, &t.CreatedAt, &t.UpdatedAt); err == nil {
					tenants = append(tenants, t)
				}
			}
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"count":   len(tenants),
				"tenants": tenants,
			})
			return
		}
		log.Printf("[Warning] Database query for tenants failed, using in-memory: %v", err)
	}

	h.mu.RLock()
	defer h.mu.RUnlock()
	tenants := make([]models.Tenant, 0)
	for _, t := range h.memTenants {
		if isAdmin {
			if filterOwner != "" {
				if t.OwnerID == filterOwner || t.OwnerName == filterOwner || t.OwnerEmail == filterOwner {
					tenants = append(tenants, t)
				}
			} else {
				tenants = append(tenants, t)
			}
		} else {
			if t.OwnerID == callerID || t.OwnerID == callerUsername || (callerEmail != "" && t.OwnerEmail == callerEmail) {
				tenants = append(tenants, t)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"count":   len(tenants),
		"tenants": tenants,
	})
}

// CreateTenant handles POST /api/v1/tenants
func (h *APIHandler) CreateTenant(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required to create a workspace")
		return
	}
	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil || len(bodyBytes) == 0 {
		writeError(w, http.StatusBadRequest, "Invalid or empty request body")
		return
	}
	defer r.Body.Close()

	var t models.Tenant
	if err := json.Unmarshal(bodyBytes, &t); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}

	if strings.TrimSpace(t.Name) == "" {
		writeError(w, http.StatusBadRequest, "'name' is required")
		return
	}

	if t.ID == "" {
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		b[6] = (b[6] & 0x0f) | 0x40 // Version 4
		b[8] = (b[8] & 0x3f) | 0x80 // Variant 10
		t.ID = fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
	}

	if t.Slug == "" {
		t.Slug = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(t.Name), " ", "-"))
	}

	if caller.Role == "admin" && t.OwnerID != "" {
		// Keep specified OwnerID if administrator is creating on behalf of a user
		if t.OwnerName == "" {
			t.OwnerName = caller.Name
		}
		if t.OwnerEmail == "" {
			t.OwnerEmail = caller.Email
		}
	} else {
		t.OwnerID = caller.UserID
		t.OwnerName = caller.Name
		if t.OwnerName == "" {
			t.OwnerName = caller.Username
		}
		t.OwnerEmail = caller.Email
	}

	t.CreatedAt = time.Now().UTC()
	t.UpdatedAt = time.Now().UTC()

	h.mu.Lock()
	h.memTenants[t.ID] = t
	h.mu.Unlock()

	if h.isDBReady() {
		query := `
			INSERT INTO tenants (id, name, slug, description, owner_id, owner_name, owner_email, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
			ON CONFLICT (id) DO UPDATE SET 
				name = EXCLUDED.name, 
				description = EXCLUDED.description, 
				owner_id = EXCLUDED.owner_id,
				owner_name = EXCLUDED.owner_name,
				owner_email = EXCLUDED.owner_email,
				updated_at = NOW()
			RETURNING id, name, slug, COALESCE(description, ''), COALESCE(owner_id, ''), COALESCE(owner_name, ''), COALESCE(owner_email, ''), created_at, updated_at;
		`
		var dbT models.Tenant
		err := h.DB.QueryRow(query, t.ID, t.Name, t.Slug, t.Description, t.OwnerID, t.OwnerName, t.OwnerEmail, t.CreatedAt, t.UpdatedAt).Scan(
			&dbT.ID, &dbT.Name, &dbT.Slug, &dbT.Description, &dbT.OwnerID, &dbT.OwnerName, &dbT.OwnerEmail, &dbT.CreatedAt, &dbT.UpdatedAt,
		)
		if err == nil {
			t = dbT
		}
	}

	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"status": "success",
		"tenant": t,
	})
}

// resolveTenantID resolves either a tenant UUID or slug to the canonical tenant ID.
func (h *APIHandler) resolveTenantID(identifier string) string {
	id := strings.TrimSpace(identifier)
	if id == "" {
		return ""
	}
	if h.isDBReady() {
		var canonical string
		if err := h.DB.QueryRow("SELECT id::text FROM tenants WHERE id::text = $1 OR slug = $1 LIMIT 1", id).Scan(&canonical); err == nil && canonical != "" {
			return canonical
		}
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if _, ok := h.memTenants[id]; ok {
		return id
	}
	for tid, t := range h.memTenants {
		if t.Slug == id {
			return tid
		}
	}
	return id
}

// cleanupTenantResources removes all in-memory state for a tenant and revokes MQTT credentials for its devices.
func (h *APIHandler) cleanupTenantResources(tenantID string) {
	if tenantID == "" {
		return
	}

	deviceIDs := make(map[string]struct{})
	if h.isDBReady() {
		rows, err := h.DB.Query("SELECT device_id FROM devices WHERE tenant_id::text = $1", tenantID)
		if err == nil {
			for rows.Next() {
				var devID string
				if scanErr := rows.Scan(&devID); scanErr == nil && devID != "" {
					deviceIDs[devID] = struct{}{}
				}
			}
			_ = rows.Close()
		}
	}

	h.mu.Lock()
	delete(h.memTenants, tenantID)

	for k, dev := range h.memDevices {
		if dev.TenantID == tenantID {
			if dev.DeviceID != "" {
				deviceIDs[dev.DeviceID] = struct{}{}
			}
			delete(h.memDevices, k)
			delete(h.memLatest, k)
			delete(h.memHistory, k)
		}
	}
	for k, lt := range h.memLatest {
		if lt.TenantID == tenantID {
			delete(h.memLatest, k)
		}
	}
	for k, recs := range h.memHistory {
		if len(recs) > 0 && recs[0].TenantID == tenantID {
			delete(h.memHistory, k)
		}
	}
	for chanID, ch := range h.memChannels {
		if ch.TenantID == tenantID {
			delete(h.memChannels, chanID)
		}
	}
	for ruleID, r := range h.memRules {
		if r.TenantID == tenantID {
			delete(h.memRules, ruleID)
		}
	}
	if h.memRuleCache != nil {
		delete(h.memRuleCache, tenantID)
	}
	for alarmKey, al := range h.memAlarms {
		if al.TenantID == tenantID {
			delete(h.memAlarms, alarmKey)
		}
	}
	for ptID, pt := range h.memProvTokens {
		if pt.TenantID == tenantID {
			delete(h.memProvTokens, ptID)
		}
	}
	for ncID, nc := range h.memNotificationChannels {
		if nc.TenantID == tenantID {
			delete(h.memNotificationChannels, ncID)
		}
	}
	for tokID, tok := range h.memFCMTokens {
		if tok.TenantID == tenantID {
			delete(h.memFCMTokens, tokID)
		}
	}
	for cmdID, cmd := range h.memCommands {
		if cmd.TenantID == tenantID {
			delete(h.memCommands, cmdID)
		}
	}
	h.mu.Unlock()

	for devID := range deviceIDs {
		h.revokeDeviceMQTTCredentials(tenantID, devID)
	}
}

// DeleteTenant handles DELETE /api/v1/tenants/{id}
func (h *APIHandler) DeleteTenant(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required")
		return
	}
	rawID := strings.TrimSpace(r.PathValue("id"))
	if rawID == "" {
		writeError(w, http.StatusBadRequest, "Tenant ID is required in URL path")
		return
	}
	id := h.resolveTenantID(rawID)

	// Permission guard: regular users can only delete their own workspaces
	if caller.Role != "admin" {
		if id == "a0000000-0000-0000-0000-000000000001" || rawID == "default-org" {
			writeError(w, http.StatusForbidden, "Forbidden: default organization workspace cannot be deleted")
			return
		}
		if !h.userOwnsTenant(caller, id) {
			writeError(w, http.StatusForbidden, "Forbidden: you can only delete workspaces you created")
			return
		}
	}

	h.cleanupTenantResources(id)

	if h.isDBReady() {
		_, _ = h.DB.Exec("DELETE FROM tenants WHERE id::text = $1 OR slug = $2", id, rawID)
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":  "success",
		"message": "Tenant workspace and all associated resources deleted successfully",
		"id":      id,
	})
}

// GetChannels handles GET /api/v1/channels
func (h *APIHandler) GetChannels(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required to view channels")
		return
	}

	tenantID := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	var userTenantMap map[string]bool
	if caller.Role != "admin" {
		userTenantIDs := h.getUserTenantIDs(caller)
		userTenantMap = make(map[string]bool)
		for _, tid := range userTenantIDs {
			userTenantMap[tid] = true
		}
		if tenantID != "" {
			if !userTenantMap[tenantID] {
				writeError(w, http.StatusForbidden, "Forbidden: you do not have permission to view channels in this workspace")
				return
			}
		} else if len(userTenantIDs) == 0 {
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"count":    0,
				"channels": []models.Channel{},
			})
			return
		}
	}

	if h.isDBReady() {
		var query string
		var rows *sql.Rows
		var err error

		if caller.Role == "admin" {
			query = `
				SELECT c.id, c.tenant_id, c.name, c.group_name, c.topic, COALESCE(c.description, ''),
				       (SELECT COUNT(*) FROM devices d WHERE d.channel_id = c.id) AS devices_count,
				       c.created_at, c.updated_at
				FROM channels c
				WHERE ($1 = '' OR c.tenant_id::text = $1)
				ORDER BY c.created_at ASC;
			`
			rows, err = h.DB.Query(query, tenantID)
		} else if tenantID != "" {
			query = `
				SELECT c.id, c.tenant_id, c.name, c.group_name, c.topic, COALESCE(c.description, ''),
				       (SELECT COUNT(*) FROM devices d WHERE d.channel_id = c.id) AS devices_count,
				       c.created_at, c.updated_at
				FROM channels c
				WHERE c.tenant_id::text = $1
				ORDER BY c.created_at ASC;
			`
			rows, err = h.DB.Query(query, tenantID)
		} else {
			query = `
				SELECT c.id, c.tenant_id, c.name, c.group_name, c.topic, COALESCE(c.description, ''),
				       (SELECT COUNT(*) FROM devices d WHERE d.channel_id = c.id) AS devices_count,
				       c.created_at, c.updated_at
				FROM channels c
				WHERE c.tenant_id IN (
					SELECT id FROM tenants WHERE owner_id = $1 OR owner_id = $2 OR (owner_email != '' AND owner_email = $3)
				)
				ORDER BY c.created_at ASC;
			`
			rows, err = h.DB.Query(query, caller.UserID, caller.Username, caller.Email)
		}

		if err == nil {
			defer rows.Close()
			channels := make([]models.Channel, 0)
			for rows.Next() {
				var ch models.Channel
				if err := rows.Scan(&ch.ID, &ch.TenantID, &ch.Name, &ch.Group, &ch.Topic, &ch.Description, &ch.DevicesCount, &ch.CreatedAt, &ch.UpdatedAt); err == nil {
					channels = append(channels, ch)
				}
			}
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"count":    len(channels),
				"channels": channels,
			})
			return
		}
		log.Printf("[Warning] Database query for channels failed, using in-memory: %v", err)
	}

	h.mu.RLock()
	defer h.mu.RUnlock()
	channels := make([]models.Channel, 0)
	for _, ch := range h.memChannels {
		if caller.Role != "admin" {
			if !userTenantMap[ch.TenantID] {
				continue
			}
		}
		if tenantID != "" && ch.TenantID != tenantID {
			continue
		}
		count := 0
		for _, dev := range h.memDevices {
			if dev.ChannelID == ch.ID && dev.TenantID == ch.TenantID {
				count++
			}
		}
		ch.DevicesCount = count
		channels = append(channels, ch)
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"count":    len(channels),
		"channels": channels,
	})
}

// CreateChannel handles POST /api/v1/channels
func (h *APIHandler) CreateChannel(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required to create a channel")
		return
	}
	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil || len(bodyBytes) == 0 {
		writeError(w, http.StatusBadRequest, "Invalid or empty request body")
		return
	}
	defer r.Body.Close()

	var ch models.Channel
	if err := json.Unmarshal(bodyBytes, &ch); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}

	if strings.TrimSpace(ch.Name) == "" {
		writeError(w, http.StatusBadRequest, "'name' is required")
		return
	}

	if ch.TenantID == "" {
		ch.TenantID = "a0000000-0000-0000-0000-000000000001"
	}

	if caller.Role != "admin" && !h.userOwnsTenant(caller, ch.TenantID) {
		writeError(w, http.StatusForbidden, "Forbidden: you do not have permission to create channels in this workspace")
		return
	}

	if ch.ID == "" {
		slug := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(ch.Name), " ", "-"))
		ch.ID = fmt.Sprintf("chan-%s-%d", slug, time.Now().Unix()%10000)
	}

	if ch.Group == "" {
		ch.Group = "General"
	}

	if ch.Topic == "" {
		ch.Topic = fmt.Sprintf("channels/%s/telemetry", ch.ID)
	}

	ch.CreatedAt = time.Now().UTC()
	ch.UpdatedAt = time.Now().UTC()

	h.mu.Lock()
	h.memChannels[ch.ID] = ch
	h.mu.Unlock()

	if h.isDBReady() {
		query := `
			INSERT INTO channels (id, tenant_id, name, group_name, topic, description, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name, topic = EXCLUDED.topic, updated_at = NOW()
			RETURNING id, tenant_id, name, group_name, topic, COALESCE(description, ''), created_at, updated_at;
		`
		var dbCh models.Channel
		err := h.DB.QueryRow(query, ch.ID, ch.TenantID, ch.Name, ch.Group, ch.Topic, ch.Description, ch.CreatedAt, ch.UpdatedAt).Scan(
			&dbCh.ID, &dbCh.TenantID, &dbCh.Name, &dbCh.Group, &dbCh.Topic, &dbCh.Description, &dbCh.CreatedAt, &dbCh.UpdatedAt,
		)
		if err == nil {
			ch = dbCh
		}
	}

	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"status":  "success",
		"channel": ch,
	})
}

// DeleteChannel handles DELETE /api/v1/channels/{id}
func (h *APIHandler) DeleteChannel(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required")
		return
	}
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "Channel ID is required in URL path")
		return
	}

	if caller.Role != "admin" {
		var chanTenantID string
		if h.isDBReady() {
			_ = h.DB.QueryRow("SELECT COALESCE(tenant_id::text, '') FROM channels WHERE id = $1", id).Scan(&chanTenantID)
		} else {
			h.mu.RLock()
			if ch, ok := h.memChannels[id]; ok {
				chanTenantID = ch.TenantID
			}
			h.mu.RUnlock()
		}
		if chanTenantID != "" && !h.userOwnsTenant(caller, chanTenantID) {
			writeError(w, http.StatusForbidden, "Forbidden: you do not have permission to delete this channel")
			return
		}
	}

	h.mu.Lock()
	delete(h.memChannels, id)

	for devId, dev := range h.memDevices {
		if dev.ChannelID == id {
			dev.ChannelID = ""
			h.memDevices[devId] = dev
		}
	}
	h.mu.Unlock()

	if h.isDBReady() {
		_, _ = h.DB.Exec("DELETE FROM channels WHERE id = $1", id)
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":  "success",
		"message": "Channel deleted successfully",
		"id":      id,
	})
}

// CreateDevice handles POST /api/v1/devices (Manual Device Registration)
func (h *APIHandler) CreateDevice(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil || len(bodyBytes) == 0 {
		writeError(w, http.StatusBadRequest, "Invalid or empty request body")
		return
	}

	var d models.Device
	if err := json.Unmarshal(bodyBytes, &d); err != nil {
		writeError(w, http.StatusBadRequest, "Malformed JSON payload: "+err.Error())
		return
	}

	d.DeviceID = strings.TrimSpace(d.DeviceID)
	if d.DeviceID == "" {
		writeError(w, http.StatusBadRequest, "device_id is required")
		return
	}
	if strings.TrimSpace(d.Name) == "" {
		d.Name = d.DeviceID
	}
	if d.ID == "" {
		d.ID = d.DeviceID
	}
	if d.TenantID == "" {
		d.TenantID = "a0000000-0000-0000-0000-000000000001"
	}

	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required to register a device")
		return
	}
	if caller.Role != "admin" && !h.userOwnsTenant(caller, d.TenantID) {
		writeError(w, http.StatusForbidden, "Forbidden: you do not have permission to register devices in this workspace")
		return
	}
	if existing, err := h.resolveDeviceForTenant(d.TenantID, d.DeviceID); err == nil && existing != nil {
		writeError(w, http.StatusConflict, fmt.Sprintf("Conflict: device_id '%s' already exists in this workspace", d.DeviceID))
		return
	}

	if d.DeviceType == "" {
		d.DeviceType = "ESP32 + DHT22"
	}
	if d.Status == "" {
		d.Status = "offline"
	}
	if d.FirmwareVersion == "" {
		d.FirmwareVersion = "v1.0.0"
	}
	d.AuthMode = "token"
	rawAuthToken := strings.TrimSpace(d.AuthToken)
	if rawAuthToken == "" {
		tokenBytes := make([]byte, 24)
		if _, err := rand.Read(tokenBytes); err != nil {
			writeError(w, http.StatusInternalServerError, "Failed generating secure device token")
			return
		}
		rawAuthToken = fmt.Sprintf("dev_tok_%x", tokenBytes)
	}
	d.AuthTokenHash = hashDeviceToken(rawAuthToken)
	d.AuthTokenEnc = h.encryptDeviceToken(rawAuthToken)
	maskedToken := maskDeviceToken(rawAuthToken)
	d.AuthToken = maskedToken
	if len(d.Metadata) == 0 {
		d.Metadata = json.RawMessage("{}")
	}

	now := time.Now().UTC()
	d.CreatedAt = now
	d.UpdatedAt = now

	// Save to DB (store masked hint, SHA-256 hash, and encrypted token; raw token returned once below and via owner-only reveal)
	if h.isDBReady() {
		var chArg interface{}
		if d.ChannelID != "" {
			chArg = d.ChannelID
		}
		query := `
			INSERT INTO devices (tenant_id, channel_id, device_id, name, device_type, status, auth_mode, auth_token, auth_token_hash, auth_token_enc, firmware_version, metadata, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, 'token', $7, $8, $9, $10, $11, $12, $13);
		`
		if _, err := h.DB.Exec(query, d.TenantID, chArg, d.DeviceID, d.Name, d.DeviceType, d.Status, maskedToken, d.AuthTokenHash, d.AuthTokenEnc, d.FirmwareVersion, string(d.Metadata), now, now); err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "duplicate") || strings.Contains(strings.ToLower(err.Error()), "unique") {
				writeError(w, http.StatusConflict, fmt.Sprintf("Conflict: device_id '%s' already exists in this workspace", d.DeviceID))
				return
			}
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("Failed registering device: %v", err))
			return
		}
	}

	// Save to in-memory map keyed by tenant+device
	h.mu.Lock()
	h.memDevices[deviceKey(d.TenantID, d.DeviceID)] = d
	h.mu.Unlock()

	h.syncDeviceMQTTCredentials(d.TenantID, d.DeviceID, rawAuthToken)
	h.recordProvisioningAudit(d.TenantID, d.DeviceID, "device.created_manual", caller.Username, h.resolveClientIP(r), "", map[string]interface{}{
		"auth_mode":   "token",
		"device_type": d.DeviceType,
	})

	respDevice := d
	respDevice.AuthToken = rawAuthToken
	writeJSON(w, http.StatusCreated, respDevice)
}

// UpdateDevice handles PATCH /api/v1/devices/{id} and PUT /api/v1/devices/{id}
func (h *APIHandler) UpdateDevice(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required")
		return
	}

	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "Device ID is required in URL path")
		return
	}

	tenantHint := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	dev, code, msg := h.resolveDeviceForCaller(caller, tenantHint, id)
	if code != http.StatusOK {
		writeError(w, code, msg)
		return
	}

	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil || len(bodyBytes) == 0 {
		writeError(w, http.StatusBadRequest, "Invalid or empty request body")
		return
	}
	defer r.Body.Close()

	var req struct {
		Name       *string `json:"name"`
		ChannelID  *string `json:"channel_id"`
		DeviceType *string `json:"device_type"`
		Status     *string `json:"status"`
	}
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Malformed JSON payload: "+err.Error())
		return
	}

	now := time.Now().UTC()

	// Update DB scoped to resolved tenant
	if h.isDBReady() {
		if req.ChannelID != nil {
			trimmedChannelID := strings.TrimSpace(*req.ChannelID)
			if trimmedChannelID == "" {
				_, err = h.DB.Exec("UPDATE devices SET channel_id = NULL, updated_at = $3 WHERE tenant_id::text = $1 AND (id::text = $2 OR device_id = $2)", dev.TenantID, dev.DeviceID, now)
			} else {
				_, err = h.DB.Exec("UPDATE devices SET channel_id = $3, updated_at = $4 WHERE tenant_id::text = $1 AND (id::text = $2 OR device_id = $2)", dev.TenantID, dev.DeviceID, trimmedChannelID, now)
			}
			if err != nil {
				log.Printf("[DB] Error updating device channel_id: %v", err)
			}
		}

		if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
			_, _ = h.DB.Exec("UPDATE devices SET name = $3, updated_at = $4 WHERE tenant_id::text = $1 AND (id::text = $2 OR device_id = $2)", dev.TenantID, dev.DeviceID, strings.TrimSpace(*req.Name), now)
		}
		if req.DeviceType != nil && strings.TrimSpace(*req.DeviceType) != "" {
			_, _ = h.DB.Exec("UPDATE devices SET device_type = $3, updated_at = $4 WHERE tenant_id::text = $1 AND (id::text = $2 OR device_id = $2)", dev.TenantID, dev.DeviceID, strings.TrimSpace(*req.DeviceType), now)
		}
		if req.Status != nil && strings.TrimSpace(*req.Status) != "" {
			_, _ = h.DB.Exec("UPDATE devices SET status = $3, updated_at = $4 WHERE tenant_id::text = $1 AND (id::text = $2 OR device_id = $2)", dev.TenantID, dev.DeviceID, strings.TrimSpace(*req.Status), now)
		}
	}

	// Update in-memory map
	h.mu.Lock()
	var updatedDev *models.Device
	targetKey := deviceKey(dev.TenantID, dev.DeviceID)
	if memDev, exists := h.memDevices[targetKey]; exists {
		if req.ChannelID != nil {
			memDev.ChannelID = strings.TrimSpace(*req.ChannelID)
		}
		if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
			memDev.Name = strings.TrimSpace(*req.Name)
		}
		if req.DeviceType != nil && strings.TrimSpace(*req.DeviceType) != "" {
			memDev.DeviceType = strings.TrimSpace(*req.DeviceType)
		}
		if req.Status != nil && strings.TrimSpace(*req.Status) != "" {
			memDev.Status = strings.TrimSpace(*req.Status)
		}
		memDev.UpdatedAt = now
		memDev.AuthToken = maskDeviceToken(memDev.AuthToken)
		h.memDevices[targetKey] = memDev
		updatedDev = &memDev
	} else {
		for k, memDev := range h.memDevices {
			if memDev.TenantID == dev.TenantID && (memDev.ID == dev.ID || memDev.DeviceID == dev.DeviceID) {
				if req.ChannelID != nil {
					memDev.ChannelID = strings.TrimSpace(*req.ChannelID)
				}
				if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
					memDev.Name = strings.TrimSpace(*req.Name)
				}
				if req.DeviceType != nil && strings.TrimSpace(*req.DeviceType) != "" {
					memDev.DeviceType = strings.TrimSpace(*req.DeviceType)
				}
				if req.Status != nil && strings.TrimSpace(*req.Status) != "" {
					memDev.Status = strings.TrimSpace(*req.Status)
				}
				memDev.UpdatedAt = now
				memDev.AuthToken = maskDeviceToken(memDev.AuthToken)
				h.memDevices[k] = memDev
				updatedDev = &memDev
				break
			}
		}
	}
	h.mu.Unlock()

	if updatedDev == nil {
		// If not in memory, query DB
		if h.isDBReady() {
			var d models.Device
			var metadataBytes []byte
			query := `SELECT id, tenant_id, COALESCE(channel_id::text, ''), device_id, name, device_type, status, 
			                 COALESCE(auth_token, ''), COALESCE(auth_token_hash, ''), COALESCE(auth_token_enc, ''), COALESCE(firmware_version, 'v1.0.0'), metadata, created_at, updated_at
			          FROM devices WHERE tenant_id::text = $1 AND (id::text = $2 OR device_id = $2) LIMIT 1;`
			err = h.DB.QueryRow(query, dev.TenantID, dev.DeviceID).Scan(
				&d.ID, &d.TenantID, &d.ChannelID, &d.DeviceID, &d.Name, &d.DeviceType, &d.Status,
				&d.AuthToken, &d.AuthTokenHash, &d.AuthTokenEnc, &d.FirmwareVersion, &metadataBytes, &d.CreatedAt, &d.UpdatedAt,
			)
			if err == nil {
				d.Metadata = json.RawMessage(metadataBytes)
				d.AuthToken = maskDeviceToken(d.AuthToken)
				h.mu.Lock()
				h.memDevices[deviceKey(d.TenantID, d.DeviceID)] = d
				h.mu.Unlock()
				updatedDev = &d
			}
		}
	}

	if updatedDev == nil {
		writeError(w, http.StatusNotFound, "Device not found")
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":  "success",
		"message": "Device updated successfully",
		"device":  updatedDev,
	})
}

// GetDevices handles GET /api/v1/devices
func (h *APIHandler) GetDevices(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required to view devices")
		return
	}

	tenantID := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	channelID := strings.TrimSpace(r.URL.Query().Get("channel_id"))
	status := strings.TrimSpace(r.URL.Query().Get("status"))

	var userTenantMap map[string]bool
	if caller.Role != "admin" {
		userTenantIDs := h.getUserTenantIDs(caller)
		userTenantMap = make(map[string]bool)
		for _, tid := range userTenantIDs {
			userTenantMap[tid] = true
		}

		if tenantID != "" {
			if !userTenantMap[tenantID] {
				writeError(w, http.StatusForbidden, "Forbidden: you do not have permission to view devices in this workspace")
				return
			}
		} else if len(userTenantIDs) == 0 {
			// Regular user has no workspaces, returns 0 devices
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"count":   0,
				"devices": []models.Device{},
			})
			return
		}
	}

	if h.isDBReady() {
		var rows *sql.Rows
		var err error

		if caller.Role == "admin" {
			query := `
				SELECT id, tenant_id, COALESCE(channel_id::text, ''), device_id, name, device_type, status, 
				       COALESCE(auth_mode, 'token'), COALESCE(auth_token, ''), revoked_at, COALESCE(revoked_reason, ''), COALESCE(firmware_version, 'v1.0.0'), metadata, created_at, updated_at
				FROM devices
				WHERE ($1 = '' OR tenant_id::text = $1)
				  AND ($2 = '' OR channel_id = $2)
				  AND ($3 = '' OR status = $3)
				ORDER BY created_at DESC;
			`
			rows, err = h.DB.Query(query, tenantID, channelID, status)
		} else if tenantID != "" {
			query := `
				SELECT id, tenant_id, COALESCE(channel_id::text, ''), device_id, name, device_type, status, 
				       COALESCE(auth_mode, 'token'), COALESCE(auth_token, ''), revoked_at, COALESCE(revoked_reason, ''), COALESCE(firmware_version, 'v1.0.0'), metadata, created_at, updated_at
				FROM devices
				WHERE tenant_id::text = $1
				  AND ($2 = '' OR channel_id = $2)
				  AND ($3 = '' OR status = $3)
				ORDER BY created_at DESC;
			`
			rows, err = h.DB.Query(query, tenantID, channelID, status)
		} else {
			// Regular user without tenant filter: scope to all caller-owned tenants
			query := `
				SELECT id, tenant_id, COALESCE(channel_id::text, ''), device_id, name, device_type, status, 
				       COALESCE(auth_mode, 'token'), COALESCE(auth_token, ''), revoked_at, COALESCE(revoked_reason, ''), COALESCE(firmware_version, 'v1.0.0'), metadata, created_at, updated_at
				FROM devices
				WHERE tenant_id IN (
					SELECT id FROM tenants WHERE owner_id = $1 OR owner_id = $2 OR (owner_email != '' AND owner_email = $3)
				)
				  AND ($4 = '' OR channel_id = $4)
				  AND ($5 = '' OR status = $5)
				ORDER BY created_at DESC;
			`
			rows, err = h.DB.Query(query, caller.UserID, caller.Username, caller.Email, channelID, status)
		}

		if err == nil {
			defer rows.Close()
			devices := make([]models.Device, 0)
			for rows.Next() {
				var d models.Device
				var metadataBytes []byte
				var revAt sql.NullTime
				if err := rows.Scan(
					&d.ID, &d.TenantID, &d.ChannelID, &d.DeviceID, &d.Name, &d.DeviceType, &d.Status,
					&d.AuthMode, &d.AuthToken, &revAt, &d.RevokedReason, &d.FirmwareVersion,
					&metadataBytes, &d.CreatedAt, &d.UpdatedAt,
				); err == nil {
					if revAt.Valid {
						t := revAt.Time
						d.RevokedAt = &t
					}
					d.Metadata = json.RawMessage(metadataBytes)
					d.AuthToken = maskDeviceToken(d.AuthToken)
					var fp string
					var exp time.Time
					if cErr := h.DB.QueryRow(`
						SELECT fingerprint_sha256, not_after
						FROM device_certificates
						WHERE tenant_id::text = $1 AND device_id = $2 AND status = 'ACTIVE'
						ORDER BY created_at DESC LIMIT 1;
					`, d.TenantID, d.DeviceID).Scan(&fp, &exp); cErr == nil {
						d.CertFingerprint = fp
						d.CertExpiresAt = &exp
					}
					devices = append(devices, d)
				}
			}
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"count":   len(devices),
				"devices": devices,
			})
			return
		}
		log.Printf("[Warning] Database query failed, using in-memory fallback: %v", err)
	}

	// In-memory fallback
	h.mu.RLock()
	defer h.mu.RUnlock()
	devices := make([]models.Device, 0)
	for _, d := range h.memDevices {
		if caller.Role != "admin" {
			if !userTenantMap[d.TenantID] {
				continue
			}
		}
		if tenantID != "" && d.TenantID != tenantID {
			continue
		}
		if channelID != "" && d.ChannelID != channelID {
			continue
		}
		if status != "" && d.Status != status {
			continue
		}
		dc := d
		dc.AuthToken = maskDeviceToken(dc.AuthToken)
		if dc.AuthMode == "" {
			dc.AuthMode = "token"
		}
		for _, c := range h.memDeviceCerts {
			if c.TenantID == dc.TenantID && c.DeviceID == dc.DeviceID && c.Status == "ACTIVE" {
				if dc.CertExpiresAt == nil || c.NotAfter.After(*dc.CertExpiresAt) {
					dc.CertFingerprint = c.FingerprintSHA256
					exp := c.NotAfter
					dc.CertExpiresAt = &exp
				}
			}
		}
		devices = append(devices, dc)
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"count":   len(devices),
		"devices": devices,
	})
}

// GetLatestTelemetry handles GET /api/v1/devices/{id}/telemetry/latest
func (h *APIHandler) GetLatestTelemetry(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required")
		return
	}
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "Device ID is required in URL path")
		return
	}

	tenantHint := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	device, code, msg := h.resolveDeviceForCaller(caller, tenantHint, id)
	if code == http.StatusForbidden {
		writeError(w, code, msg)
		return
	}
	var err error
	if code != http.StatusOK {
		err = sql.ErrNoRows
	}

	// 1. High-Performance Redis L1 Cache Lookup (O(1) memory read)
	if h.redisCache != nil && err == nil {
		if cachedBytes, found := h.redisCache.GetLatestTelemetry(device.TenantID, device.DeviceID); found {
			var lt models.LatestTelemetry
			if json.Unmarshal(cachedBytes, &lt) == nil {
				w.Header().Set("X-Cache", "HIT-REDIS")
				writeJSON(w, http.StatusOK, lt)
				return
			}
		}
	}

	if h.isDBReady() {
		if err == nil {
			query := `
				SELECT tenant_id, device_id, time, payload, updated_at
				FROM latest_telemetry
				WHERE tenant_id = $1 AND device_id = $2;
			`

			var lt models.LatestTelemetry
			var payloadBytes []byte
			err = h.DB.QueryRow(query, device.TenantID, device.DeviceID).Scan(
				&lt.TenantID, &lt.DeviceID, &lt.Time, &payloadBytes, &lt.UpdatedAt,
			)
			if err == nil {
				lt.Payload = json.RawMessage(payloadBytes)
				// Backfill Redis cache on DB read
				if h.redisCache != nil {
					ltData, _ := json.Marshal(lt)
					_ = h.redisCache.SetLatestTelemetry(device.TenantID, device.DeviceID, ltData, 24*time.Hour)
				}
				w.Header().Set("X-Cache", "MISS-DB")
				writeJSON(w, http.StatusOK, lt)
				return
			}
		}
	}

	// In-memory fallback (strictly scoped to resolved device; never fall back to Default Organization)
	h.mu.RLock()
	defer h.mu.RUnlock()
	if err == nil && device != nil {
		if lt, ok := h.memLatest[deviceKey(device.TenantID, device.DeviceID)]; ok {
			writeJSON(w, http.StatusOK, lt)
			return
		}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"device_id": id,
		"message":   "No telemetry recorded for this device yet",
		"latest":    nil,
	})
}

func isValidUUID(u string) bool {
	if len(u) != 36 {
		return false
	}
	for i, r := range u {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if r != '-' {
				return false
			}
		} else {
			if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
				return false
			}
		}
	}
	return true
}

func generateSecureToken(prefix string) string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return fmt.Sprintf("tok_%s_%x", prefix, b)
}

func downsampleRecords(records []models.TelemetryRecord, resolution string) []models.TelemetryRecord {
	var bucketDuration time.Duration
	switch resolution {
	case "1m":
		bucketDuration = time.Minute
	case "5m":
		bucketDuration = 5 * time.Minute
	case "1h":
		bucketDuration = time.Hour
	default:
		return records
	}

	type bucketAgg struct {
		bucket   time.Time
		tenantID string
		deviceID string
		tempSum  float64
		tempMin  float64
		tempMax  float64
		hasTemp  bool
		humSum   float64
		humMin   float64
		humMax   float64
		hasHum   bool
		rssiSum  float64
		hasRssi  bool
		count    int64
	}

	buckets := make(map[time.Time]*bucketAgg)
	orderKeys := make([]time.Time, 0)

	for _, r := range records {
		bTime := r.Time.Truncate(bucketDuration)
		bag, exists := buckets[bTime]
		if !exists {
			bag = &bucketAgg{
				bucket:   bTime,
				tenantID: r.TenantID,
				deviceID: r.DeviceID,
			}
			buckets[bTime] = bag
			orderKeys = append(orderKeys, bTime)
		}

		var m map[string]interface{}
		if err := json.Unmarshal(r.Payload, &m); err == nil {
			if v, ok := m["temperature_c"].(float64); ok {
				if !bag.hasTemp {
					bag.tempMin = v
					bag.tempMax = v
					bag.hasTemp = true
				} else {
					if v < bag.tempMin {
						bag.tempMin = v
					}
					if v > bag.tempMax {
						bag.tempMax = v
					}
				}
				bag.tempSum += v
			}
			if v, ok := m["humidity_pct"].(float64); ok {
				if !bag.hasHum {
					bag.humMin = v
					bag.humMax = v
					bag.hasHum = true
				} else {
					if v < bag.humMin {
						bag.humMin = v
					}
					if v > bag.humMax {
						bag.humMax = v
					}
				}
				bag.humSum += v
			}
			if v, ok := m["wifi_rssi"].(float64); ok {
				bag.rssiSum += v
				bag.hasRssi = true
			}
		}
		bag.count++
	}

	result := make([]models.TelemetryRecord, 0, len(orderKeys))
	for _, k := range orderKeys {
		bag := buckets[k]
		payload := map[string]interface{}{
			"sample_count": bag.count,
		}
		if bag.hasTemp && bag.count > 0 {
			payload["temperature_c"] = math.Round((bag.tempSum/float64(bag.count))*100) / 100
			payload["temperature_c_min"] = bag.tempMin
			payload["temperature_c_max"] = bag.tempMax
		}
		if bag.hasHum && bag.count > 0 {
			payload["humidity_pct"] = math.Round((bag.humSum/float64(bag.count))*100) / 100
			payload["humidity_pct_min"] = bag.humMin
			payload["humidity_pct_max"] = bag.humMax
		}
		if bag.hasRssi && bag.count > 0 {
			payload["wifi_rssi"] = math.Round((bag.rssiSum/float64(bag.count))*100) / 100
		}
		pBytes, _ := json.Marshal(payload)
		result = append(result, models.TelemetryRecord{
			Time:      bag.bucket,
			TenantID:  bag.tenantID,
			DeviceID:  bag.deviceID,
			Payload:   pBytes,
			CreatedAt: bag.bucket,
		})
	}
	return result
}

// GetTelemetryHistory handles GET /api/v1/devices/{id}/telemetry/history
func (h *APIHandler) GetTelemetryHistory(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required")
		return
	}
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "Device ID is required in URL path")
		return
	}

	tenantHint := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	device, code, msg := h.resolveDeviceForCaller(caller, tenantHint, id)
	if code == http.StatusForbidden {
		writeError(w, code, msg)
		return
	}
	var err error
	if code != http.StatusOK {
		err = sql.ErrNoRows
	}

	limitStr := r.URL.Query().Get("limit")
	limit := 100
	if limitStr != "" {
		if parsed, err := strconv.Atoi(limitStr); err == nil && parsed > 0 {
			if parsed > 1000 {
				limit = 1000
			} else {
				limit = parsed
			}
		}
	}

	resolution := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("resolution")))
	if resolution != "1m" && resolution != "5m" && resolution != "1h" {
		resolution = "raw"
	}

	if h.isDBReady() {
		if err == nil && device != nil {
			order := strings.ToUpper(r.URL.Query().Get("order"))
			if order != "ASC" {
				order = "DESC"
			}

			var startTime, endTime *time.Time
			if startStr := r.URL.Query().Get("start"); startStr != "" {
				if t, err := time.Parse(time.RFC3339, startStr); err == nil {
					startTime = &t
				}
			} else if fromStr := r.URL.Query().Get("from"); fromStr != "" {
				if t, err := time.Parse(time.RFC3339, fromStr); err == nil {
					startTime = &t
				}
			}

			if endStr := r.URL.Query().Get("end"); endStr != "" {
				if t, err := time.Parse(time.RFC3339, endStr); err == nil {
					endTime = &t
				}
			} else if toStr := r.URL.Query().Get("to"); toStr != "" {
				if t, err := time.Parse(time.RFC3339, toStr); err == nil {
					endTime = &t
				}
			}

			// Continuous Aggregate query when downsampled resolution requested
			if resolution == "1m" || resolution == "5m" || resolution == "1h" {
				viewName := "telemetry_" + resolution
				aggQuery := fmt.Sprintf(`
					SELECT bucket, tenant_id, device_id, 
					       COALESCE(avg_temperature, 0), COALESCE(min_temperature, 0), COALESCE(max_temperature, 0),
					       COALESCE(avg_humidity, 0), COALESCE(min_humidity, 0), COALESCE(max_humidity, 0),
					       COALESCE(avg_wifi_rssi, 0), COALESCE(sample_count, 0)
					FROM %s
					WHERE tenant_id = $1 AND device_id = $2
					  AND ($3::timestamptz IS NULL OR bucket >= $3)
					  AND ($4::timestamptz IS NULL OR bucket <= $4)
					ORDER BY bucket %s
					LIMIT $5;
				`, viewName, order)

				aggRows, aggErr := h.DB.Query(aggQuery, device.TenantID, device.DeviceID, startTime, endTime, limit)
				if aggErr == nil {
					defer aggRows.Close()
					records := make([]models.TelemetryRecord, 0)
					for aggRows.Next() {
						var bucket time.Time
						var tID, dID string
						var avgTemp, minTemp, maxTemp, avgHum, minHum, maxHum, avgRssi float64
						var count int64
						if err := aggRows.Scan(&bucket, &tID, &dID, &avgTemp, &minTemp, &maxTemp, &avgHum, &minHum, &maxHum, &avgRssi, &count); err == nil {
							pMap := map[string]interface{}{
								"temperature_c":     math.Round(avgTemp*100) / 100,
								"temperature_c_min": math.Round(minTemp*100) / 100,
								"temperature_c_max": math.Round(maxTemp*100) / 100,
								"humidity_pct":      math.Round(avgHum*100) / 100,
								"humidity_pct_min":  math.Round(minHum*100) / 100,
								"humidity_pct_max":  math.Round(maxHum*100) / 100,
								"wifi_rssi":         math.Round(avgRssi*100) / 100,
								"sample_count":      count,
							}
							pBytes, _ := json.Marshal(pMap)
							records = append(records, models.TelemetryRecord{
								Time:      bucket,
								TenantID:  tID,
								DeviceID:  dID,
								Payload:   pBytes,
								CreatedAt: bucket,
							})
						}
					}
					writeJSON(w, http.StatusOK, map[string]interface{}{
						"device_id":  device.DeviceID,
						"tenant_id":  device.TenantID,
						"resolution": resolution,
						"count":      len(records),
						"history":    records,
					})
					return
				}
			}

			// Raw telemetry query
			var query string
			if order == "ASC" {
				query = `
					SELECT time, tenant_id, device_id, payload, created_at
					FROM (
						SELECT time, tenant_id, device_id, payload, created_at
						FROM telemetry
						WHERE tenant_id = $1 AND device_id = $2
						  AND ($3::timestamptz IS NULL OR time >= $3)
						  AND ($4::timestamptz IS NULL OR time <= $4)
						ORDER BY time DESC
						LIMIT $5
					) sub
					ORDER BY time ASC;
				`
			} else {
				query = `
					SELECT time, tenant_id, device_id, payload, created_at
					FROM telemetry
					WHERE tenant_id = $1 AND device_id = $2
					  AND ($3::timestamptz IS NULL OR time >= $3)
					  AND ($4::timestamptz IS NULL OR time <= $4)
					ORDER BY time DESC
					LIMIT $5;
				`
			}

			rows, err := h.DB.Query(query, device.TenantID, device.DeviceID, startTime, endTime, limit)
			if err == nil {
				defer rows.Close()
				records := make([]models.TelemetryRecord, 0)
				for rows.Next() {
					var tr models.TelemetryRecord
					var payloadBytes []byte
					if err := rows.Scan(&tr.Time, &tr.TenantID, &tr.DeviceID, &payloadBytes, &tr.CreatedAt); err == nil {
						tr.Payload = json.RawMessage(payloadBytes)
						records = append(records, tr)
					}
				}

				if resolution == "1m" || resolution == "5m" || resolution == "1h" {
					records = downsampleRecords(records, resolution)
				}

				writeJSON(w, http.StatusOK, map[string]interface{}{
					"device_id":  device.DeviceID,
					"tenant_id":  device.TenantID,
					"resolution": resolution,
					"count":      len(records),
					"history":    records,
				})
				return
			}
		}
	}

	// In-memory fallback (strictly scoped to resolved device; never leak Default Organization history)
	if err != nil || device == nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"device_id":  id,
			"tenant_id":  tenantHint,
			"resolution": resolution,
			"count":      0,
			"history":    []models.TelemetryRecord{},
		})
		return
	}

	h.mu.RLock()
	defer h.mu.RUnlock()
	targetTenant := device.TenantID
	targetDeviceID := device.DeviceID
	records := h.memHistory[deviceKey(targetTenant, targetDeviceID)]
	if records == nil {
		records = make([]models.TelemetryRecord, 0)
	}

	if resolution == "1m" || resolution == "5m" || resolution == "1h" {
		records = downsampleRecords(records, resolution)
	}

	if len(records) > limit {
		records = records[len(records)-limit:]
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"device_id":  targetDeviceID,
		"tenant_id":  targetTenant,
		"resolution": resolution,
		"count":      len(records),
		"history":    records,
	})
}

// RegenerateDeviceToken handles POST /api/v1/devices/{id}/token
func (h *APIHandler) RegenerateDeviceToken(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required")
		return
	}

	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "Device ID is required in URL path")
		return
	}

	tenantHint := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	dev, code, msg := h.resolveDeviceForCaller(caller, tenantHint, id)
	if code != http.StatusOK {
		writeError(w, code, msg)
		return
	}

	newToken := generateSecureToken(dev.DeviceID)
	tokenHash := hashDeviceToken(newToken)
	tokenEnc := h.encryptDeviceToken(newToken)
	masked := maskDeviceToken(newToken)

	h.mu.Lock()
	k := deviceKey(dev.TenantID, dev.DeviceID)
	if d, exists := h.memDevices[k]; exists {
		d.AuthToken = masked
		d.AuthTokenHash = tokenHash
		d.AuthTokenEnc = tokenEnc
		d.UpdatedAt = time.Now().UTC()
		h.memDevices[k] = d
	} else {
		devCopy := *dev
		devCopy.AuthToken = masked
		devCopy.AuthTokenHash = tokenHash
		devCopy.AuthTokenEnc = tokenEnc
		devCopy.UpdatedAt = time.Now().UTC()
		h.memDevices[k] = devCopy
	}
	h.mu.Unlock()

	if h.isDBReady() {
		_, _ = h.DB.Exec("UPDATE devices SET auth_token = $1, auth_token_hash = $2, auth_token_enc = $3, updated_at = NOW() WHERE tenant_id::text = $4 AND (device_id = $5 OR id::text = $5)", masked, tokenHash, tokenEnc, dev.TenantID, dev.DeviceID)
	}

	h.syncDeviceMQTTCredentials(dev.TenantID, dev.DeviceID, newToken)
	h.recordProvisioningAudit(dev.TenantID, dev.DeviceID, "device.token_rotated", caller.Username, h.resolveClientIP(r), "", nil)

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":        "success",
		"tenant_id":     dev.TenantID,
		"device_id":     dev.DeviceID,
		"auth_token":    newToken,
		"mqtt_username": fmt.Sprintf("%s:%s", dev.TenantID, dev.DeviceID),
		"message":       "Device security token regenerated successfully",
	})
}

// RevealDeviceToken handles GET /api/v1/devices/{id}/token
// Returns the decrypted per-device auth token only to an authenticated workspace owner or administrator.
func (h *APIHandler) RevealDeviceToken(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required")
		return
	}

	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "Device ID is required in URL path")
		return
	}

	tenantHint := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	dev, code, msg := h.resolveDeviceForCaller(caller, tenantHint, id)
	if code != http.StatusOK {
		writeError(w, code, msg)
		return
	}

	if strings.TrimSpace(dev.AuthTokenEnc) == "" {
		writeError(w, http.StatusNotFound, "Auth token was created before reveal support and only its hash is stored. Click Rotate to generate a viewable token.")
		return
	}

	rawToken, err := h.decryptDeviceToken(dev.AuthTokenEnc)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Could not decrypt stored auth token. Click Rotate to generate a new token.")
		return
	}

	h.recordProvisioningAudit(dev.TenantID, dev.DeviceID, "device.token_revealed", caller.Username, h.resolveClientIP(r), "", nil)

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":        "success",
		"tenant_id":     dev.TenantID,
		"device_id":     dev.DeviceID,
		"auth_token":    rawToken,
		"mqtt_username": fmt.Sprintf("%s:%s", dev.TenantID, dev.DeviceID),
	})
}

func (h *APIHandler) extractDeviceToken(r *http.Request) string {
	if tok := strings.TrimSpace(r.Header.Get("X-Device-Token")); tok != "" {
		return tok
	}
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(authHeader, "Bearer ") {
		tok := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
		// Ignore JWT tokens (which have 2 dots) when looking for device token
		if tok != "" && strings.Count(tok, ".") != 2 {
			return tok
		}
	}
	if tok := strings.TrimSpace(r.URL.Query().Get("device_token")); tok != "" {
		return tok
	}
	return ""
}

func (h *APIHandler) authenticateDeviceRequest(r *http.Request, tenantHint, deviceID string) (*models.Device, int, string) {
	tenantHint = strings.TrimSpace(tenantHint)

	// 0. Check mTLS client certificate authentication first (direct TLS or trusted reverse proxy)
	if certDev, certCode, certMsg, usedCert := h.authenticateDeviceCertRequest(r, tenantHint, deviceID); usedCert {
		return certDev, certCode, certMsg
	}

	token := h.extractDeviceToken(r)
	if token == "" {
		return nil, http.StatusUnauthorized, "Unauthorized: device auth token or mTLS client certificate required"
	}

	tokenHash := hashDeviceToken(token)

	// 1. Fast-path lookup in warm in-memory device registry
	var dev *models.Device
	h.mu.RLock()
	if tenantHint != "" {
		if d, ok := h.memDevices[deviceKey(tenantHint, deviceID)]; ok && d.AuthTokenHash != "" {
			dc := d
			dev = &dc
		}
	}
	if dev == nil {
		for _, d := range h.memDevices {
			if (d.DeviceID == deviceID || d.ID == deviceID) && (tenantHint == "" || d.TenantID == tenantHint) {
				if d.AuthTokenHash != "" && hmac.Equal([]byte(d.AuthTokenHash), []byte(tokenHash)) {
					dc := d
					dev = &dc
					break
				}
			}
		}
	}
	h.mu.RUnlock()

	// 2. Fallback to DB on cache miss (e.g. cold start after server reboot) and warm cache
	if dev == nil && h.isDBReady() {
		var row *sql.Row
		if tenantHint != "" {
			row = h.DB.QueryRow(`
				SELECT id, tenant_id, COALESCE(channel_id::text, ''), device_id, name, device_type, status,
				       COALESCE(auth_mode, 'token'), COALESCE(auth_token, ''), COALESCE(auth_token_hash, ''), COALESCE(auth_token_enc, ''),
				       revoked_at, COALESCE(revoked_reason, ''), COALESCE(firmware_version, 'v1.0.0'),
				       metadata, created_at, updated_at
				FROM devices
				WHERE tenant_id::text = $1 AND (id::text = $2 OR device_id = $2)
				LIMIT 1;
			`, tenantHint, deviceID)
		} else {
			row = h.DB.QueryRow(`
				SELECT id, tenant_id, COALESCE(channel_id::text, ''), device_id, name, device_type, status,
				       COALESCE(auth_mode, 'token'), COALESCE(auth_token, ''), COALESCE(auth_token_hash, ''), COALESCE(auth_token_enc, ''),
				       revoked_at, COALESCE(revoked_reason, ''), COALESCE(firmware_version, 'v1.0.0'),
				       metadata, created_at, updated_at
				FROM devices
				WHERE auth_token_hash = $1 AND (id::text = $2 OR device_id = $2)
				LIMIT 1;
			`, tokenHash, deviceID)
		}

		var d models.Device
		var metadataBytes []byte
		var revAt sql.NullTime
		if err := row.Scan(
			&d.ID, &d.TenantID, &d.ChannelID, &d.DeviceID, &d.Name, &d.DeviceType, &d.Status,
			&d.AuthMode, &d.AuthToken, &d.AuthTokenHash, &d.AuthTokenEnc,
			&revAt, &d.RevokedReason, &d.FirmwareVersion,
			&metadataBytes, &d.CreatedAt, &d.UpdatedAt,
		); err == nil {
			if revAt.Valid {
				t := revAt.Time
				d.RevokedAt = &t
			}
			d.Metadata = json.RawMessage(metadataBytes)
			dev = &d
			h.mu.Lock()
			h.memDevices[deviceKey(d.TenantID, d.DeviceID)] = d
			h.mu.Unlock()
		}
	}

	if dev == nil {
		return nil, http.StatusUnauthorized, "Unauthorized: device is not provisioned or auth token is invalid"
	}

	if dev.RevokedAt != nil || strings.EqualFold(dev.Status, "revoked") {
		return nil, http.StatusForbidden, "Forbidden: device provisioning has been revoked"
	}

	if tenantHint != "" && dev.TenantID != tenantHint {
		return nil, http.StatusForbidden, "Forbidden: device does not belong to target workspace"
	}

	if dev.AuthTokenHash == "" || !hmac.Equal([]byte(dev.AuthTokenHash), []byte(tokenHash)) {
		return nil, http.StatusUnauthorized, "Unauthorized: invalid device auth token"
	}

	return dev, http.StatusOK, ""
}

// ProcessTelemetryWithToken validates an optional (or required via REQUIRE_MQTT_DEVICE_TOKEN) device auth_token
// before delegating to ProcessTelemetry. Devices authenticated via mTLS X.509 certificates do not carry static passwords.
func (h *APIHandler) ProcessTelemetryWithToken(tenantID, channelID, deviceID, authToken string, telemetryTime time.Time, payloadData []byte) error {
	effectiveTenant := strings.TrimSpace(tenantID)
	if effectiveTenant == "" {
		effectiveTenant = "a0000000-0000-0000-0000-000000000001"
	}

	var preResolved *models.Device
	if strings.TrimSpace(authToken) != "" {
		dev, err := h.resolveDeviceForTenant(effectiveTenant, deviceID)
		if err != nil {
			return fmt.Errorf("device '%s' is not provisioned in tenant '%s'", deviceID, effectiveTenant)
		}
		if dev.RevokedAt != nil || strings.EqualFold(dev.Status, "revoked") {
			return fmt.Errorf("device '%s' provisioning has been revoked", deviceID)
		}
		if dev.AuthTokenHash == "" || !hmac.Equal([]byte(dev.AuthTokenHash), []byte(hashDeviceToken(authToken))) {
			return fmt.Errorf("invalid device auth_token for device '%s'", deviceID)
		}
		preResolved = dev
	} else if strings.EqualFold(os.Getenv("REQUIRE_MQTT_DEVICE_TOKEN"), "true") {
		dev, err := h.resolveDeviceForTenant(effectiveTenant, deviceID)
		if err != nil || !strings.EqualFold(dev.AuthMode, "mtls") {
			return fmt.Errorf("device auth_token is required for MQTT ingestion")
		}
		if dev.RevokedAt != nil || strings.EqualFold(dev.Status, "revoked") {
			return fmt.Errorf("device '%s' provisioning has been revoked", deviceID)
		}
		preResolved = dev
	}

	return h.processTelemetryWithDevice(tenantID, channelID, deviceID, telemetryTime, payloadData, preResolved)
}

// ProcessTelemetry is the central thread-safe ingestion method used by both HTTP and MQTT subscribers.
// It enforces device registration unless ALLOW_AUTO_PROVISION=true is explicitly enabled.
func (h *APIHandler) ProcessTelemetry(tenantID, channelID, deviceID string, telemetryTime time.Time, payloadData []byte) error {
	return h.processTelemetryWithDevice(tenantID, channelID, deviceID, telemetryTime, payloadData, nil)
}

func (h *APIHandler) processTelemetryWithDevice(tenantID, channelID, deviceID string, telemetryTime time.Time, payloadData []byte, preResolvedDev *models.Device) error {
	if deviceID == "" {
		return fmt.Errorf("device_id is required")
	}

	if preResolvedDev == nil {
		if tenantID == "" {
			tenantID = "a0000000-0000-0000-0000-000000000001"
		} else if !isValidUUID(tenantID) {
			if h.isDBReady() {
				var realID string
				if err := h.DB.QueryRow("SELECT id::text FROM tenants WHERE slug = $1 LIMIT 1", tenantID).Scan(&realID); err == nil && realID != "" {
					tenantID = realID
				} else {
					return fmt.Errorf("unknown tenant '%s'", tenantID)
				}
			} else {
				h.mu.RLock()
				found := false
				for tid, t := range h.memTenants {
					if t.Slug == tenantID {
						tenantID = tid
						found = true
						break
					}
				}
				h.mu.RUnlock()
				if !found {
					return fmt.Errorf("unknown tenant '%s'", tenantID)
				}
			}
		}

		if !h.tenantExists(tenantID) {
			return fmt.Errorf("tenant '%s' does not exist", tenantID)
		}
	} else {
		tenantID = preResolvedDev.TenantID
	}

	if telemetryTime.IsZero() {
		telemetryTime = time.Now().UTC()
	}

	existingDevPtr := preResolvedDev
	var resolveErr error
	if existingDevPtr == nil {
		// Ensure device is provisioned in this tenant (unless dev auto-provision is explicitly enabled)
		existingDevPtr, resolveErr = h.resolveDeviceForTenant(tenantID, deviceID)
		if resolveErr != nil && !h.isAutoProvisionEnabled() {
			return fmt.Errorf("device '%s' is not provisioned in tenant '%s'", deviceID, tenantID)
		}
	}
	if existingDevPtr != nil && (existingDevPtr.RevokedAt != nil || strings.EqualFold(existingDevPtr.Status, "revoked")) {
		return fmt.Errorf("device '%s' provisioning has been revoked", deviceID)
	}

	// Extract optional reported firmware_version from telemetry payload
	var reportedFW string
	var payloadMap map[string]interface{}
	if err := json.Unmarshal(payloadData, &payloadMap); err == nil {
		if fw, ok := payloadMap["firmware_version"].(string); ok {
			reportedFW = strings.TrimSpace(fw)
		}
	}

	// 1. Thread-safe in-memory cache update keyed by tenant+device
	now := time.Now().UTC()
	k := deviceKey(tenantID, deviceID)
	shouldUpdateDeviceDB := false
	h.mu.Lock()
	existingDev, exists := h.memDevices[k]
	if !exists {
		if resolveErr == nil && existingDevPtr != nil {
			existingDev = *existingDevPtr
			shouldUpdateDeviceDB = existingDev.Status != "online" ||
				(channelID != "" && existingDev.ChannelID != channelID) ||
				(reportedFW != "" && existingDev.FirmwareVersion != reportedFW) ||
				now.Sub(existingDev.UpdatedAt) >= 10*time.Second
			existingDev.Status = "online"
			if reportedFW != "" {
				existingDev.FirmwareVersion = reportedFW
			}
			if shouldUpdateDeviceDB {
				existingDev.UpdatedAt = now
			}
			if channelID != "" {
				existingDev.ChannelID = channelID
			}
		} else {
			shouldUpdateDeviceDB = true
			rawTok := generateSecureToken(deviceID)
			fwVer := "v1.0.0"
			if reportedFW != "" {
				fwVer = reportedFW
			}
			existingDev = models.Device{
				ID:              deviceID,
				TenantID:        tenantID,
				ChannelID:       channelID,
				DeviceID:        deviceID,
				Name:            deviceID,
				DeviceType:      "ESP32",
				Status:          "online",
				AuthToken:       maskDeviceToken(rawTok),
				AuthTokenHash:   hashDeviceToken(rawTok),
				AuthTokenEnc:    h.encryptDeviceToken(rawTok),
				FirmwareVersion: fwVer,
				Metadata:        json.RawMessage(`{}`),
				CreatedAt:       now,
				UpdatedAt:       now,
			}
		}
	} else {
		shouldUpdateDeviceDB = existingDev.Status != "online" ||
			(channelID != "" && existingDev.ChannelID != channelID) ||
			(reportedFW != "" && existingDev.FirmwareVersion != reportedFW) ||
			now.Sub(existingDev.UpdatedAt) >= 10*time.Second
		existingDev.Status = "online"
		if reportedFW != "" {
			existingDev.FirmwareVersion = reportedFW
		} else if existingDev.FirmwareVersion == "" {
			existingDev.FirmwareVersion = "v1.0.0"
		}
		if shouldUpdateDeviceDB {
			existingDev.UpdatedAt = now
		}
		if channelID != "" {
			existingDev.ChannelID = channelID
		}
	}
	h.memDevices[k] = existingDev

	lt := models.LatestTelemetry{
		TenantID:  tenantID,
		DeviceID:  deviceID,
		Time:      telemetryTime,
		Payload:   json.RawMessage(payloadData),
		UpdatedAt: now,
	}
	h.memLatest[k] = lt

	record := models.TelemetryRecord{
		Time:      telemetryTime,
		TenantID:  tenantID,
		DeviceID:  deviceID,
		Payload:   json.RawMessage(payloadData),
		CreatedAt: now,
	}
	h.memHistory[k] = append(h.memHistory[k], record)
	if len(h.memHistory[k]) > 500 {
		h.memHistory[k] = h.memHistory[k][len(h.memHistory[k])-500:]
	}
	h.mu.Unlock()

	// Update Redis L1 Cache outside the global mutex so concurrent writes do not serialize on network I/O
	if h.redisCache != nil {
		if ltBytes, err := json.Marshal(lt); err == nil {
			_ = h.redisCache.SetLatestTelemetry(tenantID, deviceID, ltBytes, 24*time.Hour)
		}
	}

	// Zero-latency real-time SSE broadcast
	if h.sseBroker != nil {
		h.sseBroker.BroadcastTenant(tenantID, "telemetry", lt)
	}

	// 2. Persist to TimescaleDB if connected (never creates stub tenants!)
	if h.isDBReady() {
		if resolveErr == nil {
			if shouldUpdateDeviceDB {
				if channelID != "" && reportedFW != "" {
					_, _ = h.DB.Exec(`UPDATE devices SET status = 'online', channel_id = $3, firmware_version = $4, updated_at = NOW() WHERE tenant_id = $1 AND device_id = $2`, tenantID, deviceID, channelID, reportedFW)
				} else if channelID != "" {
					_, _ = h.DB.Exec(`UPDATE devices SET status = 'online', channel_id = $3, updated_at = NOW() WHERE tenant_id = $1 AND device_id = $2`, tenantID, deviceID, channelID)
				} else if reportedFW != "" {
					_, _ = h.DB.Exec(`UPDATE devices SET status = 'online', firmware_version = $3, updated_at = NOW() WHERE tenant_id = $1 AND device_id = $2`, tenantID, deviceID, reportedFW)
				} else {
					_, _ = h.DB.Exec(`UPDATE devices SET status = 'online', updated_at = NOW() WHERE tenant_id = $1 AND device_id = $2`, tenantID, deviceID)
				}
			}
		} else if h.isAutoProvisionEnabled() {
			if channelID != "" {
				regQuery := `
					INSERT INTO devices (tenant_id, channel_id, device_id, name, device_type, status, auth_token, auth_token_hash, auth_token_enc)
					VALUES ($1, $2, $3, $3, 'ESP32', 'online', $4, $5, $6)
					ON CONFLICT (tenant_id, device_id) DO UPDATE SET status = 'online', channel_id = EXCLUDED.channel_id, updated_at = NOW();
				`
				_, err := h.DB.Exec(regQuery, tenantID, channelID, deviceID, existingDev.AuthToken, existingDev.AuthTokenHash, existingDev.AuthTokenEnc)
				if err != nil {
					regFallback := `
						INSERT INTO devices (tenant_id, device_id, name, device_type, status, auth_token, auth_token_hash, auth_token_enc)
						VALUES ($1, $2, $2, 'ESP32', 'online', $3, $4, $5)
						ON CONFLICT (tenant_id, device_id) DO UPDATE SET status = 'online', updated_at = NOW();
					`
					_, _ = h.DB.Exec(regFallback, tenantID, deviceID, existingDev.AuthToken, existingDev.AuthTokenHash, existingDev.AuthTokenEnc)
				}
			} else {
				regQuery := `
					INSERT INTO devices (tenant_id, device_id, name, device_type, status, auth_token, auth_token_hash, auth_token_enc)
					VALUES ($1, $2, $2, 'ESP32', 'online', $3, $4, $5)
					ON CONFLICT (tenant_id, device_id) DO UPDATE SET status = 'online', updated_at = NOW();
				`
				_, _ = h.DB.Exec(regQuery, tenantID, deviceID, existingDev.AuthToken, existingDev.AuthTokenHash, existingDev.AuthTokenEnc)
			}
		}

		insertQuery := `
			INSERT INTO telemetry (time, tenant_id, device_id, payload)
			VALUES ($1, $2, $3, $4);
		`
		if _, err := h.DB.Exec(insertQuery, telemetryTime, tenantID, deviceID, payloadData); err != nil {
			log.Printf("[DB] Error inserting telemetry record for %s: %v", deviceID, err)
		}
	}

	// 3. Evaluate dynamic JSON guardrail rules (never hardcoded in if statements)
	h.evaluateRules(tenantID, deviceID, payloadData)

	return nil
}

// IngestDeviceTelemetry handles POST /api/v1/devices/{id}/telemetry
func (h *APIHandler) IngestDeviceTelemetry(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "Device ID is required in URL path")
		return
	}

	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil || len(bodyBytes) == 0 {
		writeError(w, http.StatusBadRequest, "Invalid or empty request body")
		return
	}
	defer r.Body.Close()

	var rawObj map[string]interface{}
	if err := json.Unmarshal(bodyBytes, &rawObj); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}

	tenantHint := strings.TrimSpace(r.Header.Get("X-Tenant-ID"))
	if tenantHint == "" {
		if t, ok := rawObj["tenant_id"].(string); ok && t != "" {
			tenantHint = strings.TrimSpace(t)
		}
	}

	dev, code, msg := h.authenticateDeviceRequest(r, tenantHint, id)
	if code != http.StatusOK {
		writeError(w, code, msg)
		return
	}

	channelID := dev.ChannelID
	if c, ok := rawObj["channel_id"].(string); ok && c != "" {
		channelID = c
	}

	telemetryTime := time.Now().UTC()
	var payloadData []byte

	if wrappedPayload, hasPayload := rawObj["payload"]; hasPayload {
		payloadData, _ = json.Marshal(wrappedPayload)
		if tStr, hasTime := rawObj["time"].(string); hasTime {
			if parsedT, err := time.Parse(time.RFC3339, tStr); err == nil {
				telemetryTime = parsedT
			}
		}
	} else {
		payloadData = bodyBytes
	}

	if err := h.processTelemetryWithDevice(dev.TenantID, channelID, dev.DeviceID, telemetryTime, payloadData, dev); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"status":    "success",
		"message":   "Telemetry ingested successfully",
		"tenant_id": dev.TenantID,
		"device_id": dev.DeviceID,
		"time":      telemetryTime.Format(time.RFC3339Nano),
	})
}

// IngestTelemetry handles POST /api/v1/telemetry
func (h *APIHandler) IngestTelemetry(w http.ResponseWriter, r *http.Request) {
	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil || len(bodyBytes) == 0 {
		writeError(w, http.StatusBadRequest, "Invalid or empty request body")
		return
	}
	defer r.Body.Close()

	var req models.TelemetryIngestPayload
	if err := json.Unmarshal(bodyBytes, &req); err != nil || req.DeviceID == "" {
		writeError(w, http.StatusBadRequest, "JSON must contain at least 'device_id'")
		return
	}

	r.Body = io.NopCloser(strings.NewReader(string(bodyBytes)))
	r.SetPathValue("id", req.DeviceID)
	h.IngestDeviceTelemetry(w, r)
}

// DeleteDevice handles DELETE /api/v1/devices/{id}
func (h *APIHandler) DeleteDevice(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required")
		return
	}
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "Device ID is required in URL path")
		return
	}

	tenantHint := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	dev, code, msg := h.resolveDeviceForCaller(caller, tenantHint, id)
	if code != http.StatusOK {
		if code == http.StatusNotFound && caller.Role == "admin" {
			// Admin cleanup fallback if device is absent
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"status":  "success",
				"message": "Device and telemetry cleared successfully",
			})
			return
		}
		writeError(w, code, msg)
		return
	}

	businessDevID := dev.DeviceID
	k := deviceKey(dev.TenantID, businessDevID)

	h.mu.Lock()
	delete(h.memDevices, k)
	delete(h.memLatest, k)
	delete(h.memHistory, k)
	for ser, c := range h.memDeviceCerts {
		if c.TenantID == dev.TenantID && c.DeviceID == businessDevID {
			delete(h.memDeviceCerts, ser)
		}
	}
	h.mu.Unlock()

	if h.redisCache != nil {
		h.redisCache.DeleteLatestTelemetry(dev.TenantID, businessDevID)
		if id != businessDevID {
			h.redisCache.DeleteLatestTelemetry(dev.TenantID, id)
		}
	}

	if h.isDBReady() {
		_, _ = h.DB.Exec("DELETE FROM device_certificates WHERE tenant_id::text = $1 AND device_id = $2", dev.TenantID, businessDevID)
		_, _ = h.DB.Exec("DELETE FROM devices WHERE tenant_id::text = $1 AND (id::text = $2 OR device_id = $3)", dev.TenantID, id, businessDevID)
		_, _ = h.DB.Exec("DELETE FROM latest_telemetry WHERE tenant_id::text = $1 AND (device_id = $2 OR device_id = $3)", dev.TenantID, id, businessDevID)
		_, _ = h.DB.Exec("DELETE FROM telemetry WHERE tenant_id::text = $1 AND (device_id = $2 OR device_id = $3)", dev.TenantID, id, businessDevID)
		_, _ = h.DB.Exec("DELETE FROM device_commands WHERE tenant_id::text = $1 AND (device_id = $2 OR device_id = $3)", dev.TenantID, id, businessDevID)
	}

	h.revokeDeviceMQTTCredentials(dev.TenantID, businessDevID)
	h.recordProvisioningAudit(dev.TenantID, businessDevID, "device.deleted", caller.Username, h.resolveClientIP(r), "", nil)

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":  "success",
		"message": "Device and telemetry cleared successfully",
	})
}

// ResetDevices handles POST /api/v1/devices/reset
func (h *APIHandler) ResetDevices(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil || caller.Role != "admin" {
		writeError(w, http.StatusForbidden, "Forbidden: administrator privileges required to reset platform devices")
		return
	}

	type revokeTarget struct {
		tenantID string
		deviceID string
	}
	toRevoke := make([]revokeTarget, 0)

	if h.isDBReady() {
		rows, err := h.DB.Query("SELECT tenant_id::text, device_id FROM devices")
		if err == nil {
			for rows.Next() {
				var tID, dID string
				if scanErr := rows.Scan(&tID, &dID); scanErr == nil {
					toRevoke = append(toRevoke, revokeTarget{tenantID: tID, deviceID: dID})
				}
			}
			_ = rows.Close()
		}
	}

	h.mu.Lock()
	for _, d := range h.memDevices {
		toRevoke = append(toRevoke, revokeTarget{tenantID: d.TenantID, deviceID: d.DeviceID})
	}
	h.memDevices = make(map[string]models.Device)
	h.memDeviceCerts = make(map[string]models.DeviceCertificate)
	h.memLatest = make(map[string]models.LatestTelemetry)
	h.memHistory = make(map[string][]models.TelemetryRecord)
	h.mu.Unlock()

	if h.redisCache != nil {
		_ = h.redisCache.FlushAll()
	}

	if h.isDBReady() {
		_, _ = h.DB.Exec("DELETE FROM device_certificates")
		_, _ = h.DB.Exec("DELETE FROM latest_telemetry")
		_, _ = h.DB.Exec("DELETE FROM telemetry")
		_, _ = h.DB.Exec("DELETE FROM devices")
	}

	seen := make(map[string]bool)
	for _, target := range toRevoke {
		k := deviceKey(target.tenantID, target.deviceID)
		if seen[k] {
			continue
		}
		seen[k] = true
		h.revokeDeviceMQTTCredentials(target.tenantID, target.deviceID)
	}
	h.recordProvisioningAudit("", "", "platform.devices_reset", caller.Username, h.resolveClientIP(r), "", map[string]interface{}{
		"revoked_count": len(seen),
	})

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":  "success",
		"message": "All devices and telemetry reset successfully",
	})
}

// SetTelemetryRetention updates the global maximum telemetry records and background prune interval.
func (h *APIHandler) SetTelemetryRetention(maxRecords, pruneIntervalSec int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if maxRecords > 0 {
		h.maxTelemetryRecords = maxRecords
	}
	if pruneIntervalSec > 0 {
		h.pruneIntervalSec = pruneIntervalSec
	}
}

// GetMaxTelemetryRecords returns the maximum telemetry records allowed globally (default: 10,000).
func (h *APIHandler) GetMaxTelemetryRecords() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.maxTelemetryRecords <= 0 {
		return 10000
	}
	return h.maxTelemetryRecords
}

// GetPruneIntervalSec returns the retention worker interval in seconds (default: 30s).
func (h *APIHandler) GetPruneIntervalSec() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.pruneIntervalSec <= 0 {
		return 30
	}
	return h.pruneIntervalSec
}

// PruneOldTelemetry removes older telemetry records from the database and in-memory cache
// when total records exceed maxRecords, keeping strictly the newest maxRecords.
func (h *APIHandler) PruneOldTelemetry(maxRecords int) (int64, error) {
	if maxRecords <= 0 {
		maxRecords = h.GetMaxTelemetryRecords()
	}

	var totalDeleted int64

	// 1. Persistent Database Pruning (TimescaleDB / PostgreSQL)
	if h.isDBReady() {
		var cutoffTime time.Time
		var cutoffCreatedAt time.Time

		// Query the boundary timestamp of the maxRecords-th newest record (0-indexed offset = maxRecords - 1)
		err := h.DB.QueryRow(`
			SELECT time, created_at
			FROM telemetry
			ORDER BY time DESC, created_at DESC
			OFFSET $1 LIMIT 1;
		`, maxRecords-1).Scan(&cutoffTime, &cutoffCreatedAt)

		if err != nil {
			if err != sql.ErrNoRows {
				return totalDeleted, fmt.Errorf("failed checking telemetry retention cutoff: %w", err)
			}
			// When err == sql.ErrNoRows, total records <= maxRecords; nothing to prune in DB.
		} else {
			// Delete all rows strictly older than the cutoff boundary
			res, delErr := h.DB.Exec(`
				DELETE FROM telemetry
				WHERE time < $1 OR (time = $1 AND created_at < $2);
			`, cutoffTime, cutoffCreatedAt)
			if delErr != nil {
				return totalDeleted, fmt.Errorf("failed deleting old telemetry: %w", delErr)
			}
			deletedCount, _ := res.RowsAffected()
			totalDeleted += deletedCount
		}
	}

	// 2. In-Memory Cache Pruning (Resilient Standalone Mode)
	h.mu.Lock()
	defer h.mu.Unlock()

	totalMemRecords := 0
	for _, records := range h.memHistory {
		totalMemRecords += len(records)
	}

	if totalMemRecords > maxRecords {
		type recordRef struct {
			devID string
			time  time.Time
			rec   models.TelemetryRecord
		}
		allRecs := make([]recordRef, 0, totalMemRecords)
		for devID, recs := range h.memHistory {
			for _, r := range recs {
				allRecs = append(allRecs, recordRef{devID: devID, time: r.Time, rec: r})
			}
		}

		// Sort newest to oldest
		sort.Slice(allRecs, func(i, j int) bool {
			return allRecs[i].time.After(allRecs[j].time)
		})

		// Keep only the newest maxRecords
		keptRecs := allRecs[:maxRecords]
		excess := int64(totalMemRecords - maxRecords)

		// Rebuild memHistory grouped by devID while maintaining original chronological order
		newMemHistory := make(map[string][]models.TelemetryRecord)
		for devID := range h.memDevices {
			newMemHistory[devID] = make([]models.TelemetryRecord, 0)
		}
		// Iterate keptRecs in reverse (oldest of kept to newest) so append preserves chronological order
		for i := len(keptRecs) - 1; i >= 0; i-- {
			r := keptRecs[i]
			newMemHistory[r.devID] = append(newMemHistory[r.devID], r.rec)
		}
		h.memHistory = newMemHistory
		totalDeleted += excess
	}

	return totalDeleted, nil
}

// PruneTelemetryHTTP handles POST /api/v1/telemetry/prune
func (h *APIHandler) PruneTelemetryHTTP(w http.ResponseWriter, r *http.Request) {
	maxRecords := h.GetMaxTelemetryRecords()

	if r.Body != nil && r.ContentLength > 0 {
		var req struct {
			MaxRecords int `json:"max_records"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err == nil && req.MaxRecords > 0 {
			maxRecords = req.MaxRecords
		}
	}

	pruned, err := h.PruneOldTelemetry(maxRecords)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("Pruning failed: %v", err))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":         "success",
		"message":        fmt.Sprintf("Pruned %d older telemetry records exceeding %d limit", pruned, maxRecords),
		"pruned_records": pruned,
		"max_records":    maxRecords,
		"timestamp":      time.Now().UTC().Format(time.RFC3339),
	})
}

// GetTelemetryStats handles GET /api/v1/telemetry/stats
func (h *APIHandler) GetTelemetryStats(w http.ResponseWriter, r *http.Request) {
	stats := map[string]interface{}{
		"max_records":        h.GetMaxTelemetryRecords(),
		"prune_interval_sec": h.GetPruneIntervalSec(),
	}

	if h.isDBReady() {
		var total int64
		var oldest, newest sql.NullTime

		err := h.DB.QueryRow(`
			SELECT COUNT(*), MIN(time), MAX(time)
			FROM telemetry;
		`).Scan(&total, &oldest, &newest)

		if err == nil {
			stats["total_records"] = total
			if oldest.Valid {
				stats["oldest_record_time"] = oldest.Time.Format(time.RFC3339)
			} else {
				stats["oldest_record_time"] = nil
			}
			if newest.Valid {
				stats["newest_record_time"] = newest.Time.Format(time.RFC3339)
			} else {
				stats["newest_record_time"] = nil
			}
			stats["storage_mode"] = "timescaledb"
			writeJSON(w, http.StatusOK, stats)
			return
		}
	}

	// In-memory stats fallback
	h.mu.RLock()
	total := 0
	var oldest, newest time.Time
	hasRecords := false

	for _, records := range h.memHistory {
		total += len(records)
		for _, r := range records {
			if !hasRecords {
				oldest = r.Time
				newest = r.Time
				hasRecords = true
			} else {
				if r.Time.Before(oldest) {
					oldest = r.Time
				}
				if r.Time.After(newest) {
					newest = r.Time
				}
			}
		}
	}
	h.mu.RUnlock()

	stats["total_records"] = total
	stats["storage_mode"] = "in-memory"
	if hasRecords {
		stats["oldest_record_time"] = oldest.Format(time.RFC3339)
		stats["newest_record_time"] = newest.Format(time.RFC3339)
	} else {
		stats["oldest_record_time"] = nil
		stats["newest_record_time"] = nil
	}

	writeJSON(w, http.StatusOK, stats)
}

// ProcessCommandAckForTenant handles incoming MQTT command acknowledgments with explicit tenant scoping.
func (h *APIHandler) ProcessCommandAckForTenant(tenantID, deviceID string, payloadData []byte) error {
	var ack struct {
		CommandID string `json:"command_id"`
		DeviceID  string `json:"device_id"`
		Status    string `json:"status"`
		Result    string `json:"result"`
	}
	if err := json.Unmarshal(payloadData, &ack); err != nil {
		return err
	}
	if ack.DeviceID == "" {
		ack.DeviceID = deviceID
	}
	now := time.Now().UTC()

	ackTenantID := strings.TrimSpace(tenantID)
	h.mu.Lock()
	if cmd, exists := h.memCommands[ack.CommandID]; exists {
		cmd.Status = "ACKNOWLEDGED"
		if ack.Status != "" {
			cmd.Status = ack.Status
		}
		cmd.Response = ack.Result
		cmd.AckAt = &now
		h.memCommands[ack.CommandID] = cmd
		if ackTenantID == "" {
			ackTenantID = cmd.TenantID
		}
	}
	h.mu.Unlock()

	if h.isDBReady() && ack.CommandID != "" {
		if ackTenantID == "" {
			_ = h.DB.QueryRow("SELECT COALESCE(tenant_id::text, '') FROM device_commands WHERE id = $1", ack.CommandID).Scan(&ackTenantID)
		}
		_, _ = h.DB.Exec(`
			UPDATE device_commands 
			SET status = $1, response = $2, ack_at = $3
			WHERE id = $4;
		`, ack.Status, ack.Result, now, ack.CommandID)
	}

	if ackTenantID == "" && ack.DeviceID != "" {
		if dev, err := h.resolveDeviceForTenant("", ack.DeviceID); err == nil && dev != nil {
			ackTenantID = dev.TenantID
		}
	}

	if h.sseBroker != nil {
		h.sseBroker.BroadcastTenant(ackTenantID, "command_ack", map[string]interface{}{
			"id":         ack.CommandID,
			"command_id": ack.CommandID,
			"device_id":  ack.DeviceID,
			"status":     ack.Status,
			"response":   ack.Result,
			"result":     ack.Result,
			"ack_at":     now,
			"tenant_id":  ackTenantID,
		})
	}

	return nil
}

// ProcessCommandAck handles incoming MQTT command acknowledgment from hardware
func (h *APIHandler) ProcessCommandAck(deviceID string, payloadData []byte) error {
	return h.ProcessCommandAckForTenant("", deviceID, payloadData)
}

// AcknowledgeCommandHTTP handles POST /api/v1/devices/{id}/command_ack
func (h *APIHandler) AcknowledgeCommandHTTP(w http.ResponseWriter, r *http.Request) {
	deviceID := r.PathValue("id")
	if deviceID == "" {
		writeError(w, http.StatusBadRequest, "Device ID is required in URL path")
		return
	}
	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil || len(bodyBytes) == 0 {
		writeError(w, http.StatusBadRequest, "Invalid or empty request body")
		return
	}
	defer r.Body.Close()

	tenantHint := strings.TrimSpace(r.Header.Get("X-Tenant-ID"))
	dev, code, msg := h.authenticateDeviceRequest(r, tenantHint, deviceID)
	if code != http.StatusOK {
		writeError(w, code, msg)
		return
	}

	if err := h.ProcessCommandAckForTenant(dev.TenantID, dev.DeviceID, bodyBytes); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Failed processing acknowledgment: %v", err))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":  "success",
		"message": "Command acknowledgment registered",
	})
}

// ProcessDeviceStatus updates device online/offline status in memory, in TimescaleDB, and broadcasts via SSE.
func (h *APIHandler) ProcessDeviceStatus(tenantID, deviceID, status string) error {
	if deviceID == "" {
		return fmt.Errorf("device_id is required")
	}

	status = strings.ToLower(strings.TrimSpace(status))
	if status != "online" && status != "offline" {
		status = "offline"
	}
	now := time.Now().UTC()

	h.mu.Lock()
	if tenantID != "" {
		k := deviceKey(tenantID, deviceID)
		if dev, exists := h.memDevices[k]; exists {
			if dev.RevokedAt != nil || strings.EqualFold(dev.Status, "revoked") {
				h.mu.Unlock()
				return fmt.Errorf("device '%s' provisioning has been revoked", deviceID)
			}
			dev.Status = status
			dev.UpdatedAt = now
			h.memDevices[k] = dev
		}
	} else {
		for k, dev := range h.memDevices {
			if dev.DeviceID == deviceID || dev.ID == deviceID {
				if dev.RevokedAt != nil || strings.EqualFold(dev.Status, "revoked") {
					h.mu.Unlock()
					return fmt.Errorf("device '%s' provisioning has been revoked", deviceID)
				}
				dev.Status = status
				dev.UpdatedAt = now
				h.memDevices[k] = dev
				if tenantID == "" {
					tenantID = dev.TenantID
				}
			}
		}
	}
	h.mu.Unlock()

	if h.isDBReady() {
		if tenantID != "" {
			_, _ = h.DB.Exec(`
				UPDATE devices
				SET status = $1, updated_at = $2
				WHERE tenant_id::text = $3 AND (device_id = $4 OR id::text = $4) AND revoked_at IS NULL AND status != 'revoked';
			`, status, now, tenantID, deviceID)
		} else {
			_ = h.DB.QueryRow("SELECT COALESCE(tenant_id::text, '') FROM devices WHERE device_id = $1 OR id::text = $1", deviceID).Scan(&tenantID)
			_, _ = h.DB.Exec(`
				UPDATE devices
				SET status = $1, updated_at = $2
				WHERE (device_id = $3 OR id::text = $3) AND revoked_at IS NULL AND status != 'revoked';
			`, status, now, deviceID)
		}
	}

	if h.sseBroker != nil {
		h.sseBroker.BroadcastTenant(tenantID, "device_status", map[string]interface{}{
			"device_id":  deviceID,
			"status":     status,
			"tenant_id":  tenantID,
			"updated_at": now.Format(time.RFC3339),
		})
	}

	return nil
}

// CheckStaleDevices marks devices as offline if they have not sent telemetry for timeout.
func (h *APIHandler) CheckStaleDevices(timeout time.Duration) (int, error) {
	now := time.Now().UTC()
	cutoff := now.Add(-timeout)
	type staleTarget struct {
		tenantID string
		deviceID string
	}
	staleDevices := make([]staleTarget, 0)

	if h.isDBReady() {
		rows, err := h.DB.Query(`
			SELECT tenant_id::text, device_id
			FROM devices
			WHERE status = 'online' AND updated_at < $1;
		`, cutoff)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var tID, devID string
				if err := rows.Scan(&tID, &devID); err == nil {
					staleDevices = append(staleDevices, staleTarget{tenantID: tID, deviceID: devID})
				}
			}
		}
	} else {
		h.mu.RLock()
		for _, dev := range h.memDevices {
			if dev.Status == "online" && dev.UpdatedAt.Before(cutoff) {
				staleDevices = append(staleDevices, staleTarget{tenantID: dev.TenantID, deviceID: dev.DeviceID})
			}
		}
		h.mu.RUnlock()
	}

	for _, target := range staleDevices {
		_ = h.ProcessDeviceStatus(target.tenantID, target.deviceID, "offline")
		log.Printf("[HEARTBEAT] Device %s (tenant %s) marked offline (no telemetry for >%v)", target.deviceID, target.tenantID, timeout)
	}

	return len(staleDevices), nil
}

// SendCommand handles POST /api/v1/devices/{id}/commands
// Publishes downlink actuation commands to MQTT and logs the command.
func (h *APIHandler) SendCommand(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required")
		return
	}

	deviceID := r.PathValue("id")
	if deviceID == "" {
		writeError(w, http.StatusBadRequest, "Device ID is required in URL path")
		return
	}

	tenantHint := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	dev, code, msg := h.resolveDeviceForCaller(caller, tenantHint, deviceID)
	if code != http.StatusOK {
		writeError(w, code, msg)
		return
	}

	var req struct {
		Action  string          `json:"action"`
		Payload json.RawMessage `json:"payload"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}

	if strings.TrimSpace(req.Action) == "" {
		writeError(w, http.StatusBadRequest, "Command 'action' is required (e.g. set_relay, toggle_led, set_interval, reboot, calibrate)")
		return
	}

	b := make([]byte, 8)
	_, _ = rand.Read(b)
	cmdID := fmt.Sprintf("cmd-%x", b)
	now := time.Now().UTC()

	cmd := models.DeviceCommand{
		ID:       cmdID,
		DeviceID: dev.DeviceID,
		TenantID: dev.TenantID,
		Action:   req.Action,
		Payload:  req.Payload,
		Status:   "SENT",
		SentAt:   now,
	}

	h.mu.Lock()
	h.memCommands[cmdID] = cmd
	h.mu.Unlock()

	if h.isDBReady() {
		_, _ = h.DB.Exec(`
			INSERT INTO device_commands (id, device_id, tenant_id, action, payload, status, sent_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7);
		`, cmd.ID, cmd.DeviceID, cmd.TenantID, cmd.Action, cmd.Payload, cmd.Status, cmd.SentAt)
	}

	// Dispatch downlink via MQTT
	mqttPayload, _ := json.Marshal(map[string]interface{}{
		"command_id": cmd.ID,
		"device_id":  cmd.DeviceID,
		"action":     cmd.Action,
		"payload":    cmd.Payload,
		"sent_at":    cmd.SentAt,
	})

	if h.mqttPub != nil {
		if tenantPub, ok := h.mqttPub.(TenantMQTTPublisher); ok {
			if err := tenantPub.PublishCommandForTenant(dev.TenantID, dev.DeviceID, mqttPayload); err != nil {
				log.Printf("[MQTT] Notice: Command published locally (%v)", err)
			}
		} else if err := h.mqttPub.PublishCommand(dev.DeviceID, mqttPayload); err != nil {
			log.Printf("[MQTT] Notice: Command published locally (%v)", err)
		}
	}

	if h.sseBroker != nil {
		h.sseBroker.BroadcastTenant(cmd.TenantID, "command_sent", cmd)
	}

	writeJSON(w, http.StatusAccepted, map[string]interface{}{
		"status":  "success",
		"message": fmt.Sprintf("Downlink command '%s' dispatched to %s", cmd.Action, cmd.DeviceID),
		"command": cmd,
	})
}

// GetDeviceCommands handles GET /api/v1/devices/{id}/commands
func (h *APIHandler) GetDeviceCommands(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required")
		return
	}
	deviceID := r.PathValue("id")
	if deviceID == "" {
		writeError(w, http.StatusBadRequest, "Device ID is required in URL path")
		return
	}

	tenantHint := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	dev, code, msg := h.resolveDeviceForCaller(caller, tenantHint, deviceID)
	if code != http.StatusOK {
		writeError(w, code, msg)
		return
	}

	if h.isDBReady() {
		rows, err := h.DB.Query(`
			SELECT id, device_id, COALESCE(tenant_id, ''), action, COALESCE(payload, '{}'::jsonb), status, COALESCE(response, ''), sent_at, ack_at
			FROM device_commands
			WHERE device_id = $1 AND (tenant_id = $2 OR tenant_id IS NULL OR tenant_id = '')
			ORDER BY sent_at DESC
			LIMIT 50;
		`, dev.DeviceID, dev.TenantID)
		if err == nil {
			defer rows.Close()
			cmds := make([]models.DeviceCommand, 0)
			for rows.Next() {
				var c models.DeviceCommand
				var pBytes []byte
				if err := rows.Scan(&c.ID, &c.DeviceID, &c.TenantID, &c.Action, &pBytes, &c.Status, &c.Response, &c.SentAt, &c.AckAt); err == nil {
					c.Payload = json.RawMessage(pBytes)
					cmds = append(cmds, c)
				}
			}
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"count":    len(cmds),
				"commands": cmds,
			})
			return
		}
	}

	h.mu.RLock()
	defer h.mu.RUnlock()
	cmds := make([]models.DeviceCommand, 0)
	for _, c := range h.memCommands {
		if c.DeviceID == dev.DeviceID && (c.TenantID == "" || c.TenantID == dev.TenantID) {
			cmds = append(cmds, c)
		}
	}
	sort.Slice(cmds, func(i, j int) bool {
		return cmds[i].SentAt.After(cmds[j].SentAt)
	})
	if len(cmds) > 50 {
		cmds = cmds[:50]
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"count":    len(cmds),
		"commands": cmds,
	})
}

// CreateProvisioningToken handles POST /api/v1/devices/provision-tokens
// Generates a short-lived bootstrap claim token for zero-touch device onboarding.
func (h *APIHandler) CreateProvisioningToken(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required")
		return
	}

	var req struct {
		TenantID     string `json:"tenant_id"`
		ChannelID    string `json:"channel_id"`
		DeviceType   string `json:"device_type"`
		NamePrefix   string `json:"name_prefix"`
		MaxUses      int    `json:"max_uses"`
		TTLMinutes   int    `json:"ttl_minutes"`
		AllowReclaim *bool  `json:"allow_reclaim"`
		RequireMTLS  *bool  `json:"require_mtls"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}

	req.TenantID = strings.TrimSpace(req.TenantID)
	if req.TenantID == "" {
		req.TenantID = caller.TenantID
	}
	if req.TenantID == "" {
		req.TenantID = "a0000000-0000-0000-0000-000000000001"
	}

	if caller.Role != "admin" && !h.userOwnsTenant(caller, req.TenantID) {
		writeError(w, http.StatusForbidden, "Forbidden: you do not have permission to create provisioning tokens for this workspace")
		return
	}
	if !h.tenantExists(req.TenantID) {
		writeError(w, http.StatusNotFound, "Target workspace tenant does not exist")
		return
	}

	if req.MaxUses <= 0 {
		req.MaxUses = 1
	} else if req.MaxUses > 1000 {
		req.MaxUses = 1000
	}

	if req.TTLMinutes <= 0 {
		req.TTLMinutes = 1440 // 24 hours default
	} else if req.TTLMinutes > 43200 {
		req.TTLMinutes = 43200 // 30 days max
	}

	if strings.TrimSpace(req.DeviceType) == "" {
		req.DeviceType = "ESP32 + DHT22"
	}
	if strings.TrimSpace(req.NamePrefix) == "" {
		req.NamePrefix = "ESP32 Sensor"
	}

	provMode := h.GetProvisioningSecurityMode()
	allowReclaim := provMode != ProvisioningModeMTLSStrict
	if req.AllowReclaim != nil {
		allowReclaim = *req.AllowReclaim
	}
	requireMTLS := provMode == ProvisioningModeMTLSStrict
	if req.RequireMTLS != nil {
		requireMTLS = *req.RequireMTLS
	}
	if provMode == ProvisioningModeTokenOnly && requireMTLS {
		writeError(w, http.StatusBadRequest, "require_mtls cannot be enabled while PROVISIONING_SECURITY_MODE=token_only")
		return
	}

	rawBytes := make([]byte, 24)
	if _, err := rand.Read(rawBytes); err != nil {
		writeError(w, http.StatusInternalServerError, "Failed generating secure claim token")
		return
	}
	rawToken := "prov_" + hex.EncodeToString(rawBytes)
	tokenHash := hashDeviceToken(rawToken)
	tokenPrefix := rawToken[:13] + "••••"

	idBytes := make([]byte, 6)
	_, _ = rand.Read(idBytes)
	now := time.Now().UTC()

	pt := models.ProvisioningToken{
		ID:           "pt-" + hex.EncodeToString(idBytes),
		TokenHash:    tokenHash,
		TokenPrefix:  tokenPrefix,
		TenantID:     req.TenantID,
		ChannelID:    strings.TrimSpace(req.ChannelID),
		DeviceType:   strings.TrimSpace(req.DeviceType),
		NamePrefix:   strings.TrimSpace(req.NamePrefix),
		MaxUses:      req.MaxUses,
		UsesCount:    0,
		AllowReclaim: allowReclaim,
		RequireMTLS:  requireMTLS,
		ExpiresAt:    now.Add(time.Duration(req.TTLMinutes) * time.Minute),
		CreatedBy:    caller.UserID,
		CreatedAt:    now,
	}

	if h.isDBReady() {
		var chArg interface{}
		if pt.ChannelID != "" {
			chArg = pt.ChannelID
		}
		_, err := h.DB.Exec(`
			INSERT INTO provisioning_tokens (id, token_hash, token_prefix, tenant_id, channel_id, device_type, name_prefix, max_uses, uses_count, allow_reclaim, require_mtls, expires_at, created_by, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14);
		`, pt.ID, pt.TokenHash, pt.TokenPrefix, pt.TenantID, chArg, pt.DeviceType, pt.NamePrefix, pt.MaxUses, pt.UsesCount, pt.AllowReclaim, pt.RequireMTLS, pt.ExpiresAt, pt.CreatedBy, pt.CreatedAt)
		if err != nil {
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("Failed storing provisioning token: %v", err))
			return
		}
	} else {
		h.mu.Lock()
		h.memProvTokens[pt.ID] = pt
		h.mu.Unlock()
	}

	h.recordProvisioningAudit(pt.TenantID, "", "provision_token.created", caller.Username, h.resolveClientIP(r), "", map[string]interface{}{
		"token_id":      pt.ID,
		"max_uses":      pt.MaxUses,
		"allow_reclaim": pt.AllowReclaim,
		"require_mtls":  pt.RequireMTLS,
	})

	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"status":             "success",
		"provisioning_token": rawToken,
		"token":              pt,
		"message":            "Provisioning claim token generated. Copy it now—it will not be shown again.",
	})
}

// ListProvisioningTokens handles GET /api/v1/devices/provision-tokens
func (h *APIHandler) ListProvisioningTokens(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required")
		return
	}

	tenantID := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	var userTenantMap map[string]bool
	if caller.Role != "admin" {
		userTenantIDs := h.getUserTenantIDs(caller)
		userTenantMap = make(map[string]bool)
		for _, tid := range userTenantIDs {
			userTenantMap[tid] = true
		}
		if tenantID != "" && !userTenantMap[tenantID] {
			writeError(w, http.StatusForbidden, "Forbidden: you do not have permission to view provisioning tokens for this workspace")
			return
		}
	}

	if h.isDBReady() {
		var rows *sql.Rows
		var err error
		if caller.Role == "admin" || tenantID != "" {
			rows, err = h.DB.Query(`
				SELECT id, token_prefix, tenant_id, COALESCE(channel_id, ''), device_type, COALESCE(name_prefix, ''), max_uses, uses_count, allow_reclaim, require_mtls, expires_at, COALESCE(created_by, ''), created_at
				FROM provisioning_tokens
				WHERE ($1 = '' OR tenant_id::text = $1)
				ORDER BY created_at DESC;
			`, tenantID)
		} else {
			rows, err = h.DB.Query(`
				SELECT id, token_prefix, tenant_id, COALESCE(channel_id, ''), device_type, COALESCE(name_prefix, ''), max_uses, uses_count, allow_reclaim, require_mtls, expires_at, COALESCE(created_by, ''), created_at
				FROM provisioning_tokens
				WHERE tenant_id IN (
					SELECT id FROM tenants WHERE owner_id = $1 OR owner_id = $2 OR (owner_email != '' AND owner_email = $3)
				)
				ORDER BY created_at DESC;
			`, caller.UserID, caller.Username, caller.Email)
		}
		if err == nil {
			defer rows.Close()
			list := make([]models.ProvisioningToken, 0)
			for rows.Next() {
				var pt models.ProvisioningToken
				if err := rows.Scan(&pt.ID, &pt.TokenPrefix, &pt.TenantID, &pt.ChannelID, &pt.DeviceType, &pt.NamePrefix, &pt.MaxUses, &pt.UsesCount, &pt.AllowReclaim, &pt.RequireMTLS, &pt.ExpiresAt, &pt.CreatedBy, &pt.CreatedAt); err == nil {
					list = append(list, pt)
				}
			}
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"count":  len(list),
				"tokens": list,
			})
			return
		}
	}

	h.mu.RLock()
	defer h.mu.RUnlock()
	list := make([]models.ProvisioningToken, 0)
	for _, pt := range h.memProvTokens {
		if caller.Role != "admin" && !userTenantMap[pt.TenantID] {
			continue
		}
		if tenantID != "" && pt.TenantID != tenantID {
			continue
		}
		list = append(list, pt)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].CreatedAt.After(list[j].CreatedAt)
	})

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"count":  len(list),
		"tokens": list,
	})
}

// DeleteProvisioningToken handles DELETE /api/v1/devices/provision-tokens/{id}
func (h *APIHandler) DeleteProvisioningToken(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required")
		return
	}

	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "Provisioning token ID is required")
		return
	}

	var ownerTenantID string
	if h.isDBReady() {
		_ = h.DB.QueryRow("SELECT tenant_id::text FROM provisioning_tokens WHERE id = $1", id).Scan(&ownerTenantID)
	}
	if ownerTenantID == "" {
		h.mu.RLock()
		if pt, ok := h.memProvTokens[id]; ok {
			ownerTenantID = pt.TenantID
		}
		h.mu.RUnlock()
	}

	if ownerTenantID == "" {
		writeError(w, http.StatusNotFound, "Provisioning token not found")
		return
	}
	if caller.Role != "admin" && !h.userOwnsTenant(caller, ownerTenantID) {
		writeError(w, http.StatusForbidden, "Forbidden: you do not have permission to revoke this token")
		return
	}

	h.mu.Lock()
	delete(h.memProvTokens, id)
	h.mu.Unlock()

	if h.isDBReady() {
		_, _ = h.DB.Exec("DELETE FROM provisioning_tokens WHERE id = $1", id)
	}
	h.recordProvisioningAudit(ownerTenantID, "", "provision_token.revoked", caller.Username, h.resolveClientIP(r), "", map[string]interface{}{
		"token_id": id,
	})

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":  "success",
		"message": "Provisioning token revoked successfully",
	})
}

// ClaimDevice handles POST /api/v1/devices/claim
// Exchanges a valid bootstrap claim token for permanent per-device credentials (token or AWS-style CSR mTLS X.509 certificate).
func (h *APIHandler) ClaimDevice(w http.ResponseWriter, r *http.Request) {
	clientIP := h.resolveClientIP(r)
	if !h.checkClaimRateLimit(r) {
		writeError(w, http.StatusTooManyRequests, "Too many device claim attempts. Please retry later.")
		return
	}

	var req models.ClaimDeviceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}

	claimToken := strings.TrimSpace(req.ClaimToken)
	if claimToken == "" {
		writeError(w, http.StatusBadRequest, "claim_token is required")
		return
	}

	provMode := h.GetProvisioningSecurityMode()
	csrPEM := strings.TrimSpace(req.CSRPEM)
	if provMode == ProvisioningModeTokenOnly && csrPEM != "" {
		writeError(w, http.StatusBadRequest, "CSR/mTLS provisioning is disabled while PROVISIONING_SECURITY_MODE=token_only")
		return
	}
	if provMode == ProvisioningModeMTLSStrict && csrPEM == "" {
		writeError(w, http.StatusBadRequest, "csr_pem is required when PROVISIONING_SECURITY_MODE=mtls_strict")
		return
	}

	validatedCSR := false
	if csrPEM != "" {
		if _, csrErr := ParseAndValidateCSR(csrPEM); csrErr != nil {
			h.recordProvisioningAudit("", req.DeviceID, "device.claim_failed", "device", clientIP, req.HardwareID, map[string]interface{}{
				"reason": csrErr.Error(),
			})
			writeError(w, http.StatusBadRequest, csrErr.Error())
			return
		}
		validatedCSR = true
	}

	tokenHash := hashDeviceToken(claimToken)
	now := time.Now().UTC()

	deviceID := sanitizeDeviceID(req.DeviceID)
	if deviceID == "" && strings.TrimSpace(req.HardwareID) != "" {
		hwClean := sanitizeDeviceID(strings.ReplaceAll(req.HardwareID, ":", ""))
		if hwClean != "" {
			deviceID = "esp32-" + hwClean
		}
	}
	if deviceID == "" {
		randSuffix := make([]byte, 4)
		_, _ = rand.Read(randSuffix)
		deviceID = "esp32-" + hex.EncodeToString(randSuffix)
	}

	incomingHW := strings.TrimSpace(req.HardwareID)
	var pt models.ProvisioningToken
	var dev models.Device
	var rawDeviceToken string
	var certRec *models.DeviceCertificate
	var caCertPEM string

	if h.isDBReady() {
		tx, err := h.DB.Begin()
		if err != nil {
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("Failed starting provisioning transaction: %v", err))
			return
		}
		defer func() { _ = tx.Rollback() }()

		err = tx.QueryRow(`
			SELECT id, token_prefix, tenant_id, COALESCE(channel_id, ''), device_type, COALESCE(name_prefix, ''), max_uses, uses_count, allow_reclaim, require_mtls, expires_at, COALESCE(created_by, ''), created_at
			FROM provisioning_tokens
			WHERE token_hash = $1
			FOR UPDATE;
		`, tokenHash).Scan(
			&pt.ID, &pt.TokenPrefix, &pt.TenantID, &pt.ChannelID, &pt.DeviceType, &pt.NamePrefix,
			&pt.MaxUses, &pt.UsesCount, &pt.AllowReclaim, &pt.RequireMTLS, &pt.ExpiresAt, &pt.CreatedBy, &pt.CreatedAt,
		)
		if err != nil {
			h.recordProvisioningAudit("", deviceID, "device.claim_failed", "device", clientIP, incomingHW, map[string]interface{}{
				"reason": "invalid_token",
			})
			writeError(w, http.StatusUnauthorized, "Invalid, expired, or exhausted provisioning claim token")
			return
		}
		if pt.ExpiresAt.Before(now) {
			h.recordProvisioningAudit(pt.TenantID, deviceID, "device.claim_failed", "device", clientIP, incomingHW, map[string]interface{}{
				"token_id": pt.ID,
				"reason":   "token_expired",
			})
			writeError(w, http.StatusUnauthorized, "Provisioning claim token has expired")
			return
		}
		if pt.UsesCount >= pt.MaxUses {
			h.recordProvisioningAudit(pt.TenantID, deviceID, "device.claim_failed", "device", clientIP, incomingHW, map[string]interface{}{
				"token_id": pt.ID,
				"reason":   "token_exhausted",
			})
			writeError(w, http.StatusUnauthorized, "Provisioning claim token has reached its maximum uses")
			return
		}
		if pt.RequireMTLS && !validatedCSR {
			writeError(w, http.StatusBadRequest, "This provisioning claim token requires csr_pem for mTLS certificate onboarding")
			return
		}

		// Conflict, revocation, and re-claim checks inside the transaction before consuming token uses
		var existingAuthHash, existingStatus string
		var existingMetaBytes []byte
		var existingRevAt sql.NullTime
		exErr := tx.QueryRow(`
			SELECT COALESCE(auth_token_hash, ''), status, revoked_at, metadata
			FROM devices
			WHERE tenant_id::text = $1 AND device_id = $2
			FOR UPDATE;
		`, pt.TenantID, deviceID).Scan(&existingAuthHash, &existingStatus, &existingRevAt, &existingMetaBytes)
		if exErr == nil {
			if existingRevAt.Valid || strings.EqualFold(existingStatus, "revoked") {
				h.recordProvisioningAudit(pt.TenantID, deviceID, "device.claim_blocked", "device", clientIP, incomingHW, map[string]interface{}{
					"reason": "device_revoked",
				})
				writeError(w, http.StatusForbidden, "Forbidden: device provisioning has been revoked; restore or delete the device first")
				return
			}
			var metaMap map[string]interface{}
			_ = json.Unmarshal(existingMetaBytes, &metaMap)
			existingHW, _ := metaMap["hardware_id"].(string)
			if !pt.AllowReclaim {
				h.recordProvisioningAudit(pt.TenantID, deviceID, "device.claim_blocked", "device", clientIP, incomingHW, map[string]interface{}{
					"reason": "reclaim_disallowed",
				})
				writeError(w, http.StatusConflict, "Conflict: device_id is already provisioned and token does not allow re-claiming")
				return
			}
			if (existingAuthHash != "" || existingStatus != "") && (existingHW == "" || incomingHW == "" || !strings.EqualFold(existingHW, incomingHW)) {
				h.recordProvisioningAudit(pt.TenantID, deviceID, "device.claim_blocked", "device", clientIP, incomingHW, map[string]interface{}{
					"reason": "hardware_id_mismatch",
				})
				writeError(w, http.StatusConflict, "Conflict: device_id is already provisioned to a different hardware unit in this workspace")
				return
			}
		}

		dev, rawDeviceToken = h.buildClaimedDeviceRecord(pt, req, deviceID, validatedCSR, now)

		var chArg interface{}
		if dev.ChannelID != "" {
			chArg = dev.ChannelID
		}
		_, err = tx.Exec(`
			INSERT INTO devices (tenant_id, channel_id, device_id, name, device_type, status, auth_mode, auth_token, auth_token_hash, auth_token_enc, firmware_version, metadata, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, 'offline', $6, $7, $8, $9, $10, $11, $12, $13)
			ON CONFLICT (tenant_id, device_id) DO UPDATE SET
				channel_id = COALESCE(EXCLUDED.channel_id, devices.channel_id),
				name = EXCLUDED.name,
				device_type = EXCLUDED.device_type,
				auth_mode = EXCLUDED.auth_mode,
				auth_token = EXCLUDED.auth_token,
				auth_token_hash = EXCLUDED.auth_token_hash,
				auth_token_enc = EXCLUDED.auth_token_enc,
				firmware_version = EXCLUDED.firmware_version,
				metadata = EXCLUDED.metadata,
				updated_at = NOW();
		`, dev.TenantID, chArg, dev.DeviceID, dev.Name, dev.DeviceType, dev.AuthMode, dev.AuthToken, dev.AuthTokenHash, dev.AuthTokenEnc, dev.FirmwareVersion, string(dev.Metadata), now, now)
		if err != nil {
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("Failed persisting claimed device: %v", err))
			return
		}

		if _, err := tx.Exec(`UPDATE provisioning_tokens SET uses_count = uses_count + 1 WHERE id = $1`, pt.ID); err != nil {
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("Failed consuming provisioning token: %v", err))
			return
		}

		if err := tx.Commit(); err != nil {
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("Failed committing provisioning claim: %v", err))
			return
		}
	} else {
		// In-memory-only mode (when PostgreSQL is disconnected / unit tests)
		h.mu.Lock()
		var matchedID string
		for id, memPT := range h.memProvTokens {
			if hmac.Equal([]byte(memPT.TokenHash), []byte(tokenHash)) {
				matchedID = id
				pt = memPT
				break
			}
		}
		if matchedID == "" {
			h.mu.Unlock()
			h.recordProvisioningAudit("", deviceID, "device.claim_failed", "device", clientIP, incomingHW, map[string]interface{}{
				"reason": "invalid_token",
			})
			writeError(w, http.StatusUnauthorized, "Invalid, expired, or exhausted provisioning claim token")
			return
		}
		if pt.ExpiresAt.Before(now) {
			h.mu.Unlock()
			writeError(w, http.StatusUnauthorized, "Provisioning claim token has expired")
			return
		}
		if pt.UsesCount >= pt.MaxUses {
			h.mu.Unlock()
			writeError(w, http.StatusUnauthorized, "Provisioning claim token has reached its maximum uses")
			return
		}
		if pt.RequireMTLS && !validatedCSR {
			h.mu.Unlock()
			writeError(w, http.StatusBadRequest, "This provisioning claim token requires csr_pem for mTLS certificate onboarding")
			return
		}

		if existingDev, exists := h.memDevices[deviceKey(pt.TenantID, deviceID)]; exists {
			if existingDev.RevokedAt != nil || strings.EqualFold(existingDev.Status, "revoked") {
				h.mu.Unlock()
				writeError(w, http.StatusForbidden, "Forbidden: device provisioning has been revoked; restore or delete the device first")
				return
			}
			var metaMap map[string]interface{}
			_ = json.Unmarshal(existingDev.Metadata, &metaMap)
			existingHW, _ := metaMap["hardware_id"].(string)
			if !pt.AllowReclaim {
				h.mu.Unlock()
				writeError(w, http.StatusConflict, "Conflict: device_id is already provisioned and token does not allow re-claiming")
				return
			}
			if (existingDev.AuthTokenHash != "" || existingDev.AuthMode == "mtls") && (existingHW == "" || incomingHW == "" || !strings.EqualFold(existingHW, incomingHW)) {
				h.mu.Unlock()
				writeError(w, http.StatusConflict, "Conflict: device_id is already provisioned to a different hardware unit in this workspace")
				return
			}
		}

		dev, rawDeviceToken = h.buildClaimedDeviceRecord(pt, req, deviceID, validatedCSR, now)
		pt.UsesCount++
		h.memProvTokens[matchedID] = pt
		h.memDevices[deviceKey(dev.TenantID, dev.DeviceID)] = dev
		h.mu.Unlock()
	}

	if validatedCSR {
		parsedReq, err := ParseAndValidateCSR(csrPEM)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		issued, caPEM, err := h.issueDeviceCertificate(dev.TenantID, dev.DeviceID, parsedReq)
		if err != nil {
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("Failed issuing mTLS client certificate: %v", err))
			return
		}
		certRec = issued
		caCertPEM = caPEM

		h.mu.Lock()
		k := deviceKey(dev.TenantID, dev.DeviceID)
		dev.CertFingerprint = certRec.FingerprintSHA256
		exp := certRec.NotAfter
		dev.CertExpiresAt = &exp
		h.memDevices[k] = dev
		h.mu.Unlock()

		h.syncDeviceMTLSIdentity(dev.TenantID, dev.DeviceID)
		h.recordProvisioningAudit(dev.TenantID, dev.DeviceID, "device.claimed_mtls", dev.DeviceID, clientIP, incomingHW, map[string]interface{}{
			"token_id":      pt.ID,
			"serial_number": certRec.SerialNumber,
			"fingerprint":   certRec.FingerprintSHA256,
			"not_after":     certRec.NotAfter.Format(time.RFC3339),
		})
	} else {
		h.mu.Lock()
		h.memDevices[deviceKey(dev.TenantID, dev.DeviceID)] = dev
		h.mu.Unlock()

		h.syncDeviceMQTTCredentials(dev.TenantID, dev.DeviceID, rawDeviceToken)
		h.recordProvisioningAudit(dev.TenantID, dev.DeviceID, "device.claimed_token", dev.DeviceID, clientIP, incomingHW, map[string]interface{}{
			"token_id": pt.ID,
		})
	}

	resp := map[string]interface{}{
		"status":           "provisioned",
		"auth_mode":        dev.AuthMode,
		"tenant_id":        dev.TenantID,
		"channel_id":       dev.ChannelID,
		"device_id":        dev.DeviceID,
		"name":             dev.Name,
		"device_type":      dev.DeviceType,
		"firmware_version": dev.FirmwareVersion,
		"mqtt": map[string]string{
			"username":        fmt.Sprintf("%s:%s", dev.TenantID, dev.DeviceID),
			"telemetry_topic": fmt.Sprintf("tenants/%s/devices/%s/telemetry", dev.TenantID, dev.DeviceID),
			"command_topic":   fmt.Sprintf("tenants/%s/devices/%s/commands", dev.TenantID, dev.DeviceID),
			"ack_topic":       fmt.Sprintf("tenants/%s/devices/%s/command_ack", dev.TenantID, dev.DeviceID),
			"status_topic":    fmt.Sprintf("tenants/%s/devices/%s/status", dev.TenantID, dev.DeviceID),
		},
		"http_ingest_url": fmt.Sprintf("/api/v1/devices/%s/telemetry", dev.DeviceID),
	}
	if validatedCSR && certRec != nil {
		resp["certificate_pem"] = certRec.CertPEM
		resp["ca_certificate_pem"] = caCertPEM
		resp["cert_serial"] = certRec.SerialNumber
		resp["cert_fingerprint"] = certRec.FingerprintSHA256
		resp["cert_expires_at"] = certRec.NotAfter.Format(time.RFC3339)
		resp["subject_cn"] = certRec.SubjectCN
	} else {
		resp["auth_token"] = rawDeviceToken
	}

	writeJSON(w, http.StatusCreated, resp)
}

func (h *APIHandler) buildClaimedDeviceRecord(pt models.ProvisioningToken, req models.ClaimDeviceRequest, deviceID string, isMTLS bool, now time.Time) (models.Device, string) {
	deviceName := strings.TrimSpace(req.Name)
	if deviceName == "" {
		prefix := strings.TrimSpace(pt.NamePrefix)
		if prefix == "" {
			prefix = "ESP32 Sensor"
		}
		suffix := deviceID
		if len(suffix) > 6 {
			suffix = suffix[len(suffix)-6:]
		}
		deviceName = fmt.Sprintf("%s (%s)", prefix, suffix)
	}

	deviceType := strings.TrimSpace(req.DeviceType)
	if deviceType == "" {
		deviceType = pt.DeviceType
	}
	if deviceType == "" {
		deviceType = "ESP32 + DHT22"
	}

	firmwareVer := strings.TrimSpace(req.FirmwareVersion)
	if firmwareVer == "" {
		firmwareVer = "v1.0.0"
	}

	authMode := "token"
	var rawDeviceToken, maskedDeviceToken, deviceTokenHash, deviceTokenEnc string
	if isMTLS {
		authMode = "mtls"
	} else {
		rawTokenBytes := make([]byte, 24)
		_, _ = rand.Read(rawTokenBytes)
		rawDeviceToken = fmt.Sprintf("dev_tok_%x", rawTokenBytes)
		deviceTokenHash = hashDeviceToken(rawDeviceToken)
		deviceTokenEnc = h.encryptDeviceToken(rawDeviceToken)
		maskedDeviceToken = maskDeviceToken(rawDeviceToken)
	}

	provVia := "claim_token"
	if isMTLS {
		provVia = "claim_csr_mtls"
	}
	metaBytes, _ := json.Marshal(map[string]interface{}{
		"hardware_id":     strings.TrimSpace(req.HardwareID),
		"provisioned_via": provVia,
		"provisioning_id": pt.ID,
		"provisioned_at":  now.Format(time.RFC3339),
	})

	return models.Device{
		ID:              deviceID,
		TenantID:        pt.TenantID,
		ChannelID:       pt.ChannelID,
		DeviceID:        deviceID,
		Name:            deviceName,
		DeviceType:      deviceType,
		Status:          "offline",
		AuthMode:        authMode,
		AuthToken:       maskedDeviceToken,
		AuthTokenHash:   deviceTokenHash,
		AuthTokenEnc:    deviceTokenEnc,
		FirmwareVersion: firmwareVer,
		Metadata:        metaBytes,
		CreatedAt:       now,
		UpdatedAt:       now,
	}, rawDeviceToken
}

// evaluateCondition dynamically checks the rule operator and threshold against a numerical value.
// Never uses hardcoded threshold or if logic!
func evaluateCondition(val float64, op string, threshold float64) bool {
	switch op {
	case ">":
		return val > threshold
	case ">=":
		return val >= threshold
	case "<":
		return val < threshold
	case "<=":
		return val <= threshold
	case "==":
		return val == threshold
	case "!=":
		return val != threshold
	default:
		return false
	}
}

// extractFloat extracts a float64 from a generic map, supporting nested payloads and various number formats.
func extractFloat(data map[string]interface{}, field string) (float64, bool) {
	if v, exists := data[field]; exists {
		switch num := v.(type) {
		case float64:
			return num, true
		case float32:
			return float64(num), true
		case int:
			return float64(num), true
		case int64:
			return float64(num), true
		}
	}

	if nested, ok := data["payload"].(map[string]interface{}); ok {
		return extractFloat(nested, field)
	}

	return 0, false
}

func (h *APIHandler) findActiveDBAlarm(tenantID, ruleID, deviceID string) (models.Alarm, bool) {
	if !h.isDBReady() {
		return models.Alarm{}, false
	}
	var al models.Alarm
	var resolvedAt sql.NullTime
	err := h.DB.QueryRow(`
		SELECT id, tenant_id, rule_id, device_id, rule_name, severity, status, trigger_value, threshold, message, triggered_at, resolved_at
		FROM alarms
		WHERE tenant_id = $1 AND rule_id = $2 AND device_id = $3 AND status IN ('OPEN', 'ACKNOWLEDGED')
		ORDER BY triggered_at DESC
		LIMIT 1
	`, tenantID, ruleID, deviceID).Scan(
		&al.ID, &al.TenantID, &al.RuleID, &al.DeviceID, &al.RuleName,
		&al.Severity, &al.Status, &al.TriggerValue, &al.Threshold, &al.Message,
		&al.TriggeredAt, &resolvedAt,
	)
	if err != nil {
		return models.Alarm{}, false
	}
	if resolvedAt.Valid {
		t := resolvedAt.Time
		al.ResolvedAt = &t
	}
	return al, true
}

func (h *APIHandler) hydrateAlarmFromDB(alarmKey, tenantID, ruleID, deviceID string) {
	h.mu.RLock()
	_, exists := h.memAlarms[alarmKey]
	h.mu.RUnlock()
	if exists || !h.isDBReady() {
		return
	}
	if dbAlarm, found := h.findActiveDBAlarm(tenantID, ruleID, deviceID); found {
		h.mu.Lock()
		if _, ok := h.memAlarms[alarmKey]; !ok {
			h.memAlarms[alarmKey] = dbAlarm
		}
		h.mu.Unlock()
	}
}

// evaluateRules evaluates incoming telemetry against dynamic JSON-defined guardrails.
func (h *APIHandler) evaluateRules(tenantID, deviceID string, payloadData []byte) {
	var rawMap map[string]interface{}
	if err := json.Unmarshal(payloadData, &rawMap); err != nil {
		return
	}

	// 1. Fetch active rules (cached per tenant with 5s TTL when backed by Postgres)
	var activeRules []models.Rule
	if h.isDBReady() {
		cacheHit := false
		h.mu.RLock()
		if entry, ok := h.memRuleCache[tenantID]; ok && time.Since(entry.fetchedAt) < 5*time.Second {
			activeRules = entry.rules
			cacheHit = true
		}
		h.mu.RUnlock()

		if !cacheHit {
			rows, err := h.DB.Query(`
				SELECT id, tenant_id, name, COALESCE(description, ''), COALESCE(device_id, ''),
				       field, operator, threshold, severity, enabled, created_at, updated_at
				FROM rules
				WHERE tenant_id = $1 AND enabled = TRUE
			`, tenantID)
			if err == nil {
				dbRules := make([]models.Rule, 0)
				for rows.Next() {
					var r models.Rule
					if err := rows.Scan(&r.ID, &r.TenantID, &r.Name, &r.Description, &r.DeviceID,
						&r.Field, &r.Operator, &r.Threshold, &r.Severity, &r.Enabled, &r.CreatedAt, &r.UpdatedAt); err == nil {
						dbRules = append(dbRules, r)
					}
				}
				_ = rows.Close()
				activeRules = dbRules
				h.mu.Lock()
				if h.memRuleCache == nil {
					h.memRuleCache = make(map[string]cachedRulesEntry)
				}
				h.memRuleCache[tenantID] = cachedRulesEntry{
					rules:     dbRules,
					fetchedAt: time.Now(),
				}
				h.mu.Unlock()
			}
		}
	} else {
		h.mu.RLock()
		for _, r := range h.memRules {
			if r.Enabled && r.TenantID == tenantID {
				activeRules = append(activeRules, r)
			}
		}
		h.mu.RUnlock()
	}

	now := time.Now().UTC()

	// 2. Dynamic evaluation per rule
	for _, rule := range activeRules {
		if rule.DeviceID != "" && rule.DeviceID != deviceID {
			continue
		}

		val, found := extractFloat(rawMap, rule.Field)
		if !found {
			continue
		}

		triggered := evaluateCondition(val, rule.Operator, rule.Threshold)
		alarmKey := fmt.Sprintf("%s:%s:%s", tenantID, rule.ID, deviceID)
		h.hydrateAlarmFromDB(alarmKey, tenantID, rule.ID, deviceID)

		if triggered {
			h.mu.Lock()
			existing, exists := h.memAlarms[alarmKey]
			if !exists || existing.Status == "RESOLVED" {
				alarmID := fmt.Sprintf("alarm-%s-%d", deviceID, now.UnixMilli())
				msg := fmt.Sprintf("Guardrail triggered: %s is %.1f (%s %.1f in rule '%s')",
					rule.Field, val, rule.Operator, rule.Threshold, rule.Name)
				newAlarm := models.Alarm{
					ID:           alarmID,
					TenantID:     tenantID,
					RuleID:       rule.ID,
					DeviceID:     deviceID,
					RuleName:     rule.Name,
					Severity:     rule.Severity,
					Status:       "OPEN",
					TriggerValue: val,
					Threshold:    rule.Threshold,
					Message:      msg,
					TriggeredAt:  now,
				}
				h.memAlarms[alarmKey] = newAlarm
				h.mu.Unlock()

				log.Printf("[GUARDRAIL ALARM] [OPEN] Device %s: %s", deviceID, msg)

				if h.sseBroker != nil {
					h.sseBroker.BroadcastTenant(tenantID, "alarm", newAlarm)
				}

				// Dispatch automated outbound alert notifications (Slack / Discord / Webhook)
				h.DispatchAlarmNotification(newAlarm)

				if h.isDBReady() {
					_, _ = h.DB.Exec(`
						INSERT INTO alarms (id, tenant_id, rule_id, device_id, rule_name, severity, status, trigger_value, threshold, message, triggered_at)
						VALUES ($1, $2, $3, $4, $5, $6, 'OPEN', $7, $8, $9, $10)
					`, alarmID, tenantID, rule.ID, deviceID, rule.Name, rule.Severity, val, rule.Threshold, msg, now)
				}
			} else {
				h.mu.Unlock()
			}
		} else {
			// Auto-resolve when reading normalizes
			h.mu.Lock()
			existing, exists := h.memAlarms[alarmKey]
			if exists && existing.Status == "OPEN" {
				existing.Status = "RESOLVED"
				existing.ResolvedAt = &now
				h.memAlarms[alarmKey] = existing
				h.mu.Unlock()

				log.Printf("[GUARDRAIL ALARM] [RESOLVED] Device %s: %s normalized to %.1f", deviceID, rule.Field, val)

				if h.sseBroker != nil {
					h.sseBroker.BroadcastTenant(tenantID, "alarm", existing)
				}

				if h.isDBReady() {
					_, _ = h.DB.Exec(`
						UPDATE alarms
						SET status = 'RESOLVED', resolved_at = $1
						WHERE tenant_id = $2 AND rule_id = $3 AND device_id = $4 AND status = 'OPEN'
					`, now, tenantID, rule.ID, deviceID)
				}
			} else {
				h.mu.Unlock()
			}
		}
	}
}

// ----------------------------------------------------------------------------
// Authentication & User Profile Handlers (implemented in auth.go for core flows)
// ----------------------------------------------------------------------------

// GetMe handles GET /api/v1/auth/me
func (h *APIHandler) GetMe(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	user := h.findUserByIDOrUsername(caller.UserID, caller.Username)
	if user == nil {
		user = &models.User{
			ID:           caller.UserID,
			Username:     caller.Username,
			Name:         caller.Name,
			Email:        caller.Email,
			Role:         caller.Role,
			Status:       "active",
			AuthProvider: "local",
			CreatedAt:    time.Now().UTC(),
			UpdatedAt:    time.Now().UTC(),
		}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status": "authenticated",
		"user":   user,
	})
}

// GetUsers handles GET /api/v1/users (Admin only)
func (h *APIHandler) GetUsers(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil || caller.Role != "admin" {
		writeError(w, http.StatusForbidden, "Forbidden: administrator privileges required")
		return
	}

	usersList := make([]models.User, 0)

	if h.isDBReady() {
		query := `
			SELECT u.id, u.username, u.name, u.email, u.mobile,
			       COALESCE(u.mobile_verified, FALSE), u.mobile_verified_at,
			       COALESCE(u.auth_provider, 'local'), COALESCE(u.role, 'user'),
			       COALESCE(u.status, 'active'), u.locked_until, u.last_login_at,
			       u.created_at, u.updated_at, COUNT(t.id) AS workspaces_count
			FROM users u
			LEFT JOIN tenants t ON t.owner_id = u.id
			GROUP BY u.id, u.username, u.name, u.email, u.mobile, u.mobile_verified, u.mobile_verified_at,
			         u.auth_provider, u.role, u.status, u.locked_until, u.last_login_at, u.created_at, u.updated_at
			ORDER BY u.created_at ASC;
		`
		rows, err := h.DB.Query(query)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var u models.User
				var mvAt, lockedUntil, lastLogin sql.NullTime
				if err := rows.Scan(
					&u.ID, &u.Username, &u.Name, &u.Email, &u.Mobile,
					&u.MobileVerified, &mvAt, &u.AuthProvider, &u.Role,
					&u.Status, &lockedUntil, &lastLogin,
					&u.CreatedAt, &u.UpdatedAt, &u.WorkspacesCount,
				); err == nil {
					if mvAt.Valid {
						t := mvAt.Time
						u.MobileVerifiedAt = &t
					}
					if lockedUntil.Valid {
						t := lockedUntil.Time
						u.LockedUntil = &t
					}
					if lastLogin.Valid {
						t := lastLogin.Time
						u.LastLoginAt = &t
					}
					usersList = append(usersList, u)
				}
			}
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"count": len(usersList),
				"users": usersList,
			})
			return
		}
		log.Printf("[DB] GetUsers join query failed (%v), attempting direct users query", err)

		rows2, err2 := h.DB.Query(`
			SELECT id, username, name, email, mobile, role, created_at, updated_at
			FROM users
			ORDER BY created_at ASC;
		`)
		if err2 == nil {
			defer rows2.Close()
			for rows2.Next() {
				var u models.User
				if err := rows2.Scan(&u.ID, &u.Username, &u.Name, &u.Email, &u.Mobile, &u.Role, &u.CreatedAt, &u.UpdatedAt); err == nil {
					u.Status = "active"
					u.AuthProvider = "local"
					usersList = append(usersList, u)
				}
			}
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"count": len(usersList),
				"users": usersList,
			})
			return
		}
		log.Printf("[DB] GetUsers direct query failed (%v), falling back to memory", err2)
	}

	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, u := range h.memUsers {
		count := 0
		for _, t := range h.memTenants {
			if t.OwnerID == u.ID {
				count++
			}
		}
		u.WorkspacesCount = count
		if u.Status == "" {
			u.Status = "active"
		}
		if u.AuthProvider == "" {
			u.AuthProvider = "local"
		}
		usersList = append(usersList, u)
	}
	sort.Slice(usersList, func(i, j int) bool {
		return usersList[i].CreatedAt.Before(usersList[j].CreatedAt)
	})

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"count": len(usersList),
		"users": usersList,
	})
}

// DeleteUser handles DELETE /api/v1/users/{id} (Admin Only)
func (h *APIHandler) DeleteUser(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil || caller.Role != "admin" {
		writeError(w, http.StatusForbidden, "Forbidden: administrator privileges required")
		return
	}

	userID := r.PathValue("id")
	if userID == "" {
		writeError(w, http.StatusBadRequest, "User ID is required in URL path")
		return
	}

	// Prevent admin from deleting themselves or the primary system admin
	if userID == "usr-admin-system-001" || userID == caller.UserID || userID == caller.Username || userID == h.AdminUsername {
		writeError(w, http.StatusBadRequest, "Cannot delete primary administrator account or active session")
		return
	}

	h.mu.Lock()
	userToDelete, existsInMem := h.memUsers[userID]
	if !existsInMem && !h.isDBReady() {
		for uid, u := range h.memUsers {
			if u.Username == userID {
				userToDelete = u
				userID = uid
				existsInMem = true
				break
			}
		}
	}

	var tenantsToDelete []string
	var deletedUsername string

	if existsInMem {
		if userToDelete.Role == "admin" || userToDelete.Username == h.AdminUsername {
			h.mu.Unlock()
			writeError(w, http.StatusBadRequest, "Cannot delete administrator accounts")
			return
		}
		deletedUsername = userToDelete.Username
		delete(h.memUsers, userID)

		for tid, t := range h.memTenants {
			if t.OwnerID == userID || t.OwnerID == deletedUsername {
				tenantsToDelete = append(tenantsToDelete, tid)
			}
		}
	}
	h.mu.Unlock()

	if h.isDBReady() {
		var role, username string
		err := h.DB.QueryRow("SELECT role, username FROM users WHERE id = $1 OR username = $1", userID).Scan(&role, &username)
		if err == nil {
			if role == "admin" || username == h.AdminUsername {
				writeError(w, http.StatusBadRequest, "Cannot delete administrator accounts")
				return
			}
			rows, qErr := h.DB.Query("SELECT id::text FROM tenants WHERE owner_id = $1 OR owner_id = $2", userID, username)
			if qErr == nil {
				for rows.Next() {
					var tid string
					if scanErr := rows.Scan(&tid); scanErr == nil && tid != "" {
						tenantsToDelete = append(tenantsToDelete, tid)
					}
				}
				_ = rows.Close()
			}
		} else if !existsInMem {
			writeError(w, http.StatusNotFound, "User not found")
			return
		}
	}

	seenTenants := make(map[string]struct{}, len(tenantsToDelete))
	for _, tid := range tenantsToDelete {
		if _, seen := seenTenants[tid]; seen {
			continue
		}
		seenTenants[tid] = struct{}{}
		h.cleanupTenantResources(tid)
	}

	if h.isDBReady() {
		if deletedUsername != "" {
			_, _ = h.DB.Exec("DELETE FROM tenants WHERE owner_id = $1 OR owner_id = $2", userID, deletedUsername)
		} else {
			_, _ = h.DB.Exec("DELETE FROM tenants WHERE owner_id = $1", userID)
		}
		_, _ = h.DB.Exec("DELETE FROM users WHERE id = $1 OR username = $1", userID)
	}

	h.revokeAllSessionsForUser(userID, "user_deleted")
	h.recordAuthAuditEvent(caller.UserID, caller.Username, "user_deleted", r, map[string]interface{}{
		"deleted_user_id":  userID,
		"deleted_username": deletedUsername,
	})

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":  "success",
		"message": "User and associated resources removed successfully",
		"id":      userID,
	})
}

// ----------------------------------------------------------------------------
// Rules Handlers (Guardrail Thresholds)
// ----------------------------------------------------------------------------

// authorizeTenantScopedResource checks authentication and verifies non-admin ownership of a rule or alarm.
func (h *APIHandler) authorizeTenantScopedResource(caller *models.JWTClaims, resourceName string, tenantID string, found bool) (int, string) {
	if caller == nil {
		return http.StatusUnauthorized, fmt.Sprintf("Unauthorized: authentication required to modify %s", resourceName)
	}
	if !found {
		return http.StatusNotFound, fmt.Sprintf("%s not found", resourceName)
	}
	if caller.Role != "admin" && !h.userOwnsTenant(caller, tenantID) {
		return http.StatusForbidden, fmt.Sprintf("Forbidden: you do not have permission to modify this %s", resourceName)
	}
	return http.StatusOK, ""
}

func (h *APIHandler) findRuleTenantID(ruleID string) (string, bool) {
	if h.isDBReady() {
		var tenantID string
		if err := h.DB.QueryRow("SELECT tenant_id::text FROM rules WHERE id = $1", ruleID).Scan(&tenantID); err == nil {
			return tenantID, true
		}
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if ru, ok := h.memRules[ruleID]; ok {
		return ru.TenantID, true
	}
	return "", false
}

func (h *APIHandler) findAlarmTenantID(alarmID string) (string, bool) {
	if h.isDBReady() {
		var tenantID string
		if err := h.DB.QueryRow("SELECT tenant_id::text FROM alarms WHERE id = $1", alarmID).Scan(&tenantID); err == nil {
			return tenantID, true
		}
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, al := range h.memAlarms {
		if al.ID == alarmID {
			return al.TenantID, true
		}
	}
	return "", false
}

// GetRules handles GET /api/v1/rules
func (h *APIHandler) GetRules(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required to view guardrail rules")
		return
	}
	tenantID := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	if caller.Role != "admin" {
		if tenantID != "" && !h.userOwnsTenant(caller, tenantID) {
			writeError(w, http.StatusForbidden, "Forbidden: you do not have permission to view rules for this workspace")
			return
		}
		if tenantID == "" {
			userTenants := h.getUserTenantIDs(caller)
			if len(userTenants) == 0 {
				writeJSON(w, http.StatusOK, map[string]interface{}{
					"rules": []models.Rule{},
					"count": 0,
				})
				return
			}
			tenantID = userTenants[0]
		}
	}
	if tenantID == "" {
		tenantID = "a0000000-0000-0000-0000-000000000001"
	}

	if h.isDBReady() {
		rows, err := h.DB.Query(`
			SELECT id, tenant_id, name, COALESCE(description, ''), COALESCE(device_id, ''),
			       field, operator, threshold, severity, enabled, created_at, updated_at
			FROM rules
			WHERE tenant_id = $1
			ORDER BY created_at DESC;
		`, tenantID)
		if err == nil {
			defer rows.Close()
			rules := make([]models.Rule, 0)
			for rows.Next() {
				var ru models.Rule
				if err := rows.Scan(&ru.ID, &ru.TenantID, &ru.Name, &ru.Description, &ru.DeviceID,
					&ru.Field, &ru.Operator, &ru.Threshold, &ru.Severity, &ru.Enabled, &ru.CreatedAt, &ru.UpdatedAt); err == nil {
					rules = append(rules, ru)
				}
			}
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"rules": rules,
				"count": len(rules),
			})
			return
		}
	}

	h.mu.RLock()
	defer h.mu.RUnlock()
	rules := make([]models.Rule, 0)
	for _, ru := range h.memRules {
		if ru.TenantID == tenantID {
			rules = append(rules, ru)
		}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"rules": rules,
		"count": len(rules),
	})
}

// CreateRule handles POST /api/v1/rules
func (h *APIHandler) CreateRule(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required to create guardrail rules")
		return
	}

	var ru models.Rule
	if err := json.NewDecoder(r.Body).Decode(&ru); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body")
		return
	}

	if strings.TrimSpace(ru.Name) == "" || strings.TrimSpace(ru.Field) == "" || strings.TrimSpace(ru.Operator) == "" {
		writeError(w, http.StatusBadRequest, "Missing required rule parameters: name, field, operator")
		return
	}

	ru.TenantID = strings.TrimSpace(ru.TenantID)
	if caller.Role != "admin" {
		if ru.TenantID == "" {
			userTenants := h.getUserTenantIDs(caller)
			if len(userTenants) > 0 {
				ru.TenantID = userTenants[0]
			}
		}
		if ru.TenantID == "" || !h.userOwnsTenant(caller, ru.TenantID) {
			writeError(w, http.StatusForbidden, "Forbidden: you do not have permission to create rules in this workspace")
			return
		}
	} else if ru.TenantID == "" {
		ru.TenantID = "a0000000-0000-0000-0000-000000000001"
	}

	if ru.ID == "" {
		ru.ID = fmt.Sprintf("rule-%s-%d", ru.Field, time.Now().UnixMilli())
	}
	if ru.Severity == "" {
		ru.Severity = "CRITICAL"
	}
	now := time.Now().UTC()
	ru.CreatedAt = now
	ru.UpdatedAt = now
	ru.Enabled = true

	h.mu.Lock()
	h.memRules[ru.ID] = ru
	if h.memRuleCache != nil {
		delete(h.memRuleCache, ru.TenantID)
	}
	h.mu.Unlock()

	if h.isDBReady() {
		_, err := h.DB.Exec(`
			INSERT INTO rules (id, tenant_id, name, description, device_id, field, operator, threshold, severity, enabled, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
			ON CONFLICT (id) DO UPDATE SET
				name = EXCLUDED.name,
				description = EXCLUDED.description,
				field = EXCLUDED.field,
				operator = EXCLUDED.operator,
				threshold = EXCLUDED.threshold,
				severity = EXCLUDED.severity,
				updated_at = NOW();
		`, ru.ID, ru.TenantID, ru.Name, ru.Description, ru.DeviceID, ru.Field, ru.Operator, ru.Threshold, ru.Severity, ru.Enabled, now, now)
		if err != nil {
			log.Printf("[DB] Error saving rule: %v", err)
		}
	}

	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"status": "success",
		"rule":   ru,
	})
}

// DeleteRule handles DELETE /api/v1/rules/{id}
func (h *APIHandler) DeleteRule(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "Rule ID is required")
		return
	}

	ownerTenantID, found := h.findRuleTenantID(id)
	if code, msg := h.authorizeTenantScopedResource(caller, "Rule", ownerTenantID, found); code != http.StatusOK {
		writeError(w, code, msg)
		return
	}

	h.mu.Lock()
	delete(h.memRules, id)
	if h.memRuleCache != nil {
		delete(h.memRuleCache, ownerTenantID)
	}
	h.mu.Unlock()

	if h.isDBReady() {
		_, _ = h.DB.Exec("DELETE FROM rules WHERE id = $1", id)
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":  "success",
		"id":      id,
		"message": "Rule deleted successfully",
	})
}

// ----------------------------------------------------------------------------
// Alarms Handlers
// ----------------------------------------------------------------------------

// GetAlarms handles GET /api/v1/alarms
func (h *APIHandler) GetAlarms(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required to view alarms")
		return
	}
	tenantID := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	statusFilter := r.URL.Query().Get("status")
	deviceID := r.URL.Query().Get("device_id")

	if caller.Role != "admin" {
		if tenantID != "" && !h.userOwnsTenant(caller, tenantID) {
			writeError(w, http.StatusForbidden, "Forbidden: you do not have permission to view alarms for this workspace")
			return
		}
		if tenantID == "" {
			userTenants := h.getUserTenantIDs(caller)
			if len(userTenants) == 0 {
				writeJSON(w, http.StatusOK, map[string]interface{}{
					"alarms": []models.Alarm{},
					"count":  0,
				})
				return
			}
			tenantID = userTenants[0]
		}
	}

	if tenantID == "" {
		tenantID = "a0000000-0000-0000-0000-000000000001"
	}

	if h.isDBReady() {
		query := `
			SELECT id, tenant_id, COALESCE(rule_id, ''), device_id, rule_name, severity, status,
			       trigger_value, threshold, message, triggered_at, resolved_at
			FROM alarms
			WHERE tenant_id = $1
			  AND ($2 = '' OR status = $2)
			  AND ($3 = '' OR device_id = $3)
			ORDER BY triggered_at DESC
			LIMIT 100;
		`
		rows, err := h.DB.Query(query, tenantID, statusFilter, deviceID)
		if err == nil {
			defer rows.Close()
			alarms := make([]models.Alarm, 0)
			for rows.Next() {
				var al models.Alarm
				if err := rows.Scan(&al.ID, &al.TenantID, &al.RuleID, &al.DeviceID, &al.RuleName,
					&al.Severity, &al.Status, &al.TriggerValue, &al.Threshold, &al.Message,
					&al.TriggeredAt, &al.ResolvedAt); err == nil {
					alarms = append(alarms, al)
				}
			}
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"alarms": alarms,
				"count":  len(alarms),
			})
			return
		}
	}

	h.mu.RLock()
	defer h.mu.RUnlock()
	alarms := make([]models.Alarm, 0)
	for _, al := range h.memAlarms {
		if al.TenantID == tenantID &&
			(statusFilter == "" || al.Status == statusFilter) &&
			(deviceID == "" || al.DeviceID == deviceID) {
			alarms = append(alarms, al)
		}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"alarms": alarms,
		"count":  len(alarms),
	})
}

// AcknowledgeAlarm handles POST /api/v1/alarms/{id}/acknowledge
func (h *APIHandler) AcknowledgeAlarm(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "Alarm ID is required")
		return
	}

	ownerTenantID, found := h.findAlarmTenantID(id)
	if code, msg := h.authorizeTenantScopedResource(caller, "Alarm", ownerTenantID, found); code != http.StatusOK {
		writeError(w, code, msg)
		return
	}

	h.mu.Lock()
	for key, al := range h.memAlarms {
		if al.ID == id {
			al.Status = "ACKNOWLEDGED"
			h.memAlarms[key] = al
			break
		}
	}
	h.mu.Unlock()

	if h.isDBReady() {
		_, _ = h.DB.Exec("UPDATE alarms SET status = 'ACKNOWLEDGED' WHERE id = $1", id)
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":  "success",
		"id":      id,
		"message": "Alarm acknowledged successfully",
	})
}

// ResolveAlarm handles POST /api/v1/alarms/{id}/resolve
func (h *APIHandler) ResolveAlarm(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "Alarm ID is required")
		return
	}

	ownerTenantID, found := h.findAlarmTenantID(id)
	if code, msg := h.authorizeTenantScopedResource(caller, "Alarm", ownerTenantID, found); code != http.StatusOK {
		writeError(w, code, msg)
		return
	}

	now := time.Now().UTC()
	h.mu.Lock()
	for key, al := range h.memAlarms {
		if al.ID == id {
			al.Status = "RESOLVED"
			al.ResolvedAt = &now
			h.memAlarms[key] = al
			break
		}
	}
	h.mu.Unlock()

	if h.isDBReady() {
		_, _ = h.DB.Exec("UPDATE alarms SET status = 'RESOLVED', resolved_at = $1 WHERE id = $2", now, id)
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":  "success",
		"id":      id,
		"message": "Alarm resolved successfully",
	})
}

// DeleteAlarm handles DELETE /api/v1/alarms/{id}
func (h *APIHandler) DeleteAlarm(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "Alarm ID is required")
		return
	}

	ownerTenantID, found := h.findAlarmTenantID(id)
	if code, msg := h.authorizeTenantScopedResource(caller, "Alarm", ownerTenantID, found); code != http.StatusOK {
		writeError(w, code, msg)
		return
	}

	h.mu.Lock()
	for key, al := range h.memAlarms {
		if al.ID == id {
			delete(h.memAlarms, key)
			break
		}
	}
	h.mu.Unlock()

	if h.isDBReady() {
		_, _ = h.DB.Exec("DELETE FROM alarms WHERE id = $1", id)
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":  "success",
		"id":      id,
		"message": "Alarm record deleted",
	})
}
