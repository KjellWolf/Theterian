import json
import math
import unittest

from opto_gepard.sprocket_design import (
    MAX_TEETH,
    MIN_TEETH,
    DesignError,
    FORMULA_VERSION,
    SprocketInputs,
    calculate,
    recommend_tooth_count,
)


class SprocketDesignTests(unittest.TestCase):
    def setUp(self):
        self.inputs = SprocketInputs(
            root_diameter_mm=60.0,
            track_width_mm=40.0,
            tooth_count=14,
            pin_concept="dual",
        )

    def test_60_mm_root_and_tooth_height_relationships(self):
        result = calculate(self.inputs)
        self.assertEqual(result.root_diameter_mm, 60.0)
        self.assertAlmostEqual(
            result.outside_diameter_mm,
            result.root_diameter_mm + 2.0 * result.tooth_height_mm,
        )
        self.assertAlmostEqual(
            result.pitch_circle_diameter_mm,
            result.root_diameter_mm + result.eye_outer_diameter_mm,
        )

    def test_chord_pitch_matches_pitch_circle(self):
        result = calculate(self.inputs)
        expected = result.pitch_circle_diameter_mm * math.sin(math.pi / result.tooth_count)
        self.assertAlmostEqual(result.pin_center_pitch_mm, expected)

    def test_explicit_tooth_height_is_respected(self):
        for tooth_height in (1.0, 5.0, 12.5):
            result = calculate(SprocketInputs(tooth_count=10, tooth_height_mm=tooth_height))
            self.assertAlmostEqual(result.tooth_height_mm, tooth_height)
            self.assertAlmostEqual(result.outside_diameter_mm, 60.0 + 2.0 * tooth_height)

    def test_single_and_dual_pin_positions(self):
        single = calculate(SprocketInputs(pin_concept="single"))
        dual = calculate(SprocketInputs(pin_concept="dual"))
        self.assertEqual(single.link_pin_positions_mm, (0.0,))
        self.assertEqual(len(dual.link_pin_positions_mm), 2)
        self.assertAlmostEqual(dual.link_pin_positions_mm[0], -dual.link_pin_positions_mm[1])
        self.assertEqual(single.pin_concept, "single")

    def test_recommendation_is_valid_and_nearest_target(self):
        recommended = recommend_tooth_count(self.inputs)
        self.assertGreaterEqual(recommended, MIN_TEETH)
        self.assertLessEqual(recommended, MAX_TEETH)
        target = self.inputs.target_pitch_mm
        recommended_error = abs(
            calculate(SprocketInputs(root_diameter_mm=60, track_width_mm=40,
                                     tooth_count=recommended)).pin_center_pitch_mm - target
        )
        for count in range(MIN_TEETH, MAX_TEETH + 1):
            try:
                candidate = calculate(SprocketInputs(root_diameter_mm=60, track_width_mm=40,
                                                     tooth_count=count))
            except DesignError:
                continue
            error = abs(candidate.pin_center_pitch_mm - target)
            self.assertLessEqual(recommended_error, error + 1e-12)

    def test_invalid_inputs_are_rejected(self):
        invalid_inputs = (
            SprocketInputs(root_diameter_mm=0),
            SprocketInputs(track_width_mm=2),
            SprocketInputs(pin_concept="triple"),
            SprocketInputs(tooth_count=MIN_TEETH - 1),
            SprocketInputs(tooth_count=MAX_TEETH + 1),
            SprocketInputs(tooth_height_mm=0.0),
            SprocketInputs(root_diameter_mm=10.0, tooth_height_mm=11.0),
        )
        for inputs in invalid_inputs:
            with self.subTest(inputs=inputs), self.assertRaises(DesignError):
                calculate(inputs)

    def test_warning_is_added_when_not_recommended(self):
        recommendation = recommend_tooth_count(self.inputs)
        result = calculate(SprocketInputs(tooth_count=(MIN_TEETH if recommendation != MIN_TEETH else MIN_TEETH + 1)))
        self.assertTrue(any("Empfohlene Zahnanzahl" in warning for warning in result.warnings))

    def test_export_is_deterministic_and_recreatable(self):
        result = calculate(self.inputs)
        self.assertEqual(result.to_json(), result.to_json())
        payload = json.loads(result.to_json())
        self.assertEqual(payload["formula_version"], FORMULA_VERSION)
        self.assertEqual(payload["root_diameter_mm"], 60.0)
        self.assertIn("assumptions", payload)
        csv_text = result.to_csv()
        self.assertIn("Dimension,Value,Unit", csv_text)
        self.assertIn("Pitch circle diameter (PCD)", csv_text)
        self.assertIn("Input: tooth_height_mm", csv_text)
        self.assertIn("Tooth flank angle from radial", csv_text)
        self.assertIn("Tooth flank length", csv_text)

    def test_trapezoid_dimensions_are_cad_complete(self):
        inputs = SprocketInputs(tooth_height_mm=5.0, tooth_root_width_mm=12.0,
                                tooth_tip_width_mm=7.0, tooth_count=10)
        result = calculate(inputs)
        expected_taper = 5.0 * math.tan(math.radians(15.0))
        self.assertAlmostEqual(result.tooth_side_taper_mm, expected_taper)
        self.assertAlmostEqual(result.tooth_flank_length_mm, math.hypot(5.0, expected_taper))
        self.assertAlmostEqual(result.tooth_flank_angle_from_radial_deg +
                                result.tooth_flank_angle_from_tangent_deg, 90.0)

    def test_single_pin_contact_modes_are_explicit(self):
        at_pin = calculate(SprocketInputs(pin_concept="single", single_pin_contact_mode="pin_center_gap"))
        at_shoe = calculate(SprocketInputs(pin_concept="single", single_pin_contact_mode="shoe_surface",
                                           engagement_width_mm=10.0, engagement_offset_mm=4.0))
        self.assertEqual(at_pin.engagement_interface, "pin center located in tooth gap")
        self.assertEqual(at_shoe.engagement_interface, "tooth engages shoe/contact surface")
        self.assertEqual(at_shoe.engagement_offset_mm, 4.0)

    def test_track_and_sprocket_widths_are_independent(self):
        result = calculate(SprocketInputs(track_width_mm=80.0, sprocket_width_mm=28.0,
                                          tooth_crown_count=2, tooth_crown_width_mm=8.0,
                                          tooth_crown_gap_mm=10.0, engagement_width_mm=8.0))
        self.assertEqual(result.track_width_mm, 80.0)
        self.assertEqual(result.sprocket_width_mm, 28.0)
        self.assertEqual(result.tooth_crown_count, 2)
        self.assertEqual(result.tooth_crown_positions_mm, (-9.0, 9.0))

    def test_pin_stock_and_finished_lengths(self):
        result = calculate(SprocketInputs(track_width_mm=50.0, side_plate_thickness_mm=2.5,
                                          pin_end_allowance_mm=1.0))
        self.assertEqual(result.pin_finished_length_mm, 55.0)
        self.assertEqual(result.pin_stock_length_mm, 57.0)
        with self.assertRaises(DesignError):
            calculate(SprocketInputs(track_width_mm=50.0, side_plate_thickness_mm=2.5,
                                     pin_end_allowance_mm=1.0, pin_stock_length_mm=56.0))


if __name__ == "__main__":
    unittest.main()
