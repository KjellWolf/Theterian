"""Tkinter interface and 2D concept drawing for the sprocket designer."""

from __future__ import annotations

import math
import tkinter as tk
from tkinter import filedialog, messagebox, ttk
from typing import Callable

from .sprocket_design import (
    MAX_TEETH,
    MIN_TEETH,
    DesignError,
    SprocketInputs,
    SprocketResult,
    calculate,
    recommend_tooth_count,
)
from .theme import COLORS, apply_dark_theme
from .track_presets import PRESETS


class SprocketDesignerWindow:
    def __init__(self, parent: tk.Misc, initial_inputs: SprocketInputs | None = None, container=None):
        self.window = tk.Toplevel(parent) if container is None else container
        if container is None:
            self.window.title("OPTO-GEPARD – Sprocket & Track Link Designer")
            self.window.geometry("1180x800")
            self.window.minsize(1000, 680)
            apply_dark_theme(self.window)
        self.result: SprocketResult | None = None
        self._recalculate_job: str | None = None
        self._draw_job: str | None = None

        self.root_diameter = tk.StringVar(value="60")
        self.track_width = tk.StringVar(value="50")
        self.pin_concept = tk.StringVar(value="single")
        self.example_preset = tk.StringVar(value="Singlepin · kompaktes Glied")
        self.tooth_count = tk.IntVar(value=12)
        self.tooth_height_mm = tk.StringVar(value="5")
        self.tooth_root_width_mm = tk.StringVar(value="4.68")
        self.tooth_tip_width_mm = tk.StringVar(value="2")
        self.flank_angle_deg = tk.StringVar(value="105")
        self.eye_outer_diameter_mm = tk.StringVar(value="7.5")
        self.pin_diameter_mm = tk.StringVar(value="3")
        self.target_pitch_mm = tk.StringVar(value="17.6")
        self.dual_pin_spread_mm = tk.StringVar(value="24.8")
        self.link_overlap_mm = tk.StringVar(value="3.2")
        self.link_clearance_mm = tk.StringVar(value="3.2")
        self.pin_bore_diameter_mm = tk.StringVar(value="3.2")
        self.shoe_length_mm = tk.StringVar(value="16")
        self.shoe_width_mm = tk.StringVar(value="40")
        self.shoe_thickness_mm = tk.StringVar(value="5")
        self.side_plate_length_mm = tk.StringVar(value="23")
        self.side_plate_height_mm = tk.StringVar(value="12")
        self.side_plate_thickness_mm = tk.StringVar(value="2.5")
        self.side_plate_offset_mm = tk.StringVar(value="17")
        self.guide_tooth_length_mm = tk.StringVar(value="12")
        self.guide_tooth_width_mm = tk.StringVar(value="6")
        self.guide_tooth_height_mm = tk.StringVar(value="8")
        self.visible_components = {
            name: tk.BooleanVar(value=True)
            for name in ("shoe", "side_plates", "pins", "bores", "guide", "dimensions", "neighbor")
        }
        self.error_text = tk.StringVar(value="")
        self.recommendation_text = tk.StringVar(value="")
        self.dimension_items: list[tuple[str, tk.StringVar]] = []
        self._trace_callbacks: list[tuple[tk.Variable, str]] = []

        self._build_ui()
        self._bind_recalculation()
        if initial_inputs is not None:
            self.apply_inputs(initial_inputs)
        self.recalculate()

    def _build_ui(self) -> None:
        header = ttk.Frame(self.window, padding=(18, 14))
        header.pack(fill="x")
        ttk.Label(header, text="Sprocket & Kettenglied", style="Title.TLabel").pack(side="left")
        ttk.Button(header, text="JSON exportieren", command=self.export_json).pack(side="right", padx=(6, 0))
        ttk.Button(header, text="CSV exportieren", command=self.export_csv).pack(side="right", padx=6)
        ttk.Button(header, text="Empfehlung übernehmen", command=self.set_recommended_teeth).pack(side="right")

        note = tk.Label(
            header,
            text="Konzeptmodell mit vereinfachtem Trapezprofil – vor Fertigung Pinmaß, Eingriff und Toleranzen prüfen.",
            fg=COLORS["warning"], bg="#322514", padx=10, pady=7,
        )
        note.pack(side="left", padx=(18, 0))

        body = ttk.Panedwindow(self.window, orient="horizontal")
        body.pack(fill="both", expand=True, padx=18, pady=(0, 18))

        controls = ttk.Frame(body, padding=(0, 0, 10, 0))
        visuals = ttk.Frame(body)
        body.add(controls, weight=1)
        body.add(visuals, weight=3)

        input_card = ttk.Labelframe(controls, text="Ausgangswerte", style="Card.TLabelframe")
        input_card.pack(fill="x")
        fields = (
            ("Basiszylinder Ø [mm]", self.root_diameter),
            ("Kettenbreite [mm]", self.track_width),
            ("Zahnhöhe [mm]", self.tooth_height_mm),
            ("Zahnfußbreite [mm]", self.tooth_root_width_mm),
            ("Zahnkopfbreite [mm]", self.tooth_tip_width_mm),
            ("Flankenwinkel [°]", self.flank_angle_deg),
            ("Ösen-Außen-Ø [mm]", self.eye_outer_diameter_mm),
            ("Pindurchmesser [mm]", self.pin_diameter_mm),
            ("Zielteilung [mm]", self.target_pitch_mm),
        )
        self._field_rows(input_card, fields)

        concept_row = ttk.Frame(input_card)
        concept_row.pack(fill="x", pady=4)
        ttk.Label(concept_row, text="Pinkonzept", width=25).pack(side="left")
        ttk.Radiobutton(concept_row, text="Dualpin · Leopard-Stil", variable=self.pin_concept,
                        value="dual").pack(side="left")
        ttk.Radiobutton(concept_row, text="Singlepin", variable=self.pin_concept,
                        value="single").pack(side="left", padx=(8, 0))

        example_row = ttk.Frame(input_card)
        example_row.pack(fill="x", pady=4)
        ttk.Label(example_row, text="Aussehens-Beispiel", width=25).pack(side="left")
        example = ttk.Combobox(example_row, textvariable=self.example_preset, state="readonly",
                               values=("Singlepin · kompaktes Glied", "Singlepin · breites Glied", "Dualpin · Leopard-Stil"))
        example.pack(side="right", fill="x", expand=True)
        example.bind("<<ComboboxSelected>>", self.apply_example_preset)

        era_row = ttk.Frame(input_card)
        era_row.pack(fill="x", pady=4)
        ttk.Label(era_row, text="Ära / Typologie", width=25).pack(side="left")
        self.era_preset = tk.StringVar(value="Profil auswählen")
        era_box = ttk.Combobox(era_row, textvariable=self.era_preset, state="readonly",
                               values=tuple(f"{p.era} · {p.label}" for p in PRESETS))
        era_box.pack(side="right", fill="x", expand=True)
        era_box.bind("<<ComboboxSelected>>", self.apply_era_preset)

        tooth_row = ttk.Frame(input_card)
        tooth_row.pack(fill="x", pady=4)
        ttk.Label(tooth_row, text="Zahnanzahl", width=25).pack(side="left")
        ttk.Spinbox(tooth_row, from_=MIN_TEETH, to=MAX_TEETH, width=7,
                    textvariable=self.tooth_count).pack(side="left")
        ttk.Label(tooth_row, textvariable=self.recommendation_text,
                  foreground="#175cd3").pack(side="left", padx=(8, 0))

        assumptions = ttk.Labelframe(controls, text="Änderbare Konzeptannahmen",
                                     style="Card.TLabelframe")
        assumptions.pack(fill="x", pady=(12, 0))
        self._field_rows(assumptions, (
            ("Dualpin-Abstand [mm]", self.dual_pin_spread_mm),
            ("Gliedüberlappung [mm]", self.link_overlap_mm),
            ("Seitliches Spiel [mm]", self.link_clearance_mm),
        ))

        link_card = ttk.Labelframe(controls, text="Kettengliedmaße [mm]", style="Card.TLabelframe")
        link_card.pack(fill="x", pady=(12, 0))
        self._field_rows(link_card, (
            ("Pinbohrung Ø", self.pin_bore_diameter_mm),
            ("Schuh L × B × T", self.shoe_length_mm),
            ("Schuhbreite", self.shoe_width_mm),
            ("Schuhdicke", self.shoe_thickness_mm),
            ("Laschenlänge", self.side_plate_length_mm),
            ("Laschenhöhe", self.side_plate_height_mm),
            ("Laschendicke", self.side_plate_thickness_mm),
            ("Laschenabstand Mitte", self.side_plate_offset_mm),
            ("Führung L", self.guide_tooth_length_mm),
            ("Führung B", self.guide_tooth_width_mm),
            ("Führung H", self.guide_tooth_height_mm),
        ))

        visibility = ttk.Labelframe(controls, text="Sichtbare Baugruppen", style="Card.TLabelframe")
        visibility.pack(fill="x", pady=(12, 0))
        labels = (("shoe", "Schuh/Lauffläche"), ("side_plates", "Seitenlaschen"),
                  ("pins", "Gelenkpins"), ("bores", "Bohrungen"),
                  ("guide", "Führungskamm"), ("dimensions", "Bemaßung"),
                  ("neighbor", "Nachbarglied"))
        for column, (key, title) in enumerate(labels):
            ttk.Checkbutton(visibility, text=title, variable=self.visible_components[key],
                            command=self.draw).grid(row=column // 2, column=column % 2,
                                                     sticky="w", padx=5, pady=2)

        dimensions = ttk.Labelframe(controls, text="CAD-Maße", style="Card.TLabelframe")
        dimensions.pack(fill="both", expand=True, pady=(12, 0))
        self.dimension_frame = ttk.Frame(dimensions)
        self.dimension_frame.pack(fill="both", expand=True)
        self._build_dimension_rows()

        error = ttk.Label(controls, textvariable=self.error_text, foreground="#b42318",
                          wraplength=330, justify="left")
        error.pack(fill="x", pady=(8, 0))

        canvas_card = ttk.Labelframe(visuals, text="Maßansicht · 2D", style="Card.TLabelframe")
        canvas_card.pack(fill="both", expand=True)
        self.canvas = tk.Canvas(canvas_card, bg=COLORS["canvas"], highlightthickness=0)
        self.canvas.pack(fill="both", expand=True)
        self.canvas.bind("<Configure>", self._schedule_draw)

        legend = ttk.Frame(visuals)
        legend.pack(fill="x", pady=(8, 0))
        ttk.Label(legend, text="■ Basis/Teilkreis", foreground="#475467").pack(side="left", padx=(0, 16))
        ttk.Label(legend, text="■ Zahn/Glied", foreground="#175cd3").pack(side="left", padx=(0, 16))
        ttk.Label(legend, text="■ Pin/Zahnmitte", foreground="#b54708").pack(side="left")

        if isinstance(self.window, tk.Toplevel):
            self.window.protocol("WM_DELETE_WINDOW", self.close)

    @staticmethod
    def _field_rows(parent: ttk.Frame, fields: tuple[tuple[str, tk.Variable], ...]) -> None:
        for label, variable in fields:
            row = ttk.Frame(parent)
            row.pack(fill="x", pady=3)
            ttk.Label(row, text=label, width=25).pack(side="left")
            ttk.Entry(row, textvariable=variable).pack(side="right", fill="x", expand=True)

    def _build_dimension_rows(self) -> None:
        for child in self.dimension_frame.winfo_children():
            child.destroy()
        self.dimension_items.clear()
        labels = (
            ("PCD / Teilkreis Ø", "pcd"),
            ("Zahnhöhe", "height"),
            ("Außen Ø", "outside"),
            ("Pinmittenabstand", "pitch"),
            ("Pindurchmesser", "pin_diameter"),
            ("Gliedlänge", "link_length"),
            ("Gliedbreite", "plate_width"),
            ("Pinplätze quer", "pin_positions"),
            ("Teilungswinkel", "angle"),
            ("Zahnfußbreite", "root_width"),
            ("Zahnkopfbreite", "tip_width"),
            ("Flankenlänge", "flank_length"),
            ("Schenkelwinkel radial", "flank_radial"),
            ("Schenkelwinkel tangential", "flank_tangent"),
            ("Seitlicher Schrägversatz", "taper"),
            ("Zahnlückenwinkel", "gap_angle"),
            ("Lücke am Fußkreis", "gap_mm"),
        )
        for index, (label, _key) in enumerate(labels):
            value = tk.StringVar(value="—")
            row = ttk.Frame(self.dimension_frame)
            row.pack(fill="x", pady=2)
            ttk.Label(row, text=label).pack(side="left")
            ttk.Label(row, textvariable=value, style="Value.TLabel").pack(side="right")
            self.dimension_items.append((label, value))
            if index == len(labels) - 1:
                row.pack_configure(pady=(2, 8))

    def _bind_recalculation(self) -> None:
        variables = (
            self.root_diameter, self.track_width, self.pin_concept, self.tooth_count,
            self.tooth_height_mm, self.tooth_root_width_mm, self.tooth_tip_width_mm,
            self.flank_angle_deg, self.eye_outer_diameter_mm, self.pin_diameter_mm,
            self.target_pitch_mm, self.dual_pin_spread_mm,
            self.link_overlap_mm, self.link_clearance_mm, self.pin_bore_diameter_mm,
            self.shoe_length_mm, self.shoe_width_mm, self.shoe_thickness_mm,
            self.side_plate_length_mm, self.side_plate_height_mm,
            self.side_plate_thickness_mm, self.side_plate_offset_mm,
            self.guide_tooth_length_mm, self.guide_tooth_width_mm,
            self.guide_tooth_height_mm,
        )
        for variable in variables:
            trace_id = variable.trace_add("write", self._schedule_recalculate)
            self._trace_callbacks.append((variable, trace_id))

    def apply_example_preset(self, _event=None) -> None:
        preset = self.example_preset.get()
        if preset == "Singlepin · kompaktes Glied":
            values = ("60", "50", "single", 12, "5", "3.2")
            self.tooth_tip_width_mm.set("2")
            self.tooth_root_width_mm.set("4.68")
            self.flank_angle_deg.set("105")
            self.eye_outer_diameter_mm.set("7.5")
            self.pin_diameter_mm.set("3")
            self.target_pitch_mm.set("17.6")
        elif preset == "Singlepin · breites Glied":
            values = ("60", "64", "single", 12, "5", "4.8")
        else:
            values = ("60", "40", "dual", 14, "5", "3.2")
        root_diameter, track_width, pin_concept, teeth, tooth_height, overlap = values
        self.root_diameter.set(root_diameter)
        self.track_width.set(track_width)
        self.pin_concept.set(pin_concept)
        self.tooth_count.set(teeth)
        self.tooth_height_mm.set(tooth_height)
        self.link_overlap_mm.set(overlap)
        self.recalculate()

    def apply_era_preset(self, _event=None) -> None:
        selected = self.era_preset.get()
        preset = next((p for p in PRESETS if f"{p.era} · {p.label}" == selected), None)
        if preset is None:
            return
        self.pin_concept.set(preset.pin_concept)
        self.contact_mode.set(preset.single_pin_contact_mode) if hasattr(self, "contact_mode") else None
        self.error_text.set(preset.notes)
        self.recalculate()

    def _schedule_recalculate(self, *_args) -> None:
        if self._recalculate_job:
            self.window.after_cancel(self._recalculate_job)
        self._recalculate_job = self.window.after(180, self.recalculate)

    def _schedule_draw(self, _event=None) -> None:
        if self._draw_job:
            self.canvas.after_cancel(self._draw_job)
        self._draw_job = self.canvas.after(60, self.draw)

    def current_inputs(self) -> SprocketInputs:
        return SprocketInputs(
            root_diameter_mm=float(self.root_diameter.get()),
            track_width_mm=float(self.track_width.get()),
            pin_concept=self.pin_concept.get(),
            tooth_count=int(self.tooth_count.get()),
            tooth_height_mm=float(self.tooth_height_mm.get()),
            tooth_root_width_mm=float(self.tooth_root_width_mm.get()),
            tooth_tip_width_mm=float(self.tooth_tip_width_mm.get()),
            flank_angle_deg=float(self.flank_angle_deg.get()),
            eye_outer_diameter_mm=float(self.eye_outer_diameter_mm.get()),
            pin_diameter_mm=float(self.pin_diameter_mm.get()),
            target_pitch_mm=float(self.target_pitch_mm.get()),
            dual_pin_spread_mm=float(self.dual_pin_spread_mm.get()),
            link_overlap_mm=float(self.link_overlap_mm.get()),
            link_side_clearance_mm=float(self.link_clearance_mm.get()),
            pin_bore_diameter_mm=float(self.pin_bore_diameter_mm.get()),
            shoe_length_mm=float(self.shoe_length_mm.get()),
            shoe_width_mm=float(self.shoe_width_mm.get()),
            shoe_thickness_mm=float(self.shoe_thickness_mm.get()),
            side_plate_length_mm=float(self.side_plate_length_mm.get()),
            side_plate_height_mm=float(self.side_plate_height_mm.get()),
            side_plate_thickness_mm=float(self.side_plate_thickness_mm.get()),
            side_plate_offset_mm=float(self.side_plate_offset_mm.get()),
            guide_tooth_length_mm=float(self.guide_tooth_length_mm.get()),
            guide_tooth_width_mm=float(self.guide_tooth_width_mm.get()),
            guide_tooth_height_mm=float(self.guide_tooth_height_mm.get()),
        ).validated()

    def recalculate(self) -> None:
        self._recalculate_job = None
        try:
            result = calculate(self.current_inputs())
        except (ValueError, tk.TclError) as exc:
            self.result = None
            self.error_text.set(f"Eingabe prüfen: {exc}")
            self._clear_dimensions()
            self.canvas.delete("all")
            return
        self.result = result
        self.error_text.set("\n".join(result.warnings))
        self.recommendation_text.set(f"empfohlen: {result.recommended_tooth_count}")
        values = (
            f"{result.pitch_circle_diameter_mm:.2f} mm",
            f"{result.tooth_height_mm:.2f} mm",
            f"{result.outside_diameter_mm:.2f} mm",
            f"{result.pin_center_pitch_mm:.2f} mm",
            f"{result.pin_diameter_mm:.2f} mm",
            f"{result.link_length_mm:.2f} mm",
            f"{result.link_plate_width_mm:.2f} mm",
            ", ".join(f"{position:+.1f}" for position in result.link_pin_positions_mm) + " mm",
            f"{result.pitch_angle_deg:.2f}°",
            f"{result.tooth_root_width_mm:.2f} mm",
            f"{result.tooth_tip_width_mm:.2f} mm",
            f"{result.tooth_flank_length_mm:.2f} mm",
            f"{result.tooth_flank_angle_from_radial_deg:.2f}°",
            f"{result.tooth_flank_angle_from_tangent_deg:.2f}°",
            f"{result.tooth_side_taper_mm:+.2f} mm",
            f"{result.tooth_root_gap_angle_deg:.2f}°",
            f"{result.tooth_circular_gap_mm:.2f} mm",
        )
        for (_, variable), value in zip(self.dimension_items, values):
            variable.set(value)
        self.draw()

    def _clear_dimensions(self) -> None:
        for _label, variable in self.dimension_items:
            variable.set("—")
        self.recommendation_text.set("")

    def set_recommended_teeth(self) -> None:
        try:
            inputs = self.current_inputs()
            self.tooth_count.set(recommend_tooth_count(inputs))
        except (ValueError, tk.TclError):
            self.recalculate()

    def draw(self) -> None:
        if not self.result:
            return
        self.canvas.delete("all")
        width = max(self.canvas.winfo_width(), 100)
        height = max(self.canvas.winfo_height(), 100)
        result = self.result
        title_height = 34
        available_height = height - title_height - 20
        left_width = width * 0.63
        panel_gap = 18
        sprocket_center = (left_width / 2.0, title_height + available_height / 2.0)
        sprocket_scale = min((left_width - 60) / (result.outside_diameter_mm * 1.10),
                             (available_height - 40) / (result.outside_diameter_mm * 1.10))
        self._draw_sprocket(sprocket_center, sprocket_scale, result)
        self._draw_wrapped_chain(sprocket_center, sprocket_scale, result)
        self._draw_link((left_width + panel_gap, title_height),
                         (width - left_width - panel_gap - 16, available_height), result)

    def _draw_sprocket(self, center: tuple[float, float], scale: float,
                       result: SprocketResult) -> None:
        cx, cy = center
        root_r = result.root_diameter_mm / 2.0 * scale
        outer_r = result.outside_diameter_mm / 2.0 * scale
        pitch_r = result.pitch_radius_mm * scale
        pitch_angle = math.tau / result.tooth_count
        root_half = math.radians(result.angular_tooth_root_width_deg) / 2.0
        tip_half = math.radians(result.angular_tooth_tip_width_deg) / 2.0
        self.canvas.create_oval(cx-root_r, cy-root_r, cx+root_r, cy+root_r,
                                fill="#eef2f6", outline="#667085", width=2)
        self.canvas.create_oval(cx-pitch_r, cy-pitch_r, cx+pitch_r, cy+pitch_r,
                                outline="#d97706", dash=(5, 4), width=2)

        for tooth in range(result.tooth_count):
            middle = tooth * pitch_angle - math.pi / 2.0
            points = (
                self._polar(cx, cy, root_r, middle - root_half),
                self._polar(cx, cy, outer_r, middle - tip_half),
                self._polar(cx, cy, outer_r, middle + tip_half),
                self._polar(cx, cy, root_r, middle + root_half),
            )
            self.canvas.create_polygon(*[coordinate for point in points for coordinate in point],
                                       fill="#93b4fa", outline="#175cd3", width=1.5)
            px, py = self._polar(cx, cy, pitch_r, middle)
            pin_radius = max(result.pin_diameter_mm * scale / 2.0, 2.0)
            marker_color = "#fedf89" if result.pin_concept == "dual" else "#6ee7b7"
            marker_text = "Pinverbinder" if result.pin_concept == "dual" else "Lauffläche"
            self.canvas.create_oval(px-pin_radius, py-pin_radius, px+pin_radius, py+pin_radius,
                                    fill=marker_color, outline="#b54708", width=1)

        hub = max(5.0, root_r * 0.08)
        self.canvas.create_oval(cx-hub, cy-hub, cx+hub, cy+hub, fill="#344054", outline="")
        self._dimension_line(cx-outer_r, cy+outer_r+20, cx+outer_r, cy+outer_r+20,
                             f"Außen Ø {result.outside_diameter_mm:.2f} mm")
        self.canvas.create_text(cx, 20, text=f"Sprocket · Zahn greift an: {marker_text}",
                                font=("Sans", 13, "bold"), fill=COLORS["text"])

    def _draw_wrapped_chain(self, center: tuple[float, float], scale: float,
                            result: SprocketResult) -> None:
        cx, cy = center
        pin_radius = max(result.pin_diameter_mm * scale / 2.0, 2.0)
        eye_radius = max(result.eye_outer_diameter_mm * scale / 2.0, pin_radius + 1.5)
        contact_radius = result.pitch_radius_mm * scale
        step = math.tau / result.tooth_count
        phase = step / 2.0 - math.pi / 2.0
        positions = []
        for index in range(-2, result.tooth_count // 2 + 3):
            angle = phase + index * step
            if -math.pi <= angle <= math.pi / 2.0:
                positions.append((cx + math.cos(angle) * contact_radius,
                                  cy + math.sin(angle) * contact_radius))
        for p1, p2 in zip(positions, positions[1:]):
            self.canvas.create_line(*p1, *p2, fill="#7dd3fc", width=max(3, int(2.0 * scale)))
        collision = abs(result.pitch_drift_mm) > 0.35
        for index, (px, py) in enumerate(positions):
            self.canvas.create_oval(px-eye_radius, py-eye_radius, px+eye_radius, py+eye_radius,
                                    fill="#7f1d1d" if collision else "#164e63",
                                    outline="#fb7185" if collision else "#7dd3fc", width=1.5)
            self.canvas.create_oval(px-pin_radius, py-pin_radius, px+pin_radius, py+pin_radius,
                                    fill="#fbbf24", outline="#fff7d6")
            if index < 4:
                self.canvas.create_text(px, py-eye_radius-7, text=f"P{index+1}",
                                        fill=COLORS["muted"], font=("Sans", 7))
        self.canvas.create_text(cx, cy + contact_radius + eye_radius + 38,
                                text=f"Drift/Zahn {result.pitch_drift_mm:+.2f} mm · Lücke 15°",
                                fill="#fb7185" if collision else COLORS["success"],
                                font=("Monospace", 9, "bold"))

    def _draw_link(self, origin: tuple[float, float], size: tuple[float, float],
                   result: SprocketResult) -> None:
        if result.pin_concept == "single":
            self._draw_single_pin_link(origin, size, result)
            return
        x0, y0 = origin
        width, height = size
        self.canvas.create_text(x0 + width / 2.0, 20, text="Dualpin · Pinverbinder greift zwischen Zähne",
                                font=("Sans", 12, "bold"), fill=COLORS["text"])
        scale = min((width - 44) / max(result.track_width_mm, 1.0),
                    (height - 90) / max(result.link_length_mm, 1.0))
        link_w = result.link_plate_width_mm * scale
        link_l = result.link_length_mm * scale
        cx = x0 + width / 2.0
        cy = y0 + height / 2.0
        left, right = cx - link_w / 2.0, cx + link_w / 2.0
        top, bottom = cy - link_l / 2.0, cy + link_l / 2.0
        self.canvas.create_rectangle(left, top, right, bottom, fill="#172c3d",
                                     outline="#175cd3", width=2)
        self.canvas.create_line(left, cy, right, cy, fill="#98a2b3", dash=(5, 3))
        pin_radius = max(result.pin_diameter_mm * scale / 2.0, 3.5)
        for position in result.link_pin_positions_mm:
            px = cx + position * scale
            self.canvas.create_oval(px-pin_radius, cy-pin_radius, px+pin_radius, cy+pin_radius,
                                    fill="#fedf89", outline="#b54708", width=2)
            self.canvas.create_line(px, top-8, px, bottom+8, fill="#d97706", dash=(2, 3))

        connector_h = max(12.0, link_l * 0.22)
        self.canvas.create_rectangle(left + 8, cy-connector_h/2, right - 8, cy+connector_h/2,
                                     fill="#f0c66e", outline="#b54708", width=2)
        self.canvas.create_text(cx, cy, text="Eingreifender Pinverbinder",
                                font=("Sans", 8, "bold"), fill="#5a3300")
        self.canvas.create_line(left, top, right, top, fill="#75b6df", width=4)
        self.canvas.create_text(cx, top-12, text="Kettenglied / Lauffläche",
                                font=("Sans", 9), fill=COLORS["muted"])

        self._dimension_line(left, bottom+20, right, bottom+20,
                             f"Plattenbreite {result.link_plate_width_mm:.2f} mm")
        self.canvas.create_text(cx, bottom+42,
                                text=f"Länge {result.link_length_mm:.2f} mm · Teilung {result.pin_center_pitch_mm:.2f} mm",
                                font=("Sans", 9), fill="#475467")
        self.canvas.create_text(cx, top-25, text="2 Pins · Zahnkontakt am mittigen Verbinder",
                                font=("Sans", 9, "bold"), fill=COLORS["warning"])

    def _draw_single_pin_link(self, origin: tuple[float, float], size: tuple[float, float],
                              result: SprocketResult) -> None:
        x0, y0 = origin
        width, height = size
        visible = {name: variable.get() for name, variable in self.visible_components.items()}
        total_length = max(result.side_plate_length_mm, result.shoe_length_mm,
                           result.pin_center_pitch_mm, result.guide_tooth_length_mm)
        total_width = max(result.shoe_width_mm, result.side_plate_offset_mm * 2.0)
        model_scale = min((width - 45.0) / max(total_width * 1.35, 1.0),
                          (height - 90.0) / max((total_length + result.guide_tooth_height_mm) * 1.8, 1.0))
        cx = x0 + width / 2.0
        upper_cy = y0 + height * 0.37
        lower_cy = y0 + height * 0.72
        self.canvas.create_text(cx, 20, text="Singlepin · maßstäbliche Drauf-/Seitenansicht",
                                font=("Sans", 12, "bold"), fill=COLORS["text"])

        # Top view: longitudinal X, transverse Y.
        shoe_l = result.shoe_length_mm * model_scale
        shoe_w = result.shoe_width_mm * model_scale
        if visible["shoe"]:
            self.canvas.create_rectangle(cx-shoe_l/2, upper_cy-shoe_w/2,
                                         cx+shoe_l/2, upper_cy+shoe_w/2,
                                         fill="#35586d", outline="#8bc8e7", width=2)
            self.canvas.create_text(cx, upper_cy-shoe_w/2-13, text="Laufschuh · Zahn greift hier an",
                                    fill="#6ee7b7", font=("Sans", 8, "bold"))
        if visible["neighbor"]:
            nx = cx + result.pin_center_pitch_mm * model_scale
            self.canvas.create_rectangle(nx-shoe_l/2, upper_cy-shoe_w/2,
                                         nx+shoe_l/2, upper_cy+shoe_w/2,
                                         fill="#243743", outline="#587080", dash=(5, 3))
        plate_l = result.side_plate_length_mm * model_scale
        plate_t = result.side_plate_thickness_mm * model_scale
        for sign in (-1, 1):
            py = upper_cy + sign * result.side_plate_offset_mm * model_scale
            if visible["side_plates"]:
                self.canvas.create_rectangle(cx-plate_l/2, py-plate_t/2,
                                             cx+plate_l/2, py+plate_t/2,
                                             fill="#76b8dc", outline="#164e75", width=2)
            for pin_x in (cx-plate_l*0.35, cx+plate_l*0.35):
                pin_r = max(result.pin_diameter_mm * model_scale / 2, 2.5)
                bore_r = max(result.pin_bore_diameter_mm * model_scale / 2, pin_r + 1.5)
                if visible["bores"]:
                    self.canvas.create_oval(pin_x-bore_r, py-bore_r, pin_x+bore_r, py+bore_r,
                                            fill=COLORS["canvas"], outline="#d8e4ed", width=1.5)
                if visible["pins"]:
                    self.canvas.create_oval(pin_x-pin_r, py-pin_r, pin_x+pin_r, py+pin_r,
                                            fill="#f0c66e", outline="#b54708")
        if visible["pins"]:
            self.canvas.create_line(cx-plate_l*0.35, upper_cy-shoe_w/2-8,
                                    cx-plate_l*0.35, upper_cy+shoe_w/2+8,
                                    fill="#f0c66e", width=max(2, result.pin_diameter_mm*model_scale))

        if visible["guide"]:
            guide_l = result.guide_tooth_length_mm * model_scale
            guide_w = result.guide_tooth_width_mm * model_scale
            self.canvas.create_polygon(cx-guide_l/2, upper_cy-guide_w/2,
                                       cx+guide_l/2, upper_cy-guide_w/2,
                                       cx+guide_l*0.35, upper_cy+guide_w/2,
                                       cx-guide_l*0.35, upper_cy+guide_w/2,
                                       fill="#6ee7b7", outline="#15803d", width=2)

        # Side/elevation view: length and vertical stack-up.
        base_y = lower_cy + result.shoe_thickness_mm * model_scale / 2
        if visible["shoe"]:
            shoe_h = result.shoe_thickness_mm * model_scale
            self.canvas.create_rectangle(cx-shoe_l/2, base_y-shoe_h, cx+shoe_l/2, base_y,
                                         fill="#35586d", outline="#8bc8e7", width=2)
        if visible["side_plates"]:
            plate_h = result.side_plate_height_mm * model_scale
            plate_y = base_y - result.shoe_thickness_mm * model_scale - plate_h
            self.canvas.create_rectangle(cx-plate_l/2, plate_y, cx+plate_l/2, plate_y+plate_h,
                                         fill="#76b8dc", outline="#164e75", width=2)
            if visible["bores"]:
                for px in (cx-plate_l*0.35, cx+plate_l*0.35):
                    br = max(result.pin_bore_diameter_mm*model_scale/2, 2)
                    self.canvas.create_oval(px-br, plate_y+plate_h/2-br,
                                            px+br, plate_y+plate_h/2+br,
                                            fill=COLORS["canvas"], outline="#d8e4ed")
        if visible["guide"]:
            guide_h = result.guide_tooth_height_mm * model_scale
            guide_l = result.guide_tooth_length_mm * model_scale
            guide_top = base_y-result.shoe_thickness_mm*model_scale-guide_h
            self.canvas.create_polygon(cx-guide_l/2, base_y-result.shoe_thickness_mm*model_scale,
                                       cx+guide_l*0.32, guide_top,
                                       cx-guide_l*0.32, guide_top,
                                       cx-guide_l/2, base_y-result.shoe_thickness_mm*model_scale,
                                       fill="#6ee7b7", outline="#15803d", width=2)

        if visible["dimensions"]:
            self._dimension_line(cx-plate_l/2, base_y+26, cx+plate_l/2, base_y+26,
                                 f"Lasche {result.side_plate_length_mm:.1f} mm")
            self._dimension_line(cx-shoe_l/2, upper_cy+shoe_w/2+24,
                                 cx+shoe_l/2, upper_cy+shoe_w/2+24,
                                 f"Schuh {result.shoe_length_mm:.1f} mm")
            self.canvas.create_text(cx, upper_cy+shoe_w/2+48,
                                    text=f"Breite {result.shoe_width_mm:.1f} · Dicke {result.shoe_thickness_mm:.1f} mm",
                                    fill=COLORS["muted"], font=("Sans", 8))
            self._dimension_line(cx-plate_l*0.35, upper_cy-shoe_w/2-22,
                                 cx+plate_l*0.35, upper_cy-shoe_w/2-22,
                                 f"Teilung {result.pin_center_pitch_mm:.2f} mm")
        self.canvas.create_text(cx, y0+height-14,
                                text=f"Pin Ø {result.pin_diameter_mm:.1f} / Bohrung Ø {result.pin_bore_diameter_mm:.1f} mm · Führung {result.guide_tooth_width_mm:.1f} × {result.guide_tooth_height_mm:.1f} mm",
                                fill=COLORS["warning"], font=("Sans", 8, "bold"))

    def _dimension_line(self, x1: float, y1: float, x2: float, y2: float, label: str) -> None:
        self.canvas.create_line(x1, y1, x2, y2, fill="#344054", width=1)
        if x1 != x2:
            self.canvas.create_line(x1, y1-5, x1, y1+5, fill="#344054")
            self.canvas.create_line(x2, y2-5, x2, y2+5, fill="#344054")
        else:
            self.canvas.create_line(x1-5, y1, x1+5, y1, fill="#344054")
        self.canvas.create_text((x1+x2)/2, y1+12, text=label, font=("Sans", 9), fill="#344054")

    @staticmethod
    def _polar(cx: float, cy: float, radius: float, angle: float) -> tuple[float, float]:
        return cx + math.cos(angle) * radius, cy + math.sin(angle) * radius

    def export_json(self) -> None:
        self._export("json", lambda result: result.to_json())

    def export_csv(self) -> None:
        self._export("csv", lambda result: result.to_csv())

    def _export(self, extension: str, serializer: Callable[[SprocketResult], str]) -> None:
        if not self.result:
            messagebox.showwarning("Noch kein gültiger Entwurf", "Bitte zuerst die Eingaben korrigieren.", parent=self.window)
            return
        path = filedialog.asksaveasfilename(
            parent=self.window,
            title="Maßblatt speichern",
            defaultextension=f".{extension}",
            filetypes=((f"{extension.upper()}-Datei", f"*.{extension}"), ("Alle Dateien", "*.*")),
            initialfile=f"sprocket-{self.result.pin_concept}-{self.result.tooth_count}t.{extension}",
        )
        if not path:
            return
        try:
            with open(path, "w", encoding="utf-8", newline="") as output:
                output.write(serializer(self.result))
        except OSError as exc:
            messagebox.showerror("Export fehlgeschlagen", str(exc), parent=self.window)

    def close(self) -> None:
        if self._recalculate_job:
            self.window.after_cancel(self._recalculate_job)
        if self._draw_job:
            self.window.after_cancel(self._draw_job)
        for variable, trace_id in self._trace_callbacks:
            variable.trace_remove("write", trace_id)
        self._trace_callbacks.clear()
        self.window.destroy()

    def apply_inputs(self, inputs: SprocketInputs) -> None:
        values = {
            self.root_diameter: inputs.root_diameter_mm,
            self.track_width: inputs.track_width_mm,
            self.pin_concept: inputs.pin_concept,
            self.tooth_count: inputs.tooth_count,
            self.tooth_height_mm: inputs.tooth_height_mm,
            self.tooth_root_width_mm: inputs.tooth_root_width_mm,
            self.tooth_tip_width_mm: inputs.tooth_tip_width_mm,
            self.flank_angle_deg: inputs.flank_angle_deg,
            self.eye_outer_diameter_mm: inputs.eye_outer_diameter_mm,
            self.pin_diameter_mm: inputs.pin_diameter_mm,
            self.target_pitch_mm: inputs.target_pitch_mm,
            self.pin_bore_diameter_mm: inputs.pin_bore_diameter_mm,
        }
        for variable, value in values.items():
            variable.set(value)
