#pragma once
#include <Arduino.h>
#include "power_monitor.h"

enum class SystemState : uint8_t {
  FAILSAFE,
  DISARMED,
  ACTIVE
};

class Telemetry {
public:
  void begin();
  void update(float voltage, PowerStage stage, bool armed, SystemState state,
              int16_t leftPwm, int16_t rightPwm,
              int32_t azimuth, int32_t elevation);
  void pollUsbCommands();
  void setPairingMode(bool enabled);
  bool pairingActive() const;

private:
  uint32_t lastSerialMs_ = 0;
  uint32_t lastIBusMs_ = 0;
  String usbCommandBuffer_;
  void sendIBusTelemetry(float voltage);
};
