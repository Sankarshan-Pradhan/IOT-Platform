package main

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"iot-backend/backend/handlers"
	"iot-backend/backend/mqtt"
	"iot-backend/backend/redis"

	"github.com/joho/godotenv"
	_ "github.com/lib/pq"
)

type Config struct {
	DatabaseURL          string
	DBHost               string
	DBPort               string
	DBUser               string
	DBPassword           string
	DBName               string
	DBSSLMode            string
	RedisHost            string
	RedisPort            string
	RedisPassword        string
	FCMServerKey         string
	FCMCredentialsFile   string
	FCMServiceAccountJSON string
	MQTTBrokerURL         string
	MQTTClientID          string
	MQTTUsername          string
	MQTTPassword          string
	MQTTDynSecEnabled     bool
	MQTTTLSCAFile         string
	MQTTTLSCertFile       string
	MQTTTLSKeyFile        string
	MQTTTLSServerName     string
	MQTTTLSInsecure       bool
	ServerPort            string
	AdminAPIKey           string
	AdminPassword         string
	JWTSecret             string
	AppEnv                string
	CORSAllowedOrigins    string
	MaxTelemetryRecords   int
	PruneIntervalSeconds  int
}

func getEnv(key, defaultVal string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return defaultVal
}

func loadConfig() Config {
	for _, envPath := range []string{"infra/.env", "../infra/.env", ".env"} {
		if _, err := os.Stat(envPath); err == nil {
			_ = godotenv.Load(envPath)
			break
		}
	}

	mqttPort := getEnv("MQTT_PORT", "1883")
	mqttHost := getEnv("MQTT_HOST", "localhost")
	mqttTLSCAFile := getEnv("MQTT_TLS_CA_FILE", "")
	mqttTLSScheme := "tcp"
	if mqttPort == "8883" || mqttTLSCAFile != "" {
		mqttTLSScheme = "ssl"
	}
	defaultBrokerURL := fmt.Sprintf("%s://%s:%s", mqttTLSScheme, mqttHost, mqttPort)

	maxTelemetryStr := getEnv("MAX_TELEMETRY_RECORDS", "10000")
	maxTelemetry, err := strconv.Atoi(maxTelemetryStr)
	if err != nil || maxTelemetry <= 0 {
		maxTelemetry = 10000
	}

	pruneIntervalStr := getEnv("TELEMETRY_PRUNE_INTERVAL_SEC", "30")
	pruneInterval, err := strconv.Atoi(pruneIntervalStr)
	if err != nil || pruneInterval <= 0 {
		pruneInterval = 30
	}

	return Config{
		DatabaseURL:          strings.TrimSpace(getEnv("DATABASE_URL", "")),
		DBHost:               getEnv("POSTGRES_HOST", "localhost"),
		DBPort:               getEnv("POSTGRES_PORT", "5433"),
		DBUser:               getEnv("POSTGRES_USER", "iot_user"),
		DBPassword:           getEnv("POSTGRES_PASSWORD", "iot_secure_password"),
		DBName:               getEnv("POSTGRES_DB", "iot_platform"),
		DBSSLMode:            strings.TrimSpace(os.Getenv("POSTGRES_SSLMODE")),
		RedisHost:            getEnv("REDIS_HOST", "localhost"),
		RedisPort:            getEnv("REDIS_PORT", "6379"),
		RedisPassword:        getEnv("REDIS_PASSWORD", ""),
		FCMServerKey:         getEnv("FCM_SERVER_KEY", ""),
		FCMCredentialsFile:   getEnv("FCM_CREDENTIALS_FILE", ""),
		FCMServiceAccountJSON: getEnv("FCM_SERVICE_ACCOUNT_JSON", ""),
		MQTTBrokerURL:        getEnv("MQTT_BROKER_URL", defaultBrokerURL),
		MQTTClientID:         getEnv("MQTT_CLIENT_ID", "iot-backend-service"),
		MQTTUsername:         getEnv("MQTT_USERNAME", "admin"),
		MQTTPassword:         getEnv("MQTT_PASSWORD", "iot_mqtt_admin_2026"),
		MQTTDynSecEnabled:    !strings.EqualFold(getEnv("MQTT_DYNSEC_ENABLED", "true"), "false"),
		MQTTTLSCAFile:        mqttTLSCAFile,
		MQTTTLSCertFile:      getEnv("MQTT_TLS_CERT_FILE", ""),
		MQTTTLSKeyFile:       getEnv("MQTT_TLS_KEY_FILE", ""),
		MQTTTLSServerName:    getEnv("MQTT_TLS_SERVER_NAME", ""),
		MQTTTLSInsecure:      strings.EqualFold(getEnv("MQTT_TLS_INSECURE", "false"), "true"),
		ServerPort:           getEnv("PORT", "8080"),
		AdminAPIKey:          getEnv("ADMIN_API_KEY", "iot_admin_secret_key_2026"),
		AdminPassword:        getEnv("ADMIN_PASSWORD", "admin123"),
		JWTSecret:            getEnv("JWT_SECRET", "iot_jwt_super_secret_key_2026"),
		AppEnv:               getEnv("APP_ENV", "development"),
		CORSAllowedOrigins:   getEnv("CORS_ALLOWED_ORIGINS", "*"),
		MaxTelemetryRecords:  maxTelemetry,
		PruneIntervalSeconds: pruneInterval,
	}
}

// ValidateProductionSecurity checks for insecure default secrets and enforces strict validation when APP_ENV=production.
func ValidateProductionSecurity(appEnv, jwtSecret, adminAPIKey, adminPassword, mqttPassword string) error {
	var weak []string
	if jwtSecret == "" || jwtSecret == "iot_jwt_super_secret_key_2026" || len(jwtSecret) < 16 {
		weak = append(weak, "JWT_SECRET")
	}
	if adminAPIKey == "" || adminAPIKey == "iot_admin_secret_key_2026" || len(adminAPIKey) < 16 {
		weak = append(weak, "ADMIN_API_KEY")
	}
	if adminPassword == "" || adminPassword == "admin123" || len(adminPassword) < 8 {
		weak = append(weak, "ADMIN_PASSWORD")
	}
	if mqttPassword == "" || mqttPassword == "iot_mqtt_admin_2026" || len(mqttPassword) < 12 {
		weak = append(weak, "MQTT_PASSWORD")
	}

	if len(weak) > 0 {
		msg := fmt.Sprintf("weak or default secrets active: %s", strings.Join(weak, ", "))
		if strings.EqualFold(strings.TrimSpace(appEnv), "production") {
			return fmt.Errorf("refusing startup in APP_ENV=production due to %s", msg)
		}
		log.Printf("[SECURITY WARNING] %s (override via environment before deploying to production)", msg)
	}
	return nil
}

// ValidateProductionHosting enforces non-wildcard CORS and Redis authentication in APP_ENV=production.
func ValidateProductionHosting(appEnv, corsAllowedOrigins, redisHost, redisPassword string) error {
	if !strings.EqualFold(strings.TrimSpace(appEnv), "production") {
		return nil
	}

	var issues []string
	trimmedCORS := strings.TrimSpace(corsAllowedOrigins)
	if trimmedCORS == "" || trimmedCORS == "*" {
		issues = append(issues, "CORS_ALLOWED_ORIGINS (must be explicit origin(s), not '*')")
	} else {
		for _, o := range strings.Split(trimmedCORS, ",") {
			if strings.TrimSpace(o) == "*" {
				issues = append(issues, "CORS_ALLOWED_ORIGINS (must not contain wildcard '*')")
				break
			}
		}
	}

	if strings.TrimSpace(redisHost) != "" && len(strings.TrimSpace(redisPassword)) < 12 {
		issues = append(issues, "REDIS_PASSWORD (must be set with at least 12 characters)")
	}

	if len(issues) > 0 {
		return fmt.Errorf("refusing startup in APP_ENV=production due to insecure hosting configuration: %s", strings.Join(issues, ", "))
	}
	return nil
}

func corsAndSecurityMiddleware(allowedOrigins string, next http.Handler) http.Handler {
	allowAll := strings.TrimSpace(allowedOrigins) == "" || strings.TrimSpace(allowedOrigins) == "*"
	originSet := make(map[string]bool)
	if !allowAll {
		for _, o := range strings.Split(allowedOrigins, ",") {
			trimmed := strings.TrimSpace(o)
			if trimmed != "" {
				originSet[trimmed] = true
			}
		}
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Security response headers
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")

		// CORS headers
		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if allowAll {
			if origin != "" {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Access-Control-Allow-Credentials", "true")
				w.Header().Set("Vary", "Origin")
			} else {
				w.Header().Set("Access-Control-Allow-Origin", "*")
			}
		} else if origin != "" && originSet[origin] {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Vary", "Origin")
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Requested-With, X-API-Key, X-Device-Token, X-Tenant-ID")

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusOK)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// buildPostgresDSN constructs the PostgreSQL connection string, honoring DATABASE_URL (e.g. Render/cloud Postgres)
// when present and otherwise assembling a DSN from POSTGRES_* environment variables.
func buildPostgresDSN(cfg Config) string {
	if dbURL := strings.TrimSpace(cfg.DatabaseURL); dbURL != "" {
		if u, err := url.Parse(dbURL); err == nil && (u.Scheme == "postgres" || u.Scheme == "postgresql") {
			q := u.Query()
			if q.Get("connect_timeout") == "" {
				q.Set("connect_timeout", "5")
			}
			if cfg.DBSSLMode != "" && q.Get("sslmode") == "" {
				q.Set("sslmode", cfg.DBSSLMode)
			}
			u.RawQuery = q.Encode()
			return u.String()
		}
		return dbURL
	}

	sslMode := strings.TrimSpace(cfg.DBSSLMode)
	if sslMode == "" {
		sslMode = "disable"
	}
	return fmt.Sprintf(
		"host=%s port=%s user=%s password=%s dbname=%s sslmode=%s connect_timeout=5",
		cfg.DBHost, cfg.DBPort, cfg.DBUser, cfg.DBPassword, cfg.DBName, sslMode,
	)
}

func initDB(cfg Config) (*sql.DB, error) {
	connStr := buildPostgresDSN(cfg)

	db, err := sql.Open("postgres", connStr)
	if err != nil {
		return nil, err
	}

	db.SetMaxOpenConns(20)
	db.SetMaxIdleConns(10)
	db.SetConnMaxLifetime(5 * time.Minute)

	if err := db.Ping(); err != nil {
		return nil, err
	}

	return db, nil
}

func main() {
	cfg := loadConfig()
	if err := ValidateProductionSecurity(cfg.AppEnv, cfg.JWTSecret, cfg.AdminAPIKey, cfg.AdminPassword, cfg.MQTTPassword); err != nil {
		log.Fatalf("[SECURITY FATAL] %v", err)
	}
	if err := ValidateProductionHosting(cfg.AppEnv, cfg.CORSAllowedOrigins, cfg.RedisHost, cfg.RedisPassword); err != nil {
		log.Fatalf("[SECURITY FATAL] %v", err)
	}
	log.Printf("Starting IoT Backend Service on port %s (env: %s)...", cfg.ServerPort, cfg.AppEnv)

	var db *sql.DB
	api := handlers.NewAPIHandler(nil, cfg.AdminAPIKey)
	if strings.TrimSpace(os.Getenv("DEVICE_CA_DIR")) == "" && strings.TrimSpace(os.Getenv("DEVICE_CA_CERT_FILE")) == "" {
		api.SetDeviceCADir("./data/certs")
	}
	api.SetTelemetryRetention(cfg.MaxTelemetryRecords, cfg.PruneIntervalSeconds)
	log.Printf("[RETENTION] Telemetry retention policy active: max %d records (prune interval: %ds)", cfg.MaxTelemetryRecords, cfg.PruneIntervalSeconds)
	log.Printf("[PROVISIONING] Security mode active: %s", api.GetProvisioningSecurityMode())

	// Initialize Redis High-Speed L1 Cache & Distributed Rate Limiter
	redisAddr := fmt.Sprintf("%s:%s", cfg.RedisHost, cfg.RedisPort)
	cacheSvc := redis.NewCacheService(redisAddr, cfg.RedisPassword, 0)
	api.SetRedisCache(cacheSvc)
	api.SetFCMServerKey(cfg.FCMServerKey)
	api.SetFCMServiceAccount(cfg.FCMCredentialsFile, cfg.FCMServiceAccountJSON)
	if cacheSvc.CheckConnection() {
		log.Printf("[REDIS] High-speed L1 cache connected: %s", redisAddr)
	} else {
		log.Printf("[REDIS] Notice: Redis not yet reachable at %s. Operating with in-memory L1 cache until service connects.", redisAddr)
	}

	// Background worker to auto-reconnect Redis if it restarts or becomes available
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			if !cacheSvc.IsConnected() {
				_ = cacheSvc.CheckConnection()
			}
		}
	}()

	// Decouple MQTT from DB: initialize MQTT service with authenticated broker connection, optional TLS, & dynamic security sync
	var mqttTLSCfg *tls.Config
	lowerBroker := strings.ToLower(strings.TrimSpace(cfg.MQTTBrokerURL))
	if cfg.MQTTTLSCAFile != "" || cfg.MQTTTLSCertFile != "" || cfg.MQTTTLSServerName != "" || cfg.MQTTTLSInsecure ||
		strings.HasPrefix(lowerBroker, "ssl://") || strings.HasPrefix(lowerBroker, "tls://") || strings.HasPrefix(lowerBroker, "mqtts://") {
		var tlsErr error
		mqttTLSCfg, tlsErr = mqtt.LoadMQTTTLSConfig(cfg.MQTTTLSCAFile, cfg.MQTTTLSCertFile, cfg.MQTTTLSKeyFile, cfg.MQTTTLSServerName, cfg.MQTTTLSInsecure)
		if tlsErr != nil {
			log.Fatalf("[MQTT TLS FATAL] %v", tlsErr)
		}
		log.Printf("[MQTT TLS] Encrypted broker transport enabled (CA=%q, insecure=%v)", cfg.MQTTTLSCAFile, cfg.MQTTTLSInsecure)
	}
	mqttSvc := mqtt.NewMQTTServiceWithTLS(cfg.MQTTBrokerURL, cfg.MQTTClientID, cfg.MQTTUsername, cfg.MQTTPassword, cfg.MQTTDynSecEnabled, mqttTLSCfg, api)
	mqttSvc.SetOnConnectCallback(api.ReconcileMQTTDynamicSecurity)
	api.SetMQTTPublisher(mqttSvc)
	if err := mqttSvc.Start(); err != nil {
		log.Printf("[MQTT] Notice: Broker not yet connected (%s): %v. Auto-reconnect retry loop active.", cfg.MQTTBrokerURL, err)
	}

	// Background worker to auto-reconnect when Mosquitto starts/becomes available
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			if !mqttSvc.IsConnected() {
				if err := mqttSvc.Start(); err == nil {
					log.Printf("[MQTT] Successfully connected to broker: %s", cfg.MQTTBrokerURL)
				}
			}
		}
	}()

	var lastDBErr string
	tryConnectDB := func() {
		newDB, err := initDB(cfg)
		if err == nil {
			db = newDB
			lastDBErr = ""
			api.SetDB(newDB)
			log.Println("[Success] Connected to PostgreSQL/TimescaleDB successfully.")
			// Initial retention prune check upon connecting
			go func() {
				if pruned, err := api.PruneOldTelemetry(cfg.MaxTelemetryRecords); err == nil && pruned > 0 {
					log.Printf("[RETENTION] Initial prune: removed %d old telemetry records exceeding %d cap", pruned, cfg.MaxTelemetryRecords)
				}
			}()
		} else if err.Error() != lastDBErr {
			lastDBErr = err.Error()
			log.Printf("[DB] PostgreSQL connection failed (%v). Retrying in background...", err)
		}
	}

	// Initial database connection attempt
	tryConnectDB()
	if db == nil {
		log.Println("[Notice] PostgreSQL database not reachable yet. Running in temporary in-memory mode until database connects.")
		log.Println("[Notice] Configure DATABASE_URL or POSTGRES_* env vars (or run: docker compose up -d inside infra/).")
	}

	// Background worker to auto-reconnect when TimescaleDB starts
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			if db == nil || db.Ping() != nil {
				tryConnectDB()
			}
		}
	}()

	// Background worker to enforce global telemetry retention cap (default 10,000 records)
	go func() {
		ticker := time.NewTicker(time.Duration(cfg.PruneIntervalSeconds) * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			if api != nil {
				if pruned, err := api.PruneOldTelemetry(cfg.MaxTelemetryRecords); err == nil && pruned > 0 {
					log.Printf("[RETENTION] Successfully pruned %d old telemetry records (exceeded %d global cap)", pruned, cfg.MaxTelemetryRecords)
				}
			}
		}
	}()

	// Background worker to mark stale devices offline after 60 seconds of telemetry silence
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			if api != nil {
				_, _ = api.CheckStaleDevices(60 * time.Second)
			}
		}
	}()

	// HTTP Handlers & Router (Go 1.22+ pattern routing)
	mux := http.NewServeMux()

	// Tenant Management
	mux.HandleFunc("GET /api/v1/tenants", api.AuthMiddleware(api.GetTenants))
	mux.HandleFunc("POST /api/v1/tenants", api.AuthMiddleware(api.CreateTenant))
	mux.HandleFunc("DELETE /api/v1/tenants/{id}", api.AuthMiddleware(api.DeleteTenant))

	// Channel Management
	mux.HandleFunc("GET /api/v1/channels", api.AuthMiddleware(api.GetChannels))
	mux.HandleFunc("POST /api/v1/channels", api.AuthMiddleware(api.CreateChannel))
	mux.HandleFunc("DELETE /api/v1/channels/{id}", api.AuthMiddleware(api.DeleteChannel))

	// Device Registry
	mux.HandleFunc("GET /api/v1/devices", api.AuthMiddleware(api.GetDevices))
	mux.HandleFunc("POST /api/v1/devices", api.AuthMiddleware(api.CreateDevice))

	// Telemetry Queries, Export & Real-Time SSE Event Stream
	mux.HandleFunc("GET /api/v1/devices/{id}/telemetry/latest", api.AuthMiddleware(api.GetLatestTelemetry))
	mux.HandleFunc("GET /api/v1/devices/{id}/telemetry/history", api.AuthMiddleware(api.GetTelemetryHistory))
	mux.HandleFunc("GET /api/v1/devices/{id}/telemetry/export", api.AuthMiddleware(api.ExportTelemetry))
	mux.HandleFunc("GET /api/v1/telemetry/stream", api.StreamTelemetry)
	mux.HandleFunc("GET /api/v1/telemetry/stats", api.AuthMiddleware(api.GetTelemetryStats))
	mux.HandleFunc("POST /api/v1/telemetry/prune", api.AuthMiddleware(api.PruneTelemetryHTTP))

	// Telemetry Ingestion (HTTP)
	mux.HandleFunc("POST /api/v1/devices/{id}/telemetry", api.IngestDeviceTelemetry)
	mux.HandleFunc("POST /api/v1/telemetry", api.IngestTelemetry)

	// Device Management & Provisioning
	mux.HandleFunc("PATCH /api/v1/devices/{id}", api.AuthMiddleware(api.UpdateDevice))
	mux.HandleFunc("PUT /api/v1/devices/{id}", api.AuthMiddleware(api.UpdateDevice))
	mux.HandleFunc("GET /api/v1/devices/{id}/token", api.AuthMiddleware(api.RevealDeviceToken))
	mux.HandleFunc("POST /api/v1/devices/{id}/token", api.AuthMiddleware(api.RegenerateDeviceToken))
	mux.HandleFunc("DELETE /api/v1/devices/{id}", api.AuthMiddleware(api.DeleteDevice))
	mux.HandleFunc("POST /api/v1/devices/reset", api.AuthMiddleware(api.ResetDevices))
	mux.HandleFunc("POST /api/v1/devices/provision-tokens", api.AuthMiddleware(api.CreateProvisioningToken))
	mux.HandleFunc("GET /api/v1/devices/provision-tokens", api.AuthMiddleware(api.ListProvisioningTokens))
	mux.HandleFunc("DELETE /api/v1/devices/provision-tokens/{id}", api.AuthMiddleware(api.DeleteProvisioningToken))
	mux.HandleFunc("POST /api/v1/devices/claim", api.ClaimDevice)
	mux.HandleFunc("POST /api/v1/devices/renew-cert", api.RenewDeviceCertificate)
	mux.HandleFunc("GET /api/v1/devices/{id}/certificates", api.AuthMiddleware(api.ListDeviceCertificates))
	mux.HandleFunc("POST /api/v1/devices/{id}/certificates/{serial}/revoke", api.AuthMiddleware(api.RevokeDeviceCertificate))
	mux.HandleFunc("POST /api/v1/devices/{id}/revoke", api.AuthMiddleware(api.RevokeDevice))
	mux.HandleFunc("POST /api/v1/devices/{id}/restore", api.AuthMiddleware(api.RestoreDevice))
	mux.HandleFunc("GET /api/v1/provisioning/config", api.AuthMiddleware(api.GetProvisioningConfig))
	mux.HandleFunc("GET /api/v1/provisioning/ca.crt", api.GetDeviceCACert)
	mux.HandleFunc("GET /api/v1/provisioning/crl.pem", api.GetProvisioningCRL)
	mux.HandleFunc("GET /api/v1/provisioning/audit", api.AuthMiddleware(api.GetProvisioningAuditLogs))

	// Downlink Device Control & Actuation Commands
	mux.HandleFunc("POST /api/v1/devices/{id}/commands", api.AuthMiddleware(api.SendCommand))
	mux.HandleFunc("GET /api/v1/devices/{id}/commands", api.AuthMiddleware(api.GetDeviceCommands))
	mux.HandleFunc("POST /api/v1/devices/{id}/command_ack", api.AcknowledgeCommandHTTP)

	// Over-the-Air (OTA) Updates & Firmware Distribution
	mux.HandleFunc("POST /api/v1/devices/{id}/ota", api.AuthMiddleware(api.TriggerDeviceOTA))
	mux.HandleFunc("POST /api/v1/ota/firmware", api.AuthMiddleware(api.UploadFirmware))
	mux.HandleFunc("GET /api/v1/ota/firmware", api.AuthMiddleware(api.ListFirmwares))
	mux.HandleFunc("DELETE /api/v1/ota/firmware/{id}", api.AuthMiddleware(api.DeleteFirmware))
	mux.HandleFunc("GET /api/v1/ota/firmware/{filename}", api.GetFirmwareBinary)

	// User Authentication, Mobile OTP Verification & Session Management (JWT + Rotating Refresh)
	mux.HandleFunc("POST /api/v1/auth/register", api.Register)
	mux.HandleFunc("POST /api/v1/auth/register/verify-otp", api.VerifyRegisterOTP)
	mux.HandleFunc("POST /api/v1/auth/register/resend-otp", api.ResendRegisterOTP)
	mux.HandleFunc("POST /api/v1/auth/login", api.Login)
	mux.HandleFunc("GET /api/v1/auth/google/config", api.GetGoogleAuthConfig)
	mux.HandleFunc("GET /api/v1/auth/google/start", api.GoogleAuthStart)
	mux.HandleFunc("GET /api/v1/auth/google/callback", api.GoogleAuthCallback)
	mux.HandleFunc("POST /api/v1/auth/google/exchange", api.GoogleAuthExchange)
	mux.HandleFunc("POST /api/v1/auth/google/token", api.GoogleIDTokenLogin)
	mux.HandleFunc("POST /api/v1/auth/password-reset/request", api.RequestPasswordReset)
	mux.HandleFunc("POST /api/v1/auth/password-reset/resend-otp", api.ResendPasswordResetOTP)
	mux.HandleFunc("POST /api/v1/auth/password-reset/confirm", api.ConfirmPasswordReset)
	mux.HandleFunc("POST /api/v1/auth/user-id-recovery/request", api.RequestUserIDRecovery)
	mux.HandleFunc("POST /api/v1/auth/user-id-recovery/resend-otp", api.ResendUserIDRecoveryOTP)
	mux.HandleFunc("POST /api/v1/auth/user-id-recovery/confirm", api.ConfirmUserIDRecovery)
	mux.HandleFunc("POST /api/v1/auth/refresh", api.RefreshSession)
	mux.HandleFunc("POST /api/v1/auth/logout", api.Logout)
	mux.HandleFunc("POST /api/v1/auth/logout-all", api.AuthMiddleware(api.LogoutAll))
	mux.HandleFunc("GET /api/v1/auth/me", api.AuthMiddleware(api.GetMe))
	mux.HandleFunc("PATCH /api/v1/auth/me", api.AuthMiddleware(api.UpdateProfile))
	mux.HandleFunc("POST /api/v1/auth/change-password", api.AuthMiddleware(api.ChangePassword))
	mux.HandleFunc("GET /api/v1/auth/sessions", api.AuthMiddleware(api.ListSessions))
	mux.HandleFunc("DELETE /api/v1/auth/sessions/{id}", api.AuthMiddleware(api.RevokeSession))
	mux.HandleFunc("POST /api/v1/auth/sse-ticket", api.AuthMiddleware(api.IssueSSETicket))
	mux.HandleFunc("GET /api/v1/auth/audit", api.AuthMiddleware(api.GetAuthAuditLogs))
	mux.HandleFunc("GET /api/v1/users", api.AuthMiddleware(api.GetUsers))
	mux.HandleFunc("PATCH /api/v1/users/{id}/status", api.AuthMiddleware(api.AdminUpdateUserStatus))
	mux.HandleFunc("POST /api/v1/users/{id}/revoke-sessions", api.AuthMiddleware(api.AdminRevokeUserSessions))
	mux.HandleFunc("DELETE /api/v1/users/{id}", api.AuthMiddleware(api.DeleteUser))

	// Guardrail Threshold Rules Engine
	mux.HandleFunc("GET /api/v1/rules", api.AuthMiddleware(api.GetRules))
	mux.HandleFunc("POST /api/v1/rules", api.AuthMiddleware(api.CreateRule))
	mux.HandleFunc("DELETE /api/v1/rules/{id}", api.AuthMiddleware(api.DeleteRule))

	// Alarms Management
	mux.HandleFunc("GET /api/v1/alarms", api.AuthMiddleware(api.GetAlarms))
	mux.HandleFunc("POST /api/v1/alarms/{id}/acknowledge", api.AuthMiddleware(api.AcknowledgeAlarm))
	mux.HandleFunc("POST /api/v1/alarms/{id}/resolve", api.AuthMiddleware(api.ResolveAlarm))
	mux.HandleFunc("DELETE /api/v1/alarms/{id}", api.AuthMiddleware(api.DeleteAlarm))

	// Alarm Notification Dispatchers (Alert Channels: Slack, Discord, Webhooks)
	mux.HandleFunc("GET /api/v1/notifications/channels", api.AuthMiddleware(api.GetNotificationChannels))
	mux.HandleFunc("POST /api/v1/notifications/channels", api.AuthMiddleware(api.CreateNotificationChannel))
	mux.HandleFunc("DELETE /api/v1/notifications/channels/{id}", api.AuthMiddleware(api.DeleteNotificationChannel))
	mux.HandleFunc("POST /api/v1/notifications/test", api.AuthMiddleware(api.TestNotificationChannel))

	// Firebase Cloud Messaging (FCM) Mobile Push Alerts
	mux.HandleFunc("GET /api/v1/notifications/fcm/config", api.GetFCMConfig)
	mux.HandleFunc("GET /api/v1/notifications/fcm/tokens", api.AuthMiddleware(api.GetFCMTokens))
	mux.HandleFunc("POST /api/v1/notifications/fcm/token", api.AuthMiddleware(api.RegisterFCMToken))
	mux.HandleFunc("DELETE /api/v1/notifications/fcm/token/{id}", api.AuthMiddleware(api.DeleteFCMToken))
	mux.HandleFunc("POST /api/v1/notifications/fcm/test", api.AuthMiddleware(api.TestFCMPush))

	// Redis L1 High-Speed Cache & In-Memory Performance Metrics
	mux.HandleFunc("GET /api/v1/system/cache-stats", api.AuthMiddleware(api.GetSystemCacheStats))
	mux.HandleFunc("POST /api/v1/system/cache-flush", api.AuthMiddleware(api.FlushSystemCache))

	// Healthcheck & Root
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		dbStatus := "connected"
		if db == nil || db.Ping() != nil {
			dbStatus = "disconnected"
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"status":    "ok",
			"service":   "iot-backend",
			"database":  dbStatus,
			"timestamp": time.Now().UTC().Format(time.RFC3339),
		})
	})

	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"message": "IoT Platform Backend API",
			"version": "1.2.0",
			"endpoints": []string{
				"GET  /health",
				"POST /api/v1/auth/login",
				"GET  /api/v1/auth/me (Protected)",
				"GET  /api/v1/rules",
				"POST /api/v1/rules (Protected)",
				"DELETE /api/v1/rules/{id} (Protected)",
				"GET  /api/v1/alarms",
				"POST /api/v1/alarms/{id}/acknowledge (Protected)",
				"POST /api/v1/alarms/{id}/resolve (Protected)",
				"DELETE /api/v1/alarms/{id} (Protected)",
				"GET  /api/v1/tenants",
				"POST /api/v1/tenants",
				"DELETE /api/v1/tenants/{id} (Protected)",
				"GET  /api/v1/channels",
				"POST /api/v1/channels",
				"DELETE /api/v1/channels/{id} (Protected)",
				"GET  /api/v1/devices",
				"POST /api/v1/devices (Protected)",
				"GET  /api/v1/devices/{id}/telemetry/latest",
				"GET  /api/v1/devices/{id}/telemetry/history",
				"GET  /api/v1/telemetry/stats",
				"POST /api/v1/telemetry/prune (Protected)",
				"POST /api/v1/devices/{id}/telemetry",
				"POST /api/v1/telemetry",
				"DELETE /api/v1/devices/{id} (Protected)",
				"POST /api/v1/devices/reset (Protected)",
			},
		})
	})

	addr := ":" + cfg.ServerPort
	log.Printf("Server listening on %s (Healthcheck: http://localhost:%s/health)", addr, cfg.ServerPort)

	srv := &http.Server{
		Addr:              addr,
		Handler:           corsAndSecurityMiddleware(cfg.CORSAllowedOrigins, mux),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20, // 1 MB
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("Server stopped unexpectedly: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("[SHUTDOWN] Signal received, draining HTTP connections...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("[SHUTDOWN] HTTP shutdown error: %v", err)
	}
	mqttSvc.Stop()
	if db != nil {
		_ = db.Close()
	}
	log.Println("[SHUTDOWN] Clean shutdown completed.")
}
