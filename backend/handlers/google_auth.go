package handlers

import (
	"crypto"
	"crypto/hmac"
	"crypto/rsa"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"iot-backend/backend/models"
)

const (
	googleStateCookieName = "iot_oauth_state"
	googleStateTTL        = 10 * time.Minute
	googleExchangeTTL     = 60 * time.Second
)

type googleExchangeEntry struct {
	UserID     string    `json:"user_id"`
	RememberMe bool      `json:"remember_me"`
	ExpiresAt  time.Time `json:"expires_at"`
}

type googleOAuthStatePayload struct {
	State        string `json:"state"`
	CodeVerifier string `json:"code_verifier"`
	RememberMe   bool   `json:"remember_me"`
	Exp          int64  `json:"exp"`
}

type googleIDTokenClaims struct {
	Iss           string `json:"iss"`
	Aud           string `json:"aud"`
	Sub           string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
	Picture       string `json:"picture,omitempty"`
	Exp           int64  `json:"exp"`
	Nbf           int64  `json:"nbf,omitempty"`
}

func (h *APIHandler) getGoogleOAuthConfig(r *http.Request) (clientID, clientSecret, redirectURL, frontendURL string) {
	clientID = strings.TrimSpace(os.Getenv("GOOGLE_CLIENT_ID"))
	clientSecret = strings.TrimSpace(os.Getenv("GOOGLE_CLIENT_SECRET"))
	redirectURL = strings.TrimSpace(os.Getenv("GOOGLE_REDIRECT_URL"))
	frontendURL = strings.TrimSpace(os.Getenv("FRONTEND_URL"))

	if redirectURL == "" && r != nil {
		scheme := "http"
		if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			scheme = "https"
		}
		if pub := strings.TrimSpace(os.Getenv("PUBLIC_SERVER_URL")); pub != "" {
			redirectURL = strings.TrimRight(pub, "/") + "/api/v1/auth/google/callback"
		} else if r.Host != "" {
			redirectURL = fmt.Sprintf("%s://%s/api/v1/auth/google/callback", scheme, r.Host)
		}
	}
	return clientID, clientSecret, redirectURL, frontendURL
}

func (h *APIHandler) googleFrontendRedirectBase(frontendURL string) string {
	if frontendURL == "" {
		return "/"
	}
	return strings.TrimRight(frontendURL, "/") + "/"
}

func (h *APIHandler) redirectGoogleAuthError(w http.ResponseWriter, r *http.Request, frontendURL, errMsg string) {
	base := h.googleFrontendRedirectBase(frontendURL)
	sep := "?"
	if strings.Contains(base, "?") {
		sep = "&"
	}
	http.Redirect(w, r, base+sep+"auth_error="+url.QueryEscape(errMsg), http.StatusFound)
}

func (h *APIHandler) signGoogleStateCookie(payload googleOAuthStatePayload) (string, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, []byte(h.JWTSecret))
	mac.Write([]byte("google-oauth-state:" + payloadB64))
	sigB64 := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payloadB64 + "." + sigB64, nil
}

func (h *APIHandler) verifyGoogleStateCookie(cookieVal string) (*googleOAuthStatePayload, error) {
	parts := strings.Split(strings.TrimSpace(cookieVal), ".")
	if len(parts) != 2 {
		return nil, fmt.Errorf("invalid oauth state cookie")
	}
	mac := hmac.New(sha256.New, []byte(h.JWTSecret))
	mac.Write([]byte("google-oauth-state:" + parts[0]))
	expected := mac.Sum(nil)
	actual, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !hmac.Equal(actual, expected) {
		return nil, fmt.Errorf("invalid oauth state signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, fmt.Errorf("invalid oauth state encoding")
	}
	var payload googleOAuthStatePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("invalid oauth state payload")
	}
	if time.Now().UTC().Unix() > payload.Exp {
		return nil, fmt.Errorf("oauth state expired")
	}
	return &payload, nil
}

func setGoogleStateCookie(w http.ResponseWriter, r *http.Request, val string) {
	isSecure := r.TLS != nil ||
		strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") ||
		strings.EqualFold(strings.TrimSpace(os.Getenv("COOKIE_SECURE")), "true")
	http.SetCookie(w, &http.Cookie{
		Name:     googleStateCookieName,
		Value:    val,
		Path:     "/api/v1/auth/google",
		HttpOnly: true,
		Secure:   isSecure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(googleStateTTL.Seconds()),
	})
}

func clearGoogleStateCookie(w http.ResponseWriter, r *http.Request) {
	isSecure := r.TLS != nil ||
		strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") ||
		strings.EqualFold(strings.TrimSpace(os.Getenv("COOKIE_SECURE")), "true")
	http.SetCookie(w, &http.Cookie{
		Name:     googleStateCookieName,
		Value:    "",
		Path:     "/api/v1/auth/google",
		HttpOnly: true,
		Secure:   isSecure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0).UTC(),
	})
}

// GetGoogleAuthConfig handles GET /api/v1/auth/google/config
func (h *APIHandler) GetGoogleAuthConfig(w http.ResponseWriter, r *http.Request) {
	clientID, clientSecret, _, _ := h.getGoogleOAuthConfig(r)
	enabled := clientID != "" && clientSecret != ""
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"enabled":              enabled,
		"client_id_configured": clientID != "",
		"auth_start_url":       "/api/v1/auth/google/start",
	})
}

// GoogleAuthStart handles GET /api/v1/auth/google/start
// Generates CSRF state + PKCE challenge, stores signed cookie, and redirects to Google OAuth consent.
func (h *APIHandler) GoogleAuthStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	clientID, clientSecret, redirectURL, frontendURL := h.getGoogleOAuthConfig(r)
	if clientID == "" || clientSecret == "" {
		if strings.Contains(r.Header.Get("Accept"), "application/json") {
			writeError(w, http.StatusServiceUnavailable, "Google OAuth is not configured on the server (set GOOGLE_CLIENT_ID and GOOGLE_CLIENT_SECRET)")
			return
		}
		h.redirectGoogleAuthError(w, r, frontendURL, "Google Sign-In is not configured on this server yet.")
		return
	}

	state := generateRandomHex(24)
	verifierRaw := generateRandomHex(32)
	codeVerifier := base64.RawURLEncoding.EncodeToString([]byte(verifierRaw))
	challengeSum := sha256.Sum256([]byte(codeVerifier))
	codeChallenge := base64.RawURLEncoding.EncodeToString(challengeSum[:])

	rememberMe := strings.EqualFold(r.URL.Query().Get("remember_me"), "true") || r.URL.Query().Get("remember_me") == "1"

	signedState, err := h.signGoogleStateCookie(googleOAuthStatePayload{
		State:        state,
		CodeVerifier: codeVerifier,
		RememberMe:   rememberMe,
		Exp:          time.Now().UTC().Add(googleStateTTL).Unix(),
	})
	if err != nil {
		h.redirectGoogleAuthError(w, r, frontendURL, "Failed initializing Google Sign-In state.")
		return
	}
	setGoogleStateCookie(w, r, signedState)

	q := url.Values{}
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURL)
	q.Set("response_type", "code")
	q.Set("scope", "openid email profile")
	q.Set("state", state)
	q.Set("code_challenge", codeChallenge)
	q.Set("code_challenge_method", "S256")
	q.Set("prompt", "select_account")

	authBase := h.googleAuthBaseURL
	if authBase == "" {
		authBase = "https://accounts.google.com/o/oauth2/v2/auth"
	}
	http.Redirect(w, r, authBase+"?"+q.Encode(), http.StatusFound)
}

func (h *APIHandler) fetchGoogleJWKS(forceRefresh bool) (map[string]*rsa.PublicKey, error) {
	now := time.Now().UTC()
	if !forceRefresh {
		h.mu.RLock()
		if len(h.googleJWKSCache) > 0 && now.Before(h.googleJWKSCacheExpiry) {
			cached := h.googleJWKSCache
			h.mu.RUnlock()
			return cached, nil
		}
		h.mu.RUnlock()
	}

	jwksURL := h.googleJWKSURL
	if jwksURL == "" {
		jwksURL = "https://www.googleapis.com/oauth2/v3/certs"
	}

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get(jwksURL)
	if err != nil {
		return nil, fmt.Errorf("failed fetching Google JWKS: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Google JWKS returned HTTP %d", resp.StatusCode)
	}

	var jwks struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			Alg string `json:"alg"`
			Use string `json:"use"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&jwks); err != nil {
		return nil, fmt.Errorf("failed decoding Google JWKS: %w", err)
	}

	parsed := make(map[string]*rsa.PublicKey)
	for _, k := range jwks.Keys {
		if k.Kty != "RSA" || k.Kid == "" || k.N == "" || k.E == "" {
			continue
		}
		nBytes, errN := base64.RawURLEncoding.DecodeString(k.N)
		eBytes, errE := base64.RawURLEncoding.DecodeString(k.E)
		if errN != nil || errE != nil {
			continue
		}
		eInt := 0
		for _, b := range eBytes {
			eInt = eInt<<8 + int(b)
		}
		if eInt <= 0 {
			continue
		}
		parsed[k.Kid] = &rsa.PublicKey{
			N: new(big.Int).SetBytes(nBytes),
			E: eInt,
		}
	}
	if len(parsed) == 0 {
		return nil, fmt.Errorf("no valid RSA keys found in Google JWKS")
	}

	h.mu.Lock()
	h.googleJWKSCache = parsed
	h.googleJWKSCacheExpiry = now.Add(1 * time.Hour)
	h.mu.Unlock()

	return parsed, nil
}

func (h *APIHandler) verifyGoogleIDToken(rawJWT, expectedClientID string) (*googleIDTokenClaims, error) {
	parts := strings.Split(strings.TrimSpace(rawJWT), ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("invalid Google ID token format")
	}

	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, fmt.Errorf("invalid Google ID token header")
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(headerBytes, &header); err != nil || header.Alg != "RS256" || header.Kid == "" {
		return nil, fmt.Errorf("unsupported Google ID token algorithm or missing key id")
	}

	keys, err := h.fetchGoogleJWKS(false)
	if err != nil {
		return nil, err
	}
	pubKey, ok := keys[header.Kid]
	if !ok {
		keys, err = h.fetchGoogleJWKS(true)
		if err != nil {
			return nil, err
		}
		pubKey, ok = keys[header.Kid]
		if !ok {
			return nil, fmt.Errorf("Google signing key %q not found", header.Kid)
		}
	}

	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, fmt.Errorf("invalid Google ID token signature encoding")
	}
	signedDigest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pubKey, crypto.SHA256, signedDigest[:], sigBytes); err != nil {
		return nil, fmt.Errorf("Google ID token signature verification failed")
	}

	claimsBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("invalid Google ID token claims encoding")
	}
	var claims googleIDTokenClaims
	if err := json.Unmarshal(claimsBytes, &claims); err != nil {
		return nil, fmt.Errorf("invalid Google ID token claims JSON")
	}

	nowUnix := time.Now().UTC().Unix()
	if claims.Iss != "https://accounts.google.com" && claims.Iss != "accounts.google.com" {
		return nil, fmt.Errorf("invalid Google ID token issuer")
	}
	if expectedClientID == "" || claims.Aud != expectedClientID {
		return nil, fmt.Errorf("Google ID token audience mismatch")
	}
	if nowUnix > claims.Exp+60 {
		return nil, fmt.Errorf("Google ID token expired")
	}
	if claims.Nbf > 0 && nowUnix < claims.Nbf-60 {
		return nil, fmt.Errorf("Google ID token not active yet")
	}
	if claims.Sub == "" || strings.TrimSpace(claims.Email) == "" {
		return nil, fmt.Errorf("Google ID token missing subject or email")
	}
	if !claims.EmailVerified {
		return nil, fmt.Errorf("Google account email address is not verified")
	}

	claims.Email = strings.ToLower(strings.TrimSpace(claims.Email))
	claims.Name = strings.TrimSpace(claims.Name)
	if claims.Name == "" {
		claims.Name = strings.Split(claims.Email, "@")[0]
	}
	return &claims, nil
}

func (h *APIHandler) findUserByGoogleSubjectOrEmail(sub, email string) *models.User {
	if h.isDBReady() {
		var u models.User
		var mvAt, lockedUntil, lastLogin sql.NullTime
		err := h.DB.QueryRow(`
			SELECT id, username, name, email, mobile,
			       COALESCE(mobile_verified, FALSE), mobile_verified_at,
			       COALESCE(auth_provider, 'local'), COALESCE(provider_subject, ''),
			       password_hash, COALESCE(role, 'user'), COALESCE(status, 'active'),
			       COALESCE(token_version, 1), COALESCE(failed_login_attempts, 0),
			       locked_until, last_login_at, created_at, updated_at
			FROM users
			WHERE (provider_subject = $1 AND $1 != '') OR LOWER(email) = LOWER($2)
			ORDER BY CASE WHEN provider_subject = $1 THEN 0 ELSE 1 END
			LIMIT 1;
		`, sub, email).Scan(
			&u.ID, &u.Username, &u.Name, &u.Email, &u.Mobile,
			&u.MobileVerified, &mvAt, &u.AuthProvider, &u.ProviderSubject,
			&u.PasswordHash, &u.Role, &u.Status, &u.TokenVersion, &u.FailedAttempts,
			&lockedUntil, &lastLogin, &u.CreatedAt, &u.UpdatedAt,
		)
		if err == nil {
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
			return &u
		}
	}

	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, u := range h.memUsers {
		if u.ProviderSubject != "" && u.ProviderSubject == sub {
			uCopy := u
			return &uCopy
		}
	}
	for _, u := range h.memUsers {
		if strings.EqualFold(u.Email, email) {
			uCopy := u
			return &uCopy
		}
	}
	return nil
}

func (h *APIHandler) generateUniqueGoogleUsername(email string) string {
	localPart := strings.ToLower(strings.Split(email, "@")[0])
	var b strings.Builder
	for _, r := range localPart {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else if r == '.' {
			b.WriteRune('_')
		}
	}
	base := strings.Trim(b.String(), "_-")
	if len(base) < 3 {
		base = "guser_" + base
	}
	if len(base) > 22 {
		base = base[:22]
	}

	candidate := base
	for i := 0; i < 10; i++ {
		if h.findUserByLoginID(candidate) == nil {
			return candidate
		}
		candidate = base + "_" + generateRandomHex(2)
	}
	return "g_" + generateRandomHex(6)
}

func (h *APIHandler) provisionOrLinkGoogleUser(claims *googleIDTokenClaims, r *http.Request) (*models.User, error) {
	now := time.Now().UTC()
	existing := h.findUserByGoogleSubjectOrEmail(claims.Sub, claims.Email)
	if existing != nil {
		if strings.EqualFold(existing.Status, "suspended") {
			h.recordAuthAuditEvent(existing.ID, existing.Username, "google_login_blocked_suspended", r, nil)
			return nil, fmt.Errorf("this account has been suspended by an administrator")
		}
		if existing.ProviderSubject != "" && existing.ProviderSubject != claims.Sub {
			return nil, fmt.Errorf("email is already linked to a different external identity")
		}

		// Link provider_subject if this email belonged to a local account
		h.mu.Lock()
		if u, ok := h.memUsers[existing.ID]; ok {
			if u.ProviderSubject == "" {
				u.ProviderSubject = claims.Sub
			}
			u.LastLoginAt = &now
			u.UpdatedAt = now
			h.memUsers[existing.ID] = u
			existing = &u
		}
		h.mu.Unlock()

		if h.isDBReady() {
			_, _ = h.DB.Exec(`
				UPDATE users
				SET provider_subject = COALESCE(NULLIF(provider_subject, ''), $1),
				    last_login_at = $2, updated_at = $2
				WHERE id = $3
			`, claims.Sub, now, existing.ID)
		}
		return existing, nil
	}

	// Create new Google-backed user
	userID := "usr-" + generateRandomHex(8)
	username := h.generateUniqueGoogleUsername(claims.Email)
	newUser := models.User{
		ID:              userID,
		Username:        username,
		Name:            claims.Name,
		Email:           claims.Email,
		Mobile:          "",
		MobileVerified:  false,
		AuthProvider:    "google",
		ProviderSubject: claims.Sub,
		PasswordHash:    "!google-oauth-only",
		Role:            "user",
		Status:          "active",
		TokenVersion:    1,
		LastLoginAt:     &now,
		CreatedAt:       now,
		UpdatedAt:       now,
	}

	h.mu.Lock()
	h.memUsers[userID] = newUser
	h.mu.Unlock()

	if h.isDBReady() {
		_, err := h.DB.Exec(`
			INSERT INTO users (
				id, username, name, email, mobile, mobile_verified,
				auth_provider, provider_subject, password_hash, role, status, token_version, last_login_at, created_at, updated_at
			) VALUES ($1, $2, $3, $4, '', FALSE, 'google', $5, $6, 'user', 'active', 1, $7, $8, $9)
		`, newUser.ID, newUser.Username, newUser.Name, newUser.Email, newUser.ProviderSubject,
			newUser.PasswordHash, now, now, now)
		if err != nil {
			h.mu.Lock()
			delete(h.memUsers, userID)
			h.mu.Unlock()
			return nil, fmt.Errorf("failed creating Google account in database: %w", err)
		}
	}

	h.recordAuthAuditEvent(newUser.ID, newUser.Username, "google_user_registered", r, map[string]interface{}{
		"email": newUser.Email,
	})
	return &newUser, nil
}

// GoogleAuthCallback handles GET /api/v1/auth/google/callback
func (h *APIHandler) GoogleAuthCallback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	clientID, clientSecret, redirectURL, frontendURL := h.getGoogleOAuthConfig(r)
	defer clearGoogleStateCookie(w, r)

	if errParam := strings.TrimSpace(r.URL.Query().Get("error")); errParam != "" {
		h.redirectGoogleAuthError(w, r, frontendURL, "Google Sign-In was cancelled or denied ("+errParam+").")
		return
	}

	code := strings.TrimSpace(r.URL.Query().Get("code"))
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	if code == "" || state == "" {
		h.redirectGoogleAuthError(w, r, frontendURL, "Missing authorization code or state from Google.")
		return
	}

	stateCookie, err := r.Cookie(googleStateCookieName)
	if err != nil {
		h.redirectGoogleAuthError(w, r, frontendURL, "Missing OAuth session state cookie. Please try signing in again.")
		return
	}
	statePayload, err := h.verifyGoogleStateCookie(stateCookie.Value)
	if err != nil || !hmac.Equal([]byte(statePayload.State), []byte(state)) {
		h.redirectGoogleAuthError(w, r, frontendURL, "Invalid or expired Google OAuth state. Please try again.")
		return
	}

	if clientID == "" || clientSecret == "" {
		h.redirectGoogleAuthError(w, r, frontendURL, "Google OAuth is not configured on the server.")
		return
	}

	// Exchange authorization code + PKCE code_verifier for Google OIDC tokens
	tokenURL := h.googleTokenEndpoint
	if tokenURL == "" {
		tokenURL = "https://oauth2.googleapis.com/token"
	}
	form := url.Values{}
	form.Set("code", code)
	form.Set("client_id", clientID)
	form.Set("client_secret", clientSecret)
	form.Set("redirect_uri", redirectURL)
	form.Set("grant_type", "authorization_code")
	form.Set("code_verifier", statePayload.CodeVerifier)

	httpClient := &http.Client{Timeout: 10 * time.Second}
	tokenResp, err := httpClient.PostForm(tokenURL, form)
	if err != nil {
		log.Printf("[GOOGLE OAUTH] Token exchange network error: %v", err)
		h.redirectGoogleAuthError(w, r, frontendURL, "Could not reach Google authentication servers.")
		return
	}
	defer tokenResp.Body.Close()

	if tokenResp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(io.LimitReader(tokenResp.Body, 512))
		log.Printf("[GOOGLE OAUTH] Token exchange rejected (HTTP %d): %s", tokenResp.StatusCode, strings.TrimSpace(string(bodyBytes)))
		h.redirectGoogleAuthError(w, r, frontendURL, "Google token exchange failed. Check client credentials and redirect URI.")
		return
	}

	var tokenPayload struct {
		IDToken string `json:"id_token"`
	}
	if err := json.NewDecoder(io.LimitReader(tokenResp.Body, 1<<20)).Decode(&tokenPayload); err != nil || tokenPayload.IDToken == "" {
		h.redirectGoogleAuthError(w, r, frontendURL, "Google did not return a valid OIDC ID token.")
		return
	}

	claims, err := h.verifyGoogleIDToken(tokenPayload.IDToken, clientID)
	if err != nil {
		log.Printf("[GOOGLE OAUTH] ID token verification failed: %v", err)
		h.redirectGoogleAuthError(w, r, frontendURL, "Google identity verification failed: "+err.Error())
		return
	}

	user, err := h.provisionOrLinkGoogleUser(claims, r)
	if err != nil {
		h.redirectGoogleAuthError(w, r, frontendURL, err.Error())
		return
	}

	// Store single-use 60s exchange code so JWT never appears in browser URL
	exchangeCode := "gcode_" + generateRandomHex(24)
	entry := googleExchangeEntry{
		UserID:     user.ID,
		RememberMe: statePayload.RememberMe,
		ExpiresAt:  time.Now().UTC().Add(googleExchangeTTL),
	}

	if h.redisCache != nil {
		if raw, err := json.Marshal(entry); err == nil {
			_ = h.redisCache.SetSecurityKey("google_code:"+exchangeCode, string(raw), googleExchangeTTL)
		}
	}
	h.mu.Lock()
	if h.memGoogleCodes == nil {
		h.memGoogleCodes = make(map[string]*googleExchangeEntry)
	}
	h.memGoogleCodes[exchangeCode] = &entry
	h.mu.Unlock()

	base := h.googleFrontendRedirectBase(frontendURL)
	sep := "?"
	if strings.Contains(base, "?") {
		sep = "&"
	}
	http.Redirect(w, r, base+sep+"google_code="+url.QueryEscape(exchangeCode), http.StatusFound)
}

func (h *APIHandler) consumeGoogleExchangeCode(code string) *googleExchangeEntry {
	if code == "" {
		return nil
	}
	if h.redisCache != nil {
		if raw, ok := h.redisCache.ConsumeSecurityKey("google_code:" + code); ok {
			var entry googleExchangeEntry
			if err := json.Unmarshal([]byte(raw), &entry); err == nil {
				h.mu.Lock()
				delete(h.memGoogleCodes, code)
				h.mu.Unlock()
				if time.Now().UTC().Before(entry.ExpiresAt) {
					return &entry
				}
				return nil
			}
		}
	}

	h.mu.Lock()
	entry, ok := h.memGoogleCodes[code]
	if ok {
		delete(h.memGoogleCodes, code)
	}
	h.mu.Unlock()
	if ok && time.Now().UTC().Before(entry.ExpiresAt) {
		return entry
	}
	return nil
}

// GoogleAuthExchange handles POST /api/v1/auth/google/exchange
func (h *APIHandler) GoogleAuthExchange(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	clientIP := h.resolveClientIP(r)
	if !h.checkAuthRateLimit("google_exchange_ip", clientIP, 20, 1*time.Minute, h.loginLimiter) {
		writeError(w, http.StatusTooManyRequests, "Too many authentication attempts. Please wait a minute.")
		return
	}

	var req models.GoogleExchangeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request payload")
		return
	}
	code := strings.TrimSpace(req.Code)
	if code == "" {
		writeError(w, http.StatusBadRequest, "Google exchange code is required")
		return
	}

	entry := h.consumeGoogleExchangeCode(code)
	if entry == nil {
		writeError(w, http.StatusUnauthorized, "Google sign-in code is invalid or expired. Please try again.")
		return
	}

	user := h.findUserByIDOrUsername(entry.UserID, "")
	if user == nil || strings.EqualFold(user.Status, "suspended") {
		writeError(w, http.StatusForbidden, "Account unavailable or suspended")
		return
	}

	tenantID := h.resolvePrimaryTenant(user.ID)
	loginResp, err := h.createSessionAndIssueTokens(w, r, *user, tenantID, entry.RememberMe, "")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to establish authenticated session")
		return
	}

	h.recordAuthAuditEvent(user.ID, user.Username, "google_login_success", r, map[string]interface{}{
		"session_id":  loginResp.SessionID,
		"remember_me": entry.RememberMe,
	})
	writeJSON(w, http.StatusOK, loginResp)
}

// GoogleIDTokenLogin handles POST /api/v1/auth/google/token
// Allows clients (e.g. mobile or GIS One-Tap) to exchange a verified Google OIDC id_token for a platform session.
func (h *APIHandler) GoogleIDTokenLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	clientIP := h.resolveClientIP(r)
	if !h.checkAuthRateLimit("google_token_ip", clientIP, 20, 1*time.Minute, h.loginLimiter) {
		writeError(w, http.StatusTooManyRequests, "Too many Google authentication attempts. Please wait a minute.")
		return
	}

	clientID, _, _, _ := h.getGoogleOAuthConfig(r)
	if clientID == "" {
		writeError(w, http.StatusServiceUnavailable, "Google OAuth is not configured on the server (set GOOGLE_CLIENT_ID)")
		return
	}

	var req models.GoogleTokenLoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request payload")
		return
	}
	if strings.TrimSpace(req.IDToken) == "" {
		writeError(w, http.StatusBadRequest, "Google id_token is required")
		return
	}

	claims, err := h.verifyGoogleIDToken(req.IDToken, clientID)
	if err != nil {
		h.recordAuthAuditEvent("", "", "google_login_failed", r, map[string]interface{}{"reason": err.Error()})
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}

	user, err := h.provisionOrLinkGoogleUser(claims, r)
	if err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}

	tenantID := h.resolvePrimaryTenant(user.ID)
	loginResp, err := h.createSessionAndIssueTokens(w, r, *user, tenantID, req.RememberMe, "")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to establish authenticated session")
		return
	}

	h.recordAuthAuditEvent(user.ID, user.Username, "google_login_success", r, map[string]interface{}{
		"session_id": loginResp.SessionID,
		"flow":       "id_token",
	})
	writeJSON(w, http.StatusOK, loginResp)
}
