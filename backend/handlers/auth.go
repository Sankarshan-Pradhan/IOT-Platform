package handlers

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"iot-backend/backend/models"

	"golang.org/x/crypto/bcrypt"
)

const (
	refreshCookieName       = "iot_refresh_token"
	otpExpiryDuration       = 5 * time.Minute
	otpResendCooldown       = 30 * time.Second
	otpMaxAttempts          = 5
	otpMaxResends           = 5
	maxFailedLoginAttempts  = 5
	accountLockoutDuration  = 15 * time.Minute
	sseTicketTTL            = 60 * time.Second
	sessionTTLStandard      = 24 * time.Hour
	sessionTTLRememberMe    = 30 * 24 * time.Hour
)

var usernameRegex = regexp.MustCompile(`^[a-z0-9_-]{3,32}$`)

type regOTPEntry struct {
	ChallengeID       string
	Mobile            string
	Username          string
	Email             string
	Name              string
	PasswordHash      string
	OTPHash           string
	Attempts          int
	MaxAttempts       int
	ResendCount       int
	ResendAvailableAt time.Time
	ExpiresAt         time.Time
	VerifiedAt        *time.Time
	CreatedAt         time.Time
}

type sseTicketEntry struct {
	Claims    models.JWTClaims
	ExpiresAt time.Time
}

type passwordResetOTPEntry struct {
	ChallengeID       string
	UserID            string
	Username          string
	Mobile            string
	OTPHash           string
	Attempts          int
	MaxAttempts       int
	ResendCount       int
	ResendAvailableAt time.Time
	ExpiresAt         time.Time
	UsedAt            *time.Time
	CreatedAt         time.Time
}

// normalizeMobile strips whitespace, dashes, dots, and parentheses and validates 8-15 digits.
func normalizeMobile(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}

	hasPlus := strings.HasPrefix(trimmed, "+")
	var digits strings.Builder
	for i, r := range trimmed {
		if r >= '0' && r <= '9' {
			digits.WriteRune(r)
		} else if r == ' ' || r == '-' || r == '(' || r == ')' || r == '.' {
			continue
		} else if i == 0 && r == '+' {
			continue
		} else {
			return "", false
		}
	}

	d := digits.String()
	if len(d) < 8 || len(d) > 15 {
		return "", false
	}
	if hasPlus {
		return "+" + d, true
	}
	return d, true
}

func maskMobile(mobile string) string {
	n := len(mobile)
	if n <= 4 {
		return "****"
	}
	prefix := ""
	start := 0
	if strings.HasPrefix(mobile, "+") && n > 6 {
		prefix = mobile[:3]
		start = 3
	} else if n > 6 {
		prefix = mobile[:2]
		start = 2
	}
	stars := n - 4 - start
	if stars < 3 {
		stars = 3
	}
	return prefix + strings.Repeat("*", stars) + mobile[n-4:]
}

func maskEmail(email string) string {
	parts := strings.Split(strings.TrimSpace(email), "@")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	runes := []rune(parts[0])
	prefixLen := 2
	if len(runes) <= 2 {
		prefixLen = 1
	}
	return string(runes[:prefixLen]) + "***@" + parts[1]
}

func validatePasswordStrength(password string) error {
	if len(password) < 8 {
		return fmt.Errorf("password must be at least 8 characters")
	}
	if len(password) > 128 {
		return fmt.Errorf("password must not exceed 128 characters")
	}
	var hasLetter, hasDigit bool
	for _, r := range password {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			hasLetter = true
		case r >= '0' && r <= '9':
			hasDigit = true
		}
	}
	if !hasLetter || !hasDigit {
		return fmt.Errorf("password must contain at least one letter and one number")
	}
	return nil
}

func generateRandomHex(numBytes int) string {
	b := make([]byte, numBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func generateNumericOTP(digits int) (string, error) {
	if digits <= 0 {
		digits = 6
	}
	max := uint32(1)
	for i := 0; i < digits; i++ {
		max *= 10
	}
	var buf [4]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	num := binary.BigEndian.Uint32(buf[:]) % max
	return fmt.Sprintf("%0*d", digits, num), nil
}

func (h *APIHandler) hashOTP(challengeID, otp string) string {
	return h.hashScopedOTP("reg-otp", challengeID, otp)
}

func (h *APIHandler) hashScopedOTP(scope, challengeID, otp string) string {
	mac := hmac.New(sha256.New, []byte(h.JWTSecret))
	mac.Write([]byte(scope + ":" + challengeID + ":" + strings.TrimSpace(otp)))
	return hex.EncodeToString(mac.Sum(nil))
}

func hashOpaqueToken(raw string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(raw)))
	return hex.EncodeToString(sum[:])
}

func (h *APIHandler) sendSMSOTP(mobile, otp string, ttl time.Duration) (string, error) {
	msgBody := fmt.Sprintf("Your IoT Platform verification code is %s. Valid for %d minutes. Do not share this code.", otp, int(ttl.Minutes()))

	// 1. Twilio Programmable Messaging
	twilioSID := strings.TrimSpace(os.Getenv("TWILIO_ACCOUNT_SID"))
	twilioToken := strings.TrimSpace(os.Getenv("TWILIO_AUTH_TOKEN"))
	twilioFrom := strings.TrimSpace(os.Getenv("TWILIO_FROM_NUMBER"))
	if twilioSID != "" && twilioToken != "" && twilioFrom != "" {
		endpoint := fmt.Sprintf("https://api.twilio.com/2010-04-01/Accounts/%s/Messages.json", url.PathEscape(twilioSID))
		form := url.Values{}
		form.Set("To", mobile)
		form.Set("From", twilioFrom)
		form.Set("Body", msgBody)

		req, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(form.Encode()))
		if err != nil {
			return "", fmt.Errorf("failed building Twilio SMS request: %w", err)
		}
		req.SetBasicAuth(twilioSID, twilioToken)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		client := &http.Client{Timeout: 10 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			return "", fmt.Errorf("failed sending Twilio SMS: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			return "", fmt.Errorf("twilio SMS rejected (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
		}
		return "twilio", nil
	}

	// 2. Generic SMS Webhook
	webhookURL := strings.TrimSpace(os.Getenv("SMS_WEBHOOK_URL"))
	if webhookURL != "" {
		payload, _ := json.Marshal(map[string]interface{}{
			"to":             mobile,
			"code":           otp,
			"message":        msgBody,
			"expires_in_sec": int(ttl.Seconds()),
		})
		req, err := http.NewRequest(http.MethodPost, webhookURL, bytes.NewReader(payload))
		if err != nil {
			return "", fmt.Errorf("failed building SMS webhook request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		if webhookToken := strings.TrimSpace(os.Getenv("SMS_WEBHOOK_TOKEN")); webhookToken != "" {
			req.Header.Set("Authorization", "Bearer "+webhookToken)
		}
		client := &http.Client{Timeout: 10 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			return "", fmt.Errorf("failed invoking SMS webhook: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			return "", fmt.Errorf("SMS webhook rejected (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
		}
		return "webhook", nil
	}

	// 3. Development console fallback (never permitted unconfigured in production)
	if strings.EqualFold(strings.TrimSpace(os.Getenv("APP_ENV")), "production") {
		return "", fmt.Errorf("SMS OTP provider is not configured for production (configure Twilio or SMS_WEBHOOK_URL)")
	}

	log.Printf("[SMS OTP DEV] Mobile=%s Code=%s ExpiresIn=%s", maskMobile(mobile), otp, ttl)
	return "dev_console", nil
}

func (h *APIHandler) shouldExposeDevOTP(deliveryMode string) bool {
	if deliveryMode != "dev_console" {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("APP_ENV")), "production") {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("EXPOSE_DEV_OTP")), "false") {
		return false
	}
	return true
}

func (h *APIHandler) getAccessTokenTTL() time.Duration {
	if h.accessTokenTTL > 0 {
		return h.accessTokenTTL
	}
	return 15 * time.Minute
}

func (h *APIHandler) checkAuthRateLimit(bucket, key string, limit int, window time.Duration, fallback *ipRateLimiter) bool {
	if h.redisCache != nil {
		allowed, _, _ := h.redisCache.CheckRateLimit(bucket+":"+key, limit, window)
		return allowed
	}
	if fallback != nil {
		return fallback.allow(bucket + ":" + key)
	}
	return true
}

func (h *APIHandler) isJTIRevoked(jti string) bool {
	if jti == "" {
		return false
	}
	if h.redisCache != nil {
		if _, exists := h.redisCache.GetSecurityKey("revoked_jti:" + jti); exists {
			return true
		}
	}
	h.mu.RLock()
	exp, exists := h.memRevokedJTIs[jti]
	h.mu.RUnlock()
	if exists {
		if time.Now().UTC().Before(exp) {
			return true
		}
		h.mu.Lock()
		delete(h.memRevokedJTIs, jti)
		h.mu.Unlock()
	}
	return false
}

func (h *APIHandler) revokeJTI(jti string, expUnix int64) {
	if jti == "" {
		return
	}
	exp := time.Unix(expUnix, 0).UTC()
	ttl := time.Until(exp)
	if ttl <= 0 {
		return
	}
	h.mu.Lock()
	if h.memRevokedJTIs == nil {
		h.memRevokedJTIs = make(map[string]time.Time)
	}
	h.memRevokedJTIs[jti] = exp
	h.mu.Unlock()

	if h.redisCache != nil {
		_ = h.redisCache.SetSecurityKey("revoked_jti:"+jti, "1", ttl)
	}
}

func (h *APIHandler) revokeSessionID(sid string, ttl time.Duration) {
	if sid == "" {
		return
	}
	if ttl <= 0 {
		ttl = h.getAccessTokenTTL()
	}
	if h.redisCache != nil {
		_ = h.redisCache.SetSecurityKey("revoked_sid:"+sid, "1", ttl)
	}
}

func (h *APIHandler) isSessionIDRevoked(sid string) bool {
	if sid == "" {
		return false
	}
	if h.redisCache != nil {
		if _, exists := h.redisCache.GetSecurityKey("revoked_sid:" + sid); exists {
			return true
		}
	}
	h.mu.RLock()
	sess, ok := h.memSessions[sid]
	h.mu.RUnlock()
	if ok && sess != nil && sess.RevokedAt != nil {
		return true
	}
	if h.isDBReady() {
		var revokedAt sql.NullTime
		err := h.DB.QueryRow("SELECT revoked_at FROM user_sessions WHERE id = $1 LIMIT 1", sid).Scan(&revokedAt)
		if err == nil && revokedAt.Valid {
			return true
		}
	}
	return false
}

func (h *APIHandler) isCallerSessionActive(claims *models.JWTClaims) bool {
	if claims == nil {
		return false
	}
	if claims.SID != "" && h.isSessionIDRevoked(claims.SID) {
		return false
	}
	user := h.findUserByIDOrUsername(claims.UserID, claims.Username)
	if user != nil {
		if strings.EqualFold(user.Status, "suspended") {
			return false
		}
		// Only enforce token_version when stamped on the token (ver >= 1)
		if claims.TokenVersion > 0 && user.TokenVersion > 0 && claims.TokenVersion < user.TokenVersion {
			return false
		}
	}
	return true
}

func (h *APIHandler) findUserByIDOrUsername(userID, username string) *models.User {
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
			WHERE ($1 != '' AND id = $1) OR ($2 != '' AND LOWER(username) = LOWER($2))
			LIMIT 1;
		`, userID, username).Scan(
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
		if (userID != "" && u.ID == userID) || (username != "" && strings.EqualFold(u.Username, username)) {
			uCopy := u
			if uCopy.Status == "" {
				uCopy.Status = "active"
			}
			if uCopy.AuthProvider == "" {
				uCopy.AuthProvider = "local"
			}
			if uCopy.TokenVersion == 0 {
				uCopy.TokenVersion = 1
			}
			return &uCopy
		}
	}
	return nil
}

func (h *APIHandler) findUserByLoginID(loginID string) *models.User {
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
			WHERE LOWER(username) = LOWER($1) OR LOWER(email) = LOWER($1)
			LIMIT 1;
		`, loginID).Scan(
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
		if strings.EqualFold(u.Username, loginID) || strings.EqualFold(u.Email, loginID) {
			uCopy := u
			if uCopy.Status == "" {
				uCopy.Status = "active"
			}
			if uCopy.AuthProvider == "" {
				uCopy.AuthProvider = "local"
			}
			if uCopy.TokenVersion == 0 {
				uCopy.TokenVersion = 1
			}
			return &uCopy
		}
	}
	return nil
}

func (h *APIHandler) checkUserConflict(username, email, normalizedMobile string) string {
	if h.isDBReady() {
		var count int
		_ = h.DB.QueryRow(`
			SELECT COUNT(*) FROM users
			WHERE LOWER(username) = LOWER($1) OR LOWER(email) = LOWER($2) OR mobile = $3
		`, username, email, normalizedMobile).Scan(&count)
		if count > 0 {
			var uMatch, eMatch, mMatch int
			_ = h.DB.QueryRow("SELECT COUNT(*) FROM users WHERE LOWER(username) = LOWER($1)", username).Scan(&uMatch)
			if uMatch > 0 {
				return "Username is already registered"
			}
			_ = h.DB.QueryRow("SELECT COUNT(*) FROM users WHERE LOWER(email) = LOWER($1)", email).Scan(&eMatch)
			if eMatch > 0 {
				return "Email address is already registered"
			}
			_ = h.DB.QueryRow("SELECT COUNT(*) FROM users WHERE mobile = $1", normalizedMobile).Scan(&mMatch)
			if mMatch > 0 {
				return "Mobile number is already registered"
			}
			return "Account details already registered"
		}
	}

	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, u := range h.memUsers {
		if strings.EqualFold(u.Username, username) {
			return "Username is already registered"
		}
		if strings.EqualFold(u.Email, email) {
			return "Email address is already registered"
		}
		existingNorm, ok := normalizeMobile(u.Mobile)
		if ok && existingNorm == normalizedMobile {
			return "Mobile number is already registered"
		}
		if u.Mobile == normalizedMobile {
			return "Mobile number is already registered"
		}
	}
	return ""
}

func (h *APIHandler) resolvePrimaryTenant(userID string) string {
	tenantID := "a0000000-0000-0000-0000-000000000001"
	if h.isDBReady() {
		var tid string
		err := h.DB.QueryRow("SELECT id::text FROM tenants WHERE owner_id = $1 ORDER BY created_at ASC LIMIT 1;", userID).Scan(&tid)
		if err == nil && tid != "" {
			return tid
		}
		return ""
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, t := range h.memTenants {
		if t.OwnerID == userID {
			return t.ID
		}
	}
	if userID == "usr-admin-system-001" {
		return tenantID
	}
	return ""
}

func refreshCookieAttrs(r *http.Request) (bool, http.SameSite) {
	if r == nil {
		return false, http.SameSiteLaxMode
	}
	isSecure := r.TLS != nil ||
		strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") ||
		strings.EqualFold(strings.TrimSpace(os.Getenv("COOKIE_SECURE")), "true")
	sameSite := http.SameSiteLaxMode
	if isSecure {
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
			if u, err := url.Parse(origin); err == nil && u.Host != "" && !strings.EqualFold(u.Host, r.Host) {
				sameSite = http.SameSiteNoneMode
			}
		}
	}
	return isSecure, sameSite
}

func setRefreshCookie(w http.ResponseWriter, r *http.Request, rawToken string, rememberMe bool, expiresAt time.Time) {
	isSecure, sameSite := refreshCookieAttrs(r)

	cookie := &http.Cookie{
		Name:     refreshCookieName,
		Value:    rawToken,
		Path:     "/api/v1/auth",
		HttpOnly: true,
		Secure:   isSecure,
		SameSite: sameSite,
	}
	if rememberMe {
		cookie.Expires = expiresAt
		cookie.MaxAge = int(time.Until(expiresAt).Seconds())
	}
	http.SetCookie(w, cookie)
}

func clearRefreshCookie(w http.ResponseWriter, r *http.Request) {
	isSecure, sameSite := refreshCookieAttrs(r)

	http.SetCookie(w, &http.Cookie{
		Name:     refreshCookieName,
		Value:    "",
		Path:     "/api/v1/auth",
		HttpOnly: true,
		Secure:   isSecure,
		SameSite: sameSite,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0).UTC(),
	})
}

func (h *APIHandler) recordAuthAuditEvent(userID, username, eventType string, r *http.Request, details map[string]interface{}) {
	now := time.Now().UTC()
	id := "auth_" + generateRandomHex(8)
	clientIP := ""
	userAgent := ""
	if r != nil {
		clientIP = h.resolveClientIP(r)
		userAgent = strings.TrimSpace(r.UserAgent())
		if len(userAgent) > 256 {
			userAgent = userAgent[:256]
		}
	}
	detailsJSON, err := json.Marshal(details)
	if err != nil || len(detailsJSON) == 0 {
		detailsJSON = []byte("{}")
	}

	ev := models.AuthAuditEvent{
		ID:        id,
		UserID:    userID,
		Username:  username,
		EventType: eventType,
		ClientIP:  clientIP,
		UserAgent: userAgent,
		Details:   detailsJSON,
		CreatedAt: now,
	}

	h.mu.Lock()
	h.memAuthAudit = append([]models.AuthAuditEvent{ev}, h.memAuthAudit...)
	if len(h.memAuthAudit) > 500 {
		h.memAuthAudit = h.memAuthAudit[:500]
	}
	h.mu.Unlock()

	if h.isDBReady() {
		_, _ = h.DB.Exec(`
			INSERT INTO auth_audit_logs (id, user_id, username, event_type, client_ip, user_agent, details, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8)
		`, ev.ID, ev.UserID, ev.Username, ev.EventType, ev.ClientIP, ev.UserAgent, string(ev.Details), ev.CreatedAt)
	}
}

func (h *APIHandler) createSessionAndIssueTokens(
	w http.ResponseWriter,
	r *http.Request,
	user models.User,
	tenantID string,
	rememberMe bool,
	familyID string,
) (models.LoginResponse, error) {
	now := time.Now().UTC()
	if familyID == "" {
		familyID = "fam_" + generateRandomHex(12)
	}
	sessionID := "ses_" + generateRandomHex(12)
	rawRefresh := "rft_" + generateRandomHex(32)
	refreshHash := hashOpaqueToken(rawRefresh)

	sessionTTL := sessionTTLStandard
	if rememberMe {
		sessionTTL = sessionTTLRememberMe
	}
	sessionExp := now.Add(sessionTTL)

	clientIP := ""
	userAgent := ""
	if r != nil {
		clientIP = h.resolveClientIP(r)
		userAgent = strings.TrimSpace(r.UserAgent())
		if len(userAgent) > 256 {
			userAgent = userAgent[:256]
		}
	}

	sess := &models.UserSession{
		ID:         sessionID,
		FamilyID:   familyID,
		UserID:     user.ID,
		TokenHash:  refreshHash,
		UserAgent:  userAgent,
		ClientIP:   clientIP,
		RememberMe: rememberMe,
		ExpiresAt:  sessionExp,
		LastUsedAt: now,
		CreatedAt:  now,
	}

	h.mu.Lock()
	if h.memSessions == nil {
		h.memSessions = make(map[string]*models.UserSession)
	}
	h.memSessions[sessionID] = sess
	h.mu.Unlock()

	if h.isDBReady() {
		if _, err := h.DB.Exec(`
			INSERT INTO user_sessions (id, family_id, user_id, refresh_token_hash, user_agent, client_ip, remember_me, expires_at, last_used_at, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		`, sess.ID, sess.FamilyID, sess.UserID, sess.TokenHash, sess.UserAgent, sess.ClientIP, sess.RememberMe, sess.ExpiresAt, sess.LastUsedAt, sess.CreatedAt); err != nil {
			return models.LoginResponse{}, err
		}
	}

	if user.TokenVersion == 0 {
		user.TokenVersion = 1
	}
	accessToken, accessExp, err := h.GenerateJWTWithSession(user, tenantID, sessionID, h.getAccessTokenTTL())
	if err != nil {
		return models.LoginResponse{}, err
	}

	if w != nil && r != nil {
		setRefreshCookie(w, r, rawRefresh, rememberMe, sessionExp)
	}

	return models.LoginResponse{
		Status:       "success",
		Token:        accessToken,
		RefreshToken: rawRefresh,
		SessionID:    sessionID,
		ExpiresAt:    accessExp,
		User:         user,
	}, nil
}

func (h *APIHandler) revokeAllSessionsForUser(userID, reason string) {
	now := time.Now().UTC()
	h.mu.Lock()
	if u, ok := h.memUsers[userID]; ok {
		if u.TokenVersion == 0 {
			u.TokenVersion = 1
		}
		u.TokenVersion++
		u.UpdatedAt = now
		h.memUsers[userID] = u
	}
	for _, s := range h.memSessions {
		if s.UserID == userID && s.RevokedAt == nil {
			t := now
			s.RevokedAt = &t
			s.RevokedReason = reason
			h.revokeSessionID(s.ID, h.getAccessTokenTTL())
		}
	}
	h.mu.Unlock()

	if h.isDBReady() {
		_, _ = h.DB.Exec("UPDATE users SET token_version = COALESCE(token_version, 1) + 1, updated_at = $1 WHERE id = $2", now, userID)
		_, _ = h.DB.Exec("UPDATE user_sessions SET revoked_at = $1, revoked_reason = $2 WHERE user_id = $3 AND revoked_at IS NULL", now, reason, userID)
	}
}

func (h *APIHandler) revokeSessionFamily(familyID, reason string) {
	now := time.Now().UTC()
	h.mu.Lock()
	for _, s := range h.memSessions {
		if s.FamilyID == familyID && s.RevokedAt == nil {
			t := now
			s.RevokedAt = &t
			s.RevokedReason = reason
			h.revokeSessionID(s.ID, h.getAccessTokenTTL())
		}
	}
	h.mu.Unlock()

	if h.isDBReady() {
		_, _ = h.DB.Exec("UPDATE user_sessions SET revoked_at = $1, revoked_reason = $2 WHERE family_id = $3 AND revoked_at IS NULL", now, reason, familyID)
	}
}

// ----------------------------------------------------------------------------
// Registration with Mobile OTP Verification (POST /api/v1/auth/register*)
// ----------------------------------------------------------------------------

// Register handles POST /api/v1/auth/register
// Validates registration fields, sends a 6-digit OTP to the mobile number, and returns an OTP challenge.
func (h *APIHandler) Register(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	clientIP := h.resolveClientIP(r)
	if !h.checkAuthRateLimit("register_ip", clientIP, 10, 1*time.Minute, h.registerLimiter) {
		writeError(w, http.StatusTooManyRequests, "Too many registration attempts. Please wait a minute before trying again.")
		return
	}

	var req models.RegisterRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request payload")
		return
	}

	name := strings.TrimSpace(req.Name)
	normalizedMobile, okMobile := normalizeMobile(req.Mobile)
	email := strings.ToLower(strings.TrimSpace(req.Email))
	username := strings.ToLower(strings.TrimSpace(req.Username))
	password := req.Password

	if name == "" || len(name) < 2 {
		writeError(w, http.StatusBadRequest, "Full name is required")
		return
	}
	if !okMobile {
		writeError(w, http.StatusBadRequest, "Please enter a valid mobile number (8-15 digits, optional leading +)")
		return
	}
	if email == "" || !strings.Contains(email, "@") || !strings.Contains(strings.Split(email, "@")[1], ".") {
		writeError(w, http.StatusBadRequest, "Valid email address is required")
		return
	}
	if !usernameRegex.MatchString(username) {
		writeError(w, http.StatusBadRequest, "User ID / username must be 3-32 characters (lowercase letters, numbers, _ or -)")
		return
	}
	if err := validatePasswordStrength(password); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if !h.checkAuthRateLimit("register_mobile", normalizedMobile, 5, 10*time.Minute, h.otpLimiter) {
		writeError(w, http.StatusTooManyRequests, "Too many OTP requests for this mobile number. Please wait before retrying.")
		return
	}

	if conflict := h.checkUserConflict(username, email, normalizedMobile); conflict != "" {
		writeError(w, http.StatusConflict, conflict)
		return
	}

	hashBytes, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to hash password")
		return
	}

	otpCode, err := generateNumericOTP(6)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to generate verification code")
		return
	}

	now := time.Now().UTC()
	challengeID := "reg_" + generateRandomHex(12)
	otpHash := h.hashOTP(challengeID, otpCode)

	entry := &regOTPEntry{
		ChallengeID:       challengeID,
		Mobile:            normalizedMobile,
		Username:          username,
		Email:             email,
		Name:              name,
		PasswordHash:      string(hashBytes),
		OTPHash:           otpHash,
		Attempts:          0,
		MaxAttempts:       otpMaxAttempts,
		ResendCount:       0,
		ResendAvailableAt: now.Add(otpResendCooldown),
		ExpiresAt:         now.Add(otpExpiryDuration),
		CreatedAt:         now,
	}

	// Send OTP first so unconfigured production SMS fails before persisting challenge
	deliveryMode, smsErr := h.sendSMSOTP(normalizedMobile, otpCode, otpExpiryDuration)
	if smsErr != nil {
		log.Printf("[AUTH OTP] SMS dispatch failed for %s: %v", maskMobile(normalizedMobile), smsErr)
		writeError(w, http.StatusServiceUnavailable, smsErr.Error())
		return
	}

	h.mu.Lock()
	if h.memRegOTPs == nil {
		h.memRegOTPs = make(map[string]*regOTPEntry)
	}
	h.memRegOTPs[challengeID] = entry
	h.mu.Unlock()

	if h.isDBReady() {
		_, err := h.DB.Exec(`
			INSERT INTO registration_otps (
				challenge_id, mobile, username, email, name, password_hash, otp_hash,
				attempts, max_attempts, resend_count, resend_available_at, expires_at, created_at
			) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		`, entry.ChallengeID, entry.Mobile, entry.Username, entry.Email, entry.Name,
			entry.PasswordHash, entry.OTPHash, entry.Attempts, entry.MaxAttempts,
			entry.ResendCount, entry.ResendAvailableAt, entry.ExpiresAt, entry.CreatedAt)
		if err != nil {
			log.Printf("[DB] Error storing registration OTP challenge: %v", err)
			h.mu.Lock()
			delete(h.memRegOTPs, challengeID)
			h.mu.Unlock()
			writeError(w, http.StatusInternalServerError, "Failed to initiate mobile verification")
			return
		}
	}

	h.recordAuthAuditEvent("", username, "register_otp_sent", r, map[string]interface{}{
		"masked_mobile": maskMobile(normalizedMobile),
		"delivery_mode": deliveryMode,
	})

	resp := models.RegisterOTPChallengeResponse{
		Status:         "otp_required",
		OTPRequired:    true,
		ChallengeID:    challengeID,
		MaskedMobile:   maskMobile(normalizedMobile),
		ExpiresInSec:   int(otpExpiryDuration.Seconds()),
		ResendAfterSec: int(otpResendCooldown.Seconds()),
		DeliveryMode:   deliveryMode,
		Message:        fmt.Sprintf("A 6-digit verification code was sent to %s.", maskMobile(normalizedMobile)),
	}
	if h.shouldExposeDevOTP(deliveryMode) {
		resp.DevOTP = otpCode
	}

	writeJSON(w, http.StatusAccepted, resp)
}

func (h *APIHandler) loadRegOTPEntry(challengeID string) *regOTPEntry {
	if h.isDBReady() {
		var e regOTPEntry
		var verifiedAt sql.NullTime
		err := h.DB.QueryRow(`
			SELECT challenge_id, mobile, username, email, name, password_hash, otp_hash,
			       attempts, max_attempts, resend_count, resend_available_at, expires_at, verified_at, created_at
			FROM registration_otps
			WHERE challenge_id = $1
			LIMIT 1
		`, challengeID).Scan(
			&e.ChallengeID, &e.Mobile, &e.Username, &e.Email, &e.Name, &e.PasswordHash, &e.OTPHash,
			&e.Attempts, &e.MaxAttempts, &e.ResendCount, &e.ResendAvailableAt, &e.ExpiresAt, &verifiedAt, &e.CreatedAt,
		)
		if err == nil {
			if verifiedAt.Valid {
				t := verifiedAt.Time
				e.VerifiedAt = &t
			}
			return &e
		}
	}

	h.mu.RLock()
	defer h.mu.RUnlock()
	if e, ok := h.memRegOTPs[challengeID]; ok {
		copyEntry := *e
		return &copyEntry
	}
	return nil
}

// VerifyRegisterOTP handles POST /api/v1/auth/register/verify-otp
func (h *APIHandler) VerifyRegisterOTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	clientIP := h.resolveClientIP(r)
	if !h.checkAuthRateLimit("otp_verify_ip", clientIP, 25, 1*time.Minute, h.otpLimiter) {
		writeError(w, http.StatusTooManyRequests, "Too many OTP verification attempts. Please wait a minute.")
		return
	}

	var req models.VerifyRegisterOTPRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request payload")
		return
	}

	challengeID := strings.TrimSpace(req.ChallengeID)
	otpCode := strings.TrimSpace(req.OTP)
	if challengeID == "" || len(otpCode) != 6 {
		writeError(w, http.StatusBadRequest, "Challenge ID and 6-digit OTP code are required")
		return
	}

	entry := h.loadRegOTPEntry(challengeID)
	if entry == nil {
		writeError(w, http.StatusNotFound, "Verification session not found or already expired. Please register again.")
		return
	}

	now := time.Now().UTC()
	if entry.VerifiedAt != nil {
		writeError(w, http.StatusConflict, "This verification code has already been used.")
		return
	}
	if now.After(entry.ExpiresAt) {
		writeError(w, http.StatusGone, "Verification code has expired. Please request a new OTP.")
		return
	}
	if entry.Attempts >= entry.MaxAttempts {
		writeError(w, http.StatusTooManyRequests, "Maximum verification attempts exceeded. Please request a new OTP or restart registration.")
		return
	}

	providedHash := h.hashOTP(challengeID, otpCode)
	expectedBytes, _ := hex.DecodeString(entry.OTPHash)
	providedBytes, _ := hex.DecodeString(providedHash)
	if len(expectedBytes) == 0 || !hmac.Equal(expectedBytes, providedBytes) {
		newAttempts := entry.Attempts + 1
		h.mu.Lock()
		if memEntry, ok := h.memRegOTPs[challengeID]; ok {
			memEntry.Attempts = newAttempts
		}
		h.mu.Unlock()
		if h.isDBReady() {
			_, _ = h.DB.Exec("UPDATE registration_otps SET attempts = attempts + 1 WHERE challenge_id = $1", challengeID)
		}
		h.recordAuthAuditEvent("", entry.Username, "register_otp_failed", r, map[string]interface{}{
			"attempts": newAttempts,
		})
		remaining := entry.MaxAttempts - newAttempts
		if remaining <= 0 {
			writeError(w, http.StatusTooManyRequests, "Invalid OTP code. Maximum attempts exceeded — please resend a new code.")
			return
		}
		writeError(w, http.StatusUnauthorized, fmt.Sprintf("Invalid OTP code. %d attempt(s) remaining.", remaining))
		return
	}

	// Re-check uniqueness right before finalizing user creation
	if conflict := h.checkUserConflict(entry.Username, entry.Email, entry.Mobile); conflict != "" {
		writeError(w, http.StatusConflict, conflict)
		return
	}

	userID := "usr-" + generateRandomHex(8)
	verifiedAt := now
	user := models.User{
		ID:               userID,
		Username:         entry.Username,
		Name:             entry.Name,
		Email:            entry.Email,
		Mobile:           entry.Mobile,
		MobileVerified:   true,
		MobileVerifiedAt: &verifiedAt,
		AuthProvider:     "local",
		PasswordHash:     entry.PasswordHash,
		Role:             "user",
		Status:           "active",
		TokenVersion:     1,
		LastLoginAt:      &now,
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	h.mu.Lock()
	h.memUsers[userID] = user
	if memEntry, ok := h.memRegOTPs[challengeID]; ok {
		t := now
		memEntry.VerifiedAt = &t
	}
	h.mu.Unlock()

	if h.isDBReady() {
		_, err := h.DB.Exec(`
			INSERT INTO users (
				id, username, name, email, mobile, mobile_verified, mobile_verified_at,
				auth_provider, password_hash, role, status, token_version, last_login_at, created_at, updated_at
			) VALUES ($1, $2, $3, $4, $5, TRUE, $6, 'local', $7, 'user', 'active', 1, $8, $9, $10)
		`, user.ID, user.Username, user.Name, user.Email, user.Mobile, verifiedAt,
			user.PasswordHash, now, now, now)
		if err != nil {
			log.Printf("[DB] Error inserting verified user: %v", err)
			h.mu.Lock()
			delete(h.memUsers, userID)
			h.mu.Unlock()
			writeError(w, http.StatusInternalServerError, "Failed to finalize verified account")
			return
		}
		_, _ = h.DB.Exec("UPDATE registration_otps SET verified_at = $1 WHERE challenge_id = $2", now, challengeID)
	}

	loginResp, err := h.createSessionAndIssueTokens(w, r, user, "", req.RememberMe, "")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to establish authenticated session")
		return
	}

	h.recordAuthAuditEvent(user.ID, user.Username, "register_otp_verified", r, map[string]interface{}{
		"masked_mobile": maskMobile(user.Mobile),
		"session_id":    loginResp.SessionID,
	})

	writeJSON(w, http.StatusCreated, loginResp)
}

// ResendRegisterOTP handles POST /api/v1/auth/register/resend-otp
func (h *APIHandler) ResendRegisterOTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	clientIP := h.resolveClientIP(r)
	if !h.checkAuthRateLimit("otp_resend_ip", clientIP, 10, 1*time.Minute, h.otpLimiter) {
		writeError(w, http.StatusTooManyRequests, "Too many OTP resend requests. Please wait a minute.")
		return
	}

	var req models.ResendRegisterOTPRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request payload")
		return
	}
	challengeID := strings.TrimSpace(req.ChallengeID)
	if challengeID == "" {
		writeError(w, http.StatusBadRequest, "Challenge ID is required")
		return
	}

	entry := h.loadRegOTPEntry(challengeID)
	if entry == nil {
		writeError(w, http.StatusNotFound, "Verification session not found. Please submit registration again.")
		return
	}
	if entry.VerifiedAt != nil {
		writeError(w, http.StatusConflict, "Mobile number is already verified.")
		return
	}
	now := time.Now().UTC()
	if now.Before(entry.ResendAvailableAt) {
		waitSec := int(entry.ResendAvailableAt.Sub(now).Seconds()) + 1
		writeError(w, http.StatusTooManyRequests, fmt.Sprintf("Please wait %d seconds before requesting a new OTP.", waitSec))
		return
	}
	if entry.ResendCount >= otpMaxResends {
		writeError(w, http.StatusTooManyRequests, "Maximum OTP resend limit reached for this session. Please restart registration.")
		return
	}

	otpCode, err := generateNumericOTP(6)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to generate verification code")
		return
	}
	newHash := h.hashOTP(challengeID, otpCode)
	nextResendAt := now.Add(otpResendCooldown)
	newExpiresAt := now.Add(otpExpiryDuration)

	deliveryMode, smsErr := h.sendSMSOTP(entry.Mobile, otpCode, otpExpiryDuration)
	if smsErr != nil {
		writeError(w, http.StatusServiceUnavailable, smsErr.Error())
		return
	}

	h.mu.Lock()
	if memEntry, ok := h.memRegOTPs[challengeID]; ok {
		memEntry.OTPHash = newHash
		memEntry.Attempts = 0
		memEntry.ResendCount++
		memEntry.ResendAvailableAt = nextResendAt
		memEntry.ExpiresAt = newExpiresAt
	}
	h.mu.Unlock()

	if h.isDBReady() {
		_, _ = h.DB.Exec(`
			UPDATE registration_otps
			SET otp_hash = $1, attempts = 0, resend_count = resend_count + 1,
			    resend_available_at = $2, expires_at = $3
			WHERE challenge_id = $4
		`, newHash, nextResendAt, newExpiresAt, challengeID)
	}

	h.recordAuthAuditEvent("", entry.Username, "register_otp_resent", r, map[string]interface{}{
		"masked_mobile": maskMobile(entry.Mobile),
		"delivery_mode": deliveryMode,
	})

	resp := models.RegisterOTPChallengeResponse{
		Status:         "otp_required",
		OTPRequired:    true,
		ChallengeID:    challengeID,
		MaskedMobile:   maskMobile(entry.Mobile),
		ExpiresInSec:   int(otpExpiryDuration.Seconds()),
		ResendAfterSec: int(otpResendCooldown.Seconds()),
		DeliveryMode:   deliveryMode,
		Message:        fmt.Sprintf("A fresh 6-digit verification code was sent to %s.", maskMobile(entry.Mobile)),
	}
	if h.shouldExposeDevOTP(deliveryMode) {
		resp.DevOTP = otpCode
	}
	writeJSON(w, http.StatusOK, resp)
}

// ----------------------------------------------------------------------------
// Hardened Login, Refresh Token Rotation, Logout, Sessions & Account Controls
// ----------------------------------------------------------------------------

func (h *APIHandler) recordFailedLoginAttempt(user *models.User, r *http.Request, loginID string) {
	if user == nil {
		h.recordAuthAuditEvent("", loginID, "login_failed", r, map[string]interface{}{
			"reason": "unknown_user",
		})
		return
	}

	now := time.Now().UTC()
	newAttempts := user.FailedAttempts + 1
	var lockedUntil *time.Time
	eventType := "login_failed"
	if newAttempts >= maxFailedLoginAttempts {
		t := now.Add(accountLockoutDuration)
		lockedUntil = &t
		eventType = "account_locked"
	}

	h.mu.Lock()
	if u, ok := h.memUsers[user.ID]; ok {
		u.FailedAttempts = newAttempts
		u.LockedUntil = lockedUntil
		u.UpdatedAt = now
		h.memUsers[user.ID] = u
	}
	h.mu.Unlock()

	if h.isDBReady() {
		_, _ = h.DB.Exec(`
			UPDATE users
			SET failed_login_attempts = $1, locked_until = $2, updated_at = $3
			WHERE id = $4
		`, newAttempts, lockedUntil, now, user.ID)
	}

	h.recordAuthAuditEvent(user.ID, user.Username, eventType, r, map[string]interface{}{
		"failed_attempts": newAttempts,
		"locked_until":    lockedUntil,
	})
}

func (h *APIHandler) clearLoginFailuresAndStampLastLogin(user *models.User) {
	now := time.Now().UTC()
	user.FailedAttempts = 0
	user.LockedUntil = nil
	user.LastLoginAt = &now
	user.UpdatedAt = now

	h.mu.Lock()
	if u, ok := h.memUsers[user.ID]; ok {
		u.FailedAttempts = 0
		u.LockedUntil = nil
		u.LastLoginAt = &now
		u.UpdatedAt = now
		h.memUsers[user.ID] = u
	}
	h.mu.Unlock()

	if h.isDBReady() {
		_, _ = h.DB.Exec(`
			UPDATE users
			SET failed_login_attempts = 0, locked_until = NULL, last_login_at = $1, updated_at = $1
			WHERE id = $2
		`, now, user.ID)
	}
}

// Login handles POST /api/v1/auth/login
func (h *APIHandler) Login(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	clientIP := h.resolveClientIP(r)
	if h.redisCache != nil {
		allowed, remaining, _ := h.redisCache.CheckRateLimit("login:"+clientIP, 20, 1*time.Minute)
		w.Header().Set("X-RateLimit-Limit", "20")
		w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
		if !allowed {
			writeError(w, http.StatusTooManyRequests, "Too many login attempts. Please wait 1 minute before trying again.")
			return
		}
	} else if h.loginLimiter != nil {
		if !h.loginLimiter.allow(clientIP) {
			writeError(w, http.StatusTooManyRequests, "Too many login attempts. Please wait 1 minute before trying again.")
			return
		}
	}

	var req models.LoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body")
		return
	}

	loginID := strings.TrimSpace(req.Username)
	password := req.Password
	if loginID == "" || password == "" {
		writeError(w, http.StatusBadRequest, "User ID and password are required")
		return
	}

	user := h.findUserByLoginID(loginID)
	if user == nil {
		h.recordFailedLoginAttempt(nil, r, loginID)
		writeError(w, http.StatusUnauthorized, "Invalid user ID or password")
		return
	}

	if strings.EqualFold(user.Status, "suspended") {
		h.recordAuthAuditEvent(user.ID, user.Username, "login_blocked_suspended", r, nil)
		writeError(w, http.StatusForbidden, "This account has been suspended by an administrator.")
		return
	}

	now := time.Now().UTC()
	if user.LockedUntil != nil && now.Before(*user.LockedUntil) {
		mins := int(user.LockedUntil.Sub(now).Minutes()) + 1
		writeError(w, http.StatusLocked, fmt.Sprintf("Account temporarily locked due to repeated failed sign-in attempts. Try again in %d minute(s).", mins))
		return
	}

	if bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)) != nil {
		h.recordFailedLoginAttempt(user, r, loginID)
		writeError(w, http.StatusUnauthorized, "Invalid user ID or password")
		return
	}

	h.clearLoginFailuresAndStampLastLogin(user)
	tenantID := h.resolvePrimaryTenant(user.ID)

	loginResp, err := h.createSessionAndIssueTokens(w, r, *user, tenantID, req.RememberMe, "")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to establish authenticated session")
		return
	}

	h.recordAuthAuditEvent(user.ID, user.Username, "login_success", r, map[string]interface{}{
		"session_id":  loginResp.SessionID,
		"remember_me": req.RememberMe,
	})

	writeJSON(w, http.StatusOK, loginResp)
}

func (h *APIHandler) extractRefreshToken(r *http.Request) string {
	if c, err := r.Cookie(refreshCookieName); err == nil && strings.TrimSpace(c.Value) != "" {
		return strings.TrimSpace(c.Value)
	}
	if r.Body != nil {
		var body models.RefreshSessionRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err == nil {
			if tok := strings.TrimSpace(body.RefreshToken); tok != "" {
				return tok
			}
		}
	}
	return ""
}

func (h *APIHandler) findSessionByTokenHash(tokenHash string) *models.UserSession {
	if h.isDBReady() {
		var s models.UserSession
		var revokedAt sql.NullTime
		var revokedReason sql.NullString
		err := h.DB.QueryRow(`
			SELECT id, family_id, user_id, refresh_token_hash, COALESCE(user_agent, ''), COALESCE(client_ip, ''),
			       COALESCE(remember_me, FALSE), expires_at, revoked_at, revoked_reason, last_used_at, created_at
			FROM user_sessions
			WHERE refresh_token_hash = $1
			LIMIT 1
		`, tokenHash).Scan(
			&s.ID, &s.FamilyID, &s.UserID, &s.TokenHash, &s.UserAgent, &s.ClientIP,
			&s.RememberMe, &s.ExpiresAt, &revokedAt, &revokedReason, &s.LastUsedAt, &s.CreatedAt,
		)
		if err == nil {
			if revokedAt.Valid {
				t := revokedAt.Time
				s.RevokedAt = &t
			}
			if revokedReason.Valid {
				s.RevokedReason = revokedReason.String
			}
			return &s
		}
	}

	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, s := range h.memSessions {
		if s.TokenHash == tokenHash {
			sCopy := *s
			return &sCopy
		}
	}
	return nil
}

// RefreshSession handles POST /api/v1/auth/refresh
// Rotates refresh token on every use and revokes the entire token family if reuse is detected.
func (h *APIHandler) RefreshSession(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	rawToken := h.extractRefreshToken(r)
	if rawToken == "" {
		writeError(w, http.StatusUnauthorized, "Refresh token missing")
		return
	}

	tokenHash := hashOpaqueToken(rawToken)
	sess := h.findSessionByTokenHash(tokenHash)
	if sess == nil {
		clearRefreshCookie(w, r)
		writeError(w, http.StatusUnauthorized, "Invalid refresh session")
		return
	}

	if sess.RevokedAt != nil {
		// Replay/reuse of an already-rotated refresh token -> revoke the entire session family
		h.revokeSessionFamily(sess.FamilyID, "refresh_token_reuse_detected")
		clearRefreshCookie(w, r)
		h.recordAuthAuditEvent(sess.UserID, "", "refresh_reuse_detected", r, map[string]interface{}{
			"session_id": sess.ID,
			"family_id":  sess.FamilyID,
		})
		writeError(w, http.StatusUnauthorized, "Session security violation detected; please sign in again.")
		return
	}

	now := time.Now().UTC()
	if now.After(sess.ExpiresAt) {
		clearRefreshCookie(w, r)
		writeError(w, http.StatusUnauthorized, "Session expired; please sign in again.")
		return
	}

	user := h.findUserByIDOrUsername(sess.UserID, "")
	if user == nil || strings.EqualFold(user.Status, "suspended") {
		clearRefreshCookie(w, r)
		writeError(w, http.StatusUnauthorized, "Account unavailable")
		return
	}

	// Mark the old session token rotated
	h.mu.Lock()
	if memSess, ok := h.memSessions[sess.ID]; ok {
		t := now
		memSess.RevokedAt = &t
		memSess.RevokedReason = "rotated"
		memSess.LastUsedAt = now
	}
	h.mu.Unlock()
	if h.isDBReady() {
		_, _ = h.DB.Exec("UPDATE user_sessions SET revoked_at = $1, revoked_reason = 'rotated', last_used_at = $1 WHERE id = $2", now, sess.ID)
	}

	tenantID := h.resolvePrimaryTenant(user.ID)
	loginResp, err := h.createSessionAndIssueTokens(w, r, *user, tenantID, sess.RememberMe, sess.FamilyID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to rotate session")
		return
	}

	h.recordAuthAuditEvent(user.ID, user.Username, "token_refreshed", r, map[string]interface{}{
		"old_session_id": sess.ID,
		"new_session_id": loginResp.SessionID,
	})

	writeJSON(w, http.StatusOK, loginResp)
}

// Logout handles POST /api/v1/auth/logout
func (h *APIHandler) Logout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	var userID, username, sid string
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(authHeader, "Bearer ") {
		rawJWT := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
		if claims, err := h.ValidateJWT(rawJWT); err == nil && claims != nil {
			userID = claims.UserID
			username = claims.Username
			sid = claims.SID
			h.revokeJTI(claims.JTI, claims.Exp)
		}
	}

	rawRefresh := h.extractRefreshToken(r)
	if rawRefresh != "" {
		if sess := h.findSessionByTokenHash(hashOpaqueToken(rawRefresh)); sess != nil {
			if userID == "" {
				userID = sess.UserID
			}
			sid = sess.ID
		}
	}

	if sid != "" {
		now := time.Now().UTC()
		h.mu.Lock()
		if s, ok := h.memSessions[sid]; ok && s.RevokedAt == nil {
			t := now
			s.RevokedAt = &t
			s.RevokedReason = "user_logout"
		}
		h.mu.Unlock()
		h.revokeSessionID(sid, h.getAccessTokenTTL())
		if h.isDBReady() {
			_, _ = h.DB.Exec("UPDATE user_sessions SET revoked_at = $1, revoked_reason = 'user_logout' WHERE id = $2 AND revoked_at IS NULL", now, sid)
		}
	}

	clearRefreshCookie(w, r)
	if userID != "" {
		h.recordAuthAuditEvent(userID, username, "logout", r, map[string]interface{}{"session_id": sid})
	}

	writeJSON(w, http.StatusOK, map[string]string{
		"status":  "success",
		"message": "Signed out cleanly and session revoked",
	})
}

// LogoutAll handles POST /api/v1/auth/logout-all
func (h *APIHandler) LogoutAll(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	h.revokeAllSessionsForUser(caller.UserID, "user_logout_all")
	if caller.JTI != "" {
		h.revokeJTI(caller.JTI, caller.Exp)
	}
	clearRefreshCookie(w, r)
	h.recordAuthAuditEvent(caller.UserID, caller.Username, "logout_all", r, nil)

	writeJSON(w, http.StatusOK, map[string]string{
		"status":  "success",
		"message": "All active sessions have been revoked",
	})
}

// ListSessions handles GET /api/v1/auth/sessions
func (h *APIHandler) ListSessions(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	now := time.Now().UTC()
	sessions := make([]models.UserSession, 0)

	if h.isDBReady() {
		rows, err := h.DB.Query(`
			SELECT id, user_id, COALESCE(user_agent, ''), COALESCE(client_ip, ''),
			       COALESCE(remember_me, FALSE), expires_at, last_used_at, created_at
			FROM user_sessions
			WHERE user_id = $1 AND revoked_at IS NULL AND expires_at > $2
			ORDER BY last_used_at DESC
		`, caller.UserID, now)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var s models.UserSession
				if scanErr := rows.Scan(&s.ID, &s.UserID, &s.UserAgent, &s.ClientIP, &s.RememberMe, &s.ExpiresAt, &s.LastUsedAt, &s.CreatedAt); scanErr == nil {
					s.IsCurrent = (caller.SID != "" && s.ID == caller.SID)
					sessions = append(sessions, s)
				}
			}
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"count":    len(sessions),
				"sessions": sessions,
			})
			return
		}
	}

	h.mu.RLock()
	for _, s := range h.memSessions {
		if s.UserID == caller.UserID && s.RevokedAt == nil && now.Before(s.ExpiresAt) {
			sCopy := *s
			sCopy.IsCurrent = (caller.SID != "" && sCopy.ID == caller.SID)
			sessions = append(sessions, sCopy)
		}
	}
	h.mu.RUnlock()

	sort.Slice(sessions, func(i, j int) bool {
		return sessions[i].LastUsedAt.After(sessions[j].LastUsedAt)
	})
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"count":    len(sessions),
		"sessions": sessions,
	})
}

// RevokeSession handles DELETE /api/v1/auth/sessions/{id}
func (h *APIHandler) RevokeSession(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	sid := strings.TrimSpace(r.PathValue("id"))
	if sid == "" {
		writeError(w, http.StatusBadRequest, "Session ID is required")
		return
	}

	now := time.Now().UTC()
	found := false

	h.mu.Lock()
	if s, ok := h.memSessions[sid]; ok {
		if s.UserID != caller.UserID && caller.Role != "admin" {
			h.mu.Unlock()
			writeError(w, http.StatusForbidden, "Forbidden")
			return
		}
		if s.RevokedAt == nil {
			t := now
			s.RevokedAt = &t
			s.RevokedReason = "manual_revoke"
		}
		found = true
	}
	h.mu.Unlock()

	if h.isDBReady() {
		var ownerID string
		err := h.DB.QueryRow("SELECT user_id FROM user_sessions WHERE id = $1 LIMIT 1", sid).Scan(&ownerID)
		if err == nil {
			if ownerID != caller.UserID && caller.Role != "admin" {
				writeError(w, http.StatusForbidden, "Forbidden")
				return
			}
			_, _ = h.DB.Exec("UPDATE user_sessions SET revoked_at = $1, revoked_reason = 'manual_revoke' WHERE id = $2", now, sid)
			found = true
		}
	}

	if !found {
		writeError(w, http.StatusNotFound, "Session not found")
		return
	}

	h.revokeSessionID(sid, h.getAccessTokenTTL())
	h.recordAuthAuditEvent(caller.UserID, caller.Username, "session_revoked", r, map[string]interface{}{"revoked_session_id": sid})
	writeJSON(w, http.StatusOK, map[string]string{
		"status":  "success",
		"message": "Session revoked successfully",
	})
}

// UpdateProfile handles PATCH /api/v1/auth/me
func (h *APIHandler) UpdateProfile(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	var req models.UpdateProfileRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request payload")
		return
	}

	name := strings.TrimSpace(req.Name)
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if name == "" || len(name) < 2 {
		writeError(w, http.StatusBadRequest, "Full name must be at least 2 characters")
		return
	}
	if email == "" || !strings.Contains(email, "@") {
		writeError(w, http.StatusBadRequest, "Valid email address is required")
		return
	}

	if h.isDBReady() {
		var count int
		_ = h.DB.QueryRow("SELECT COUNT(*) FROM users WHERE LOWER(email) = LOWER($1) AND id != $2", email, caller.UserID).Scan(&count)
		if count > 0 {
			writeError(w, http.StatusConflict, "Email address is already in use by another account")
			return
		}
	}
	h.mu.RLock()
	for _, u := range h.memUsers {
		if u.ID != caller.UserID && strings.EqualFold(u.Email, email) {
			h.mu.RUnlock()
			writeError(w, http.StatusConflict, "Email address is already in use by another account")
			return
		}
	}
	h.mu.RUnlock()

	now := time.Now().UTC()
	h.mu.Lock()
	if u, ok := h.memUsers[caller.UserID]; ok {
		u.Name = name
		u.Email = email
		u.UpdatedAt = now
		h.memUsers[caller.UserID] = u
	}
	h.mu.Unlock()

	if h.isDBReady() {
		_, _ = h.DB.Exec("UPDATE users SET name = $1, email = $2, updated_at = $3 WHERE id = $4", name, email, now, caller.UserID)
	}

	updated := h.findUserByIDOrUsername(caller.UserID, caller.Username)
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status": "success",
		"user":   updated,
	})
}

// ChangePassword handles POST /api/v1/auth/change-password (Authenticated users only; no anonymous password reset)
func (h *APIHandler) ChangePassword(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	var req models.ChangePasswordRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request payload")
		return
	}
	if req.CurrentPassword == "" || req.NewPassword == "" {
		writeError(w, http.StatusBadRequest, "Current password and new password are required")
		return
	}
	if err := validatePasswordStrength(req.NewPassword); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.CurrentPassword == req.NewPassword {
		writeError(w, http.StatusBadRequest, "New password must differ from current password")
		return
	}

	user := h.findUserByIDOrUsername(caller.UserID, caller.Username)
	if user == nil {
		writeError(w, http.StatusNotFound, "User account not found")
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(req.CurrentPassword)) != nil {
		writeError(w, http.StatusUnauthorized, "Current password is incorrect")
		return
	}

	newHash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to hash new password")
		return
	}

	now := time.Now().UTC()
	h.mu.Lock()
	if u, ok := h.memUsers[user.ID]; ok {
		u.PasswordHash = string(newHash)
		u.UpdatedAt = now
		h.memUsers[user.ID] = u
	}
	h.mu.Unlock()

	if h.isDBReady() {
		_, _ = h.DB.Exec("UPDATE users SET password_hash = $1, updated_at = $2 WHERE id = $3", string(newHash), now, user.ID)
	}
	if user.Username == h.AdminUsername {
		h.mu.Lock()
		h.AdminPassword = req.NewPassword
		h.mu.Unlock()
	}

	// Revoke all existing sessions & bump token version, then issue a fresh current session
	h.revokeAllSessionsForUser(user.ID, "password_changed")
	if caller.JTI != "" {
		h.revokeJTI(caller.JTI, caller.Exp)
	}
	refreshedUser := h.findUserByIDOrUsername(user.ID, user.Username)
	if refreshedUser == nil {
		refreshedUser = user
		refreshedUser.TokenVersion++
	}
	tenantID := h.resolvePrimaryTenant(refreshedUser.ID)
	loginResp, err := h.createSessionAndIssueTokens(w, r, *refreshedUser, tenantID, false, "")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Password updated, but failed creating new session")
		return
	}

	h.recordAuthAuditEvent(user.ID, user.Username, "password_changed", r, nil)
	writeJSON(w, http.StatusOK, loginResp)
}

// IssueSSETicket handles POST /api/v1/auth/sse-ticket
// Issues a short-lived, single-use ticket so SSE EventSource does not expose the JWT in URLs.
func (h *APIHandler) IssueSSETicket(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	ticket := "sse_" + generateRandomHex(16)
	claimsCopy := *caller
	if reqTenant := strings.TrimSpace(r.URL.Query().Get("tenant_id")); reqTenant != "" {
		if caller.Role == "admin" || h.userOwnsTenant(caller, reqTenant) {
			claimsCopy.TenantID = reqTenant
		}
	}

	if h.redisCache != nil {
		if raw, err := json.Marshal(claimsCopy); err == nil {
			_ = h.redisCache.SetSecurityKey("sse_ticket:"+ticket, string(raw), sseTicketTTL)
		}
	}

	h.mu.Lock()
	if h.memSSETickets == nil {
		h.memSSETickets = make(map[string]*sseTicketEntry)
	}
	h.memSSETickets[ticket] = &sseTicketEntry{
		Claims:    claimsCopy,
		ExpiresAt: time.Now().UTC().Add(sseTicketTTL),
	}
	h.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ticket":         ticket,
		"expires_in_sec": int(sseTicketTTL.Seconds()),
	})
}

func (h *APIHandler) consumeSSETicket(ticket string) *models.JWTClaims {
	if ticket == "" {
		return nil
	}
	if h.redisCache != nil {
		if raw, ok := h.redisCache.ConsumeSecurityKey("sse_ticket:" + ticket); ok {
			var claims models.JWTClaims
			if err := json.Unmarshal([]byte(raw), &claims); err == nil {
				h.mu.Lock()
				delete(h.memSSETickets, ticket)
				h.mu.Unlock()
				return &claims
			}
		}
	}

	h.mu.Lock()
	entry, ok := h.memSSETickets[ticket]
	if ok {
		delete(h.memSSETickets, ticket)
	}
	h.mu.Unlock()
	if ok && time.Now().UTC().Before(entry.ExpiresAt) {
		c := entry.Claims
		return &c
	}
	return nil
}

// GetAuthAuditLogs handles GET /api/v1/auth/audit (Admin only)
func (h *APIHandler) GetAuthAuditLogs(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil || caller.Role != "admin" {
		writeError(w, http.StatusForbidden, "Forbidden: administrator privileges required")
		return
	}

	events := make([]models.AuthAuditEvent, 0)
	if h.isDBReady() {
		rows, err := h.DB.Query(`
			SELECT id, COALESCE(user_id, ''), COALESCE(username, ''), event_type,
			       COALESCE(client_ip, ''), COALESCE(user_agent, ''), details, created_at
			FROM auth_audit_logs
			ORDER BY created_at DESC
			LIMIT 100
		`)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var ev models.AuthAuditEvent
				var rawDetails []byte
				if scanErr := rows.Scan(&ev.ID, &ev.UserID, &ev.Username, &ev.EventType, &ev.ClientIP, &ev.UserAgent, &rawDetails, &ev.CreatedAt); scanErr == nil {
					ev.Details = json.RawMessage(rawDetails)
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
	limit := len(h.memAuthAudit)
	if limit > 100 {
		limit = 100
	}
	events = append(events, h.memAuthAudit[:limit]...)
	h.mu.RUnlock()

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"count":  len(events),
		"events": events,
	})
}

// AdminUpdateUserStatus handles PATCH /api/v1/users/{id}/status (Admin only)
func (h *APIHandler) AdminUpdateUserStatus(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil || caller.Role != "admin" {
		writeError(w, http.StatusForbidden, "Forbidden: administrator privileges required")
		return
	}
	userID := strings.TrimSpace(r.PathValue("id"))
	if userID == "" || userID == "usr-admin-system-001" || userID == caller.UserID {
		writeError(w, http.StatusBadRequest, "Cannot modify primary administrator or own status")
		return
	}

	var req struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request payload")
		return
	}
	status := strings.ToLower(strings.TrimSpace(req.Status))
	if status != "active" && status != "suspended" {
		writeError(w, http.StatusBadRequest, "Status must be 'active' or 'suspended'")
		return
	}

	target := h.findUserByIDOrUsername(userID, userID)
	if target == nil {
		writeError(w, http.StatusNotFound, "User not found")
		return
	}
	if target.Role == "admin" {
		writeError(w, http.StatusBadRequest, "Cannot suspend administrator accounts")
		return
	}

	now := time.Now().UTC()
	h.mu.Lock()
	if u, ok := h.memUsers[target.ID]; ok {
		u.Status = status
		u.UpdatedAt = now
		h.memUsers[target.ID] = u
	}
	h.mu.Unlock()

	if h.isDBReady() {
		_, _ = h.DB.Exec("UPDATE users SET status = $1, updated_at = $2 WHERE id = $3", status, now, target.ID)
	}

	if status == "suspended" {
		h.revokeAllSessionsForUser(target.ID, "admin_suspended")
	}

	h.recordAuthAuditEvent(target.ID, target.Username, "user_status_changed", r, map[string]interface{}{
		"new_status": status,
		"actor":      caller.Username,
	})

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":      "success",
		"user_id":     target.ID,
		"user_status": status,
	})
}

// AdminRevokeUserSessions handles POST /api/v1/users/{id}/revoke-sessions (Admin only)
func (h *APIHandler) AdminRevokeUserSessions(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil || caller.Role != "admin" {
		writeError(w, http.StatusForbidden, "Forbidden: administrator privileges required")
		return
	}
	userID := strings.TrimSpace(r.PathValue("id"))
	target := h.findUserByIDOrUsername(userID, userID)
	if target == nil {
		writeError(w, http.StatusNotFound, "User not found")
		return
	}

	h.revokeAllSessionsForUser(target.ID, "admin_force_logout")
	h.recordAuthAuditEvent(target.ID, target.Username, "admin_sessions_revoked", r, map[string]interface{}{
		"actor": caller.Username,
	})

	writeJSON(w, http.StatusOK, map[string]string{
		"status":  "success",
		"message": "All sessions revoked for user " + target.Username,
	})
}

// ----------------------------------------------------------------------------
// Forgot / Reset Password & Forgot User ID via Mobile OTP Verification
// ----------------------------------------------------------------------------

type otpChallengeFlow struct {
	isUserIDRecovery   bool
	tableName          string
	challengePrefix    string
	hmacScope          string
	ipRateBucket       string
	idRateBucket       string
	resendRateBucket   string
	verifyRateBucket   string
	auditPrefix        string
	missingIDMessage   string
	notFoundMessage    string
	rootAdminMessage   string
	googleNoMobileMsg  string
	tooManyReqIPMsg    string
	tooManyReqIDMsg    string
	tooManyVerifyIPMsg string
	sessionNotFoundMsg string
	verifyNotFoundMsg  string
	alreadyUsedMsg     string
	alreadyUsedVerify  string
	expiredMsg         string
	maxResendMsg       string
	unavailAccountMsg  string
	requestMsgFormat   string
	resendMsgFormat    string
}

var passwordResetFlow = otpChallengeFlow{
	isUserIDRecovery:   false,
	tableName:          "password_reset_otps",
	challengePrefix:    "rst_",
	hmacScope:          "reset-otp",
	ipRateBucket:       "pwreset_ip",
	idRateBucket:       "pwreset_id",
	resendRateBucket:   "pwreset_resend_ip",
	verifyRateBucket:   "pwreset_verify_ip",
	auditPrefix:        "password_reset",
	missingIDMessage:   "Please enter your User ID, Email, or Mobile number",
	notFoundMessage:    "No matching account was found for that User ID, Email, or Mobile number.",
	rootAdminMessage:   "System root administrator password must be managed via environment configuration.",
	googleNoMobileMsg:  "This account uses Google Sign-In and does not have a mobile number on file for password reset.",
	tooManyReqIPMsg:    "Too many password reset requests. Please wait a minute before trying again.",
	tooManyReqIDMsg:    "Too many reset attempts for this account. Please wait before trying again.",
	tooManyVerifyIPMsg: "Too many reset verification attempts. Please wait a minute.",
	sessionNotFoundMsg: "Password reset session not found. Please start again.",
	verifyNotFoundMsg:  "Password reset session not found. Please request a new OTP.",
	alreadyUsedMsg:     "This password reset session has already been completed.",
	alreadyUsedVerify:  "This reset code has already been used.",
	expiredMsg:         "Password reset code has expired. Please request a new OTP.",
	maxResendMsg:       "Maximum OTP resend limit reached for this session. Please restart password reset.",
	unavailAccountMsg:  "Account unavailable for password reset.",
	requestMsgFormat:   "A 6-digit password reset OTP was sent to %s.",
	resendMsgFormat:    "A fresh 6-digit password reset code was sent to %s.",
}

var userIDRecoveryFlow = otpChallengeFlow{
	isUserIDRecovery:   true,
	tableName:          "user_id_recovery_otps",
	challengePrefix:    "uid_",
	hmacScope:          "userid-otp",
	ipRateBucket:       "userid_rec_ip",
	idRateBucket:       "userid_rec_id",
	resendRateBucket:   "userid_rec_resend_ip",
	verifyRateBucket:   "userid_rec_verify_ip",
	auditPrefix:        "user_id_recovery",
	missingIDMessage:   "Please enter your registered Email or Mobile number",
	notFoundMessage:    "No matching account was found for that Email or Mobile number.",
	rootAdminMessage:   "System root administrator User ID must be managed via environment configuration.",
	googleNoMobileMsg:  "This account uses Google Sign-In and does not have a mobile number on file for User ID recovery.",
	tooManyReqIPMsg:    "Too many User ID recovery requests. Please wait a minute before trying again.",
	tooManyReqIDMsg:    "Too many recovery attempts for this account. Please wait before trying again.",
	tooManyVerifyIPMsg: "Too many User ID verification attempts. Please wait a minute.",
	sessionNotFoundMsg: "User ID recovery session not found. Please start again.",
	verifyNotFoundMsg:  "User ID recovery session not found. Please request a new OTP.",
	alreadyUsedMsg:     "This User ID recovery session has already been completed.",
	alreadyUsedVerify:  "This recovery code has already been used.",
	expiredMsg:         "User ID recovery code has expired. Please request a new OTP.",
	maxResendMsg:       "Maximum OTP resend limit reached for this session. Please restart User ID recovery.",
	unavailAccountMsg:  "Account unavailable for User ID recovery.",
	requestMsgFormat:   "A 6-digit User ID recovery OTP was sent to %s.",
	resendMsgFormat:    "A fresh 6-digit User ID recovery code was sent to %s.",
}

func normalizeUserDefaults(u *models.User) {
	if u.Status == "" {
		u.Status = "active"
	}
	if u.AuthProvider == "" {
		u.AuthProvider = "local"
	}
	if u.TokenVersion == 0 {
		u.TokenVersion = 1
	}
}

func (h *APIHandler) querySingleUser(whereClause string, args ...interface{}) *models.User {
	if !h.isDBReady() {
		return nil
	}
	var u models.User
	var mvAt, lockedUntil, lastLogin sql.NullTime
	query := `
		SELECT id, username, name, email, mobile,
		       COALESCE(mobile_verified, FALSE), mobile_verified_at,
		       COALESCE(auth_provider, 'local'), COALESCE(provider_subject, ''),
		       password_hash, COALESCE(role, 'user'), COALESCE(status, 'active'),
		       COALESCE(token_version, 1), COALESCE(failed_login_attempts, 0),
		       locked_until, last_login_at, created_at, updated_at
		FROM users
		WHERE ` + whereClause + `
		LIMIT 1;
	`
	err := h.DB.QueryRow(query, args...).Scan(
		&u.ID, &u.Username, &u.Name, &u.Email, &u.Mobile,
		&u.MobileVerified, &mvAt, &u.AuthProvider, &u.ProviderSubject,
		&u.PasswordHash, &u.Role, &u.Status, &u.TokenVersion, &u.FailedAttempts,
		&lockedUntil, &lastLogin, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		return nil
	}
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

func (h *APIHandler) findUserByEmail(email string) *models.User {
	trimmed := strings.TrimSpace(email)
	if trimmed == "" {
		return nil
	}
	if u := h.querySingleUser("LOWER(email) = LOWER($1)", trimmed); u != nil {
		return u
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, u := range h.memUsers {
		if strings.EqualFold(u.Email, trimmed) {
			uCopy := u
			normalizeUserDefaults(&uCopy)
			return &uCopy
		}
	}
	return nil
}

func (h *APIHandler) findUserByMobileInput(rawMobile string) *models.User {
	normMob, okMob := normalizeMobile(rawMobile)
	if !okMob {
		return nil
	}
	if u := h.querySingleUser("mobile = $1", normMob); u != nil {
		return u
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, u := range h.memUsers {
		uNorm, ok := normalizeMobile(u.Mobile)
		if (ok && uNorm == normMob) || u.Mobile == normMob {
			uCopy := u
			normalizeUserDefaults(&uCopy)
			return &uCopy
		}
	}
	return nil
}

func (h *APIHandler) findUserByResetIdentifier(identifier string) *models.User {
	idTrimmed := strings.TrimSpace(identifier)
	if idTrimmed == "" {
		return nil
	}
	if u := h.findUserByLoginID(idTrimmed); u != nil {
		return u
	}
	return h.findUserByMobileInput(idTrimmed)
}

func (h *APIHandler) findUserByUserIDRecoveryIdentifier(identifier string) *models.User {
	idTrimmed := strings.TrimSpace(identifier)
	if idTrimmed == "" {
		return nil
	}
	if strings.Contains(idTrimmed, "@") {
		return h.findUserByEmail(idTrimmed)
	}
	return h.findUserByMobileInput(idTrimmed)
}

func (h *APIHandler) getChallengeMapLocked(flow otpChallengeFlow) map[string]*passwordResetOTPEntry {
	if flow.isUserIDRecovery {
		if h.memUserIDRecoveryOTPs == nil {
			h.memUserIDRecoveryOTPs = make(map[string]*passwordResetOTPEntry)
		}
		return h.memUserIDRecoveryOTPs
	}
	if h.memResetOTPs == nil {
		h.memResetOTPs = make(map[string]*passwordResetOTPEntry)
	}
	return h.memResetOTPs
}

func (h *APIHandler) loadAccountOTPEntry(flow otpChallengeFlow, challengeID string) *passwordResetOTPEntry {
	if h.isDBReady() {
		var e passwordResetOTPEntry
		var usedAt sql.NullTime
		query := fmt.Sprintf(`
			SELECT p.challenge_id, p.user_id, COALESCE(u.username, ''), p.mobile, p.otp_hash,
			       p.attempts, p.max_attempts, p.resend_count, p.resend_available_at, p.expires_at, p.used_at, p.created_at
			FROM %s p
			LEFT JOIN users u ON u.id = p.user_id
			WHERE p.challenge_id = $1
			LIMIT 1
		`, flow.tableName)
		err := h.DB.QueryRow(query, challengeID).Scan(
			&e.ChallengeID, &e.UserID, &e.Username, &e.Mobile, &e.OTPHash,
			&e.Attempts, &e.MaxAttempts, &e.ResendCount, &e.ResendAvailableAt, &e.ExpiresAt, &usedAt, &e.CreatedAt,
		)
		if err == nil {
			if usedAt.Valid {
				t := usedAt.Time
				e.UsedAt = &t
			}
			return &e
		}
	}

	h.mu.RLock()
	defer h.mu.RUnlock()
	m := h.memResetOTPs
	if flow.isUserIDRecovery {
		m = h.memUserIDRecoveryOTPs
	}
	if e, ok := m[challengeID]; ok {
		copyEntry := *e
		return &copyEntry
	}
	return nil
}

func (h *APIHandler) handleAccountOTPRequest(w http.ResponseWriter, r *http.Request, flow otpChallengeFlow, lookup func(string) *models.User) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	clientIP := h.resolveClientIP(r)
	if !h.checkAuthRateLimit(flow.ipRateBucket, clientIP, 8, 1*time.Minute, h.otpLimiter) {
		writeError(w, http.StatusTooManyRequests, flow.tooManyReqIPMsg)
		return
	}

	var req models.RequestPasswordResetRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request payload")
		return
	}
	identifier := strings.TrimSpace(req.Identifier)
	if identifier == "" {
		writeError(w, http.StatusBadRequest, flow.missingIDMessage)
		return
	}

	if !h.checkAuthRateLimit(flow.idRateBucket, strings.ToLower(identifier), 5, 15*time.Minute, h.otpLimiter) {
		writeError(w, http.StatusTooManyRequests, flow.tooManyReqIDMsg)
		return
	}

	user := lookup(identifier)
	if user == nil {
		writeError(w, http.StatusNotFound, flow.notFoundMessage)
		return
	}
	if user.ID == "usr-admin-system-001" || user.Username == h.AdminUsername {
		writeError(w, http.StatusForbidden, flow.rootAdminMessage)
		return
	}
	if strings.EqualFold(user.Status, "suspended") {
		writeError(w, http.StatusForbidden, "This account has been suspended by an administrator.")
		return
	}

	normMobile, okMobile := normalizeMobile(user.Mobile)
	if !okMobile {
		if strings.EqualFold(user.AuthProvider, "google") {
			writeError(w, http.StatusBadRequest, flow.googleNoMobileMsg)
			return
		}
		writeError(w, http.StatusBadRequest, "This account does not have a valid mobile number on file.")
		return
	}

	otpCode, err := generateNumericOTP(6)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to generate verification code")
		return
	}

	now := time.Now().UTC()
	challengeID := flow.challengePrefix + generateRandomHex(12)
	otpHash := h.hashScopedOTP(flow.hmacScope, challengeID, otpCode)

	deliveryMode, smsErr := h.sendSMSOTP(normMobile, otpCode, otpExpiryDuration)
	if smsErr != nil {
		log.Printf("[AUTH %s OTP] SMS dispatch failed for %s: %v", strings.ToUpper(flow.auditPrefix), maskMobile(normMobile), smsErr)
		writeError(w, http.StatusServiceUnavailable, smsErr.Error())
		return
	}

	entry := &passwordResetOTPEntry{
		ChallengeID:       challengeID,
		UserID:            user.ID,
		Username:          user.Username,
		Mobile:            normMobile,
		OTPHash:           otpHash,
		Attempts:          0,
		MaxAttempts:       otpMaxAttempts,
		ResendCount:       0,
		ResendAvailableAt: now.Add(otpResendCooldown),
		ExpiresAt:         now.Add(otpExpiryDuration),
		CreatedAt:         now,
	}

	h.mu.Lock()
	challengeMap := h.getChallengeMapLocked(flow)
	challengeMap[challengeID] = entry
	h.mu.Unlock()

	if h.isDBReady() {
		insertQuery := fmt.Sprintf(`
			INSERT INTO %s (
				challenge_id, user_id, mobile, otp_hash, attempts, max_attempts,
				resend_count, resend_available_at, expires_at, created_at
			) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		`, flow.tableName)
		_, err := h.DB.Exec(insertQuery,
			entry.ChallengeID, entry.UserID, entry.Mobile, entry.OTPHash, entry.Attempts,
			entry.MaxAttempts, entry.ResendCount, entry.ResendAvailableAt, entry.ExpiresAt, entry.CreatedAt)
		if err != nil {
			log.Printf("[DB] Error storing %s OTP: %v", flow.auditPrefix, err)
			h.mu.Lock()
			delete(h.getChallengeMapLocked(flow), challengeID)
			h.mu.Unlock()
			writeError(w, http.StatusInternalServerError, "Failed to initiate verification challenge")
			return
		}
	}

	h.recordAuthAuditEvent(user.ID, user.Username, flow.auditPrefix+"_otp_sent", r, map[string]interface{}{
		"masked_mobile": maskMobile(normMobile),
		"delivery_mode": deliveryMode,
	})

	resp := models.RegisterOTPChallengeResponse{
		Status:         "otp_required",
		OTPRequired:    true,
		ChallengeID:    challengeID,
		MaskedMobile:   maskMobile(normMobile),
		ExpiresInSec:   int(otpExpiryDuration.Seconds()),
		ResendAfterSec: int(otpResendCooldown.Seconds()),
		DeliveryMode:   deliveryMode,
		Message:        fmt.Sprintf(flow.requestMsgFormat, maskMobile(normMobile)),
	}
	if h.shouldExposeDevOTP(deliveryMode) {
		resp.DevOTP = otpCode
	}
	writeJSON(w, http.StatusAccepted, resp)
}

func (h *APIHandler) handleAccountOTPResend(w http.ResponseWriter, r *http.Request, flow otpChallengeFlow) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	clientIP := h.resolveClientIP(r)
	if !h.checkAuthRateLimit(flow.resendRateBucket, clientIP, 10, 1*time.Minute, h.otpLimiter) {
		writeError(w, http.StatusTooManyRequests, "Too many OTP resend requests. Please wait a minute.")
		return
	}

	var req models.ResendPasswordResetOTPRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request payload")
		return
	}
	challengeID := strings.TrimSpace(req.ChallengeID)
	if challengeID == "" {
		writeError(w, http.StatusBadRequest, "Challenge ID is required")
		return
	}

	entry := h.loadAccountOTPEntry(flow, challengeID)
	if entry == nil {
		writeError(w, http.StatusNotFound, flow.sessionNotFoundMsg)
		return
	}
	if entry.UsedAt != nil {
		writeError(w, http.StatusConflict, flow.alreadyUsedMsg)
		return
	}

	now := time.Now().UTC()
	if now.Before(entry.ResendAvailableAt) {
		waitSec := int(entry.ResendAvailableAt.Sub(now).Seconds()) + 1
		writeError(w, http.StatusTooManyRequests, fmt.Sprintf("Please wait %d seconds before requesting a new OTP.", waitSec))
		return
	}
	if entry.ResendCount >= otpMaxResends {
		writeError(w, http.StatusTooManyRequests, flow.maxResendMsg)
		return
	}

	otpCode, err := generateNumericOTP(6)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to generate verification code")
		return
	}
	newHash := h.hashScopedOTP(flow.hmacScope, challengeID, otpCode)
	nextResendAt := now.Add(otpResendCooldown)
	newExpiresAt := now.Add(otpExpiryDuration)

	deliveryMode, smsErr := h.sendSMSOTP(entry.Mobile, otpCode, otpExpiryDuration)
	if smsErr != nil {
		writeError(w, http.StatusServiceUnavailable, smsErr.Error())
		return
	}

	h.mu.Lock()
	if memEntry, ok := h.getChallengeMapLocked(flow)[challengeID]; ok {
		memEntry.OTPHash = newHash
		memEntry.Attempts = 0
		memEntry.ResendCount++
		memEntry.ResendAvailableAt = nextResendAt
		memEntry.ExpiresAt = newExpiresAt
	}
	h.mu.Unlock()

	if h.isDBReady() {
		updateQuery := fmt.Sprintf(`
			UPDATE %s
			SET otp_hash = $1, attempts = 0, resend_count = resend_count + 1,
			    resend_available_at = $2, expires_at = $3
			WHERE challenge_id = $4
		`, flow.tableName)
		_, _ = h.DB.Exec(updateQuery, newHash, nextResendAt, newExpiresAt, challengeID)
	}

	h.recordAuthAuditEvent(entry.UserID, entry.Username, flow.auditPrefix+"_otp_resent", r, map[string]interface{}{
		"masked_mobile": maskMobile(entry.Mobile),
		"delivery_mode": deliveryMode,
	})

	resp := models.RegisterOTPChallengeResponse{
		Status:         "otp_required",
		OTPRequired:    true,
		ChallengeID:    challengeID,
		MaskedMobile:   maskMobile(entry.Mobile),
		ExpiresInSec:   int(otpExpiryDuration.Seconds()),
		ResendAfterSec: int(otpResendCooldown.Seconds()),
		DeliveryMode:   deliveryMode,
		Message:        fmt.Sprintf(flow.resendMsgFormat, maskMobile(entry.Mobile)),
	}
	if h.shouldExposeDevOTP(deliveryMode) {
		resp.DevOTP = otpCode
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *APIHandler) verifyAccountOTPChallenge(
	w http.ResponseWriter,
	r *http.Request,
	flow otpChallengeFlow,
	challengeID string,
	otpCode string,
) (*passwordResetOTPEntry, *models.User, bool) {
	entry := h.loadAccountOTPEntry(flow, challengeID)
	if entry == nil {
		writeError(w, http.StatusNotFound, flow.verifyNotFoundMsg)
		return nil, nil, false
	}

	now := time.Now().UTC()
	if entry.UsedAt != nil {
		writeError(w, http.StatusConflict, flow.alreadyUsedVerify)
		return nil, nil, false
	}
	if now.After(entry.ExpiresAt) {
		writeError(w, http.StatusGone, flow.expiredMsg)
		return nil, nil, false
	}
	if entry.Attempts >= entry.MaxAttempts {
		writeError(w, http.StatusTooManyRequests, "Maximum verification attempts exceeded. Please request a new OTP.")
		return nil, nil, false
	}

	providedHash := h.hashScopedOTP(flow.hmacScope, challengeID, otpCode)
	expectedBytes, _ := hex.DecodeString(entry.OTPHash)
	providedBytes, _ := hex.DecodeString(providedHash)
	if len(expectedBytes) == 0 || !hmac.Equal(expectedBytes, providedBytes) {
		newAttempts := entry.Attempts + 1
		h.mu.Lock()
		if memEntry, ok := h.getChallengeMapLocked(flow)[challengeID]; ok {
			memEntry.Attempts = newAttempts
		}
		h.mu.Unlock()
		if h.isDBReady() {
			_, _ = h.DB.Exec(fmt.Sprintf("UPDATE %s SET attempts = attempts + 1 WHERE challenge_id = $1", flow.tableName), challengeID)
		}
		h.recordAuthAuditEvent(entry.UserID, entry.Username, flow.auditPrefix+"_otp_failed", r, map[string]interface{}{
			"attempts": newAttempts,
		})
		remaining := entry.MaxAttempts - newAttempts
		if remaining <= 0 {
			writeError(w, http.StatusTooManyRequests, "Invalid OTP code. Maximum attempts exceeded — please resend a new code.")
			return nil, nil, false
		}
		writeError(w, http.StatusUnauthorized, fmt.Sprintf("Invalid OTP code. %d attempt(s) remaining.", remaining))
		return nil, nil, false
	}

	user := h.findUserByIDOrUsername(entry.UserID, entry.Username)
	if user == nil || strings.EqualFold(user.Status, "suspended") {
		writeError(w, http.StatusForbidden, flow.unavailAccountMsg)
		return nil, nil, false
	}
	return entry, user, true
}

func (h *APIHandler) markAccountOTPUsed(flow otpChallengeFlow, challengeID string, now time.Time) {
	h.mu.Lock()
	if memEntry, ok := h.getChallengeMapLocked(flow)[challengeID]; ok {
		t := now
		memEntry.UsedAt = &t
	}
	h.mu.Unlock()
	if h.isDBReady() {
		_, _ = h.DB.Exec(fmt.Sprintf("UPDATE %s SET used_at = $1 WHERE challenge_id = $2", flow.tableName), now, challengeID)
	}
}

// RequestPasswordReset handles POST /api/v1/auth/password-reset/request
func (h *APIHandler) RequestPasswordReset(w http.ResponseWriter, r *http.Request) {
	h.handleAccountOTPRequest(w, r, passwordResetFlow, h.findUserByResetIdentifier)
}

// ResendPasswordResetOTP handles POST /api/v1/auth/password-reset/resend-otp
func (h *APIHandler) ResendPasswordResetOTP(w http.ResponseWriter, r *http.Request) {
	h.handleAccountOTPResend(w, r, passwordResetFlow)
}

// ConfirmPasswordReset handles POST /api/v1/auth/password-reset/confirm
func (h *APIHandler) ConfirmPasswordReset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	clientIP := h.resolveClientIP(r)
	if !h.checkAuthRateLimit(passwordResetFlow.verifyRateBucket, clientIP, 15, 1*time.Minute, h.otpLimiter) {
		writeError(w, http.StatusTooManyRequests, passwordResetFlow.tooManyVerifyIPMsg)
		return
	}

	var req models.ConfirmPasswordResetRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request payload")
		return
	}

	challengeID := strings.TrimSpace(req.ChallengeID)
	otpCode := strings.TrimSpace(req.OTP)
	if challengeID == "" || len(otpCode) != 6 {
		writeError(w, http.StatusBadRequest, "Challenge ID and 6-digit OTP code are required")
		return
	}
	if err := validatePasswordStrength(req.NewPassword); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	_, user, ok := h.verifyAccountOTPChallenge(w, r, passwordResetFlow, challengeID, otpCode)
	if !ok {
		return
	}

	newHash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to hash new password")
		return
	}

	now := time.Now().UTC()
	h.mu.Lock()
	if u, exists := h.memUsers[user.ID]; exists {
		u.PasswordHash = string(newHash)
		u.FailedAttempts = 0
		u.LockedUntil = nil
		u.UpdatedAt = now
		h.memUsers[user.ID] = u
	}
	h.mu.Unlock()

	if h.isDBReady() {
		_, _ = h.DB.Exec(`
			UPDATE users
			SET password_hash = $1, failed_login_attempts = 0, locked_until = NULL, updated_at = $2
			WHERE id = $3
		`, string(newHash), now, user.ID)
	}
	h.markAccountOTPUsed(passwordResetFlow, challengeID, now)

	// Revoke all active sessions & bump token version across every device
	h.revokeAllSessionsForUser(user.ID, "password_reset")
	h.recordAuthAuditEvent(user.ID, user.Username, "password_reset_completed", r, nil)

	writeJSON(w, http.StatusOK, map[string]string{
		"status":  "success",
		"message": "Password reset successfully. You can now sign in with your new password.",
	})
}

// RequestUserIDRecovery handles POST /api/v1/auth/user-id-recovery/request
func (h *APIHandler) RequestUserIDRecovery(w http.ResponseWriter, r *http.Request) {
	h.handleAccountOTPRequest(w, r, userIDRecoveryFlow, h.findUserByUserIDRecoveryIdentifier)
}

// ResendUserIDRecoveryOTP handles POST /api/v1/auth/user-id-recovery/resend-otp
func (h *APIHandler) ResendUserIDRecoveryOTP(w http.ResponseWriter, r *http.Request) {
	h.handleAccountOTPResend(w, r, userIDRecoveryFlow)
}

// ConfirmUserIDRecovery handles POST /api/v1/auth/user-id-recovery/confirm
func (h *APIHandler) ConfirmUserIDRecovery(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	clientIP := h.resolveClientIP(r)
	if !h.checkAuthRateLimit(userIDRecoveryFlow.verifyRateBucket, clientIP, 15, 1*time.Minute, h.otpLimiter) {
		writeError(w, http.StatusTooManyRequests, userIDRecoveryFlow.tooManyVerifyIPMsg)
		return
	}

	var req models.ConfirmUserIDRecoveryRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request payload")
		return
	}

	challengeID := strings.TrimSpace(req.ChallengeID)
	otpCode := strings.TrimSpace(req.OTP)
	if challengeID == "" || len(otpCode) != 6 {
		writeError(w, http.StatusBadRequest, "Challenge ID and 6-digit OTP code are required")
		return
	}

	_, user, ok := h.verifyAccountOTPChallenge(w, r, userIDRecoveryFlow, challengeID, otpCode)
	if !ok {
		return
	}

	now := time.Now().UTC()
	h.markAccountOTPUsed(userIDRecoveryFlow, challengeID, now)
	h.recordAuthAuditEvent(user.ID, user.Username, "user_id_recovery_completed", r, nil)

	writeJSON(w, http.StatusOK, models.ConfirmUserIDRecoveryResponse{
		Status:      "success",
		Username:    user.Username,
		Name:        user.Name,
		MaskedEmail: maskEmail(user.Email),
		Message:     "Your User ID has been recovered. Use it to sign in.",
	})
}
