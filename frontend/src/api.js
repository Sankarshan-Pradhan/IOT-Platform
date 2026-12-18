/**
 * API client for IoT Platform Backend
 * Supports both direct backend URL and Vite dev proxy (/api)
 * Uses short-lived JWT access tokens + HttpOnly rotating refresh sessions
 */

const API_BASE_URL = import.meta.env.VITE_API_URL || '';
const CREDENTIALS_MODE = API_BASE_URL ? 'include' : 'same-origin';

let refreshInFlight = null;

function getStoredToken() {
  return sessionStorage.getItem('iot_jwt_token') || localStorage.getItem('iot_jwt_token');
}

function getStoredRefreshToken() {
  return sessionStorage.getItem('iot_refresh_token') || localStorage.getItem('iot_refresh_token');
}

export function clearStoredAuth() {
  sessionStorage.removeItem('iot_jwt_token');
  sessionStorage.removeItem('iot_refresh_token');
  sessionStorage.removeItem('iot_user');
  sessionStorage.removeItem('iot_session_id');
  localStorage.removeItem('iot_jwt_token');
  localStorage.removeItem('iot_refresh_token');
  localStorage.removeItem('iot_user');
  localStorage.removeItem('iot_session_id');
  localStorage.removeItem('iot_remember_me');
}

export function persistSession(data, rememberMe = null) {
  if (!data || !data.token) return;
  const shouldRemember = rememberMe !== null
    ? Boolean(rememberMe)
    : localStorage.getItem('iot_remember_me') === '1';

  sessionStorage.setItem('iot_jwt_token', data.token);
  if (data.user) {
    sessionStorage.setItem('iot_user', JSON.stringify(data.user));
  }
  if (data.session_id) {
    sessionStorage.setItem('iot_session_id', data.session_id);
  }
  if (data.refresh_token && API_BASE_URL) {
    sessionStorage.setItem('iot_refresh_token', data.refresh_token);
  }

  if (shouldRemember) {
    localStorage.setItem('iot_remember_me', '1');
    localStorage.setItem('iot_jwt_token', data.token);
    if (data.user) localStorage.setItem('iot_user', JSON.stringify(data.user));
    if (data.session_id) localStorage.setItem('iot_session_id', data.session_id);
    if (data.refresh_token && API_BASE_URL) {
      localStorage.setItem('iot_refresh_token', data.refresh_token);
    }
  } else {
    localStorage.removeItem('iot_remember_me');
    localStorage.removeItem('iot_jwt_token');
    localStorage.removeItem('iot_refresh_token');
    localStorage.removeItem('iot_user');
    localStorage.removeItem('iot_session_id');
  }
}

export function updateStoredUser(user) {
  if (!user) return;
  const serialized = JSON.stringify(user);
  sessionStorage.setItem('iot_user', serialized);
  if (localStorage.getItem('iot_remember_me') === '1') {
    localStorage.setItem('iot_user', serialized);
  }
}

function getAuthHeaders(isFormData = false) {
  const token = getStoredToken();
  const apiKey = localStorage.getItem('iot_api_key');
  const headers = isFormData ? {} : { 'Content-Type': 'application/json' };
  if (token) {
    headers['Authorization'] = `Bearer ${token}`;
  } else if (apiKey) {
    headers['X-API-Key'] = apiKey;
  }
  return headers;
}

export async function refreshSession() {
  if (refreshInFlight) {
    return refreshInFlight;
  }

  refreshInFlight = (async () => {
    try {
      const storedRefresh = getStoredRefreshToken();
      const res = await fetch(`${API_BASE_URL}/api/v1/auth/refresh`, {
        method: 'POST',
        credentials: CREDENTIALS_MODE,
        headers: { 'Content-Type': 'application/json' },
        body: storedRefresh ? JSON.stringify({ refresh_token: storedRefresh }) : '{}',
      });
      if (!res.ok) {
        return null;
      }
      const data = await res.json();
      if (data && data.token) {
        persistSession(data);
        return data;
      }
      return null;
    } catch {
      return null;
    } finally {
      refreshInFlight = null;
    }
  })();

  return refreshInFlight;
}

async function authFetch(url, options = {}) {
  const isFormData = typeof FormData !== 'undefined' && options.body instanceof FormData;
  const mergedHeaders = {
    ...getAuthHeaders(isFormData),
    ...(options.headers || {}),
  };

  let res = await fetch(url, {
    ...options,
    credentials: CREDENTIALS_MODE,
    headers: mergedHeaders,
  });

  if (res.status === 401 && !options._retried) {
    const refreshed = await refreshSession();
    if (refreshed && refreshed.token) {
      const retryHeaders = {
        ...getAuthHeaders(isFormData),
        ...(options.headers || {}),
      };
      res = await fetch(url, {
        ...options,
        credentials: CREDENTIALS_MODE,
        headers: retryHeaders,
        _retried: true,
      });
    } else if (getStoredToken()) {
      clearStoredAuth();
      if (typeof window !== 'undefined') {
        window.dispatchEvent(new CustomEvent('iot:auth-expired'));
      }
    }
  }

  return res;
}

// ----------------------------------------------------------------------------
// Authentication APIs (Mobile OTP Registration, JWT & Rotating Sessions)
// ----------------------------------------------------------------------------

export async function register(userData) {
  const res = await fetch(`${API_BASE_URL}/api/v1/auth/register`, {
    method: 'POST',
    credentials: CREDENTIALS_MODE,
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(userData),
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data.error || `Registration failed (HTTP ${res.status})`);
  }
  if (data.token) {
    persistSession(data, Boolean(userData.remember_me));
  }
  return data;
}

export async function verifyRegisterOTP(challengeId, otp, rememberMe = false) {
  const res = await fetch(`${API_BASE_URL}/api/v1/auth/register/verify-otp`, {
    method: 'POST',
    credentials: CREDENTIALS_MODE,
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      challenge_id: challengeId,
      otp,
      remember_me: rememberMe,
    }),
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data.error || `OTP verification failed (HTTP ${res.status})`);
  }
  if (data.token) {
    persistSession(data, rememberMe);
  }
  return data;
}

export async function resendRegisterOTP(challengeId) {
  const res = await fetch(`${API_BASE_URL}/api/v1/auth/register/resend-otp`, {
    method: 'POST',
    credentials: CREDENTIALS_MODE,
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ challenge_id: challengeId }),
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data.error || `Failed to resend OTP (HTTP ${res.status})`);
  }
  return data;
}

async function postAuthJSON(endpoint, payload, fallbackError) {
  const res = await fetch(`${API_BASE_URL}${endpoint}`, {
    method: 'POST',
    credentials: CREDENTIALS_MODE,
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data.error || `${fallbackError} (HTTP ${res.status})`);
  }
  return data;
}

export function requestPasswordReset(identifier) {
  return postAuthJSON(
    '/api/v1/auth/password-reset/request',
    { identifier },
    'Failed to initiate password reset',
  );
}

export function resendPasswordResetOTP(challengeId) {
  return postAuthJSON(
    '/api/v1/auth/password-reset/resend-otp',
    { challenge_id: challengeId },
    'Failed to resend reset OTP',
  );
}

export function confirmPasswordReset(challengeId, otp, newPassword) {
  return postAuthJSON(
    '/api/v1/auth/password-reset/confirm',
    {
      challenge_id: challengeId,
      otp,
      new_password: newPassword,
    },
    'Password reset failed',
  );
}

export function requestUserIDRecovery(identifier) {
  return postAuthJSON(
    '/api/v1/auth/user-id-recovery/request',
    { identifier },
    'Failed to initiate User ID recovery',
  );
}

export function resendUserIDRecoveryOTP(challengeId) {
  return postAuthJSON(
    '/api/v1/auth/user-id-recovery/resend-otp',
    { challenge_id: challengeId },
    'Failed to resend User ID recovery OTP',
  );
}

export function confirmUserIDRecovery(challengeId, otp) {
  return postAuthJSON(
    '/api/v1/auth/user-id-recovery/confirm',
    {
      challenge_id: challengeId,
      otp,
    },
    'User ID recovery failed',
  );
}

export async function login(username, password, rememberMe = false) {
  const res = await fetch(`${API_BASE_URL}/api/v1/auth/login`, {
    method: 'POST',
    credentials: CREDENTIALS_MODE,
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ username, password, remember_me: rememberMe }),
  });
  if (!res.ok) {
    const errData = await res.json().catch(() => ({}));
    throw new Error(errData.error || `Authentication failed (HTTP ${res.status})`);
  }
  const data = await res.json();
  if (data.token) {
    persistSession(data, rememberMe);
  }
  return data;
}

export async function fetchGoogleAuthConfig() {
  try {
    const res = await fetch(`${API_BASE_URL}/api/v1/auth/google/config`, {
      credentials: CREDENTIALS_MODE,
    });
    if (!res.ok) return { enabled: false };
    return await res.json();
  } catch {
    return { enabled: false };
  }
}

export function getGoogleLoginUrl(rememberMe = false) {
  return `${API_BASE_URL}/api/v1/auth/google/start?remember_me=${rememberMe ? 'true' : 'false'}`;
}

export async function exchangeGoogleAuthCode(code, rememberMe = false) {
  const res = await fetch(`${API_BASE_URL}/api/v1/auth/google/exchange`, {
    method: 'POST',
    credentials: CREDENTIALS_MODE,
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ code }),
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data.error || `Google sign-in failed (HTTP ${res.status})`);
  }
  if (data.token) {
    persistSession(data, rememberMe);
  }
  return data;
}

export async function fetchMe() {
  try {
    const res = await authFetch(`${API_BASE_URL}/api/v1/auth/me`);
    if (!res.ok) return null;
    const data = await res.json();
    if (data.user) {
      updateStoredUser(data.user);
    }
    return data.user || null;
  } catch {
    return null;
  }
}

export async function updateProfile(payload) {
  const res = await authFetch(`${API_BASE_URL}/api/v1/auth/me`, {
    method: 'PATCH',
    body: JSON.stringify(payload),
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data.error || `Failed to update profile (HTTP ${res.status})`);
  }
  if (data.user) {
    updateStoredUser(data.user);
  }
  return data;
}

export async function changePassword(currentPassword, newPassword) {
  const res = await authFetch(`${API_BASE_URL}/api/v1/auth/change-password`, {
    method: 'POST',
    body: JSON.stringify({
      current_password: currentPassword,
      new_password: newPassword,
    }),
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data.error || `Failed to change password (HTTP ${res.status})`);
  }
  if (data.token) {
    persistSession(data);
  }
  return data;
}

export async function fetchSessions() {
  const res = await authFetch(`${API_BASE_URL}/api/v1/auth/sessions`);
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data.error || `Failed to load active sessions (HTTP ${res.status})`);
  }
  return data.sessions || [];
}

export async function revokeSession(sessionId) {
  const res = await authFetch(`${API_BASE_URL}/api/v1/auth/sessions/${encodeURIComponent(sessionId)}`, {
    method: 'DELETE',
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data.error || `Failed to revoke session (HTTP ${res.status})`);
  }
  return data;
}

export async function logoutAll() {
  const res = await authFetch(`${API_BASE_URL}/api/v1/auth/logout-all`, {
    method: 'POST',
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data.error || `Failed to revoke all sessions (HTTP ${res.status})`);
  }
  clearStoredAuth();
  return data;
}

export async function fetchSSETicket(tenantId = '') {
  const query = tenantId ? `?tenant_id=${encodeURIComponent(tenantId)}` : '';
  const res = await authFetch(`${API_BASE_URL}/api/v1/auth/sse-ticket${query}`, {
    method: 'POST',
  });
  if (!res.ok) {
    throw new Error(`HTTP ${res.status}`);
  }
  const data = await res.json();
  return data.ticket || '';
}

export async function fetchAuthAuditLogs() {
  const res = await authFetch(`${API_BASE_URL}/api/v1/auth/audit`);
  if (!res.ok) {
    return [];
  }
  const data = await res.json();
  return data.events || [];
}

export async function fetchUsers({ throwOnError = false } = {}) {
  try {
    const res = await authFetch(`${API_BASE_URL}/api/v1/users`);
    if (!res.ok) {
      const errData = await res.json().catch(() => ({}));
      throw new Error(errData.error || `HTTP ${res.status}`);
    }
    const data = await res.json();
    return data.users || [];
  } catch (err) {
    console.warn('[API] Could not fetch users list:', err);
    if (throwOnError) {
      throw err;
    }
    return [];
  }
}

export async function updateUserStatus(userId, status) {
  const res = await authFetch(`${API_BASE_URL}/api/v1/users/${encodeURIComponent(userId)}/status`, {
    method: 'PATCH',
    body: JSON.stringify({ status }),
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data.error || `Failed to update user status (HTTP ${res.status})`);
  }
  return data;
}

export async function revokeUserSessions(userId) {
  const res = await authFetch(`${API_BASE_URL}/api/v1/users/${encodeURIComponent(userId)}/revoke-sessions`, {
    method: 'POST',
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data.error || `Failed to revoke user sessions (HTTP ${res.status})`);
  }
  return data;
}

export async function deleteUser(userId) {
  const res = await authFetch(`${API_BASE_URL}/api/v1/users/${encodeURIComponent(userId)}`, {
    method: 'DELETE',
  });
  if (!res.ok) {
    const errData = await res.json().catch(() => ({}));
    throw new Error(errData.error || `Failed to delete user (HTTP ${res.status})`);
  }
  return await res.json();
}

export async function logout() {
  const token = getStoredToken();
  const storedRefresh = getStoredRefreshToken();
  try {
    if (token || storedRefresh) {
      await fetch(`${API_BASE_URL}/api/v1/auth/logout`, {
        method: 'POST',
        credentials: CREDENTIALS_MODE,
        headers: {
          'Content-Type': 'application/json',
          ...(token ? { Authorization: `Bearer ${token}` } : {}),
        },
        body: storedRefresh ? JSON.stringify({ refresh_token: storedRefresh }) : '{}',
      });
    }
  } catch {
    // Always clear client state even if backend is offline
  } finally {
    clearStoredAuth();
  }
}

export async function fetchHealth() {
  try {
    const res = await fetch(`${API_BASE_URL}/health`);
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    return await res.json();
  } catch (err) {
    return { status: 'error', error: err.message, database: 'disconnected' };
  }
}

export async function fetchTenants(ownerId = '') {
  try {
    const url = ownerId
      ? `${API_BASE_URL}/api/v1/tenants?owner_id=${encodeURIComponent(ownerId)}`
      : `${API_BASE_URL}/api/v1/tenants`;
    const res = await authFetch(url);
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    const data = await res.json();
    return data.tenants || [];
  } catch (err) {
    console.warn('[API] Could not fetch tenants from backend:', err);
    return null;
  }
}

export async function createTenant(tenantData) {
  try {
    const res = await authFetch(`${API_BASE_URL}/api/v1/tenants`, {
      method: 'POST',
      body: JSON.stringify(tenantData),
    });
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    return await res.json();
  } catch (err) {
    console.error('[API] Failed creating tenant:', err);
    throw err;
  }
}

export async function deleteTenant(tenantId) {
  try {
    const res = await authFetch(`${API_BASE_URL}/api/v1/tenants/${encodeURIComponent(tenantId)}`, {
      method: 'DELETE',
    });
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    return await res.json();
  } catch (err) {
    console.error(`[API] Failed deleting tenant:`, err);
    throw err;
  }
}

export async function fetchChannels(tenantId = '') {
  try {
    const url = tenantId
      ? `${API_BASE_URL}/api/v1/channels?tenant_id=${encodeURIComponent(tenantId)}`
      : `${API_BASE_URL}/api/v1/channels`;
    const res = await authFetch(url);
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    const data = await res.json();
    return data.channels || [];
  } catch (err) {
    console.warn('[API] Could not fetch channels from backend:', err);
    return null;
  }
}

export async function createChannel(channelData) {
  try {
    const res = await authFetch(`${API_BASE_URL}/api/v1/channels`, {
      method: 'POST',
      body: JSON.stringify(channelData),
    });
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    return await res.json();
  } catch (err) {
    console.error('[API] Failed creating channel:', err);
    throw err;
  }
}

export async function deleteChannel(channelId) {
  try {
    const res = await authFetch(`${API_BASE_URL}/api/v1/channels/${encodeURIComponent(channelId)}`, {
      method: 'DELETE',
    });
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    return await res.json();
  } catch (err) {
    console.error(`[API] Failed deleting channel:`, err);
    throw err;
  }
}

export async function createDevice(deviceData) {
  try {
    const res = await authFetch(`${API_BASE_URL}/api/v1/devices`, {
      method: 'POST',
      body: JSON.stringify(deviceData),
    });
    if (!res.ok) {
      const errData = await res.json().catch(() => ({}));
      throw new Error(errData.error || `Failed creating device (HTTP ${res.status})`);
    }
    return await res.json();
  } catch (err) {
    console.error('[API] Failed creating device:', err);
    throw err;
  }
}

export async function updateDevice(deviceId, updateData) {
  try {
    const res = await authFetch(`${API_BASE_URL}/api/v1/devices/${encodeURIComponent(deviceId)}`, {
      method: 'PATCH',
      body: JSON.stringify(updateData),
    });
    if (!res.ok) {
      const errData = await res.json().catch(() => ({}));
      throw new Error(errData.error || `Failed updating device (HTTP ${res.status})`);
    }
    return await res.json();
  } catch (err) {
    console.error('[API] Failed updating device:', err);
    throw err;
  }
}

export async function fetchDevices(tenantId = '', channelId = '') {
  try {
    const params = new URLSearchParams();
    if (tenantId) params.append('tenant_id', tenantId);
    if (channelId) params.append('channel_id', channelId);
    const queryString = params.toString();
    const url = queryString ? `${API_BASE_URL}/api/v1/devices?${queryString}` : `${API_BASE_URL}/api/v1/devices`;
    const res = await authFetch(url);
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    const data = await res.json();
    return data.devices || [];
  } catch (err) {
    console.warn('[API] Could not fetch devices from backend:', err);
    return null;
  }
}

export async function fetchLatestTelemetry(deviceId, tenantId = '') {
  try {
    const query = tenantId ? `?tenant_id=${encodeURIComponent(tenantId)}` : '';
    const res = await authFetch(`${API_BASE_URL}/api/v1/devices/${encodeURIComponent(deviceId)}/telemetry/latest${query}`);
    if (!res.ok) {
      if (res.status === 404) return null;
      throw new Error(`HTTP ${res.status}`);
    }
    const data = await res.json();
    return data;
  } catch (err) {
    console.warn(`[API] Failed fetching latest telemetry for ${deviceId}:`, err);
    return null;
  }
}

export async function fetchTelemetryHistory(deviceId, limit = 50, order = 'ASC', resolution = 'raw', startTime = '', endTime = '', tenantId = '') {
  try {
    let url = `${API_BASE_URL}/api/v1/devices/${encodeURIComponent(deviceId)}/telemetry/history?limit=${limit}&order=${order}&resolution=${encodeURIComponent(resolution)}`;
    if (tenantId) url += `&tenant_id=${encodeURIComponent(tenantId)}`;
    if (startTime) url += `&start=${encodeURIComponent(startTime)}`;
    if (endTime) url += `&end=${encodeURIComponent(endTime)}`;
    const res = await authFetch(url);
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    const data = await res.json();
    return data.history || [];
  } catch (err) {
    console.warn(`[API] Failed fetching telemetry history for ${deviceId}:`, err);
    return [];
  }
}

// ----------------------------------------------------------------------------
// Data Export & Reporting APIs (CSV & JSON)
// ----------------------------------------------------------------------------

export async function exportTelemetry(deviceId, format = 'csv', tenantId = '') {
  try {
    const tenantQuery = tenantId ? `&tenant_id=${encodeURIComponent(tenantId)}` : '';
    const res = await authFetch(`${API_BASE_URL}/api/v1/devices/${encodeURIComponent(deviceId)}/telemetry/export?format=${format}&limit=5000${tenantQuery}`);
    if (!res.ok) throw new Error(`HTTP ${res.status}`);

    const blob = await res.blob();
    const downloadUrl = window.URL.createObjectURL(blob);
    const link = document.createElement('a');
    link.href = downloadUrl;
    link.setAttribute('download', `telemetry_${deviceId}_${Date.now()}.${format}`);
    document.body.appendChild(link);
    link.click();
    link.remove();
    window.URL.revokeObjectURL(downloadUrl);
  } catch (err) {
    console.error(`[API] Failed exporting telemetry for ${deviceId}:`, err);
    throw err;
  }
}

export async function fetchTelemetryStats() {
  try {
    const res = await authFetch(`${API_BASE_URL}/api/v1/telemetry/stats`);
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    return await res.json();
  } catch (err) {
    console.warn('[API] Could not fetch telemetry stats:', err);
    return null;
  }
}

export async function triggerTelemetryPrune(maxRecords = 10000) {
  const res = await authFetch(`${API_BASE_URL}/api/v1/telemetry/prune`, {
    method: 'POST',
    body: JSON.stringify({ max_records: maxRecords }),
  });
  if (!res.ok) {
    const errData = await res.json().catch(() => ({}));
    throw new Error(errData.error || `Prune failed (HTTP ${res.status})`);
  }
  return await res.json();
}

export async function sendTelemetryHTTP(deviceId, payload, deviceToken = '') {
  try {
    const headers = { 'Content-Type': 'application/json' };
    if (deviceToken) {
      headers['X-Device-Token'] = deviceToken;
    }
    const res = await fetch(`${API_BASE_URL}/api/v1/devices/${encodeURIComponent(deviceId)}/telemetry`, {
      method: 'POST',
      headers,
      body: JSON.stringify(payload),
    });
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    return await res.json();
  } catch (err) {
    console.error(`[API] Failed sending HTTP telemetry:`, err);
    throw err;
  }
}

// ----------------------------------------------------------------------------
// Downlink Device Control & Actuation APIs (Two-Way Communication)
// ----------------------------------------------------------------------------

export async function sendDeviceCommand(deviceId, commandData) {
  const res = await authFetch(`${API_BASE_URL}/api/v1/devices/${encodeURIComponent(deviceId)}/commands`, {
    method: 'POST',
    body: JSON.stringify(commandData),
  });
  if (!res.ok) {
    const err = await res.json().catch(() => ({}));
    throw new Error(err.error || `Failed to dispatch command (HTTP ${res.status})`);
  }
  return await res.json();
}

export async function fetchDeviceCommands(deviceId) {
  try {
    const res = await authFetch(`${API_BASE_URL}/api/v1/devices/${encodeURIComponent(deviceId)}/commands`);
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    const data = await res.json();
    return data.commands || [];
  } catch (err) {
    console.warn(`[API] Failed fetching commands for ${deviceId}:`, err);
    return [];
  }
}

export async function deleteDevice(deviceId, tenantId = '') {
  try {
    const query = tenantId ? `?tenant_id=${encodeURIComponent(tenantId)}` : '';
    const res = await authFetch(`${API_BASE_URL}/api/v1/devices/${encodeURIComponent(deviceId)}${query}`, {
      method: 'DELETE',
    });
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    return await res.json();
  } catch (err) {
    console.error(`[API] Failed deleting device:`, err);
    throw err;
  }
}

export async function resetAllDevices() {
  try {
    const res = await authFetch(`${API_BASE_URL}/api/v1/devices/reset`, {
      method: 'POST',
    });
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    return await res.json();
  } catch (err) {
    console.error(`[API] Failed resetting devices:`, err);
    throw err;
  }
}

// ----------------------------------------------------------------------------
// Guardrail Threshold Rules & Alarms APIs
// ----------------------------------------------------------------------------

export async function fetchRules(tenantId = '') {
  try {
    const url = tenantId ? `${API_BASE_URL}/api/v1/rules?tenant_id=${encodeURIComponent(tenantId)}` : `${API_BASE_URL}/api/v1/rules`;
    const res = await authFetch(url);
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    const data = await res.json();
    return data.rules || [];
  } catch (err) {
    console.warn('[API] Could not fetch rules:', err);
    return [];
  }
}

export async function createRule(ruleData) {
  const res = await authFetch(`${API_BASE_URL}/api/v1/rules`, {
    method: 'POST',
    body: JSON.stringify(ruleData),
  });
  if (!res.ok) {
    const errData = await res.json().catch(() => ({}));
    throw new Error(errData.error || `HTTP ${res.status}`);
  }
  return await res.json();
}

export async function deleteRule(ruleId) {
  const res = await authFetch(`${API_BASE_URL}/api/v1/rules/${encodeURIComponent(ruleId)}`, {
    method: 'DELETE',
  });
  if (!res.ok) throw new Error(`HTTP ${res.status}`);
  return await res.json();
}

export async function fetchAlarms(tenantId = '', status = '', deviceId = '') {
  try {
    const params = new URLSearchParams();
    if (tenantId) params.append('tenant_id', tenantId);
    if (status) params.append('status', status);
    if (deviceId) params.append('device_id', deviceId);
    const qs = params.toString();
    const url = qs ? `${API_BASE_URL}/api/v1/alarms?${qs}` : `${API_BASE_URL}/api/v1/alarms`;
    const res = await authFetch(url);
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    const data = await res.json();
    return data.alarms || [];
  } catch (err) {
    console.warn('[API] Could not fetch alarms:', err);
    return [];
  }
}

export async function acknowledgeAlarm(alarmId) {
  const res = await authFetch(`${API_BASE_URL}/api/v1/alarms/${encodeURIComponent(alarmId)}/acknowledge`, {
    method: 'POST',
  });
  if (!res.ok) throw new Error(`HTTP ${res.status}`);
  return await res.json();
}

export async function resolveAlarm(alarmId) {
  const res = await authFetch(`${API_BASE_URL}/api/v1/alarms/${encodeURIComponent(alarmId)}/resolve`, {
    method: 'POST',
  });
  if (!res.ok) throw new Error(`HTTP ${res.status}`);
  return await res.json();
}

export async function deleteAlarm(alarmId) {
  const res = await authFetch(`${API_BASE_URL}/api/v1/alarms/${encodeURIComponent(alarmId)}`, {
    method: 'DELETE',
  });
  if (!res.ok) throw new Error(`HTTP ${res.status}`);
  return await res.json();
}

// ----------------------------------------------------------------------------
// Alarm Notification Dispatcher APIs (Slack, Discord, Webhooks)
// ----------------------------------------------------------------------------

export async function fetchNotificationChannels(tenantId = '') {
  try {
    const url = tenantId
      ? `${API_BASE_URL}/api/v1/notifications/channels?tenant_id=${encodeURIComponent(tenantId)}`
      : `${API_BASE_URL}/api/v1/notifications/channels`;
    const res = await authFetch(url);
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    const data = await res.json();
    return data.channels || [];
  } catch (err) {
    console.warn('[API] Failed fetching notification channels:', err);
    return [];
  }
}

export async function createNotificationChannel(channelData) {
  const res = await authFetch(`${API_BASE_URL}/api/v1/notifications/channels`, {
    method: 'POST',
    body: JSON.stringify(channelData),
  });
  if (!res.ok) {
    const err = await res.json().catch(() => ({}));
    throw new Error(err.error || `HTTP ${res.status}`);
  }
  return await res.json();
}

export async function deleteNotificationChannel(channelId) {
  const res = await authFetch(`${API_BASE_URL}/api/v1/notifications/channels/${encodeURIComponent(channelId)}`, {
    method: 'DELETE',
  });
  if (!res.ok) throw new Error(`HTTP ${res.status}`);
  return await res.json();
}

export async function testNotificationChannel(targetUrl, type = 'webhook') {
  const res = await authFetch(`${API_BASE_URL}/api/v1/notifications/test`, {
    method: 'POST',
    body: JSON.stringify({ target_url: targetUrl, type }),
  });
  if (!res.ok) {
    const err = await res.json().catch(() => ({}));
    throw new Error(err.error || `HTTP ${res.status}`);
  }
  return await res.json();
}

// ----------------------------------------------------------------------------
// Device Provisioning & Over-the-Air (OTA) Updates
// ----------------------------------------------------------------------------

export async function revealDeviceToken(deviceId, tenantId = '') {
  const query = tenantId ? `?tenant_id=${encodeURIComponent(tenantId)}` : '';
  const res = await authFetch(`${API_BASE_URL}/api/v1/devices/${encodeURIComponent(deviceId)}/token${query}`);
  if (!res.ok) {
    const err = await res.json().catch(() => ({}));
    throw new Error(err.error || `Failed to retrieve device token (HTTP ${res.status})`);
  }
  return await res.json();
}

export async function regenerateDeviceToken(deviceId, tenantId = '') {
  const query = tenantId ? `?tenant_id=${encodeURIComponent(tenantId)}` : '';
  const res = await authFetch(`${API_BASE_URL}/api/v1/devices/${encodeURIComponent(deviceId)}/token${query}`, {
    method: 'POST',
  });
  if (!res.ok) {
    const err = await res.json().catch(() => ({}));
    throw new Error(err.error || `Failed to rotate device token (HTTP ${res.status})`);
  }
  return await res.json();
}

export async function createProvisioningToken(tokenData) {
  const res = await authFetch(`${API_BASE_URL}/api/v1/devices/provision-tokens`, {
    method: 'POST',
    body: JSON.stringify(tokenData),
  });
  if (!res.ok) {
    const err = await res.json().catch(() => ({}));
    throw new Error(err.error || `Failed creating provisioning token (HTTP ${res.status})`);
  }
  return await res.json();
}

export async function fetchProvisioningTokens(tenantId = '') {
  try {
    const query = tenantId ? `?tenant_id=${encodeURIComponent(tenantId)}` : '';
    const res = await authFetch(`${API_BASE_URL}/api/v1/devices/provision-tokens${query}`);
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    const data = await res.json();
    return data.tokens || [];
  } catch (err) {
    console.warn('[API] Could not fetch provisioning tokens:', err);
    return [];
  }
}

export async function deleteProvisioningToken(tokenId) {
  const res = await authFetch(`${API_BASE_URL}/api/v1/devices/provision-tokens/${encodeURIComponent(tokenId)}`, {
    method: 'DELETE',
  });
  if (!res.ok) {
    const err = await res.json().catch(() => ({}));
    throw new Error(err.error || `Failed revoking provisioning token (HTTP ${res.status})`);
  }
  return await res.json();
}

export async function fetchProvisioningConfig() {
  try {
    const res = await authFetch(`${API_BASE_URL}/api/v1/provisioning/config`);
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    return await res.json();
  } catch {
    return null;
  }
}

export function getDeviceCACertDownloadUrl() {
  return `${API_BASE_URL}/api/v1/provisioning/ca.crt`;
}

export function getProvisioningCRLDownloadUrl() {
  return `${API_BASE_URL}/api/v1/provisioning/crl.pem`;
}

export async function fetchDeviceCertificates(deviceId, tenantId = '') {
  const query = tenantId ? `?tenant_id=${encodeURIComponent(tenantId)}` : '';
  const res = await authFetch(`${API_BASE_URL}/api/v1/devices/${encodeURIComponent(deviceId)}/certificates${query}`);
  if (!res.ok) {
    const err = await res.json().catch(() => ({}));
    throw new Error(err.error || `Failed loading certificates (HTTP ${res.status})`);
  }
  const data = await res.json();
  return data.certificates || [];
}

export async function revokeDeviceCertificate(deviceId, serial, tenantId = '', reason = '') {
  const query = tenantId ? `?tenant_id=${encodeURIComponent(tenantId)}` : '';
  const res = await authFetch(
    `${API_BASE_URL}/api/v1/devices/${encodeURIComponent(deviceId)}/certificates/${encodeURIComponent(serial)}/revoke${query}`,
    {
      method: 'POST',
      body: JSON.stringify({ reason }),
    }
  );
  if (!res.ok) {
    const err = await res.json().catch(() => ({}));
    throw new Error(err.error || `Failed revoking certificate (HTTP ${res.status})`);
  }
  return await res.json();
}

export async function revokeDeviceAccess(deviceId, tenantId = '', reason = '') {
  const query = tenantId ? `?tenant_id=${encodeURIComponent(tenantId)}` : '';
  const res = await authFetch(`${API_BASE_URL}/api/v1/devices/${encodeURIComponent(deviceId)}/revoke${query}`, {
    method: 'POST',
    body: JSON.stringify({ reason }),
  });
  if (!res.ok) {
    const err = await res.json().catch(() => ({}));
    throw new Error(err.error || `Failed revoking device (HTTP ${res.status})`);
  }
  return await res.json();
}

export async function restoreDeviceAccess(deviceId, tenantId = '') {
  const query = tenantId ? `?tenant_id=${encodeURIComponent(tenantId)}` : '';
  const res = await authFetch(`${API_BASE_URL}/api/v1/devices/${encodeURIComponent(deviceId)}/restore${query}`, {
    method: 'POST',
  });
  if (!res.ok) {
    const err = await res.json().catch(() => ({}));
    throw new Error(err.error || `Failed restoring device (HTTP ${res.status})`);
  }
  return await res.json();
}

export async function fetchProvisioningAuditLogs(tenantId = '', deviceId = '') {
  const params = new URLSearchParams();
  if (tenantId) params.set('tenant_id', tenantId);
  if (deviceId) params.set('device_id', deviceId);
  const qs = params.toString() ? `?${params.toString()}` : '';
  const res = await authFetch(`${API_BASE_URL}/api/v1/provisioning/audit${qs}`);
  if (!res.ok) return [];
  const data = await res.json();
  return data.events || [];
}

export async function triggerDeviceOTA(deviceId, otaData) {
  const res = await authFetch(`${API_BASE_URL}/api/v1/devices/${encodeURIComponent(deviceId)}/ota`, {
    method: 'POST',
    body: JSON.stringify(otaData),
  });
  if (!res.ok) {
    const err = await res.json().catch(() => ({}));
    throw new Error(err.error || `Failed to trigger OTA update (HTTP ${res.status})`);
  }
  return await res.json();
}

export async function uploadFirmware(formData) {
  const res = await authFetch(`${API_BASE_URL}/api/v1/ota/firmware`, {
    method: 'POST',
    body: formData,
  });
  if (!res.ok) {
    const err = await res.json().catch(() => ({}));
    throw new Error(err.error || `Failed to upload firmware binary (HTTP ${res.status})`);
  }
  return await res.json();
}

export async function fetchFirmwares(tenantId = '') {
  try {
    const url = tenantId
      ? `${API_BASE_URL}/api/v1/ota/firmware?tenant_id=${encodeURIComponent(tenantId)}`
      : `${API_BASE_URL}/api/v1/ota/firmware`;
    const res = await authFetch(url);
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    const data = await res.json();
    return data.firmwares || [];
  } catch (err) {
    console.warn('[API] Could not fetch firmwares:', err);
    return [];
  }
}

export async function deleteFirmware(firmwareId) {
  const res = await authFetch(`${API_BASE_URL}/api/v1/ota/firmware/${encodeURIComponent(firmwareId)}`, {
    method: 'DELETE',
  });
  if (!res.ok) {
    const err = await res.json().catch(() => ({}));
    throw new Error(err.error || `Failed to delete firmware (HTTP ${res.status})`);
  }
  return await res.json();
}

// ----------------------------------------------------------------------------
// Redis L1 In-Memory Cache & Performance APIs
// ----------------------------------------------------------------------------

export async function fetchCacheStats() {
  try {
    const res = await authFetch(`${API_BASE_URL}/api/v1/system/cache-stats`);
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    return await res.json();
  } catch (err) {
    console.warn('[API] Could not fetch cache stats:', err);
    return {
      connected: false,
      storage_mode: 'memory_fallback',
      total_keys: 0,
      memory_used_human: 'N/A',
      cache_hits: 0,
      cache_misses: 0,
      hit_ratio_percent: '0.0%',
      uptime_seconds: 0,
    };
  }
}

export async function flushCache() {
  const res = await authFetch(`${API_BASE_URL}/api/v1/system/cache-flush`, {
    method: 'POST',
  });
  if (!res.ok) {
    const err = await res.json().catch(() => ({}));
    throw new Error(err.error || `Failed to flush cache (HTTP ${res.status})`);
  }
  return await res.json();
}

// ----------------------------------------------------------------------------
// Firebase Cloud Messaging (FCM) Mobile Push Notification APIs
// ----------------------------------------------------------------------------

export async function fetchFCMConfig() {
  try {
    const res = await authFetch(`${API_BASE_URL}/api/v1/notifications/fcm/config`);
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    return await res.json();
  } catch {
    return {
      enabled: true,
      has_server_key: false,
      delivery_mode: 'simulated_operator_push',
    };
  }
}

export async function fetchFCMTokens(tenantId = '') {
  try {
    const query = tenantId ? `?tenant_id=${encodeURIComponent(tenantId)}` : '';
    const res = await authFetch(`${API_BASE_URL}/api/v1/notifications/fcm/tokens${query}`);
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    const data = await res.json();
    return data.tokens || [];
  } catch (err) {
    console.warn('[API] Could not fetch FCM tokens:', err);
    return [];
  }
}

export async function registerFCMToken(payload) {
  const res = await authFetch(`${API_BASE_URL}/api/v1/notifications/fcm/token`, {
    method: 'POST',
    body: JSON.stringify(payload),
  });
  if (!res.ok) {
    const err = await res.json().catch(() => ({}));
    throw new Error(err.error || `Failed to register push device (HTTP ${res.status})`);
  }
  return await res.json();
}

export async function deleteFCMToken(tokenId) {
  const res = await authFetch(`${API_BASE_URL}/api/v1/notifications/fcm/token/${encodeURIComponent(tokenId)}`, {
    method: 'DELETE',
  });
  if (!res.ok) {
    const err = await res.json().catch(() => ({}));
    throw new Error(err.error || `Failed to delete push token (HTTP ${res.status})`);
  }
  return await res.json();
}

export async function testFCMPush(payload) {
  const res = await authFetch(`${API_BASE_URL}/api/v1/notifications/fcm/test`, {
    method: 'POST',
    body: JSON.stringify(payload),
  });
  if (!res.ok) {
    const err = await res.json().catch(() => ({}));
    throw new Error(err.error || `Failed to dispatch test mobile push (HTTP ${res.status})`);
  }
  return await res.json();
}
