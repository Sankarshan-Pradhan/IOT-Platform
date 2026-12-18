import React, { useState, useEffect } from 'react';
import {
  Activity,
  User,
  Lock,
  Mail,
  Phone,
  ShieldCheck,
  ArrowRight,
  ArrowLeft,
  AlertCircle,
  CheckCircle2,
  KeyRound,
  UserPlus,
  LogIn,
  Sparkles,
  Eye,
  EyeOff,
  Smartphone,
  RefreshCw,
  Copy,
  Check,
} from 'lucide-react';
import {
  login,
  register,
  verifyRegisterOTP,
  resendRegisterOTP,
  requestPasswordReset,
  resendPasswordResetOTP,
  confirmPasswordReset,
  requestUserIDRecovery,
  resendUserIDRecoveryOTP,
  confirmUserIDRecovery,
  fetchGoogleAuthConfig,
  getGoogleLoginUrl,
} from '../api';

function DevOtpPreviewBanner({ deliveryMode, devOtpHint, onUseCode }) {
  if (deliveryMode !== 'dev_console' || !devOtpHint) return null;
  return (
    <div className="p-3 rounded-2xl bg-amber-50 border border-amber-200 flex items-center justify-between gap-2 text-xs text-amber-900">
      <div>
        <span className="font-bold">Dev SMS Preview:</span>{' '}
        <span className="font-mono font-extrabold tracking-widest">{devOtpHint}</span>
      </div>
      <button
        type="button"
        onClick={() => onUseCode(devOtpHint)}
        className="px-2.5 py-1 rounded-lg bg-amber-200/80 hover:bg-amber-300 text-amber-950 font-bold text-[11px] cursor-pointer"
      >
        Use Code
      </button>
    </div>
  );
}

function OtpResendFooter({
  onBack,
  backLabel,
  onResend,
  isLoading,
  resendCooldownSec,
}) {
  return (
    <div className="flex items-center justify-between pt-1 text-xs">
      <button
        type="button"
        onClick={onBack}
        disabled={isLoading}
        className="text-slate-500 hover:text-slate-900 font-semibold inline-flex items-center gap-1 cursor-pointer"
      >
        <ArrowLeft className="w-3.5 h-3.5" />
        <span>{backLabel}</span>
      </button>

      <button
        type="button"
        onClick={onResend}
        disabled={isLoading || resendCooldownSec > 0}
        className="text-emerald-700 hover:text-emerald-800 font-bold inline-flex items-center gap-1 disabled:text-slate-400 cursor-pointer disabled:cursor-not-allowed"
      >
        <RefreshCw className="w-3.5 h-3.5" />
        <span>
          {resendCooldownSec > 0 ? `Resend OTP (${resendCooldownSec}s)` : 'Resend OTP'}
        </span>
      </button>
    </div>
  );
}

function GoogleLogoIcon() {
  return (
    <svg className="w-4 h-4 flex-shrink-0" viewBox="0 0 24 24" aria-hidden="true">
      <path
        fill="#4285F4"
        d="M23.745 12.27c0-.7-.06-1.4-.19-2.07H12v4.51h6.6c-.29 1.52-1.14 2.82-2.4 3.68v3.05h3.88c2.27-2.09 3.665-5.17 3.665-9.17Z"
      />
      <path
        fill="#34A853"
        d="M12 24c3.24 0 5.95-1.08 7.93-2.91l-3.88-3.05c-1.08.72-2.45 1.16-4.05 1.16-3.12 0-5.77-2.11-6.72-4.96H1.29v3.14C3.26 21.3 7.31 24 12 24Z"
      />
      <path
        fill="#FBBC05"
        d="M5.28 14.24c-.24-.72-.38-1.49-.38-2.24s.14-1.52.38-2.24V6.62H1.29C.47 8.24 0 10.06 0 12s.47 3.76 1.29 5.38l3.99-3.14Z"
      />
      <path
        fill="#EA4335"
        d="M12 4.75c1.77 0 3.35.61 4.6 1.8l3.42-3.42C17.95 1.19 15.24 0 12 0 7.31 0 3.26 2.7 1.29 6.62l3.99 3.14c.95-2.85 3.6-4.96 6.72-4.96Z"
      />
    </svg>
  );
}

export default function AuthScreen({ onLoginSuccess, initialError = '' }) {
  const [mode, setMode] = useState('login'); // 'login' | 'register' | 'reset' | 'recover-id'
  const [regStep, setRegStep] = useState('form'); // 'form' | 'otp'
  const [resetStep, setResetStep] = useState('request'); // 'request' | 'confirm'
  const [recoverIdStep, setRecoverIdStep] = useState('request'); // 'request' | 'confirm' | 'result'

  // Login State
  const [loginId, setLoginId] = useState('');
  const [loginPassword, setLoginPassword] = useState('');
  const [rememberMe, setRememberMe] = useState(false);
  const [showLoginPassword, setShowLoginPassword] = useState(false);

  // Register State
  const [regName, setRegName] = useState('');
  const [regMobile, setRegMobile] = useState('');
  const [regEmail, setRegEmail] = useState('');
  const [regUsername, setRegUsername] = useState('');
  const [regPassword, setRegPassword] = useState('');
  const [regConfirmPassword, setRegConfirmPassword] = useState('');
  const [showRegPassword, setShowRegPassword] = useState(false);

  // Mobile OTP Challenge State
  const [otpChallengeId, setOtpChallengeId] = useState('');
  const [otpMaskedMobile, setOtpMaskedMobile] = useState('');
  const [otpCode, setOtpCode] = useState('');
  const [otpExpiresSec, setOtpExpiresSec] = useState(0);
  const [resendCooldownSec, setResendCooldownSec] = useState(0);
  const [devOtpHint, setDevOtpHint] = useState('');
  const [deliveryMode, setDeliveryMode] = useState('');

  // Forgot / Reset Password State
  const [resetIdentifier, setResetIdentifier] = useState('');
  const [resetChallengeId, setResetChallengeId] = useState('');
  const [resetMaskedMobile, setResetMaskedMobile] = useState('');
  const [resetOtpCode, setResetOtpCode] = useState('');
  const [resetNewPassword, setResetNewPassword] = useState('');
  const [resetConfirmPassword, setResetConfirmPassword] = useState('');
  const [showResetPassword, setShowResetPassword] = useState(false);

  // Forgot User ID State
  const [recoverIdIdentifier, setRecoverIdIdentifier] = useState('');
  const [recoverIdChallengeId, setRecoverIdChallengeId] = useState('');
  const [recoverIdMaskedMobile, setRecoverIdMaskedMobile] = useState('');
  const [recoverIdOtpCode, setRecoverIdOtpCode] = useState('');
  const [recoveredUser, setRecoveredUser] = useState(null);
  const [copiedRecoveredId, setCopiedRecoveredId] = useState(false);

  // Status & Feedback
  const [error, setError] = useState(initialError || '');
  const [successMsg, setSuccessMsg] = useState('');
  const [isLoading, setIsLoading] = useState(false);
  const [googleConfig, setGoogleConfig] = useState({ enabled: false, checked: false });

  useEffect(() => {
    if (initialError) {
      setError(initialError);
    }
  }, [initialError]);

  useEffect(() => {
    let active = true;
    fetchGoogleAuthConfig().then((cfg) => {
      if (active) {
        setGoogleConfig({ enabled: Boolean(cfg?.enabled), checked: true });
      }
    });
    return () => {
      active = false;
    };
  }, []);

  const handleGoogleSignIn = () => {
    setError('');
    setSuccessMsg('');
    if (!googleConfig.enabled) {
      setError('Google Sign-In is not configured on this server yet. Add GOOGLE_CLIENT_ID and GOOGLE_CLIENT_SECRET to .env and restart the backend.');
      return;
    }
    try {
      sessionStorage.setItem('iot_google_remember_me', rememberMe ? '1' : '0');
    } catch {
      // Ignore sessionStorage errors
    }
    window.location.href = getGoogleLoginUrl(rememberMe);
  };

  // Countdown timers for OTP expiry & resend cooldown
  useEffect(() => {
    const isRegOtp = mode === 'register' && regStep === 'otp';
    const isResetOtp = mode === 'reset' && resetStep === 'confirm';
    const isRecoverIdOtp = mode === 'recover-id' && recoverIdStep === 'confirm';
    if (!isRegOtp && !isResetOtp && !isRecoverIdOtp) return undefined;
    const timer = setInterval(() => {
      setOtpExpiresSec((s) => (s > 0 ? s - 1 : 0));
      setResendCooldownSec((s) => (s > 0 ? s - 1 : 0));
    }, 1000);
    return () => clearInterval(timer);
  }, [mode, regStep, resetStep, recoverIdStep]);

  const formatCountdown = (sec) => {
    const mins = Math.floor(sec / 60);
    const rem = sec % 60;
    return `${mins}:${String(rem).padStart(2, '0')}`;
  };

  // Password policy checks (registration & reset)
  const pwLongEnough = regPassword.length >= 8;
  const pwHasLetter = /[a-zA-Z]/.test(regPassword);
  const pwHasDigit = /[0-9]/.test(regPassword);
  const resetPwLongEnough = resetNewPassword.length >= 8;
  const resetPwHasLetter = /[a-zA-Z]/.test(resetNewPassword);
  const resetPwHasDigit = /[0-9]/.test(resetNewPassword);

  // Quick fill demo admin (development builds only)
  const fillAdmin = () => {
    setMode('login');
    setLoginId('admin');
    setLoginPassword('admin123');
    setError('');
  };

  const resetToRegisterForm = () => {
    setRegStep('form');
    setOtpCode('');
    setOtpChallengeId('');
    setDevOtpHint('');
    setError('');
    setSuccessMsg('');
  };

  const handleLoginSubmit = async (e) => {
    e.preventDefault();
    setError('');
    setSuccessMsg('');
    if (!loginId.trim() || !loginPassword) {
      setError('Please enter your User ID / Email and password.');
      return;
    }

    setIsLoading(true);
    try {
      const data = await login(loginId.trim(), loginPassword, rememberMe);
      if (onLoginSuccess) {
        onLoginSuccess(data.user);
      }
    } catch (err) {
      setError(err.message || 'Invalid user credentials. Please try again.');
    } finally {
      setIsLoading(false);
    }
  };

  const handleRegisterSubmit = async (e) => {
    e.preventDefault();
    setError('');
    setSuccessMsg('');

    if (!regName.trim() || regName.trim().length < 2) {
      setError('Please enter your full name.');
      return;
    }
    const digitsOnly = regMobile.replace(/[^0-9]/g, '');
    if (digitsOnly.length < 8 || digitsOnly.length > 15) {
      setError('Please enter a valid mobile number (8-15 digits, e.g. +15550199).');
      return;
    }
    if (!regEmail.trim() || !regEmail.includes('@')) {
      setError('Please enter a valid email address.');
      return;
    }
    if (!regUsername.trim() || regUsername.trim().length < 3) {
      setError('User ID / Username must be at least 3 characters.');
      return;
    }
    if (!pwLongEnough || !pwHasLetter || !pwHasDigit) {
      setError('Password must be at least 8 characters and include at least one letter and one number.');
      return;
    }
    if (regPassword !== regConfirmPassword) {
      setError('Passwords do not match. Please re-enter.');
      return;
    }

    setIsLoading(true);
    try {
      const data = await register({
        name: regName.trim(),
        mobile: regMobile.trim(),
        email: regEmail.trim(),
        username: regUsername.trim(),
        password: regPassword,
        remember_me: rememberMe,
      });

      if (data.otp_required && data.challenge_id) {
        setOtpChallengeId(data.challenge_id);
        setOtpMaskedMobile(data.masked_mobile || regMobile.trim());
        setOtpExpiresSec(data.expires_in_sec || 300);
        setResendCooldownSec(data.resend_after_sec || 30);
        setDeliveryMode(data.delivery_mode || '');
        setDevOtpHint(data.dev_otp || '');
        setOtpCode('');
        setRegStep('otp');
        setSuccessMsg(data.message || `Verification OTP sent to ${data.masked_mobile || regMobile}.`);
      } else if (data.token && onLoginSuccess) {
        onLoginSuccess(data.user);
      }
    } catch (err) {
      setError(err.message || 'Registration failed. Please check your details and try again.');
    } finally {
      setIsLoading(false);
    }
  };

  const handleVerifyOTPSubmit = async (e) => {
    e.preventDefault();
    setError('');
    setSuccessMsg('');
    const cleaned = otpCode.replace(/\D/g, '');
    if (cleaned.length !== 6) {
      setError('Please enter the 6-digit OTP sent to your mobile number.');
      return;
    }

    setIsLoading(true);
    try {
      const data = await verifyRegisterOTP(otpChallengeId, cleaned, rememberMe);
      setSuccessMsg('Mobile number verified! Launching your workspace...');
      setTimeout(() => {
        if (onLoginSuccess) {
          onLoginSuccess(data.user);
        }
      }, 500);
    } catch (err) {
      setError(err.message || 'Invalid or expired OTP code.');
    } finally {
      setIsLoading(false);
    }
  };

  const handleResendOTP = async () => {
    if (!otpChallengeId || resendCooldownSec > 0) return;
    setError('');
    setSuccessMsg('');
    setIsLoading(true);
    try {
      const data = await resendRegisterOTP(otpChallengeId);
      setOtpExpiresSec(data.expires_in_sec || 300);
      setResendCooldownSec(data.resend_after_sec || 30);
      setDeliveryMode(data.delivery_mode || '');
      setDevOtpHint(data.dev_otp || '');
      setOtpCode('');
      setSuccessMsg(data.message || 'A fresh OTP has been sent to your mobile number.');
    } catch (err) {
      setError(err.message || 'Could not resend OTP right now.');
    } finally {
      setIsLoading(false);
    }
  };

  const openResetFlow = (prefillIdentifier) => {
    const seed = typeof prefillIdentifier === 'string' ? prefillIdentifier : (loginId || '');
    setMode('reset');
    setResetStep('request');
    setResetIdentifier(seed);
    setResetChallengeId('');
    setResetMaskedMobile('');
    setResetOtpCode('');
    setResetNewPassword('');
    setResetConfirmPassword('');
    setDevOtpHint('');
    setDeliveryMode('');
    setError('');
    setSuccessMsg('');
  };

  const openRecoverUserIdFlow = () => {
    setMode('recover-id');
    setRecoverIdStep('request');
    setRecoverIdIdentifier(loginId.includes('@') ? loginId.trim() : '');
    setRecoverIdChallengeId('');
    setRecoverIdMaskedMobile('');
    setRecoverIdOtpCode('');
    setRecoveredUser(null);
    setCopiedRecoveredId(false);
    setDevOtpHint('');
    setDeliveryMode('');
    setError('');
    setSuccessMsg('');
  };

  const handleRequestRecoverIdSubmit = async (e) => {
    e.preventDefault();
    setError('');
    setSuccessMsg('');
    if (!recoverIdIdentifier.trim()) {
      setError('Please enter your registered Email Address or Mobile Number.');
      return;
    }
    setIsLoading(true);
    try {
      const data = await requestUserIDRecovery(recoverIdIdentifier.trim());
      setRecoverIdChallengeId(data.challenge_id);
      setRecoverIdMaskedMobile(data.masked_mobile || '');
      setOtpExpiresSec(data.expires_in_sec || 300);
      setResendCooldownSec(data.resend_after_sec || 30);
      setDeliveryMode(data.delivery_mode || '');
      setDevOtpHint(data.dev_otp || '');
      setRecoverIdOtpCode('');
      setRecoverIdStep('confirm');
      setSuccessMsg(data.message || `Recovery OTP sent to ${data.masked_mobile}.`);
    } catch (err) {
      setError(err.message || 'Could not initiate User ID recovery.');
    } finally {
      setIsLoading(false);
    }
  };

  const handleResendRecoverIdOTP = async () => {
    if (!recoverIdChallengeId || resendCooldownSec > 0) return;
    setError('');
    setSuccessMsg('');
    setIsLoading(true);
    try {
      const data = await resendUserIDRecoveryOTP(recoverIdChallengeId);
      setOtpExpiresSec(data.expires_in_sec || 300);
      setResendCooldownSec(data.resend_after_sec || 30);
      setDeliveryMode(data.delivery_mode || '');
      setDevOtpHint(data.dev_otp || '');
      setRecoverIdOtpCode('');
      setSuccessMsg(data.message || 'A fresh User ID recovery OTP was sent.');
    } catch (err) {
      setError(err.message || 'Could not resend User ID recovery OTP.');
    } finally {
      setIsLoading(false);
    }
  };

  const handleConfirmRecoverIdSubmit = async (e) => {
    e.preventDefault();
    setError('');
    setSuccessMsg('');
    const cleanedOtp = recoverIdOtpCode.replace(/\D/g, '');
    if (cleanedOtp.length !== 6) {
      setError('Please enter the 6-digit recovery OTP sent to your mobile number.');
      return;
    }
    setIsLoading(true);
    try {
      const data = await confirmUserIDRecovery(recoverIdChallengeId, cleanedOtp);
      setRecoveredUser(data);
      setRecoverIdOtpCode('');
      setDevOtpHint('');
      setCopiedRecoveredId(false);
      setRecoverIdStep('result');
      setSuccessMsg(data.message || 'Your User ID has been recovered.');
    } catch (err) {
      setError(err.message || 'OTP verification failed. Please check the code and try again.');
    } finally {
      setIsLoading(false);
    }
  };

  const handleCopyRecoveredUserId = async () => {
    if (!recoveredUser?.username) return;
    try {
      await navigator.clipboard.writeText(recoveredUser.username);
      setCopiedRecoveredId(true);
      setTimeout(() => setCopiedRecoveredId(false), 2000);
    } catch {
      // Ignore clipboard failures in restricted contexts
    }
  };

  const handleUseRecoveredUserId = () => {
    if (!recoveredUser?.username) return;
    setMode('login');
    setRecoverIdStep('request');
    setLoginId(recoveredUser.username);
    setLoginPassword('');
    setError('');
    setSuccessMsg(`User ID "${recoveredUser.username}" filled in. Enter your password to sign in.`);
  };

  const handleRequestResetSubmit = async (e) => {
    e.preventDefault();
    setError('');
    setSuccessMsg('');
    if (!resetIdentifier.trim()) {
      setError('Please enter your User ID, Email, or Mobile number.');
      return;
    }
    setIsLoading(true);
    try {
      const data = await requestPasswordReset(resetIdentifier.trim());
      setResetChallengeId(data.challenge_id);
      setResetMaskedMobile(data.masked_mobile || '');
      setOtpExpiresSec(data.expires_in_sec || 300);
      setResendCooldownSec(data.resend_after_sec || 30);
      setDeliveryMode(data.delivery_mode || '');
      setDevOtpHint(data.dev_otp || '');
      setResetOtpCode('');
      setResetStep('confirm');
      setSuccessMsg(data.message || `Reset OTP sent to ${data.masked_mobile}.`);
    } catch (err) {
      setError(err.message || 'Could not initiate password reset.');
    } finally {
      setIsLoading(false);
    }
  };

  const handleResendResetOTP = async () => {
    if (!resetChallengeId || resendCooldownSec > 0) return;
    setError('');
    setSuccessMsg('');
    setIsLoading(true);
    try {
      const data = await resendPasswordResetOTP(resetChallengeId);
      setOtpExpiresSec(data.expires_in_sec || 300);
      setResendCooldownSec(data.resend_after_sec || 30);
      setDeliveryMode(data.delivery_mode || '');
      setDevOtpHint(data.dev_otp || '');
      setResetOtpCode('');
      setSuccessMsg(data.message || 'A fresh password reset OTP was sent.');
    } catch (err) {
      setError(err.message || 'Could not resend password reset OTP.');
    } finally {
      setIsLoading(false);
    }
  };

  const handleConfirmResetSubmit = async (e) => {
    e.preventDefault();
    setError('');
    setSuccessMsg('');
    const cleanedOtp = resetOtpCode.replace(/\D/g, '');
    if (cleanedOtp.length !== 6) {
      setError('Please enter the 6-digit reset OTP sent to your mobile number.');
      return;
    }
    if (!resetPwLongEnough || !resetPwHasLetter || !resetPwHasDigit) {
      setError('New password must be at least 8 characters and include a letter and a number.');
      return;
    }
    if (resetNewPassword !== resetConfirmPassword) {
      setError('Passwords do not match.');
      return;
    }
    setIsLoading(true);
    try {
      const data = await confirmPasswordReset(resetChallengeId, cleanedOtp, resetNewPassword);
      setMode('login');
      setResetStep('request');
      if (resetIdentifier && !resetIdentifier.startsWith('+')) {
        setLoginId(resetIdentifier.trim());
      }
      setLoginPassword('');
      setResetNewPassword('');
      setResetConfirmPassword('');
      setResetOtpCode('');
      setDevOtpHint('');
      setSuccessMsg(data.message || 'Password reset successfully! Please sign in with your new password.');
    } catch (err) {
      setError(err.message || 'Password reset failed. Please verify the OTP and try again.');
    } finally {
      setIsLoading(false);
    }
  };

  return (
    <div className="min-h-screen bg-slate-50 flex flex-col justify-center py-12 sm:px-6 lg:px-8 text-slate-900 antialiased selection:bg-emerald-500/30 selection:text-emerald-700">
      {/* Platform Branding Header */}
      <div className="sm:mx-auto sm:w-full sm:max-w-md text-center">
        <div className="inline-flex items-center justify-center w-14 h-14 rounded-2xl bg-gradient-to-tr from-emerald-500 to-teal-400 shadow-lg shadow-emerald-500/25 mb-4 text-slate-950">
          <Activity className="w-8 h-8 text-slate-950" />
        </div>
        <h2 className="text-2xl sm:text-3xl font-extrabold tracking-tight text-slate-900">
          IoT Telemetry Platform
        </h2>
        <p className="mt-1.5 text-xs sm:text-sm text-slate-500 max-w-sm mx-auto">
          Multi-Tenant Time-Series Monitoring &amp; Distributed Edge Gateway
        </p>
      </div>

      {/* Main Card Container */}
      <div className="mt-8 sm:mx-auto sm:w-full sm:max-w-md px-4 sm:px-0">
        <div className="bg-white py-8 px-6 sm:px-8 shadow-xl shadow-slate-200/50 rounded-3xl border border-slate-200/80 transition-all">
          {/* Tab Navigation: Sign In vs Register */}
          <div className="grid grid-cols-2 p-1 mb-6 bg-slate-100 rounded-2xl text-xs font-bold text-slate-600">
            <button
              type="button"
              onClick={() => {
                setMode('login');
                setRegStep('form');
                setError('');
                setSuccessMsg('');
              }}
              className={`py-2.5 rounded-xl transition flex items-center justify-center gap-1.5 cursor-pointer ${
                mode === 'login'
                  ? 'bg-white text-slate-900 shadow-sm font-extrabold'
                  : 'hover:text-slate-900'
              }`}
            >
              <LogIn className="w-3.5 h-3.5 text-emerald-600" />
              <span>Sign In</span>
            </button>

            <button
              type="button"
              onClick={() => {
                setMode('register');
                setError('');
                setSuccessMsg('');
              }}
              className={`py-2.5 rounded-xl transition flex items-center justify-center gap-1.5 cursor-pointer ${
                mode === 'register'
                  ? 'bg-white text-slate-900 shadow-sm font-extrabold'
                  : 'hover:text-slate-900'
              }`}
            >
              <UserPlus className="w-3.5 h-3.5 text-emerald-600" />
              <span>Register New User</span>
            </button>
          </div>

          {/* Feedback Alert Banners */}
          {error && (
            <div className="mb-5 rounded-2xl bg-rose-50 border border-rose-200 p-3.5 flex items-start gap-2.5 text-xs text-rose-800 animate-fadeIn">
              <AlertCircle className="w-4 h-4 flex-shrink-0 text-rose-600 mt-0.5" />
              <div className="font-medium">{error}</div>
            </div>
          )}

          {successMsg && (
            <div className="mb-5 rounded-2xl bg-emerald-50 border border-emerald-200 p-3.5 flex items-start gap-2.5 text-xs text-emerald-800 animate-fadeIn">
              <CheckCircle2 className="w-4 h-4 flex-shrink-0 text-emerald-600 mt-0.5" />
              <div className="font-semibold">{successMsg}</div>
            </div>
          )}

          {/* TAB 1: SIGN IN FORM */}
          {mode === 'login' && (
            <form onSubmit={handleLoginSubmit} className="space-y-4">
              <div>
                <div className="flex items-center justify-between mb-1.5">
                  <label className="text-xs font-bold uppercase tracking-wider text-slate-500">
                    User ID or Email
                  </label>
                  <button
                    type="button"
                    onClick={openRecoverUserIdFlow}
                    className="text-xs text-emerald-700 hover:text-emerald-800 font-bold hover:underline cursor-pointer"
                  >
                    Forgot User ID?
                  </button>
                </div>
                <div className="relative">
                  <div className="absolute inset-y-0 left-0 pl-3.5 flex items-center pointer-events-none text-slate-400">
                    <User className="w-4 h-4" />
                  </div>
                  <input
                    type="text"
                    required
                    value={loginId}
                    onChange={(e) => setLoginId(e.target.value)}
                    placeholder="e.g. admin or your username"
                    className="w-full pl-10 pr-3.5 py-2.5 text-xs bg-slate-50 border border-slate-300 rounded-xl focus:bg-white focus:outline-none focus:ring-2 focus:ring-emerald-500/20 focus:border-emerald-500 transition font-medium"
                  />
                </div>
              </div>

              <div>
                <label className="text-xs font-bold uppercase tracking-wider text-slate-500 block mb-1.5">
                  Password
                </label>
                <div className="relative">
                  <div className="absolute inset-y-0 left-0 pl-3.5 flex items-center pointer-events-none text-slate-400">
                    <Lock className="w-4 h-4" />
                  </div>
                  <input
                    type={showLoginPassword ? 'text' : 'password'}
                    required
                    value={loginPassword}
                    onChange={(e) => setLoginPassword(e.target.value)}
                    placeholder="••••••••"
                    className="w-full pl-10 pr-10 py-2.5 text-xs bg-slate-50 border border-slate-300 rounded-xl focus:bg-white focus:outline-none focus:ring-2 focus:ring-emerald-500/20 focus:border-emerald-500 transition font-medium"
                  />
                  <button
                    type="button"
                    onClick={() => setShowLoginPassword((v) => !v)}
                    className="absolute inset-y-0 right-0 pr-3 flex items-center text-slate-400 hover:text-slate-700 cursor-pointer"
                    title={showLoginPassword ? 'Hide password' : 'Show password'}
                  >
                    {showLoginPassword ? <EyeOff className="w-4 h-4" /> : <Eye className="w-4 h-4" />}
                  </button>
                </div>
              </div>

              <div className="flex items-center justify-between text-xs">
                <label className="inline-flex items-center gap-2 text-slate-600 font-medium cursor-pointer select-none">
                  <input
                    type="checkbox"
                    checked={rememberMe}
                    onChange={(e) => setRememberMe(e.target.checked)}
                    className="rounded border-slate-300 text-emerald-600 focus:ring-emerald-500"
                  />
                  <span>Keep me signed in (30 days)</span>
                </label>
                <button
                  type="button"
                  onClick={openResetFlow}
                  className="text-emerald-700 hover:text-emerald-800 font-bold hover:underline cursor-pointer"
                >
                  Forgot password?
                </button>
              </div>

              {/* Demo Admin Quick Login Helper (dev builds only) */}
              {import.meta.env.DEV && (
                <div className="pt-1 flex items-center justify-between text-[11px] text-slate-500">
                  <span>Dev admin shortcut:</span>
                  <button
                    type="button"
                    onClick={fillAdmin}
                    className="px-2 py-1 rounded-lg bg-emerald-50 text-emerald-700 hover:bg-emerald-100 font-bold border border-emerald-200/60 transition cursor-pointer"
                  >
                    Fill Admin (admin / admin123)
                  </button>
                </div>
              )}

              <div className="pt-2">
                <button
                  type="submit"
                  disabled={isLoading}
                  className="w-full py-3 px-4 rounded-xl bg-emerald-500 hover:bg-emerald-400 active:scale-[0.99] text-slate-950 font-bold text-xs shadow-md shadow-emerald-500/20 transition flex items-center justify-center gap-2 disabled:opacity-60 cursor-pointer"
                >
                  {isLoading ? (
                    <span>Signing In...</span>
                  ) : (
                    <>
                      <span>Sign In to Workspaces</span>
                      <ArrowRight className="w-4 h-4" />
                    </>
                  )}
                </button>
              </div>

              {/* Google Sign-In Divider & Button */}
              <div className="relative py-1 flex items-center">
                <div className="flex-grow border-t border-slate-200" />
                <span className="px-3 text-[10px] font-bold uppercase tracking-wider text-slate-400">
                  or continue with
                </span>
                <div className="flex-grow border-t border-slate-200" />
              </div>

              <button
                type="button"
                onClick={handleGoogleSignIn}
                disabled={isLoading}
                className="w-full py-2.5 px-4 rounded-xl bg-white hover:bg-slate-50 border border-slate-300 text-slate-800 font-bold text-xs shadow-xs transition flex items-center justify-center gap-2.5 cursor-pointer disabled:opacity-60"
              >
                <GoogleLogoIcon />
                <span>Continue with Google</span>
                {googleConfig.checked && !googleConfig.enabled && (
                  <span className="text-[10px] font-semibold px-1.5 py-0.5 rounded bg-slate-100 text-slate-500">
                    Setup needed
                  </span>
                )}
              </button>

              <div className="pt-3 text-center">
                <p className="text-xs text-slate-500">
                  New to IoT Platform?{' '}
                  <button
                    type="button"
                    onClick={() => {
                      setMode('register');
                      setError('');
                    }}
                    className="text-emerald-600 font-bold hover:underline ml-1 cursor-pointer"
                  >
                    Create an account
                  </button>
                </p>
              </div>
            </form>
          )}

          {/* TAB 2, STEP 1: REGISTER NEW USER FORM */}
          {mode === 'register' && regStep === 'form' && (
            <form onSubmit={handleRegisterSubmit} className="space-y-3.5">
              {/* Full Name */}
              <div>
                <label className="text-[11px] font-bold uppercase tracking-wider text-slate-500 block mb-1">
                  Full Name
                </label>
                <div className="relative">
                  <div className="absolute inset-y-0 left-0 pl-3 flex items-center pointer-events-none text-slate-400">
                    <User className="w-3.5 h-3.5" />
                  </div>
                  <input
                    type="text"
                    required
                    value={regName}
                    onChange={(e) => setRegName(e.target.value)}
                    placeholder="e.g. Alexander Wright"
                    className="w-full pl-9 pr-3 py-2 text-xs bg-slate-50 border border-slate-300 rounded-xl focus:bg-white focus:outline-none focus:border-emerald-500 font-medium"
                  />
                </div>
              </div>

              {/* Mobile Number & Email */}
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                <div>
                  <label className="text-[11px] font-bold uppercase tracking-wider text-slate-500 block mb-1">
                    Mobile Number (OTP)
                  </label>
                  <div className="relative">
                    <div className="absolute inset-y-0 left-0 pl-3 flex items-center pointer-events-none text-slate-400">
                      <Phone className="w-3.5 h-3.5" />
                    </div>
                    <input
                      type="tel"
                      required
                      value={regMobile}
                      onChange={(e) => setRegMobile(e.target.value)}
                      placeholder="+15550199"
                      className="w-full pl-9 pr-3 py-2 text-xs bg-slate-50 border border-slate-300 rounded-xl focus:bg-white focus:outline-none focus:border-emerald-500 font-medium"
                    />
                  </div>
                </div>

                <div>
                  <label className="text-[11px] font-bold uppercase tracking-wider text-slate-500 block mb-1">
                    Email Address
                  </label>
                  <div className="relative">
                    <div className="absolute inset-y-0 left-0 pl-3 flex items-center pointer-events-none text-slate-400">
                      <Mail className="w-3.5 h-3.5" />
                    </div>
                    <input
                      type="email"
                      required
                      value={regEmail}
                      onChange={(e) => setRegEmail(e.target.value)}
                      placeholder="alex@plant.com"
                      className="w-full pl-9 pr-3 py-2 text-xs bg-slate-50 border border-slate-300 rounded-xl focus:bg-white focus:outline-none focus:border-emerald-500 font-medium"
                    />
                  </div>
                </div>
              </div>

              {/* User ID / Username */}
              <div>
                <label className="text-[11px] font-bold uppercase tracking-wider text-slate-500 block mb-1">
                  User ID (Unique Username)
                </label>
                <div className="relative">
                  <div className="absolute inset-y-0 left-0 pl-3 flex items-center pointer-events-none text-slate-400">
                    <KeyRound className="w-3.5 h-3.5" />
                  </div>
                  <input
                    type="text"
                    required
                    value={regUsername}
                    onChange={(e) => setRegUsername(e.target.value.toLowerCase().replace(/[^a-z0-9_-]/g, ''))}
                    placeholder="e.g. alex_wright"
                    className="w-full pl-9 pr-3 py-2 text-xs bg-slate-50 border border-slate-300 rounded-xl focus:bg-white focus:outline-none focus:border-emerald-500 font-mono font-medium"
                  />
                </div>
                <p className="text-[10px] text-slate-400 mt-0.5">
                  A 6-digit verification OTP will be sent to your mobile number when you click Register.
                </p>
              </div>

              {/* Password & Confirm Password */}
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                <div>
                  <label className="text-[11px] font-bold uppercase tracking-wider text-slate-500 block mb-1">
                    Password
                  </label>
                  <div className="relative">
                    <div className="absolute inset-y-0 left-0 pl-3 flex items-center pointer-events-none text-slate-400">
                      <Lock className="w-3.5 h-3.5" />
                    </div>
                    <input
                      type={showRegPassword ? 'text' : 'password'}
                      required
                      value={regPassword}
                      onChange={(e) => setRegPassword(e.target.value)}
                      placeholder="••••••••"
                      className="w-full pl-9 pr-8 py-2 text-xs bg-slate-50 border border-slate-300 rounded-xl focus:bg-white focus:outline-none focus:border-emerald-500 font-medium"
                    />
                    <button
                      type="button"
                      onClick={() => setShowRegPassword((v) => !v)}
                      className="absolute inset-y-0 right-0 pr-2.5 flex items-center text-slate-400 hover:text-slate-700 cursor-pointer"
                      title={showRegPassword ? 'Hide password' : 'Show password'}
                    >
                      {showRegPassword ? <EyeOff className="w-3.5 h-3.5" /> : <Eye className="w-3.5 h-3.5" />}
                    </button>
                  </div>
                </div>

                <div>
                  <label className="text-[11px] font-bold uppercase tracking-wider text-slate-500 block mb-1">
                    Confirm Password
                  </label>
                  <div className="relative">
                    <div className="absolute inset-y-0 left-0 pl-3 flex items-center pointer-events-none text-slate-400">
                      <ShieldCheck className="w-3.5 h-3.5" />
                    </div>
                    <input
                      type={showRegPassword ? 'text' : 'password'}
                      required
                      value={regConfirmPassword}
                      onChange={(e) => setRegConfirmPassword(e.target.value)}
                      placeholder="••••••••"
                      className="w-full pl-9 pr-3 py-2 text-xs bg-slate-50 border border-slate-300 rounded-xl focus:bg-white focus:outline-none focus:border-emerald-500 font-medium"
                    />
                  </div>
                </div>
              </div>

              {/* Password policy checklist */}
              <div className="flex flex-wrap gap-3 text-[10px] font-semibold pt-0.5">
                <span className={pwLongEnough ? 'text-emerald-600' : 'text-slate-400'}>
                  • 8+ characters
                </span>
                <span className={pwHasLetter ? 'text-emerald-600' : 'text-slate-400'}>
                  • 1+ letter
                </span>
                <span className={pwHasDigit ? 'text-emerald-600' : 'text-slate-400'}>
                  • 1+ number
                </span>
              </div>

              <div className="pt-2">
                <button
                  type="submit"
                  disabled={isLoading}
                  className="w-full py-3 px-4 rounded-xl bg-emerald-500 hover:bg-emerald-400 active:scale-[0.99] text-slate-950 font-bold text-xs shadow-md shadow-emerald-500/20 transition flex items-center justify-center gap-2 disabled:opacity-60 cursor-pointer"
                >
                  {isLoading ? (
                    <span>Sending Verification OTP...</span>
                  ) : (
                    <>
                      <Sparkles className="w-4 h-4 text-slate-950" />
                      <span>Register &amp; Send Mobile OTP</span>
                    </>
                  )}
                </button>
              </div>

              <div className="relative py-0.5 flex items-center">
                <div className="flex-grow border-t border-slate-200" />
                <span className="px-3 text-[10px] font-bold uppercase tracking-wider text-slate-400">
                  or
                </span>
                <div className="flex-grow border-t border-slate-200" />
              </div>

              <button
                type="button"
                onClick={handleGoogleSignIn}
                disabled={isLoading}
                className="w-full py-2.5 px-4 rounded-xl bg-white hover:bg-slate-50 border border-slate-300 text-slate-800 font-bold text-xs shadow-xs transition flex items-center justify-center gap-2.5 cursor-pointer disabled:opacity-60"
              >
                <GoogleLogoIcon />
                <span>Sign up with Google</span>
                {googleConfig.checked && !googleConfig.enabled && (
                  <span className="text-[10px] font-semibold px-1.5 py-0.5 rounded bg-slate-100 text-slate-500">
                    Setup needed
                  </span>
                )}
              </button>

              <div className="pt-2 text-center">
                <p className="text-xs text-slate-500">
                  Already registered?{' '}
                  <button
                    type="button"
                    onClick={() => {
                      setMode('login');
                      setError('');
                    }}
                    className="text-emerald-600 font-bold hover:underline ml-1 cursor-pointer"
                  >
                    Sign In
                  </button>
                </p>
              </div>
            </form>
          )}

          {/* TAB 2, STEP 2: VERIFY MOBILE OTP */}
          {mode === 'register' && regStep === 'otp' && (
            <form onSubmit={handleVerifyOTPSubmit} className="space-y-4">
              <div className="p-4 rounded-2xl bg-slate-50 border border-slate-200 flex items-start gap-3">
                <div className="w-9 h-9 rounded-xl bg-emerald-100 border border-emerald-200 flex items-center justify-center flex-shrink-0">
                  <Smartphone className="w-5 h-5 text-emerald-700" />
                </div>
                <div className="text-xs space-y-1">
                  <p className="font-bold text-slate-900">Verify Mobile Number</p>
                  <p className="text-slate-600">
                    Enter the 6-digit OTP sent to <strong className="font-mono text-slate-900">{otpMaskedMobile}</strong>.
                  </p>
                  <p className="text-[11px] font-mono text-slate-500">
                    {otpExpiresSec > 0
                      ? `Code expires in ${formatCountdown(otpExpiresSec)}`
                      : 'OTP expired — please resend a new code'}
                  </p>
                </div>
              </div>

              {/* Non-production dev console SMS preview */}
              <DevOtpPreviewBanner
                deliveryMode={deliveryMode}
                devOtpHint={devOtpHint}
                onUseCode={setOtpCode}
              />

              <div>
                <label className="text-[11px] font-bold uppercase tracking-wider text-slate-500 block mb-1.5">
                  6-Digit Mobile OTP
                </label>
                <input
                  type="text"
                  inputMode="numeric"
                  autoComplete="one-time-code"
                  maxLength={6}
                  required
                  value={otpCode}
                  onChange={(e) => setOtpCode(e.target.value.replace(/\D/g, '').slice(0, 6))}
                  placeholder="000000"
                  className="w-full py-3 px-4 text-center text-lg font-mono font-extrabold tracking-[0.5em] bg-slate-50 border border-slate-300 rounded-xl focus:bg-white focus:outline-none focus:ring-2 focus:ring-emerald-500/20 focus:border-emerald-500"
                />
              </div>

              <button
                type="submit"
                disabled={isLoading || otpCode.length !== 6}
                className="w-full py-3 px-4 rounded-xl bg-emerald-500 hover:bg-emerald-400 active:scale-[0.99] text-slate-950 font-bold text-xs shadow-md shadow-emerald-500/20 transition flex items-center justify-center gap-2 disabled:opacity-60 cursor-pointer"
              >
                {isLoading ? (
                  <span>Verifying OTP...</span>
                ) : (
                  <>
                    <CheckCircle2 className="w-4 h-4 text-slate-950" />
                    <span>Verify OTP &amp; Complete Registration</span>
                  </>
                )}
              </button>

              <OtpResendFooter
                onBack={resetToRegisterForm}
                backLabel="Edit Details"
                onResend={handleResendOTP}
                isLoading={isLoading}
                resendCooldownSec={resendCooldownSec}
              />
            </form>
          )}

          {/* TAB 3: FORGOT / RESET PASSWORD VIA MOBILE OTP */}
          {mode === 'reset' && resetStep === 'request' && (
            <form onSubmit={handleRequestResetSubmit} className="space-y-4">
              <div className="p-4 rounded-2xl bg-slate-50 border border-slate-200 flex items-start gap-3">
                <div className="w-9 h-9 rounded-xl bg-emerald-100 border border-emerald-200 flex items-center justify-center flex-shrink-0">
                  <KeyRound className="w-5 h-5 text-emerald-700" />
                </div>
                <div className="text-xs space-y-1">
                  <p className="font-bold text-slate-900">Reset Your Password</p>
                  <p className="text-slate-600">
                    Enter your User ID, Email, or Mobile Number. We will send a 6-digit OTP to your registered mobile number.
                  </p>
                </div>
              </div>

              <div>
                <label className="text-xs font-bold uppercase tracking-wider text-slate-500 block mb-1.5">
                  User ID, Email, or Mobile Number
                </label>
                <div className="relative">
                  <div className="absolute inset-y-0 left-0 pl-3.5 flex items-center pointer-events-none text-slate-400">
                    <User className="w-4 h-4" />
                  </div>
                  <input
                    type="text"
                    required
                    value={resetIdentifier}
                    onChange={(e) => setResetIdentifier(e.target.value)}
                    placeholder="e.g. alex_wright, alex@plant.com, or +15550199"
                    className="w-full pl-10 pr-3.5 py-2.5 text-xs bg-slate-50 border border-slate-300 rounded-xl focus:bg-white focus:outline-none focus:ring-2 focus:ring-emerald-500/20 focus:border-emerald-500 transition font-medium"
                  />
                </div>
              </div>

              <button
                type="submit"
                disabled={isLoading}
                className="w-full py-3 px-4 rounded-xl bg-emerald-500 hover:bg-emerald-400 active:scale-[0.99] text-slate-950 font-bold text-xs shadow-md shadow-emerald-500/20 transition flex items-center justify-center gap-2 disabled:opacity-60 cursor-pointer"
              >
                {isLoading ? (
                  <span>Sending Reset OTP...</span>
                ) : (
                  <>
                    <Smartphone className="w-4 h-4 text-slate-950" />
                    <span>Send Reset OTP</span>
                  </>
                )}
              </button>

              <div className="flex items-center justify-between pt-1 text-xs">
                <button
                  type="button"
                  onClick={() => {
                    setMode('login');
                    setError('');
                    setSuccessMsg('');
                  }}
                  className="font-semibold text-slate-500 hover:text-slate-900 inline-flex items-center gap-1 cursor-pointer"
                >
                  <ArrowLeft className="w-3.5 h-3.5" />
                  <span>Back to Sign In</span>
                </button>
                <button
                  type="button"
                  onClick={openRecoverUserIdFlow}
                  className="text-emerald-700 hover:text-emerald-800 font-bold hover:underline cursor-pointer"
                >
                  Forgot User ID?
                </button>
              </div>
            </form>
          )}

          {mode === 'reset' && resetStep === 'confirm' && (
            <form onSubmit={handleConfirmResetSubmit} className="space-y-4">
              <div className="p-4 rounded-2xl bg-slate-50 border border-slate-200 flex items-start gap-3">
                <div className="w-9 h-9 rounded-xl bg-emerald-100 border border-emerald-200 flex items-center justify-center flex-shrink-0">
                  <Smartphone className="w-5 h-5 text-emerald-700" />
                </div>
                <div className="text-xs space-y-1">
                  <p className="font-bold text-slate-900">Enter OTP &amp; New Password</p>
                  <p className="text-slate-600">
                    Code sent to <strong className="font-mono text-slate-900">{resetMaskedMobile}</strong>.
                  </p>
                  <p className="text-[11px] font-mono text-slate-500">
                    {otpExpiresSec > 0
                      ? `Code expires in ${formatCountdown(otpExpiresSec)}`
                      : 'OTP expired — please resend a new code'}
                  </p>
                </div>
              </div>

              <DevOtpPreviewBanner
                deliveryMode={deliveryMode}
                devOtpHint={devOtpHint}
                onUseCode={setResetOtpCode}
              />

              <div>
                <label className="text-[11px] font-bold uppercase tracking-wider text-slate-500 block mb-1.5">
                  6-Digit Reset OTP
                </label>
                <input
                  type="text"
                  inputMode="numeric"
                  autoComplete="one-time-code"
                  maxLength={6}
                  required
                  value={resetOtpCode}
                  onChange={(e) => setResetOtpCode(e.target.value.replace(/\D/g, '').slice(0, 6))}
                  placeholder="000000"
                  className="w-full py-2.5 px-4 text-center text-base font-mono font-extrabold tracking-[0.5em] bg-slate-50 border border-slate-300 rounded-xl focus:bg-white focus:outline-none focus:ring-2 focus:ring-emerald-500/20 focus:border-emerald-500"
                />
              </div>

              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                <div>
                  <label className="text-[11px] font-bold uppercase tracking-wider text-slate-500 block mb-1">
                    New Password
                  </label>
                  <div className="relative">
                    <div className="absolute inset-y-0 left-0 pl-3 flex items-center pointer-events-none text-slate-400">
                      <Lock className="w-3.5 h-3.5" />
                    </div>
                    <input
                      type={showResetPassword ? 'text' : 'password'}
                      required
                      value={resetNewPassword}
                      onChange={(e) => setResetNewPassword(e.target.value)}
                      placeholder="••••••••"
                      className="w-full pl-9 pr-8 py-2 text-xs bg-slate-50 border border-slate-300 rounded-xl focus:bg-white focus:outline-none focus:border-emerald-500 font-medium"
                    />
                    <button
                      type="button"
                      onClick={() => setShowResetPassword((v) => !v)}
                      className="absolute inset-y-0 right-0 pr-2.5 flex items-center text-slate-400 hover:text-slate-700 cursor-pointer"
                    >
                      {showResetPassword ? <EyeOff className="w-3.5 h-3.5" /> : <Eye className="w-3.5 h-3.5" />}
                    </button>
                  </div>
                </div>

                <div>
                  <label className="text-[11px] font-bold uppercase tracking-wider text-slate-500 block mb-1">
                    Confirm Password
                  </label>
                  <div className="relative">
                    <div className="absolute inset-y-0 left-0 pl-3 flex items-center pointer-events-none text-slate-400">
                      <ShieldCheck className="w-3.5 h-3.5" />
                    </div>
                    <input
                      type={showResetPassword ? 'text' : 'password'}
                      required
                      value={resetConfirmPassword}
                      onChange={(e) => setResetConfirmPassword(e.target.value)}
                      placeholder="••••••••"
                      className="w-full pl-9 pr-3 py-2 text-xs bg-slate-50 border border-slate-300 rounded-xl focus:bg-white focus:outline-none focus:border-emerald-500 font-medium"
                    />
                  </div>
                </div>
              </div>

              <div className="flex flex-wrap gap-3 text-[10px] font-semibold">
                <span className={resetPwLongEnough ? 'text-emerald-600' : 'text-slate-400'}>
                  • 8+ characters
                </span>
                <span className={resetPwHasLetter ? 'text-emerald-600' : 'text-slate-400'}>
                  • 1+ letter
                </span>
                <span className={resetPwHasDigit ? 'text-emerald-600' : 'text-slate-400'}>
                  • 1+ number
                </span>
              </div>

              <button
                type="submit"
                disabled={isLoading || resetOtpCode.length !== 6}
                className="w-full py-3 px-4 rounded-xl bg-emerald-500 hover:bg-emerald-400 active:scale-[0.99] text-slate-950 font-bold text-xs shadow-md shadow-emerald-500/20 transition flex items-center justify-center gap-2 disabled:opacity-60 cursor-pointer"
              >
                {isLoading ? (
                  <span>Resetting Password...</span>
                ) : (
                  <>
                    <CheckCircle2 className="w-4 h-4 text-slate-950" />
                    <span>Reset Password</span>
                  </>
                )}
              </button>

              <OtpResendFooter
                onBack={() => {
                  setResetStep('request');
                  setError('');
                  setSuccessMsg('');
                }}
                backLabel="Change Account"
                onResend={handleResendResetOTP}
                isLoading={isLoading}
                resendCooldownSec={resendCooldownSec}
              />
            </form>
          )}

          {/* TAB 4: FORGOT USER ID VIA MOBILE OTP */}
          {mode === 'recover-id' && recoverIdStep === 'request' && (
            <form onSubmit={handleRequestRecoverIdSubmit} className="space-y-4">
              <div className="p-4 rounded-2xl bg-slate-50 border border-slate-200 flex items-start gap-3">
                <div className="w-9 h-9 rounded-xl bg-emerald-100 border border-emerald-200 flex items-center justify-center flex-shrink-0">
                  <User className="w-5 h-5 text-emerald-700" />
                </div>
                <div className="text-xs space-y-1">
                  <p className="font-bold text-slate-900">Recover Your User ID</p>
                  <p className="text-slate-600">
                    Enter your registered Email Address or Mobile Number. We will send a 6-digit OTP to your registered mobile number.
                  </p>
                </div>
              </div>

              <div>
                <label className="text-xs font-bold uppercase tracking-wider text-slate-500 block mb-1.5">
                  Email Address or Mobile Number
                </label>
                <div className="relative">
                  <div className="absolute inset-y-0 left-0 pl-3.5 flex items-center pointer-events-none text-slate-400">
                    <Mail className="w-4 h-4" />
                  </div>
                  <input
                    type="text"
                    required
                    value={recoverIdIdentifier}
                    onChange={(e) => setRecoverIdIdentifier(e.target.value)}
                    placeholder="e.g. alex@plant.com or +15550199"
                    className="w-full pl-10 pr-3.5 py-2.5 text-xs bg-slate-50 border border-slate-300 rounded-xl focus:bg-white focus:outline-none focus:ring-2 focus:ring-emerald-500/20 focus:border-emerald-500 transition font-medium"
                  />
                </div>
              </div>

              <button
                type="submit"
                disabled={isLoading}
                className="w-full py-3 px-4 rounded-xl bg-emerald-500 hover:bg-emerald-400 active:scale-[0.99] text-slate-950 font-bold text-xs shadow-md shadow-emerald-500/20 transition flex items-center justify-center gap-2 disabled:opacity-60 cursor-pointer"
              >
                {isLoading ? (
                  <span>Sending Recovery OTP...</span>
                ) : (
                  <>
                    <Smartphone className="w-4 h-4 text-slate-950" />
                    <span>Send Recovery OTP</span>
                  </>
                )}
              </button>

              <div className="flex items-center justify-between pt-1 text-xs">
                <button
                  type="button"
                  onClick={() => {
                    setMode('login');
                    setError('');
                    setSuccessMsg('');
                  }}
                  className="font-semibold text-slate-500 hover:text-slate-900 inline-flex items-center gap-1 cursor-pointer"
                >
                  <ArrowLeft className="w-3.5 h-3.5" />
                  <span>Back to Sign In</span>
                </button>
                <button
                  type="button"
                  onClick={() => openResetFlow('')}
                  className="text-emerald-700 hover:text-emerald-800 font-bold hover:underline cursor-pointer"
                >
                  Forgot password?
                </button>
              </div>
            </form>
          )}

          {mode === 'recover-id' && recoverIdStep === 'confirm' && (
            <form onSubmit={handleConfirmRecoverIdSubmit} className="space-y-4">
              <div className="p-4 rounded-2xl bg-slate-50 border border-slate-200 flex items-start gap-3">
                <div className="w-9 h-9 rounded-xl bg-emerald-100 border border-emerald-200 flex items-center justify-center flex-shrink-0">
                  <Smartphone className="w-5 h-5 text-emerald-700" />
                </div>
                <div className="text-xs space-y-1">
                  <p className="font-bold text-slate-900">Verify Mobile OTP</p>
                  <p className="text-slate-600">
                    Code sent to <strong className="font-mono text-slate-900">{recoverIdMaskedMobile}</strong>.
                  </p>
                  <p className="text-[11px] font-mono text-slate-500">
                    {otpExpiresSec > 0
                      ? `Code expires in ${formatCountdown(otpExpiresSec)}`
                      : 'OTP expired — please resend a new code'}
                  </p>
                </div>
              </div>

              <DevOtpPreviewBanner
                deliveryMode={deliveryMode}
                devOtpHint={devOtpHint}
                onUseCode={setRecoverIdOtpCode}
              />

              <div>
                <label className="text-[11px] font-bold uppercase tracking-wider text-slate-500 block mb-1.5">
                  6-Digit Recovery OTP
                </label>
                <input
                  type="text"
                  inputMode="numeric"
                  autoComplete="one-time-code"
                  maxLength={6}
                  required
                  value={recoverIdOtpCode}
                  onChange={(e) => setRecoverIdOtpCode(e.target.value.replace(/\D/g, '').slice(0, 6))}
                  placeholder="000000"
                  className="w-full py-2.5 px-4 text-center text-base font-mono font-extrabold tracking-[0.5em] bg-slate-50 border border-slate-300 rounded-xl focus:bg-white focus:outline-none focus:ring-2 focus:ring-emerald-500/20 focus:border-emerald-500"
                />
              </div>

              <button
                type="submit"
                disabled={isLoading || recoverIdOtpCode.length !== 6}
                className="w-full py-3 px-4 rounded-xl bg-emerald-500 hover:bg-emerald-400 active:scale-[0.99] text-slate-950 font-bold text-xs shadow-md shadow-emerald-500/20 transition flex items-center justify-center gap-2 disabled:opacity-60 cursor-pointer"
              >
                {isLoading ? (
                  <span>Verifying OTP...</span>
                ) : (
                  <>
                    <CheckCircle2 className="w-4 h-4 text-slate-950" />
                    <span>Verify OTP &amp; Reveal User ID</span>
                  </>
                )}
              </button>

              <OtpResendFooter
                onBack={() => {
                  setRecoverIdStep('request');
                  setError('');
                  setSuccessMsg('');
                }}
                backLabel="Change Email / Mobile"
                onResend={handleResendRecoverIdOTP}
                isLoading={isLoading}
                resendCooldownSec={resendCooldownSec}
              />
            </form>
          )}

          {mode === 'recover-id' && recoverIdStep === 'result' && recoveredUser && (
            <div className="space-y-4">
              <div className="p-4 rounded-2xl bg-emerald-50/70 border border-emerald-200 space-y-3">
                <div className="flex items-start gap-3">
                  <div className="w-9 h-9 rounded-xl bg-emerald-100 border border-emerald-200 flex items-center justify-center flex-shrink-0">
                    <KeyRound className="w-5 h-5 text-emerald-700" />
                  </div>
                  <div className="text-xs space-y-0.5">
                    <p className="font-bold text-slate-900">Your Registered User ID</p>
                    {recoveredUser.name && (
                      <p className="text-slate-600">
                        {recoveredUser.name}
                        {recoveredUser.masked_email ? ` • ${recoveredUser.masked_email}` : ''}
                      </p>
                    )}
                  </div>
                </div>

                <div className="flex items-center justify-between gap-2 px-3.5 py-2.5 rounded-xl bg-white border border-emerald-200">
                  <span className="font-mono text-sm font-extrabold text-slate-900 tracking-wide break-all">
                    {recoveredUser.username}
                  </span>
                  <button
                    type="button"
                    onClick={handleCopyRecoveredUserId}
                    className="px-2.5 py-1 rounded-lg bg-slate-100 hover:bg-slate-200 text-slate-700 font-bold text-[11px] inline-flex items-center gap-1 cursor-pointer flex-shrink-0"
                  >
                    {copiedRecoveredId ? (
                      <>
                        <Check className="w-3.5 h-3.5 text-emerald-600" />
                        <span>Copied</span>
                      </>
                    ) : (
                      <>
                        <Copy className="w-3.5 h-3.5" />
                        <span>Copy</span>
                      </>
                    )}
                  </button>
                </div>
              </div>

              <button
                type="button"
                onClick={handleUseRecoveredUserId}
                className="w-full py-3 px-4 rounded-xl bg-emerald-500 hover:bg-emerald-400 active:scale-[0.99] text-slate-950 font-bold text-xs shadow-md shadow-emerald-500/20 transition flex items-center justify-center gap-2 cursor-pointer"
              >
                <span>Sign In with This User ID</span>
                <ArrowRight className="w-4 h-4" />
              </button>

              <div className="flex items-center justify-between pt-1 text-xs">
                <button
                  type="button"
                  onClick={() => openRecoverUserIdFlow()}
                  className="text-slate-500 hover:text-slate-900 font-semibold inline-flex items-center gap-1 cursor-pointer"
                >
                  <ArrowLeft className="w-3.5 h-3.5" />
                  <span>Try Another Account</span>
                </button>
                <button
                  type="button"
                  onClick={() => openResetFlow(recoveredUser.username)}
                  className="text-emerald-700 hover:text-emerald-800 font-bold hover:underline cursor-pointer"
                >
                  Forgot password too?
                </button>
              </div>
            </div>
          )}
        </div>

        {/* Security Footer */}
        <div className="mt-6 text-center text-xs text-slate-400 flex items-center justify-center gap-2">
          <ShieldCheck className="w-3.5 h-3.5 text-emerald-600" />
          <span>Protected by Mobile OTP Verification, Rotating Sessions &amp; HS256 JWT</span>
        </div>
      </div>
    </div>
  );
}
