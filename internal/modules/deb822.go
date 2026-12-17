package modules

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func init() {
	register("deb822_repository", deb822RepositoryModule{})
}

func deb822Types(args map[string]any) []string {
	types := list(args, "types")
	if len(types) == 0 {
		return []string{"deb"}
	}
	return types
}

// deb822Stanza renders one repository stanza in the deb822 .sources format.
func deb822Stanza(args map[string]any) string {
	fields := [][2]string{
		{"Types", strings.Join(deb822Types(args), " ")},
		{"URIs", strings.Join(list(args, "uris"), " ")},
		{"Suites", strings.Join(list(args, "suites"), " ")},
	}
	if components := list(args, "components"); len(components) > 0 {
		fields = append(fields, [2]string{"Components", strings.Join(components, " ")})
	}
	if architectures := list(args, "architectures"); len(architectures) > 0 {
		fields = append(fields, [2]string{"Architectures", strings.Join(architectures, " ")})
	}
	if signedBy := text(args, "signed_by"); signedBy != "" {
		fields = append(fields, [2]string{"Signed-By", signedBy})
	}
	if has(args, "trusted") {
		fields = append(fields, [2]string{"Trusted", yesNo(boolean(args, "trusted", false))})
	}
	if !boolean(args, "enabled", true) {
		fields = append(fields, [2]string{"Enabled", "no"})
	}
	var builder strings.Builder
	for _, field := range fields {
		builder.WriteString(field[0] + ": " + field[1] + "\n")
	}
	return builder.String()
}

func yesNo(value bool) string {
	if value {
		return "yes"
	}
	return "no"
}

type deb822RepositoryModule struct{}

func (deb822RepositoryModule) Validate(args map[string]any) error {
	if err := requireText(args, "name"); err != nil {
		return err
	}
	if strings.ContainsAny(text(args, "name"), `/\`) {
		return errors.New("name darf keinen Pfad enthalten")
	}
	state, err := choice(args, "state", "present", "present", "absent")
	if err != nil || state == "absent" {
		return err
	}
	if len(list(args, "uris")) == 0 || len(list(args, "suites")) == 0 {
		return errors.New("deb822_repository benötigt uris und suites")
	}
	for _, repoType := range deb822Types(args) {
		if repoType != "deb" && repoType != "deb-src" {
			return fmt.Errorf("types enthält den ungültigen Wert %q", repoType)
		}
	}
	return nil
}

func (deb822RepositoryModule) Run(env *Env, args map[string]any) (Result, error) {
	state, err := choice(args, "state", "present", "present", "absent")
	if err != nil {
		return Result{}, err
	}
	path := filepath.Join(aptSourcesDir, text(args, "name")+".sources")
	previous, exists, err := readOptional(path)
	if err != nil {
		return Result{}, err
	}
	if state == "absent" {
		if !exists {
			return Result{}, nil
		}
		if err := os.Remove(path); err != nil {
			return Result{}, err
		}
		return Result{Changed: true}, nil
	}
	content := []byte(deb822Stanza(args))
	changed := false
	if !exists || string(previous) != string(content) {
		if err := storeFile(path, previous, exists, content, args); err != nil {
			return Result{}, err
		}
		changed = true
	}
	if changed && boolean(args, "update_cache", true) && programAvailable(env, "apt-get") {
		if _, err := runApt(env, "update"); err != nil {
			return Result{}, err
		}
	}
	return Result{Changed: changed}, nil
}
