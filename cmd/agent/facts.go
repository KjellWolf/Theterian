package main

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"os/user"
	"runtime"
	"strconv"
	"strings"
	"time"

	"thetherian/internal/modules"
)

var distributionNames = map[string]string{
	"debian":        "Debian",
	"ubuntu":        "Ubuntu",
	"rhel":          "RedHat",
	"centos":        "CentOS",
	"rocky":         "Rocky",
	"almalinux":     "AlmaLinux",
	"fedora":        "Fedora",
	"sles":          "SLES",
	"opensuse-leap": "OpenSUSE",
	"arch":          "Archlinux",
	"alpine":        "Alpine",
}

var osFamilies = map[string]string{
	"debian":        "Debian",
	"ubuntu":        "Debian",
	"rhel":          "RedHat",
	"centos":        "RedHat",
	"rocky":         "RedHat",
	"almalinux":     "RedHat",
	"fedora":        "RedHat",
	"sles":          "Suse",
	"opensuse-leap": "Suse",
	"arch":          "Archlinux",
	"alpine":        "Alpine",
}

var packageManagers = []struct{ program, name string }{
	{"apt-get", "apt"},
	{"dnf", "dnf"},
	{"yum", "yum"},
	{"zypper", "zypper"},
	{"pacman", "pacman"},
	{"apk", "apk"},
}

// collectFacts gathers the host facts that playbooks commonly reference.
func collectFacts(runner modules.Runner) map[string]any {
	release := readOSRelease()
	hostname, _ := os.Hostname()
	shortName, _, _ := strings.Cut(hostname, ".")
	family, distribution, version := operatingSystem(release)
	major, _, _ := strings.Cut(version, ".")
	serviceManager := "sysvinit"
	if runner.Has("systemctl") {
		serviceManager = "systemd"
	}
	kernel := readKernel()
	architectureName := architecture(runtime.GOARCH)
	uptime := readUptimeSeconds()
	pythonVersion, pythonExecutable := pythonFacts(runner)
	dateTime := dateTimeFacts(time.Now())
	memory := memoryFacts()
	network := networkFacts()
	mounts := mountFacts()
	users := userFacts()
	virtualizationType, virtualizationRole := virtualizationFacts()
	facts := map[string]any{
		"is_hypervisor":                      false,
		"hostname":                           shortName,
		"fqdn":                               hostname,
		"system":                             "Linux",
		"kernel":                             kernel,
		"architecture":                       architectureName,
		"os_family":                          family,
		"distribution":                       distribution,
		"distribution_version":               version,
		"distribution_major_version":         major,
		"distribution_release":               release["VERSION_CODENAME"],
		"pkg_mgr":                            packageManager(runner),
		"service_mgr":                        serviceManager,
		"uptime_seconds":                     uptime,
		"nodename":                           hostname,
		"machine":                            architectureName,
		"userspace_architecture":             architectureName,
		"userspace_bits":                     userspaceBits(),
		"processor_vcpus":                    runtime.NumCPU(),
		"processor_nproc":                    runtime.NumCPU(),
		"date_time":                          dateTime,
		"memtotal_mb":                        memory["memtotal_mb"],
		"memfree_mb":                         memory["memfree_mb"],
		"swaptotal_mb":                       memory["swaptotal_mb"],
		"swapfree_mb":                        memory["swapfree_mb"],
		"memory_mb":                          memory["memory_mb"],
		"interfaces":                         network["interfaces"],
		"all_ipv4_addresses":                 network["all_ipv4_addresses"],
		"all_ipv6_addresses":                 network["all_ipv6_addresses"],
		"default_ipv4":                       network["default_ipv4"],
		"mounts":                             mounts,
		"users":                              users,
		"virtualization_type":                virtualizationType,
		"virtualization_role":                virtualizationRole,
		"ansible_system":                     "Linux",
		"ansible_os_family":                  family,
		"ansible_distribution":               distribution,
		"ansible_distribution_version":       version,
		"ansible_distribution_major_version": major,
		"ansible_distribution_release":       release["VERSION_CODENAME"],
		"ansible_hostname":                   shortName,
		"ansible_fqdn":                       hostname,
		"ansible_kernel":                     kernel,
		"ansible_architecture":               architectureName,
		"ansible_pkg_mgr":                    packageManager(runner),
		"ansible_service_mgr":                serviceManager,
		"ansible_uptime_seconds":             uptime,
		"ansible_nodename":                   hostname,
		"ansible_machine":                    architectureName,
		"ansible_userspace_architecture":     architectureName,
		"ansible_userspace_bits":             userspaceBits(),
		"ansible_processor_vcpus":            runtime.NumCPU(),
		"ansible_processor_nproc":            runtime.NumCPU(),
		"ansible_date_time":                  dateTime,
		"ansible_memtotal_mb":                memory["memtotal_mb"],
		"ansible_memfree_mb":                 memory["memfree_mb"],
		"ansible_swaptotal_mb":               memory["swaptotal_mb"],
		"ansible_swapfree_mb":                memory["swapfree_mb"],
		"ansible_memory_mb":                  memory["memory_mb"],
		"ansible_interfaces":                 network["interfaces"],
		"ansible_all_ipv4_addresses":         network["all_ipv4_addresses"],
		"ansible_all_ipv6_addresses":         network["all_ipv6_addresses"],
		"ansible_default_ipv4":               network["default_ipv4"],
		"ansible_mounts":                     mounts,
		"ansible_users":                      users,
		"ansible_virtualization_type":        virtualizationType,
		"ansible_virtualization_role":        virtualizationRole,
	}
	for name, value := range network {
		if strings.HasPrefix(name, "interface:") {
			facts["ansible_"+strings.TrimPrefix(name, "interface:")] = value
		}
	}
	if currentUser, err := user.Current(); err == nil {
		facts["user_id"] = currentUser.Username
		facts["user_uid"] = currentUser.Uid
		facts["user_gid"] = currentUser.Gid
		facts["user_dir"] = currentUser.HomeDir
		facts["ansible_user_id"] = currentUser.Username
		facts["ansible_user_uid"] = currentUser.Uid
		facts["ansible_user_gid"] = currentUser.Gid
		facts["ansible_user_dir"] = currentUser.HomeDir
	}
	if pythonVersion != "" {
		facts["python_version"] = pythonVersion
		facts["python"] = map[string]any{"executable": pythonExecutable, "version": pythonVersion}
		facts["ansible_python_version"] = pythonVersion
		facts["ansible_python"] = facts["python"]
	}
	return facts
}

func readUptimeSeconds() int64 {
	content, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0
	}
	value := strings.Fields(string(content))
	if len(value) == 0 {
		return 0
	}
	seconds, err := strconv.ParseFloat(value[0], 64)
	if err != nil || seconds < 0 {
		return 0
	}
	return int64(seconds)
}

func pythonFacts(runner modules.Runner) (string, string) {
	for _, executable := range []string{"python3", "python"} {
		if !runner.Has(executable) {
			continue
		}
		output, err := runner.Run(modules.Command{Name: executable, Args: []string{"--version"}})
		if err != nil {
			continue
		}
		version := strings.TrimSpace(output.Stdout)
		if version == "" {
			version = strings.TrimSpace(output.Stderr)
		}
		version = strings.TrimSpace(strings.TrimPrefix(version, "Python"))
		if version != "" {
			return version, executable
		}
	}
	return "", ""
}

func userspaceBits() int {
	if strconv.IntSize == 64 {
		return 64
	}
	return 32
}

func dateTimeFacts(now time.Time) map[string]string {
	_, offset := now.Zone()
	return map[string]string{
		"date":          now.Format("2006-01-02"),
		"time":          now.Format("15:04:05"),
		"iso8601":       now.Format(time.RFC3339),
		"iso8601_basic": now.Format("20060102T150405-0700"),
		"year":          now.Format("2006"),
		"month":         now.Format("01"),
		"day":           now.Format("02"),
		"hour":          now.Format("15"),
		"minute":        now.Format("04"),
		"second":        now.Format("05"),
		"tz":            now.Format("MST"),
		"tz_offset":     fmt.Sprintf("%+03d%02d", offset/3600, (offset%3600)/60),
		"epoch":         strconv.FormatInt(now.Unix(), 10),
	}
}

// operatingSystem derives the ansible-style family, distribution name and version from os-release values.
func operatingSystem(release map[string]string) (family, distribution, version string) {
	family = osFamilies[release["ID"]]
	for _, id := range strings.Fields(release["ID_LIKE"]) {
		if family != "" {
			break
		}
		family = osFamilies[id]
	}
	if family == "" {
		family = "Unknown"
	}
	distribution = distributionNames[release["ID"]]
	if distribution == "" {
		distribution = release["NAME"]
	}
	return family, distribution, release["VERSION_ID"]
}

func readOSRelease() map[string]string {
	content, err := os.ReadFile("/etc/os-release")
	if err != nil {
		content, _ = os.ReadFile("/usr/lib/os-release")
	}
	values := map[string]string{}
	for _, line := range strings.Split(string(content), "\n") {
		key, value, found := strings.Cut(strings.TrimSpace(line), "=")
		if found {
			values[key] = strings.Trim(value, `"`)
		}
	}
	return values
}

func readKernel() string {
	content, _ := os.ReadFile("/proc/sys/kernel/osrelease")
	return strings.TrimSpace(string(content))
}

func architecture(goarch string) string {
	switch goarch {
	case "amd64":
		return "x86_64"
	case "arm64":
		return "aarch64"
	case "386":
		return "i386"
	}
	return goarch
}

func packageManager(runner modules.Runner) string {
	for _, candidate := range packageManagers {
		if runner.Has(candidate.program) {
			return candidate.name
		}
	}
	return "unknown"
}

func memoryFacts() map[string]any {
	values := map[string]any{"memtotal_mb": 0, "memfree_mb": 0, "swaptotal_mb": 0, "swapfree_mb": 0, "memory_mb": 0}
	content, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return values
	}
	for _, line := range strings.Split(string(content), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		value, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			continue
		}
		megabytes := value / 1024
		switch strings.TrimSuffix(fields[0], ":") {
		case "MemTotal":
			values["memtotal_mb"], values["memory_mb"] = megabytes, megabytes
		case "MemAvailable":
			values["memfree_mb"] = megabytes
		case "SwapTotal":
			values["swaptotal_mb"] = megabytes
		case "SwapFree":
			values["swapfree_mb"] = megabytes
		}
	}
	return values
}

func networkFacts() map[string]any {
	result := map[string]any{
		"interfaces":         []string{},
		"all_ipv4_addresses": []string{},
		"all_ipv6_addresses": []string{},
		"default_ipv4":       map[string]any{},
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		return result
	}
	interfaceNames := make([]string, 0, len(interfaces))
	var ipv4, ipv6 []string
	for _, iface := range interfaces {
		interfaceNames = append(interfaceNames, iface.Name)
		addresses, _ := iface.Addrs()
		var ifaceIPv4, ifaceIPv6 []string
		for _, address := range addresses {
			ip, _, err := net.ParseCIDR(address.String())
			if err != nil {
				continue
			}
			if ip.To4() != nil {
				value := ip.String()
				ipv4 = append(ipv4, value)
				ifaceIPv4 = append(ifaceIPv4, value)
			} else {
				value := ip.String()
				ipv6 = append(ipv6, value)
				ifaceIPv6 = append(ifaceIPv6, value)
			}
		}
		result["interface:"+iface.Name] = map[string]any{
			"device":     iface.Name,
			"macaddress": iface.HardwareAddr.String(),
			"ipv4":       ifaceIPv4,
			"ipv6":       ifaceIPv6,
		}
	}
	result["interfaces"], result["all_ipv4_addresses"], result["all_ipv6_addresses"] = interfaceNames, ipv4, ipv6
	for _, address := range ipv4 {
		if address != "127.0.0.1" {
			result["default_ipv4"] = map[string]any{"address": address}
			break
		}
	}
	return result
}

func mountFacts() []map[string]any {
	content, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return []map[string]any{}
	}
	mounts := []map[string]any{}
	for _, line := range strings.Split(string(content), "\n") {
		fields := strings.Fields(line)
		separator := -1
		for index, field := range fields {
			if field == "-" {
				separator = index
				break
			}
		}
		if separator < 6 || separator+2 >= len(fields) {
			continue
		}
		mounts = append(mounts, map[string]any{
			"mount":   fields[4],
			"fstype":  fields[separator+1],
			"device":  fields[separator+2],
			"options": fields[5],
		})
	}
	return mounts
}

func userFacts() []map[string]any {
	file, err := os.Open("/etc/passwd")
	if err != nil {
		return []map[string]any{}
	}
	defer file.Close()
	users := []map[string]any{}
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Split(scanner.Text(), ":")
		if len(fields) < 7 {
			continue
		}
		uid, _ := strconv.Atoi(fields[2])
		gid, _ := strconv.Atoi(fields[3])
		users = append(users, map[string]any{"name": fields[0], "uid": uid, "gid": gid, "home": fields[5], "shell": fields[6]})
	}
	return users
}

func virtualizationFacts() (string, string) {
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return "docker", "guest"
	}
	if content, err := os.ReadFile("/proc/1/cgroup"); err == nil {
		text := string(content)
		for _, name := range []string{"docker", "containerd", "kubepods", "libpod"} {
			if strings.Contains(text, name) {
				return name, "guest"
			}
		}
	}
	return "none", "host"
}
