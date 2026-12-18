import React, { useState, useEffect, useCallback } from 'react';
import {
  X,
  User,
  Lock,
  MonitorSmartphone,
  ShieldCheck,
  CheckCircle2,
  AlertCircle,
  Eye,
  EyeOff,
  Trash2,
  LogOut,
  Phone,
  RefreshCw,
} from 'lucide-react';
import {
  updateProfile,
  changePassword,
  fetchSessions,
  revokeSession,
  logoutAll,
} from '../api';

export default function AccountSecurityModal({
  isOpen,
  onClose,
  currentUser,
  onUserUpdated,
  onForceLogout,
}) {
  const [activeTab, setActiveTab] = useState('profile'); // 'profile' | 'password' | 'sessions'

  // Profile form state
  const [name, setName] = useState(currentUser?.name || '');
  const [email, setEmail] = useState(currentUser?.email || '');
  const [savingProfile, setSavingProfile] = useState(false);

  // Change password form state (authenticated users only; no password reset)
  const [currentPassword, setCurrentPassword] = useState('');
  const [newPassword, setNewPassword] = useState('');
  const [confirmPassword, setConfirmPassword] = useState('');
  const [showPasswords, setShowPasswords] = useState(false);
  const [savingPassword, setSavingPassword] = useState(false);

  // Sessions state
  const [sessions, setSessions] = useState([]);
  const [loadingSessions, setLoadingSessions] = useState(false);
  const [revokingId, setRevokingId] = useState('');
  const [revokingAll, setRevokingAll] = useState(false);

  // Feedback state
  const [error, setError] = useState('');
  const [success, setSuccess] = useState('');

  useEffect(() => {
    if (isOpen && currentUser) {
      setName(currentUser.name || '');
      setEmail(currentUser.email || '');
      setError('');
      setSuccess('');
    }
  }, [isOpen, currentUser]);

  const loadSessions = useCallback(async () => {
    setLoadingSessions(true);
    setError('');
    try {
      const list = await fetchSessions();
      setSessions(list);
    } catch (err) {
      setError(err.message || 'Could not load active sessions.');
    } finally {
      setLoadingSessions(false);
    }
  }, []);

  useEffect(() => {
    if (isOpen && activeTab === 'sessions') {
      loadSessions();
    }
  }, [isOpen, activeTab, loadSessions]);

  if (!isOpen || !currentUser) return null;

  const passwordHasLetter = /[a-zA-Z]/.test(newPassword);
  const passwordHasDigit = /[0-9]/.test(newPassword);
  const passwordLongEnough = newPassword.length >= 8;

  const handleSaveProfile = async (e) => {
    e.preventDefault();
    setError('');
    setSuccess('');
    if (name.trim().length < 2) {
      setError('Full name must be at least 2 characters.');
      return;
    }
    if (!email.includes('@')) {
      setError('Please enter a valid email address.');
      return;
    }
    setSavingProfile(true);
    try {
      const data = await updateProfile({ name: name.trim(), email: email.trim() });
      if (data?.user && onUserUpdated) {
        onUserUpdated(data.user);
      }
      setSuccess('Profile details updated.');
    } catch (err) {
      setError(err.message || 'Failed updating profile.');
    } finally {
      setSavingProfile(false);
    }
  };

  const handleChangePassword = async (e) => {
    e.preventDefault();
    setError('');
    setSuccess('');
    if (!currentPassword) {
      setError('Please enter your current password.');
      return;
    }
    if (!passwordLongEnough || !passwordHasLetter || !passwordHasDigit) {
      setError('New password must be at least 8 characters and include a letter and a number.');
      return;
    }
    if (newPassword !== confirmPassword) {
      setError('New passwords do not match.');
      return;
    }
    setSavingPassword(true);
    try {
      const data = await changePassword(currentPassword, newPassword);
      if (data?.user && onUserUpdated) {
        onUserUpdated(data.user);
      }
      setCurrentPassword('');
      setNewPassword('');
      setConfirmPassword('');
      setSuccess('Password updated and all other active sessions have been signed out.');
    } catch (err) {
      setError(err.message || 'Failed to change password.');
    } finally {
      setSavingPassword(false);
    }
  };

  const handleRevokeSession = async (session) => {
    setError('');
    setSuccess('');
    setRevokingId(session.id);
    try {
      await revokeSession(session.id);
      if (session.is_current && onForceLogout) {
        onClose();
        onForceLogout();
        return;
      }
      setSessions((prev) => prev.filter((s) => s.id !== session.id));
      setSuccess('Session revoked.');
    } catch (err) {
      setError(err.message || 'Failed to revoke session.');
    } finally {
      setRevokingId('');
    }
  };

  const handleLogoutAll = async () => {
    setError('');
    setRevokingAll(true);
    try {
      await logoutAll();
      onClose();
      if (onForceLogout) {
        onForceLogout();
      }
    } catch (err) {
      setError(err.message || 'Failed revoking all sessions.');
    } finally {
      setRevokingAll(false);
    }
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center p-4 bg-slate-950/60 backdrop-blur-xs">
      <div className="bg-white rounded-3xl border border-slate-200 shadow-2xl max-w-xl w-full overflow-hidden">
        {/* Header */}
        <div className="px-6 py-4 border-b border-slate-200 bg-slate-50/70 flex items-center justify-between">
          <div className="flex items-center gap-2.5">
            <div className="w-9 h-9 rounded-xl bg-emerald-100 border border-emerald-200 flex items-center justify-center">
              <ShieldCheck className="w-5 h-5 text-emerald-700" />
            </div>
            <div>
              <h3 className="text-sm font-extrabold text-slate-900">Account &amp; Session Security</h3>
              <p className="text-[11px] font-mono text-slate-500">
                @{currentUser.username} • {currentUser.role?.toUpperCase()}
              </p>
            </div>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="p-1.5 rounded-lg text-slate-400 hover:text-slate-700 hover:bg-slate-200/60 transition cursor-pointer"
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        {/* Navigation Tabs */}
        <div className="px-6 pt-4">
          <div className="grid grid-cols-3 gap-1 p-1 bg-slate-100 rounded-2xl text-xs font-bold text-slate-600">
            <button
              type="button"
              onClick={() => {
                setActiveTab('profile');
                setError('');
                setSuccess('');
              }}
              className={`py-2 rounded-xl transition flex items-center justify-center gap-1.5 cursor-pointer ${
                activeTab === 'profile' ? 'bg-white text-slate-900 shadow-xs' : 'hover:text-slate-900'
              }`}
            >
              <User className="w-3.5 h-3.5 text-emerald-600" />
              <span>Profile</span>
            </button>
            <button
              type="button"
              onClick={() => {
                setActiveTab('password');
                setError('');
                setSuccess('');
              }}
              className={`py-2 rounded-xl transition flex items-center justify-center gap-1.5 cursor-pointer ${
                activeTab === 'password' ? 'bg-white text-slate-900 shadow-xs' : 'hover:text-slate-900'
              }`}
            >
              <Lock className="w-3.5 h-3.5 text-emerald-600" />
              <span>Password</span>
            </button>
            <button
              type="button"
              onClick={() => {
                setActiveTab('sessions');
                setError('');
                setSuccess('');
              }}
              className={`py-2 rounded-xl transition flex items-center justify-center gap-1.5 cursor-pointer ${
                activeTab === 'sessions' ? 'bg-white text-slate-900 shadow-xs' : 'hover:text-slate-900'
              }`}
            >
              <MonitorSmartphone className="w-3.5 h-3.5 text-emerald-600" />
              <span>Sessions</span>
            </button>
          </div>
        </div>

        {/* Body */}
        <div className="p-6 space-y-4 max-h-[70vh] overflow-y-auto">
          {error && (
            <div className="rounded-xl bg-rose-50 border border-rose-200 p-3 flex items-start gap-2 text-xs text-rose-800">
              <AlertCircle className="w-4 h-4 text-rose-600 flex-shrink-0 mt-0.5" />
              <span>{error}</span>
            </div>
          )}

          {success && (
            <div className="rounded-xl bg-emerald-50 border border-emerald-200 p-3 flex items-start gap-2 text-xs text-emerald-800">
              <CheckCircle2 className="w-4 h-4 text-emerald-600 flex-shrink-0 mt-0.5" />
              <span>{success}</span>
            </div>
          )}

          {activeTab === 'profile' && (
            <form onSubmit={handleSaveProfile} className="space-y-4">
              <div className="p-3.5 rounded-2xl bg-slate-50 border border-slate-200 space-y-2 text-xs">
                <div className="flex items-center justify-between">
                  <span className="text-slate-500 flex items-center gap-1.5">
                    <Phone className="w-3.5 h-3.5 text-slate-400" />
                    Registered Mobile:
                  </span>
                  <div className="flex items-center gap-2">
                    <span className="font-mono font-bold text-slate-800">{currentUser.mobile || '—'}</span>
                    {currentUser.mobile_verified ? (
                      <span className="px-2 py-0.5 rounded-full text-[10px] font-bold bg-emerald-100 text-emerald-800 border border-emerald-300">
                        OTP Verified
                      </span>
                    ) : (
                      <span className="px-2 py-0.5 rounded-full text-[10px] font-bold bg-amber-100 text-amber-800 border border-amber-300">
                        Legacy
                      </span>
                    )}
                  </div>
                </div>
                <div className="flex items-center justify-between">
                  <span className="text-slate-500">Auth Provider:</span>
                  <span className="font-mono font-semibold text-slate-700 uppercase text-[11px]">
                    {currentUser.auth_provider || 'local'}
                  </span>
                </div>
                {currentUser.last_login_at && (
                  <div className="flex items-center justify-between">
                    <span className="text-slate-500">Last Sign In:</span>
                    <span className="font-mono text-[11px] text-slate-600">
                      {new Date(currentUser.last_login_at).toLocaleString()}
                    </span>
                  </div>
                )}
              </div>

              <div>
                <label className="text-[11px] font-bold uppercase tracking-wider text-slate-500 block mb-1">
                  Full Name
                </label>
                <input
                  type="text"
                  required
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  className="w-full px-3.5 py-2.5 text-xs bg-slate-50 border border-slate-300 rounded-xl focus:bg-white focus:outline-none focus:border-emerald-500 font-medium"
                />
              </div>

              <div>
                <label className="text-[11px] font-bold uppercase tracking-wider text-slate-500 block mb-1">
                  Email Address
                </label>
                <input
                  type="email"
                  required
                  value={email}
                  onChange={(e) => setEmail(e.target.value)}
                  className="w-full px-3.5 py-2.5 text-xs bg-slate-50 border border-slate-300 rounded-xl focus:bg-white focus:outline-none focus:border-emerald-500 font-medium"
                />
              </div>

              <div className="flex justify-end pt-1">
                <button
                  type="submit"
                  disabled={savingProfile}
                  className="px-4 py-2.5 rounded-xl bg-emerald-500 hover:bg-emerald-400 text-slate-950 font-bold text-xs shadow-sm transition cursor-pointer disabled:opacity-60"
                >
                  {savingProfile ? 'Saving...' : 'Save Profile'}
                </button>
              </div>
            </form>
          )}

          {activeTab === 'password' && currentUser.auth_provider === 'google' && (
            <div className="p-4 rounded-2xl bg-slate-50 border border-slate-200 text-xs text-slate-700 space-y-1.5">
              <p className="font-bold text-slate-900">Managed by Google Sign-In</p>
              <p className="text-slate-600">
                This account authenticates via Google OAuth 2.0 (<span className="font-mono">{currentUser.email}</span>). Password management is handled directly through your Google Account.
              </p>
            </div>
          )}

          {activeTab === 'password' && currentUser.auth_provider !== 'google' && (
            <form onSubmit={handleChangePassword} className="space-y-4">
              <div className="flex items-center justify-between">
                <p className="text-[11px] text-slate-500">
                  Updating your password automatically rotates your session and signs out other devices.
                </p>
                <button
                  type="button"
                  onClick={() => setShowPasswords((v) => !v)}
                  className="text-[11px] font-semibold text-slate-600 hover:text-slate-900 inline-flex items-center gap-1 cursor-pointer"
                >
                  {showPasswords ? <EyeOff className="w-3.5 h-3.5" /> : <Eye className="w-3.5 h-3.5" />}
                  <span>{showPasswords ? 'Hide' : 'Show'}</span>
                </button>
              </div>

              <div>
                <label className="text-[11px] font-bold uppercase tracking-wider text-slate-500 block mb-1">
                  Current Password
                </label>
                <input
                  type={showPasswords ? 'text' : 'password'}
                  required
                  value={currentPassword}
                  onChange={(e) => setCurrentPassword(e.target.value)}
                  className="w-full px-3.5 py-2.5 text-xs bg-slate-50 border border-slate-300 rounded-xl focus:bg-white focus:outline-none focus:border-emerald-500 font-medium"
                />
              </div>

              <div>
                <label className="text-[11px] font-bold uppercase tracking-wider text-slate-500 block mb-1">
                  New Password
                </label>
                <input
                  type={showPasswords ? 'text' : 'password'}
                  required
                  value={newPassword}
                  onChange={(e) => setNewPassword(e.target.value)}
                  className="w-full px-3.5 py-2.5 text-xs bg-slate-50 border border-slate-300 rounded-xl focus:bg-white focus:outline-none focus:border-emerald-500 font-medium"
                />
                <div className="mt-1.5 flex flex-wrap gap-2 text-[10px] font-semibold">
                  <span className={passwordLongEnough ? 'text-emerald-600' : 'text-slate-400'}>
                    • 8+ chars
                  </span>
                  <span className={passwordHasLetter ? 'text-emerald-600' : 'text-slate-400'}>
                    • 1+ letter
                  </span>
                  <span className={passwordHasDigit ? 'text-emerald-600' : 'text-slate-400'}>
                    • 1+ number
                  </span>
                </div>
              </div>

              <div>
                <label className="text-[11px] font-bold uppercase tracking-wider text-slate-500 block mb-1">
                  Confirm New Password
                </label>
                <input
                  type={showPasswords ? 'text' : 'password'}
                  required
                  value={confirmPassword}
                  onChange={(e) => setConfirmPassword(e.target.value)}
                  className="w-full px-3.5 py-2.5 text-xs bg-slate-50 border border-slate-300 rounded-xl focus:bg-white focus:outline-none focus:border-emerald-500 font-medium"
                />
              </div>

              <div className="flex justify-end pt-1">
                <button
                  type="submit"
                  disabled={savingPassword}
                  className="px-4 py-2.5 rounded-xl bg-emerald-500 hover:bg-emerald-400 text-slate-950 font-bold text-xs shadow-sm transition cursor-pointer disabled:opacity-60"
                >
                  {savingPassword ? 'Updating...' : 'Update Password'}
                </button>
              </div>
            </form>
          )}

          {activeTab === 'sessions' && (
            <div className="space-y-3">
              <div className="flex items-center justify-between">
                <p className="text-xs text-slate-500">
                  Active rotating refresh sessions for your account.
                </p>
                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    onClick={loadSessions}
                    disabled={loadingSessions}
                    className="px-2.5 py-1.5 rounded-lg bg-slate-100 hover:bg-slate-200 text-slate-700 text-[11px] font-semibold inline-flex items-center gap-1 cursor-pointer"
                  >
                    <RefreshCw className={`w-3 h-3 ${loadingSessions ? 'animate-spin' : ''}`} />
                    <span>Refresh</span>
                  </button>
                  <button
                    type="button"
                    onClick={handleLogoutAll}
                    disabled={revokingAll}
                    className="px-2.5 py-1.5 rounded-lg bg-rose-50 hover:bg-rose-100 text-rose-700 border border-rose-200 text-[11px] font-bold inline-flex items-center gap-1 cursor-pointer disabled:opacity-60"
                  >
                    <LogOut className="w-3 h-3" />
                    <span>{revokingAll ? 'Signing out...' : 'Sign Out All Devices'}</span>
                  </button>
                </div>
              </div>

              {loadingSessions ? (
                <div className="py-8 text-center text-xs text-slate-500">Loading active sessions...</div>
              ) : sessions.length === 0 ? (
                <div className="py-8 text-center text-xs text-slate-500">No active sessions found.</div>
              ) : (
                <div className="space-y-2">
                  {sessions.map((s) => (
                    <div
                      key={s.id}
                      className="p-3 rounded-2xl border border-slate-200 bg-slate-50 flex items-center justify-between gap-3 text-xs"
                    >
                      <div className="space-y-0.5 min-w-0">
                        <div className="flex items-center gap-2 flex-wrap">
                          <span className="font-mono font-bold text-slate-800">{s.client_ip || 'Unknown IP'}</span>
                          {s.is_current && (
                            <span className="px-2 py-0.5 rounded-full text-[10px] font-bold bg-emerald-100 text-emerald-800 border border-emerald-300">
                              This Session
                            </span>
                          )}
                          {s.remember_me && (
                            <span className="px-2 py-0.5 rounded-full text-[10px] font-semibold bg-slate-200 text-slate-700">
                              30d Remembered
                            </span>
                          )}
                        </div>
                        <p className="text-[11px] text-slate-500 truncate max-w-sm" title={s.user_agent}>
                          {s.user_agent || 'Browser / API Client'}
                        </p>
                        <p className="text-[10px] font-mono text-slate-400">
                          Last active: {new Date(s.last_used_at).toLocaleString()}
                        </p>
                      </div>
                      <button
                        type="button"
                        onClick={() => handleRevokeSession(s)}
                        disabled={revokingId === s.id}
                        className="px-2.5 py-1.5 rounded-xl bg-white hover:bg-rose-50 text-rose-700 border border-rose-200 text-[11px] font-bold inline-flex items-center gap-1 shrink-0 cursor-pointer disabled:opacity-50"
                        title={s.is_current ? 'Revoke current session and sign out' : 'Revoke this session'}
                      >
                        <Trash2 className="w-3 h-3" />
                        <span>{revokingId === s.id ? '...' : 'Revoke'}</span>
                      </button>
                    </div>
                  ))}
                </div>
              )}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
