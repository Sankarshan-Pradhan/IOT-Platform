package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"iot-backend/backend/models"
)

func TestRegisterMobileOTPValidationAttemptsResendAndWebhook(t *testing.T) {
	api := NewAPIHandler(nil, "test_admin_key")

	// 1. Reject weak password and invalid mobile
	weakBody, _ := json.Marshal(models.RegisterRequest{
		Name:     "Test Operator",
		Mobile:   "123",
		Email:    "op@example.com",
		Username: "op_weak",
		Password: "abc",
	})
	weakRec := httptest.NewRecorder()
	api.Register(weakRec, httptest.NewRequest("POST", "/api/v1/auth/register", bytes.NewBuffer(weakBody)))
	if weakRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid mobile/password, got %d", weakRec.Code)
	}

	// 2. Successful registration OTP dispatch via SMS_WEBHOOK_URL
	var capturedWebhookPayload map[string]interface{}
	smsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&capturedWebhookPayload)
		w.WriteHeader(http.StatusOK)
	}))
	defer smsSrv.Close()
	t.Setenv("SMS_WEBHOOK_URL", smsSrv.URL)

	regBody, _ := json.Marshal(models.RegisterRequest{
		Name:     "Jane Telemetry",
		Mobile:   "+1 (555) 234-5678",
		Email:    "jane@example.com",
		Username: "jane_tel",
		Password: "StrongPass1",
	})
	regRec := httptest.NewRecorder()
	api.Register(regRec, httptest.NewRequest("POST", "/api/v1/auth/register", bytes.NewBuffer(regBody)))
	if regRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted, got %d: %s", regRec.Code, regRec.Body.String())
	}

	var ch models.RegisterOTPChallengeResponse
	_ = json.Unmarshal(regRec.Body.Bytes(), &ch)
	if ch.DeliveryMode != "webhook" || ch.DevOTP != "" {
		t.Fatalf("expected webhook delivery without dev_otp, got mode=%q dev_otp=%q", ch.DeliveryMode, ch.DevOTP)
	}
	otpSent, _ := capturedWebhookPayload["code"].(string)
	if len(otpSent) != 6 || capturedWebhookPayload["to"] != "+15552345678" {
		t.Fatalf("unexpected SMS webhook payload: %+v", capturedWebhookPayload)
	}

	// 3. Resend before cooldown must return 429
	resendBody, _ := json.Marshal(models.ResendRegisterOTPRequest{ChallengeID: ch.ChallengeID})
	earlyResendRec := httptest.NewRecorder()
	api.ResendRegisterOTP(earlyResendRec, httptest.NewRequest("POST", "/api/v1/auth/register/resend-otp", bytes.NewBuffer(resendBody)))
	if earlyResendRec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 during resend cooldown, got %d", earlyResendRec.Code)
	}

	// 4. Exhaust max attempts with wrong OTP
	for i := 0; i < otpMaxAttempts; i++ {
		badOTP := "000000"
		if badOTP == otpSent {
			badOTP = "999999"
		}
		vBody, _ := json.Marshal(models.VerifyRegisterOTPRequest{ChallengeID: ch.ChallengeID, OTP: badOTP})
		vRec := httptest.NewRecorder()
		api.VerifyRegisterOTP(vRec, httptest.NewRequest("POST", "/api/v1/auth/register/verify-otp", bytes.NewBuffer(vBody)))
		if i < otpMaxAttempts-1 && vRec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: expected 401, got %d", i+1, vRec.Code)
		}
		if i == otpMaxAttempts-1 && vRec.Code != http.StatusTooManyRequests {
			t.Fatalf("final attempt: expected 429 lockout, got %d", vRec.Code)
		}
	}

	// 5. Simulate cooldown elapsed -> resend fresh OTP -> verify -> success
	api.mu.Lock()
	api.memRegOTPs[ch.ChallengeID].ResendAvailableAt = time.Now().UTC().Add(-1 * time.Second)
	api.mu.Unlock()

	okResendRec := httptest.NewRecorder()
	api.ResendRegisterOTP(okResendRec, httptest.NewRequest("POST", "/api/v1/auth/register/resend-otp", bytes.NewBuffer(resendBody)))
	if okResendRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid resend, got %d: %s", okResendRec.Code, okResendRec.Body.String())
	}
	newOTP, _ := capturedWebhookPayload["code"].(string)

	verifyBody, _ := json.Marshal(models.VerifyRegisterOTPRequest{ChallengeID: ch.ChallengeID, OTP: newOTP})
	verifyRec := httptest.NewRecorder()
	api.VerifyRegisterOTP(verifyRec, httptest.NewRequest("POST", "/api/v1/auth/register/verify-otp", bytes.NewBuffer(verifyBody)))
	if verifyRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 after valid resent OTP, got %d: %s", verifyRec.Code, verifyRec.Body.String())
	}

	// 6. Duplicate mobile number registration must fail with 409 Conflict
	dupBody, _ := json.Marshal(models.RegisterRequest{
		Name:     "Another User",
		Mobile:   "+15552345678",
		Email:    "other@example.com",
		Username: "other_user",
		Password: "StrongPass1",
	})
	dupRec := httptest.NewRecorder()
	api.Register(dupRec, httptest.NewRequest("POST", "/api/v1/auth/register", bytes.NewBuffer(dupBody)))
	if dupRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on duplicate mobile number, got %d", dupRec.Code)
	}
}

func TestRefreshTokenRotationReuseDetectionAndLogout(t *testing.T) {
	api := NewAPIHandler(nil, "test_admin_key")
	_, user := registerTestOperator(t, api, "rot_user", "rot@example.com", "StrongPass1")

	// Login to get initial refresh cookie + access token
	loginBody, _ := json.Marshal(models.LoginRequest{Username: user.Username, Password: "StrongPass1", RememberMe: true})
	loginRec := httptest.NewRecorder()
	api.Login(loginRec, httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewBuffer(loginBody)))
	if loginRec.Code != http.StatusOK {
		t.Fatalf("expected 200 login, got %d", loginRec.Code)
	}
	var loginRes models.LoginResponse
	_ = json.Unmarshal(loginRec.Body.Bytes(), &loginRes)

	// Confirm cookie was set
	cookies := loginRec.Result().Cookies()
	var initialCookie *http.Cookie
	for _, c := range cookies {
		if c.Name == refreshCookieName {
			initialCookie = c
		}
	}
	if initialCookie == nil || !initialCookie.HttpOnly {
		t.Fatalf("expected HttpOnly %s cookie on login", refreshCookieName)
	}

	// 1. Rotate refresh token using cookie
	refreshReq := httptest.NewRequest("POST", "/api/v1/auth/refresh", nil)
	refreshReq.AddCookie(initialCookie)
	refreshRec := httptest.NewRecorder()
	api.RefreshSession(refreshRec, refreshReq)
	if refreshRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on refresh rotation, got %d: %s", refreshRec.Code, refreshRec.Body.String())
	}
	var rotatedRes models.LoginResponse
	_ = json.Unmarshal(refreshRec.Body.Bytes(), &rotatedRes)
	if rotatedRes.RefreshToken == "" || rotatedRes.RefreshToken == loginRes.RefreshToken {
		t.Fatalf("expected rotated refresh token to differ from initial token")
	}

	// 2. Replay the OLD already-rotated refresh token -> triggers family revocation
	replayReq := httptest.NewRequest("POST", "/api/v1/auth/refresh", nil)
	replayReq.AddCookie(initialCookie)
	replayRec := httptest.NewRecorder()
	api.RefreshSession(replayRec, replayReq)
	if replayRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on refresh token reuse, got %d", replayRec.Code)
	}

	// 3. Even the newer child token in the same family must now be revoked!
	childReq := httptest.NewRequest("POST", "/api/v1/auth/refresh", strings.NewReader(`{"refresh_token":"`+rotatedRes.RefreshToken+`"}`))
	childRec := httptest.NewRecorder()
	api.RefreshSession(childRec, childReq)
	if childRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for child token after family revocation, got %d", childRec.Code)
	}

	// 4. Logout revokes JWT JTI immediately
	loginRec2 := httptest.NewRecorder()
	api.Login(loginRec2, httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewBuffer(loginBody)))
	var res2 models.LoginResponse
	_ = json.Unmarshal(loginRec2.Body.Bytes(), &res2)

	logoutReq := httptest.NewRequest("POST", "/api/v1/auth/logout", nil)
	logoutReq.Header.Set("Authorization", "Bearer "+res2.Token)
	logoutRec := httptest.NewRecorder()
	api.Logout(logoutRec, logoutReq)
	if logoutRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on logout, got %d", logoutRec.Code)
	}

	meReq := httptest.NewRequest("GET", "/api/v1/auth/me", nil)
	meReq.Header.Set("Authorization", "Bearer "+res2.Token)
	meRec := httptest.NewRecorder()
	api.GetMe(meRec, meReq)
	if meRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected revoked JWT to be rejected with 401 after logout, got %d", meRec.Code)
	}
}

func TestBruteForceAccountLockoutAndChangePassword(t *testing.T) {
	api := NewAPIHandler(nil, "test_admin_key")
	_, user := registerTestOperator(t, api, "lock_user", "lock@example.com", "StrongPass1")

	// 5 wrong passwords lock account
	for i := 0; i < maxFailedLoginAttempts; i++ {
		badBody, _ := json.Marshal(models.LoginRequest{Username: user.Username, Password: "WrongPassword1"})
		rec := httptest.NewRecorder()
		api.Login(rec, httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewBuffer(badBody)))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: expected 401, got %d", i+1, rec.Code)
		}
	}

	// 6th attempt even with CORRECT password returns 423 Locked
	goodBody, _ := json.Marshal(models.LoginRequest{Username: user.Username, Password: "StrongPass1"})
	lockedRec := httptest.NewRecorder()
	api.Login(lockedRec, httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewBuffer(goodBody)))
	if lockedRec.Code != http.StatusLocked {
		t.Fatalf("expected 423 Locked after max failed attempts, got %d: %s", lockedRec.Code, lockedRec.Body.String())
	}

	// Clear lock and test ChangePassword invalidating old session
	api.mu.Lock()
	u := api.memUsers[user.ID]
	u.LockedUntil = nil
	u.FailedAttempts = 0
	api.memUsers[user.ID] = u
	api.mu.Unlock()

	loginRec := httptest.NewRecorder()
	api.Login(loginRec, httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewBuffer(goodBody)))
	var loginRes models.LoginResponse
	_ = json.Unmarshal(loginRec.Body.Bytes(), &loginRes)

	cpBody, _ := json.Marshal(models.ChangePasswordRequest{
		CurrentPassword: "StrongPass1",
		NewPassword:     "NewStrongPass2",
	})
	cpReq := httptest.NewRequest("POST", "/api/v1/auth/change-password", bytes.NewBuffer(cpBody))
	cpReq.Header.Set("Authorization", "Bearer "+loginRes.Token)
	cpRec := httptest.NewRecorder()
	api.ChangePassword(cpRec, cpReq)
	if cpRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on ChangePassword, got %d: %s", cpRec.Code, cpRec.Body.String())
	}

	// Old token must now be invalid
	oldMeReq := httptest.NewRequest("GET", "/api/v1/auth/me", nil)
	oldMeReq.Header.Set("Authorization", "Bearer "+loginRes.Token)
	oldMeRec := httptest.NewRecorder()
	api.GetMe(oldMeRec, oldMeReq)
	if oldMeRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for pre-password-change JWT, got %d", oldMeRec.Code)
	}
}

func TestSSETicketSingleUseAndAdminSuspension(t *testing.T) {
	api := NewAPIHandler(nil, "test_admin_key")
	userJWT, user := registerTestOperator(t, api, "sse_user", "sse@example.com", "StrongPass1")

	// 1. Issue single-use SSE ticket
	tReq := httptest.NewRequest("POST", "/api/v1/auth/sse-ticket", nil)
	tReq.Header.Set("Authorization", "Bearer "+userJWT)
	tRec := httptest.NewRecorder()
	api.IssueSSETicket(tRec, tReq)
	if tRec.Code != http.StatusOK {
		t.Fatalf("expected 200 issuing SSE ticket, got %d", tRec.Code)
	}
	var ticketRes map[string]interface{}
	_ = json.Unmarshal(tRec.Body.Bytes(), &ticketRes)
	ticket, _ := ticketRes["ticket"].(string)
	if ticket == "" {
		t.Fatalf("expected non-empty SSE ticket")
	}

	// First use succeeds
	req1 := httptest.NewRequest("GET", "/api/v1/telemetry/stream?ticket="+ticket, nil)
	if caller := api.getCaller(req1); caller == nil || caller.UserID != user.ID {
		t.Fatalf("expected single-use SSE ticket to authenticate user %s", user.ID)
	}
	// Second use fails
	req2 := httptest.NewRequest("GET", "/api/v1/telemetry/stream?ticket="+ticket, nil)
	if caller := api.getCaller(req2); caller != nil {
		t.Fatalf("expected consumed SSE ticket to be rejected on second use")
	}

	// 2. Admin suspends user -> active JWT immediately fails and login returns 403
	adminLoginBody, _ := json.Marshal(models.LoginRequest{Username: api.AdminUsername, Password: api.AdminPassword})
	adminLoginRec := httptest.NewRecorder()
	api.Login(adminLoginRec, httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewBuffer(adminLoginBody)))
	var adminRes models.LoginResponse
	_ = json.Unmarshal(adminLoginRec.Body.Bytes(), &adminRes)

	suspReq := httptest.NewRequest("PATCH", "/api/v1/users/"+user.ID+"/status", strings.NewReader(`{"status":"suspended"}`))
	suspReq.SetPathValue("id", user.ID)
	suspReq.Header.Set("Authorization", "Bearer "+adminRes.Token)
	suspRec := httptest.NewRecorder()
	api.AdminUpdateUserStatus(suspRec, suspReq)
	if suspRec.Code != http.StatusOK {
		t.Fatalf("expected 200 suspending user, got %d: %s", suspRec.Code, suspRec.Body.String())
	}

	// Suspended user JWT rejected
	meReq := httptest.NewRequest("GET", "/api/v1/auth/me", nil)
	meReq.Header.Set("Authorization", "Bearer "+userJWT)
	meRec := httptest.NewRecorder()
	api.GetMe(meRec, meReq)
	if meRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for suspended user's JWT, got %d", meRec.Code)
	}

	// Suspended user login rejected with 403
	uLoginBody, _ := json.Marshal(models.LoginRequest{Username: user.Username, Password: "StrongPass1"})
	uLoginRec := httptest.NewRecorder()
	api.Login(uLoginRec, httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewBuffer(uLoginBody)))
	if uLoginRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for suspended user login, got %d", uLoginRec.Code)
	}

	// Admin audit endpoint returns recorded events
	auditReq := httptest.NewRequest("GET", "/api/v1/auth/audit", nil)
	auditReq.Header.Set("Authorization", "Bearer "+adminRes.Token)
	auditRec := httptest.NewRecorder()
	api.GetAuthAuditLogs(auditRec, auditReq)
	if auditRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for GetAuthAuditLogs, got %d", auditRec.Code)
	}
	var auditRes struct {
		Count int `json:"count"`
	}
	_ = json.Unmarshal(auditRec.Body.Bytes(), &auditRes)
	if auditRes.Count == 0 {
		t.Fatalf("expected auth audit events to be recorded")
	}
}

func TestPasswordResetViaMobileOTP(t *testing.T) {
	api := NewAPIHandler(nil, "test_admin_key")
	oldJWT, user := registerTestOperator(t, api, "reset_user", "reset_user@example.com", "OldPass123")

	// 1. Unknown user returns 404, root system admin returns 403
	unknownRec := httptest.NewRecorder()
	api.RequestPasswordReset(unknownRec, httptest.NewRequest("POST", "/api/v1/auth/password-reset/request", strings.NewReader(`{"identifier":"nobody_here"}`)))
	if unknownRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown user, got %d", unknownRec.Code)
	}

	rootRec := httptest.NewRecorder()
	api.RequestPasswordReset(rootRec, httptest.NewRequest("POST", "/api/v1/auth/password-reset/request", strings.NewReader(`{"identifier":"admin"}`)))
	if rootRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for root admin password reset, got %d", rootRec.Code)
	}

	// 2. Request password reset by mobile number
	reqBody, _ := json.Marshal(models.RequestPasswordResetRequest{Identifier: user.Mobile})
	reqRec := httptest.NewRecorder()
	api.RequestPasswordReset(reqRec, httptest.NewRequest("POST", "/api/v1/auth/password-reset/request", bytes.NewBuffer(reqBody)))
	if reqRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted on password reset request, got %d: %s", reqRec.Code, reqRec.Body.String())
	}
	var ch models.RegisterOTPChallengeResponse
	_ = json.Unmarshal(reqRec.Body.Bytes(), &ch)
	if !ch.OTPRequired || ch.ChallengeID == "" || len(ch.DevOTP) != 6 {
		t.Fatalf("unexpected password reset challenge: %+v", ch)
	}

	// 3. Resend before cooldown fails (429), wrong OTP fails (401), weak password fails (400)
	earlyResendRec := httptest.NewRecorder()
	api.ResendPasswordResetOTP(earlyResendRec, httptest.NewRequest("POST", "/api/v1/auth/password-reset/resend-otp", strings.NewReader(`{"challenge_id":"`+ch.ChallengeID+`"}`)))
	if earlyResendRec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 during reset resend cooldown, got %d", earlyResendRec.Code)
	}

	badOTP := "000000"
	if badOTP == ch.DevOTP {
		badOTP = "999999"
	}
	wrongBody, _ := json.Marshal(models.ConfirmPasswordResetRequest{
		ChallengeID: ch.ChallengeID,
		OTP:         badOTP,
		NewPassword: "NewStrongPass9",
	})
	wrongRec := httptest.NewRecorder()
	api.ConfirmPasswordReset(wrongRec, httptest.NewRequest("POST", "/api/v1/auth/password-reset/confirm", bytes.NewBuffer(wrongBody)))
	if wrongRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on wrong reset OTP, got %d", wrongRec.Code)
	}

	weakBody, _ := json.Marshal(models.ConfirmPasswordResetRequest{
		ChallengeID: ch.ChallengeID,
		OTP:         ch.DevOTP,
		NewPassword: "weak",
	})
	weakRec := httptest.NewRecorder()
	api.ConfirmPasswordReset(weakRec, httptest.NewRequest("POST", "/api/v1/auth/password-reset/confirm", bytes.NewBuffer(weakBody)))
	if weakRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on weak new password, got %d", weakRec.Code)
	}

	// 4. Confirm password reset with valid OTP & strong password
	confirmBody, _ := json.Marshal(models.ConfirmPasswordResetRequest{
		ChallengeID: ch.ChallengeID,
		OTP:         ch.DevOTP,
		NewPassword: "NewStrongPass9",
	})
	confirmRec := httptest.NewRecorder()
	api.ConfirmPasswordReset(confirmRec, httptest.NewRequest("POST", "/api/v1/auth/password-reset/confirm", bytes.NewBuffer(confirmBody)))
	if confirmRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on password reset confirm, got %d: %s", confirmRec.Code, confirmRec.Body.String())
	}

	// 5. Reusing same challenge fails with 409 Conflict
	reuseRec := httptest.NewRecorder()
	api.ConfirmPasswordReset(reuseRec, httptest.NewRequest("POST", "/api/v1/auth/password-reset/confirm", bytes.NewBuffer(confirmBody)))
	if reuseRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on reused password reset challenge, got %d", reuseRec.Code)
	}

	// 6. Old JWT is invalidated across sessions
	oldMeReq := httptest.NewRequest("GET", "/api/v1/auth/me", nil)
	oldMeReq.Header.Set("Authorization", "Bearer "+oldJWT)
	oldMeRec := httptest.NewRecorder()
	api.GetMe(oldMeRec, oldMeReq)
	if oldMeRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected old JWT to be rejected after password reset, got %d", oldMeRec.Code)
	}

	// 7. Old password fails, new password succeeds
	oldLoginBody, _ := json.Marshal(models.LoginRequest{Username: user.Username, Password: "OldPass123"})
	oldLoginRec := httptest.NewRecorder()
	api.Login(oldLoginRec, httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewBuffer(oldLoginBody)))
	if oldLoginRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected old password to fail after reset, got %d", oldLoginRec.Code)
	}

	newLoginBody, _ := json.Marshal(models.LoginRequest{Username: user.Username, Password: "NewStrongPass9"})
	newLoginRec := httptest.NewRecorder()
	api.Login(newLoginRec, httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewBuffer(newLoginBody)))
	if newLoginRec.Code != http.StatusOK {
		t.Fatalf("expected new password login to succeed, got %d: %s", newLoginRec.Code, newLoginRec.Body.String())
	}
}

func TestUserIDRecoveryViaMobileOTP(t *testing.T) {
	api := NewAPIHandler(nil, "test_admin_key")
	activeJWT, user := registerTestOperator(t, api, "recover_op", "recover_op@example.com", "StrongPass1")

	// 1. Empty identifier returns 400; unknown identifier or raw username returns 404; root admin returns 403
	emptyRec := httptest.NewRecorder()
	api.RequestUserIDRecovery(emptyRec, httptest.NewRequest("POST", "/api/v1/auth/user-id-recovery/request", strings.NewReader(`{"identifier":"  "}`)))
	if emptyRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty identifier, got %d", emptyRec.Code)
	}

	unknownRec := httptest.NewRecorder()
	api.RequestUserIDRecovery(unknownRec, httptest.NewRequest("POST", "/api/v1/auth/user-id-recovery/request", strings.NewReader(`{"identifier":"missing@example.com"}`)))
	if unknownRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown email, got %d", unknownRec.Code)
	}

	usernameRec := httptest.NewRecorder()
	api.RequestUserIDRecovery(usernameRec, httptest.NewRequest("POST", "/api/v1/auth/user-id-recovery/request", strings.NewReader(`{"identifier":"`+user.Username+`"}`)))
	if usernameRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 when passing username instead of email/mobile, got %d", usernameRec.Code)
	}

	rootEmailRec := httptest.NewRecorder()
	api.RequestUserIDRecovery(rootEmailRec, httptest.NewRequest("POST", "/api/v1/auth/user-id-recovery/request", strings.NewReader(`{"identifier":"admin@iot-platform.local"}`)))
	if rootEmailRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for root admin email recovery, got %d", rootEmailRec.Code)
	}

	rootMobileRec := httptest.NewRecorder()
	api.RequestUserIDRecovery(rootMobileRec, httptest.NewRequest("POST", "/api/v1/auth/user-id-recovery/request", strings.NewReader(`{"identifier":"+15550100"}`)))
	if rootMobileRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for root admin mobile recovery, got %d", rootMobileRec.Code)
	}

	// 2. Request recovery via uppercase email
	reqBody, _ := json.Marshal(models.RequestUserIDRecoveryRequest{Identifier: "RECOVER_OP@EXAMPLE.COM"})
	reqRec := httptest.NewRecorder()
	api.RequestUserIDRecovery(reqRec, httptest.NewRequest("POST", "/api/v1/auth/user-id-recovery/request", bytes.NewBuffer(reqBody)))
	if reqRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted on User ID recovery request, got %d: %s", reqRec.Code, reqRec.Body.String())
	}
	var ch models.RegisterOTPChallengeResponse
	_ = json.Unmarshal(reqRec.Body.Bytes(), &ch)
	if !ch.OTPRequired || !strings.HasPrefix(ch.ChallengeID, "uid_") || len(ch.DevOTP) != 6 {
		t.Fatalf("unexpected User ID recovery challenge: %+v", ch)
	}

	// 3. Cross-flow challenge isolation: uid_ challenge must NOT work on password-reset confirm
	crossRec := httptest.NewRecorder()
	crossBody, _ := json.Marshal(models.ConfirmPasswordResetRequest{
		ChallengeID: ch.ChallengeID,
		OTP:         ch.DevOTP,
		NewPassword: "NewStrongPass9",
	})
	api.ConfirmPasswordReset(crossRec, httptest.NewRequest("POST", "/api/v1/auth/password-reset/confirm", bytes.NewBuffer(crossBody)))
	if crossRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-flow challenge replay, got %d", crossRec.Code)
	}

	// 4. Resend before cooldown fails (429), wrong OTP fails (401)
	earlyResendRec := httptest.NewRecorder()
	api.ResendUserIDRecoveryOTP(earlyResendRec, httptest.NewRequest("POST", "/api/v1/auth/user-id-recovery/resend-otp", strings.NewReader(`{"challenge_id":"`+ch.ChallengeID+`"}`)))
	if earlyResendRec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 during recovery resend cooldown, got %d", earlyResendRec.Code)
	}

	badOTP := "000000"
	if badOTP == ch.DevOTP {
		badOTP = "999999"
	}
	wrongBody, _ := json.Marshal(models.ConfirmUserIDRecoveryRequest{ChallengeID: ch.ChallengeID, OTP: badOTP})
	wrongRec := httptest.NewRecorder()
	api.ConfirmUserIDRecovery(wrongRec, httptest.NewRequest("POST", "/api/v1/auth/user-id-recovery/confirm", bytes.NewBuffer(wrongBody)))
	if wrongRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on wrong recovery OTP, got %d", wrongRec.Code)
	}

	// 5. Simulate cooldown elapsed -> resend fresh OTP -> confirm reveals username & masked email
	api.mu.Lock()
	api.memUserIDRecoveryOTPs[ch.ChallengeID].ResendAvailableAt = time.Now().UTC().Add(-1 * time.Second)
	api.mu.Unlock()

	resendRec := httptest.NewRecorder()
	api.ResendUserIDRecoveryOTP(resendRec, httptest.NewRequest("POST", "/api/v1/auth/user-id-recovery/resend-otp", strings.NewReader(`{"challenge_id":"`+ch.ChallengeID+`"}`)))
	if resendRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on recovery OTP resend, got %d: %s", resendRec.Code, resendRec.Body.String())
	}
	var resentCh models.RegisterOTPChallengeResponse
	_ = json.Unmarshal(resendRec.Body.Bytes(), &resentCh)
	if len(resentCh.DevOTP) != 6 {
		t.Fatalf("expected fresh 6-digit dev OTP on resend, got %+v", resentCh)
	}

	confirmBody, _ := json.Marshal(models.ConfirmUserIDRecoveryRequest{
		ChallengeID: ch.ChallengeID,
		OTP:         resentCh.DevOTP,
	})
	confirmRec := httptest.NewRecorder()
	api.ConfirmUserIDRecovery(confirmRec, httptest.NewRequest("POST", "/api/v1/auth/user-id-recovery/confirm", bytes.NewBuffer(confirmBody)))
	if confirmRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on User ID recovery confirm, got %d: %s", confirmRec.Code, confirmRec.Body.String())
	}
	var res models.ConfirmUserIDRecoveryResponse
	_ = json.Unmarshal(confirmRec.Body.Bytes(), &res)
	if res.Username != user.Username || res.MaskedEmail != "re***@example.com" {
		t.Fatalf("unexpected recovery response: %+v", res)
	}

	// 6. Reusing the same challenge fails with 409 Conflict
	reuseRec := httptest.NewRecorder()
	api.ConfirmUserIDRecovery(reuseRec, httptest.NewRequest("POST", "/api/v1/auth/user-id-recovery/confirm", bytes.NewBuffer(confirmBody)))
	if reuseRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on reused recovery challenge, got %d", reuseRec.Code)
	}

	// 7. Existing active JWT remains valid (User ID recovery does not revoke sessions)
	meReq := httptest.NewRequest("GET", "/api/v1/auth/me", nil)
	meReq.Header.Set("Authorization", "Bearer "+activeJWT)
	meRec := httptest.NewRecorder()
	api.GetMe(meRec, meReq)
	if meRec.Code != http.StatusOK {
		t.Fatalf("expected active JWT to stay valid after User ID recovery, got %d", meRec.Code)
	}

	// 8. Request recovery by mobile number (with formatting) also succeeds
	mobReqBody, _ := json.Marshal(models.RequestUserIDRecoveryRequest{Identifier: user.Mobile})
	mobReqRec := httptest.NewRecorder()
	api.RequestUserIDRecovery(mobReqRec, httptest.NewRequest("POST", "/api/v1/auth/user-id-recovery/request", bytes.NewBuffer(mobReqBody)))
	if mobReqRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 on User ID recovery by mobile, got %d: %s", mobReqRec.Code, mobReqRec.Body.String())
	}

	// 9. Suspended account is rejected with 403 Forbidden
	api.mu.Lock()
	u := api.memUsers[user.ID]
	u.Status = "suspended"
	api.memUsers[user.ID] = u
	api.mu.Unlock()

	suspRec := httptest.NewRecorder()
	api.RequestUserIDRecovery(suspRec, httptest.NewRequest("POST", "/api/v1/auth/user-id-recovery/request", bytes.NewBuffer(reqBody)))
	if suspRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for suspended user recovery request, got %d", suspRec.Code)
	}
}
