package playbook

import (
	"reflect"
	"testing"
)

func TestModulesCollectsBlockHandlersAndRescue(t *testing.T) {
	plays, err := Parse(`
- name: play
  hosts: all
  tasks:
    - name: plain
      debug:
        msg: hi
    - name: block
      block:
        - name: inner
          apt:
            name: curl
      rescue:
        - name: rescued
          dnf:
            name: curl
  handlers:
    - name: handler
      systemd:
        name: sshd
`)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	got := Modules(plays)
	want := []string{"apt", "debug", "dnf", "systemd"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Modules = %v, want %v", got, want)
	}
}
