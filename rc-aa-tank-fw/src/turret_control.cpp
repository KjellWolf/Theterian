#include "turret_control.h"
#include "config.h"
#include "runtime_parameters.h"

void TurretControl::begin() {
  pinMode(Config::TURRET_ENABLE_PIN, OUTPUT);
  digitalWrite(Config::TURRET_ENABLE_PIN,
               Config::TURRET_ENABLE_ACTIVE_LOW ? HIGH : LOW);
  engine.init();
  azimuth_ = engine.stepperConnectToPin(Config::AZ_STEP_PIN);
  elevation_ = engine.stepperConnectToPin(Config::EL_STEP_PIN);
  RuntimeParameters& params = RuntimeParameters::instance();
  if (azimuth_) {
    azimuth_->setDirectionPin(Config::AZ_DIR_PIN);
    azimuth_->setAcceleration(static_cast<int32_t>(params.azimuthAccel));
  }
  if (elevation_) {
    elevation_->setDirectionPin(Config::EL_DIR_PIN);
    elevation_->setAcceleration(static_cast<int32_t>(params.elevationAccel));
  }
}

void TurretControl::update(float azStick, float elStick, bool armed, bool failsafe, uint8_t powerStage) {
  bool shouldEnable = armed && !failsafe && powerStage < 2;
  if (shouldEnable != enabled_) {
    enabled_ = shouldEnable;
    digitalWrite(Config::TURRET_ENABLE_PIN,
                 Config::TURRET_ENABLE_ACTIVE_LOW
                   ? (enabled_ ? LOW : HIGH)
                   : (enabled_ ? HIGH : LOW));
  }

  if (!shouldEnable) {
    if (azimuth_) azimuth_->stopMove();
    if (elevation_) elevation_->stopMove();
    return;
  }

  RuntimeParameters& params = RuntimeParameters::instance();
  if (azimuth_) {
    float azSpeed = azStick * params.azimuthMaxSpeed;
    azimuth_->setSpeedInHz(static_cast<uint32_t>(abs(azSpeed)));
    if (azStick > 0.0f) azimuth_->runForward();
    else if (azStick < 0.0f) azimuth_->runBackward();
    else azimuth_->stopMove();
  }

  if (elevation_) {
    int32_t pos = elevation_->getCurrentPosition();
    float elSpeed = elStick * params.elevationMaxSpeed;
    bool aboveMax = pos >= params.elevationMax && elStick > 0.0f;
    bool belowMin = pos <= params.elevationMin && elStick < 0.0f;
    if (aboveMax || belowMin) {
      elevation_->stopMove();
    } else {
      elevation_->setSpeedInHz(uint32_t(abs(elSpeed)));
      if (elStick > 0.0f) elevation_->runForward();
      else if (elStick < 0.0f) elevation_->runBackward();
      else elevation_->stopMove();
    }
  }
}

int32_t TurretControl::azimuthPosition() const {
  return azimuth_ ? azimuth_->getCurrentPosition() : 0;
}

int32_t TurretControl::elevationPosition() const {
  return elevation_ ? elevation_->getCurrentPosition() : 0;
}

bool TurretControl::enabled() const { return enabled_; }
