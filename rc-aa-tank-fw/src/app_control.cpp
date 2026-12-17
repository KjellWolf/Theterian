#include "app_control.h"
#include <ArduinoJson.h>

static AppControl appControl;

AppControl& AppControl::instance() { return appControl; }

void AppControl::begin() {
  disarm();
}

static float boundedAxis(const JsonVariant& value) {
  if (!value.is<float>()) return 0.0f;
  float axis = value.as<float>();
  if (axis > 1.0f) axis = 1.0f;
  if (axis < -1.0f) axis = -1.0f;
  return axis;
}

bool AppControl::applyJson(const String& json) {
  JsonDocument doc;
  DeserializationError err = deserializeJson(doc, json);
  if (err) return false;

  if (doc["throttle"].is<float>()) throttle_ = boundedAxis(doc["throttle"]);
  if (doc["steering"].is<float>()) steering_ = boundedAxis(doc["steering"]);
  if (doc["azimuth"].is<float>()) azimuth_ = boundedAxis(doc["azimuth"]);
  if (doc["elevation"].is<float>()) elevation_ = boundedAxis(doc["elevation"]);
  requestedArm_ = doc["arm"].is<bool>() ? doc["arm"].as<bool>() : false;

  lastPacketMs_ = millis();
  return true;
}

void AppControl::update() {
  if (millis() - lastPacketMs_ > 250) {
    disarm();
    return;
  }

  if (!requestedArm_) {
    armed_ = false;
    armNeutralSinceMs_ = 0;
    return;
  }

  bool neutral = abs(throttle_) < 0.05f && abs(steering_) < 0.05f &&
                 abs(azimuth_) < 0.05f && abs(elevation_) < 0.05f;
  if (!neutral) {
    armNeutralSinceMs_ = 0;
    armed_ = false;
    return;
  }

  uint32_t now = millis();
  if (armNeutralSinceMs_ == 0) armNeutralSinceMs_ = now;
  if (now - armNeutralSinceMs_ >= 500) armed_ = true;
}

void AppControl::disconnect() { disarm(); }

void AppControl::disarm() {
  throttle_ = steering_ = azimuth_ = elevation_ = 0.0f;
  requestedArm_ = false;
  armed_ = false;
  armNeutralSinceMs_ = 0;
  lastPacketMs_ = 0;
}

bool AppControl::armed() const { return armed_ && heartbeatValid(); }
bool AppControl::heartbeatValid() const {
  return lastPacketMs_ != 0 && millis() - lastPacketMs_ <= 250;
}
float AppControl::throttle() const { return heartbeatValid() ? throttle_ : 0.0f; }
float AppControl::steering() const { return heartbeatValid() ? steering_ : 0.0f; }
float AppControl::azimuth() const { return heartbeatValid() ? azimuth_ : 0.0f; }
float AppControl::elevation() const { return heartbeatValid() ? elevation_ : 0.0f; }
