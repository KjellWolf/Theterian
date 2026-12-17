"""Shared dark theme for the OPTO-GEPARD Tkinter applications."""

from __future__ import annotations

import tkinter as tk
from tkinter import ttk

COLORS = {
    "bg": "#11161d",
    "surface": "#1b232d",
    "surface_alt": "#242f3b",
    "border": "#3b4755",
    "text": "#e6edf5",
    "muted": "#9aa8b5",
    "accent": "#62a8ea",
    "accent_dark": "#1d4f7a",
    "success": "#51c995",
    "warning": "#f2b866",
    "danger": "#f17878",
    "canvas": "#0d1117",
    "input": "#151d26",
}


def apply_dark_theme(root: tk.Misc) -> None:
    style = ttk.Style(root)
    style.theme_use("clam")
    c = COLORS
    base = {
        ".": {"background": c["bg"], "foreground": c["text"], "fieldbackground": c["input"]},
        "TFrame": {"background": c["bg"]},
        "TLabel": {"background": c["bg"], "foreground": c["text"]},
        "TLabelframe": {"background": c["bg"], "foreground": c["text"], "bordercolor": c["border"]},
        "TLabelframe.Label": {"background": c["bg"], "foreground": c["text"]},
        "TButton": {"background": c["surface_alt"], "foreground": c["text"], "bordercolor": c["border"], "lightcolor": c["surface_alt"], "darkcolor": c["surface_alt"], "padding": 5},
        "TEntry": {"fieldbackground": c["input"], "foreground": c["text"], "insertcolor": c["text"], "bordercolor": c["border"]},
        "TCombobox": {"fieldbackground": c["input"], "foreground": c["text"], "background": c["surface_alt"], "arrowcolor": c["text"]},
        "TSpinbox": {"fieldbackground": c["input"], "foreground": c["text"], "bordercolor": c["border"], "arrowcolor": c["text"]},
        "TRadiobutton": {"background": c["bg"], "foreground": c["text"], "indicatorcolor": c["input"]},
        "TCheckbutton": {"background": c["bg"], "foreground": c["text"], "indicatorcolor": c["input"]},
        "TNotebook": {"background": c["bg"], "bordercolor": c["border"]},
        "TNotebook.Tab": {"background": c["surface"], "foreground": c["muted"], "padding": (12, 7)},
        "TPanedwindow": {"background": c["bg"]},
        "TScrollbar": {"background": c["surface_alt"], "troughcolor": c["bg"], "arrowcolor": c["muted"]},
        "Horizontal.TScale": {"background": c["bg"], "troughcolor": c["surface_alt"], "sliderthickness": 15},
    }
    for name, options in base.items():
        style.configure(name, **options)
    style.map("TButton", background=[("active", c["accent_dark"]), ("pressed", c["accent_dark"])])
    style.map("TNotebook.Tab", background=[("selected", c["surface_alt"])], foreground=[("selected", c["text"])])
    style.map("TCombobox", fieldbackground=[("readonly", c["input"])])
    style.configure("Title.TLabel", font=("Sans", 18, "bold"), foreground=c["text"])
    style.configure("Card.TLabelframe", padding=12, background=c["bg"], foreground=c["text"])
    style.configure("Value.TLabel", font=("Monospace", 14, "bold"), foreground=c["accent"])

    root.configure(background=c["bg"])
    root.option_add("*Text.background", c["input"])
    root.option_add("*Text.foreground", c["text"])
    root.option_add("*Text.insertBackground", c["text"])
    root.option_add("*Canvas.background", c["bg"])
    root.option_add("*TCombobox*Listbox.background", c["input"])
    root.option_add("*TCombobox*Listbox.foreground", c["text"])
