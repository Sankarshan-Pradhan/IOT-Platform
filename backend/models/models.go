package models

import (
	"encoding/json"
	"time"
)

// Tenant represents an organizational workspace
type Tenant struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Slug        string    `json:"slug"`
	Description string    `json:"description,omitempty"`
	OwnerID     string    `json:"owner_id,omitempty"`
	OwnerName   string    `json:"owner_name,omitempty"`
	OwnerEmail  string    `json:"owner_email,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Channel represents a logical telemetry group or topic partition within a tenant
type Channel struct {
	ID           string    `json:"id"`
	TenantID     string    `json:"tenant_id"`
	Name         string    `json:"name"`
	Group        string    `json:"group"`
	Topic        string    `json:"topic"`
	Description  string    `json:"description,omitempty"`
	DevicesCount int       `json:"devices_count"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// Device represents an IoT device in the registry
type Device struct {
	ID              string          `json:"id"`
	TenantID        string          `json:"tenant_id"`
	ChannelID       string          `json:"channel_id,omitempty"`
	DeviceID        string          `json:"device_id"`
	Name            string          `json:"name"`
	DeviceType      string          `json:"device_type"`
	Status          string          `json:"status"`
	AuthMode        string          `json:"auth_mode,omitempty"`
	AuthToken       string          `json:"auth_token,omitempty"`
	AuthTokenHash   string          `json:"-"`
	AuthTokenEnc    string          `json:"-"`
	CertFingerprint string          `json:"cert_fingerprint,omitempty"`
	CertExpiresAt   *time.Time      `json:"cert_expires_at,omitempty"`
	RevokedAt       *time.Time      `json:"revoked_at,omitempty"`
	RevokedReason   string          `json:"revoked_reason,omitempty"`
	FirmwareVersion string          `json:"firmware_version,omitempty"`
	Metadata        json.RawMessage `json:"metadata"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
}

// ProvisioningToken represents a single-use or batch bootstrap token used to claim devices into a workspace
type ProvisioningToken struct {
	ID           string    `json:"id"`
	TokenHash    string    `json:"-"`
	TokenPrefix  string    `json:"token_prefix"`
	TenantID     string    `json:"tenant_id"`
	ChannelID    string    `json:"channel_id,omitempty"`
	DeviceType   string    `json:"device_type"`
	NamePrefix   string    `json:"name_prefix,omitempty"`
	MaxUses      int       `json:"max_uses"`
	UsesCount    int       `json:"uses_count"`
	AllowReclaim bool      `json:"allow_reclaim"`
	RequireMTLS  bool      `json:"require_mtls"`
	ExpiresAt    time.Time `json:"expires_at"`
	CreatedBy    string    `json:"created_by,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

// ClaimDeviceRequest represents a device bootstrap/claim request from hardware
type ClaimDeviceRequest struct {
	ClaimToken      string `json:"claim_token"`
	HardwareID      string `json:"hardware_id,omitempty"`
	DeviceID        string `json:"device_id,omitempty"`
	Name            string `json:"name,omitempty"`
	DeviceType      string `json:"device_type,omitempty"`
	FirmwareVersion string `json:"firmware_version,omitempty"`
	CSRPEM          string `json:"csr_pem,omitempty"`
}

// DeviceCertificate represents an X.509 client certificate issued by the internal Device CA for mTLS auth
type DeviceCertificate struct {
	ID                string     `json:"id"`
	TenantID          string     `json:"tenant_id"`
	DeviceID          string     `json:"device_id"`
	SerialNumber      string     `json:"serial_number"`
	FingerprintSHA256 string     `json:"fingerprint_sha256"`
	SubjectCN         string     `json:"subject_cn"`
	CertPEM           string     `json:"cert_pem,omitempty"`
	Status            string     `json:"status"`
	RevokedReason     string     `json:"revoked_reason,omitempty"`
	NotBefore         time.Time  `json:"not_before"`
	NotAfter          time.Time  `json:"not_after"`
	RevokedAt         *time.Time `json:"revoked_at,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
}

// ProvisioningAuditEvent captures immutable security events during device provisioning and cert lifecycle
type ProvisioningAuditEvent struct {
	ID         string          `json:"id"`
	TenantID   string          `json:"tenant_id,omitempty"`
	DeviceID   string          `json:"device_id,omitempty"`
	EventType  string          `json:"event_type"`
	Actor      string          `json:"actor,omitempty"`
	ClientIP   string          `json:"client_ip,omitempty"`
	HardwareID string          `json:"hardware_id,omitempty"`
	Details    json.RawMessage `json:"details"`
	CreatedAt  time.Time       `json:"created_at"`
}

// Firmware represents an OTA firmware binary package for remote flashing
type Firmware struct {
	ID          string    `json:"id"`
	TenantID    string    `json:"tenant_id,omitempty"`
	Version     string    `json:"version"`
	DeviceType  string    `json:"device_type"`
	Filename    string    `json:"filename"`
	SizeBytes   int64     `json:"size_bytes"`
	ChecksumSHA string    `json:"checksum_sha"`
	Description string    `json:"description,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// TelemetryRecord represents a time-series telemetry row
type TelemetryRecord struct {
	Time      time.Time       `json:"time"`
	TenantID  string          `json:"tenant_id"`
	DeviceID  string          `json:"device_id"`
	Payload   json.RawMessage `json:"payload"`
	CreatedAt time.Time       `json:"created_at,omitempty"`
}

// LatestTelemetry represents the cached most recent telemetry snapshot
type LatestTelemetry struct {
	TenantID  string          `json:"tenant_id"`
	DeviceID  string          `json:"device_id"`
	Time      time.Time       `json:"time"`
	Payload   json.RawMessage `json:"payload"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// TelemetryIngestPayload is the incoming payload format for HTTP/MQTT ingestion
type TelemetryIngestPayload struct {
	TenantID  string          `json:"tenant_id,omitempty"`
	ChannelID string          `json:"channel_id,omitempty"`
	DeviceID  string          `json:"device_id,omitempty"`
	Time      *time.Time      `json:"time,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

// Rule defines a dynamic threshold guardrail
type Rule struct {
	ID          string    `json:"id"`
	TenantID    string    `json:"tenant_id"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	DeviceID    string    `json:"device_id,omitempty"`
	Field       string    `json:"field"`
	Operator    string    `json:"operator"` // ">", ">=", "<", "<=", "==", "!="
	Threshold   float64   `json:"threshold"`
	Severity    string    `json:"severity"` // "CRITICAL", "WARNING", "INFO"
	Enabled     bool      `json:"enabled"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Alarm represents an alarm triggered by a rule violation
type Alarm struct {
	ID           string     `json:"id"`
	TenantID     string     `json:"tenant_id"`
	RuleID       string     `json:"rule_id,omitempty"`
	DeviceID     string     `json:"device_id"`
	RuleName     string     `json:"rule_name"`
	Severity     string     `json:"severity"`
	Status       string     `json:"status"` // "OPEN", "ACKNOWLEDGED", "RESOLVED"
	TriggerValue float64    `json:"trigger_value"`
	Threshold    float64    `json:"threshold"`
	Message      string     `json:"message"`
	TriggeredAt  time.Time  `json:"triggered_at"`
	ResolvedAt   *time.Time `json:"resolved_at,omitempty"`
}

// User represents an authenticated platform user (or administrator)
type User struct {
	ID              string     `json:"id"`
	Username        string     `json:"username"`
	Name            string     `json:"name"`
	Email           string     `json:"email"`
	Mobile          string     `json:"mobile"`
	MobileVerified  bool       `json:"mobile_verified"`
	MobileVerifiedAt *time.Time `json:"mobile_verified_at,omitempty"`
	AuthProvider    string     `json:"auth_provider"` // "local" (and future "google")
	ProviderSubject string     `json:"-"`
	PasswordHash    string     `json:"-"`
	Role            string     `json:"role"`   // "admin" or "user"
	Status          string     `json:"status"` // "active" or "suspended"
	TokenVersion    int        `json:"-"`
	FailedAttempts  int        `json:"-"`
	LockedUntil     *time.Time `json:"locked_until,omitempty"`
	LastLoginAt     *time.Time `json:"last_login_at,omitempty"`
	WorkspacesCount int        `json:"workspaces_count"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// RegisterRequest payload for POST /api/v1/auth/register
type RegisterRequest struct {
	Name       string `json:"name"`
	Mobile     string `json:"mobile"`
	Email      string `json:"email"`
	Username   string `json:"username"`
	Password   string `json:"password"`
	RememberMe bool   `json:"remember_me,omitempty"`
}

// RegisterOTPChallengeResponse is returned when registration initiates mobile OTP verification
type RegisterOTPChallengeResponse struct {
	Status        string `json:"status"`
	OTPRequired   bool   `json:"otp_required"`
	ChallengeID   string `json:"challenge_id"`
	MaskedMobile  string `json:"masked_mobile"`
	ExpiresInSec  int    `json:"expires_in_sec"`
	ResendAfterSec int   `json:"resend_after_sec"`
	DeliveryMode  string `json:"delivery_mode"`
	DevOTP        string `json:"dev_otp,omitempty"`
	Message       string `json:"message"`
}

// VerifyRegisterOTPRequest payload for POST /api/v1/auth/register/verify-otp
type VerifyRegisterOTPRequest struct {
	ChallengeID string `json:"challenge_id"`
	OTP         string `json:"otp"`
	RememberMe  bool   `json:"remember_me,omitempty"`
}

// ResendRegisterOTPRequest payload for POST /api/v1/auth/register/resend-otp
type ResendRegisterOTPRequest struct {
	ChallengeID string `json:"challenge_id"`
}

// LoginRequest payload for POST /api/v1/auth/login
type LoginRequest struct {
	Username   string `json:"username"` // Accepts username or email
	Password   string `json:"password"`
	RememberMe bool   `json:"remember_me,omitempty"`
}

// LoginResponse response for POST /api/v1/auth/login, register/verify-otp, and refresh
type LoginResponse struct {
	Status       string    `json:"status"`
	Token        string    `json:"token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	SessionID    string    `json:"session_id,omitempty"`
	ExpiresAt    time.Time `json:"expires_at"`
	User         User      `json:"user"`
}

// RefreshSessionRequest payload for POST /api/v1/auth/refresh and logout
type RefreshSessionRequest struct {
	RefreshToken string `json:"refresh_token,omitempty"`
}

// ChangePasswordRequest payload for POST /api/v1/auth/change-password
type ChangePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

// RequestPasswordResetRequest payload for POST /api/v1/auth/password-reset/request
type RequestPasswordResetRequest struct {
	Identifier string `json:"identifier"` // Accepts username, email, or mobile number
}

// ConfirmPasswordResetRequest payload for POST /api/v1/auth/password-reset/confirm
type ConfirmPasswordResetRequest struct {
	ChallengeID string `json:"challenge_id"`
	OTP         string `json:"otp"`
	NewPassword string `json:"new_password"`
}

// ResendPasswordResetOTPRequest payload for POST /api/v1/auth/password-reset/resend-otp
type ResendPasswordResetOTPRequest struct {
	ChallengeID string `json:"challenge_id"`
}

// RequestUserIDRecoveryRequest payload for POST /api/v1/auth/user-id-recovery/request
type RequestUserIDRecoveryRequest struct {
	Identifier string `json:"identifier"` // Accepts registered email or mobile number
}

// ResendUserIDRecoveryOTPRequest payload for POST /api/v1/auth/user-id-recovery/resend-otp
type ResendUserIDRecoveryOTPRequest struct {
	ChallengeID string `json:"challenge_id"`
}

// ConfirmUserIDRecoveryRequest payload for POST /api/v1/auth/user-id-recovery/confirm
type ConfirmUserIDRecoveryRequest struct {
	ChallengeID string `json:"challenge_id"`
	OTP         string `json:"otp"`
}

// ConfirmUserIDRecoveryResponse response for POST /api/v1/auth/user-id-recovery/confirm
type ConfirmUserIDRecoveryResponse struct {
	Status      string `json:"status"`
	Username    string `json:"username"`
	Name        string `json:"name,omitempty"`
	MaskedEmail string `json:"masked_email,omitempty"`
	Message     string `json:"message"`
}

// GoogleExchangeRequest payload for POST /api/v1/auth/google/exchange
type GoogleExchangeRequest struct {
	Code string `json:"code"`
}

// GoogleTokenLoginRequest payload for POST /api/v1/auth/google/token
type GoogleTokenLoginRequest struct {
	IDToken    string `json:"id_token"`
	RememberMe bool   `json:"remember_me,omitempty"`
}

// UpdateProfileRequest payload for PATCH /api/v1/auth/me
type UpdateProfileRequest struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// UserSession represents an active refresh session for a user device/browser
type UserSession struct {
	ID         string     `json:"id"`
	FamilyID   string     `json:"-"`
	UserID     string     `json:"user_id"`
	TokenHash  string     `json:"-"`
	UserAgent  string     `json:"user_agent,omitempty"`
	ClientIP   string     `json:"client_ip,omitempty"`
	RememberMe bool       `json:"remember_me"`
	IsCurrent  bool       `json:"is_current,omitempty"`
	ExpiresAt  time.Time  `json:"expires_at"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
	RevokedReason string  `json:"revoked_reason,omitempty"`
	LastUsedAt time.Time  `json:"last_used_at"`
	CreatedAt  time.Time  `json:"created_at"`
}

// AuthAuditEvent captures immutable authentication security events
type AuthAuditEvent struct {
	ID        string          `json:"id"`
	UserID    string          `json:"user_id,omitempty"`
	Username  string          `json:"username,omitempty"`
	EventType string          `json:"event_type"`
	ClientIP  string          `json:"client_ip,omitempty"`
	UserAgent string          `json:"user_agent,omitempty"`
	Details   json.RawMessage `json:"details"`
	CreatedAt time.Time       `json:"created_at"`
}

// JWTClaims represents claims inside standard HS256 JWT
type JWTClaims struct {
	JTI          string `json:"jti,omitempty"`
	SID          string `json:"sid,omitempty"`
	Sub          string `json:"sub"` // User ID or username
	UserID       string `json:"user_id,omitempty"`
	Username     string `json:"username,omitempty"`
	Name         string `json:"name,omitempty"`
	Email        string `json:"email,omitempty"`
	Role         string `json:"role"`
	TokenVersion int    `json:"ver,omitempty"`
	TenantID     string `json:"tenant_id,omitempty"`
	Iss          string `json:"iss,omitempty"`
	Aud          string `json:"aud,omitempty"`
	Nbf          int64  `json:"nbf,omitempty"`
	Exp          int64  `json:"exp"`
	Iat          int64  `json:"iat"`
}

// DeviceCommand represents a downlink actuation command dispatched to a hardware device
type DeviceCommand struct {
	ID        string          `json:"id"`
	DeviceID  string          `json:"device_id"`
	TenantID  string          `json:"tenant_id,omitempty"`
	Action    string          `json:"action"` // e.g., "set_relay", "toggle_led", "set_interval", "reboot", "calibrate"
	Payload   json.RawMessage `json:"payload,omitempty"`
	Status    string          `json:"status"` // "PENDING", "SENT", "ACKNOWLEDGED", "FAILED"
	Response  string          `json:"response,omitempty"`
	SentAt    time.Time       `json:"sent_at"`
	AckAt     *time.Time      `json:"ack_at,omitempty"`
}
