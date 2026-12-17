"""Parametric concept geometry for a tracked vehicle sprocket and link.

The model deliberately represents a simplified CAD starting point. It does not
claim to reproduce the proprietary geometry of any particular tank track.
All public dimensions are expressed in millimetres unless noted otherwise.
"""

from __future__ import annotations

import csv
import io
import json
import math
from dataclasses import asdict, dataclass, replace
from typing import Any

FORMULA_VERSION = "concept-trapezoid-v1"
MIN_TEETH = 8
MAX_TEETH = 30
PIN_CONCEPTS = ("dual", "single")


class DesignError(ValueError):
    """Raised when an input cannot produce meaningful track geometry."""


@dataclass(frozen=True)
class SprocketInputs:
    root_diameter_mm: float = 60.0
    track_width_mm: float = 40.0
    sprocket_width_mm: float = 40.0
    pin_concept: str = "dual"
    single_pin_contact_mode: str = "pin_center_gap"
    tooth_crown_count: int = 1
    tooth_crown_width_mm: float = 8.0
    tooth_crown_gap_mm: float = 0.0
    engagement_width_mm: float = 8.0
    engagement_offset_mm: float = 0.0
    tooth_count: int = 14
    tooth_height_mm: float = 5.0
    tooth_root_width_mm: float = 12.0
    tooth_tip_width_mm: float = 7.0
    flank_angle_deg: float = 105.0
    eye_outer_diameter_mm: float = 7.5
    pin_diameter_mm: float = 2.8
    target_pitch_mm: float = 20.0
    dual_pin_spread_mm: float = 24.8
    link_overlap_mm: float = 3.2
    link_side_clearance_mm: float = 3.2
    pin_bore_diameter_mm: float = 3.2
    shoe_length_mm: float = 16.0
    shoe_width_mm: float = 40.0
    shoe_thickness_mm: float = 5.0
    side_plate_length_mm: float = 23.0
    side_plate_height_mm: float = 12.0
    side_plate_thickness_mm: float = 2.5
    side_plate_offset_mm: float = 17.0
    guide_tooth_length_mm: float = 12.0
    guide_tooth_width_mm: float = 6.0
    guide_tooth_height_mm: float = 8.0
    pin_end_allowance_mm: float = 1.0
    pin_finished_length_mm: float = 0.0
    pin_stock_length_mm: float = 0.0

    def validated(self) -> "SprocketInputs":
        values = {
            "root_diameter_mm": self.root_diameter_mm,
            "track_width_mm": self.track_width_mm,
            "sprocket_width_mm": self.sprocket_width_mm,
            "tooth_height_mm": self.tooth_height_mm,
            "pin_diameter_mm": self.pin_diameter_mm,
            "target_pitch_mm": self.target_pitch_mm,
            "dual_pin_spread_mm": self.dual_pin_spread_mm,
            "link_overlap_mm": self.link_overlap_mm,
            "link_side_clearance_mm": self.link_side_clearance_mm,
            "pin_bore_diameter_mm": self.pin_bore_diameter_mm,
            "shoe_length_mm": self.shoe_length_mm,
            "shoe_width_mm": self.shoe_width_mm,
            "shoe_thickness_mm": self.shoe_thickness_mm,
            "side_plate_length_mm": self.side_plate_length_mm,
            "side_plate_height_mm": self.side_plate_height_mm,
            "side_plate_thickness_mm": self.side_plate_thickness_mm,
            "side_plate_offset_mm": self.side_plate_offset_mm,
            "guide_tooth_length_mm": self.guide_tooth_length_mm,
            "guide_tooth_width_mm": self.guide_tooth_width_mm,
            "guide_tooth_height_mm": self.guide_tooth_height_mm,
            "tooth_crown_width_mm": self.tooth_crown_width_mm,
            "tooth_crown_gap_mm": self.tooth_crown_gap_mm,
            "engagement_width_mm": self.engagement_width_mm,
            "engagement_offset_mm": self.engagement_offset_mm,
            "pin_end_allowance_mm": self.pin_end_allowance_mm,
            "pin_stock_length_mm": self.pin_stock_length_mm,
        }
        for name, value in values.items():
            if not isinstance(value, (int, float)) or not math.isfinite(value):
                raise DesignError(f"{name} muss eine endliche Zahl sein")
        if self.root_diameter_mm < 5.0 or self.root_diameter_mm > 2000.0:
            raise DesignError("Basiszylinder-Durchmesser muss zwischen 5 und 2000 mm liegen")
        if self.track_width_mm < 3.0 or self.track_width_mm > 2000.0:
            raise DesignError("Kettenbreite muss zwischen 3 und 2000 mm liegen")
        if self.sprocket_width_mm < 3.0 or self.sprocket_width_mm > 2000.0:
            raise DesignError("Sprocket-/Zylinderbreite muss zwischen 3 und 2000 mm liegen")
        if self.pin_concept not in PIN_CONCEPTS:
            raise DesignError("Pinkonzept muss 'dual' oder 'single' sein")
        if not isinstance(self.tooth_count, int) or not MIN_TEETH <= self.tooth_count <= MAX_TEETH:
            raise DesignError(f"Zahnanzahl muss zwischen {MIN_TEETH} und {MAX_TEETH} liegen")
        if self.single_pin_contact_mode not in ("pin_center_gap", "shoe_surface"):
            raise DesignError("Singlepin-Kontaktmodus ist ungültig")
        if self.tooth_crown_count not in (1, 2):
            raise DesignError("Es sind ein oder zwei Zahnkränze erlaubt")
        crown_width = self.tooth_crown_width_mm * self.tooth_crown_count + self.tooth_crown_gap_mm
        if crown_width > self.sprocket_width_mm:
            raise DesignError("Zahnkränze und Abstand passen nicht in die Sprocketbreite")
        if self.engagement_width_mm <= 0 or self.engagement_width_mm > self.track_width_mm:
            raise DesignError("Eingriffsbreite muss innerhalb der Kettenbreite liegen")
        if abs(self.engagement_offset_mm) + self.engagement_width_mm / 2 > self.track_width_mm / 2:
            raise DesignError("Axialer Eingriff liegt außerhalb der Kettenbreite")
        if self.pin_end_allowance_mm < 0:
            raise DesignError("Pin-Endzugabe darf nicht negativ sein")
        required_pin_length = self.track_width_mm + 2.0 * self.side_plate_thickness_mm + 2.0 * self.pin_end_allowance_mm
        if self.pin_stock_length_mm and self.pin_stock_length_mm < required_pin_length:
            raise DesignError(f"Pinmaterial zu kurz: mindestens {required_pin_length:.2f} mm erforderlich")
        if not 0.1 <= self.tooth_height_mm <= self.root_diameter_mm:
            raise DesignError("Zahnhöhe muss zwischen 0,1 mm und dem Basiszylinder-Durchmesser liegen")
        if not 0.5 <= self.pin_diameter_mm < self.pitch_limit_mm:
            raise DesignError("Pindurchmesser muss positiv und kleiner als die maximal mögliche Teilung sein")
        if not 0.0 < self.target_pitch_mm < self.root_diameter_mm * math.pi:
            raise DesignError("Zielteilung muss kleiner als der Umfang des Basiszylinders sein")
        root_radius = self.root_diameter_mm / 2.0
        outside_radius = root_radius + self.tooth_height_mm
        if not 0.1 <= self.tooth_root_width_mm <= 2.0 * root_radius:
            raise DesignError("Zahnfußbreite muss zwischen 0,1 mm und dem Basisdurchmesser liegen")
        if not 0.1 <= self.tooth_tip_width_mm <= 2.0 * outside_radius:
            raise DesignError("Zahnkopfbreite muss positiv und nicht größer als der Außendurchmesser sein")
        if not 90.1 <= self.flank_angle_deg <= 135.0:
            raise DesignError("Flankenwinkel muss zwischen 90,1° und 135° liegen")
        if not 0.0 < self.eye_outer_diameter_mm <= self.track_width_mm:
            raise DesignError("Ösen-Außendurchmesser muss größer 0 und höchstens so groß wie die Kettenbreite sein")
        if not 0.0 <= self.dual_pin_spread_mm <= self.track_width_mm:
            raise DesignError("Dualpin-Abstand muss zwischen 0 und der Kettenbreite liegen")
        if self.link_overlap_mm < 0.0:
            raise DesignError("Gliedüberlappung darf nicht negativ sein")
        if not 0.0 <= self.link_side_clearance_mm < self.track_width_mm / 2.0:
            raise DesignError("Seitliches Spiel muss kleiner als die halbe Kettenbreite sein")
        if not self.pin_diameter_mm < self.pin_bore_diameter_mm <= self.side_plate_height_mm:
            raise DesignError("Pinbohrung muss größer als der Pin und höchstens so groß wie die Laschenhöhe sein")
        if self.shoe_length_mm <= 0 or self.shoe_width_mm <= 0 or self.shoe_thickness_mm <= 0:
            raise DesignError("Laufflächenmaße müssen positiv sein")
        if min(self.side_plate_length_mm, self.side_plate_height_mm, self.side_plate_thickness_mm) <= 0:
            raise DesignError("Seitenlaschenmaße müssen positiv sein")
        if self.side_plate_offset_mm < 0 or self.side_plate_offset_mm > self.track_width_mm / 2.0:
            raise DesignError("Laschenversatz muss zwischen Mitte und Kettenkante liegen")
        if min(self.guide_tooth_length_mm, self.guide_tooth_width_mm, self.guide_tooth_height_mm) <= 0:
            raise DesignError("Führungszahnmaße müssen positiv sein")
        return self

    @property
    def pitch_limit_mm(self) -> float:
        return self.root_diameter_mm * 2.0 + 2.0 * self.tooth_height_mm


@dataclass(frozen=True)
class SprocketResult:
    formula_version: str
    root_diameter_mm: float
    track_width_mm: float
    sprocket_width_mm: float
    pin_concept: str
    single_pin_contact_mode: str
    engagement_interface: str
    tooth_count: int
    recommended_tooth_count: int
    pitch_angle_deg: float
    pitch_circle_diameter_mm: float
    pitch_radius_mm: float
    tooth_height_mm: float
    flank_angle_deg: float
    eye_outer_diameter_mm: float
    outside_diameter_mm: float
    pin_center_pitch_mm: float
    target_pitch_mm: float
    pitch_drift_mm: float
    radial_eye_clearance_mm: float
    pin_diameter_mm: float
    angular_tooth_tip_width_deg: float
    angular_tooth_root_width_deg: float
    tooth_root_width_mm: float
    tooth_tip_width_mm: float
    tooth_flank_length_mm: float
    tooth_flank_angle_from_radial_deg: float
    tooth_flank_angle_from_tangent_deg: float
    tooth_side_taper_mm: float
    tooth_root_gap_angle_deg: float
    tooth_circular_gap_mm: float
    link_length_mm: float
    link_plate_width_mm: float
    pin_bore_diameter_mm: float
    shoe_length_mm: float
    shoe_width_mm: float
    shoe_thickness_mm: float
    side_plate_length_mm: float
    side_plate_height_mm: float
    side_plate_thickness_mm: float
    side_plate_offset_mm: float
    guide_tooth_length_mm: float
    guide_tooth_width_mm: float
    guide_tooth_height_mm: float
    tooth_crown_count: int
    tooth_crown_width_mm: float
    tooth_crown_gap_mm: float
    tooth_crown_positions_mm: tuple[float, ...]
    engagement_width_mm: float
    engagement_offset_mm: float
    pin_end_allowance_mm: float
    pin_finished_length_mm: float
    pin_stock_length_mm: float
    link_pin_positions_mm: tuple[float, ...]
    pin_clearance_mm: float
    warnings: tuple[str, ...]
    assumptions: tuple[tuple[str, float], ...]

    def dimensions(self) -> tuple[tuple[str, float | int | str], ...]:
        return (
            ("Formula version", self.formula_version),
            ("Root diameter", self.root_diameter_mm),
            ("Track width", self.track_width_mm),
            ("Sprocket axial width", self.sprocket_width_mm),
            ("Pin concept", self.pin_concept),
            ("Single-pin contact mode", self.single_pin_contact_mode),
            ("Tooth count", self.tooth_count),
            ("Recommended tooth count", self.recommended_tooth_count),
            ("Pitch angle", self.pitch_angle_deg),
            ("Pitch circle diameter (PCD)", self.pitch_circle_diameter_mm),
            ("Pitch radius", self.pitch_radius_mm),
            ("Tooth height", self.tooth_height_mm),
            ("Flank angle", self.flank_angle_deg),
            ("Eye outer diameter", self.eye_outer_diameter_mm),
            ("Outside diameter", self.outside_diameter_mm),
            ("Pin center pitch", self.pin_center_pitch_mm),
            ("Target pitch", self.target_pitch_mm),
            ("Pitch drift per tooth", self.pitch_drift_mm),
            ("Radial eye clearance", self.radial_eye_clearance_mm),
            ("Pin diameter", self.pin_diameter_mm),
            ("Tooth tip angular width", self.angular_tooth_tip_width_deg),
            ("Tooth root angular width", self.angular_tooth_root_width_deg),
            ("Tooth root width", self.tooth_root_width_mm),
            ("Tooth tip width", self.tooth_tip_width_mm),
            ("Tooth flank length", self.tooth_flank_length_mm),
            ("Tooth flank angle from radial", self.tooth_flank_angle_from_radial_deg),
            ("Tooth flank angle from tangent", self.tooth_flank_angle_from_tangent_deg),
            ("Tooth side taper", self.tooth_side_taper_mm),
            ("Root gap angle", self.tooth_root_gap_angle_deg),
            ("Root circular gap", self.tooth_circular_gap_mm),
            ("Link length", self.link_length_mm),
            ("Link plate width", self.link_plate_width_mm),
            ("Pin bore diameter", self.pin_bore_diameter_mm),
            ("Shoe length", self.shoe_length_mm),
            ("Shoe width", self.shoe_width_mm),
            ("Shoe thickness", self.shoe_thickness_mm),
            ("Side plate length", self.side_plate_length_mm),
            ("Side plate height", self.side_plate_height_mm),
            ("Side plate thickness", self.side_plate_thickness_mm),
            ("Side plate offset", self.side_plate_offset_mm),
            ("Guide tooth length", self.guide_tooth_length_mm),
            ("Guide tooth width", self.guide_tooth_width_mm),
            ("Guide tooth height", self.guide_tooth_height_mm),
             ("Pin clearance", self.pin_clearance_mm),
        )

    def to_dict(self) -> dict[str, Any]:
        data = asdict(self)
        data["units"] = "mm; angles in degrees"
        data["pin_positions_mm"] = list(self.link_pin_positions_mm)
        data["warnings"] = list(self.warnings)
        return data

    def to_json(self) -> str:
        return json.dumps(self.to_dict(), indent=2, ensure_ascii=False, sort_keys=True)

    def to_csv(self) -> str:
        buffer = io.StringIO()
        writer = csv.writer(buffer, lineterminator="\n")
        writer.writerow(("Dimension", "Value", "Unit"))
        for name, value in self.dimensions():
            unit = "deg" if "angle" in name.lower() or "angular" in name.lower() else "mm"
            if isinstance(value, (str, int)) and name != "Pitch angle":
                unit = ""
            writer.writerow((name, value, unit))
        writer.writerow(("Pin positions across link", ", ".join(f"{x:.3f}" for x in self.link_pin_positions_mm), "mm"))
        writer.writerow(("Warnings", " | ".join(self.warnings), ""))
        for name, value in self.assumptions:
            writer.writerow((f"Input: {name}", value, "mm"))
        return buffer.getvalue()


def _solve(inputs: SprocketInputs) -> tuple[float, float, float, float]:
    """Return PCD, tooth height, chord pitch and pitch angle in a closed form."""
    angle = 2.0 * math.pi / inputs.tooth_count
    half_angle_sine = math.sin(angle / 2.0)
    # The chain eye rolls on the root cylinder. Thus pin centers lie at
    # root radius + eye radius, independently of the tooth tip radius.
    tooth_height = inputs.tooth_height_mm
    pcd = inputs.root_diameter_mm + inputs.eye_outer_diameter_mm
    pitch = pcd * half_angle_sine
    return pcd, tooth_height, pitch, angle


def recommend_tooth_count(inputs: SprocketInputs) -> int:
    base = inputs.validated()
    target = base.target_pitch_mm
    candidates = []
    for teeth in range(MIN_TEETH, MAX_TEETH + 1):
        candidate = replace(base, tooth_count=teeth)
        _, _, pitch, _ = _solve(candidate)
        max_root_angle = math.tau / teeth
        root_angle = 2.0 * math.asin(min(candidate.tooth_root_width_mm / candidate.root_diameter_mm, 1.0))
        if root_angle < max_root_angle:
            candidates.append((abs(pitch - target), teeth))
    if not candidates:
        raise DesignError("Zahnfußbreite ist für alle verfügbaren Zahnzahlen zu groß")
    return min(candidates)[1]


def calculate(inputs: SprocketInputs) -> SprocketResult:
    inputs = inputs.validated()
    pcd, tooth_height, pitch, angle = _solve(inputs)
    recommendation = recommend_tooth_count(inputs)
    pin_diameter = inputs.pin_diameter_mm
    pin_clearance = pitch - pin_diameter
    if inputs.pin_concept == "dual":
        spread = inputs.dual_pin_spread_mm
        pin_positions = (-spread / 2.0, spread / 2.0)
        engagement_interface = "dual-pin connector between adjacent teeth"
    else:
        pin_positions = (0.0,)
        engagement_interface = ("pin center located in tooth gap"
                               if inputs.single_pin_contact_mode == "pin_center_gap"
                               else "tooth engages shoe/contact surface")

    link_length = pitch + inputs.link_overlap_mm
    plate_width = inputs.track_width_mm - 2.0 * inputs.link_side_clearance_mm
    root_radius = inputs.root_diameter_mm / 2.0
    outside_radius = root_radius + tooth_height
    included_slope = math.radians(inputs.flank_angle_deg - 90.0)
    derived_root_width = inputs.tooth_tip_width_mm + 2.0 * tooth_height * math.tan(included_slope)
    root_angle = 2.0 * math.asin(min(derived_root_width / (2.0 * root_radius), 1.0))
    tip_angle = 2.0 * math.asin(min(inputs.tooth_tip_width_mm / (2.0 * outside_radius), 1.0))
    flank_length = math.hypot(tooth_height, (derived_root_width - inputs.tooth_tip_width_mm) / 2.0)
    flank_angle_radial = math.degrees(math.atan2((derived_root_width - inputs.tooth_tip_width_mm) / 2.0, tooth_height))
    flank_angle_tangent = 90.0 - flank_angle_radial
    gap_angle = angle - root_angle
    circular_gap = gap_angle * root_radius
    pin_finished_length = inputs.track_width_mm + 2.0 * inputs.side_plate_thickness_mm
    pin_stock_length = inputs.pin_stock_length_mm or pin_finished_length + 2.0 * inputs.pin_end_allowance_mm
    crown_positions: tuple[float, ...]
    if inputs.tooth_crown_count == 1:
        crown_positions = (0.0,)
    else:
        crown_positions = (-(inputs.tooth_crown_width_mm + inputs.tooth_crown_gap_mm) / 2.0,
                           (inputs.tooth_crown_width_mm + inputs.tooth_crown_gap_mm) / 2.0)
    warnings: list[str] = []
    if abs(derived_root_width - inputs.tooth_root_width_mm) > 0.01:
        warnings.append(f"Zahnfußbreite wird aus {inputs.flank_angle_deg:.1f}° zu {derived_root_width:.2f} mm abgeleitet.")
    if root_angle >= angle:
        raise DesignError("Zahnfußbreite ist zu groß für die ausgewählte Zahnanzahl")
    if pin_diameter >= pitch:
        raise DesignError("Pindurchmesser muss kleiner als der Pinmittenabstand sein")

    if pin_clearance <= 0.25 * pitch:
        warnings.append("Großer Pin relativ zur Teilung: Kontaktprofil und Spiel prüfen.")
    if tooth_height < 1.0:
        warnings.append("Sehr kleine Zahnhöhe: Fertigungstoleranzen werden kritisch.")
    if tooth_height > inputs.track_width_mm * 0.35:
        warnings.append("Zahnhöhe ist groß gegenüber der Kettenbreite; Profil überprüfen.")
    if inputs.tooth_count != recommendation:
        warnings.append(f"Empfohlene Zahnanzahl für das gewählte Teilungsziel: {recommendation}.")
    if inputs.pin_concept == "dual" and len(pin_positions) == 2 and spread < 2.0 * pin_diameter:
        warnings.append("Seitlicher Pinabstand ist sehr klein; Dualpin-Anordnung prüfen.")

    return SprocketResult(
        formula_version=FORMULA_VERSION,
        root_diameter_mm=inputs.root_diameter_mm,
        track_width_mm=inputs.track_width_mm,
        sprocket_width_mm=inputs.sprocket_width_mm,
        pin_concept=inputs.pin_concept,
        single_pin_contact_mode=inputs.single_pin_contact_mode,
        engagement_interface=engagement_interface,
        tooth_count=inputs.tooth_count,
        recommended_tooth_count=recommendation,
        pitch_angle_deg=math.degrees(angle),
        pitch_circle_diameter_mm=pcd,
        pitch_radius_mm=pcd / 2.0,
        tooth_height_mm=tooth_height,
        flank_angle_deg=inputs.flank_angle_deg,
        eye_outer_diameter_mm=inputs.eye_outer_diameter_mm,
        outside_diameter_mm=inputs.root_diameter_mm + 2.0 * tooth_height,
        pin_center_pitch_mm=pitch,
        target_pitch_mm=inputs.target_pitch_mm,
        pitch_drift_mm=inputs.target_pitch_mm - pitch,
        radial_eye_clearance_mm=(pcd - inputs.root_diameter_mm - inputs.eye_outer_diameter_mm) / 2.0,
        pin_diameter_mm=pin_diameter,
        angular_tooth_tip_width_deg=math.degrees(tip_angle),
        angular_tooth_root_width_deg=math.degrees(root_angle),
        tooth_root_width_mm=derived_root_width,
        tooth_tip_width_mm=inputs.tooth_tip_width_mm,
        tooth_flank_length_mm=flank_length,
        tooth_flank_angle_from_radial_deg=flank_angle_radial,
        tooth_flank_angle_from_tangent_deg=flank_angle_tangent,
        tooth_side_taper_mm=(derived_root_width - inputs.tooth_tip_width_mm) / 2.0,
        tooth_root_gap_angle_deg=math.degrees(gap_angle),
        tooth_circular_gap_mm=circular_gap,
        link_length_mm=link_length,
        link_plate_width_mm=plate_width,
        pin_bore_diameter_mm=inputs.pin_bore_diameter_mm,
        shoe_length_mm=inputs.shoe_length_mm,
        shoe_width_mm=inputs.shoe_width_mm,
        shoe_thickness_mm=inputs.shoe_thickness_mm,
        side_plate_length_mm=inputs.side_plate_length_mm,
        side_plate_height_mm=inputs.side_plate_height_mm,
        side_plate_thickness_mm=inputs.side_plate_thickness_mm,
        side_plate_offset_mm=inputs.side_plate_offset_mm,
        guide_tooth_length_mm=inputs.guide_tooth_length_mm,
        guide_tooth_width_mm=inputs.guide_tooth_width_mm,
        guide_tooth_height_mm=inputs.guide_tooth_height_mm,
        tooth_crown_count=inputs.tooth_crown_count,
        tooth_crown_width_mm=inputs.tooth_crown_width_mm,
        tooth_crown_gap_mm=inputs.tooth_crown_gap_mm,
        tooth_crown_positions_mm=crown_positions,
        engagement_width_mm=inputs.engagement_width_mm,
        engagement_offset_mm=inputs.engagement_offset_mm,
        pin_end_allowance_mm=inputs.pin_end_allowance_mm,
        pin_finished_length_mm=pin_finished_length,
        pin_stock_length_mm=pin_stock_length,
        link_pin_positions_mm=pin_positions,
        pin_clearance_mm=pin_clearance,
        warnings=tuple(warnings),
        assumptions=(
            ("tooth_height_mm", inputs.tooth_height_mm),
            ("tooth_root_width_mm", inputs.tooth_root_width_mm),
            ("tooth_tip_width_mm", inputs.tooth_tip_width_mm),
            ("flank_angle_deg", inputs.flank_angle_deg),
            ("eye_outer_diameter_mm", inputs.eye_outer_diameter_mm),
            ("pin_diameter_mm", inputs.pin_diameter_mm),
            ("target_pitch_mm", inputs.target_pitch_mm),
            ("dual_pin_spread_mm", inputs.dual_pin_spread_mm),
            ("link_overlap_mm", inputs.link_overlap_mm),
            ("link_side_clearance_mm", inputs.link_side_clearance_mm),
            ("pin_bore_diameter_mm", inputs.pin_bore_diameter_mm),
            ("shoe_length_mm", inputs.shoe_length_mm),
            ("shoe_width_mm", inputs.shoe_width_mm),
            ("shoe_thickness_mm", inputs.shoe_thickness_mm),
            ("side_plate_length_mm", inputs.side_plate_length_mm),
            ("side_plate_height_mm", inputs.side_plate_height_mm),
            ("side_plate_thickness_mm", inputs.side_plate_thickness_mm),
            ("side_plate_offset_mm", inputs.side_plate_offset_mm),
            ("guide_tooth_length_mm", inputs.guide_tooth_length_mm),
            ("guide_tooth_width_mm", inputs.guide_tooth_width_mm),
            ("guide_tooth_height_mm", inputs.guide_tooth_height_mm),
            ("sprocket_width_mm", inputs.sprocket_width_mm),
            ("tooth_crown_count", inputs.tooth_crown_count),
            ("tooth_crown_width_mm", inputs.tooth_crown_width_mm),
            ("tooth_crown_gap_mm", inputs.tooth_crown_gap_mm),
            ("engagement_width_mm", inputs.engagement_width_mm),
            ("engagement_offset_mm", inputs.engagement_offset_mm),
            ("pin_end_allowance_mm", inputs.pin_end_allowance_mm),
            ("pin_stock_length_mm", pin_stock_length),
        ),
    )
