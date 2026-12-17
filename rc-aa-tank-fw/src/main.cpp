#include <Arduino.h>
#include <FastLED.h>
#include "config.h"
#include "ibus_input.h"
#include "power_monitor.h"
#include "drive_control.h"
#include "turret_control.h"
#include "telemetry.h"
#include "runtime_parameters.h"
#include "app_control.h"

IBUSInput ibus;
PowerMonitor power;
DriveControl drive;
TurretControl turret;
Telemetry telemetry;
CRGB statusLed;
uint32_t buzzerUntilMs = 0;
uint32_t pairingUntilMs = 0;
uint32_t pairingDebounceMs = 0;
bool pairingButtonPrevious = true;

static SystemState getSystemState(bool failsafe, bool armed) {
  if (failsafe) return SystemState::FAILSAFE;
  if (!armed) return SystemState::DISARMED;
  return SystemState::ACTIVE;
}

static void updateStatus(SystemState state, PowerStage stage, bool pairing) {
  uint32_t now = millis();
  CRGB color = CRGB::Green;
  if (state == SystemState::FAILSAFE) color = CRGB::Red;
  else if (state == SystemState::DISARMED) color = CRGB::Blue;
  else if (stage == PowerStage::STAGE_1_PERIPHERY_CUT) color = CRGB::Yellow;
  else if (stage == PowerStage::STAGE_2_TURRET_CUT) color = CRGB::Orange;
  else if (stage == PowerStage::STAGE_3_CRITICAL_SHUTDOWN) color = CRGB::Red;

  if (pairing) {
    statusLed = ((now / 350) & 1) ? CRGB::Cyan : CRGB::Black;
  } else if (Config::BENCH_TEST_IGNORE_LOW_VBAT && state == SystemState::FAILSAFE) {
    statusLed = CRGB::Red;
  } else if (state == SystemState::FAILSAFE || stage == PowerStage::STAGE_3_CRITICAL_SHUTDOWN) {
    statusLed = ((now / 250) & 1) ? color : CRGB::Black;
  } else {
    statusLed = color;
  }
  FastLED.show();

  if (state == SystemState::FAILSAFE) {
    if (now < buzzerUntilMs) digitalWrite(Config::BUZZER_PIN, HIGH);
    else if ((now / 500) & 1) {
      digitalWrite(Config::BUZZER_PIN, HIGH);
      buzzerUntilMs = now + 80;
    } else {
      digitalWrite(Config::BUZZER_PIN, LOW);
    }
  } else if (stage == PowerStage::STAGE_3_CRITICAL_SHUTDOWN) {
    digitalWrite(Config::BUZZER_PIN, ((now / 1000) & 1) ? HIGH : LOW);
  } else {
    digitalWrite(Config::BUZZER_PIN, LOW);
  }
}

void setup() {
  pinMode(Config::BUZZER_PIN, OUTPUT);
  digitalWrite(Config::BUZZER_PIN, LOW);
  FastLED.addLeds<WS2812, Config::STATUS_LED_PIN, GRB>(&statusLed, 1);
  FastLED.setBrightness(Config::STATUS_LED_BRIGHTNESS);
  statusLed = CRGB::Blue;
  FastLED.show();

  RuntimeParameters::instance().begin();
  ibus.begin();
  power.begin();
  drive.begin();
  turret.begin();
  telemetry.begin();
  AppControl::instance().begin();

  pinMode(Config::PAIRING_BUTTON_PIN, INPUT_PULLUP);
}

void loop() {
  ibus.update();
  power.update();
  ibus.setTelemetryVoltage(power.voltage());

  AppControl::instance().update();
  bool appArmed = AppControl::instance().armed();
  bool failsafe = !ibus.valid() && !appArmed;
  bool armed = appArmed ? true : ibus.armed();
  PowerStage stage = power.stage();
  SystemState state = getSystemState(failsafe, armed);

  float throttle = appArmed ? AppControl::instance().throttle() : ibus.throttle();
  float steering = appArmed ? AppControl::instance().steering() : ibus.steering();
  float azimuth = appArmed ? AppControl::instance().azimuth() : ibus.azimuth();
  float elevation = appArmed ? AppControl::instance().elevation() : ibus.elevation();

  drive.update(throttle, steering, armed, failsafe, stage);
  turret.update(azimuth, elevation, armed, failsafe,
                static_cast<uint8_t>(stage));

  uint32_t now = millis();
  bool pairingPressed = digitalRead(Config::PAIRING_BUTTON_PIN) == LOW;
  if (pairingPressed != pairingButtonPrevious) {
    pairingDebounceMs = now;
    pairingButtonPrevious = pairingPressed;
  }
  if (pairingPressed && pairingDebounceMs != 0 &&
      now - pairingDebounceMs >= Config::PAIRING_DEBOUNCE_MS) {
    pairingUntilMs = now + Config::PAIRING_WINDOW_MS;
    pairingDebounceMs = 0;
  }
  if (pairingUntilMs != 0 && now >= pairingUntilMs) pairingUntilMs = 0;
  telemetry.setPairingMode(pairingUntilMs != 0);

  updateStatus(state, stage, pairingUntilMs != 0);
  telemetry.update(power.voltage(), stage, armed, state,
                   drive.leftPwm(), drive.rightPwm(),
                   turret.azimuthPosition(), turret.elevationPosition());
  yield();
}
