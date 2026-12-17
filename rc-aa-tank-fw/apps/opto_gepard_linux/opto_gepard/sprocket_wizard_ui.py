"""Guided sprocket/track-link wizard for incompatible concept choices."""

from __future__ import annotations

import tkinter as tk
from tkinter import filedialog, messagebox, ttk

from .sprocket_design import DesignError, SprocketInputs, calculate
from .theme import COLORS, apply_dark_theme


class SprocketWizardWindow:
    def __init__(self, parent: tk.Misc, open_expert=None, container=None):
        self.window = tk.Toplevel(parent) if container is None else container
        if container is None:
            self.window.title("OPTO-GEPARD – Sprocket-/Ketten-Wizard")
            self.window.geometry("920x760")
            self.window.minsize(820, 640)
            apply_dark_theme(self.window)
        self.open_expert = open_expert
        self.step = 0
        self.result = None

        self.root_diameter = tk.StringVar(value="60")
        self.track_width = tk.StringVar(value="50")
        self.sprocket_width = tk.StringVar(value="28")
        self.pin_concept = tk.StringVar(value="single")
        self.contact_mode = tk.StringVar(value="pin_center_gap")
        self.pin_diameter = tk.StringVar(value="3")
        self.pin_bore = tk.StringVar(value="3.2")
        self.pin_end_allowance = tk.StringVar(value="1")
        self.pin_stock = tk.StringVar(value="0")
        self.eye_diameter = tk.StringVar(value="7.5")
        self.tooth_count = tk.IntVar(value=12)
        self.tooth_height = tk.StringVar(value="5")
        self.tooth_tip_width = tk.StringVar(value="2")
        self.flank_angle = tk.StringVar(value="105")
        self.crown_count = tk.IntVar(value=2)
        self.crown_width = tk.StringVar(value="8")
        self.crown_gap = tk.StringVar(value="12")
        self.engagement_width = tk.StringVar(value="8")
        self.engagement_offset = tk.StringVar(value="0")
        self.status = tk.StringVar(value="")

        self._build()
        self.show_step()

    def _build(self) -> None:
        header = ttk.Frame(self.window, padding=16)
        header.pack(fill="x")
        ttk.Label(header, text="Sprocket-/Ketten-Wizard", style="Title.TLabel").pack(side="left")
        ttk.Button(header, text="Übernehmen & Expertendesigner", command=self.pass_to_expert).pack(side="right")

        self.progress = ttk.Label(self.window, padding=(18, 4), foreground=COLORS["accent"])
        self.progress.pack(fill="x")
        self.page = ttk.Frame(self.window, padding=24)
        self.page.pack(fill="both", expand=True)

        footer = ttk.Frame(self.window, padding=16)
        footer.pack(fill="x", side="bottom")
        self.back_button = ttk.Button(footer, text="Zurück", command=self.back)
        self.back_button.pack(side="left")
        self.next_button = ttk.Button(footer, text="Weiter", command=self.next)
        self.next_button.pack(side="right")
        ttk.Label(footer, textvariable=self.status, foreground=COLORS["warning"], wraplength=620).pack()

    def clear_page(self) -> None:
        for child in self.page.winfo_children():
            child.destroy()

    def title(self, title: str, description: str) -> None:
        ttk.Label(self.page, text=title, font=("Sans", 15, "bold")).pack(anchor="w")
        ttk.Label(self.page, text=description, foreground=COLORS["muted"], wraplength=800,
                  justify="left").pack(anchor="w", pady=(6, 18))

    def fields(self, specs) -> None:
        card = ttk.Labelframe(self.page, text="Werte in Millimeter", style="Card.TLabelframe")
        card.pack(fill="x")
        for label, variable in specs:
            row = ttk.Frame(card)
            row.pack(fill="x", pady=5)
            ttk.Label(row, text=label, width=42).pack(side="left")
            ttk.Entry(row, textvariable=variable).pack(side="right", fill="x", expand=True)

    def show_step(self) -> None:
        self.clear_page()
        pages = (self.page_base, self.page_concept, self.page_pin, self.page_tooth, self.page_review)
        pages[self.step]()
        self.progress.configure(text=f"Schritt {self.step + 1} von {len(pages)}")
        self.back_button.configure(state="disabled" if self.step == 0 else "normal")
        self.next_button.configure(text="Berechnen" if self.step == len(pages)-1 else "Weiter")

    def page_base(self) -> None:
        self.title("1 · Abmessungen", "Kettenbreite und Sprocketbreite werden bewusst getrennt erfasst.")
        self.fields((
            ("Grundkörper-/Zahnfuß-Ø", self.root_diameter),
            ("Kettenbreite außen", self.track_width),
            ("Sprocket-/Zylinderhöhe axial", self.sprocket_width),
        ))
        ttk.Label(self.page, text="Beispiel: Eine breite Kette kann dennoch nur zwei schmale, innenliegende Zahnkränze benötigen.",
                  foreground=COLORS["warning"], wraplength=780).pack(anchor="w", pady=12)

    def page_concept(self) -> None:
        self.title("2 · Gelenk- und Eingriffssystem", "Singlepin kann entweder an der Pinachse oder an einer eigenen Eingriffsfläche der Kette geführt werden.")
        card = ttk.Labelframe(self.page, text="Gelenksystem", style="Card.TLabelframe")
        card.pack(fill="x")
        ttk.Radiobutton(card, text="Singlepin", variable=self.pin_concept, value="single").pack(anchor="w", pady=4)
        ttk.Radiobutton(card, text="Dualpin · Endverbinder zwischen den Pins", variable=self.pin_concept,
                        value="dual").pack(anchor="w", pady=4)
        contact = ttk.Labelframe(self.page, text="Singlepin: Wo greift der Zahn?", style="Card.TLabelframe")
        contact.pack(fill="x", pady=12)
        ttk.Radiobutton(contact, text="Pinmitte in der Zahnlücke · altes Design", variable=self.contact_mode,
                        value="pin_center_gap").pack(anchor="w", pady=5)
        ttk.Radiobutton(contact, text="Zahn greift in die Lauffläche / Kettengliedfläche", variable=self.contact_mode,
                        value="shoe_surface").pack(anchor="w", pady=5)
        self.fields((("Eingriffsbreite", self.engagement_width),
                     ("Axialer Versatz zur Mitte (+/−)", self.engagement_offset)))

    def page_pin(self) -> None:
        self.title("3 · Pin und Rohmaterial", "Der Pindurchmesser dient direkt als Material-/Bohrungsmaß; die Schnittlänge enthält Laschen und Endzugabe.")
        self.fields((
            ("Pindurchmesser / Rundmaterial Ø", self.pin_diameter),
            ("Pin-/Ösenbohrung Ø", self.pin_bore),
            ("Ösen-Außendurchmesser", self.eye_diameter),
            ("Endzugabe je Pinseite", self.pin_end_allowance),
            ("Vorhandene Pinmateriallänge (0 = automatisch)", self.pin_stock),
        ))
        ttk.Button(self.page, text="Pinmaterial automatisch berechnen", command=self.show_pin_preview).pack(anchor="w", pady=10)
        self.pin_preview = ttk.Label(self.page, foreground=COLORS["success"])
        self.pin_preview.pack(anchor="w")

    def page_tooth(self) -> None:
        self.title("4 · Zahn und Zahnkränze", "Die Werte werden unabhängig von Pin und Kettenbreite berechnet; bei Doppelkranz werden beide Positionen ausgegeben.")
        self.fields((
            ("Zahnanzahl", self.tooth_count),
            ("Radiale Zahnhöhe", self.tooth_height),
            ("Zahnkopfbreite", self.tooth_tip_width),
            ("Flankenwinkel", self.flank_angle),
            ("Anzahl Zahnkränze (1/2)", self.crown_count),
            ("Breite je Zahnkranz", self.crown_width),
            ("Abstand zwischen Zahnkränzen", self.crown_gap),
        ))

    def page_review(self) -> None:
        self.title("5 · CAD-Maßblatt", "Prüfe das Eingriffssystem, dann exportiere den vollständigen Parametersatz oder öffne den Expertendesigner.")
        try:
            self.result = calculate(self.current_inputs())
        except (ValueError, DesignError) as exc:
            self.status.set(str(exc))
            return
        self.status.set("Konstruktionswerte berechnet")
        canvas = tk.Text(self.page, height=22, wrap="none", bg=COLORS["input"], fg=COLORS["text"])
        canvas.pack(fill="both", expand=True)
        canvas.insert("1.0", self._review_text())
        canvas.configure(state="disabled")
        buttons = ttk.Frame(self.page)
        buttons.pack(fill="x", pady=(10, 0))
        ttk.Button(buttons, text="JSON", command=lambda: self.export("json")).pack(side="left")
        ttk.Button(buttons, text="CSV", command=lambda: self.export("csv")).pack(side="left", padx=8)

    def _review_text(self) -> str:
        r = self.result
        rows = [
            ("SYSTEM", r.engagement_interface),
            ("Grundkörper Ø", r.root_diameter_mm), ("Außen Ø", r.outside_diameter_mm),
            ("Teilkreis Ø", r.pitch_circle_diameter_mm), ("Zahnanzahl", r.tooth_count),
            ("Pin-zu-Pin / Teilung", r.pin_center_pitch_mm), ("Drift je Zahn", r.pitch_drift_mm),
            ("Sprocketbreite axial", r.sprocket_width_mm), ("Kettenbreite", r.track_width_mm),
            ("Zahnkränze", f"{r.tooth_crown_count} × {r.tooth_crown_width_mm} mm"),
            ("Zahnkranzpositionen", ", ".join(f"{x:+.2f}" for x in r.tooth_crown_positions_mm)),
            ("Eingriffsbreite", r.engagement_width_mm), ("Eingriffsversatz", r.engagement_offset_mm),
            ("Zahnhöhe", r.tooth_height_mm), ("Zahnfußbreite", r.tooth_root_width_mm),
            ("Zahnkopfbreite", r.tooth_tip_width_mm), ("Flanke", r.tooth_flank_length_mm),
            ("Flankenwinkel radial/tangential", f"{r.tooth_flank_angle_from_radial_deg:.2f}° / {r.tooth_flank_angle_from_tangent_deg:.2f}°"),
            ("Pin Ø / Bohrung Ø", f"{r.pin_diameter_mm:.2f} / {r.pin_bore_diameter_mm:.2f}"),
            ("Pin Fertiglänge", r.pin_finished_length_mm), ("Pin Rohmateriallänge", r.pin_stock_length_mm),
            ("Pin Endzugabe je Seite", r.pin_end_allowance_mm),
        ]
        text = ["Maß".ljust(38) + "Wert", "-" * 80]
        for name, value in rows:
            suffix = " mm" if isinstance(value, (float, int)) else ""
            text.append(f"{name:<37} {value}{suffix}")
        if r.warnings:
            text.extend(("", "WARNUNGEN"))
            text.extend(f"• {warning}" for warning in r.warnings)
        return "\n".join(text)

    def current_inputs(self) -> SprocketInputs:
        return SprocketInputs(
            root_diameter_mm=float(self.root_diameter.get()),
            track_width_mm=float(self.track_width.get()),
            sprocket_width_mm=float(self.sprocket_width.get()),
            pin_concept=self.pin_concept.get(),
            single_pin_contact_mode=self.contact_mode.get(),
            eye_outer_diameter_mm=float(self.eye_diameter.get()),
            pin_diameter_mm=float(self.pin_diameter.get()),
            pin_bore_diameter_mm=float(self.pin_bore.get()),
            pin_end_allowance_mm=float(self.pin_end_allowance.get()),
            pin_stock_length_mm=float(self.pin_stock.get()),
            tooth_count=int(self.tooth_count.get()),
            tooth_height_mm=float(self.tooth_height.get()),
            tooth_tip_width_mm=float(self.tooth_tip_width.get()),
            tooth_root_width_mm=float(self.tooth_tip_width.get()) + 2 * float(self.tooth_height.get()) * __import__("math").tan(__import__("math").radians(float(self.flank_angle.get())-90)),
            flank_angle_deg=float(self.flank_angle.get()),
            tooth_crown_count=int(self.crown_count.get()),
            tooth_crown_width_mm=float(self.crown_width.get()),
            tooth_crown_gap_mm=float(self.crown_gap.get()),
            engagement_width_mm=float(self.engagement_width.get()),
            engagement_offset_mm=float(self.engagement_offset.get()),
            shoe_width_mm=float(self.track_width.get()),
        ).validated()

    def show_pin_preview(self) -> None:
        try:
            value = (float(self.track_width.get()) + 2 * float(self.pin_end_allowance.get()) + 5.0)
            self.pin_preview.configure(text=f"Benötigte Rohmateriallänge: {value:.2f} mm inkl. 2 × 2,5 mm Lasche")
        except ValueError:
            self.pin_preview.configure(text="Pin-/Breitenwerte prüfen")

    def next(self) -> None:
        if self.step < 4:
            try:
                if self.step == 0:
                    self.current_inputs()
                self.step += 1
                self.status.set("")
                self.show_step()
            except (ValueError, DesignError) as exc:
                self.status.set(str(exc))
        else:
            self.show_step()

    def back(self) -> None:
        self.step = max(0, self.step - 1)
        self.status.set("")
        self.show_step()

    def pass_to_expert(self) -> None:
        try:
            inputs = self.current_inputs()
        except (ValueError, DesignError) as exc:
            self.status.set(str(exc))
            return
        if self.open_expert:
            self.open_expert(inputs)
        self.window.destroy()

    def export(self, extension: str) -> None:
        if not self.result:
            return
        path = filedialog.asksaveasfilename(parent=self.window, defaultextension=f".{extension}",
                                            initialfile=f"sprocket-wizard-{self.result.pin_concept}.{extension}")
        if not path:
            return
        content = self.result.to_json() if extension == "json" else self.result.to_csv()
        try:
            with open(path, "w", encoding="utf-8") as output:
                output.write(content)
        except OSError as exc:
            messagebox.showerror("Export fehlgeschlagen", str(exc), parent=self.window)
