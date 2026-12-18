package handlers

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"iot-backend/backend/models"
)

func signMockGoogleIDToken(t *testing.T, priv *rsa.PrivateKey, kid string, claims map[string]interface{}) string {
	t.Helper()
	headerJSON, _ := json.Marshal(map[string]string{
		"alg": "RS256",
		"typ": "JWT",
		"kid": kid,
	})
	claimsJSON, _ := json.Marshal(claims)
	signingInput := base64.RawURLEncoding.EncodeToString(headerJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatalf("failed signing mock Google ID token: %v", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func startMockGoogleEndpoints(t *testing.T, priv *rsa.PrivateKey, kid string, tokenBuilder func(r *http.Request) (int, map[string]interface{})) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/certs", func(w http.ResponseWriter, r *http.Request) {
		pub := &priv.PublicKey
		eBytes := big.NewInt(int64(pub.E)).Bytes()
		jwks := map[string]interface{}{
			"keys": []map[string]string{
				{
					"kid": kid,
					"kty": "RSA",
					"alg": "RS256",
					"use": "sig",
					"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
					"e":   base64.RawURLEncoding.EncodeToString(eBytes),
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(jwks)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		status, payload := tokenBuilder(r)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(payload)
	})
	return httptest.NewServer(mux)
}

func TestGoogleAuthConfigEndpoint(t *testing.T) {
	api := NewAPIHandler(nil, "test_admin_key")

	// Unconfigured
	t.Setenv("GOOGLE_CLIENT_ID", "")
	t.Setenv("GOOGLE_CLIENT_SECRET", "")
	rec1 := httptest.NewRecorder()
	api.GetGoogleAuthConfig(rec1, httptest.NewRequest("GET", "/api/v1/auth/google/config", nil))
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec1.Code)
	}
	var res1 map[string]interface{}
	_ = json.Unmarshal(rec1.Body.Bytes(), &res1)
	if res1["enabled"] != false {
		t.Fatalf("expected enabled=false when env vars empty, got %v", res1["enabled"])
	}

	// Configured (secret must never be exposed)
	t.Setenv("GOOGLE_CLIENT_ID", "test-google-client-id")
	t.Setenv("GOOGLE_CLIENT_SECRET", "super-secret-google-value")
	rec2 := httptest.NewRecorder()
	api.GetGoogleAuthConfig(rec2, httptest.NewRequest("GET", "/api/v1/auth/google/config", nil))
	if strings.Contains(rec2.Body.String(), "super-secret-google-value") {
		t.Fatalf("client secret leaked in config response")
	}
	var res2 map[string]interface{}
	_ = json.Unmarshal(rec2.Body.Bytes(), &res2)
	if res2["enabled"] != true {
		t.Fatalf("expected enabled=true when configured, got %v", res2["enabled"])
	}
}

func TestGoogleOAuthPKCEFlowEndToEnd(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("failed generating RSA key: %v", err)
	}
	kid := "google-key-1"
	clientID := "1234567890-abc.apps.googleusercontent.com"
	clientSecret := "google-secret-xyz"

	t.Setenv("GOOGLE_CLIENT_ID", clientID)
	t.Setenv("GOOGLE_CLIENT_SECRET", clientSecret)
	t.Setenv("GOOGLE_REDIRECT_URL", "http://localhost:3000/api/v1/auth/google/callback")
	t.Setenv("FRONTEND_URL", "http://localhost:3000")

	var capturedCodeChallenge string
	var capturedCodeVerifier string

	mockSrv := startMockGoogleEndpoints(t, priv, kid, func(r *http.Request) (int, map[string]interface{}) {
		_ = r.ParseForm()
		capturedCodeVerifier = r.FormValue("code_verifier")
		if r.FormValue("client_id") != clientID || r.FormValue("client_secret") != clientSecret {
			return http.StatusUnauthorized, map[string]interface{}{"error": "invalid_client"}
		}
		idToken := signMockGoogleIDToken(t, priv, kid, map[string]interface{}{
			"iss":            "https://accounts.google.com",
			"aud":            clientID,
			"sub":            "google-sub-1001",
			"email":          "Elena.Vance@Plant.com",
			"email_verified": true,
			"name":           "Elena Vance",
			"exp":            time.Now().UTC().Add(10 * time.Minute).Unix(),
		})
		return http.StatusOK, map[string]interface{}{
			"id_token":     idToken,
			"access_token": "mock_google_access_token",
		}
	})
	defer mockSrv.Close()

	api := NewAPIHandler(nil, "test_admin_key")
	api.googleJWKSURL = mockSrv.URL + "/certs"
	api.googleTokenEndpoint = mockSrv.URL + "/token"

	// 1. Start Google OAuth
	startReq := httptest.NewRequest("GET", "/api/v1/auth/google/start?remember_me=true", nil)
	startRec := httptest.NewRecorder()
	api.GoogleAuthStart(startRec, startReq)
	if startRec.Code != http.StatusFound {
		t.Fatalf("expected 302 redirect on GoogleAuthStart, got %d", startRec.Code)
	}
	loc := startRec.Header().Get("Location")
	parsedLoc, err := url.Parse(loc)
	if err != nil {
		t.Fatalf("invalid redirect URL: %v", err)
	}
	q := parsedLoc.Query()
	state := q.Get("state")
	capturedCodeChallenge = q.Get("code_challenge")
	if state == "" || capturedCodeChallenge == "" || q.Get("code_challenge_method") != "S256" {
		t.Fatalf("missing OAuth state or PKCE challenge in redirect: %s", loc)
	}

	var stateCookie *http.Cookie
	for _, c := range startRec.Result().Cookies() {
		if c.Name == googleStateCookieName {
			stateCookie = c
		}
	}
	if stateCookie == nil || !stateCookie.HttpOnly {
		t.Fatalf("expected HttpOnly %s cookie", googleStateCookieName)
	}

	// 2. Callback from Google
	cbReq := httptest.NewRequest("GET", "/api/v1/auth/google/callback?code=auth_code_123&state="+url.QueryEscape(state), nil)
	cbReq.AddCookie(stateCookie)
	cbRec := httptest.NewRecorder()
	api.GoogleAuthCallback(cbRec, cbReq)
	if cbRec.Code != http.StatusFound {
		t.Fatalf("expected 302 redirect on callback, got %d", cbRec.Code)
	}
	cbLoc := cbRec.Header().Get("Location")
	cbURL, _ := url.Parse(cbLoc)
	googleCode := cbURL.Query().Get("google_code")
	if googleCode == "" {
		t.Fatalf("expected google_code in frontend redirect, got %s", cbLoc)
	}

	// Verify PKCE code_verifier hashes to original code_challenge
	sum := sha256.Sum256([]byte(capturedCodeVerifier))
	if base64.RawURLEncoding.EncodeToString(sum[:]) != capturedCodeChallenge {
		t.Fatalf("PKCE code_verifier did not match S256 code_challenge")
	}

	// 3. Exchange single-use google_code for platform JWT & HttpOnly refresh cookie
	exRec := httptest.NewRecorder()
	api.GoogleAuthExchange(exRec, httptest.NewRequest("POST", "/api/v1/auth/google/exchange", strings.NewReader(`{"code":"`+googleCode+`"}`)))
	if exRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on GoogleAuthExchange, got %d: %s", exRec.Code, exRec.Body.String())
	}
	var loginRes models.LoginResponse
	_ = json.Unmarshal(exRec.Body.Bytes(), &loginRes)
	if loginRes.Token == "" || loginRes.User.Email != "elena.vance@plant.com" || loginRes.User.AuthProvider != "google" {
		t.Fatalf("unexpected Google login response: %+v", loginRes)
	}

	// 4. Replaying the same google_code must fail
	replayRec := httptest.NewRecorder()
	api.GoogleAuthExchange(replayRec, httptest.NewRequest("POST", "/api/v1/auth/google/exchange", strings.NewReader(`{"code":"`+googleCode+`"}`)))
	if replayRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on replayed google_code, got %d", replayRec.Code)
	}

	// 5. Issued JWT works on /api/v1/auth/me
	meReq := httptest.NewRequest("GET", "/api/v1/auth/me", nil)
	meReq.Header.Set("Authorization", "Bearer "+loginRes.Token)
	meRec := httptest.NewRecorder()
	api.GetMe(meRec, meReq)
	if meRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /auth/me with Google session JWT, got %d", meRec.Code)
	}
}

func TestGoogleOAuthRejectsBadStateAndUnverifiedEmail(t *testing.T) {
	priv, _ := rsa.GenerateKey(rand.Reader, 2048)
	kid := "google-key-2"
	clientID := "client-id-test"
	t.Setenv("GOOGLE_CLIENT_ID", clientID)
	t.Setenv("GOOGLE_CLIENT_SECRET", "client-secret-test")
	t.Setenv("FRONTEND_URL", "http://localhost:3000")

	mockSrv := startMockGoogleEndpoints(t, priv, kid, func(r *http.Request) (int, map[string]interface{}) {
		idToken := signMockGoogleIDToken(t, priv, kid, map[string]interface{}{
			"iss":            "https://accounts.google.com",
			"aud":            clientID,
			"sub":            "google-sub-unverified",
			"email":          "unverified@example.com",
			"email_verified": false,
			"exp":            time.Now().UTC().Add(10 * time.Minute).Unix(),
		})
		return http.StatusOK, map[string]interface{}{"id_token": idToken}
	})
	defer mockSrv.Close()

	api := NewAPIHandler(nil, "test_admin_key")
	api.googleJWKSURL = mockSrv.URL + "/certs"
	api.googleTokenEndpoint = mockSrv.URL + "/token"

	startRec := httptest.NewRecorder()
	api.GoogleAuthStart(startRec, httptest.NewRequest("GET", "/api/v1/auth/google/start", nil))
	var stateCookie *http.Cookie
	for _, c := range startRec.Result().Cookies() {
		if c.Name == googleStateCookieName {
			stateCookie = c
		}
	}

	// 1. Mismatched CSRF state -> auth_error redirect
	badStateReq := httptest.NewRequest("GET", "/api/v1/auth/google/callback?code=abc&state=tampered_state", nil)
	badStateReq.AddCookie(stateCookie)
	badStateRec := httptest.NewRecorder()
	api.GoogleAuthCallback(badStateRec, badStateReq)
	if !strings.Contains(badStateRec.Header().Get("Location"), "auth_error=") {
		t.Fatalf("expected auth_error redirect on tampered state, got %s", badStateRec.Header().Get("Location"))
	}

	// 2. Unverified Google email -> auth_error redirect
	locURL, _ := url.Parse(startRec.Header().Get("Location"))
	validState := locURL.Query().Get("state")
	unverReq := httptest.NewRequest("GET", "/api/v1/auth/google/callback?code=abc&state="+url.QueryEscape(validState), nil)
	unverReq.AddCookie(stateCookie)
	unverRec := httptest.NewRecorder()
	api.GoogleAuthCallback(unverRec, unverReq)
	if !strings.Contains(unverRec.Header().Get("Location"), "auth_error=") {
		t.Fatalf("expected auth_error redirect for unverified email, got %s", unverRec.Header().Get("Location"))
	}
}

func TestGoogleDirectIDTokenLinkingSuspensionAndPasswordResetGuard(t *testing.T) {
	priv, _ := rsa.GenerateKey(rand.Reader, 2048)
	kid := "google-key-3"
	clientID := "client-id-direct"
	t.Setenv("GOOGLE_CLIENT_ID", clientID)

	mockSrv := startMockGoogleEndpoints(t, priv, kid, func(r *http.Request) (int, map[string]interface{}) {
		return http.StatusOK, map[string]interface{}{}
	})
	defer mockSrv.Close()

	api := NewAPIHandler(nil, "test_admin_key")
	api.googleJWKSURL = mockSrv.URL + "/certs"

	// 1. Existing local user signs in with Google -> links provider_subject to same user ID
	_, existingLocal := registerTestOperator(t, api, "shared_op", "shared@plant.com", "StrongPass1")
	tok1 := signMockGoogleIDToken(t, priv, kid, map[string]interface{}{
		"iss":            "accounts.google.com",
		"aud":            clientID,
		"sub":            "google-sub-shared",
		"email":          "shared@plant.com",
		"email_verified": true,
		"name":           "Shared Operator",
		"exp":            time.Now().UTC().Add(5 * time.Minute).Unix(),
	})

	rec1 := httptest.NewRecorder()
	api.GoogleIDTokenLogin(rec1, httptest.NewRequest("POST", "/api/v1/auth/google/token", strings.NewReader(`{"id_token":"`+tok1+`"}`)))
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200 linking existing local account, got %d: %s", rec1.Code, rec1.Body.String())
	}
	var res1 models.LoginResponse
	_ = json.Unmarshal(rec1.Body.Bytes(), &res1)
	if res1.User.ID != existingLocal.ID {
		t.Fatalf("expected linked user ID %s, got %s", existingLocal.ID, res1.User.ID)
	}

	// 2. Brand-new Google user created, cannot use mobile password reset (no mobile)
	tok2 := signMockGoogleIDToken(t, priv, kid, map[string]interface{}{
		"iss":            "https://accounts.google.com",
		"aud":            clientID,
		"sub":            "google-sub-brandnew",
		"email":          "brandnew@plant.com",
		"email_verified": true,
		"name":           "Brand New Google",
		"exp":            time.Now().UTC().Add(5 * time.Minute).Unix(),
	})
	rec2 := httptest.NewRecorder()
	api.GoogleIDTokenLogin(rec2, httptest.NewRequest("POST", "/api/v1/auth/google/token", strings.NewReader(`{"id_token":"`+tok2+`"}`)))
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 creating Google user, got %d: %s", rec2.Code, rec2.Body.String())
	}
	var res2 models.LoginResponse
	_ = json.Unmarshal(rec2.Body.Bytes(), &res2)

	resetRec := httptest.NewRecorder()
	api.RequestPasswordReset(resetRec, httptest.NewRequest("POST", "/api/v1/auth/password-reset/request", strings.NewReader(`{"identifier":"brandnew@plant.com"}`)))
	if resetRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 password reset guard for Google-only user without mobile, got %d", resetRec.Code)
	}

	recIdRec := httptest.NewRecorder()
	api.RequestUserIDRecovery(recIdRec, httptest.NewRequest("POST", "/api/v1/auth/user-id-recovery/request", strings.NewReader(`{"identifier":"brandnew@plant.com"}`)))
	if recIdRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 User ID recovery guard for Google-only user without mobile, got %d", recIdRec.Code)
	}

	// 3. Suspended user blocked from Google login
	api.mu.Lock()
	u := api.memUsers[res2.User.ID]
	u.Status = "suspended"
	api.memUsers[res2.User.ID] = u
	api.mu.Unlock()

	rec3 := httptest.NewRecorder()
	api.GoogleIDTokenLogin(rec3, httptest.NewRequest("POST", "/api/v1/auth/google/token", strings.NewReader(`{"id_token":"`+tok2+`"}`)))
	if rec3.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for suspended Google user, got %d", rec3.Code)
	}
}
