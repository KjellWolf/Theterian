#include "drive_control.h"
#include "config.h"
#include "runtime_parameters.h"

void DriveControl::begin() {
  ledcSetup(0, 20000, 8);
  ledcSetup(1, 20000, 8);
  ledcSetup(2, 20000, 8);
  ledcSetup(3, 20000, 8);
  ledcAttachPin(Config::LEFT_RPWM_PIN, 0);
  ledcAttachPin(Config::LEFT_LPWM_PIN, 1);
  ledcAttachPin(Config::RIGHT_RPWM_PIN, 2);
  ledcAttachPin(Config::RIGHT_LPWM_PIN, 3);
  pinMode(Config::LEFT_EN_PIN, OUTPUT);
  pinMode(Config::RIGHT_EN_PIN, OUTPUT);
  digitalWrite(Config::LEFT_EN_PIN, LOW);
  digitalWrite(Config::RIGHT_EN_PIN, LOW);
  ledcWrite(Config::LEFT_RPWM_PIN, 0);
  ledcWrite(Config::LEFT_LPWM_PIN, 0);
  ledcWrite(Config::RIGHT_RPWM_PIN, 0);
  ledcWrite(Config::RIGHT_LPWM_PIN, 0);
  lastUpdateMs_ = millis();
}

void DriveControl::setBridge(uint8_t rpwmPin, uint8_t lpwmPin, uint8_t enablePin, int16_t pwm) {
  bool enable = pwm != 0;
  digitalWrite(enablePin, enable ? HIGH : LOW);
  if (pwm >= 0) {
    ledcWrite(rpwmPin, enable ? pwm : 0);
    ledcWrite(lpwmPin, 0);
  } else {
    ledcWrite(rpwmPin, 0);
    ledcWrite(lpwmPin, enable ? -pwm : 0);
  }
}

void DriveControl::update(float throttle, float steering, bool armed, bool failsafe, PowerStage stage) {
  uint32_t now = millis();
  float dt = float(now - lastUpdateMs_) / 1000.0f;
  if (dt <= 0.0f) dt = 0.001f;
  if (dt > 0.25f) dt = 0.25f;
  lastUpdateMs_ = now;

  RuntimeParameters& params = RuntimeParameters::instance();
  float leftTarget = 0.0f;
  float rightTarget = 0.0f;
  if (armed && !failsafe && stage != PowerStage::STAGE_3_CRITICAL_SHUTDOWN) {
    float steer = steering * params.steeringWeight;
    leftTarget = throttle + steer;
    rightTarget = throttle - steer;
    if (leftTarget > 1.0f) leftTarget = 1.0f;
    if (leftTarget < -1.0f) leftTarget = -1.0f;
    if (rightTarget > 1.0f) rightTarget = 1.0f;
    if (rightTarget < -1.0f) rightTarget = -1.0f;
    if (stage == PowerStage::STAGE_2_TURRET_CUT) {
      leftTarget *= params.limpScale;
      rightTarget *= params.limpScale;
    }
  }

  float leftTargetPwm = leftTarget * params.maxDrivePwm;
  float rightTargetPwm = rightTarget * params.maxDrivePwm;
  auto ramp = [&](float current, float target) {
    float delta = target - current;
    float limit = (delta > 0.0f ? params.driveAccel : params.driveDecel) * dt;
    if (delta > limit) delta = limit;
    if (delta < -limit) delta = -limit;
    return current + delta;
  };
  leftCommand_ = ramp(leftCommand_, leftTargetPwm);
  rightCommand_ = ramp(rightCommand_, rightTargetPwm);
  leftPwm_ = int16_t(leftCommand_);
  rightPwm_ = int16_t(rightCommand_);

  setBridge(Config::LEFT_RPWM_PIN, Config::LEFT_LPWM_PIN, Config::LEFT_EN_PIN, leftPwm_);
  setBridge(Config::RIGHT_RPWM_PIN, Config::RIGHT_LPWM_PIN, Config::RIGHT_EN_PIN, rightPwm_);
}

int16_t DriveControl::leftPwm() const { return leftPwm_; }
int16_t DriveControl::rightPwm() const { return rightPwm_; }
