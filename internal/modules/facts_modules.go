package modules

import (
	"errors"
	"fmt"
	"strings"
)

func init() {
	register("service_facts", serviceFactsModule{})
	register("package_facts", packageFactsModule{})
}

// systemctlRows runs a systemctl listing and splits each line into fields.
func systemctlRows(env *Env, args ...string) ([][]string, error) {
	argv := append(args, "--no-legend", "--no-pager", "--plain")
	out, err := run(env, Command{Name: "systemctl", Args: argv})
	if _, err := finish("systemctl "+args[0], out, err, false); err != nil {
		return nil, err
	}
	var rows [][]string
	for _, line := range strings.Split(out.Stdout, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[0] == "●" {
			fields = fields[1:]
		}
		if len(fields) >= 2 {
			rows = append(rows, fields)
		}
	}
	return rows, nil
}

type serviceFactsModule struct{}

func (serviceFactsModule) Validate(map[string]any) error { return nil }

func (serviceFactsModule) Run(env *Env, _ map[string]any) (Result, error) {
	if !programAvailable(env, "systemctl") {
		return Result{}, errors.New("systemctl ist auf diesem System nicht verfügbar")
	}
	units, err := systemctlRows(env, "list-units", "--type=service", "--all")
	if err != nil {
		return Result{}, err
	}
	files, err := systemctlRows(env, "list-unit-files", "--type=service")
	if err != nil {
		return Result{}, err
	}
	services := map[string]any{}
	for _, fields := range units {
		if len(fields) < 4 {
			continue
		}
		state := "stopped"
		switch {
		case fields[2] == "failed":
			state = "failed"
		case fields[3] == "running":
			state = "running"
		}
		services[fields[0]] = map[string]any{"name": fields[0], "state": state, "source": "systemd", "status": "unknown"}
	}
	for _, fields := range files {
		entry, ok := services[fields[0]].(map[string]any)
		if !ok {
			entry = map[string]any{"name": fields[0], "state": "stopped", "source": "systemd"}
			services[fields[0]] = entry
		}
		entry["status"] = fields[1]
	}
	return Result{Facts: map[string]any{"services": services}, Message: fmt.Sprintf("%d Dienste erfasst", len(services))}, nil
}

type packageFactsModule struct{}

func (packageFactsModule) Validate(args map[string]any) error {
	_, err := choice(args, "manager", "auto", "auto", "apt", "rpm")
	return err
}

func (packageFactsModule) Run(env *Env, args map[string]any) (Result, error) {
	manager, err := choice(args, "manager", "auto", "auto", "apt", "rpm")
	if err != nil {
		return Result{}, err
	}
	if manager == "auto" {
		switch {
		case programAvailable(env, "dpkg-query"):
			manager = "apt"
		case programAvailable(env, "rpm"):
			manager = "rpm"
		default:
			return Result{}, errors.New("kein unterstützter Paketmanager gefunden")
		}
	}
	packages := map[string][]any{}
	if manager == "apt" {
		err = aptPackageFacts(env, packages)
	} else {
		err = rpmPackageFacts(env, packages)
	}
	if err != nil {
		return Result{}, err
	}
	return Result{Facts: map[string]any{"packages": packages}, Message: fmt.Sprintf("%d Pakete erfasst", len(packages))}, nil
}

func aptPackageFacts(env *Env, packages map[string][]any) error {
	out, err := run(env, Command{Name: "dpkg-query", Args: []string{"-W", "-f=${db:Status-Abbrev}\t${Package}\t${Version}\t${Architecture}\n"}})
	if _, err := finish("dpkg-query", out, err, false); err != nil {
		return err
	}
	for _, line := range strings.Split(out.Stdout, "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) != 4 || !strings.HasPrefix(fields[0], "ii") {
			continue
		}
		packages[fields[1]] = append(packages[fields[1]], map[string]any{"name": fields[1], "version": fields[2], "arch": fields[3], "source": "apt"})
	}
	return nil
}

func rpmPackageFacts(env *Env, packages map[string][]any) error {
	out, err := run(env, Command{Name: "rpm", Args: []string{"-qa", "--qf", "%{NAME}\t%{VERSION}\t%{RELEASE}\t%{EPOCHNUM}\t%{ARCH}\n"}})
	if _, err := finish("rpm -qa", out, err, false); err != nil {
		return err
	}
	for _, line := range strings.Split(out.Stdout, "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) != 5 {
			continue
		}
		epoch := fields[3]
		if epoch == "(none)" {
			epoch = "0"
		}
		packages[fields[0]] = append(packages[fields[0]], map[string]any{
			"name": fields[0], "version": fields[1], "release": fields[2], "epoch": epoch, "arch": fields[4], "source": "rpm",
		})
	}
	return nil
}
