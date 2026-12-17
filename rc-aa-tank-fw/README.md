# OPTO-GEPARD Firmware

PlatformIO firmware for the ESP32-S3-DevKitC-1 N16R8 core of the OPTO-GEPARD tracked turret platform.

## Build

```sh
pio run
pio run -t upload
pio device monitor -b 115200
```

Before motor testing:
1. Keep all BTS7960 enable pins low.
2. Set `MAX_DRIVE_PWM` to 120 or lower.
3. Verify i-BUS channels and CH5 arm switch over USB telemetry.
4. Apply 24 V only after wiring and common grounds are verified.
5. i-BUS telemetry TX/RX is half-duplex and may require a tri-state level/diode interface.

Set `BENCH_TEST_IGNORE_LOW_VBAT` to `true` only for intentional USB bench tests. Restore it to `false` before connecting the vehicle to the 24 V bus.

## FlySky i-BUS Rücktelemetrie

Das FS-iA6B hat einen i-BUS-Datenanschluss für Servo-/Sensordaten. Der ESP32 erhält Kanaldaten über GPIO 18 und antwortet über die gemeinsame halbduplex Datenleitung auf GPIO 17.

Für eine Sensorantwort wird die TX-Seite mit einer 1N4148-Diode angeschlossen:

- GPIO 17 → Diode-Anode
- Diode-Kathode (Markierungsring) → gemeinsame i-BUS-Datenleitung
- GPIO 18 → gemeinsame i-BUS-Datenleitung
- 1,2 kΩ Pullwiderstand empfohlen, wenn kein zweiter Sensor angeschlossen ist
- Gemeinsame Masse

Die Firmware registriert eine externe Spannung vom Typ `IBUSS_EXTV`. Der Wert wird in 0,01-V-Einheiten übertragen, also 2416 für 24,16 V.

Nach dem Einschalten sollte die FS-i6X über den Empfänger einen externen Spannungssensor erkennen. Wenn kein Sensor angezeigt wird: RX/TX-Wiring, gemeinsame Masse und das Signal "IBUS/Sensor" des Empfängers prüfen.

## BLE- und USB-Parametrierung

Der ESP32 bietet zusätzlich zum USB-Status eine Bluetooth-GATT-Schnittstelle:

- Service: `b0a10001-0000-1000-8000-00805f9b34fb`
- Status, Notify/Read: `b0a10002-0000-1000-8000-00805f9b34fb`
- Parameter, Read/Write: `b0a10003-0000-1000-8000-00805f9b34fb`

Das Parametermerkmal enthält beziehungsweise akzeptiert JSON. Unterstützte Felder:

- `maxDrivePwm`, `limpScale`
- `driveAccel`, `driveDecel`, `steeringWeight`
- `azimuthMaxSpeed`, `azimuthAccel`
- `elevationMaxSpeed`, `elevationAccel`, `elevationMin`, `elevationMax`
- `stage1Voltage`, `stage2Voltage`, `stage3Voltage`
- `hysteresis`, `filterAlpha`
- Optional `save`: `true` zum dauerhaften Speichern im ESP32-NVS

Beispiel:

```json
{"maxDrivePwm":100,"limpScale":0.55,"save":true}
```

Die Werte werden beim Empfang geprüft und auf sichere Bereiche begrenzt. Wenn die Spannungsstufen ungültig sind oder Elevationsgrenzen falsch gesetzt werden, stellt die Firmware die Werkseinstellungen für diese Gruppe wieder her.

Per USB werden Parameter zusätzlich mit diesen Befehlen geändert:

```text
GET_PARAMS
SET_PARAMS {"maxDrivePwm":100,"save":true}
```

Die Android-App kann sich zum Statusmerkmal verbinden und es abonnieren. Das Parametermerkmal wird einmalig gelesen, nach einer Änderung geschrieben und erneut gelesen. Kritische Änderungen sollten nur erlaubt sein, wenn die Anlage entwaffnet ist.

## BLE Pairing-Taster und Companion-Apps

Der Pairing-Taster liegt auf **GPIO 14** und wird gegen GND geschaltet:

- GPIO 14: Tastkontakt
- GND: zweiter Tastkontakt
- Intern pull-up aktiviert
- Betätigung öffnet ein BLE-Pairing-Fenster von 120 Sekunden
- Während des Pairing-Fensters blinkt die RGB-LED zyklisch cyan
- Nach Ablauf des Fensters stoppt BLE-Advertising automatisch

Vor dem Android- oder Linux-Scan wird der Taster kurz gedrückt. Der ESP32 sendet außerhalb dieses Fensters kein BLE-Advertising-Signal.

### Linux

Die CLI benötigt Python 3.10+:

```sh
cd apps/opto_gepard_linux
python3 -m venv .venv
. .venv/bin/activate
pip install -e .
opto-gepard scan --timeout 8
opto-gepard status --duration 10
opto-gepard params
opto-gepard params --json '{"maxDrivePwm":100}'
opto-gepard params --save
```

Für BlueZ/Linux-Pairing kann zusätzlich `bluetoothctl` verwendet werden. Die App sollte den ESP32 während des zwei Minuten langen Pairing-Fensters scannen.

### Android

Das Flutter-Projekt liegt unter `apps/opto_gepard_android/`. Nach Installation der Flutter-SDK:

```sh
cd apps/opto_gepard_android
flutter pub get
flutter run
```

Die App benötigt Bluetooth-Scan- und Verbindungsberechtigungen. Nach einem Pairing-Taster-Druck findet sie den ESP32 unter dem Namen `OPTO-GEPARD`, zeigt Live-Statusdaten und erlaubt begrenzte Parameteränderungen.

### Grafische Linux-Bench-GUI

Mit Python und Tkinter starten:

```sh
cd apps/opto_gepard_linux
.venv/bin/python -m opto_gepard.main gui
```

Oder direkt:

```sh
.venv/bin/python opto_gepard/main.py gui
```

Die GUI bietet Live-Batteriestatus, Power-Stufe, Armed/Pairing-Zustand, Track-PWM, Turretpositionen, Parameterfelder sowie ein Status-/Fehlerlog.
