"""Combined wizard/expert workspace with one persistent preview."""

from __future__ import annotations

import tkinter as tk
from tkinter import ttk

from .sprocket_design import SprocketInputs
from .sprocket_designer_ui import SprocketDesignerWindow
from .sprocket_wizard_ui import SprocketWizardWindow
from .theme import COLORS, apply_dark_theme


class SprocketWorkspace:
    """Designer and wizard tabs sharing one expert preview state."""

    def __init__(self, parent: tk.Misc, initial_inputs: SprocketInputs | None = None):
        self.window = tk.Toplevel(parent)
        self.window.title("OPTO-GEPARD – Sprocket & Kettenwerk")
        self.window.geometry("1320x860")
        self.window.minsize(1080, 720)
        apply_dark_theme(self.window)

        self.notebook = ttk.Notebook(self.window)
        self.notebook.pack(fill="both", expand=True)
        self.wizard_tab = ttk.Frame(self.notebook)
        self.expert_tab = ttk.Frame(self.notebook)
        self.notebook.add(self.wizard_tab, text="Wizard")
        self.notebook.add(self.expert_tab, text="Expertendesigner")

        self.expert = SprocketDesignerWindow(self.window, initial_inputs=initial_inputs, container=self.expert_tab)
        self.wizard = SprocketWizardWindow(self.window, self.apply_wizard, container=self.wizard_tab)

        self.notebook.select(self.wizard_tab)
        self.window.protocol("WM_DELETE_WINDOW", self.window.destroy)

    def apply_wizard(self, inputs: SprocketInputs) -> None:
        self.expert.apply_inputs(inputs)
        self.expert.recalculate()
        self.notebook.select(self.expert_tab)
