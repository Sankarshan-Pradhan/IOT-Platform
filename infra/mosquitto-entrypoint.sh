#!/bin/sh
set -e

CONF_SRC="/mosquitto/config/mosquitto.conf"
CONF_RUN="/tmp/mosquitto.conf"
DYNSEC_FILE="/mosquitto/data/dynamic-security.json"

cp "$CONF_SRC" "$CONF_RUN"

if [ "${ALLOW_ANONYMOUS_MQTT:-false}" = "true" ]; then
  sed -i 's/^allow_anonymous false/allow_anonymous true/' "$CONF_RUN"
  sed -i '/^plugin /d' "$CONF_RUN"
  sed -i '/^plugin_opt_/d' "$CONF_RUN"
else
  if [ ! -f "$DYNSEC_FILE" ]; then
    mosquitto_ctrl dynsec init "$DYNSEC_FILE" "${MQTT_ADMIN_USER:-admin}" "${MQTT_ADMIN_PASSWORD:-iot_mqtt_admin_2026}"
    mosquitto_ctrl -f "$DYNSEC_FILE" dynsec addRoleACL admin publishClientSend "#" allow
  fi
  chown 1883:1883 "$DYNSEC_FILE"
  chmod 600 "$DYNSEC_FILE"
fi

exec /usr/sbin/mosquitto -c "$CONF_RUN"
