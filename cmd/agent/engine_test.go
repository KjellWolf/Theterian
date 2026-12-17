package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"thetherian/internal/modules"
)

// fakeRunner reports only the programs listed and never runs anything.
type fakeRunner struct {
	programs map[string]bool
}

func (f fakeRunner) Has(program string) bool {
	return f.programs[program]
}

func (f fakeRunner) Run(command modules.Command) (modules.Output, error) {
	return modules.Output{}, nil
}

func newTestEngine(t *testing.T) *engine {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(server.Close)
	return &engine{
		configuration: agentConfig{ServerAddress: server.URL, security: &secureAgent{client: server.Client()}},
		task:          taskCommand{ID: "task-1", RunID: "run-1", Name: "test"},
		runner:        fakeRunner{},
		notified:      map[string]bool{},
	}
}

func TestLoopWhenAndAssert(t *testing.T) {
	e := newTestEngine(t)
	err := e.runPlaybook(`
- name: play
  hosts: all
  vars:
    names: [a, b]
  tasks:
    - name: set
      set_fact:
        count: 2
    - name: skipped
      fail:
        msg: nicht ausführen
      when: false
    - name: loop
      debug:
        msg: "{{ item }}"
      loop: "{{ names }}"
      register: out
    - name: check
      assert:
        that:
          - count == 2
`)
	if err != nil {
		t.Fatalf("runPlaybook: %v", err)
	}
}

func TestGatheredUptimeIsAvailableInAnsibleFacts(t *testing.T) {
	e := newTestEngine(t)
	err := e.runPlaybook(`
- name: uptime
  hosts: all
  vars:
    minimum_uptime_before_reboot: 1
  tasks:
    - name: check uptime
      debug:
        msg: "uptime={{ ansible_facts.uptime_seconds }}"
      when: ansible_facts.uptime_seconds | int >= minimum_uptime_before_reboot
`)
	if err != nil {
		t.Fatalf("uptime fact condition failed: %v", err)
	}
}

func TestMissingUptimeThresholdCanUseDefault(t *testing.T) {
	e := newTestEngine(t)
	err := e.runPlaybook(`
- name: uptime default
  hosts: all
  tasks:
    - name: check uptime
      debug:
        msg: "uptime={{ ansible_facts.uptime_seconds }}"
      when: ansible_facts.uptime_seconds | int >= minimum_uptime_before_reboot
`)
	if err != nil {
		t.Fatalf("system uptime threshold failed: %v", err)
	}
	if got := e.vars["minimum_uptime_before_reboot"]; got != defaultMinimumUptimeBeforeReboot {
		t.Fatalf("default uptime threshold = %v, want %d", got, defaultMinimumUptimeBeforeReboot)
	}
}

func TestAssertFailureStopsPlay(t *testing.T) {
	e := newTestEngine(t)
	err := e.runPlaybook(`
- name: play
  hosts: all
  tasks:
    - name: check
      assert:
        that:
          - 1 == 2
`)
	if err == nil {
		t.Fatal("erwartet: Fehler bei fehlgeschlagenem assert")
	}
}

func TestFailureIgnoreErrorsAndFailedWhen(t *testing.T) {
	e := newTestEngine(t)
	err := e.runPlaybook(`
- name: play
  hosts: all
  tasks:
    - name: boom
      fail:
        msg: boom
`)
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("erwartet: Fehler mit 'boom', erhalten: %v", err)
	}

	e = newTestEngine(t)
	if err := e.runPlaybook(`
- name: play
  hosts: all
  tasks:
    - name: boom
      fail:
        msg: boom
      ignore_errors: yes
`); err != nil {
		t.Fatalf("ignore_errors: %v", err)
	}

	e = newTestEngine(t)
	if err := e.runPlaybook(`
- name: play
  hosts: all
  tasks:
    - name: boom
      fail:
        msg: boom
      failed_when: false
`); err != nil {
		t.Fatalf("failed_when: false: %v", err)
	}
}

func TestBlockRescueAlwaysAndHandlers(t *testing.T) {
	dir := t.TempDir()
	rescued := filepath.Join(dir, "rescued")
	always := filepath.Join(dir, "always")
	handled := filepath.Join(dir, "handled")
	e := newTestEngine(t)
	err := e.runPlaybook(fmt.Sprintf(`
- name: play
  hosts: all
  tasks:
    - block:
        - name: boom
          fail:
            msg: boom
      rescue:
        - name: rescue
          copy:
            content: rescued
            dest: "%s"
          notify: handle
      always:
        - name: always
          copy:
            content: always
            dest: "%s"
  handlers:
    - name: handle
      copy:
        content: handled
        dest: "%s"
`, rescued, always, handled))
	if err != nil {
		t.Fatalf("runPlaybook: %v", err)
	}
	for _, path := range []string{rescued, always, handled} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("erwartet Datei %s: %v", path, err)
		}
	}
}

func TestEndPlayStopsWithoutError(t *testing.T) {
	dir := t.TempDir()
	after := filepath.Join(dir, "after")
	e := newTestEngine(t)
	err := e.runPlaybook(fmt.Sprintf(`
- name: play
  hosts: all
  tasks:
    - name: stop
      meta: end_play
    - name: nach stop
      copy:
        content: nach
        dest: "%s"
`, after))
	if err != nil {
		t.Fatalf("runPlaybook: %v", err)
	}
	if _, err := os.Stat(after); err == nil {
		t.Error("end_play: nachfolgende Task wurde ausgeführt")
	}
}

func TestCollectFactsPackageAndServiceManager(t *testing.T) {
	facts := collectFacts(fakeRunner{programs: map[string]bool{"apt-get": true, "systemctl": true}})
	if facts["is_hypervisor"] != false {
		t.Errorf("is_hypervisor = %v, erwartet false", facts["is_hypervisor"])
	}
	if facts["hostname"] == "" || facts["hostname"] != facts["ansible_hostname"] {
		t.Errorf("hostname facts fehlen oder unterscheiden sich: %v", facts)
	}
	if facts["ansible_pkg_mgr"] != "apt" {
		t.Errorf("ansible_pkg_mgr = %v, erwartet apt", facts["ansible_pkg_mgr"])
	}
	if facts["ansible_service_mgr"] != "systemd" {
		t.Errorf("ansible_service_mgr = %v, erwartet systemd", facts["ansible_service_mgr"])
	}
	if uptime, ok := facts["uptime_seconds"].(int64); !ok || uptime <= 0 {
		t.Errorf("uptime_seconds = %v, erwartet positive int64", facts["uptime_seconds"])
	}
	if facts["ansible_uptime_seconds"] != facts["uptime_seconds"] {
		t.Errorf("uptime aliases differ: %v vs %v", facts["ansible_uptime_seconds"], facts["uptime_seconds"])
	}
	if bits := facts["userspace_bits"].(int); bits != 32 && bits != 64 {
		t.Errorf("userspace_bits = %d", bits)
	}
	dateTime, ok := facts["date_time"].(map[string]string)
	if !ok || dateTime["date"] == "" || dateTime["epoch"] == "" {
		t.Errorf("date_time incomplete: %v", facts["date_time"])
	}
	canonical := canonicalFacts(facts)
	if canonical["kernel"] == nil || canonical["uptime_seconds"] == nil || canonical["date_time"] == nil {
		t.Errorf("canonical ansible facts incomplete: %v", canonical)
	}
	if _, exists := canonical["ansible_kernel"]; exists {
		t.Error("canonical ansible facts must not contain prefixed aliases")
	}
}
