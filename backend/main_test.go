package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestValidateProductionSecurity(t *testing.T) {
	// Development mode warns on default secrets without failing
	if err := ValidateProductionSecurity("development", "iot_jwt_super_secret_key_2026", "iot_admin_secret_key_2026", "admin123", "iot_mqtt_admin_2026"); err != nil {
		t.Fatalf("expected development mode to permit default secrets, got: %v", err)
	}

	// Production mode MUST reject default secrets
	if err := ValidateProductionSecurity("production", "iot_jwt_super_secret_key_2026", "strong_admin_api_key_9999", "StrongAdminPass1!", "StrongMqttPass1!"); err == nil {
		t.Fatalf("expected production mode to reject default JWT_SECRET")
	}
	if err := ValidateProductionSecurity("production", "strong_jwt_secret_key_9999", "strong_admin_api_key_9999", "admin123", "StrongMqttPass1!"); err == nil {
		t.Fatalf("expected production mode to reject default ADMIN_PASSWORD")
	}

	// Production mode succeeds with strong non-default secrets
	if err := ValidateProductionSecurity("production", "prod_jwt_secret_32_bytes_minimum_xx", "prod_admin_api_key_32_bytes_min_xx", "ProdAdminPass#2026", "ProdMqttPass#2026"); err != nil {
		t.Fatalf("expected production mode to accept strong secrets, got: %v", err)
	}
}

func TestCORSAndSecurityHeadersMiddleware(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	handler := corsAndSecurityMiddleware("https://iot.example.com", inner)

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	req.Header.Set("Origin", "https://iot.example.com")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("expected X-Content-Type-Options: nosniff")
	}
	if rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Errorf("expected X-Frame-Options: DENY")
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "https://iot.example.com" {
		t.Errorf("expected allow-origin https://iot.example.com, got %q", rec.Header().Get("Access-Control-Allow-Origin"))
	}

	// Disallowed origin must not be reflected
	badReq := httptest.NewRequest(http.MethodGet, "/health", nil)
	badReq.Header.Set("Origin", "https://evil.example.com")
	badRec := httptest.NewRecorder()
	handler.ServeHTTP(badRec, badReq)
	if badRec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("expected no Access-Control-Allow-Origin for disallowed origin, got %q", badRec.Header().Get("Access-Control-Allow-Origin"))
	}

	// Wildcard dev mode reflects explicit Origin with credentials so cross-origin Render/SPA requests work
	wildHandler := corsAndSecurityMiddleware("*", inner)
	wildReq := httptest.NewRequest(http.MethodGet, "/health", nil)
	wildReq.Header.Set("Origin", "https://my-frontend.onrender.com")
	wildRec := httptest.NewRecorder()
	wildHandler.ServeHTTP(wildRec, wildReq)
	if wildRec.Header().Get("Access-Control-Allow-Origin") != "https://my-frontend.onrender.com" {
		t.Errorf("expected reflected Origin for wildcard CORS with Origin header, got %q", wildRec.Header().Get("Access-Control-Allow-Origin"))
	}
	if wildRec.Header().Get("Access-Control-Allow-Credentials") != "true" {
		t.Errorf("expected Access-Control-Allow-Credentials: true, got %q", wildRec.Header().Get("Access-Control-Allow-Credentials"))
	}
}

func TestValidateProductionHosting(t *testing.T) {
	// Development mode permits wildcard CORS and empty Redis password
	if err := ValidateProductionHosting("development", "*", "localhost", ""); err != nil {
		t.Fatalf("expected development mode to allow default hosting settings, got: %v", err)
	}

	// Production rejects wildcard CORS
	if err := ValidateProductionHosting("production", "*", "redis", "strong_redis_password_123"); err == nil {
		t.Fatalf("expected production mode to reject wildcard CORS_ALLOWED_ORIGINS")
	}
	if err := ValidateProductionHosting("production", "https://iot.example.com,*", "redis", "strong_redis_password_123"); err == nil {
		t.Fatalf("expected production mode to reject comma-list wildcard CORS_ALLOWED_ORIGINS")
	}

	// Production rejects empty or short REDIS_PASSWORD when RedisHost is set
	if err := ValidateProductionHosting("production", "https://iot.example.com", "redis", ""); err == nil {
		t.Fatalf("expected production mode to reject empty REDIS_PASSWORD")
	}
	if err := ValidateProductionHosting("production", "https://iot.example.com", "redis", "shortpass"); err == nil {
		t.Fatalf("expected production mode to reject short REDIS_PASSWORD")
	}

	// Production accepts explicit CORS origin and strong Redis password
	if err := ValidateProductionHosting("production", "https://iot.example.com", "redis", "strong_redis_password_123"); err != nil {
		t.Fatalf("expected production mode to accept hardened hosting settings, got: %v", err)
	}
}

func TestBuildPostgresDSN(t *testing.T) {
	// 1. DATABASE_URL takes precedence and injects connect_timeout
	dsn := buildPostgresDSN(Config{
		DatabaseURL: "postgres://user:pass@dpg-123.oregon-postgres.render.com/iot_db",
		DBHost:      "localhost",
		DBPort:      "5433",
	})
	if dsn != "postgres://user:pass@dpg-123.oregon-postgres.render.com/iot_db?connect_timeout=5" {
		t.Fatalf("unexpected DSN from DATABASE_URL: %q", dsn)
	}

	// 2. DATABASE_URL respects explicit POSTGRES_SSLMODE if missing from query
	dsnSSL := buildPostgresDSN(Config{
		DatabaseURL: "postgres://user:pass@db.example.com/iot_db",
		DBSSLMode:   "require",
	})
	if dsnSSL != "postgres://user:pass@db.example.com/iot_db?connect_timeout=5&sslmode=require" {
		t.Fatalf("unexpected DSN with sslmode: %q", dsnSSL)
	}

	// 3. Fallback to individual POSTGRES_* fields with default sslmode=disable
	fallback := buildPostgresDSN(Config{
		DBHost:     "localhost",
		DBPort:     "5433",
		DBUser:     "iot_user",
		DBPassword: "secret",
		DBName:     "iot_platform",
	})
	expected := "host=localhost port=5433 user=iot_user password=secret dbname=iot_platform sslmode=disable connect_timeout=5"
	if fallback != expected {
		t.Fatalf("expected %q, got %q", expected, fallback)
	}
}
