import React, { useState, useEffect, useCallback, useRef } from 'react';
import {
  Cpu,
  X,
  Plus,
  CheckCircle2,
  RefreshCw,
  Link as LinkIcon,
  KeyRound,
  Copy,
  Check,
  ShieldCheck,
  Trash2,
  Clock
} from 'lucide-react';
import {
  createProvisioningToken,
  fetchProvisioningTokens,
  deleteProvisioningToken,
  fetchProvisioningConfig,
  getDeviceCACertDownloadUrl
} from '../api';

export default function AddDeviceModal({
  isOpen,
  onClose,
  activeTenantId,
  channels = [],
  devices = [],
  initialChannelId = '',
  initialMode = 'existing',
  onDeviceRegistered,
  onDeviceAssigned,
}) {
  // Mode: 'existing' | 'new' | 'claim'
  const [mode, setMode] = useState('existing');

  // Existing Device State
  const [selectedDeviceId, setSelectedDeviceId] = useState('');
  const [assignChannelId, setAssignChannelId] = useState('');
  const [isAssignSuccess, setIsAssignSuccess] = useState(false);
  const [isAssigning, setIsAssigning] = useState(false);

  // New Device State
  const [newDeviceId, setNewDeviceId] = useState('');
  const [newName, setNewName] = useState('');
  const [newChannelId, setNewChannelId] = useState('');
  const [newDeviceType, setNewDeviceType] = useState('ESP32 + DHT22');
  const [isRegisterSuccess, setIsRegisterSuccess] = useState(false);
  const [isRegistering, setIsRegistering] = useState(false);
  const [createdCredentials, setCreatedCredentials] = useState(null);
  const [copiedField, setCopiedField] = useState('');

  // Claim / Bootstrap Token State
  const [claimChannelId, setClaimChannelId] = useState('');
  const [claimDeviceType, setClaimDeviceType] = useState('ESP32 + DHT22');
  const [claimNamePrefix, setClaimNamePrefix] = useState('ESP32 Sensor');
  const [claimMaxUses, setClaimMaxUses] = useState(1);
  const [claimTtlMinutes, setClaimTtlMinutes] = useState(1440);
  const [claimRequireMtls, setClaimRequireMtls] = useState(false);
  const [claimAllowReclaim, setClaimAllowReclaim] = useState(false);
  const [provConfig, setProvConfig] = useState(null);
  const [generatedClaimToken, setGeneratedClaimToken] = useState('');
  const [provTokens, setProvTokens] = useState([]);
  const [isGeneratingClaim, setIsGeneratingClaim] = useState(false);

  const loadProvTokens = useCallback(async () => {
    if (!activeTenantId) return;
    const [list, cfg] = await Promise.all([
      fetchProvisioningTokens(activeTenantId),
      fetchProvisioningConfig(),
    ]);
    setProvTokens(list);
    if (cfg) {
      setProvConfig(cfg);
      if (cfg.provisioning_mode === 'mtls_strict') {
        setClaimRequireMtls(true);
      } else if (cfg.provisioning_mode === 'token_only') {
        setClaimRequireMtls(false);
      }
    }
  }, [activeTenantId]);

  const handleCopyText = (key, text) => {
    if (!text) return;
    navigator.clipboard.writeText(text);
    setCopiedField(key);
    setTimeout(() => setCopiedField(''), 2000);
  };

  const wasOpenRef = useRef(false);

  useEffect(() => {
    if (isOpen && !wasOpenRef.current) {
      // Determine initial mode ONLY when the modal opens (not during background 5s polling)
      const hasExisting = Array.isArray(devices) && devices.length > 0;
      if (initialMode === 'existing' && hasExisting) {
        setMode('existing');
      } else if (!hasExisting && initialMode !== 'claim') {
        setMode('new');
      } else {
        setMode(initialMode || 'new');
      }

      // Pre-fill target channel
      const defaultChan = initialChannelId || (channels[0]?.id || '');
      setAssignChannelId(defaultChan);
      setNewChannelId(defaultChan);
      setClaimChannelId(defaultChan);

      // Pre-select first device
      if (hasExisting) {
        const standalone = devices.find((d) => !d.channel_id);
        setSelectedDeviceId(standalone ? standalone.device_id : devices[0].device_id);
      } else {
        setSelectedDeviceId('');
      }

      // Generate random new device ID
      const randomSuffix = Math.floor(10 + Math.random() * 90);
      setNewDeviceId(`esp32-sensor-${randomSuffix}`);
      setNewName(`Sensor Node ${randomSuffix}`);
      setNewDeviceType('ESP32 + DHT22');

      setIsAssignSuccess(false);
      setIsRegisterSuccess(false);
      setIsAssigning(false);
      setIsRegistering(false);
      setCreatedCredentials(null);
      setGeneratedClaimToken('');
      setCopiedField('');
      loadProvTokens();
    }
    wasOpenRef.current = isOpen;
  }, [isOpen, initialChannelId, initialMode, channels, devices, loadProvTokens]);

  if (!isOpen) return null;

  // Selected device object for preview
  const selectedDev = (devices || []).find((d) => d.device_id === selectedDeviceId);
  const currentDevChan = (channels || []).find((c) => c.id === selectedDev?.channel_id);
  const targetChan = (channels || []).find((c) => c.id === assignChannelId);
  const isAlreadyInTarget = selectedDev && selectedDev.channel_id === assignChannelId;

  // Handler: Assign Existing Device
  const handleAssignExisting = async (e) => {
    e.preventDefault();
    if (!selectedDeviceId || !assignChannelId || isAlreadyInTarget) return;

    setIsAssigning(true);
    try {
      if (onDeviceAssigned) {
        await onDeviceAssigned(selectedDeviceId, assignChannelId);
      }
      setIsAssignSuccess(true);
      setTimeout(() => {
        onClose();
      }, 600);
    } catch (err) {
      console.error('Failed assigning device to channel:', err);
    } finally {
      setIsAssigning(false);
    }
  };

  // Handler: Register Brand New Device
  const handleRegisterNew = async (e) => {
    e.preventDefault();
    if (!newDeviceId.trim() || !newName.trim()) return;

    setIsRegistering(true);
    try {
      if (onDeviceRegistered) {
        const created = await onDeviceRegistered({
          device_id: newDeviceId.trim().toLowerCase().replace(/\s+/g, '-'),
          tenant_id: activeTenantId || 'a0000000-0000-0000-0000-000000000001',
          channel_id: newChannelId,
          name: newName.trim(),
          device_type: newDeviceType,
          status: 'offline',
          created_at: new Date().toISOString(),
        });
        setIsRegisterSuccess(true);
        if (created && created.auth_token) {
          setCreatedCredentials(created);
        } else {
          setTimeout(() => onClose(), 600);
        }
      }
    } catch (err) {
      console.error('Failed registering device:', err);
    } finally {
      setIsRegistering(false);
    }
  };

  // Handler: Generate Zero-Touch Claim Token
  const handleCreateClaimToken = async (e) => {
    e.preventDefault();
    setIsGeneratingClaim(true);
    try {
      const res = await createProvisioningToken({
        tenant_id: activeTenantId || 'a0000000-0000-0000-0000-000000000001',
        channel_id: claimChannelId,
        device_type: claimDeviceType,
        name_prefix: claimNamePrefix.trim() || 'ESP32 Sensor',
        max_uses: Number(claimMaxUses) || 1,
        ttl_minutes: Number(claimTtlMinutes) || 1440,
        require_mtls: claimRequireMtls,
        allow_reclaim: claimAllowReclaim,
      });
      if (res?.provisioning_token) {
        setGeneratedClaimToken(res.provisioning_token);
      }
      await loadProvTokens();
    } catch (err) {
      alert(`Failed generating claim token: ${err.message}`);
    } finally {
      setIsGeneratingClaim(false);
    }
  };

  const handleRevokeProvToken = async (tokenId) => {
    try {
      await deleteProvisioningToken(tokenId);
      setProvTokens((prev) => prev.filter((t) => t.id !== tokenId));
    } catch (err) {
      alert(`Could not revoke token: ${err.message}`);
    }
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center p-4 bg-slate-950/70 backdrop-blur-sm animate-fadeIn">
      <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 w-full max-w-lg rounded-2xl shadow-2xl overflow-hidden flex flex-col transition-colors duration-200">
        
        {/* Modal Header */}
        <div className="px-6 py-4 border-b border-slate-200 dark:border-slate-800 flex items-center justify-between bg-slate-50 dark:bg-slate-900/90">
          <div className="flex items-center gap-2.5">
            <div className="p-2 rounded-xl bg-cyan-50 dark:bg-cyan-500/15 text-cyan-600 dark:text-cyan-400 border border-cyan-200 dark:border-cyan-500/25">
              <Cpu className="w-5 h-5" />
            </div>
            <div>
              <h2 className="text-base font-bold text-slate-900 dark:text-white">
                {targetChan ? `Add Device to "${targetChan.name}"` : 'Manage Channel Devices'}
              </h2>
              <p className="text-xs text-slate-500 dark:text-slate-400">
                Link existing workspace sensors or register a new edge device
              </p>
            </div>
          </div>

          <button
            onClick={onClose}
            className="p-1.5 rounded-lg text-slate-400 hover:text-slate-900 dark:hover:text-white hover:bg-slate-100 dark:hover:bg-slate-800 transition"
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        {/* Tab Switcher (Choose Existing vs Register New vs Zero-Touch Claim) */}
        <div className="flex border-b border-slate-200 dark:border-slate-800 bg-slate-100/60 dark:bg-slate-950 p-1.5 gap-1">
          <button
            type="button"
            onClick={() => setMode('existing')}
            className={`flex-1 py-2 px-2 rounded-xl text-[11px] font-bold transition flex items-center justify-center gap-1.5 ${
              mode === 'existing'
                ? 'bg-white dark:bg-slate-800 text-slate-900 dark:text-white shadow-xs'
                : 'text-slate-600 dark:text-slate-400 hover:text-slate-900 dark:hover:text-white'
            }`}
          >
            <LinkIcon className="w-3.5 h-3.5 text-cyan-500" />
            <span>Existing</span>
            {devices.length > 0 && (
              <span className="px-1.5 py-0.2 rounded-full text-[10px] bg-cyan-100 dark:bg-cyan-900 text-cyan-800 dark:text-cyan-200">
                {devices.length}
              </span>
            )}
          </button>

          <button
            type="button"
            onClick={() => setMode('new')}
            className={`flex-1 py-2 px-2 rounded-xl text-[11px] font-bold transition flex items-center justify-center gap-1.5 ${
              mode === 'new'
                ? 'bg-white dark:bg-slate-800 text-slate-900 dark:text-white shadow-xs'
                : 'text-slate-600 dark:text-slate-400 hover:text-slate-900 dark:hover:text-white'
            }`}
          >
            <Plus className="w-3.5 h-3.5 text-emerald-500" />
            <span>Register New</span>
          </button>

          <button
            type="button"
            onClick={() => {
              setMode('claim');
              loadProvTokens();
            }}
            className={`flex-1 py-2 px-2 rounded-xl text-[11px] font-bold transition flex items-center justify-center gap-1.5 ${
              mode === 'claim'
                ? 'bg-white dark:bg-slate-800 text-slate-900 dark:text-white shadow-xs'
                : 'text-slate-600 dark:text-slate-400 hover:text-slate-900 dark:hover:text-white'
            }`}
          >
            <KeyRound className="w-3.5 h-3.5 text-amber-500" />
            <span>Zero-Touch / mTLS</span>
          </button>
        </div>

        {/* TAB 1: CHOOSE EXISTING DEVICE */}
        {mode === 'existing' && (
          <form onSubmit={handleAssignExisting} className="p-6 space-y-4">
            {(!devices || devices.length === 0) ? (
              <div className="p-6 rounded-2xl bg-amber-50 border border-amber-200 text-center space-y-3">
                <p className="text-xs font-semibold text-amber-900">
                  No devices currently exist in this workspace.
                </p>
                <p className="text-[11px] text-amber-700">
                  Switch to the "Register Brand New Device" tab to create your first sensor node.
                </p>
                <button
                  type="button"
                  onClick={() => setMode('new')}
                  className="px-3.5 py-1.5 rounded-xl bg-emerald-500 hover:bg-emerald-400 text-slate-950 font-bold text-xs inline-flex items-center gap-1.5 transition shadow-sm"
                >
                  <Plus className="w-3.5 h-3.5" />
                  <span>Register First Device</span>
                </button>
              </div>
            ) : (
              <>
                {/* 1. Target Channel Selection */}
                <div>
                  <label className="text-xs font-bold uppercase tracking-wider text-slate-600 dark:text-slate-400 mb-1.5 block">
                    Target Channel / Group <span className="text-rose-500">*</span>
                  </label>
                  <select
                    value={assignChannelId}
                    onChange={(e) => setAssignChannelId(e.target.value)}
                    required
                    className="w-full bg-slate-50 dark:bg-slate-950 border border-slate-300 dark:border-slate-800 rounded-xl px-3.5 py-2.5 text-xs text-slate-900 dark:text-white focus:outline-none focus:border-cyan-500 font-medium cursor-pointer"
                  >
                    {channels.map((ch) => (
                      <option key={ch.id} value={ch.id}>
                        {ch.name} ({ch.group || 'General'}) — ID: {ch.id}
                      </option>
                    ))}
                  </select>
                </div>

                {/* 2. Choose previously generated device */}
                <div>
                  <label className="text-xs font-bold uppercase tracking-wider text-slate-600 dark:text-slate-400 mb-1.5 block">
                    Choose Previously Generated Device <span className="text-rose-500">*</span>
                  </label>
                  <select
                    value={selectedDeviceId}
                    onChange={(e) => setSelectedDeviceId(e.target.value)}
                    required
                    className="w-full bg-slate-50 dark:bg-slate-950 border border-slate-300 dark:border-slate-800 rounded-xl px-3.5 py-2.5 text-xs font-mono text-emerald-700 dark:text-emerald-400 focus:outline-none focus:border-cyan-500 font-semibold cursor-pointer"
                  >
                    {devices.map((d) => {
                      const c = channels.find((chan) => chan.id === d.channel_id);
                      const locStr = c ? `in: ${c.name}` : 'Standalone / Unassigned';
                      return (
                        <option key={d.device_id} value={d.device_id}>
                          {d.name || d.device_id} ({d.device_id}) — [{locStr}]
                        </option>
                      );
                    })}
                  </select>
                </div>

                {/* 3. Device Summary Card Preview */}
                {selectedDev && (
                  <div className="p-3.5 rounded-xl bg-slate-50 dark:bg-slate-950/80 border border-slate-200 dark:border-slate-800 space-y-2 text-xs">
                    <div className="flex items-center justify-between">
                      <span className="font-bold text-slate-800 dark:text-slate-200">
                        {selectedDev.name}
                      </span>
                      <span className="text-[10px] font-mono px-2 py-0.5 rounded-full bg-slate-200 dark:bg-slate-800 text-slate-700 dark:text-slate-300">
                        {selectedDev.device_type || 'ESP32'}
                      </span>
                    </div>

                    <div className="text-[11px] text-slate-500 dark:text-slate-400 flex items-center justify-between">
                      <span>Current Assignment:</span>
                      <span className="font-semibold text-slate-700 dark:text-slate-300">
                        {currentDevChan ? `${currentDevChan.name} (${currentDevChan.group || 'General'})` : 'Standalone (No Channel)'}
                      </span>
                    </div>

                    {isAlreadyInTarget ? (
                      <div className="p-2 rounded-lg bg-emerald-50 text-emerald-800 border border-emerald-200 text-[11px] flex items-center gap-1.5 font-medium">
                        <CheckCircle2 className="w-3.5 h-3.5 text-emerald-600 flex-shrink-0" />
                        <span>This device is already connected to this channel.</span>
                      </div>
                    ) : selectedDev.channel_id ? (
                      <div className="p-2 rounded-lg bg-amber-50 text-amber-800 border border-amber-200 text-[11px] flex items-center gap-1.5 font-medium">
                        <span>Notice: Assigning will move this device from <strong>{currentDevChan?.name || 'its current channel'}</strong> into <strong>{targetChan?.name || 'this channel'}</strong>.</span>
                      </div>
                    ) : null}
                  </div>
                )}

                {/* Footer Buttons */}
                <div className="pt-4 flex items-center justify-end gap-2.5 border-t border-slate-200 dark:border-slate-800">
                  <button
                    type="button"
                    onClick={onClose}
                    className="px-4 py-2 rounded-xl text-xs font-semibold text-slate-600 dark:text-slate-400 hover:bg-slate-100 dark:hover:bg-slate-800 transition"
                  >
                    Cancel
                  </button>

                  <button
                    type="submit"
                    disabled={isAlreadyInTarget || isAssigning || !selectedDeviceId}
                    className={`px-4 py-2 rounded-xl text-xs font-bold flex items-center gap-1.5 transition shadow-sm ${
                      isAlreadyInTarget
                        ? 'bg-slate-200 text-slate-400 cursor-not-allowed'
                        : 'bg-cyan-500 hover:bg-cyan-400 text-slate-950 cursor-pointer shadow-cyan-500/20'
                    }`}
                  >
                    {isAssignSuccess ? (
                      <>
                        <CheckCircle2 className="w-4 h-4 text-emerald-950" />
                        <span>Linked Successfully!</span>
                      </>
                    ) : isAssigning ? (
                      <>
                        <RefreshCw className="w-4 h-4 animate-spin" />
                        <span>Linking...</span>
                      </>
                    ) : (
                      <>
                        <LinkIcon className="w-4 h-4" />
                        <span>{selectedDev?.channel_id ? 'Move Device to Channel' : 'Assign Device to Channel'}</span>
                      </>
                    )}
                  </button>
                </div>
              </>
            )}
          </form>
        )}

        {/* TAB 2: REGISTER BRAND NEW DEVICE */}
        {mode === 'new' && (
          createdCredentials ? (
            <div className="p-6 space-y-4">
              <div className="p-4 rounded-xl bg-emerald-50 border border-emerald-200 space-y-1.5">
                <div className="flex items-center gap-2 text-emerald-800 font-bold text-xs">
                  <ShieldCheck className="w-4 h-4 text-emerald-600" />
                  <span>Device Provisioned — Save One-Time Credentials</span>
                </div>
                <p className="text-[11px] text-emerald-700">
                  Copy the device auth token now. For security, only a masked prefix is stored in device listings; you can rotate it anytime in Device Controls.
                </p>
              </div>

              <div className="space-y-2.5 text-xs">
                <div className="p-3 rounded-xl bg-slate-50 border border-slate-200 flex items-center justify-between gap-2">
                  <div className="min-w-0">
                    <span className="text-[10px] font-bold uppercase text-slate-400 block">Device ID</span>
                    <span className="font-mono font-bold text-slate-900 truncate block">{createdCredentials.device_id}</span>
                  </div>
                  <button
                    type="button"
                    onClick={() => handleCopyText('dev_id', createdCredentials.device_id)}
                    className="px-2.5 py-1.5 rounded-lg bg-white border border-slate-200 text-[11px] font-semibold flex items-center gap-1 hover:bg-slate-100"
                  >
                    {copiedField === 'dev_id' ? <Check className="w-3.5 h-3.5 text-emerald-600" /> : <Copy className="w-3.5 h-3.5" />}
                    <span>{copiedField === 'dev_id' ? 'Copied' : 'Copy'}</span>
                  </button>
                </div>

                <div className="p-3 rounded-xl bg-slate-50 border border-slate-200 flex items-center justify-between gap-2">
                  <div className="min-w-0">
                    <span className="text-[10px] font-bold uppercase text-slate-400 block">Workspace Tenant ID</span>
                    <span className="font-mono text-[11px] text-slate-800 truncate block">{createdCredentials.tenant_id}</span>
                  </div>
                  <button
                    type="button"
                    onClick={() => handleCopyText('tenant_id', createdCredentials.tenant_id)}
                    className="px-2.5 py-1.5 rounded-lg bg-white border border-slate-200 text-[11px] font-semibold flex items-center gap-1 hover:bg-slate-100"
                  >
                    {copiedField === 'tenant_id' ? <Check className="w-3.5 h-3.5 text-emerald-600" /> : <Copy className="w-3.5 h-3.5" />}
                    <span>{copiedField === 'tenant_id' ? 'Copied' : 'Copy'}</span>
                  </button>
                </div>

                <div className="p-3 rounded-xl bg-amber-50 border border-amber-200 flex items-center justify-between gap-2">
                  <div className="min-w-0">
                    <span className="text-[10px] font-bold uppercase text-amber-700 block">Device Auth Token (X-Device-Token & MQTT Password)</span>
                    <span className="font-mono font-bold text-amber-950 text-[11px] break-all">{createdCredentials.auth_token}</span>
                  </div>
                  <button
                    type="button"
                    onClick={() => handleCopyText('auth_tok', createdCredentials.auth_token)}
                    className="px-2.5 py-1.5 rounded-lg bg-white border border-amber-300 text-[11px] font-semibold flex items-center gap-1 hover:bg-amber-100 flex-shrink-0"
                  >
                    {copiedField === 'auth_tok' ? <Check className="w-3.5 h-3.5 text-emerald-600" /> : <Copy className="w-3.5 h-3.5" />}
                    <span>{copiedField === 'auth_tok' ? 'Copied' : 'Copy'}</span>
                  </button>
                </div>

                <div className="p-3 rounded-xl bg-slate-50 border border-slate-200 flex items-center justify-between gap-2">
                  <div className="min-w-0">
                    <span className="text-[10px] font-bold uppercase text-slate-400 block">MQTT Username (Scoped ACL)</span>
                    <span className="font-mono text-[11px] text-slate-800 break-all block">{createdCredentials.tenant_id}:{createdCredentials.device_id}</span>
                  </div>
                  <button
                    type="button"
                    onClick={() => handleCopyText('mqtt_user', `${createdCredentials.tenant_id}:${createdCredentials.device_id}`)}
                    className="px-2.5 py-1.5 rounded-lg bg-white border border-slate-200 text-[11px] font-semibold flex items-center gap-1 hover:bg-slate-100 flex-shrink-0"
                  >
                    {copiedField === 'mqtt_user' ? <Check className="w-3.5 h-3.5 text-emerald-600" /> : <Copy className="w-3.5 h-3.5" />}
                    <span>{copiedField === 'mqtt_user' ? 'Copied' : 'Copy'}</span>
                  </button>
                </div>
              </div>

              <div className="pt-3 border-t border-slate-200 flex justify-end">
                <button
                  type="button"
                  onClick={onClose}
                  className="px-4 py-2 rounded-xl bg-emerald-500 hover:bg-emerald-400 text-slate-950 font-bold text-xs transition shadow-sm"
                >
                  Done
                </button>
              </div>
            </div>
          ) : (
            <form onSubmit={handleRegisterNew} className="p-6 space-y-4">
              <div>
                <label className="text-xs font-bold uppercase tracking-wider text-slate-500 dark:text-slate-400 mb-1.5 block">
                  Device Identifier (Unique ID)
                </label>
                <div className="relative">
                  <input
                    type="text"
                    required
                    value={newDeviceId}
                    onChange={(e) => setNewDeviceId(e.target.value)}
                    placeholder="e.g. esp32-dht22-01"
                    className="w-full bg-slate-50 dark:bg-slate-950 border border-slate-300 dark:border-slate-800 rounded-xl px-3.5 py-2.5 text-xs font-mono text-emerald-700 dark:text-emerald-400 focus:outline-none focus:border-cyan-500 font-medium"
                  />
                </div>
                <p className="text-[11px] text-slate-400 dark:text-slate-500 mt-1">
                  MQTT topic: <span className="font-mono text-slate-600 dark:text-slate-400">tenants/{activeTenantId || '<tenant>'}/devices/{newDeviceId || '<id>'}/telemetry</span>
                </p>
              </div>

              <div>
                <label className="text-xs font-bold uppercase tracking-wider text-slate-500 dark:text-slate-400 mb-1.5 block">
                  Device Display Name
                </label>
                <input
                  type="text"
                  required
                  value={newName}
                  onChange={(e) => setNewName(e.target.value)}
                  placeholder="e.g. Server Room HVAC Sensor"
                  className="w-full bg-slate-50 dark:bg-slate-950 border border-slate-300 dark:border-slate-800 rounded-xl px-3.5 py-2.5 text-xs text-slate-900 dark:text-white focus:outline-none focus:border-cyan-500 font-medium"
                />
              </div>

              {channels.length > 0 && (
                <div>
                  <label className="text-xs font-bold uppercase tracking-wider text-slate-500 dark:text-slate-400 mb-1.5 block">
                    Assign to Channel / Group
                  </label>
                  <select
                    value={newChannelId}
                    onChange={(e) => setNewChannelId(e.target.value)}
                    className="w-full bg-slate-50 dark:bg-slate-950 border border-slate-300 dark:border-slate-800 rounded-xl px-3.5 py-2.5 text-xs text-slate-900 dark:text-white focus:outline-none focus:border-cyan-500 font-medium cursor-pointer"
                  >
                    <option value="">None (Standalone Sensor)</option>
                    {channels.map((ch) => (
                      <option key={ch.id} value={ch.id}>
                        {ch.name} ({ch.group || 'General'})
                      </option>
                    ))}
                  </select>
                </div>
              )}

              <div>
                <label className="text-xs font-bold uppercase tracking-wider text-slate-500 dark:text-slate-400 mb-1.5 block">
                  Device / Hardware Type
                </label>
                <select
                  value={newDeviceType}
                  onChange={(e) => setNewDeviceType(e.target.value)}
                  className="w-full bg-slate-50 dark:bg-slate-950 border border-slate-300 dark:border-slate-800 rounded-xl px-3.5 py-2.5 text-xs text-slate-900 dark:text-white focus:outline-none focus:border-cyan-500 font-medium cursor-pointer"
                >
                  <option value="ESP32 + DHT22">ESP32 + DHT22 (Temperature & Humidity)</option>
                  <option value="ESP32 + BME280">ESP32 + BME280 (Temp, Humidity, Pressure)</option>
                  <option value="Generic Sensor Node">Generic IoT Telemetry Node</option>
                </select>
              </div>

              {/* Action Buttons */}
              <div className="pt-4 flex items-center justify-end gap-2.5 border-t border-slate-200 dark:border-slate-800">
                <button
                  type="button"
                  onClick={onClose}
                  className="px-4 py-2 rounded-xl text-xs font-semibold text-slate-600 dark:text-slate-400 hover:bg-slate-100 dark:hover:bg-slate-800 transition"
                >
                  Cancel
                </button>
                <button
                  type="submit"
                  disabled={isRegistering}
                  className="px-4 py-2 rounded-xl bg-emerald-500 hover:bg-emerald-400 text-slate-950 font-bold text-xs flex items-center gap-1.5 transition shadow-sm"
                >
                  {isRegisterSuccess ? (
                    <>
                      <CheckCircle2 className="w-4 h-4" />
                      <span>Registered!</span>
                    </>
                  ) : (
                    <>
                      <Plus className="w-4 h-4" />
                      <span>Register Device</span>
                    </>
                  )}
                </button>
              </div>
            </form>
          )
        )}

        {/* TAB 3: ZERO-TOUCH CLAIM TOKEN */}
        {mode === 'claim' && (
          <div className="p-6 space-y-4 max-h-[75vh] overflow-y-auto">
            <form onSubmit={handleCreateClaimToken} className="space-y-3">
              <div className="p-3 rounded-xl bg-amber-50 border border-amber-200 text-[11px] text-amber-900 space-y-1.5">
                <div className="flex items-center justify-between gap-2">
                  <span className="font-bold">Zero-Touch Onboarding ({provConfig?.provisioning_mode || 'hybrid'})</span>
                  {provConfig?.ca_available && (
                    <a
                      href={getDeviceCACertDownloadUrl()}
                      target="_blank"
                      rel="noreferrer"
                      className="px-2 py-0.5 rounded-md bg-white border border-amber-300 text-[10px] font-bold text-amber-900 hover:bg-amber-100"
                    >
                      Download Device CA (.crt)
                    </a>
                  )}
                </div>
                <p>
                  Generate a short-lived bootstrap token so an ESP32 or simulator can claim either a classic <code className="font-mono font-bold">auth_token</code> or an AWS-style <code className="font-mono font-bold">X.509 mTLS</code> certificate via <code className="font-mono font-bold">POST /api/v1/devices/claim</code>.
                </p>
              </div>

              <div className="grid grid-cols-2 gap-3">
                <div>
                  <label className="text-[11px] font-bold uppercase tracking-wider text-slate-500 mb-1 block">Name Prefix</label>
                  <input
                    type="text"
                    value={claimNamePrefix}
                    onChange={(e) => setClaimNamePrefix(e.target.value)}
                    placeholder="ESP32 Sensor"
                    className="w-full bg-slate-50 border border-slate-300 rounded-xl px-3 py-2 text-xs text-slate-900 focus:outline-none focus:border-cyan-500"
                  />
                </div>
                <div>
                  <label className="text-[11px] font-bold uppercase tracking-wider text-slate-500 mb-1 block">Device Type</label>
                  <select
                    value={claimDeviceType}
                    onChange={(e) => setClaimDeviceType(e.target.value)}
                    className="w-full bg-slate-50 border border-slate-300 rounded-xl px-3 py-2 text-xs text-slate-900 focus:outline-none focus:border-cyan-500"
                  >
                    <option value="ESP32 + DHT22">ESP32 + DHT22</option>
                    <option value="ESP32 + BME280">ESP32 + BME280</option>
                    <option value="Generic Sensor Node">Generic Sensor Node</option>
                  </select>
                </div>
              </div>

              <div className="grid grid-cols-3 gap-3">
                <div>
                  <label className="text-[11px] font-bold uppercase tracking-wider text-slate-500 mb-1 block">Channel</label>
                  <select
                    value={claimChannelId}
                    onChange={(e) => setClaimChannelId(e.target.value)}
                    className="w-full bg-slate-50 border border-slate-300 rounded-xl px-2.5 py-2 text-xs text-slate-900 focus:outline-none focus:border-cyan-500"
                  >
                    <option value="">Standalone</option>
                    {channels.map((ch) => (
                      <option key={ch.id} value={ch.id}>{ch.name}</option>
                    ))}
                  </select>
                </div>
                <div>
                  <label className="text-[11px] font-bold uppercase tracking-wider text-slate-500 mb-1 block">Max Uses</label>
                  <input
                    type="number"
                    min="1"
                    max="100"
                    value={claimMaxUses}
                    onChange={(e) => setClaimMaxUses(e.target.value)}
                    className="w-full bg-slate-50 border border-slate-300 rounded-xl px-3 py-2 text-xs text-slate-900 focus:outline-none focus:border-cyan-500"
                  />
                </div>
                <div>
                  <label className="text-[11px] font-bold uppercase tracking-wider text-slate-500 mb-1 block">Expires</label>
                  <select
                    value={claimTtlMinutes}
                    onChange={(e) => setClaimTtlMinutes(e.target.value)}
                    className="w-full bg-slate-50 border border-slate-300 rounded-xl px-2.5 py-2 text-xs text-slate-900 focus:outline-none focus:border-cyan-500"
                  >
                    <option value={60}>1 Hour</option>
                    <option value={1440}>24 Hours</option>
                    <option value={10080}>7 Days</option>
                  </select>
                </div>
              </div>

              <div className="grid grid-cols-1 sm:grid-cols-2 gap-2 pt-1">
                <label className={`flex items-center gap-2 p-2.5 rounded-xl border text-[11px] font-semibold cursor-pointer ${
                  provConfig?.provisioning_mode === 'token_only'
                    ? 'bg-slate-100 border-slate-200 text-slate-400 cursor-not-allowed'
                    : 'bg-emerald-50/60 border-emerald-200 text-emerald-900'
                }`}>
                  <input
                    type="checkbox"
                    checked={claimRequireMtls}
                    disabled={provConfig?.provisioning_mode === 'token_only' || provConfig?.provisioning_mode === 'mtls_strict'}
                    onChange={(e) => setClaimRequireMtls(e.target.checked)}
                    className="rounded border-slate-300 text-emerald-600"
                  />
                  <span>Require X.509 mTLS (CSR)</span>
                </label>

                <label className="flex items-center gap-2 p-2.5 rounded-xl border bg-slate-50 border-slate-200 text-[11px] font-semibold text-slate-700 cursor-pointer">
                  <input
                    type="checkbox"
                    checked={claimAllowReclaim}
                    onChange={(e) => setClaimAllowReclaim(e.target.checked)}
                    className="rounded border-slate-300 text-cyan-600"
                  />
                  <span>Allow Re-Claim by Same Hardware</span>
                </label>
              </div>

              <button
                type="submit"
                disabled={isGeneratingClaim}
                className="w-full py-2.5 rounded-xl bg-amber-500 hover:bg-amber-400 text-slate-950 font-bold text-xs flex items-center justify-center gap-1.5 transition shadow-sm"
              >
                <KeyRound className="w-4 h-4" />
                <span>{isGeneratingClaim ? 'Generating...' : 'Generate Claim Token'}</span>
              </button>
            </form>

            {generatedClaimToken && (
              <div className="p-3.5 rounded-xl bg-emerald-50 border border-emerald-200 space-y-2">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-[11px] font-bold text-emerald-900">One-Time Claim Token Ready</span>
                  <button
                    type="button"
                    onClick={() => handleCopyText('claim_tok', generatedClaimToken)}
                    className="px-2.5 py-1 rounded-lg bg-white border border-emerald-300 text-[11px] font-semibold flex items-center gap-1 hover:bg-emerald-100"
                  >
                    {copiedField === 'claim_tok' ? <Check className="w-3 h-3 text-emerald-600" /> : <Copy className="w-3 h-3" />}
                    <span>{copiedField === 'claim_tok' ? 'Copied' : 'Copy Token'}</span>
                  </button>
                </div>
                <p className="font-mono text-xs font-bold text-emerald-950 break-all bg-white px-2.5 py-1.5 rounded-lg border border-emerald-200">
                  {generatedClaimToken}
                </p>
                <div className="text-[11px] text-emerald-900 space-y-1 bg-white/70 p-2.5 rounded-lg border border-emerald-200">
                  <p className="font-bold">ESP32 Captive Portal Setup:</p>
                  <p>1. Connect phone/laptop to Wi-Fi AP <code className="font-mono font-bold">IoT-Setup-XXXX</code> (default WPA2 pass: <code className="font-mono font-bold">iot-setup-2026</code>).</p>
                  <p>2. Open <code className="font-mono font-bold">http://192.168.4.1</code>, enter Wi-Fi, Server IP, and paste this claim token.</p>
                </div>
                <div className="space-y-1 text-[10px] font-mono text-emerald-900 bg-white/80 p-2 rounded-lg border border-emerald-200">
                  <p className="font-sans font-bold text-[10px] text-emerald-800 uppercase">Node Simulator Commands:</p>
                  {!claimRequireMtls && (
                    <p className="break-all">Token: go run firmware/tools/simulate_nodes.go -claim-token {generatedClaimToken}</p>
                  )}
                  {provConfig?.provisioning_mode !== 'token_only' && (
                    <p className="break-all">mTLS:  go run firmware/tools/simulate_nodes.go -mtls -broker ssl://localhost:8883 -insecure -claim-token {generatedClaimToken}</p>
                  )}
                </div>
              </div>
            )}

            {provTokens.length > 0 && (
              <div className="space-y-2 pt-2 border-t border-slate-200">
                <span className="text-[11px] font-bold uppercase tracking-wider text-slate-400 block">
                  Active Workspace Claim Tokens ({provTokens.length})
                </span>
                <div className="space-y-1.5 max-h-36 overflow-y-auto">
                  {provTokens.map((pt) => (
                    <div key={pt.id} className="p-2.5 rounded-xl bg-slate-50 border border-slate-200 flex items-center justify-between text-[11px]">
                      <div>
                        <div className="flex items-center gap-1.5 flex-wrap">
                          <span className="font-mono font-bold text-slate-800">{pt.token_prefix}</span>
                          {pt.require_mtls && (
                            <span className="px-1.5 py-0.2 rounded bg-emerald-100 text-emerald-800 border border-emerald-200 text-[9px] font-bold">
                              mTLS Only
                            </span>
                          )}
                          {!pt.allow_reclaim && (
                            <span className="px-1.5 py-0.2 rounded bg-amber-100 text-amber-800 border border-amber-200 text-[9px] font-bold">
                              Strict One-Claim
                            </span>
                          )}
                        </div>
                        <div className="text-[10px] text-slate-500 flex items-center gap-2 mt-0.5">
                          <span>Uses: {pt.uses_count}/{pt.max_uses}</span>
                          <span>&bull;</span>
                          <span className="inline-flex items-center gap-1">
                            <Clock className="w-3 h-3" />
                            Exp: {new Date(pt.expires_at).toLocaleDateString()}
                          </span>
                        </div>
                      </div>
                      <button
                        type="button"
                        onClick={() => handleRevokeProvToken(pt.id)}
                        className="p-1.5 rounded-lg text-slate-400 hover:text-rose-600 hover:bg-rose-50 transition"
                        title="Revoke Claim Token"
                      >
                        <Trash2 className="w-3.5 h-3.5" />
                      </button>
                    </div>
                  ))}
                </div>
              </div>
            )}
          </div>
        )}

      </div>
    </div>
  );
}
