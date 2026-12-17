#include "ibus_input.h"
#include "config.h"

void IBUSInput::begin() {
  ibus_.begin(Serial1, IBUSBM_NOTIMER,
              Config::IBUS_RX_PIN, Config::IBUS_TX_PIN);
  Serial1.setRxBufferSize(256);
  voltageSensorAddress_ = ibus_.addSensor(IBUSS_EXTV, 2);
  lastReceiveCount_ = ibus_.cnt_rec;
}

void IBUSInput::update() {
  ibus_.loop();

  if (ibus_.cnt_rec != lastReceiveCount_) {
    lastReceiveCount_ = ibus_.cnt_rec;
    lastValidMs_ = millis();
    for (uint8_t i = 0; i < 6; ++i) {
      channels_[i] = ibus_.readChannel(i);
    }
  }
}

void IBUSInput::setTelemetryVoltage(float volts) {
  if (voltageSensorAddress_ == 0) return;
  ibus_.setSensorMeasurement(voltageSensorAddress_,
                             static_cast<int32_t>(volts * 100.0f));
}

bool IBUSInput::valid() const {
  return lastValidMs_ != 0 && millis() - lastValidMs_ <= Config::IBUS_FAILSAFE_TIMEOUT_MS;
}

bool IBUSInput::armed() const {
  return valid() && channels_[Config::CH5_ARM] >= Config::SWITCH_THRESHOLD_HIGH_US;
}

uint8_t IBUSInput::mode() const {
  uint16_t raw = channels_[Config::CH6_MODE];
  if (raw < Config::SWITCH_THRESHOLD_LOW_US) return 0;
  if (raw > Config::SWITCH_THRESHOLD_HIGH_US) return 2;
  return 1;
}

float IBUSInput::stickFloat(uint16_t raw, uint16_t deadbandUs) {
  int32_t value = int32_t(raw) - Config::STICK_CENTER_US;
  if (abs(value) <= int32_t(deadbandUs)) return 0.0f;
  if (value > 0) value -= deadbandUs;
  else value += deadbandUs;
  int32_t limit = Config::STICK_MAX_US - Config::STICK_CENTER_US - deadbandUs;
  if (limit < 1) return 0.0f;
  float normalized = float(value) / float(limit);
  normalized = normalized > 1.0f ? 1.0f : normalized;
  normalized = normalized < -1.0f ? -1.0f : normalized;
  return normalized;
}

float IBUSInput::throttle() const { return stickFloat(channels_[Config::CH2_THROTTLE], Config::STICK_DEADBAND_US); }
float IBUSInput::steering() const { return stickFloat(channels_[Config::CH4_STEERING], Config::STICK_DEADBAND_US); }
float IBUSInput::azimuth() const { return stickFloat(channels_[Config::CH1_AZIMUTH], Config::TURRET_STICK_DEADBAND_US); }
float IBUSInput::elevation() const { return stickFloat(channels_[Config::CH3_ELEVATION], Config::TURRET_STICK_DEADBAND_US); }
uint16_t IBUSInput::channel(uint8_t index) const { return index < 6 ? channels_[index] : 0; }
