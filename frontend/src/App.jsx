import React, { useState, useEffect, useCallback, useRef } from 'react';
import AuthScreen from './components/AuthScreen';
import AdminDashboard from './components/AdminDashboard';
import UserDashboard from './components/UserDashboard';
import {
  fetchMe,
  logout,
  clearStoredAuth,
  updateStoredUser,
  exchangeGoogleAuthCode,
} from './api';

function readInitialUser() {
  try {
    const sessionUser = sessionStorage.getItem('iot_user');
    if (sessionUser) return JSON.parse(sessionUser);
    if (localStorage.getItem('iot_remember_me') === '1') {
      const remembered = localStorage.getItem('iot_user');
      if (remembered) return JSON.parse(remembered);
    }
    return null;
  } catch {
    return null;
  }
}

export default function App() {
  // Always lock to clean Enterprise Light Mode
  useEffect(() => {
    document.documentElement.classList.remove('dark');
    localStorage.removeItem('iot_theme');
  }, []);

  const [currentUser, setCurrentUser] = useState(readInitialUser);
  const [isCheckingSession, setIsCheckingSession] = useState(() => {
    const params = new URLSearchParams(window.location.search);
    return Boolean(readInitialUser()) || params.has('google_code');
  });
  const [initialAuthError, setInitialAuthError] = useState('');
  const googleHandledRef = useRef(false);

  // When an admin selects a user to inspect, view that user's dashboard directly
  const [impersonatedUser, setImpersonatedUser] = useState(null);

  const handleLoginSuccess = (user) => {
    setCurrentUser(user);
    setImpersonatedUser(null);
    updateStoredUser(user);
  };

  const handleUserUpdated = (updatedUser) => {
    if (!updatedUser) return;
    setCurrentUser(updatedUser);
    updateStoredUser(updatedUser);
  };

  const handleLogout = useCallback(async () => {
    await logout();
    clearStoredAuth();
    setCurrentUser(null);
    setImpersonatedUser(null);
  }, []);

  // Handle Google OAuth callback (?google_code=... or ?auth_error=...) or validate stored session on mount
  useEffect(() => {
    let active = true;
    const bootstrapAuth = async () => {
      const params = new URLSearchParams(window.location.search);
      const googleCode = params.get('google_code');
      const authError = params.get('auth_error');

      if ((googleCode || authError) && !googleHandledRef.current) {
        googleHandledRef.current = true;
        params.delete('google_code');
        params.delete('auth_error');
        const cleanedQuery = params.toString();
        const nextUrl = window.location.pathname + (cleanedQuery ? `?${cleanedQuery}` : '') + window.location.hash;
        window.history.replaceState({}, '', nextUrl);

        if (authError) {
          if (active) {
            setInitialAuthError(authError);
            setIsCheckingSession(false);
          }
          return;
        }

        if (googleCode) {
          try {
            const rememberFlag = sessionStorage.getItem('iot_google_remember_me') === '1';
            sessionStorage.removeItem('iot_google_remember_me');
            const data = await exchangeGoogleAuthCode(googleCode, rememberFlag);
            if (!active) return;
            if (data?.user) {
              setCurrentUser(data.user);
              setImpersonatedUser(null);
            }
          } catch (err) {
            if (active) {
              setInitialAuthError(err.message || 'Google sign-in failed.');
            }
          } finally {
            if (active) setIsCheckingSession(false);
          }
          return;
        }
      }

      if (!readInitialUser()) {
        if (active) setIsCheckingSession(false);
        return;
      }
      const verifiedUser = await fetchMe();
      if (!active) return;
      if (verifiedUser) {
        setCurrentUser(verifiedUser);
      } else {
        clearStoredAuth();
        setCurrentUser(null);
        setImpersonatedUser(null);
      }
      setIsCheckingSession(false);
    };
    bootstrapAuth();
    return () => {
      active = false;
    };
  }, []);

  // Automatically log out if refresh fails or session is revoked remotely
  useEffect(() => {
    const onAuthExpired = () => {
      clearStoredAuth();
      setCurrentUser(null);
      setImpersonatedUser(null);
    };
    window.addEventListener('iot:auth-expired', onAuthExpired);
    return () => window.removeEventListener('iot:auth-expired', onAuthExpired);
  }, []);

  if (isCheckingSession) {
    return (
      <div className="min-h-screen bg-slate-50 flex items-center justify-center text-xs font-semibold text-slate-500">
        Verifying authenticated session...
      </div>
    );
  }

  // 1. If not authenticated -> ALWAYS show Login / Registration Page first
  if (!currentUser) {
    return <AuthScreen onLoginSuccess={handleLoginSuccess} initialError={initialAuthError} />;
  }

  // 2. If Admin is viewing a specific user -> Route directly to that user's dashboard with return capability
  if (currentUser.role === 'admin' && impersonatedUser) {
    return (
      <UserDashboard
        currentUser={impersonatedUser}
        onLogout={handleLogout}
        onUserUpdated={handleUserUpdated}
        adminUser={currentUser}
        onBackToAdmin={() => setImpersonatedUser(null)}
      />
    );
  }

  // 3. If Admin -> Route to dedicated Admin Page
  if (currentUser.role === 'admin') {
    return (
      <AdminDashboard
        currentUser={currentUser}
        onLogout={handleLogout}
        onUserUpdated={handleUserUpdated}
        onForwardToUser={(user) => setImpersonatedUser(user)}
      />
    );
  }

  // 4. If Regular User -> Route to dedicated User Page
  return (
    <UserDashboard
      currentUser={currentUser}
      onLogout={handleLogout}
      onUserUpdated={handleUserUpdated}
    />
  );
}
