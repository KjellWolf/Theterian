#include "runtime_parameters.h"
#include "config.h"
#include <Preferences.h>
#include <ArduinoJson.h>

static RuntimeParameters runtime;

RuntimeParameters& RuntimeParameters::instance() { return runtime; }

void RuntimeParameters::begin() {
  Preferences prefs;
  if (!prefs.begin("opto-gepard", false)) return;
  maxDrivePwm = prefs.getUChar("maxDrive", Config::MAX_DRIVE_PWM);
  limpScale = prefs.getFloat("limp", Config::LIMP_HOME_PWM_SCALE);
  driveAccel = prefs.getFloat("accel", Config::DRIVE_ACCEL_PWM_PER_SEC);
  driveDecel = prefs.getFloat("decel", Config::DRIVE_DECEL_PWM_PER_SEC);
  steeringWeight = prefs.getFloat("steer", Config::STEERING_MIX_WEIGHT);
  azimuthMaxSpeed = prefs.getFloat("azSpeed", Config::AZIMUTH_MAX_SPEED_SPS);
  azimuthAccel = prefs.getFloat("azAccel", Config::AZIMUTH_ACCEL_SPS2);
  elevationMaxSpeed = prefs.getFloat("elSpeed", Config::ELEV_MAX_SPEED_SPS);
  elevationAccel = prefs.getFloat("elAccel", Config::ELEV_ACCEL_SPS2);
  elevationMin = prefs.getInt("elMin", Config::ELEV_SOFT_LIMIT_MIN_STEPS);
  elevationMax = prefs.getInt("elMax", Config::ELEV_SOFT_LIMIT_MAX_STEPS);
  stage1Voltage = prefs.getFloat("vStage1", Config::VBAT_STAGE1_PERIPHERY_CUT_V);
  stage2Voltage = prefs.getFloat("vStage2", Config::VBAT_STAGE2_TURRET_CUT_V);
  stage3Voltage = prefs.getFloat("vStage3", Config::VBAT_STAGE3_CRITICAL_SHUT_V);
  hysteresis = prefs.getFloat("vhyst", Config::VBAT_HYSTERESIS_V);
  filterAlpha = prefs.getFloat("vAlpha", Config::VBAT_FILTER_ALPHA);
  prefs.end();
}

bool RuntimeParameters::applyJson(const String& json) {
  JsonDocument doc;
  DeserializationError err = deserializeJson(doc, json);
  if (err) return false;

  if (doc["maxDrivePwm"].is<uint16_t>()) {
    uint16_t value = doc["maxDrivePwm"];
    if (value <= 255) maxDrivePwm = static_cast<uint8_t>(value);
  }
  if (doc["limpScale"].is<float>()) limpScale = constrain(doc["limpScale"].as<float>(), 0.10f, 1.0f);
  if (doc["driveAccel"].is<float>()) driveAccel = constrain(doc["driveAccel"].as<float>(), 1.0f, 2000.0f);
  if (doc["driveDecel"].is<float>()) driveDecel = constrain(doc["driveDecel"].as<float>(), 1.0f, 3000.0f);
  if (doc["steeringWeight"].is<float>()) steeringWeight = constrain(doc["steeringWeight"].as<float>(), 0.0f, 2.0f);
  if (doc["azimuthMaxSpeed"].is<float>()) azimuthMaxSpeed = constrain(doc["azimuthMaxSpeed"].as<float>(), 1.0f, 5000.0f);
  if (doc["azimuthAccel"].is<float>()) azimuthAccel = constrain(doc["azimuthAccel"].as<float>(), 1.0f, 10000.0f);
  if (doc["elevationMaxSpeed"].is<float>()) elevationMaxSpeed = constrain(doc["elevationMaxSpeed"].as<float>(), 1.0f, 3000.0f);
  if (doc["elevationAccel"].is<float>()) elevationAccel = constrain(doc["elevationAccel"].as<float>(), 1.0f, 10000.0f);
  if (doc["elevationMin"].is<int32_t>() && doc["elevationMax"].is<int32_t>()) {
    elevationMin = doc["elevationMin"].as<int32_t>();
    elevationMax = doc["elevationMax"].as<int32_t>();
    if (elevationMin >= elevationMax) {
      elevationMin = Config::ELEV_SOFT_LIMIT_MIN_STEPS;
      elevationMax = Config::ELEV_SOFT_LIMIT_MAX_STEPS;
    }
  }
  if (doc["stage1Voltage"].is<float>()) stage1Voltage = constrain(doc["stage1Voltage"].as<float>(), 18.0f, 30.0f);
  if (doc["stage2Voltage"].is<float>()) stage2Voltage = constrain(doc["stage2Voltage"].as<float>(), 18.0f, 30.0f);
  if (doc["stage3Voltage"].is<float>()) stage3Voltage = constrain(doc["stage3Voltage"].as<float>(), 18.0f, 30.0f);
  if (stage3Voltage >= stage2Voltage || stage2Voltage >= stage1Voltage) {
    stage1Voltage = Config::VBAT_STAGE1_PERIPHERY_CUT_V;
    stage2Voltage = Config::VBAT_STAGE2_TURRET_CUT_V;
    stage3Voltage = Config::VBAT_STAGE3_CRITICAL_SHUT_V;
  }
  if (doc["hysteresis"].is<float>()) hysteresis = constrain(doc["hysteresis"].as<float>(), 0.0f, 2.0f);
  if (doc["filterAlpha"].is<float>()) filterAlpha = constrain(doc["filterAlpha"].as<float>(), 0.01f, 1.0f);
  if (doc["save"].is<bool>() && doc["save"].as<bool>()) save();
  return true;
}

void RuntimeParameters::save() {
  Preferences prefs;
  if (!prefs.begin("opto-gepard", false)) return;
  prefs.putUChar("maxDrive", maxDrivePwm);
  prefs.putFloat("limp", limpScale);
  prefs.putFloat("accel", driveAccel);
  prefs.putFloat("decel", driveDecel);
  prefs.putFloat("steer", steeringWeight);
  prefs.putFloat("azSpeed", azimuthMaxSpeed);
  prefs.putFloat("azAccel", azimuthAccel);
  prefs.putFloat("elSpeed", elevationMaxSpeed);
  prefs.putFloat("elAccel", elevationAccel);
  prefs.putInt("elMin", elevationMin);
  prefs.putInt("elMax", elevationMax);
  prefs.putFloat("vStage1", stage1Voltage);
  prefs.putFloat("vStage2", stage2Voltage);
  prefs.putFloat("vStage3", stage3Voltage);
  prefs.putFloat("vhyst", hysteresis);
  prefs.putFloat("vAlpha", filterAlpha);
  prefs.end();
}

String RuntimeParameters::toJson() const {
  JsonDocument doc;
  doc["maxDrivePwm"] = maxDrivePwm;
  doc["limpScale"] = limpScale;
  doc["driveAccel"] = driveAccel;
  doc["driveDecel"] = driveDecel;
  doc["steeringWeight"] = steeringWeight;
  doc["azimuthMaxSpeed"] = azimuthMaxSpeed;
  doc["azimuthAccel"] = azimuthAccel;
  doc["elevationMaxSpeed"] = elevationMaxSpeed;
  doc["elevationAccel"] = elevationAccel;
  doc["elevationMin"] = elevationMin;
  doc["elevationMax"] = elevationMax;
  doc["stage1Voltage"] = stage1Voltage;
  doc["stage2Voltage"] = stage2Voltage;
  doc["stage3Voltage"] = stage3Voltage;
  doc["hysteresis"] = hysteresis;
  doc["filterAlpha"] = filterAlpha;
  String out;
  serializeJson(doc, out);
  return out;
}
