import asyncio
import json
import os
import threading
from datetime import datetime
from pathlib import Path
import tkinter as tk
from tkinter import ttk

from bleak import BleakClient, BleakScanner

from .sprocket_designer_ui import SprocketDesignerWindow
from .sprocket_workspace import SprocketWorkspace
from .theme import COLORS, apply_dark_theme

SERVICE_UUID = "b0a10001-0000-1000-8000-00805f9b34fb"
STATUS_UUID = "b0a10002-0000-1000-8000-00805f9b34fb"
PARAM_UUID = "b0a10003-0000-1000-8000-00805f9b34fb"
CONTROL_UUID = "b0a10004-0000-1000-8000-00805f9b34fb"


class OptoGepardGui:
    def __init__(self, address=None, timeout=5.0):
        self.address = address
        self.timeout = timeout
        self.loop = None
        self.thread = None
        self.client = None
        self.running = False
        self.param_fields = {}
        self.control_sliders = {}
        self.control_status = None
        self.control_values = {
            "throttle": 0.0,
            "steering": 0.0,
            "azimuth": 0.0,
            "elevation": 0.0,
        }
        self.app_armed = False
        xdg_config = os.environ.get("XDG_CONFIG_HOME")
        config_root = Path(xdg_config) if xdg_config else Path.home() / ".config"
        self.wiring_state_path = config_root / "opto-gepard" / "wiring-checklist.json"
        self.wiring_state = self.load_wiring_state()

        self.root = tk.Tk()
        self.root.title("OPTO-GEPARD – Bench Console")
        self.root.geometry("1280x820")
        self.root.minsize(1100, 700)

        style = ttk.Style(self.root)
        style.theme_use("clam")
        style.configure("Title.TLabel", font=("Sans", 18, "bold"))
        style.configure("Card.TLabelframe", padding=12)
        style.configure("Value.TLabel", font=("Monospace", 14, "bold"))
        apply_dark_theme(self.root)

        top = ttk.Frame(self.root, padding=12)
        top.pack(fill="x")
        ttk.Label(top, text="OPTO-GEPARD", style="Title.TLabel").pack(side="left")
        self.connection_label = ttk.Label(top, text="Getrennt", foreground="#b42318")
        self.connection_label.pack(side="right", padx=8)
        ttk.Button(top, text="Verbinden", command=self.connect).pack(side="right")
        ttk.Button(top, text="App-Steuerung", command=self.open_control_window).pack(side="right", padx=(0, 8))
        ttk.Button(top, text="GPIO-Schaltbild", command=self.open_wiring_diagram).pack(side="right", padx=(0, 8))
        ttk.Button(top, text="Sprocket Designer", command=self.open_sprocket_designer).pack(side="right", padx=(0, 8))
        ttk.Button(top, text="Sprocket-/Ketten-Wizard", command=self.open_sprocket_wizard).pack(side="right", padx=(0, 8))

        body = ttk.PanedWindow(self.root, orient="horizontal")
        body.pack(fill="both", expand=True, padx=12, pady=(0, 12))

        left = ttk.Frame(body)
        right = ttk.Frame(body)
        body.add(left, weight=3)
        body.add(right, weight=2)

        status_card = ttk.Labelframe(left, text="Live Status", style="Card.TLabelframe")
        status_card.pack(fill="x")

        self.status_labels = {}
        labels = (
            ("vbat", "Batterie"), ("stage", "Power-Stufe"),
            ("armed", "Armed"), ("pairing", "BLE Pairing"),
            ("led", "Status LED"),
            ("left", "Left PWM"), ("right", "Right PWM"),
            ("az", "Azimuth"), ("el", "Elevation"),
        )
        grid = ttk.Frame(status_card)
        grid.pack(fill="x")
        for index, (key, title) in enumerate(labels):
            card = ttk.Labelframe(grid, text=title)
            card.grid(row=index // 4, column=index % 4, sticky="nsew", padx=5, pady=5)
            value = ttk.Label(card, text="—", style="Value.TLabel")
            value.pack(padx=8, pady=8)
            self.status_labels[key] = value
        for column in range(4):
            grid.columnconfigure(column, weight=1)

        log_card = ttk.Labelframe(left, text="Live-Log", style="Card.TLabelframe")
        log_card.pack(fill="both", expand=True, pady=(10, 0))
        self.log = tk.Text(log_card, height=12, wrap="word")
        self.log.pack(fill="both", expand=True)

        param_card = ttk.Labelframe(right, text="Parameter", style="Card.TLabelframe")
        param_card.pack(fill="both", expand=True)
        param_scroll = ttk.Frame(param_card)
        param_scroll.pack(fill="both", expand=True)
        canvas = tk.Canvas(param_scroll, highlightthickness=0)
        canvas.configure(bg=COLORS["canvas"])
        scrollbar = ttk.Scrollbar(param_scroll, orient="vertical", command=canvas.yview)
        self.param_frame = ttk.Frame(canvas)
        self.param_frame.bind("<Configure>", lambda _event: canvas.configure(scrollregion=canvas.bbox("all")))
        canvas.create_window((0, 0), window=self.param_frame, anchor="nw")
        canvas.configure(yscrollcommand=scrollbar.set)
        canvas.pack(side="left", fill="both", expand=True)
        scrollbar.pack(side="right", fill="y")

        buttons = ttk.Frame(param_card)
        buttons.pack(fill="x", pady=(8, 0))
        ttk.Button(buttons, text="Neu lesen", command=self.read_params).pack(side="left", padx=(0, 5))
        ttk.Button(buttons, text="Anwenden", command=self.apply_params).pack(side="left", padx=5)
        ttk.Button(buttons, text="Speichern", command=lambda: self.apply_params(save=True)).pack(side="left", padx=5)

        self.root.protocol("WM_DELETE_WINDOW", self.close)

    def open_sprocket_designer(self):
        self.open_sprocket_workspace()

    def open_sprocket_workspace(self):
        workspace = getattr(self, "sprocket_wizard", None)
        if isinstance(workspace, SprocketWorkspace) and workspace.window.winfo_exists():
            workspace.window.lift()
            workspace.notebook.select(workspace.expert_tab)
            return
        self.sprocket_wizard = SprocketWorkspace(self.root)

    def open_sprocket_designer_legacy(self):
        designer = getattr(self, "sprocket_designer", None)
        if designer is not None and designer.window.winfo_exists():
            designer.window.lift()
            designer.window.focus_force()
            return
        self.sprocket_designer = SprocketDesignerWindow(self.root)

    def open_sprocket_wizard(self):
        wizard = getattr(self, "sprocket_wizard", None)
        if wizard is not None and wizard.window.winfo_exists():
            wizard.window.lift()
            wizard.window.focus_force()
            return
        self.sprocket_wizard = SprocketWorkspace(self.root)

    def open_sprocket_designer_with_inputs(self, inputs):
        designer = getattr(self, "sprocket_designer", None)
        if designer is not None and designer.window.winfo_exists():
            designer.window.destroy()
        self.sprocket_designer = SprocketDesignerWindow(self.root, initial_inputs=inputs)

    def open_wiring_diagram(self):
        window = tk.Toplevel(self.root)
        window.title("OPTO-GEPARD – Simple Wiring Guide")
        window.geometry("900x720")
        window.minsize(760, 560)

        header = ttk.Frame(window, padding=(20, 16))
        header.pack(fill="x")
        ttk.Label(header, text="How to connect OPTO-GEPARD",
                  style="Title.TLabel").pack(anchor="w")
        warning = tk.Label(header,
                           text="SAFETY: ESP32 GPIO pins accept 3.3 V only. Never connect 5 V or 24 V directly to a GPIO.",
                           bg="#b42318", fg="white", font=("Sans", 11, "bold"),
                           padx=12, pady=10, justify="left")
        warning.pack(fill="x", pady=(12, 0))

        notebook = ttk.Notebook(window)
        notebook.pack(fill="both", expand=True, padx=20, pady=(0, 20))

        def scrollable_tab(title):
            outer = ttk.Frame(notebook, padding=12)
            notebook.add(outer, text=title)
            canvas = tk.Canvas(outer, highlightthickness=0)
            canvas.configure(bg=COLORS["canvas"])
            scrollbar = ttk.Scrollbar(outer, orient="vertical", command=canvas.yview)
            inner = ttk.Frame(canvas)
            inner.bind("<Configure>", lambda _event: canvas.configure(scrollregion=canvas.bbox("all")))
            canvas.create_window((0, 0), window=inner, anchor="nw", width=780)
            canvas.configure(yscrollcommand=scrollbar.set)
            canvas.pack(side="left", fill="both", expand=True)
            scrollbar.pack(side="right", fill="y")
            return inner

        def intro(parent, text):
            tk.Label(parent, text=text, font=("Sans", 12), wraplength=740, justify="left", bg=COLORS["bg"]).pack(anchor="w", pady=(0, 14))
            # Dark theme overrides the former light intro card.

        def connection(parent, number, source, destination, color="green", note=""):
            if not hasattr(parent, "wiring_pending"):
                parent.wiring_pending = tk.Frame(parent, bg=COLORS["bg"])
                parent.wiring_pending.pack(fill="x")
                parent.wiring_done_section = tk.Frame(parent, bg=COLORS["bg"])
                parent.wiring_done_section.pack(fill="x", pady=(24, 0))
                tk.Label(parent.wiring_done_section, text="✓ DONE",
                         bg=COLORS["bg"], fg=COLORS["success"], font=("Sans", 13, "bold")).pack(anchor="w", pady=(0, 6))
                parent.wiring_done = tk.Frame(parent.wiring_done_section, bg=COLORS["bg"])
                parent.wiring_done.pack(fill="x")

            entry_key = f"{source} -> {destination}"
            state = {"done": bool(self.wiring_state.get(entry_key, False)), "row": None}

            def render():
                if state["row"] is not None:
                    state["row"].destroy()
                container = parent.wiring_done if state["done"] else parent.wiring_pending
                row = tk.Frame(container,
                               bg="#173328" if state["done"] else COLORS["surface"],
                               highlightthickness=1,
                               highlightbackground=COLORS["success"] if state["done"] else COLORS["border"])
                row.pack(fill="x", pady=4)
                state["row"] = row
                checked = tk.BooleanVar(value=state["done"])
                checkbox = tk.Checkbutton(row, variable=checked, cursor="hand2",
                                          bg=row.cget("bg"), activebackground=row.cget("bg"))
                checkbox.pack(side="left", padx=(12, 4))
                tk.Label(row, text=str(number), bg=color, fg="white",
                         font=("Sans", 14, "bold"), width=3, height=2).pack(side="left")
                text_frame = tk.Frame(row, bg=row.cget("bg"))
                text_frame.pack(side="left", fill="x", expand=True, padx=16, pady=10)
                tk.Label(text_frame, text=f"{source}   →   {destination}",
                          bg=row.cget("bg"),
                         fg=COLORS["success"] if state["done"] else COLORS["text"],
                         font=("Monospace", 13, "bold"),
                         justify="left", anchor="w").pack(fill="x")
                if note and not state["done"]:
                    tk.Label(text_frame, text=note, bg=row.cget("bg"), fg=COLORS["muted"],
                             font=("Sans", 10), justify="left", anchor="w").pack(fill="x", pady=(4, 0))

                def toggle():
                    state["done"] = checked.get()
                    self.wiring_state[entry_key] = state["done"]
                    self.save_wiring_state()
                    render()

                checkbox.configure(command=toggle)
                if state["done"]:
                    ttk.Button(row, text="Move back", command=lambda: set_done(False)).pack(side="right", padx=12)

            def set_done(done):
                state["done"] = done
                self.wiring_state[entry_key] = done
                self.save_wiring_state()
                render()

            render()

        # One tab per physical board: the reader can complete one device at a time.
        tab = scrollable_tab("Left track")
        intro(tab, "Connect the signal header on the LEFT track BTS7960 exactly as follows. If direction is backwards later, swap the two motor output wires—not the GPIO wires.")
        connection(tab, 1, "ESP32 GPIO 4", "BTS7960 RPWM", "#16803c",
                   "Use a normal jumper wire. RPWM commands forward motion.")
        connection(tab, 2, "ESP32 GPIO 5", "BTS7960 LPWM", "#16803c",
                   "LPWM commands reverse motion. Keep it separate from RPWM.")
        connection(tab, 3, "ESP32 GPIO 6", "BTS7960 R_EN", "#16803c",
                   "R_EN is the left bridge right-side enable.")
        connection(tab, 4, "ESP32 GPIO 6", "BTS7960 L_EN", "#16803c",
                   "Split/join GPIO 6 so both enable inputs receive the same signal.")
        connection(tab, 5, "ESP32 GND", "BTS7960 GND", "#475467",
                   "Required common logic ground.")
        tk.Label(tab, text="Motor power: battery +24 V → B+  |  battery negative → B−  |  motor → M+ and M−",
                 font=("Monospace", 11, "bold"), fg=COLORS["danger"], bg=COLORS["surface"],
                 justify="left", wraplength=740).pack(anchor="w", pady=18)

        tab = scrollable_tab("Right track")
        intro(tab, "Connect the signal header on the RIGHT track BTS7960 exactly as follows.")
        connection(tab, 1, "ESP32 GPIO 7", "BTS7960 RPWM", "#16803c",
                   "RPWM commands forward motion.")
        connection(tab, 2, "ESP32 GPIO 15", "BTS7960 LPWM", "#16803c",
                   "LPWM commands reverse motion.")
        connection(tab, 3, "ESP32 GPIO 16", "BTS7960 R_EN", "#16803c")
        connection(tab, 4, "ESP32 GPIO 16", "BTS7960 L_EN", "#16803c",
                   "Split/join GPIO 16 so both enable inputs receive the same signal.")
        connection(tab, 5, "ESP32 GND", "BTS7960 GND", "#475467",
                   "Required common logic ground.")
        tk.Label(tab, text="Motor power: battery +24 V → B+  |  battery negative → B−  |  motor → M+ and M−",
                 font=("Monospace", 11, "bold"), fg=COLORS["danger"], bg=COLORS["surface"],
                 justify="left", wraplength=740).pack(anchor="w", pady=18)

        tab = scrollable_tab("Turret")
        intro(tab, "Use the STEP, DIR, and ENABLE inputs on each driver. The shared ENABLE signal is active LOW.")
        connection(tab, 1, "ESP32 GPIO 9", "Azimuth STEP / PUL+", "#7a3e9d")
        connection(tab, 2, "ESP32 GPIO 10", "Azimuth DIR+", "#7a3e9d")
        connection(tab, 3, "ESP32 GPIO 11", "Elevation STEP / PUL+", "#7a3e9d")
        connection(tab, 4, "ESP32 GPIO 12", "Elevation DIR+", "#7a3e9d")
        connection(tab, 5, "ESP32 GPIO 13", "Azimuth ENABLE / ENA− or ENA+", "#7a3e9d",
                   "Polarity depends on the driver. Verify active-low wiring in its manual.")
        connection(tab, 6, "ESP32 GPIO 13", "Elevation ENABLE / ENA− or ENA+", "#7a3e9d",
                   "The same GPIO 13 wire feeds both enable inputs.")
        tk.Label(tab, text="Driver STEP/DIR interfaces may use optocoupler return connections. Check their datasheet before choosing common terminals.",
                 font=("Sans", 10, "bold"), fg=COLORS["warning"], bg="#322514",
                 padx=12, pady=12, wraplength=720, justify="left").pack(fill="x", pady=12)

        tab = scrollable_tab("Receiver")
        intro(tab, "i-BUS uses the receiver's single serial data connector. Confirm the voltage on the FS-iA6B port; only its data signal goes to GPIO.")
        connection(tab, 1, "FS-iA6B i-BUS data", "ESP32 GPIO 18", "#c77700",
                   "Receiver output → ESP32 RX input.")
        connection(tab, 2, "ESP32 GPIO 17", "FS-iA6B telemetry input", "#c77700",
                   "Optional. Leave disconnected unless the receiver's telemetry wiring is verified.")
        connection(tab, 3, "Receiver GND", "ESP32 GND", "#475467")
        connection(tab, 4, "Regulated receiver supply", "FS-iA6B power connector", "#b42318",
                   "Follow the receiver's rated supply voltage.")

        tab = scrollable_tab("Other + power")
        intro(tab, "These are simple remaining connections. Make all grounds common before switching on power.")
        connection(tab, 1, "Pairing button terminal 1", "ESP32 GPIO 14", "#008da8")
        connection(tab, 2, "Pairing button terminal 2", "GND", "#008da8",
                   "No resistor is needed; GPIO 14 has an internal pull-up.")
        connection(tab, 3, "ESP32 GPIO 21", "Buzzer signal/input", "#008da8")
        connection(tab, 4, "ESP32 GPIO 48", "Onboard RGB LED", "#008da8",
                   "No external connection on the normal DevKit board.")
        connection(tab, 5, "24 V+ → 100 kΩ → junction", "ESP32 GPIO 1", "#b42318",
                   "Then connect junction → 10 kΩ → GND. Expected voltage at 24 V is about 2.18 V.")
        tk.Label(tab, text="COMMON GROUND: battery negative, 5 V converter negative, ESP32 GND, receiver GND, both BTS7960 GND pins, and stepper-driver signal ground must all be connected.",
                 font=("Sans", 12, "bold"), fg="white", bg="#344054",
                 padx=14, pady=14, wraplength=720, justify="left").pack(fill="x", pady=18)

    def log_line(self, message):
        timestamp = datetime.now().strftime("%H:%M:%S")
        self.log.insert("end", f"[{timestamp}] {message}\n")
        self.log.see("end")

    def connect(self):
        if self.running:
            return
        self.running = True
        self.thread = threading.Thread(target=self.run_ble, daemon=True)
        self.thread.start()

    def run_ble(self):
        self.loop = asyncio.new_event_loop()
        asyncio.set_event_loop(self.loop)
        try:
            self.loop.run_until_complete(self.ble_main())
        except Exception as exc:
            self.root.after(0, lambda: self.set_disconnected(str(exc)))

    async def find_device(self):
        self.root.after(0, lambda: self.log_line("Suche OPTO-GEPARD; GPIO-14-Taster drücken..."))
        devices = await BleakScanner.discover(timeout=self.timeout)
        matches = [d for d in devices if d.name and "OPTO-GEPARD" in d.name.upper()]
        if not matches:
            raise RuntimeError("OPTO-GEPARD nicht gefunden")
        return matches[0].address

    async def ble_main(self):
        address = self.address or await self.find_device()
        async with BleakClient(address) as client:
            self.client = client
            self.root.after(0, lambda: self.set_connected(address))

            def notification(_sender, data):
                try:
                    status = json.loads(data.decode("utf-8"))
                    self.root.after(0, lambda: self.update_status(status))
                except Exception as exc:
                    self.root.after(0, lambda: self.log_line(f"Statusfehler: {exc}"))

            await client.start_notify(STATUS_UUID, notification)
            await self.read_params_async()
            while self.running:
                await self.send_control_async()
                await asyncio.sleep(0.1)
            await client.stop_notify(STATUS_UUID)

    def set_connected(self, address):
        self.connection_label.configure(text=f"Verbunden: {address}", foreground=COLORS["success"])
        self.log_line("Verbindung hergestellt")

    def set_disconnected(self, message="Getrennt"):
        self.running = False
        self.app_armed = False
        self.connection_label.configure(text="Getrennt", foreground=COLORS["danger"])
        self.log_line(message)

    def update_status(self, status):
        for key, label in self.status_labels.items():
            value = status.get(key, "—")
            if key == "vbat":
                label.configure(text=f"{value:.2f} V" if isinstance(value, (int, float)) else str(value))
            else:
                label.configure(text=str(value))
        self.log_line(json.dumps(status, separators=(",", ":")))

    async def read_params_async(self):
        if not self.client:
            return
        value = await self.client.read_gatt_char(PARAM_UUID)
        params = json.loads(value.decode("utf-8"))
        self.root.after(0, lambda: self.render_params(params))

    async def write_params_async(self, params):
        if not self.client:
            return
        await self.client.write_gatt_char(PARAM_UUID, json.dumps(params).encode("utf-8"))
        await self.read_params_async()

    def read_params(self):
        if self.loop and self.running:
            asyncio.run_coroutine_threadsafe(self.read_params_async(), self.loop)

    def apply_params(self, save=False):
        params = {}
        for key, entry in self.param_fields.items():
            text = entry.get().strip()
            try:
                params[key] = float(text) if "." in text else int(text)
            except ValueError:
                self.log_line(f"Ungültiger Wert für {key}: {text}")
                return
        if save:
            params["save"] = True
        if self.loop and self.running:
            asyncio.run_coroutine_threadsafe(self.write_params_async(params), self.loop)

    def render_params(self, params):
        for widget in self.param_frame.winfo_children():
            widget.destroy()
        self.param_fields.clear()
        for index, (key, value) in enumerate(params.items()):
            if key == "save":
                continue
            row = ttk.Frame(self.param_frame)
            row.pack(fill="x", pady=3)
            ttk.Label(row, text=key, width=22).pack(side="left")
            entry = ttk.Entry(row)
            entry.insert(0, str(value))
            entry.pack(side="right", fill="x", expand=True)
            self.param_fields[key] = entry
        self.log_line("Parameter gelesen")

    def close(self):
        self.disarm_app_control()
        self.running = False
        self.root.after(100, self.root.destroy)

    def load_wiring_state(self):
        try:
            if self.wiring_state_path.exists():
                return json.loads(self.wiring_state_path.read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError):
            pass
        return {}

    def save_wiring_state(self):
        try:
            self.wiring_state_path.parent.mkdir(parents=True, exist_ok=True)
            self.wiring_state_path.write_text(
                json.dumps(self.wiring_state, indent=2, sort_keys=True),
                encoding="utf-8",
            )
        except OSError as exc:
            self.log_line(f"Wiring-Status konnte nicht gespeichert werden: {exc}")

    def set_control(self, key, value):
        self.control_values[key] = float(value)

    def arm_app_control(self):
        if not all(abs(value) < 0.05 for value in self.control_values.values()):
            self.log_line("App-Arm verweigert: Alle Achsen müssen neutral sein")
            return
        self.app_armed = True
        if self.control_status is not None:
            self.control_status.configure(text="App-Steuerung: ARM REQUEST", foreground=COLORS["warning"])

    def disarm_app_control(self):
        self.app_armed = False
        for key, slider in self.control_sliders.items():
            slider.set(0.0)
            self.control_values[key] = 0.0
        if self.control_status is not None:
            self.control_status.configure(text="App-Steuerung: DISARMED", foreground=COLORS["danger"])

    async def send_control_async(self):
        if not self.client or not self.running:
            return
        payload = {
            "throttle": round(self.control_values["throttle"], 3),
            "steering": round(self.control_values["steering"], 3),
            "azimuth": round(self.control_values["azimuth"], 3),
            "elevation": round(self.control_values["elevation"], 3),
            "arm": self.app_armed,
        }
        await self.client.write_gatt_char(CONTROL_UUID, json.dumps(payload).encode("utf-8"))

    def open_control_window(self):
        if getattr(self, "control_window", None) is not None:
            if self.control_window.winfo_exists():
                self.control_window.lift()
                self.control_window.focus_force()
                return

        window = tk.Toplevel(self.root)
        window.title("OPTO-GEPARD – App-Steuerung")
        window.geometry("900x560")
        window.minsize(760, 460)
        self.control_window = window

        header = ttk.Frame(window, padding=(20, 16))
        header.pack(fill="x")
        ttk.Label(header, text="Drive & Turret Control", style="Title.TLabel").pack(side="left")
        self.control_status = ttk.Label(header, text="App-Steuerung: DISARMED", foreground="#b42318")
        self.control_status.pack(side="right")

        warning = tk.Label(window,
                           text="SAFETY: APP ARM setzt Motoren frei. Alle Achsen müssen neutral sein. Disconnect oder 250 ms Heartbeat-Verlust neutralisiert sofort.",
                           bg="#b42318", fg="white", font=("Sans", 11, "bold"),
                           padx=12, pady=10, justify="left")
        warning.pack(fill="x", padx=20, pady=(0, 12))

        axes = ttk.Frame(window, padding=20)
        axes.pack(fill="both", expand=True)
        self.control_sliders = {}

        for row, (key, title, low, high) in enumerate((
            ("throttle", "Throttle / Vor-Zurück", "REVERSE", "FORWARD"),
            ("steering", "Steering / Links-Rechts", "LEFT", "RIGHT"),
            ("azimuth", "Turret Azimuth", "LEFT", "RIGHT"),
            ("elevation", "Turret Elevation", "DOWN", "UP"),
        )):
            card = ttk.Labelframe(axes, text=title)
            card.grid(row=row, column=0, sticky="ew", pady=7)
            card.columnconfigure(1, weight=1)
            ttk.Label(card, text=low).grid(row=0, column=0, padx=(8, 6), pady=12)
            slider = ttk.Scale(card, from_=-1.0, to=1.0, orient="horizontal",
                               command=lambda value, k=key: self.set_control(k, value))
            slider.set(self.control_values[key])
            slider.grid(row=0, column=1, sticky="ew", padx=8)
            ttk.Label(card, text=high).grid(row=0, column=2, padx=(6, 8), pady=12)
            self.control_sliders[key] = slider

        axes.columnconfigure(0, weight=1)

        buttons = ttk.Frame(window, padding=(20, 12, 20, 20))
        buttons.pack(fill="x")
        ttk.Button(buttons, text="APP ARM", command=self.arm_app_control).pack(side="left")
        ttk.Button(buttons, text="DISARM / NEUTRAL", command=self.disarm_app_control).pack(side="left", padx=10)
        ttk.Button(buttons, text="ALLE ACHSEN NEUTRAL", command=self.disarm_app_control).pack(side="left", padx=10)

        window.protocol("WM_DELETE_WINDOW", self.disarm_app_control)


def launch(address=None, timeout=5.0):
    app = OptoGepardGui(address=address, timeout=timeout)
    app.root.mainloop()
