package modules

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

func init() {
	register("apt_key", aptKeyModule{})
	register("rpm_key", rpmKeyModule{})
}

var rpmKeyPattern = regexp.MustCompile(`^(?:0x)?([0-9A-Fa-f]{8,40})$`)

// keySourceCount returns how many of data, file and url are set.
func keySourceCount(args map[string]any) int {
	count := 0
	for _, key := range []string{"data", "file", "url"} {
		if text(args, key) != "" {
			count++
		}
	}
	return count
}

// keySource returns the key material from url, file or data.
func keySource(args map[string]any) ([]byte, error) {
	switch {
	case text(args, "url") != "":
		return fetchKey(text(args, "url"))
	case text(args, "file") != "":
		return os.ReadFile(text(args, "file"))
	default:
		return []byte(raw(args, "data")), nil
	}
}

func fetchKey(source string) ([]byte, error) {
	client := &http.Client{Timeout: 30 * time.Second}
	response, err := client.Get(source)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Schlüssel-Download von %s ist mit HTTP %d fehlgeschlagen", source, response.StatusCode)
	}
	return io.ReadAll(io.LimitReader(response.Body, 1<<20))
}

// dearmorKey converts an ASCII-armored key into the binary keyring format used by apt.
func dearmorKey(env *Env, data []byte) ([]byte, error) {
	if !strings.Contains(string(data), "-----BEGIN PGP") {
		return data, nil
	}
	if !programAvailable(env, "gpg") {
		return nil, errors.New("gpg ist auf diesem System nicht verfügbar")
	}
	temporary, err := os.CreateTemp("", "thetherian-key-*")
	if err != nil {
		return nil, err
	}
	temporary.Close()
	defer os.Remove(temporary.Name())
	out, err := run(env, Command{
		Name:  "gpg",
		Args:  []string{"--batch", "--yes", "--dearmor", "--output", temporary.Name()},
		Stdin: string(data),
	})
	if _, err := finish("gpg --dearmor", out, err, false); err != nil {
		return nil, err
	}
	return os.ReadFile(temporary.Name())
}

type aptKeyModule struct{}

func (aptKeyModule) Validate(args map[string]any) error {
	if err := requireText(args, "keyring"); err != nil {
		return err
	}
	if has(args, "keyserver") {
		return errors.New("apt_key: keyserver wird nicht unterstützt; Schlüssel mit url, file oder data angeben")
	}
	state, err := choice(args, "state", "present", "present", "absent")
	if err != nil || state == "absent" {
		return err
	}
	if keySourceCount(args) != 1 {
		return errors.New("apt_key benötigt genau einen Parameter data, file oder url")
	}
	return nil
}

// Run stores the key in a dedicated keyring file; state absent removes that file.
func (aptKeyModule) Run(env *Env, args map[string]any) (Result, error) {
	state, err := choice(args, "state", "present", "present", "absent")
	if err != nil {
		return Result{}, err
	}
	keyring := text(args, "keyring")
	previous, exists, err := readOptional(keyring)
	if err != nil {
		return Result{}, err
	}
	if state == "absent" {
		if !exists {
			return Result{}, nil
		}
		if err := os.Remove(keyring); err != nil {
			return Result{}, err
		}
		return Result{Changed: true, Message: keyring + " entfernt"}, nil
	}
	data, err := keySource(args)
	if err != nil {
		return Result{}, err
	}
	key, err := dearmorKey(env, data)
	if err != nil {
		return Result{}, err
	}
	if exists && string(previous) == string(key) {
		return Result{Message: "Schlüssel ist bereits vorhanden"}, nil
	}
	if err := writeFileAtomic(keyring, key, 0o644, nil); err != nil {
		return Result{}, err
	}
	return Result{Changed: true, Message: "Schlüssel gespeichert"}, nil
}

type rpmKeyModule struct{}

func (rpmKeyModule) Validate(args map[string]any) error {
	if err := requireText(args, "key"); err != nil {
		return err
	}
	state, err := choice(args, "state", "present", "present", "absent")
	if err != nil {
		return err
	}
	if state == "absent" && !rpmKeyPattern.MatchString(text(args, "key")) {
		return errors.New("rpm_key benötigt bei state absent eine Schlüssel-ID aus Hexadezimalzeichen")
	}
	return nil
}

func (rpmKeyModule) Run(env *Env, args map[string]any) (Result, error) {
	if !programAvailable(env, "rpm") {
		return Result{}, errors.New("rpm ist auf diesem System nicht verfügbar")
	}
	state, err := choice(args, "state", "present", "present", "absent")
	if err != nil {
		return Result{}, err
	}
	before, err := rpmPublicKeys(env)
	if err != nil {
		return Result{}, err
	}
	key := text(args, "key")
	if state == "absent" {
		match := rpmKeyPattern.FindStringSubmatch(key)
		if match == nil {
			return Result{}, errors.New("rpm_key: ungültige Schlüssel-ID")
		}
		id := strings.ToLower(match[1])
		if len(id) > 8 {
			id = id[len(id)-8:]
		}
		removed := 0
		for _, entry := range before {
			if !strings.HasPrefix(entry, "gpg-pubkey-"+id+"-") {
				continue
			}
			out, err := run(env, Command{Name: "rpm", Args: []string{"-e", entry}})
			if _, err := finish("rpm -e "+entry, out, err, true); err != nil {
				return Result{}, err
			}
			removed++
		}
		return Result{Changed: removed > 0, Message: fmt.Sprintf("%d Schlüssel entfernt", removed)}, nil
	}
	source := key
	if strings.HasPrefix(key, "http://") || strings.HasPrefix(key, "https://") {
		data, err := fetchKey(key)
		if err != nil {
			return Result{}, err
		}
		temporary, err := os.CreateTemp("", "thetherian-rpm-key-*")
		if err != nil {
			return Result{}, err
		}
		defer os.Remove(temporary.Name())
		if _, err := temporary.Write(data); err != nil {
			temporary.Close()
			return Result{}, err
		}
		if err := temporary.Close(); err != nil {
			return Result{}, err
		}
		source = temporary.Name()
	}
	out, err := run(env, Command{Name: "rpm", Args: []string{"--import", source}})
	if _, err := finish("rpm --import", out, err, false); err != nil {
		return Result{}, err
	}
	after, err := rpmPublicKeys(env)
	if err != nil {
		return Result{}, err
	}
	added := 0
	for _, entry := range after {
		if !oneOf(entry, before...) {
			added++
		}
	}
	return Result{Changed: added > 0, Message: fmt.Sprintf("%d Schlüssel importiert", added)}, nil
}

// rpmPublicKeys lists installed gpg-pubkey entries as name-version-release.
func rpmPublicKeys(env *Env) ([]string, error) {
	out, err := run(env, Command{Name: "rpm", Args: []string{"-qa", "--qf", "%{NAME}-%{VERSION}-%{RELEASE}\n"}})
	if _, err := finish("rpm -qa", out, err, false); err != nil {
		return nil, err
	}
	var keys []string
	for _, line := range strings.Split(out.Stdout, "\n") {
		if strings.HasPrefix(line, "gpg-pubkey-") {
			keys = append(keys, line)
		}
	}
	return keys, nil
}
