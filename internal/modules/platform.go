package modules

import (
	"fmt"
	"slices"
	"strings"
)

// familyRequirements lists the ansible_os_family values a module needs; unlisted modules run on every family.
var familyRequirements = map[string][]string{
	"apt":               {"Debian"},
	"apt_key":           {"Debian"},
	"apt_repository":    {"Debian"},
	"deb822_repository": {"Debian"},
	"debconf":           {"Debian"},
	"dpkg_selections":   {"Debian"},
	"dnf":               {"RedHat"},
	"dnf5":              {"RedHat"},
	"yum":               {"RedHat"},
	"yum_repository":    {"RedHat"},
	"rpm_key":           {"RedHat", "Suse"},
}

// FamilyRequirement returns the os families a module is restricted to, or nil if it runs everywhere.
func FamilyRequirement(name string) []string {
	if target, ok := aliases[name]; ok {
		name = target
	}
	return familyRequirements[name]
}

// SupportsFamily reports whether a module can run on a host of the given ansible_os_family.
// Hosts with an unknown family are not restricted.
func SupportsFamily(name, family string) bool {
	required := FamilyRequirement(name)
	if len(required) == 0 || family == "" || family == "Unknown" {
		return true
	}
	return slices.Contains(required, family)
}

// Incompatible maps each module that cannot run on the host to the reason shown in the task log.
func Incompatible(names []string, family, osName string) map[string]string {
	result := map[string]string{}
	for _, name := range names {
		if SupportsFamily(name, family) {
			continue
		}
		result[name] = fmt.Sprintf("Modul %s benötigt %s, Host läuft mit %s", name, strings.Join(FamilyRequirement(name), " oder "), osName)
	}
	return result
}
