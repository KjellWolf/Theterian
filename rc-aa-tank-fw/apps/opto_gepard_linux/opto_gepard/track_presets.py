"""Historical topology presets for visual CAD concepts.

These presets describe pin/contact/topology patterns only. They intentionally
do not claim authoritative dimensions for a vehicle or track variant.
"""

from dataclasses import dataclass


@dataclass(frozen=True)
class TrackPreset:
    key: str
    era: str
    label: str
    pin_concept: str
    single_pin_contact_mode: str
    crown_count: int
    notes: str


PRESETS = (
    TrackPreset("ww2-panther", "WW2", "Panther · Doppelpin/Klinker-Laschenglied",
                "dual", "pin_center_gap", 2,
                "Doppelpin-/Endverbinder-Topologie; seitliche Zahnringe und mittlere Führung. Maßvariante muss gemessen werden."),
    TrackPreset("ww2-t34", "WW2", "T-34 · Singlepin / Fischgrätglieder",
                "single", "pin_center_gap", 2,
                "Ein Bolzen, Mittel-/Innenführung je Variante; Pinlücke als Eingriffsbezug."),
    TrackPreset("ww2-sherman", "WW2", "Sherman · Single-/Doppelpin je Kettentyp",
                "dual", "pin_center_gap", 2,
                "T41/T51/T66 etc. unterscheiden sich deutlich; Startpunkt ist Doppelpin mit Endverbindern."),
    TrackPreset("cold-leopard1", "Kalter Krieg", "Leopard 1 · Diehl/Doppelpin",
                "dual", "pin_center_gap", 2,
                "Doppelpin-Endverbinder und ersetzbare Laufbeläge; konkrete Diehl-Variante prüfen."),
    TrackPreset("cold-m48", "Kalter Krieg", "M48 · US-Doppelpin/Endverbinder",
                "dual", "pin_center_gap", 2,
                "Doppelpin-Topologie mit zwei seitlichen Endverbindern; T80/T84/T142-Familien variieren."),
    TrackPreset("cold-t72", "Kalter Krieg", "T-72 · RMSh Singlepin",
                "single", "pin_center_gap", 2,
                "Durchgehender Singlepin, mittige Führung, Gummiblöcke; Pinlücken-Eingriff als Konzept."),
    TrackPreset("modern-leopard2", "Modern", "Leopard 2 · Doppelpin/Segmentgummipads",
                "dual", "pin_center_gap", 2,
                "Doppelpin-Endverbinder, seitliche Zahnringe; mehrere Ketten-/Padgenerationen möglich."),
    TrackPreset("modern-merkava", "Modern", "Merkava · Singlepin/Laufflächenkontakt",
                "single", "shoe_surface", 2,
                "Breites Singlepin-Glied; Zahn greift an der innenliegenden Laufflächen-/Laschenzone."),
    TrackPreset("modern-abrams", "Modern", "M1 Abrams · T158 Doppelpin",
                "dual", "pin_center_gap", 2,
                "Doppelpin-Endverbinder mit ersetzbaren Gummipads; T158/T158LL je Variante."),
)


def grouped_presets() -> tuple[tuple[str, tuple[TrackPreset, ...]], ...]:
    eras = tuple(dict.fromkeys(preset.era for preset in PRESETS))
    return tuple((era, tuple(p for p in PRESETS if p.era == era)) for era in eras)
