#pragma once
#include <Arduino.h>

namespace Config {
inline constexpr uint8_t IBUS_RX_PIN = 18;
inline constexpr uint8_t IBUS_TX_PIN = 17;
inline constexpr uint32_t IBUS_BAUD_RATE = 115200;
inline constexpr uint16_t IBUS_FAILSAFE_TIMEOUT_MS = 150;

inline constexpr int16_t STICK_MIN_US = 1000;
inline constexpr int16_t STICK_CENTER_US = 1500;
inline constexpr int16_t STICK_MAX_US = 2000;
inline constexpr int16_t STICK_DEADBAND_US = 25;
inline constexpr int16_t SWITCH_THRESHOLD_LOW_US = 1250;
inline constexpr int16_t SWITCH_THRESHOLD_HIGH_US = 1750;

inline constexpr uint8_t LEFT_RPWM_PIN = 4;
inline constexpr uint8_t LEFT_LPWM_PIN = 5;
inline constexpr uint8_t LEFT_EN_PIN = 6;
inline constexpr uint8_t RIGHT_RPWM_PIN = 7;
inline constexpr uint8_t RIGHT_LPWM_PIN = 15;
inline constexpr uint8_t RIGHT_EN_PIN = 16;
inline constexpr uint8_t MAX_DRIVE_PWM = 120;
inline constexpr float LIMP_HOME_PWM_SCALE = 0.60f;
inline constexpr float DRIVE_ACCEL_PWM_PER_SEC = 400.0f;
inline constexpr float DRIVE_DECEL_PWM_PER_SEC = 700.0f;
inline constexpr float STEERING_MIX_WEIGHT = 1.0f;

inline constexpr uint8_t AZ_STEP_PIN = 9;
inline constexpr uint8_t AZ_DIR_PIN = 10;
inline constexpr uint8_t EL_STEP_PIN = 11;
inline constexpr uint8_t EL_DIR_PIN = 12;
inline constexpr uint8_t TURRET_ENABLE_PIN = 13;
inline constexpr bool TURRET_ENABLE_ACTIVE_LOW = true;
inline constexpr float AZIMUTH_MAX_SPEED_SPS = 800.0f;
inline constexpr float AZIMUTH_ACCEL_SPS2 = 1600.0f;
inline constexpr float ELEV_MAX_SPEED_SPS = 500.0f;
inline constexpr float ELEV_ACCEL_SPS2 = 1000.0f;
inline constexpr int16_t TURRET_STICK_DEADBAND_US = 30;
inline constexpr int32_t ELEV_SOFT_LIMIT_MIN_STEPS = -2000;
inline constexpr int32_t ELEV_SOFT_LIMIT_MAX_STEPS = 2000;

inline constexpr uint8_t VBAT_ADC_PIN = 1;
inline constexpr float VBAT_DIVIDER_RATIO = 11.0f;
inline constexpr float VBAT_CALIBRATION_OFFSET_V = 0.0f;
inline constexpr uint16_t VBAT_SAMPLE_INTERVAL_MS = 20;
inline constexpr float VBAT_FILTER_ALPHA = 0.15f;
inline constexpr float VBAT_HYSTERESIS_V = 0.40f;
inline constexpr float VBAT_STAGE0_NORMAL_V = 23.2f;
inline constexpr float VBAT_STAGE1_PERIPHERY_CUT_V = 23.2f;
inline constexpr float VBAT_STAGE2_TURRET_CUT_V = 22.4f;
inline constexpr float VBAT_STAGE3_CRITICAL_SHUT_V = 21.6f;
inline constexpr bool BENCH_TEST_IGNORE_LOW_VBAT = true;

inline constexpr uint16_t SERIAL_TELEMETRY_INTERVAL_MS = 250;
inline constexpr uint16_t FLYSKY_TELEMETRY_INTERVAL_MS = 200;
inline constexpr bool BLE_TELEMETRY_ENABLED_FALLBACK = true;
inline constexpr uint8_t STATUS_LED_PIN = 48;
inline constexpr uint8_t BUZZER_PIN = 21;

inline constexpr uint8_t CH1_AZIMUTH = 0;
inline constexpr uint8_t CH2_THROTTLE = 1;
inline constexpr uint8_t CH3_ELEVATION = 2;
inline constexpr uint8_t CH4_STEERING = 3;
inline constexpr uint8_t CH5_ARM = 4;
inline constexpr uint8_t CH6_MODE = 5;

inline constexpr uint8_t PAIRING_BUTTON_PIN = 14;
inline constexpr uint32_t PAIRING_DEBOUNCE_MS = 40;
inline constexpr uint32_t PAIRING_WINDOW_MS = 120000;

inline constexpr uint8_t STATUS_LED_BRIGHTNESS = 32;
}
