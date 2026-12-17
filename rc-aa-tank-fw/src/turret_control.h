#pragma once
#include <FastAccelStepper.h>

class TurretControl {
public:
  void begin();
  void update(float azimuthStick, float elevationStick, bool armed, bool failsafe, uint8_t powerStage);
  int32_t azimuthPosition() const;
  int32_t elevationPosition() const;
  bool enabled() const;

private:
  FastAccelStepperEngine engine;
  FastAccelStepper* azimuth_ = nullptr;
  FastAccelStepper* elevation_ = nullptr;
  bool enabled_ = false;
};
