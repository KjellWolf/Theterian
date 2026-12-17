#include "power_monitor.h"
#include "config.h"
#include "runtime_parameters.h"

void PowerMonitor::begin() {
  pinMode(Config::VBAT_ADC_PIN, INPUT);
  analogReadResolution(12);
  analogSetPinAttenuation(Config::VBAT_ADC_PIN, ADC_11db);
  lastSampleMs_ = millis();
}

void PowerMonitor::update() {
  uint32_t now = millis();
  if (now - lastSampleMs_ < Config::VBAT_SAMPLE_INTERVAL_MS) return;
  lastSampleMs_ = now;

  float adcVolts = float(analogReadMilliVolts(Config::VBAT_ADC_PIN)) / 1000.0f;
  float busVolts = adcVolts * Config::VBAT_DIVIDER_RATIO + Config::VBAT_CALIBRATION_OFFSET_V;
  RuntimeParameters& params = RuntimeParameters::instance();
  filteredV_ += params.filterAlpha * (busVolts - filteredV_);

  if (Config::BENCH_TEST_IGNORE_LOW_VBAT) {
    stage_ = PowerStage::STAGE_0_NORMAL;
    return;
  }

  float h = params.hysteresis;
  switch (stage_) {
    case PowerStage::STAGE_0_NORMAL:
      if (filteredV_ < params.stage1Voltage) stage_ = PowerStage::STAGE_1_PERIPHERY_CUT;
      break;
    case PowerStage::STAGE_1_PERIPHERY_CUT:
      if (filteredV_ < params.stage2Voltage) stage_ = PowerStage::STAGE_2_TURRET_CUT;
      else if (filteredV_ >= params.stage1Voltage + h) stage_ = PowerStage::STAGE_0_NORMAL;
      break;
    case PowerStage::STAGE_2_TURRET_CUT:
      if (filteredV_ < params.stage3Voltage) stage_ = PowerStage::STAGE_3_CRITICAL_SHUTDOWN;
      else if (filteredV_ >= params.stage2Voltage + h) stage_ = PowerStage::STAGE_1_PERIPHERY_CUT;
      break;
    case PowerStage::STAGE_3_CRITICAL_SHUTDOWN:
      if (filteredV_ >= params.stage2Voltage + h) stage_ = PowerStage::STAGE_2_TURRET_CUT;
      break;
  }
}

float PowerMonitor::voltage() const { return filteredV_; }
PowerStage PowerMonitor::stage() const { return stage_; }
