package modules

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func init() {
	register("file", fileModule{})
	register("copy", copyModule{})
	register("template", templateModule{})
	register("lineinfile", lineinfileModule{})
	register("blockinfile", blockinfileModule{})
	register("replace", replaceModule{})
	register("stat", statModule{})
	register("find", findModule{})
	register("slurp", slurpModule{})
	register("tempfile", tempfileModule{})
	register("unarchive", unarchiveModule{})
}

var backrefPattern = regexp.MustCompile(`\\(\d+)`)

// pythonToGoTemplate converts a literal replacement with \1 backreferences into a Go expansion template.
func pythonToGoTemplate(replacement string) string {
	escaped := strings.ReplaceAll(replacement, "$", "$$")
	return backrefPattern.ReplaceAllString(escaped, "$${$1}")
}

func targetPath(args map[string]any) string {
	return firstText(args, "path", "dest", "destfile", "name")
}

func lookupID(name string, group bool) (int, error) {
	if id, err := strconv.Atoi(name); err == nil {
		return id, nil
	}
	if group {
		entry, err := user.LookupGroup(name)
		if err != nil {
			return 0, err
		}
		return strconv.Atoi(entry.Gid)
	}
	entry, err := user.Lookup(name)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(entry.Uid)
}

// applyOwnership sets mode, owner and group on a path and reports whether anything changed.
func applyOwnership(path string, args map[string]any) (bool, error) {
	wantMode, hasMode, err := fileMode(args)
	if err != nil {
		return false, err
	}
	owner := text(args, "owner")
	group := text(args, "group")
	if !hasMode && owner == "" && group == "" {
		return false, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	changed := false
	if hasMode && info.Mode().Perm() != wantMode {
		if err := os.Chmod(path, wantMode); err != nil {
			return false, err
		}
		changed = true
	}
	if owner == "" && group == "" {
		return changed, nil
	}
	uid, gid := -1, -1
	if owner != "" {
		if uid, err = lookupID(owner, false); err != nil {
			return false, err
		}
	}
	if group != "" {
		if gid, err = lookupID(group, true); err != nil {
			return false, err
		}
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if ok && ((uid != -1 && int(stat.Uid) != uid) || (gid != -1 && int(stat.Gid) != gid)) {
		if err := os.Chown(path, uid, gid); err != nil {
			return false, err
		}
		changed = true
	}
	return changed, nil
}

func applyTree(root string, args map[string]any) (bool, error) {
	changed, err := applyOwnership(root, args)
	if err != nil {
		return false, err
	}
	err = filepath.WalkDir(root, func(entry string, _ fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry == root {
			return walkErr
		}
		entryChanged, err := applyOwnership(entry, args)
		changed = changed || entryChanged
		return err
	})
	return changed, err
}

func readOptional(path string) ([]byte, bool, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode, owner *syscall.Stat_t) error {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(directory, ".thetherian-*")
	if err != nil {
		return err
	}
	defer os.Remove(temporary.Name())
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Chmod(perm); err != nil {
		temporary.Close()
		return err
	}
	if owner != nil {
		if err := temporary.Chown(int(owner.Uid), int(owner.Gid)); err != nil {
			temporary.Close()
			return err
		}
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporary.Name(), path)
}

// storeFile writes data to path, keeping a backup of the previous content when requested.
func storeFile(path string, previous []byte, exists bool, data []byte, args map[string]any) error {
	if exists && boolean(args, "backup", false) {
		backup := fmt.Sprintf("%s.%s~", path, time.Now().Format("2006-01-02@15:04:05"))
		if err := os.WriteFile(backup, previous, 0o600); err != nil {
			return err
		}
	}
	perm := os.FileMode(0o644)
	var owner *syscall.Stat_t
	if info, err := os.Stat(path); err == nil {
		perm = info.Mode().Perm()
		if stat, ok := info.Sys().(*syscall.Stat_t); ok {
			owner = stat
		}
	}
	mode, hasMode, err := fileMode(args)
	if err != nil {
		return err
	}
	if hasMode {
		perm = mode
	}
	return writeFileAtomic(path, data, perm, owner)
}

func writeContent(args map[string]any, content string) (Result, error) {
	dest := text(args, "dest")
	previous, exists, err := readOptional(dest)
	if err != nil {
		return Result{}, err
	}
	changed := !exists || (string(previous) != content && boolean(args, "force", true))
	if changed {
		if err := storeFile(dest, previous, exists, []byte(content), args); err != nil {
			return Result{}, err
		}
	}
	attrChanged, err := applyOwnership(dest, args)
	if err != nil {
		return Result{}, err
	}
	return Result{Changed: changed || attrChanged}, nil
}

type fileModule struct{}

func (fileModule) Validate(args map[string]any) error {
	if err := requireText(args, "path", "dest", "destfile", "name"); err != nil {
		return err
	}
	state, err := choice(args, "state", "file", "file", "directory", "link", "hard", "touch", "absent")
	if err != nil {
		return err
	}
	if (state == "link" || state == "hard") && text(args, "src") == "" {
		return errors.New("file mit state link oder hard benötigt src")
	}
	return nil
}

func (fileModule) Run(_ *Env, args map[string]any) (Result, error) {
	path := targetPath(args)
	state, err := choice(args, "state", "file", "file", "directory", "link", "hard", "touch", "absent")
	if err != nil {
		return Result{}, err
	}
	changed := false
	switch state {
	case "absent":
		if _, err := os.Lstat(path); err == nil {
			if err := os.RemoveAll(path); err != nil {
				return Result{}, err
			}
			changed = true
		}
		return Result{Changed: changed}, nil
	case "directory":
		info, err := os.Stat(path)
		switch {
		case os.IsNotExist(err):
			if err := os.MkdirAll(path, 0o755); err != nil {
				return Result{}, err
			}
			changed = true
		case err != nil:
			return Result{}, err
		case !info.IsDir():
			return Result{}, fmt.Errorf("%s ist kein Verzeichnis", path)
		}
	case "file":
		if _, err := os.Stat(path); err != nil {
			return Result{}, fmt.Errorf("%s existiert nicht", path)
		}
	case "touch":
		if _, err := os.Stat(path); os.IsNotExist(err) {
			file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o644)
			if err != nil {
				return Result{}, err
			}
			file.Close()
		} else if err != nil {
			return Result{}, err
		}
		now := time.Now()
		if err := os.Chtimes(path, now, now); err != nil {
			return Result{}, err
		}
		changed = true
	case "link", "hard":
		linked, err := linkPath(path, text(args, "src"), state == "hard")
		if err != nil {
			return Result{}, err
		}
		return Result{Changed: linked}, nil
	}
	var attrChanged bool
	if state == "directory" && boolean(args, "recurse", false) {
		attrChanged, err = applyTree(path, args)
	} else {
		attrChanged, err = applyOwnership(path, args)
	}
	if err != nil {
		return Result{}, err
	}
	return Result{Changed: changed || attrChanged}, nil
}

func linkPath(path, src string, hard bool) (bool, error) {
	if hard {
		source, err := os.Stat(src)
		if err != nil {
			return false, err
		}
		if current, err := os.Stat(path); err == nil && os.SameFile(current, source) {
			return false, nil
		}
	} else if current, err := os.Readlink(path); err == nil && current == src {
		return false, nil
	}
	if _, err := os.Lstat(path); err == nil {
		if err := os.Remove(path); err != nil {
			return false, err
		}
	}
	var err error
	if hard {
		err = os.Link(src, path)
	} else {
		err = os.Symlink(src, path)
	}
	return err == nil, err
}

type copyModule struct{}

func (copyModule) Validate(args map[string]any) error {
	if has(args, "src") {
		return errors.New("copy mit src wird nicht unterstützt; der Inhalt muss mit content übergeben werden")
	}
	if err := requireText(args, "dest"); err != nil {
		return err
	}
	if !has(args, "content") {
		return errors.New("copy benötigt den Parameter content")
	}
	return nil
}

func (copyModule) Run(_ *Env, args map[string]any) (Result, error) {
	return writeContent(args, raw(args, "content"))
}

type templateModule struct{}

func (templateModule) Validate(args map[string]any) error {
	if has(args, "src") {
		return errors.New("template mit src wird nicht unterstützt; der Inhalt muss mit content übergeben werden")
	}
	if err := requireText(args, "dest"); err != nil {
		return err
	}
	if !has(args, "content") {
		return errors.New("template benötigt den Parameter content")
	}
	return nil
}

func (templateModule) Run(_ *Env, args map[string]any) (Result, error) {
	return writeContent(args, raw(args, "content"))
}

type lineinfileModule struct{}

func (lineinfileModule) Validate(args map[string]any) error {
	if err := requireText(args, "path", "dest", "destfile"); err != nil {
		return err
	}
	state, err := choice(args, "state", "present", "present", "absent")
	if err != nil {
		return err
	}
	if state == "present" && !has(args, "line") {
		return errors.New("lineinfile benötigt line bei state present")
	}
	if state == "absent" && !has(args, "line") && !has(args, "regexp") {
		return errors.New("lineinfile benötigt line oder regexp bei state absent")
	}
	if has(args, "insertafter") && has(args, "insertbefore") {
		return errors.New("insertafter und insertbefore dürfen nicht zusammen verwendet werden")
	}
	return validateRegexp(args, "regexp", "insertafter", "insertbefore")
}

func validateRegexp(args map[string]any, keys ...string) error {
	for _, key := range keys {
		expr := text(args, key)
		if expr == "" || expr == "EOF" || expr == "BOF" {
			continue
		}
		if _, err := regexp.Compile(expr); err != nil {
			return fmt.Errorf("%s ist kein gültiger regulärer Ausdruck: %w", key, err)
		}
	}
	return nil
}

func (lineinfileModule) Run(_ *Env, args map[string]any) (Result, error) {
	path := firstText(args, "path", "dest", "destfile")
	data, exists, err := readOptional(path)
	if err != nil {
		return Result{}, err
	}
	state, _ := choice(args, "state", "present", "present", "absent")
	if !exists && !boolean(args, "create", false) {
		if state == "absent" {
			return Result{}, nil
		}
		return Result{}, fmt.Errorf("Datei %s existiert nicht", path)
	}
	content := string(data)
	updated, err := editLines(splitLines(content), args)
	if err != nil {
		return Result{}, err
	}
	newContent := joinLines(updated)
	changed := !exists || newContent != content
	if changed {
		if err := storeFile(path, data, exists, []byte(newContent), args); err != nil {
			return Result{}, err
		}
	}
	attrChanged := false
	if changed || exists {
		attrChanged, err = applyOwnership(path, args)
		if err != nil {
			return Result{}, err
		}
	}
	return Result{Changed: changed || attrChanged}, nil
}

func editLines(lines []string, args map[string]any) ([]string, error) {
	state, _ := choice(args, "state", "present", "present", "absent")
	line := raw(args, "line")
	var pattern *regexp.Regexp
	if expr := text(args, "regexp"); expr != "" {
		compiled, err := regexp.Compile(expr)
		if err != nil {
			return nil, err
		}
		pattern = compiled
	}
	if state == "absent" {
		var kept []string
		for _, current := range lines {
			if (pattern != nil && pattern.MatchString(current)) || (pattern == nil && current == line) {
				continue
			}
			kept = append(kept, current)
		}
		return kept, nil
	}
	if pattern != nil {
		matches := matchingLines(lines, pattern)
		if len(matches) > 0 {
			target := matches[len(matches)-1]
			if boolean(args, "firstmatch", false) {
				target = matches[0]
			}
			result := append([]string{}, lines...)
			if boolean(args, "backrefs", false) {
				location := pattern.FindStringSubmatchIndex(lines[target])
				result[target] = string(pattern.ExpandString(nil, pythonToGoTemplate(line), lines[target], location))
			} else {
				result[target] = line
			}
			return result, nil
		}
		if boolean(args, "backrefs", false) {
			return lines, nil
		}
	} else if containsLine(lines, line) {
		return lines, nil
	}
	return insertAt(lines, positionFor(lines, args), line), nil
}

func positionFor(lines []string, args map[string]any) int {
	if before := text(args, "insertbefore"); before == "BOF" {
		return 0
	} else if before != "" {
		if found := lastMatch(lines, before); found >= 0 {
			return found
		}
		return len(lines)
	}
	if after := text(args, "insertafter"); after != "" && after != "EOF" {
		if found := lastMatch(lines, after); found >= 0 {
			return found + 1
		}
	}
	return len(lines)
}

func insertAt(lines []string, position int, items ...string) []string {
	result := make([]string, 0, len(lines)+len(items))
	result = append(result, lines[:position]...)
	result = append(result, items...)
	return append(result, lines[position:]...)
}

func matchingLines(lines []string, pattern *regexp.Regexp) []int {
	var matches []int
	if pattern == nil {
		return matches
	}
	for index, line := range lines {
		if pattern.MatchString(line) {
			matches = append(matches, index)
		}
	}
	return matches
}

func lastMatch(lines []string, expr string) int {
	pattern, err := regexp.Compile(expr)
	if err != nil {
		return -1
	}
	for index := len(lines) - 1; index >= 0; index-- {
		if pattern.MatchString(lines[index]) {
			return index
		}
	}
	return -1
}

func containsLine(lines []string, line string) bool {
	for _, current := range lines {
		if current == line {
			return true
		}
	}
	return false
}

func splitLines(content string) []string {
	if content == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(content, "\n"), "\n")
}

func joinLines(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

type blockinfileModule struct{}

func (blockinfileModule) Validate(args map[string]any) error {
	if err := requireText(args, "path", "dest", "destfile"); err != nil {
		return err
	}
	if _, err := choice(args, "state", "present", "present", "absent"); err != nil {
		return err
	}
	if has(args, "insertafter") && has(args, "insertbefore") {
		return errors.New("insertafter und insertbefore dürfen nicht zusammen verwendet werden")
	}
	return validateRegexp(args, "insertafter", "insertbefore")
}

func (blockinfileModule) Run(_ *Env, args map[string]any) (Result, error) {
	path := firstText(args, "path", "dest", "destfile")
	data, exists, err := readOptional(path)
	if err != nil {
		return Result{}, err
	}
	state, _ := choice(args, "state", "present", "present", "absent")
	if !exists && !boolean(args, "create", false) {
		if state == "absent" {
			return Result{}, nil
		}
		return Result{}, fmt.Errorf("Datei %s existiert nicht", path)
	}
	marker := "# {mark} ANSIBLE MANAGED BLOCK"
	if has(args, "marker") {
		marker = raw(args, "marker")
	}
	begin := strings.ReplaceAll(marker, "{mark}", "BEGIN")
	if has(args, "marker_begin") {
		begin = strings.ReplaceAll(marker, "{mark}", text(args, "marker_begin"))
	}
	end := strings.ReplaceAll(marker, "{mark}", "END")
	if has(args, "marker_end") {
		end = strings.ReplaceAll(marker, "{mark}", text(args, "marker_end"))
	}
	lines := splitLines(string(data))
	start, finish := findBlock(lines, begin, end)
	var updated []string
	switch {
	case state == "absent" && start >= 0:
		updated = append(append([]string{}, lines[:start]...), lines[finish+1:]...)
	case state == "absent":
		updated = lines
	case start >= 0:
		section := append(append([]string{begin}, splitLines(raw(args, "block"))...), end)
		updated = append(append(append([]string{}, lines[:start]...), section...), lines[finish+1:]...)
	default:
		section := append(append([]string{begin}, splitLines(raw(args, "block"))...), end)
		updated = insertAt(lines, positionFor(lines, args), section...)
	}
	newContent := joinLines(updated)
	changed := !exists || newContent != string(data)
	if changed {
		if err := storeFile(path, data, exists, []byte(newContent), args); err != nil {
			return Result{}, err
		}
	}
	attrChanged := false
	if changed || exists {
		attrChanged, err = applyOwnership(path, args)
		if err != nil {
			return Result{}, err
		}
	}
	return Result{Changed: changed || attrChanged}, nil
}

func findBlock(lines []string, begin, end string) (int, int) {
	start := -1
	for index, line := range lines {
		if start < 0 && line == begin {
			start = index
			continue
		}
		if start >= 0 && line == end {
			return start, index
		}
	}
	return -1, -1
}

type replaceModule struct{}

func (replaceModule) Validate(args map[string]any) error {
	if err := requireText(args, "path", "dest", "destfile"); err != nil {
		return err
	}
	if !has(args, "regexp") {
		return errors.New("replace benötigt den Parameter regexp")
	}
	if has(args, "before") || has(args, "after") {
		return errors.New("replace mit before oder after wird nicht unterstützt")
	}
	return validateRegexp(args, "regexp")
}

func (replaceModule) Run(_ *Env, args map[string]any) (Result, error) {
	path := firstText(args, "path", "dest", "destfile")
	data, exists, err := readOptional(path)
	if err != nil {
		return Result{}, err
	}
	if !exists {
		return Result{}, fmt.Errorf("Datei %s existiert nicht", path)
	}
	pattern, err := regexp.Compile(text(args, "regexp"))
	if err != nil {
		return Result{}, err
	}
	updated := pattern.ReplaceAll(data, []byte(pythonToGoTemplate(raw(args, "replace"))))
	changed := !bytes.Equal(updated, data)
	if changed {
		if err := storeFile(path, data, true, updated, args); err != nil {
			return Result{}, err
		}
	}
	attrChanged, err := applyOwnership(path, args)
	if err != nil {
		return Result{}, err
	}
	return Result{Changed: changed || attrChanged}, nil
}

type statModule struct{}

func (statModule) Validate(args map[string]any) error {
	return requireText(args, "path")
}

func (statModule) Run(_ *Env, args map[string]any) (Result, error) {
	path := text(args, "path")
	var info fs.FileInfo
	var err error
	if boolean(args, "follow", false) {
		info, err = os.Stat(path)
	} else {
		info, err = os.Lstat(path)
	}
	stat := map[string]any{"path": path, "exists": false}
	if os.IsNotExist(err) {
		return Result{Data: map[string]any{"stat": stat}}, nil
	}
	if err != nil {
		return Result{}, err
	}
	stat["exists"] = true
	stat["isdir"] = info.IsDir()
	stat["isreg"] = info.Mode().IsRegular()
	stat["islnk"] = info.Mode()&fs.ModeSymlink != 0
	stat["size"] = info.Size()
	stat["mode"] = fmt.Sprintf("%04o", info.Mode().Perm())
	stat["mtime"] = float64(info.ModTime().Unix())
	if sys, ok := info.Sys().(*syscall.Stat_t); ok {
		stat["uid"] = int(sys.Uid)
		stat["gid"] = int(sys.Gid)
	}
	if info.Mode().IsRegular() && boolean(args, "get_checksum", true) {
		data, err := os.ReadFile(path)
		if err != nil {
			return Result{}, err
		}
		algorithm := firstText(args, "checksum_algorithm")
		if algorithm == "" {
			algorithm = "sha1"
		}
		sum, err := digest(algorithm, data)
		if err != nil {
			return Result{}, err
		}
		stat["checksum"] = sum
	}
	return Result{Data: map[string]any{"stat": stat}}, nil
}

type findModule struct{}

func (findModule) Validate(args map[string]any) error {
	if !has(args, "paths") {
		return errors.New("find benötigt den Parameter paths")
	}
	if _, err := choice(args, "file_type", "file", "file", "directory", "any"); err != nil {
		return err
	}
	return nil
}

func (findModule) Run(_ *Env, args map[string]any) (Result, error) {
	roots := list(args, "paths")
	patterns := list(args, "patterns")
	if len(patterns) == 0 {
		patterns = []string{"*"}
	}
	fileType, err := choice(args, "file_type", "file", "file", "directory", "any")
	if err != nil {
		return Result{}, err
	}
	recurse := boolean(args, "recurse", false)
	hidden := boolean(args, "hidden", false)
	files := []any{}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(current string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil || current == root {
				return nil
			}
			if !hidden && strings.HasPrefix(entry.Name(), ".") {
				if entry.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			matched := false
			for _, pattern := range patterns {
				if ok, _ := filepath.Match(pattern, entry.Name()); ok {
					matched = true
				}
			}
			typeMatches := fileType == "any" || (fileType == "directory") == entry.IsDir()
			if matched && typeMatches {
				if info, err := entry.Info(); err == nil {
					files = append(files, map[string]any{
						"path":  current,
						"size":  info.Size(),
						"mode":  fmt.Sprintf("%04o", info.Mode().Perm()),
						"mtime": float64(info.ModTime().Unix()),
						"isdir": entry.IsDir(),
					})
				}
			}
			if entry.IsDir() && !recurse {
				return fs.SkipDir
			}
			return nil
		})
		if err != nil {
			return Result{}, err
		}
	}
	return Result{Data: map[string]any{"files": files, "matched": len(files), "examined": len(roots)}}, nil
}

type slurpModule struct{}

func (slurpModule) Validate(args map[string]any) error {
	return requireText(args, "src")
}

func (slurpModule) Run(_ *Env, args map[string]any) (Result, error) {
	source := text(args, "src")
	data, err := os.ReadFile(source)
	if err != nil {
		return Result{}, err
	}
	return Result{Data: map[string]any{
		"content":  base64.StdEncoding.EncodeToString(data),
		"source":   source,
		"encoding": "base64",
	}}, nil
}

type tempfileModule struct{}

func (tempfileModule) Validate(args map[string]any) error {
	_, err := choice(args, "state", "file", "file", "directory")
	return err
}

func (tempfileModule) Run(_ *Env, args map[string]any) (Result, error) {
	state, err := choice(args, "state", "file", "file", "directory")
	if err != nil {
		return Result{}, err
	}
	directory := text(args, "path")
	if directory == "" {
		directory = os.TempDir()
	}
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return Result{}, err
	}
	prefix := "ansible."
	if has(args, "prefix") {
		prefix = raw(args, "prefix")
	}
	pattern := prefix + "*" + raw(args, "suffix")
	var created string
	if state == "directory" {
		created, err = os.MkdirTemp(directory, pattern)
	} else {
		var file *os.File
		file, err = os.CreateTemp(directory, pattern)
		if err == nil {
			created = file.Name()
			err = file.Close()
		}
	}
	if err != nil {
		return Result{}, err
	}
	return Result{Changed: true, Data: map[string]any{"path": created}}, nil
}

type unarchiveModule struct{}

func (unarchiveModule) Validate(args map[string]any) error {
	if err := requireText(args, "src"); err != nil {
		return err
	}
	if err := requireText(args, "dest"); err != nil {
		return err
	}
	if !boolean(args, "remote_src", false) {
		return errors.New("unarchive benötigt remote_src: yes, da die Quelle auf dem Agenten liegt")
	}
	return nil
}

func (unarchiveModule) Run(_ *Env, args map[string]any) (Result, error) {
	if creates := text(args, "creates"); creates != "" {
		if _, err := os.Stat(creates); err == nil {
			return Result{Skipped: true, Message: fmt.Sprintf("%s existiert bereits", creates)}, nil
		}
	}
	source := text(args, "src")
	destination := text(args, "dest")
	if err := os.MkdirAll(destination, 0o755); err != nil {
		return Result{}, err
	}
	if err := extractArchive(source, destination); err != nil {
		return Result{}, err
	}
	return Result{Changed: true, Message: "Archiv entpackt"}, nil
}

func extractArchive(source, destination string) error {
	if strings.HasSuffix(strings.ToLower(source), ".zip") {
		return extractZip(source, destination)
	}
	file, err := os.Open(source)
	if err != nil {
		return err
	}
	defer file.Close()
	magic := make([]byte, 2)
	if _, err := io.ReadFull(file, magic); err != nil {
		return err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if magic[0] == 'P' && magic[1] == 'K' {
		return extractZip(source, destination)
	}
	var reader io.Reader = file
	if magic[0] == 0x1f && magic[1] == 0x8b {
		gz, err := gzip.NewReader(file)
		if err != nil {
			return err
		}
		defer gz.Close()
		reader = gz
	}
	return extractTar(reader, destination)
}

func extractTar(reader io.Reader, destination string) error {
	tarReader := tar.NewReader(reader)
	for {
		header, err := tarReader.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		target, err := safeJoin(destination, header.Name)
		if err != nil {
			return err
		}
		perm := header.FileInfo().Mode().Perm()
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, perm); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := writeStream(target, perm, tarReader); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			os.Remove(target)
			if err := os.Symlink(header.Linkname, target); err != nil {
				return err
			}
		}
	}
}

func extractZip(source, destination string) error {
	reader, err := zip.OpenReader(source)
	if err != nil {
		return err
	}
	defer reader.Close()
	for _, entry := range reader.File {
		target, err := safeJoin(destination, entry.Name)
		if err != nil {
			return err
		}
		if entry.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		content, err := entry.Open()
		if err != nil {
			return err
		}
		err = writeStream(target, entry.Mode().Perm(), content)
		content.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func writeStream(target string, perm os.FileMode, source io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	if perm == 0 {
		perm = 0o644
	}
	file, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(file, source); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

func safeJoin(destination, name string) (string, error) {
	base := filepath.Clean(destination)
	target := filepath.Join(base, name)
	if target != base && !strings.HasPrefix(target, base+string(os.PathSeparator)) {
		return "", fmt.Errorf("Archivpfad %q liegt außerhalb des Ziels", name)
	}
	return target, nil
}
