package handlers

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"iot-backend/backend/models"
)

const firmwareStorageDir = "./data/firmware"

func (h *APIHandler) resolveOTATenant(caller *models.JWTClaims, rawTenant string, defaultForAdmin bool) (string, int, string) {
	if caller == nil {
		return "", http.StatusUnauthorized, "Unauthorized: authentication required"
	}
	tenantID := strings.TrimSpace(rawTenant)
	if tenantID != "" {
		tenantID = h.resolveTenantID(tenantID)
	}
	if caller.Role != "admin" {
		if tenantID != "" && !h.userOwnsTenant(caller, tenantID) {
			return "", http.StatusForbidden, "Forbidden: you do not have permission for this workspace"
		}
		if tenantID == "" {
			if caller.TenantID != "" && h.userOwnsTenant(caller, caller.TenantID) {
				tenantID = h.resolveTenantID(caller.TenantID)
			} else if userTenants := h.getUserTenantIDs(caller); len(userTenants) > 0 {
				tenantID = userTenants[0]
			}
		}
	} else if tenantID == "" && defaultForAdmin {
		tenantID = "a0000000-0000-0000-0000-000000000001"
	}
	return tenantID, http.StatusOK, ""
}

func (h *APIHandler) findFirmwareByID(id string) (models.Firmware, bool) {
	if h.isDBReady() {
		var fw models.Firmware
		err := h.DB.QueryRow(`
			SELECT id, COALESCE(tenant_id, ''), version, device_type, filename, size_bytes, checksum_sha, COALESCE(description, ''), created_at
			FROM firmware_packages WHERE id = $1
		`, id).Scan(&fw.ID, &fw.TenantID, &fw.Version, &fw.DeviceType, &fw.Filename, &fw.SizeBytes, &fw.ChecksumSHA, &fw.Description, &fw.CreatedAt)
		if err == nil {
			return fw, true
		}
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	fw, ok := h.memFirmwares[id]
	return fw, ok
}

func (h *APIHandler) findFirmwareByFilename(safeFilename string) (models.Firmware, bool) {
	if h.isDBReady() {
		var fw models.Firmware
		err := h.DB.QueryRow(`
			SELECT id, COALESCE(tenant_id, ''), version, device_type, filename, size_bytes, checksum_sha, COALESCE(description, ''), created_at
			FROM firmware_packages WHERE filename = $1 ORDER BY created_at DESC LIMIT 1
		`, safeFilename).Scan(&fw.ID, &fw.TenantID, &fw.Version, &fw.DeviceType, &fw.Filename, &fw.SizeBytes, &fw.ChecksumSHA, &fw.Description, &fw.CreatedAt)
		if err == nil {
			return fw, true
		}
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, fw := range h.memFirmwares {
		if fw.Filename == safeFilename {
			return fw, true
		}
	}
	return models.Firmware{}, false
}

func (h *APIHandler) findDeviceByToken(rawToken string) *models.Device {
	tok := strings.TrimSpace(rawToken)
	if tok == "" {
		return nil
	}
	tokHash := hashDeviceToken(tok)
	if h.isDBReady() {
		var d models.Device
		err := h.DB.QueryRow(`
			SELECT device_id, COALESCE(tenant_id::text, ''), COALESCE(name, ''), status
			FROM devices WHERE auth_token_hash = $1 AND revoked_at IS NULL AND status != 'revoked' LIMIT 1
		`, tokHash).Scan(&d.DeviceID, &d.TenantID, &d.Name, &d.Status)
		if err == nil {
			return &d
		}
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, d := range h.memDevices {
		if d.RevokedAt != nil || strings.EqualFold(d.Status, "revoked") {
			continue
		}
		if d.AuthTokenHash != "" && hmac.Equal([]byte(d.AuthTokenHash), []byte(tokHash)) {
			copyDev := d
			return &copyDev
		}
	}
	return nil
}

// UploadFirmware handles POST /api/v1/ota/firmware
// Receives multi-part file binary upload, records metadata, and stores on disk.
func (h *APIHandler) UploadFirmware(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required")
		return
	}

	// 10 MB maximum upload size for ESP32 flash binaries
	if err := r.ParseMultipartForm(10 << 20); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Failed to parse form: %v", err))
		return
	}

	tenantID, code, msg := h.resolveOTATenant(caller, r.FormValue("tenant_id"), true)
	if code != http.StatusOK {
		writeError(w, code, msg)
		return
	}
	if tenantID == "" {
		writeError(w, http.StatusForbidden, "Forbidden: no workspace available for firmware upload")
		return
	}

	file, header, err := r.FormFile("binary")
	if err != nil {
		writeError(w, http.StatusBadRequest, "Missing 'binary' firmware file in form-data")
		return
	}
	defer file.Close()

	version := sanitizeDeviceID(r.FormValue("version"))
	if version == "" {
		version = "1.0.1"
	}
	deviceType := sanitizeDeviceID(r.FormValue("device_type"))
	if deviceType == "" {
		deviceType = "esp32"
	}
	description := strings.TrimSpace(r.FormValue("description"))

	baseUploadName := filepath.Base(header.Filename)
	if !strings.HasSuffix(strings.ToLower(baseUploadName), ".bin") {
		writeError(w, http.StatusBadRequest, "Only compiled .bin firmware images are permitted")
		return
	}

	// Ensure destination directory exists
	if err := os.MkdirAll(firmwareStorageDir, 0755); err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to create firmware storage directory")
		return
	}

	tenantShort := hashDeviceToken(tenantID)[:8]
	safeFilename := fmt.Sprintf("%s_%s_%s_%s", tenantShort, strings.ToLower(deviceType), version, baseUploadName)
	dstPath := filepath.Join(firmwareStorageDir, safeFilename)

	dstFile, err := os.Create(dstPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("Failed to store firmware: %v", err))
		return
	}
	defer dstFile.Close()

	hasher := sha256.New()
	multiWriter := io.MultiWriter(dstFile, hasher)

	written, err := io.Copy(multiWriter, file)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("Failed to write firmware: %v", err))
		return
	}

	checksum := hex.EncodeToString(hasher.Sum(nil))
	verSlug := version
	if len(verSlug) > 36 {
		verSlug = verSlug[:36]
	}
	firmwareID := fmt.Sprintf("fw-%s-%s-%s", tenantShort, verSlug, checksum[:8])

	fw := models.Firmware{
		ID:          firmwareID,
		TenantID:    tenantID,
		Version:     version,
		DeviceType:  deviceType,
		Filename:    safeFilename,
		SizeBytes:   written,
		ChecksumSHA: checksum,
		Description: description,
		CreatedAt:   time.Now().UTC(),
	}

	h.mu.Lock()
	h.memFirmwares[fw.ID] = fw
	h.mu.Unlock()

	if h.isDBReady() {
		_, _ = h.DB.Exec(`
			INSERT INTO firmware_packages (id, tenant_id, version, device_type, filename, size_bytes, checksum_sha, description, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
			ON CONFLICT (id) DO NOTHING;
		`, fw.ID, fw.TenantID, fw.Version, fw.DeviceType, fw.Filename, fw.SizeBytes, fw.ChecksumSHA, fw.Description, fw.CreatedAt)
	}

	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"status":   "success",
		"message":  "Firmware binary uploaded and verified successfully",
		"firmware": fw,
	})
}

// ListFirmwares handles GET /api/v1/ota/firmware
func (h *APIHandler) ListFirmwares(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	tenantID, code, msg := h.resolveOTATenant(caller, r.URL.Query().Get("tenant_id"), false)
	if code != http.StatusOK {
		writeError(w, code, msg)
		return
	}
	if caller.Role != "admin" && tenantID == "" {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"count":     0,
			"firmwares": []models.Firmware{},
		})
		return
	}

	if h.isDBReady() {
		query := `
			SELECT id, COALESCE(tenant_id, ''), version, device_type, filename, size_bytes, checksum_sha, COALESCE(description, ''), created_at
			FROM firmware_packages
		`
		args := make([]interface{}, 0, 1)
		if tenantID != "" {
			query += " WHERE tenant_id = $1"
			args = append(args, tenantID)
		}
		query += " ORDER BY created_at DESC;"

		rows, err := h.DB.Query(query, args...)
		if err == nil {
			defer rows.Close()
			list := make([]models.Firmware, 0)
			for rows.Next() {
				var fw models.Firmware
				if err := rows.Scan(&fw.ID, &fw.TenantID, &fw.Version, &fw.DeviceType, &fw.Filename, &fw.SizeBytes, &fw.ChecksumSHA, &fw.Description, &fw.CreatedAt); err == nil {
					list = append(list, fw)
				}
			}
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"count":     len(list),
				"firmwares": list,
			})
			return
		}
	}

	h.mu.RLock()
	defer h.mu.RUnlock()

	list := make([]models.Firmware, 0, len(h.memFirmwares))
	for _, f := range h.memFirmwares {
		if tenantID != "" && f.TenantID != tenantID {
			continue
		}
		list = append(list, f)
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"count":     len(list),
		"firmwares": list,
	})
}

func (h *APIHandler) hasValidDeviceToken(rawToken string) bool {
	return h.findDeviceByToken(rawToken) != nil
}

// GetFirmwareBinary handles GET /api/v1/ota/firmware/{filename}
// Serves raw application/octet-stream binary for authenticated devices or operators.
func (h *APIHandler) GetFirmwareBinary(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	var authDevice *models.Device
	if caller == nil {
		if certDev, certCode, certMsg, usedCert := h.authenticateDeviceCertRequest(r, "", ""); usedCert {
			if certCode != http.StatusOK {
				writeError(w, certCode, certMsg)
				return
			}
			authDevice = certDev
		} else {
			devTok := h.extractDeviceToken(r)
			if devTok == "" {
				devTok = strings.TrimSpace(r.URL.Query().Get("token"))
			}
			authDevice = h.findDeviceByToken(devTok)
		}
	}
	if caller == nil && authDevice == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: valid operator JWT, device auth token, or mTLS certificate required to download firmware")
		return
	}

	filename := r.PathValue("filename")
	if filename == "" {
		writeError(w, http.StatusBadRequest, "Filename parameter is required")
		return
	}

	safeFilename := filepath.Clean(filepath.Base(filename))
	if fw, ok := h.findFirmwareByFilename(safeFilename); ok && fw.TenantID != "" {
		if caller != nil && caller.Role != "admin" && !h.userOwnsTenant(caller, fw.TenantID) {
			writeError(w, http.StatusForbidden, "Forbidden: you do not have permission to download firmware from another workspace")
			return
		}
		if caller == nil && authDevice != nil && authDevice.TenantID != fw.TenantID {
			writeError(w, http.StatusForbidden, "Forbidden: device is not authorized for this workspace firmware")
			return
		}
	}

	filePath := filepath.Join(firmwareStorageDir, safeFilename)

	fileInfo, err := os.Stat(filePath)
	if os.IsNotExist(err) {
		writeError(w, http.StatusNotFound, "Firmware binary not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to inspect firmware file")
		return
	}

	file, err := os.Open(filePath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to read firmware file")
		return
	}
	defer file.Close()

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s\"", safeFilename))
	w.Header().Set("Content-Length", fmt.Sprintf("%d", fileInfo.Size()))

	http.ServeContent(w, r, safeFilename, fileInfo.ModTime(), file)
}

// DeleteFirmware handles DELETE /api/v1/ota/firmware/{id}
// Removes a firmware package record and its stored .bin binary from disk.
func (h *APIHandler) DeleteFirmware(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required")
		return
	}

	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "Firmware ID is required")
		return
	}

	fw, found := h.findFirmwareByID(id)
	if !found {
		writeError(w, http.StatusNotFound, "Firmware package not found")
		return
	}
	if caller.Role != "admin" && (fw.TenantID == "" || !h.userOwnsTenant(caller, fw.TenantID)) {
		writeError(w, http.StatusForbidden, "Forbidden: you do not have permission to delete this firmware package")
		return
	}

	if h.isDBReady() {
		_, _ = h.DB.Exec("DELETE FROM firmware_packages WHERE id = $1", id)
	}

	h.mu.Lock()
	delete(h.memFirmwares, id)
	h.mu.Unlock()

	if fw.Filename != "" {
		safeFilename := filepath.Clean(filepath.Base(fw.Filename))
		_ = os.Remove(filepath.Join(firmwareStorageDir, safeFilename))
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":  "success",
		"id":      id,
		"message": "Firmware package deleted successfully",
	})
}

// TriggerDeviceOTA handles POST /api/v1/devices/{id}/ota
// Dispatches an OTA update command to the device via MQTT.
func (h *APIHandler) TriggerDeviceOTA(w http.ResponseWriter, r *http.Request) {
	caller := h.getCaller(r)
	if caller == nil {
		writeError(w, http.StatusUnauthorized, "Unauthorized: authentication required")
		return
	}

	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "Device ID is required in URL path")
		return
	}

	tenantHint := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	dev, code, msg := h.resolveDeviceForCaller(caller, tenantHint, id)
	if code != http.StatusOK {
		writeError(w, code, msg)
		return
	}
	if dev.RevokedAt != nil || strings.EqualFold(dev.Status, "revoked") {
		writeError(w, http.StatusForbidden, "Forbidden: cannot dispatch OTA to a revoked device")
		return
	}

	var req struct {
		Version     string `json:"version"`
		Filename    string `json:"filename"`
		FirmwareURL string `json:"firmware_url"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request JSON payload")
		return
	}

	if req.Filename != "" {
		baseReqFile := filepath.Base(req.Filename)
		if fw, ok := h.findFirmwareByFilename(baseReqFile); ok {
			if fw.TenantID != "" && fw.TenantID != dev.TenantID && caller.Role != "admin" {
				writeError(w, http.StatusForbidden, "Forbidden: cannot deploy firmware owned by another workspace")
				return
			}
			if req.Version == "" {
				req.Version = fw.Version
			}
		}
	}
	if req.Version == "" {
		req.Version = "v1.1.0"
	}

	downloadURL := req.FirmwareURL
	if downloadURL == "" {
		if pubURL := os.Getenv("PUBLIC_SERVER_URL"); pubURL != "" {
			pubURL = strings.TrimRight(pubURL, "/")
			if req.Filename != "" {
				downloadURL = fmt.Sprintf("%s/api/v1/ota/firmware/%s", pubURL, req.Filename)
			} else {
				downloadURL = fmt.Sprintf("%s/api/v1/ota/firmware/esp32_firmware_%s.bin", pubURL, req.Version)
			}
		} else {
			host := r.Host
			scheme := "http"
			if r.TLS != nil {
				scheme = "https"
			}
			if req.Filename != "" {
				downloadURL = fmt.Sprintf("%s://%s/api/v1/ota/firmware/%s", scheme, host, req.Filename)
			} else {
				downloadURL = fmt.Sprintf("%s://%s/api/v1/ota/firmware/esp32_firmware_%s.bin", scheme, host, req.Version)
			}
		}
	}

	checksumSHA := ""
	targetFilename := filepath.Base(downloadURL)
	if idx := strings.Index(targetFilename, "?"); idx != -1 {
		targetFilename = targetFilename[:idx]
	}
	if fw, ok := h.findFirmwareByFilename(targetFilename); ok && (fw.TenantID == "" || fw.TenantID == dev.TenantID) {
		checksumSHA = fw.ChecksumSHA
	} else if h.isDBReady() {
		_ = h.DB.QueryRow(`
			SELECT COALESCE(checksum_sha, '')
			FROM firmware_packages
			WHERE (filename = $1 OR version = $2) AND (tenant_id = $3 OR tenant_id IS NULL OR tenant_id = '')
			ORDER BY (tenant_id = $3) DESC, created_at DESC LIMIT 1
		`, targetFilename, req.Version, dev.TenantID).Scan(&checksumSHA)
	}
	if checksumSHA == "" {
		h.mu.RLock()
		for _, fw := range h.memFirmwares {
			if (fw.TenantID == "" || fw.TenantID == dev.TenantID) && (fw.Filename == targetFilename || fw.Version == req.Version) {
				checksumSHA = fw.ChecksumSHA
				break
			}
		}
		h.mu.RUnlock()
	}

	payloadMap := map[string]interface{}{
		"url":          downloadURL,
		"version":      req.Version,
		"checksum_sha": checksumSHA,
	}
	payloadBytes, _ := json.Marshal(payloadMap)

	cmdID := fmt.Sprintf("cmd-ota-%d", time.Now().UnixNano()%1000000)
	now := time.Now().UTC()

	cmd := models.DeviceCommand{
		ID:        cmdID,
		DeviceID:  dev.DeviceID,
		TenantID:  dev.TenantID,
		Action:    "ota_update",
		Payload:   payloadBytes,
		Status:    "PENDING",
		Response:  "OTA firmware upgrade dispatched to device",
		SentAt:    now,
	}

	h.mu.Lock()
	h.memCommands[cmdID] = cmd
	// Pre-update firmware version on device
	k := deviceKey(dev.TenantID, dev.DeviceID)
	if d, ok := h.memDevices[k]; ok {
		d.FirmwareVersion = fmt.Sprintf("%s (flashing...)", req.Version)
		d.UpdatedAt = now
		h.memDevices[k] = d
	}
	h.mu.Unlock()

	if h.isDBReady() {
		_, _ = h.DB.Exec(`
			INSERT INTO device_commands (id, device_id, tenant_id, action, payload, status, response, sent_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8);
		`, cmd.ID, cmd.DeviceID, cmd.TenantID, cmd.Action, cmd.Payload, cmd.Status, cmd.Response, cmd.SentAt)

		_, _ = h.DB.Exec("UPDATE devices SET firmware_version = $1, updated_at = NOW() WHERE tenant_id::text = $2 AND (device_id = $3 OR id::text = $3)",
			fmt.Sprintf("%s (flashing...)", req.Version), dev.TenantID, dev.DeviceID)
	}

	// Dispatch downlink via MQTT
	h.mu.RLock()
	pub := h.mqttPub
	h.mu.RUnlock()

	if pub != nil {
		mqttPayload, _ := json.Marshal(map[string]interface{}{
			"command_id": cmdID,
			"device_id":  dev.DeviceID,
			"action":     "ota_update",
			"payload":    payloadMap,
			"timestamp":  now.Unix(),
		})
		if tenantPub, ok := pub.(TenantMQTTPublisher); ok {
			_ = tenantPub.PublishCommandForTenant(dev.TenantID, dev.DeviceID, mqttPayload)
		} else {
			_ = pub.PublishCommand(dev.DeviceID, mqttPayload)
		}
	}

	if h.sseBroker != nil {
		h.sseBroker.BroadcastTenant(cmd.TenantID, "command_sent", cmd)
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":      "success",
		"message":     fmt.Sprintf("OTA firmware upgrade command dispatched to device '%s'", id),
		"command_id":  cmdID,
		"target_version": req.Version,
		"firmware_url":   downloadURL,
	})
}
