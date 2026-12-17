#pragma once
#include <Arduino.h>
#include "power_monitor.h"

class DriveControl {
public:
  void begin();
  void update(float throttle, float steering, bool armed, bool failsafe, PowerStage stage);
  int16_t leftPwm() const;
  int16_t rightPwm() const;

private:
  float leftCommand_ = 0.0f;
  float rightCommand_ = 0.0f;
  int16_t leftPwm_ = 0;
  int16_t rightPwm_ = 0;
  uint32_t lastUpdateMs_ = 0;

  void setBridge(uint8_t rpwmPin, uint8_t lpwmPin, uint8_t enablePin, int16_t pwm);
};
