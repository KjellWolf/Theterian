#pragma once
#include <Arduino.h>
#include <IBusBM.h>

class IBUSInput {
public:
  void begin();
  void update();
  bool valid() const;
  bool armed() const;
  uint8_t mode() const;
  float throttle() const;
  float steering() const;
  float azimuth() const;
  float elevation() const;
  uint16_t channel(uint8_t index) const;
  void setTelemetryVoltage(float volts);

private:
  IBusBM ibus_;
  uint16_t channels_[6] = {1500, 1500, 1500, 1500, 1000, 1500};
  uint32_t lastValidMs_ = 0;
  uint8_t lastReceiveCount_ = 0;
  uint8_t voltageSensorAddress_ = 0;

  static float stickFloat(uint16_t raw, uint16_t deadbandUs);
};
