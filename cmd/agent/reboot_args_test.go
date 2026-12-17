package main

import "testing"

func TestOptionalStringTreatsAbsentAndNullAsEmpty(t *testing.T) {
	cases := []struct {
		name  string
		value any
		want  string
	}{
		{name: "nil", value: nil, want: ""},
		{name: "string", value: "systemctl is-system-running", want: "systemctl is-system-running"},
		{name: "number", value: 42, want: "42"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := optionalString(tc.value); got != tc.want {
				t.Fatalf("optionalString(%v) = %q, want %q", tc.value, got, tc.want)
			}
		})
	}
}
