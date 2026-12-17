package modules

import (
	"reflect"
	"testing"
)

func TestSupportsFamily(t *testing.T) {
	tests := []struct {
		module, family string
		want           bool
	}{
		{"apt", "Debian", true},
		{"apt", "RedHat", false},
		{"dnf", "Debian", false},
		{"dnf", "RedHat", true},
		{"rpm_key", "Suse", true},
		{"package", "Archlinux", true},
		{"apt", "Unknown", true},
		{"apt", "", true},
	}
	for _, test := range tests {
		if got := SupportsFamily(test.module, test.family); got != test.want {
			t.Errorf("SupportsFamily(%q, %q) = %t, want %t", test.module, test.family, got, test.want)
		}
	}
}

func TestIncompatibleListsOnlyUnsupportedModules(t *testing.T) {
	got := Incompatible([]string{"apt", "dnf", "copy"}, "RedHat", "Fedora 41")
	want := map[string]string{"apt": "Modul apt benötigt Debian, Host läuft mit Fedora 41"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Incompatible = %v, want %v", got, want)
	}
}
