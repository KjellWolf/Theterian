package modules

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"syscall"
)

var configDeployLock sync.Mutex
var configServicePattern = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.@:-]*$`)

func init() { register("config_deploy", configDeployModule{}) }

type configDeployModule struct{}

func (configDeployModule) Validate(args map[string]any) error {
	path := text(args, "dest")
	if path == "" || !filepath.IsAbs(path) {
		return errors.New("dest must be an absolute path")
	}
	if !has(args, "content") {
		return errors.New("content is required")
	}
	if _, _, err := fileMode(args); err != nil {
		return err
	}
	validator := text(args, "validator")
	if validator != "" && validator != "nginx" && validator != "sshd" {
		return errors.New("validator must be nginx or sshd")
	}
	service := text(args, "service")
	if service != "" && (validator == "" || !configServicePattern.MatchString(service)) {
		return errors.New("service requires a validator and a valid service name")
	}
	return nil
}

func (module configDeployModule) Run(env *Env, args map[string]any) (Result, error) {
	if err := module.Validate(args); err != nil {
		return Result{}, err
	}
	configDeployLock.Lock()
	defer configDeployLock.Unlock()
	path := filepath.Clean(text(args, "dest"))
	info, err := os.Lstat(path)
	exists := err == nil
	if err != nil && !os.IsNotExist(err) {
		return Result{}, err
	}
	if exists && !info.Mode().IsRegular() {
		return Result{}, errors.New("destination must be a regular file, not a symlink")
	}
	previous, _, err := readOptional(path)
	if err != nil {
		return Result{}, err
	}
	mode := os.FileMode(0o644)
	uid, gid := os.Geteuid(), os.Getegid()
	if exists {
		mode = info.Mode().Perm()
		if stat, ok := info.Sys().(*syscall.Stat_t); ok {
			uid, gid = int(stat.Uid), int(stat.Gid)
		}
	}
	oldMode, oldUID, oldGID := mode, uid, gid
	if desired, present, err := fileMode(args); err != nil {
		return Result{}, err
	} else if present {
		mode = desired
	}
	if owner := text(args, "owner"); owner != "" {
		if uid, err = lookupID(owner, false); err != nil {
			return Result{}, err
		}
	}
	if group := text(args, "group"); group != "" {
		if gid, err = lookupID(group, true); err != nil {
			return Result{}, err
		}
	}
	content := raw(args, "content")
	changed := !exists || string(previous) != content || mode != oldMode || uid != oldUID || gid != oldGID
	if !changed {
		return Result{Changed: false}, nil
	}
	if boolean(args, "check", false) {
		return Result{Changed: true, Message: "configuration would change"}, nil
	}
	owner := &syscall.Stat_t{Uid: uint32(uid), Gid: uint32(gid)}
	if err := writeFileAtomic(path, []byte(content), mode, owner); err != nil {
		return Result{}, err
	}
	rollback := func(cause error) (Result, error) {
		var restoreErr error
		if exists {
			restoreErr = writeFileAtomic(path, previous, oldMode, &syscall.Stat_t{Uid: uint32(oldUID), Gid: uint32(oldGID)})
		} else {
			restoreErr = os.Remove(path)
		}
		if restoreErr != nil {
			return Result{}, fmt.Errorf("%w; rollback failed: %v", cause, restoreErr)
		}
		return Result{}, fmt.Errorf("%w; previous configuration restored", cause)
	}
	validator := text(args, "validator")
	if validator != "" {
		if env == nil || env.Runner == nil {
			return rollback(errors.New("configuration validator unavailable"))
		}
		output, runErr := env.Runner.Run(Command{Name: validator, Args: []string{"-t"}})
		if runErr != nil || output.RC != 0 {
			return rollback(fmt.Errorf("configuration validation failed (exit %d): %v", output.RC, runErr))
		}
	}
	if service := text(args, "service"); service != "" {
		output, runErr := env.Runner.Run(Command{Name: "systemctl", Args: []string{"reload", service}})
		if runErr != nil || output.RC != 0 {
			return rollback(fmt.Errorf("service reload failed (exit %d): %v", output.RC, runErr))
		}
	}
	return Result{Changed: true, Message: "configuration deployed"}, nil
}
