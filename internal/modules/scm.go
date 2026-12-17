package modules

import (
	"fmt"
	"path/filepath"
	"strings"
)

func init() {
	register("subversion", subversionModule{})
}

// svnCommand runs one svn invocation and reports failures.
func svnCommand(env *Env, binary string, argv ...string) error {
	out, err := run(env, Command{Name: binary, Args: argv})
	_, err = finish(binary+" "+argv[0], out, err, true)
	return err
}

func svnRevision(env *Env, binary, dest string) (string, error) {
	out, err := run(env, Command{Name: binary, Args: []string{"info", "--show-item", "revision", dest}})
	if _, err := finish(binary+" info", out, err, false); err != nil {
		return "", err
	}
	return strings.TrimSpace(out.Stdout), nil
}

type subversionModule struct{}

func (subversionModule) Validate(args map[string]any) error {
	if err := requireText(args, "repo"); err != nil {
		return err
	}
	return requireText(args, "dest")
}

// Run checks out or updates a working copy; the password is passed as an argument, as in the Ansible module.
func (subversionModule) Run(env *Env, args map[string]any) (Result, error) {
	binary := firstText(args, "executable")
	if binary == "" {
		binary = "svn"
	}
	if !programAvailable(env, binary) {
		return Result{}, fmt.Errorf("%s ist auf diesem System nicht verfügbar", binary)
	}
	repo, dest := text(args, "repo"), text(args, "dest")
	var revision []string
	if rev := text(args, "revision"); rev != "" {
		revision = []string{"-r", rev}
	}
	auth := []string{"--non-interactive"}
	if user := text(args, "username"); user != "" {
		auth = append(auth, "--username", user)
	}
	if password := text(args, "password"); password != "" {
		auth = append(auth, "--password", password)
	}
	if boolean(args, "export", false) {
		if pathExists(dest) {
			return Result{Message: dest + " existiert bereits"}, nil
		}
		argv := append(append([]string{"export"}, revision...), auth...)
		if err := svnCommand(env, binary, append(argv, repo, dest)...); err != nil {
			return Result{}, err
		}
		return Result{Changed: true, Message: "Export abgeschlossen"}, nil
	}
	if !pathExists(filepath.Join(dest, ".svn")) {
		argv := []string{"checkout"}
		if boolean(args, "force", false) {
			argv = append(argv, "--force")
		}
		argv = append(append(argv, revision...), auth...)
		if err := svnCommand(env, binary, append(argv, repo, dest)...); err != nil {
			return Result{}, err
		}
		return Result{Changed: true, Message: "Repository ausgecheckt"}, nil
	}
	if !boolean(args, "update", true) {
		return Result{Message: "Update deaktiviert"}, nil
	}
	before, err := svnRevision(env, binary, dest)
	if err != nil {
		return Result{}, err
	}
	argv := append(append([]string{"update"}, revision...), auth...)
	if err := svnCommand(env, binary, append(argv, dest)...); err != nil {
		return Result{}, err
	}
	after, err := svnRevision(env, binary, dest)
	if err != nil {
		return Result{}, err
	}
	return Result{Changed: before != after, Message: "Revision " + after}, nil
}
