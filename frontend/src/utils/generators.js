/**
 * Utility functions for generating Tenant IDs and Channel IDs
 */

export function generateUUID() {
  if (typeof crypto !== 'undefined' && crypto.randomUUID) {
    return crypto.randomUUID();
  }
  return 'xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx'.replace(/[xy]/g, function (c) {
    const r = (Math.random() * 16) | 0;
    const v = c === 'x' ? r : (r & 0x3) | 0x8;
    return v.toString(16);
  });
}

export function generateChannelId(name = '') {
  const cleanName = name ? name.toLowerCase().replace(/[^a-z0-9]/g, '-').slice(0, 10) : 'node';
  const randPart = Math.random().toString(36).substring(2, 8);
  return `chan-${cleanName}-${randPart}`;
}
