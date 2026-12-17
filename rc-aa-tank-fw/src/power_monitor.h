#pragma once
#include <Arduino.h>

enum class PowerStage : uint8_t {
  STAGE_0_NORMAL = 0,
  STAGE_1_PERIPHERY_CUT = 1,
  STAGE_2_TURRET_CUT = 2,
  STAGE_3_CRITICAL_SHUTDOWN = 3
};

class PowerMonitor {
public:
  void begin();
  void update();
  float voltage() const;
  PowerStage stage() const;

private:
  float filteredV_ = 24.0f;
  PowerStage stage_ = PowerStage::STAGE_0_NORMAL;
  uint32_t lastSampleMs_ = 0;
};
