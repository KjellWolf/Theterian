package playbook

import (
	"strings"
	"testing"
)

func TestValidateAcceptsSupportedPlaybooks(t *testing.T) {
	playbooks := map[string]string{
		"fqcn and free-form": "- hosts: all\n  tasks:\n    - name: Hello\n      ansible.builtin.shell: echo hello\n",
		"apt cache update":   "- hosts: all\n  tasks:\n    - name: Update\n      apt:\n        update_cache: true\n        upgrade: dist\n",
		"copy with content":  "- hosts: all\n  tasks:\n    - copy:\n        content: 'a {{ b }}'\n        dest: /tmp/a\n",
		"block rescue":       "- hosts: all\n  tasks:\n    - block:\n        - command: /bin/false\n      rescue:\n        - debug: msg=failed\n      always:\n        - ping:\n",
		"handlers":           "- hosts: all\n  tasks:\n    - copy:\n        content: x\n        dest: /tmp/x\n      notify: restart app\n  handlers:\n    - name: restart app\n      systemd:\n        name: app\n        state: restarted\n",
		"loop":               "- hosts: all\n  vars:\n    pkgs: [curl, git]\n  tasks:\n    - apt:\n        name: '{{ item }}'\n        state: present\n      loop: '{{ pkgs }}'\n",
		"register and when":  "- hosts: all\n  tasks:\n    - command: id -u\n      register: uid\n      changed_when: false\n    - debug:\n        msg: root\n      when: uid.stdout == '0'\n",
		"plain task list":    "- ping:\n- setup:\n",
	}
	for name, content := range playbooks {
		if err := Validate(content); err != nil {
			t.Errorf("%s: expected valid playbook, got %v", name, err)
		}
	}
}

func TestValidateRejectsUnsupportedContent(t *testing.T) {
	cases := map[string]string{
		"community module":  "- hosts: all\n  tasks:\n    - community.general.ini_file:\n        path: /tmp/x\n",
		"posix module":      "- hosts: all\n  tasks:\n    - ansible.posix.sysctl:\n        name: x\n",
		"include_tasks":     "- hosts: all\n  tasks:\n    - include_tasks: other.yml\n",
		"import_tasks":      "- hosts: all\n  tasks:\n    - import_tasks: other.yml\n",
		"roles":             "- hosts: all\n  roles:\n    - web\n",
		"delegate_to":       "- hosts: all\n  tasks:\n    - ping:\n      delegate_to: other\n",
		"copy with src":     "- hosts: all\n  tasks:\n    - copy:\n        src: a\n        dest: b\n",
		"unknown handler":   "- hosts: all\n  tasks:\n    - ping:\n      notify: missing\n",
		"two modules":       "- hosts: all\n  tasks:\n    - ping:\n      setup:\n",
		"empty apt":         "- hosts: all\n  tasks:\n    - apt:\n        state: present\n",
		"bad when":          "- hosts: all\n  tasks:\n    - ping:\n      when: a ==\n",
		"jinja block":       "- hosts: all\n  tasks:\n    - template:\n        content: '{% if x %}y{% endif %}'\n        dest: /tmp/x\n",
		"with_dict":         "- hosts: all\n  tasks:\n    - debug: msg=x\n      with_dict: '{{ d }}'\n",
		"block with module": "- hosts: all\n  tasks:\n    - block:\n        - ping:\n      ping:\n",
		"empty playbook":    "",
	}
	for name, content := range cases {
		if err := Validate(content); err == nil {
			t.Errorf("%s: expected rejection", name)
		}
	}
}

func TestValidateErrorNamesCollection(t *testing.T) {
	err := Validate("- hosts: all\n  tasks:\n    - community.general.ini_file:\n        path: /tmp/x\n")
	if err == nil || !strings.Contains(err.Error(), "Collection-Modul") {
		t.Fatalf("expected collection message, got %v", err)
	}
}

func TestParseInheritsBlockConditionsAndVars(t *testing.T) {
	plays, err := Parse("- hosts: all\n  tasks:\n    - block:\n        - name: inner\n          ping:\n          when: inner_ok\n          vars:\n            a: 2\n      when: outer_ok\n      vars:\n        a: 1\n        b: 3\n")
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	child := plays[0].Tasks[0].Block[0]
	if len(child.When) != 2 || child.When[0] != "outer_ok" || child.When[1] != "inner_ok" {
		t.Fatalf("unexpected conditions: %v", child.When)
	}
	if child.Vars["a"] != 2 || child.Vars["b"] != 3 {
		t.Fatalf("unexpected variables: %v", child.Vars)
	}
}

func TestParseNormalizesModuleNames(t *testing.T) {
	plays, err := Parse("- hosts: all\n  tasks:\n    - ansible.legacy.command: uptime\n")
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	task := plays[0].Tasks[0]
	if task.Module != "command" || task.Args["_raw_params"] != "uptime" {
		t.Fatalf("unexpected task: %+v", task)
	}
}

func TestParseKeyValueArguments(t *testing.T) {
	plays, err := Parse("- hosts: all\n  tasks:\n    - debug: msg=hello\n")
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if plays[0].Tasks[0].Args["msg"] != "hello" {
		t.Fatalf("unexpected args: %v", plays[0].Tasks[0].Args)
	}
}

func TestTemplatedArgumentsAreSkippedByModuleValidation(t *testing.T) {
	err := Validate("- hosts: all\n  tasks:\n    - systemd:\n        name: '{{ svc }}'\n        state: '{{ state }}'\n")
	if err != nil {
		t.Fatalf("expected templated arguments to pass validation, got %v", err)
	}
}
