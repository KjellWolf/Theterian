package modules

import (
	"errors"
	"fmt"
	"strings"
)

func init() {
	register("debconf", debconfModule{})
	register("dpkg_selections", dpkgSelectionsModule{})
}

var debconfTypes = []string{"", "boolean", "error", "multiselect", "note", "password", "seen", "select", "string", "text", "title"}

// debconfCurrent returns the stored value of a question from debconf-get-selections output.
func debconfCurrent(selections, name, question string) string {
	for _, line := range strings.Split(selections, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 && fields[0] == name && fields[1] == question {
			return strings.Join(fields[3:], " ")
		}
	}
	return ""
}

type debconfModule struct{}

func (debconfModule) Validate(args map[string]any) error {
	if err := requireText(args, "name"); err != nil {
		return err
	}
	if err := requireText(args, "question"); err != nil {
		return err
	}
	if boolean(args, "unseen", false) {
		return errors.New("debconf: unseen wird nicht unterstützt")
	}
	if _, err := choice(args, "vtype", "", debconfTypes...); err != nil {
		return err
	}
	if text(args, "value") != "" && text(args, "vtype") == "" {
		return errors.New("debconf benötigt vtype, wenn value gesetzt wird")
	}
	return nil
}

func (debconfModule) Run(env *Env, args map[string]any) (Result, error) {
	if !programAvailable(env, "debconf-get-selections") {
		return Result{}, errors.New("debconf-get-selections ist auf diesem System nicht verfügbar")
	}
	name, question := text(args, "name"), text(args, "question")
	out, err := run(env, Command{Name: "debconf-get-selections"})
	if _, err := finish("debconf-get-selections", out, err, false); err != nil {
		return Result{}, err
	}
	current := debconfCurrent(out.Stdout, name, question)
	value := text(args, "value")
	data := map[string]any{"current": current}
	if value == "" || current == value {
		return Result{Data: data, Message: "Wert ist bereits gesetzt oder nur abgefragt"}, nil
	}
	if !programAvailable(env, "debconf-set-selections") {
		return Result{}, errors.New("debconf-set-selections ist auf diesem System nicht verfügbar")
	}
	setOut, err := run(env, Command{
		Name:  "debconf-set-selections",
		Stdin: fmt.Sprintf("%s %s %s %s\n", name, question, text(args, "vtype"), value),
	})
	if _, err := finish("debconf-set-selections", setOut, err, true); err != nil {
		return Result{}, err
	}
	data["current"] = value
	return Result{Changed: true, Data: data, Message: "Debconf-Wert gesetzt"}, nil
}

type dpkgSelectionsModule struct{}

func (dpkgSelectionsModule) Validate(args map[string]any) error {
	if err := requireText(args, "name"); err != nil {
		return err
	}
	if text(args, "selection") == "" {
		return errors.New("dpkg_selections benötigt den Parameter selection")
	}
	_, err := choice(args, "selection", "install", "install", "hold", "deinstall", "purge")
	return err
}

func (dpkgSelectionsModule) Run(env *Env, args map[string]any) (Result, error) {
	if !programAvailable(env, "dpkg") {
		return Result{}, errors.New("dpkg ist auf diesem System nicht verfügbar")
	}
	name := text(args, "name")
	selection, err := choice(args, "selection", "install", "install", "hold", "deinstall", "purge")
	if err != nil {
		return Result{}, err
	}
	out, err := run(env, Command{Name: "dpkg", Args: []string{"--get-selections", name}})
	if _, err := finish("dpkg --get-selections", out, err, false); err != nil {
		return Result{}, err
	}
	if fields := strings.Fields(out.Stdout); len(fields) >= 2 && fields[1] == selection {
		return Result{Message: name + " ist bereits " + selection}, nil
	}
	setOut, err := run(env, Command{Name: "dpkg", Args: []string{"--set-selections"}, Stdin: name + " " + selection + "\n"})
	if _, err := finish("dpkg --set-selections", setOut, err, true); err != nil {
		return Result{}, err
	}
	return Result{Changed: true, Message: name + " auf " + selection + " gesetzt"}, nil
}
