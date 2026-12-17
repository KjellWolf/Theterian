#pragma once
#include <Arduino.h>

class AppControl {
public:
  static AppControl& instance();
  void begin();
  bool applyJson(const String& json);
  void update();
  void disconnect();
  void disarm();

  bool armed() const;
  bool heartbeatValid() const;
  float throttle() const;
  float steering() const;
  float azimuth() const;
  float elevation() const;

private:
  float throttle_ = 0.0f;
  float steering_ = 0.0f;
  float azimuth_ = 0.0f;
  float elevation_ = 0.0f;
  bool requestedArm_ = false;
  bool armed_ = false;
  uint32_t lastPacketMs_ = 0;
  uint32_t armNeutralSinceMs_ = 0;
};
