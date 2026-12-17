package playbook

import (
	"reflect"
	"slices"
	"testing"
)

func TestParseSerialBatches(t *testing.T) {
	cases := map[string]struct {
		content string
		want    []string
	}{
		"absent":  {"- hosts: all\n  tasks:\n    - ping:\n", nil},
		"count":   {"- hosts: all\n  serial: 2\n  tasks:\n    - ping:\n", []string{"2"}},
		"percent": {"- hosts: all\n  serial: 30%\n  tasks:\n    - ping:\n", []string{"30%"}},
		"list":    {"- hosts: all\n  serial:\n    - 1\n    - 10%\n  tasks:\n    - ping:\n", []string{"1", "10%"}},
	}
	for name, tc := range cases {
		plays, err := Parse(tc.content)
		if err != nil {
			t.Fatalf("%s: unexpected error %v", name, err)
		}
		if !slices.Equal(plays[0].Serial, tc.want) {
			t.Errorf("%s: got %v, want %v", name, plays[0].Serial, tc.want)
		}
	}
}

func TestParseRejectsInvalidSerial(t *testing.T) {
	cases := map[string]string{
		"zero":            "- hosts: all\n  serial: 0\n  tasks:\n    - ping:\n",
		"negative":        "- hosts: all\n  serial: -1\n  tasks:\n    - ping:\n",
		"zero percent":    "- hosts: all\n  serial: 0%\n  tasks:\n    - ping:\n",
		"over hundred":    "- hosts: all\n  serial: 101%\n  tasks:\n    - ping:\n",
		"text":            "- hosts: all\n  serial: many\n  tasks:\n    - ping:\n",
		"empty list":      "- hosts: all\n  serial: []\n  tasks:\n    - ping:\n",
		"invalid in list": "- hosts: all\n  serial:\n    - 1\n    - 0\n  tasks:\n    - ping:\n",
	}
	for name, content := range cases {
		if _, err := Parse(content); err == nil {
			t.Errorf("%s: expected rejection", name)
		}
	}
}

func TestSerialBatchSizes(t *testing.T) {
	tests := []struct {
		total int
		specs []string
		want  []int
	}{
		{total: 3, want: []int{3}},
		{total: 5, specs: []string{"2"}, want: []int{2, 2, 1}},
		{total: 10, specs: []string{"30%", "2"}, want: []int{3, 2, 2, 2, 1}},
	}
	for _, test := range tests {
		got := SerialBatchSizes(test.total, test.specs)
		if !reflect.DeepEqual(got, test.want) {
			t.Fatalf("SerialBatchSizes(%d, %v) = %v, want %v", test.total, test.specs, got, test.want)
		}
	}
}
