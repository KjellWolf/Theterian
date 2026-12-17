package modules

import (
	"errors"
	"fmt"
	"strings"
)

func init() {
	register("iptables", iptablesModule{})
}

// oneOf reports whether value equals one of the options.
func oneOf(value string, options ...string) bool {
	for _, option := range options {
		if value == option {
			return true
		}
	}
	return false
}

var portProtocols = []string{"tcp", "udp", "udplite", "sctp", "dccp"}

type iptablesModule struct{}

func (iptablesModule) Validate(args map[string]any) error {
	if err := requireText(args, "chain"); err != nil {
		return err
	}
	if _, err := choice(args, "ip_version", "ipv4", "ipv4", "ipv6"); err != nil {
		return err
	}
	if _, err := choice(args, "state", "present", "present", "absent"); err != nil {
		return err
	}
	if _, err := choice(args, "action", "append", "append", "insert"); err != nil {
		return err
	}
	if policy := strings.ToUpper(text(args, "policy")); policy != "" && !oneOf(policy, "ACCEPT", "DROP", "QUEUE", "RETURN") {
		return fmt.Errorf("iptables: policy hat den ungültigen Wert %q", policy)
	}
	if !boolean(args, "flush", false) && text(args, "policy") == "" && text(args, "jump") == "" && text(args, "goto") == "" {
		return errors.New("iptables benötigt jump, goto, policy oder flush")
	}
	if (has(args, "destination_port") || has(args, "source_port")) && !oneOf(text(args, "protocol"), portProtocols...) {
		return errors.New("iptables: destination_port und source_port benötigen protocol tcp, udp, udplite, sctp oder dccp")
	}
	return nil
}

// Run applies flush, policy and rule changes; each step first checks the current state.
func (iptablesModule) Run(env *Env, args map[string]any) (Result, error) {
	binary := "iptables"
	if text(args, "ip_version") == "ipv6" {
		binary = "ip6tables"
	}
	if !programAvailable(env, binary) {
		return Result{}, fmt.Errorf("%s ist auf diesem System nicht verfügbar", binary)
	}
	table := firstText(args, "table")
	if table == "" {
		table = "filter"
	}
	chain := text(args, "chain")
	changed := false
	if boolean(args, "flush", false) {
		rules, err := iptablesRules(env, binary, table, chain)
		if err != nil {
			return Result{}, err
		}
		if iptablesHasRules(rules) {
			if err := iptablesCommand(env, binary, table, "-F", chain); err != nil {
				return Result{}, err
			}
			changed = true
		}
	}
	if policy := strings.ToUpper(text(args, "policy")); policy != "" {
		rules, err := iptablesRules(env, binary, table, chain)
		if err != nil {
			return Result{}, err
		}
		if !oneOf("-P "+chain+" "+policy, rules...) {
			if err := iptablesCommand(env, binary, table, "-P", chain, policy); err != nil {
				return Result{}, err
			}
			changed = true
		}
	}
	if text(args, "jump") != "" || text(args, "goto") != "" {
		spec := iptablesSpec(args)
		check, err := run(env, Command{Name: binary, Args: append([]string{"-t", table, "-C", chain}, spec...)})
		if err != nil {
			return Result{}, err
		}
		exists := check.RC == 0
		state, err := choice(args, "state", "present", "present", "absent")
		if err != nil {
			return Result{}, err
		}
		switch {
		case state == "present" && !exists:
			verb := []string{"-A", chain}
			if text(args, "action") == "insert" {
				verb = []string{"-I", chain}
				if has(args, "rule_num") {
					position, err := number(args, "rule_num", 1)
					if err != nil {
						return Result{}, err
					}
					verb = append(verb, fmt.Sprint(position))
				}
			}
			if err := iptablesCommand(env, binary, table, append(verb, spec...)...); err != nil {
				return Result{}, err
			}
			changed = true
		case state == "absent" && exists:
			if err := iptablesCommand(env, binary, table, append([]string{"-D", chain}, spec...)...); err != nil {
				return Result{}, err
			}
			changed = true
		}
	}
	return Result{Changed: changed, Message: binary + " abgeschlossen"}, nil
}

// iptablesSpec builds the rule specification shared by check, insert, append and delete.
func iptablesSpec(args map[string]any) []string {
	var spec []string
	pairs := [][2]string{{"-p", "protocol"}, {"-s", "source"}, {"-d", "destination"}, {"-i", "in_interface"}, {"-o", "out_interface"}}
	for _, pair := range pairs {
		if value := text(args, pair[1]); value != "" {
			spec = append(spec, pair[0], value)
		}
	}
	if states := list(args, "ctstate"); len(states) > 0 {
		spec = append(spec, "-m", "conntrack", "--ctstate", strings.Join(states, ","))
	}
	spec = append(spec, portSpec("--dport", "--dports", text(args, "destination_port"))...)
	spec = append(spec, portSpec("--sport", "--sports", text(args, "source_port"))...)
	for _, module := range list(args, "match") {
		spec = append(spec, "-m", module)
	}
	if comment := text(args, "comment"); comment != "" {
		spec = append(spec, "-m", "comment", "--comment", comment)
	}
	if jump := text(args, "jump"); jump != "" {
		spec = append(spec, "-j", jump)
	}
	if target := text(args, "goto"); target != "" {
		spec = append(spec, "-g", target)
	}
	return spec
}

func portSpec(single, multi, value string) []string {
	switch {
	case value == "":
		return nil
	case strings.Contains(value, ","):
		return []string{"-m", "multiport", multi, value}
	default:
		return []string{single, value}
	}
}

func iptablesHasRules(lines []string) bool {
	for _, line := range lines {
		if strings.HasPrefix(line, "-A ") {
			return true
		}
	}
	return false
}

func iptablesRules(env *Env, binary, table, chain string) ([]string, error) {
	out, err := run(env, Command{Name: binary, Args: []string{"-t", table, "-S", chain}})
	if _, err := finish(binary+" -S "+chain, out, err, false); err != nil {
		return nil, err
	}
	return strings.Split(out.Stdout, "\n"), nil
}

func iptablesCommand(env *Env, binary, table string, args ...string) error {
	argv := append([]string{"-t", table}, args...)
	out, err := run(env, Command{Name: binary, Args: argv})
	_, err = finish(binary+" "+strings.Join(argv, " "), out, err, true)
	return err
}
