import React, { useState, useEffect, useCallback } from 'react';
import { Cpu, Plus, Wifi, Copy, Check, ShieldCheck, ArrowRight, Key, Trash2, Radio, Pencil, X, Eye, EyeOff, RotateCw, ShieldAlert, Lock, KeyRound, FileText, Download } from 'lucide-react';
import {
  revealDeviceToken,
  regenerateDeviceToken,
  fetchDeviceCertificates,
  revokeDeviceCertificate,
  revokeDeviceAccess,
  restoreDeviceAccess,
  fetchProvisioningConfig,
  fetchProvisioningAuditLogs,
  getDeviceCACertDownloadUrl,
  getProvisioningCRLDownloadUrl
} from '../api';

export default function DevicesView({
  devices,
  channels = [],
  latestDataMap,
  activeTenantId = '',
  freshDeviceTokens = {},
  onTokenRotated,
  onOpenAddDevice,
  onOpenClaimDevice,
  onSelectDevice,
  onNavigateToDashboard,
  onUpdateDevice,
  onDeleteDevice,
  onResetAllDevices,
  onDevicesChanged,
  isAdmin = false,
}) {
  const [copiedId, setCopiedId] = useState(null);
  const [editingDevice, setEditingDevice] = useState(null);
  const [editName, setEditName] = useState('');
  const [editType, setEditType] = useState('');
  const [isSavingEdit, setIsSavingEdit] = useState(false);
  const [revealedTokens, setRevealedTokens] = useState({});
  const [visibleTokens, setVisibleTokens] = useState({});
  const [loadingTokenId, setLoadingTokenId] = useState(null);
  const [tokenFeedback, setTokenFeedback] = useState({});
  const [certsDevice, setCertsDevice] = useState(null);
  const [deviceCerts, setDeviceCerts] = useState([]);
  const [isLoadingCerts, setIsLoadingCerts] = useState(false);
  const [provConfig, setProvConfig] = useState(null);
  const [isAuditModalOpen, setIsAuditModalOpen] = useState(false);
  const [auditEvents, setAuditEvents] = useState([]);
  const [isLoadingAudit, setIsLoadingAudit] = useState(false);

  const loadProvisioningStatus = useCallback(async () => {
    const cfg = await fetchProvisioningConfig();
    if (cfg) setProvConfig(cfg);
  }, []);

  useEffect(() => {
    loadProvisioningStatus();
  }, [loadProvisioningStatus]);

  const handleOpenAuditModal = async () => {
    setIsAuditModalOpen(true);
    setIsLoadingAudit(true);
    try {
      const list = await fetchProvisioningAuditLogs(activeTenantId || '');
      setAuditEvents(list);
    } finally {
      setIsLoadingAudit(false);
    }
  };

  const openEditModal = (device) => {
    setEditingDevice(device);
    setEditName(device.name || device.device_id);
    setEditType(device.device_type || 'ESP32 + DHT22');
  };

  const handleSaveEdit = async (e) => {
    e.preventDefault();
    if (!editingDevice || !onUpdateDevice || !editName.trim()) return;
    setIsSavingEdit(true);
    try {
      await onUpdateDevice(editingDevice.device_id, {
        name: editName.trim(),
        device_type: editType.trim() || 'ESP32 + DHT22',
      });
      setEditingDevice(null);
    } catch (err) {
      alert(`Could not update device: ${err.message}`);
    } finally {
      setIsSavingEdit(false);
    }
  };

  const handleCopy = (id, keySuffix = '') => {
    navigator.clipboard.writeText(id);
    const copyKey = keySuffix ? `${keySuffix}:${id}` : id;
    setCopiedId(copyKey);
    setTimeout(() => setCopiedId(null), 2000);
  };

  const maskDisplayToken = (tok) => {
    if (!tok) return 'Not provisioned';
    if (tok.includes('••••')) return tok;
    if (tok.length <= 12) return '••••';
    return `${tok.slice(0, 8)}••••${tok.slice(-4)}`;
  };

  const setCardTokenNotice = (deviceId, type, text) => {
    setTokenFeedback((prev) => ({ ...prev, [deviceId]: { type, text } }));
    setTimeout(() => {
      setTokenFeedback((prev) => {
        if (!prev[deviceId]) return prev;
        const next = { ...prev };
        delete next[deviceId];
        return next;
      });
    }, 4000);
  };

  const getKnownRawToken = (device) => {
    const fresh = freshDeviceTokens[device.device_id];
    if (fresh && !fresh.includes('••••')) return fresh;
    const revealed = revealedTokens[device.device_id];
    if (revealed && !revealed.includes('••••')) return revealed;
    if (device.auth_token && !device.auth_token.includes('••••')) return device.auth_token;
    return '';
  };

  const handleToggleTokenVisibility = async (device) => {
    const devId = device.device_id;
    const isCurrentlyVisible = Boolean(visibleTokens[devId]);
    if (isCurrentlyVisible) {
      setVisibleTokens((prev) => ({ ...prev, [devId]: false }));
      return;
    }

    const existing = getKnownRawToken(device);
    if (existing) {
      setVisibleTokens((prev) => ({ ...prev, [devId]: true }));
      return;
    }

    setLoadingTokenId(devId);
    try {
      const res = await revealDeviceToken(devId, device.tenant_id || activeTenantId || '');
      if (res?.auth_token) {
        setRevealedTokens((prev) => ({ ...prev, [devId]: res.auth_token }));
        setVisibleTokens((prev) => ({ ...prev, [devId]: true }));
        if (onTokenRotated) onTokenRotated(devId, res.auth_token);
      }
    } catch (err) {
      setCardTokenNotice(devId, 'error', err.message || 'Click Rotate to generate a viewable token.');
    } finally {
      setLoadingTokenId(null);
    }
  };

  const handleCopyAuthToken = async (device) => {
    const devId = device.device_id;
    let rawTok = getKnownRawToken(device);
    if (!rawTok) {
      setLoadingTokenId(devId);
      try {
        const res = await revealDeviceToken(devId, device.tenant_id || activeTenantId || '');
        rawTok = res?.auth_token || '';
        if (rawTok) {
          setRevealedTokens((prev) => ({ ...prev, [devId]: rawTok }));
          if (onTokenRotated) onTokenRotated(devId, rawTok);
        }
      } catch (err) {
        setCardTokenNotice(devId, 'error', err.message || 'Click Rotate to generate a copyable token.');
        setLoadingTokenId(null);
        return;
      } finally {
        setLoadingTokenId(null);
      }
    }
    if (!rawTok) return;
    navigator.clipboard.writeText(rawTok);
    setCopiedId(`token:${devId}`);
    setCardTokenNotice(devId, 'success', 'Auth token copied to clipboard.');
    setTimeout(() => setCopiedId(null), 2000);
  };

  const handleRotateAuthToken = async (device) => {
    const devId = device.device_id;
    setLoadingTokenId(devId);
    try {
      const res = await regenerateDeviceToken(devId, device.tenant_id || activeTenantId || '');
      const newTok = res?.auth_token;
      if (newTok) {
        setRevealedTokens((prev) => ({ ...prev, [devId]: newTok }));
        setVisibleTokens((prev) => ({ ...prev, [devId]: true }));
        if (onTokenRotated) onTokenRotated(devId, newTok);
        navigator.clipboard.writeText(newTok);
        setCopiedId(`token:${devId}`);
        setCardTokenNotice(devId, 'success', 'New token generated & copied to clipboard.');
        setTimeout(() => setCopiedId(null), 2500);
      }
    } catch (err) {
      setCardTokenNotice(devId, 'error', `Rotate failed: ${err.message}`);
    } finally {
      setLoadingTokenId(null);
    }
  };

  const handleOpenCertsModal = async (device) => {
    setCertsDevice(device);
    setIsLoadingCerts(true);
    try {
      const list = await fetchDeviceCertificates(device.device_id, device.tenant_id || activeTenantId || '');
      setDeviceCerts(list);
    } catch (err) {
      setCardTokenNotice(device.device_id, 'error', err.message);
      setCertsDevice(null);
    } finally {
      setIsLoadingCerts(false);
    }
  };

  const handleRevokeCert = async (serial) => {
    if (!certsDevice) return;
    if (!window.confirm(`Revoke certificate ${serial.slice(0, 12)}...? The device will lose mTLS access until re-claimed.`)) return;
    try {
      await revokeDeviceCertificate(certsDevice.device_id, serial, certsDevice.tenant_id || activeTenantId || '', 'Revoked via dashboard');
      const list = await fetchDeviceCertificates(certsDevice.device_id, certsDevice.tenant_id || activeTenantId || '');
      setDeviceCerts(list);
      if (onDevicesChanged) await onDevicesChanged();
    } catch (err) {
      alert(`Failed revoking certificate: ${err.message}`);
    }
  };

  const handleToggleRevokeDevice = async (device) => {
    const isRevoked = device.status === 'revoked' || Boolean(device.revoked_at);
    const tenant = device.tenant_id || activeTenantId || '';
    try {
      if (isRevoked) {
        await restoreDeviceAccess(device.device_id, tenant);
        setCardTokenNotice(device.device_id, 'success', 'Device restored. Re-claim if prior certs were revoked.');
      } else {
        if (!window.confirm(`Quarantine & revoke access for "${device.name || device.device_id}"? Telemetry history will be preserved.`)) return;
        await revokeDeviceAccess(device.device_id, tenant, 'Revoked via dashboard');
        setCardTokenNotice(device.device_id, 'error', 'Device revoked & quarantined.');
      }
      if (onDevicesChanged) await onDevicesChanged();
    } catch (err) {
      setCardTokenNotice(device.device_id, 'error', err.message);
    }
  };

  return (
    <div className="space-y-6">
      
      {/* Header */}
      <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-4 pb-4 border-b border-slate-200 dark:border-slate-800">
        <div>
          <h2 className="text-xl font-bold text-slate-900 dark:text-white flex items-center gap-2.5">
            <Cpu className="w-6 h-6 text-emerald-500" />
            <span>Clients & Edge Devices</span>
          </h2>
          <p className="text-xs text-slate-500 dark:text-slate-400 mt-1">
            Registered ESP32 microcontrollers streaming live telemetry over MQTT.
          </p>
        </div>

        <div className="flex items-center gap-2">
          {!isAdmin ? (
            <>
              {devices && devices.length > 0 && (
                <button
                  onClick={() => {
                    if (window.confirm('Are you sure you want to clear all devices and telemetry from this workspace?')) {
                      onResetAllDevices();
                    }
                  }}
                  className="px-3.5 py-2 rounded-xl bg-rose-50 hover:bg-rose-100 text-rose-700 dark:bg-rose-500/10 dark:hover:bg-rose-500/20 dark:text-rose-400 border border-rose-200 dark:border-rose-500/30 font-bold text-xs flex items-center gap-1.5 transition shadow-sm"
                  title="Clear all test devices and reset workspace"
                >
                  <Trash2 className="w-3.5 h-3.5" />
                  <span>Clear All Devices</span>
                </button>
              )}

              {onOpenClaimDevice && (
                <button
                  onClick={onOpenClaimDevice}
                  className="px-3.5 py-2 rounded-xl bg-amber-50 hover:bg-amber-100 text-amber-900 border border-amber-300 font-bold text-xs flex items-center gap-1.5 transition shadow-xs cursor-pointer"
                  title="Generate zero-touch claim token or X.509 mTLS onboarding"
                >
                  <KeyRound className="w-3.5 h-3.5 text-amber-600" />
                  <span>Zero-Touch / mTLS</span>
                </button>
              )}

              <button
                onClick={onOpenAddDevice}
                className="px-4 py-2 rounded-xl bg-emerald-500 hover:bg-emerald-400 text-slate-950 font-bold text-xs flex items-center gap-2 transition shadow-md shadow-emerald-500/20 cursor-pointer"
              >
                <Plus className="w-4 h-4" />
                <span>Register New Device</span>
              </button>
            </>
          ) : (
            <div className="px-3.5 py-1.5 rounded-xl bg-slate-100 border border-slate-200 text-slate-700 text-xs font-semibold flex items-center gap-1.5 shadow-xs">
              <ShieldCheck className="w-4 h-4 text-emerald-600" />
              <span>Telemetry Monitor (Read-Only)</span>
            </div>
          )}
        </div>
      </div>

      {/* Provisioning Security & X.509 mTLS PKI Status Bar */}
      <div className="rounded-2xl p-4 bg-white border border-slate-200 shadow-xs flex flex-col lg:flex-row lg:items-center justify-between gap-3">
        <div className="flex items-start sm:items-center gap-3">
          <div className="p-2.5 rounded-xl bg-emerald-50 text-emerald-700 border border-emerald-200 flex-shrink-0">
            <ShieldCheck className="w-5 h-5" />
          </div>
          <div className="space-y-0.5">
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-xs font-bold text-slate-900">Provisioning Security &amp; Device PKI</span>
              <span className="px-2 py-0.5 rounded-full text-[10px] font-mono font-bold uppercase bg-emerald-100 text-emerald-800 border border-emerald-200">
                Mode: {provConfig?.provisioning_mode || 'hybrid'}
              </span>
              {provConfig?.ca_available && (
                <span className="px-2 py-0.5 rounded-full text-[10px] font-mono font-semibold bg-cyan-50 text-cyan-800 border border-cyan-200">
                  ECDSA Root CA Ready ({provConfig?.cert_ttl_days || 90}d TTL)
                </span>
              )}
            </div>
            <p className="text-[11px] text-slate-500 font-mono">
              {provConfig?.ca_fingerprint
                ? `CA SHA-256: ${provConfig.ca_fingerprint.slice(0, 24)}…`
                : 'Supports classic auth_token + AWS-style ECDSA CSR mTLS certificates'}
            </p>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <a
            href={getDeviceCACertDownloadUrl()}
            target="_blank"
            rel="noreferrer"
            className="px-2.5 py-1.5 rounded-xl bg-slate-50 hover:bg-slate-100 border border-slate-200 text-[11px] font-semibold text-slate-700 inline-flex items-center gap-1.5 transition"
          >
            <Download className="w-3.5 h-3.5 text-emerald-600" />
            <span>Device CA (.crt)</span>
          </a>
          <a
            href={getProvisioningCRLDownloadUrl()}
            target="_blank"
            rel="noreferrer"
            className="px-2.5 py-1.5 rounded-xl bg-slate-50 hover:bg-slate-100 border border-slate-200 text-[11px] font-semibold text-slate-700 inline-flex items-center gap-1.5 transition"
          >
            <Download className="w-3.5 h-3.5 text-amber-600" />
            <span>CRL (.pem)</span>
          </a>
          <button
            type="button"
            onClick={handleOpenAuditModal}
            className="px-2.5 py-1.5 rounded-xl bg-slate-50 hover:bg-slate-100 border border-slate-200 text-[11px] font-semibold text-slate-700 inline-flex items-center gap-1.5 transition cursor-pointer"
          >
            <FileText className="w-3.5 h-3.5 text-indigo-600" />
            <span>Audit Logs</span>
          </button>
        </div>
      </div>

      {/* Empty State if no devices */}
      {(!devices || devices.length === 0) ? (
        <div className="rounded-2xl p-8 bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 text-center space-y-4 shadow-sm">
          <div className="w-12 h-12 rounded-2xl bg-emerald-50 dark:bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 border border-emerald-200 dark:border-emerald-500/20 flex items-center justify-center mx-auto">
            <Cpu className="w-6 h-6" />
          </div>
          <div>
            <h3 className="text-base font-bold text-slate-900 dark:text-white">No devices in this workspace</h3>
            <p className="text-xs text-slate-500 dark:text-slate-400 mt-1 max-w-md mx-auto">
              {isAdmin 
                ? 'Supervisory Monitor: Sensor nodes will automatically register when hardware publishes telemetry.' 
                : 'Devices are tied to their workspace tenant. Register a device or start publishing telemetry from your hardware to begin.'}
            </p>
          </div>
          {!isAdmin && (
            <div className="flex flex-wrap items-center justify-center gap-2.5">
              <button
                onClick={onOpenAddDevice}
                className="px-4 py-2 rounded-xl bg-emerald-500 hover:bg-emerald-400 text-slate-950 font-bold text-xs inline-flex items-center gap-2 transition shadow cursor-pointer"
              >
                <Plus className="w-4 h-4" />
                <span>Register Sensor Device</span>
              </button>
              {onOpenClaimDevice && (
                <button
                  onClick={onOpenClaimDevice}
                  className="px-4 py-2 rounded-xl bg-amber-50 hover:bg-amber-100 text-amber-900 border border-amber-300 font-bold text-xs inline-flex items-center gap-2 transition shadow-xs cursor-pointer"
                >
                  <KeyRound className="w-4 h-4 text-amber-600" />
                  <span>Zero-Touch / mTLS Claim</span>
                </button>
              )}
            </div>
          )}
        </div>
      ) : (
        /* Devices Grid */
        <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-4">
          {devices.map((device) => {
            const isRevoked = device.status === 'revoked' || Boolean(device.revoked_at);
            const isOnline = !isRevoked && device.status === 'online';
            const isMTLS = device.auth_mode === 'mtls';
            const latest = isOnline ? latestDataMap[device.device_id] : null;
            const payload = latest?.payload || {};

            return (
              <div
                key={device.device_id}
                className="rounded-2xl p-5 bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 hover:border-slate-300 dark:hover:border-slate-700 transition-colors text-left flex flex-col justify-between shadow-xs"
              >
                <div>
                  <div className="flex items-start justify-between gap-2 mb-3">
                    <div className="flex items-center gap-2">
                      <div className="p-2.5 rounded-xl bg-slate-100 dark:bg-slate-800 border border-slate-200 dark:border-slate-700 text-emerald-600 dark:text-emerald-400">
                        <Cpu className="w-5 h-5" />
                      </div>
                      <span className={`px-2 py-0.5 rounded-full text-[10px] font-bold border ${
                        isMTLS
                          ? 'bg-emerald-50 text-emerald-800 border-emerald-200'
                          : 'bg-slate-100 text-slate-600 border-slate-200'
                      }`}>
                        {isMTLS ? 'mTLS X.509' : 'Token Auth'}
                      </span>
                    </div>

                    <span
                      className={`inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-full text-[11px] font-semibold ${
                        isRevoked
                          ? 'bg-rose-50 text-rose-700 border border-rose-200'
                          : isOnline
                          ? 'bg-emerald-50 text-emerald-700 border border-emerald-200 dark:bg-emerald-500/15 dark:text-emerald-400 dark:border-emerald-500/30'
                          : 'bg-slate-100 dark:bg-slate-800 text-slate-500 dark:text-slate-400 border border-slate-200 dark:border-slate-700'
                      }`}
                    >
                      <span
                        className={`w-1.5 h-1.5 rounded-full ${
                          isRevoked ? 'bg-rose-500' : isOnline ? 'bg-emerald-500 animate-pulse' : 'bg-slate-400'
                        }`}
                      />
                      {isRevoked ? 'revoked' : (device.status || 'offline')}
                    </span>
                  </div>

                  <div className="flex items-center justify-between gap-2">
                    <h3 className="text-base font-bold text-slate-900 dark:text-white tracking-tight truncate">{device.name}</h3>
                    <div className="flex items-center gap-1">
                      <button
                        onClick={() => handleCopy(device.device_id)}
                        className="text-slate-400 hover:text-slate-800 dark:hover:text-white transition p-1 rounded-md"
                        title="Copy Device ID"
                      >
                        {copiedId === device.device_id ? (
                          <Check className="w-3.5 h-3.5 text-emerald-500" />
                        ) : (
                          <Copy className="w-3.5 h-3.5" />
                        )}
                      </button>
                      {!isAdmin && onUpdateDevice && (
                        <button
                          onClick={() => openEditModal(device)}
                          className="text-slate-400 hover:text-emerald-600 dark:hover:text-emerald-400 transition p-1 rounded-md hover:bg-emerald-50 dark:hover:bg-emerald-500/10"
                          title="Edit Device"
                        >
                          <Pencil className="w-3.5 h-3.5" />
                        </button>
                      )}
                      {!isAdmin && (
                        <button
                          onClick={() => handleToggleRevokeDevice(device)}
                          className={`transition p-1 rounded-md ${
                            isRevoked
                              ? 'text-emerald-600 hover:bg-emerald-50'
                              : 'text-amber-600 hover:bg-amber-50'
                          }`}
                          title={isRevoked ? 'Restore Device Access' : 'Revoke / Quarantine Device'}
                        >
                          <ShieldAlert className="w-3.5 h-3.5" />
                        </button>
                      )}
                      {!isAdmin && (
                        <button
                          onClick={() => {
                            if (window.confirm(`Delete device "${device.name || device.device_id}"?`)) {
                              onDeleteDevice(device.device_id);
                            }
                          }}
                          className="text-slate-400 hover:text-rose-500 dark:hover:text-rose-400 transition p-1 rounded-md hover:bg-rose-50 dark:hover:bg-rose-500/10"
                          title="Delete Device"
                        >
                          <Trash2 className="w-3.5 h-3.5" />
                        </button>
                      )}
                    </div>
                  </div>

                  <p className="text-xs font-mono text-emerald-600 dark:text-emerald-400 mt-0.5">
                    ID: {device.device_id}
                  </p>

                  {/* Linked Channel & Group Badge */}
                  <div className="mt-2 flex flex-wrap items-center gap-1.5">
                    {(() => {
                      const assignedChannel = (channels || []).find((c) => c.id === device.channel_id);
                      if (assignedChannel) {
                        return (
                          <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md text-[10px] font-semibold bg-cyan-50 text-cyan-800 border border-cyan-200">
                            <Radio className="w-3 h-3 text-cyan-600" />
                            <span>{assignedChannel.name}</span>
                            <span className="text-cyan-400">•</span>
                            <span className="text-[9px] uppercase font-bold text-cyan-700">{assignedChannel.group || 'General'}</span>
                          </span>
                        );
                      }
                      return (
                        <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md text-[10px] font-medium bg-slate-100 text-slate-500 border border-slate-200">
                          <span>Standalone Sensor (No Channel)</span>
                        </span>
                      );
                    })()}
                  </div>

                  {/* Latest metrics preview */}
                  <div className="mt-4 p-3 rounded-xl bg-slate-50 dark:bg-slate-950/80 border border-slate-200 dark:border-slate-800/80 grid grid-cols-2 gap-2 text-xs">
                    <div>
                      <span className="text-[10px] text-slate-400 dark:text-slate-500 uppercase font-bold">Temperature</span>
                      <p className="font-mono text-amber-600 dark:text-amber-400 font-bold mt-0.5">
                        {payload.temperature_c !== undefined
                          ? `${payload.temperature_c.toFixed(1)} °C`
                          : latest?.temperature !== undefined
                          ? `${latest.temperature.toFixed(1)} °C`
                          : '—'}
                      </p>
                    </div>
                    <div>
                      <span className="text-[10px] text-slate-400 dark:text-slate-500 uppercase font-bold">Humidity</span>
                      <p className="font-mono text-cyan-600 dark:text-cyan-400 font-bold mt-0.5">
                        {payload.humidity_pct !== undefined
                          ? `${payload.humidity_pct.toFixed(1)} %`
                          : latest?.humidity !== undefined
                          ? `${latest.humidity.toFixed(1)} %`
                          : '—'}
                      </p>
                    </div>
                  </div>

                  {/* Hardware specs */}
                  <div className="mt-3 flex items-center justify-between text-[11px] text-slate-500 dark:text-slate-400 font-mono">
                    <span className="truncate">
                      Type: <strong className="text-slate-800 dark:text-slate-200">{device.device_type || 'ESP32'}</strong>
                      {device.firmware_version && (
                        <span className="ml-1.5 px-1.5 py-0.2 rounded bg-slate-100 text-slate-600 border border-slate-200 text-[10px]">
                          {device.firmware_version}
                        </span>
                      )}
                    </span>
                    {isOnline && payload.wifi_rssi && (
                      <span className="text-emerald-600 dark:text-emerald-400 flex items-center gap-1 font-medium">
                        <Wifi className="w-3 h-3" /> {payload.wifi_rssi} dBm
                      </span>
                    )}
                  </div>

                  {/* Device Auth Token & Credentials */}
                  {(() => {
                    const knownRaw = getKnownRawToken(device);
                    const isVisible = Boolean(visibleTokens[device.device_id]) && Boolean(knownRaw);
                    const tokenDisplay = isVisible ? knownRaw : maskDisplayToken(knownRaw || device.auth_token);
                    const isBusy = loadingTokenId === device.device_id;
                    const notice = tokenFeedback[device.device_id];
                    const effectiveTenantId = device.tenant_id || activeTenantId;

                    return (
                      <div className="mt-3 p-2.5 rounded-xl bg-slate-50 dark:bg-slate-950/60 border border-slate-200 dark:border-slate-800 space-y-1.5">
                        <div className="flex items-center justify-between gap-2">
                          <span className="text-[10px] font-bold uppercase tracking-wider text-slate-400 flex items-center gap-1">
                            {isMTLS ? <Lock className="w-3 h-3 text-emerald-600" /> : <Key className="w-3 h-3 text-amber-500" />}
                            <span>{isMTLS ? 'mTLS Client Cert' : 'Auth Token'}</span>
                          </span>

                          <div className="flex items-center gap-1">
                            {isMTLS ? (
                              <button
                                type="button"
                                onClick={() => handleOpenCertsModal(device)}
                                className="px-2 py-0.5 rounded bg-white border border-emerald-200 hover:bg-emerald-50 text-[10px] font-semibold text-emerald-700 inline-flex items-center gap-1 transition cursor-pointer"
                                title="View & manage X.509 certificates"
                              >
                                <ShieldCheck className="w-3 h-3" />
                                <span>Certificates</span>
                              </button>
                            ) : (
                              <>
                                <button
                                  type="button"
                                  onClick={() => handleToggleTokenVisibility(device)}
                                  disabled={isBusy}
                                  className="px-1.5 py-0.5 rounded bg-white border border-slate-200 hover:bg-slate-100 text-[10px] font-semibold text-slate-600 inline-flex items-center gap-1 transition cursor-pointer disabled:opacity-50"
                                  title={isVisible ? 'Hide Auth Token' : 'Show Auth Token'}
                                >
                                  {isVisible ? <EyeOff className="w-3 h-3" /> : <Eye className="w-3 h-3 text-emerald-600" />}
                                  <span>{isBusy ? '...' : isVisible ? 'Hide' : 'Show'}</span>
                                </button>

                                <button
                                  type="button"
                                  onClick={() => handleCopyAuthToken(device)}
                                  disabled={isBusy}
                                  className="px-1.5 py-0.5 rounded bg-white border border-slate-200 hover:bg-slate-100 text-[10px] font-semibold text-slate-600 inline-flex items-center gap-1 transition cursor-pointer disabled:opacity-50"
                                  title="Copy Auth Token"
                                >
                                  {copiedId === `token:${device.device_id}` ? (
                                    <Check className="w-3 h-3 text-emerald-600" />
                                  ) : (
                                    <Copy className="w-3 h-3" />
                                  )}
                                  <span>{copiedId === `token:${device.device_id}` ? 'Copied' : 'Copy'}</span>
                                </button>

                                {!isAdmin && (
                                  <button
                                    type="button"
                                    onClick={() => handleRotateAuthToken(device)}
                                    disabled={isBusy}
                                    className="px-1.5 py-0.5 rounded bg-white border border-slate-200 hover:bg-amber-50 text-[10px] font-semibold text-amber-700 inline-flex items-center gap-1 transition cursor-pointer disabled:opacity-50"
                                    title="Rotate Auth Token (generates a new token)"
                                  >
                                    <RotateCw className={`w-3 h-3 ${isBusy ? 'animate-spin' : ''}`} />
                                    <span>Rotate</span>
                                  </button>
                                )}
                              </>
                            )}
                          </div>
                        </div>

                        {isMTLS ? (
                          <div className="text-[11px] text-slate-700 bg-white border border-slate-200 rounded-lg px-2 py-1 space-y-0.5">
                            <div className="font-mono truncate" title={device.cert_fingerprint || ''}>
                              FP: {device.cert_fingerprint ? `${device.cert_fingerprint.slice(0, 16)}…` : 'Managed X.509 mTLS'}
                            </div>
                            {device.cert_expires_at && (
                              <div className="text-[10px] text-slate-500">
                                Expires: {new Date(device.cert_expires_at).toLocaleDateString()}
                              </div>
                            )}
                          </div>
                        ) : (
                          <div className="font-mono text-[11px] text-slate-700 dark:text-slate-300 bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-lg px-2 py-1 break-all select-all">
                            {tokenDisplay}
                          </div>
                        )}

                        {effectiveTenantId && (
                          <div className="flex items-center justify-between gap-2 text-[10px] text-slate-500 pt-0.5">
                            <span className="font-mono truncate" title={`Tenant: ${effectiveTenantId}`}>
                              Tenant: {effectiveTenantId.slice(0, 8)}…
                            </span>
                            <button
                              type="button"
                              onClick={() => handleCopy(effectiveTenantId, 'tenant')}
                              className="text-slate-500 hover:text-slate-800 font-semibold inline-flex items-center gap-1 flex-shrink-0 cursor-pointer"
                              title="Copy Workspace Tenant ID"
                            >
                              {copiedId === `tenant:${effectiveTenantId}` ? (
                                <>
                                  <Check className="w-2.5 h-2.5 text-emerald-600" />
                                  <span className="text-emerald-600">Copied Tenant ID</span>
                                </>
                              ) : (
                                <>
                                  <Copy className="w-2.5 h-2.5" />
                                  <span>Copy Tenant ID</span>
                                </>
                              )}
                            </button>
                          </div>
                        )}

                        {notice && (
                          <p className={`text-[10px] font-medium ${notice.type === 'error' ? 'text-rose-600' : 'text-emerald-600'}`}>
                            {notice.text}
                          </p>
                        )}
                      </div>
                    );
                  })()}
                </div>

                {/* Action: Open in Dashboard */}
                <div className="mt-5 pt-3 border-t border-slate-100 dark:border-slate-800/80 flex items-center justify-between">
                  <span className="text-[11px] text-slate-400 dark:text-slate-500 font-mono">
                    {latest?.time ? `Updated ${new Date(latest.time).toLocaleTimeString()}` : 'Awaiting sync'}
                  </span>
                  <button
                    onClick={() => {
                      onSelectDevice(device.device_id);
                      onNavigateToDashboard();
                    }}
                    className="text-xs text-emerald-600 dark:text-emerald-400 hover:underline font-bold flex items-center gap-1 transition"
                  >
                    <span>View Telemetry</span>
                    <ArrowRight className="w-3.5 h-3.5" />
                  </button>
                </div>
              </div>
            );
          })}
        </div>
      )}

      {/* Edit Device Modal */}
      {editingDevice && (
        <div className="fixed inset-0 z-50 flex items-center justify-center p-4 bg-slate-950/60 backdrop-blur-xs">
          <form onSubmit={handleSaveEdit} className="bg-white rounded-2xl border border-slate-200 shadow-2xl max-w-sm w-full p-5 space-y-4">
            <div className="flex items-center justify-between">
              <div className="flex items-center gap-2">
                <Pencil className="w-4 h-4 text-emerald-600" />
                <h4 className="text-sm font-bold text-slate-900">Edit Device</h4>
              </div>
              <button type="button" onClick={() => setEditingDevice(null)} className="p-1 text-slate-400 hover:text-slate-700">
                <X className="w-4 h-4" />
              </button>
            </div>

            <div className="space-y-3 text-xs">
              <div>
                <label className="text-[10px] font-bold uppercase tracking-wider text-slate-400 block mb-1">Device ID</label>
                <input
                  type="text"
                  disabled
                  value={editingDevice.device_id}
                  className="w-full p-2 rounded-lg border border-slate-200 bg-slate-100 font-mono text-slate-500"
                />
              </div>
              <div>
                <label className="text-[10px] font-bold uppercase tracking-wider text-slate-400 block mb-1">Display Name *</label>
                <input
                  type="text"
                  required
                  value={editName}
                  onChange={(e) => setEditName(e.target.value)}
                  className="w-full p-2 rounded-lg border border-slate-300 text-slate-900 focus:outline-none focus:ring-2 focus:ring-emerald-500"
                />
              </div>
              <div>
                <label className="text-[10px] font-bold uppercase tracking-wider text-slate-400 block mb-1">Hardware Type</label>
                <input
                  type="text"
                  value={editType}
                  onChange={(e) => setEditType(e.target.value)}
                  className="w-full p-2 rounded-lg border border-slate-300 text-slate-900 focus:outline-none focus:ring-2 focus:ring-emerald-500"
                />
              </div>
            </div>

            <div className="flex items-center justify-end gap-2 pt-2">
              <button
                type="button"
                onClick={() => setEditingDevice(null)}
                className="px-3 py-1.5 rounded-xl border border-slate-300 text-xs font-semibold text-slate-700 hover:bg-slate-100"
              >
                Cancel
              </button>
              <button
                type="submit"
                disabled={isSavingEdit}
                className="px-4 py-1.5 rounded-xl bg-emerald-500 hover:bg-emerald-400 text-slate-950 text-xs font-bold disabled:opacity-50"
              >
                {isSavingEdit ? 'Saving...' : 'Save Changes'}
              </button>
            </div>
          </form>
        </div>
      )}

      {/* X.509 Certificates Modal */}
      {certsDevice && (
        <div className="fixed inset-0 z-50 flex items-center justify-center p-4 bg-slate-950/60 backdrop-blur-xs">
          <div className="bg-white rounded-2xl border border-slate-200 shadow-2xl max-w-lg w-full p-5 space-y-4">
            <div className="flex items-center justify-between">
              <div className="flex items-center gap-2">
                <ShieldCheck className="w-4 h-4 text-emerald-600" />
                <h4 className="text-sm font-bold text-slate-900">
                  X.509 Certificates — {certsDevice.name || certsDevice.device_id}
                </h4>
              </div>
              <button type="button" onClick={() => setCertsDevice(null)} className="p-1 text-slate-400 hover:text-slate-700">
                <X className="w-4 h-4" />
              </button>
            </div>

            {isLoadingCerts ? (
              <p className="text-xs text-slate-500 py-4 text-center">Loading device certificates...</p>
            ) : deviceCerts.length === 0 ? (
              <p className="text-xs text-slate-500 py-4 text-center">No certificates issued for this device yet.</p>
            ) : (
              <div className="space-y-2 max-h-72 overflow-y-auto">
                {deviceCerts.map((cert) => (
                  <div key={cert.id} className="p-3 rounded-xl border border-slate-200 bg-slate-50 text-xs space-y-1">
                    <div className="flex items-center justify-between gap-2">
                      <span className="font-mono font-bold text-slate-800">Serial: {cert.serial_number.slice(0, 16)}…</span>
                      <span className={`px-2 py-0.5 rounded-full text-[10px] font-bold ${
                        cert.status === 'ACTIVE'
                          ? 'bg-emerald-100 text-emerald-800 border border-emerald-200'
                          : 'bg-rose-100 text-rose-800 border border-rose-200'
                      }`}>
                        {cert.status}
                      </span>
                    </div>
                    <div className="text-[11px] font-mono text-slate-600 break-all">CN: {cert.subject_cn}</div>
                    <div className="text-[10px] font-mono text-slate-500 break-all">SHA-256: {cert.fingerprint_sha256}</div>
                    <div className="flex items-center justify-between pt-1 text-[10px] text-slate-500">
                      <span>Expires: {new Date(cert.not_after).toLocaleString()}</span>
                      {!isAdmin && cert.status === 'ACTIVE' && (
                        <button
                          type="button"
                          onClick={() => handleRevokeCert(cert.serial_number)}
                          className="px-2 py-0.5 rounded bg-rose-50 hover:bg-rose-100 text-rose-700 border border-rose-200 font-bold"
                        >
                          Revoke Cert
                        </button>
                      )}
                    </div>
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>
      )}

      {/* Provisioning Audit Logs Modal */}
      {isAuditModalOpen && (
        <div className="fixed inset-0 z-50 flex items-center justify-center p-4 bg-slate-950/60 backdrop-blur-xs">
          <div className="bg-white rounded-2xl border border-slate-200 shadow-2xl max-w-2xl w-full p-5 space-y-4">
            <div className="flex items-center justify-between">
              <div className="flex items-center gap-2">
                <FileText className="w-4 h-4 text-indigo-600" />
                <h4 className="text-sm font-bold text-slate-900">Provisioning &amp; Certificate Audit Log</h4>
              </div>
              <button type="button" onClick={() => setIsAuditModalOpen(false)} className="p-1 text-slate-400 hover:text-slate-700">
                <X className="w-4 h-4" />
              </button>
            </div>

            {isLoadingAudit ? (
              <p className="text-xs text-slate-500 py-6 text-center">Loading provisioning audit events...</p>
            ) : auditEvents.length === 0 ? (
              <p className="text-xs text-slate-500 py-6 text-center">No provisioning or certificate events recorded yet.</p>
            ) : (
              <div className="space-y-2 max-h-80 overflow-y-auto">
                {auditEvents.map((ev) => (
                  <div key={ev.id} className="p-3 rounded-xl border border-slate-200 bg-slate-50 text-xs flex flex-col sm:flex-row sm:items-center justify-between gap-2">
                    <div className="space-y-0.5">
                      <div className="flex items-center gap-2 flex-wrap">
                        <span className="px-2 py-0.5 rounded-md font-mono text-[10px] font-bold bg-indigo-50 text-indigo-800 border border-indigo-200">
                          {ev.event_type}
                        </span>
                        {ev.device_id && <span className="font-mono font-bold text-slate-800">{ev.device_id}</span>}
                        {ev.actor && <span className="text-[11px] text-slate-500">by {ev.actor}</span>}
                      </div>
                      <div className="text-[10px] font-mono text-slate-500 flex flex-wrap gap-2">
                        {ev.client_ip && <span>IP: {ev.client_ip}</span>}
                        {ev.hardware_id && <span>HW: {ev.hardware_id}</span>}
                      </div>
                    </div>
                    <span className="text-[10px] font-mono text-slate-400 whitespace-nowrap">
                      {new Date(ev.created_at).toLocaleString()}
                    </span>
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>
      )}

    </div>
  );
}
