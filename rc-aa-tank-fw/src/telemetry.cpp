#include "telemetry.h"
#include "config.h"
#include "runtime_parameters.h"
#include "app_control.h"
#include <BLEDevice.h>
#include <BLEServer.h>

static BLECharacteristic* bleStatusCharacteristic = nullptr;
static BLECharacteristic* bleConfigCharacteristic = nullptr;
static BLECharacteristic* bleControlCharacteristic = nullptr;
static BLEAdvertising* bleAdvertising = nullptr;
static bool pairingActive_ = false;

class ConfigCallbacks : public BLECharacteristicCallbacks {
  void onWrite(BLECharacteristic* characteristic) override {
    std::string raw = characteristic->getValue();
    if (raw.empty()) return;
    String value = String(raw.c_str());
    if (RuntimeParameters::instance().applyJson(value)) {
      String response = RuntimeParameters::instance().toJson();
      characteristic->setValue(response.c_str());
    }
  }
};

class ControlCallbacks : public BLECharacteristicCallbacks {
  void onWrite(BLECharacteristic* characteristic) override {
    std::string raw = characteristic->getValue();
    if (raw.empty()) return;
    AppControl::instance().applyJson(String(raw.c_str()));
  }
};

void Telemetry::begin() {
  Serial.begin(115200);
  if (Config::BLE_TELEMETRY_ENABLED_FALLBACK) {
    BLEDevice::init("OPTO-GEPARD");
    BLEServer* server = BLEDevice::createServer();
    BLEService* service = server->createService("b0a10001-0000-1000-8000-00805f9b34fb");

    bleStatusCharacteristic = service->createCharacteristic(
      "b0a10002-0000-1000-8000-00805f9b34fb",
      BLECharacteristic::PROPERTY_READ | BLECharacteristic::PROPERTY_NOTIFY);
    bleConfigCharacteristic = service->createCharacteristic(
      "b0a10003-0000-1000-8000-00805f9b34fb",
      BLECharacteristic::PROPERTY_READ | BLECharacteristic::PROPERTY_WRITE);

    bleConfigCharacteristic->setCallbacks(new ConfigCallbacks());
    bleConfigCharacteristic->setValue(RuntimeParameters::instance().toJson().c_str());

    bleControlCharacteristic = service->createCharacteristic(
      "b0a10004-0000-1000-8000-00805f9b34fb",
      BLECharacteristic::PROPERTY_WRITE);
    bleControlCharacteristic->setCallbacks(new ControlCallbacks());

    service->start();
    bleAdvertising = BLEDevice::getAdvertising();
    bleAdvertising->addServiceUUID("b0a10001-0000-1000-8000-00805f9b34fb");
    bleAdvertising->setScanResponse(true);
    BLEDevice::startAdvertising();
  }
}

void Telemetry::sendIBusTelemetry(float voltage) { (void)voltage; }

void Telemetry::pollUsbCommands() {
  while (Serial.available()) {
    char c = static_cast<char>(Serial.read());
    if (c == '\n' || c == '\r') {
      String command = usbCommandBuffer_;
      usbCommandBuffer_.clear();
      command.trim();
      if (command.equalsIgnoreCase("GET_PARAMS")) {
        Serial.println(RuntimeParameters::instance().toJson());
      } else if (command.startsWith("SET_PARAMS ")) {
        String json = command.substring(11);
        Serial.println(RuntimeParameters::instance().applyJson(json)
                         ? "OK" : "ERR_INVALID_JSON");
      } else if (command.length()) {
        Serial.println("ERR_UNKNOWN_COMMAND");
      }
    } else if (usbCommandBuffer_.length() < 512) {
      usbCommandBuffer_ += c;
    }
  }
}

void Telemetry::update(float voltage, PowerStage stage, bool armed, SystemState state,
                      int16_t leftPwm, int16_t rightPwm,
                      int32_t azimuth, int32_t elevation) {
  uint32_t now = millis();
  pollUsbCommands();

  const char* stateName = state == SystemState::FAILSAFE ? "FAILSAFE"
                        : state == SystemState::DISARMED ? "DISARMED" : "ACTIVE";
  const char* ledName;
  if (pairingActive_) ledName = "CYAN_BLINK";
  else if (Config::BENCH_TEST_IGNORE_LOW_VBAT && state == SystemState::FAILSAFE) ledName = "RED_STATIC";
  else if (state == SystemState::FAILSAFE) ledName = "RED_BLINK";
  else if (stage == PowerStage::STAGE_3_CRITICAL_SHUTDOWN) ledName = "RED_BLINK";
  else if (stage == PowerStage::STAGE_2_TURRET_CUT) ledName = "ORANGE";
  else if (stage == PowerStage::STAGE_1_PERIPHERY_CUT) ledName = "YELLOW";
  else if (state == SystemState::DISARMED) ledName = "BLUE";
  else ledName = "GREEN";

  if (now - lastSerialMs_ >= Config::SERIAL_TELEMETRY_INTERVAL_MS) {
    lastSerialMs_ = now;
    Serial.printf("State=%s, Vbat=%.2f, PowerStage=%u, Armed=%u, LeftPWM=%d, RightPWM=%d, Azimuth=%ld, Elevation=%ld, LED=%s\n",
                  stateName, voltage, static_cast<unsigned>(stage), armed ? 1 : 0,
                  leftPwm, rightPwm, static_cast<long>(azimuth), static_cast<long>(elevation), ledName);
  }

  if (now - lastIBusMs_ >= Config::FLYSKY_TELEMETRY_INTERVAL_MS) {
    lastIBusMs_ = now;
    sendIBusTelemetry(voltage);
  }

  if (bleStatusCharacteristic && now - lastSerialMs_ < 100) {
    char status[220];
    snprintf(status, sizeof(status),
             "{\"vbat\":%.2f,\"stage\":%u,\"armed\":%u,\"left\":%d,\"right\":%d,\"az\":%ld,\"el\":%ld,\"pairing\":%u,\"led\":\"%s\"}",
             voltage, static_cast<unsigned>(stage), armed ? 1 : 0,
             leftPwm, rightPwm, static_cast<long>(azimuth), static_cast<long>(elevation), pairingActive_ ? 1U : 0U, ledName);
    bleStatusCharacteristic->setValue(status);
    bleStatusCharacteristic->notify();
  }
}

void Telemetry::setPairingMode(bool enabled) {
  if (!bleAdvertising) return;
  if (enabled == pairingActive_) return;
  pairingActive_ = enabled;
  if (enabled) {
    bleAdvertising->start();
  } else {
    bleAdvertising->stop();
  }
}

bool Telemetry::pairingActive() const { return pairingActive_; }
