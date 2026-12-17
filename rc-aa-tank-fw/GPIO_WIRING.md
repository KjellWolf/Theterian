# OPTO-GEPARD GPIO Wiring Diagram

> **Safety:** All ESP32-S3 GPIO logic levels are **3.3 V maximum**. Never connect 5 V or 24 V directly to a GPIO pin. Share ground between every subsystem.

```mermaid
flowchart LR
    BAT["24 V Battery / PSU"]
    DC["5 V DC-DC Converter"]
    ESP["ESP32-S3-DevKitC-1"]
    GND["Common GND"]

    RX["FlySky FS-iA6B"]
    LEFT["Left BTS7960"]
    RIGHT["Right BTS7960"]
    AZ["Azimuth Step/Dir"]
    EL["Elevation Step/Dir"]
    BUZ["Buzzer"]
    BTN["Pairing Button"]
    LED["Onboard RGB LED"]

    BAT --> GND
    DC --> GND
    ESP --> GND

    BAT -->|24 V| LEFT
    BAT -->|24 V| RIGHT
    DC -->|5 V| RX
    DC -->|5 V| AZ
    DC -->|5 V| EL
    DC -->|5 V| BUZ
    DC -->|5 V| ESP

    RX -->|i-BUS RX / GPIO 18| ESP
    ESP -->|i-BUS TX / GPIO 17 optional| RX

    ESP -->|GPIO 4 RPWM| LEFT
    ESP -->|GPIO 5 LPWM| LEFT
    ESP -->|GPIO 6 R_EN + L_EN| LEFT

    ESP -->|GPIO 7 RPWM| RIGHT
    ESP -->|GPIO 15 LPWM| RIGHT
    ESP -->|GPIO 16 R_EN + L_EN| RIGHT

    ESP -->|GPIO 9 STEP| AZ
    ESP -->|GPIO 10 DIR| AZ
    ESP -->|GPIO 11 STEP| EL
    ESP -->|GPIO 12 DIR| EL
    ESP -->|GPIO 13 ENABLE active LOW| AZ
    ESP -->|GPIO 13 ENABLE active LOW| EL

    ESP -->|GPIO 21| BUZ
    BTN -->|GPIO 14| ESP
    BTN --> GND
    ESP -->|GPIO 48| LED

    BAT -->|100 kΩ| ADC["GPIO 1 ADC node"]
    ADC -->|10 kΩ| GND

    classDef esp fill:#1f77b4,color:#fff,stroke:#0b3c66,stroke-width:3px
    classDef power fill:#d62728,color:#fff,stroke:#7f0000
    classDef rc fill:#ffb000,color:#000,stroke:#805800
    classDef drive fill:#2ca02c,color:#fff,stroke:#145214
    classDef turret fill:#9467bd,color:#fff,stroke:#56306e
    classDef status fill:#17becf,color:#000,stroke:#11646c

    class ESP esp
    class BAT,DC,GND,ADC power
    class RX rc
    class LEFT,RIGHT drive
    class AZ,EL turret
    class BUZ,BTN,LED status
```

## GPIO Map

| GPIO | Signal | Connect to | Wire color suggestion |
|---:|---|---|---|
| 1 | Battery voltage ADC | 100 kΩ / 10 kΩ divider node | **Red + black** divider circuit |
| 4 | Left RPWM | BTS7960 left forward input | **Green** |
| 5 | Left LPWM | BTS7960 left reverse input | **Green** |
| 6 | Left enable | Left R_EN and L_EN | **Green** |
| 7 | Right RPWM | BTS7960 right forward input | **Green** |
| 15 | Right LPWM | BTS7960 right reverse input | **Green** |
| 16 | Right enable | Right R_EN and L_EN | **Green** |
| 9 | Azimuth STEP | Azimuth step/dir driver | **Purple** |
| 10 | Azimuth DIR | Azimuth step/dir driver | **Purple** |
| 11 | Elevation STEP | Elevation step/dir driver | **Purple** |
| 12 | Elevation DIR | Elevation step/dir driver | **Purple** |
| 13 | Shared turret ENABLE | Both step/dir drivers; active LOW | **Purple** |
| 14 | Pairing button | Button to GPIO and GND | **Cyan** |
| 17 | i-BUS TX | FlySky receiver i-BUS; optional | **Yellow** |
| 18 | i-BUS RX | FlySky receiver i-BUS | **Yellow** |
| 21 | Buzzer | Buzzer signal input | **Cyan** |
| 48 | Onboard RGB LED | WS2812 LED, onboard | **Cyan** |

## Battery Voltage Divider

```text
24 V + ── 100 kΩ ──┬── GPIO 1
                   10 kΩ
                   └── GND
```

At 24.0 V, GPIO 1 should measure approximately **2.18 V**. The firmware uses a divider ratio of **11.0**. Measure GPIO 1 with a multimeter before connecting anything else.

## BTS7960 Connections

```text
GPIO 4  -> Left BTS7960 RPWM
GPIO 5  -> Left BTS7960 LPWM
GPIO 6  -> Left BTS7960 R_EN + L_EN

GPIO 7  -> Right BTS7960 RPWM
GPIO 15 -> Right BTS7960 LPWM
GPIO 16 -> Right BTS7960 R_EN + L_EN
```

Never connect RPWM and LPWM simultaneously. The firmware disables each bridge in failsafe and critical shutdown.

## Turret Connections

```text
GPIO 9  -> Azimuth STEP
GPIO 10 -> Azimuth DIR
GPIO 11 -> Elevation STEP
GPIO 12 -> Elevation DIR
GPIO 13 -> Both step/dir ENABLE inputs
```

The firmware expects turret enable to be **active LOW**. Confirm this against the driver datasheet or jumper settings.

## Pairing Button

```text
GPIO 14 ── pairing button ── GND
```

GPIO 14 uses `INPUT_PULLUP`. Pressed means LOW; released means HIGH.

## Ground and Power Checklist

- Join the battery ground, 5 V converter ground, ESP32 ground, receiver ground, BTS7960 grounds, and stepper-driver grounds.
- Keep 24 V motor wiring separated from i-BUS and GPIO wiring.
- Do not connect 24 V battery positive to GPIO 1; the divider is required.
- GPIO 17 and 18 are UART/i-BUS pins.
- Avoid GPIO 0, 3, 45, and 46; they are strapping pins.
