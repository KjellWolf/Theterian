#pragma once
#include <Arduino.h>

struct RuntimeParameters {
  uint8_t maxDrivePwm = 120;
  float limpScale = 0.60f;
  float driveAccel = 400.0f;
  float driveDecel = 700.0f;
  float steeringWeight = 1.0f;
  float azimuthMaxSpeed = 800.0f;
  float azimuthAccel = 1600.0f;
  float elevationMaxSpeed = 500.0f;
  float elevationAccel = 1000.0f;
  int32_t elevationMin = -2000;
  int32_t elevationMax = 2000;
  float stage1Voltage = 23.2f;
  float stage2Voltage = 22.4f;
  float stage3Voltage = 21.6f;
  float hysteresis = 0.40f;
  float filterAlpha = 0.15f;

  static RuntimeParameters& instance();
  void begin();
  bool applyJson(const String& json);
  String toJson() const;
  void save();
};
