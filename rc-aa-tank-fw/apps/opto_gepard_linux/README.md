# OPTO-GEPARD Linux app

## Run

From the repository root, start the graphical console with the configured environment:

```bash
.venv/bin/opto-gepard gui
```

The app can be opened without a Bluetooth connection. Use **Sprocket Designer** to create a conceptual sprocket and track-link design.

## Sprocket designer

Inputs:

- **Basiszylinder Ø**: diameter of the cylindrical tooth-root body. For a 60 mm input, teeth start outside a 60 mm base cylinder.
- **Kettenbreite**: outer design width used to place pins and derive the link plate width.
- **Pinkonzept**: `dual` places two lateral pins per link; `single` places one central pin.
- **Zahnanzahl**: selectable from 8 to 30. The recommendation targets the configured ratio of pin pitch to track width.

Advanced ratios are deliberately editable because a sprocket cannot be fully defined by diameter and track width alone.

### Concept geometry

The tooth profile is a simplified trapezoid. For tooth count $N$, pitch angle is $2\pi/N$. Given the root diameter $d_r$, tooth-height ratio $q$, and $s=\sin(\pi/N)$, the current formula is:

$$
h=\frac{q d_r s}{1-q s}
$$

$$
D_{pcd}=d_r+h
$$

$$
p=D_{pcd}\sin\left(\frac{\pi}{N}\right)
$$

The PCD is the conceptual engagement/pin circle, $h$ is tooth height, and $p$ is pin-center pitch. The outside diameter is $d_r+2h$.

### CAD output

**JSON exportieren** stores every editable input, all calculated dimensions, warnings and the formula version. **CSV exportieren** produces a human-readable dimension list suitable for entering into a CAD parameter table.

The display is a 2D CAD preparation aid, not a finished manufacturing model. It does not infer a central bore, hub thickness, bushing diameter, countersinks, materials, chain clearance, manufacturing tolerances or tooth-root radii. “Leopard-Stil” and “Singlepin” describe conceptual pin layouts, not measured OEM geometry.

## Tests

Run the calculation-only tests from this directory:

```bash
../../.venv/bin/python -m unittest discover -s tests -v
```
