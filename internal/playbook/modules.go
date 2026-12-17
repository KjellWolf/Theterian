package playbook

import "sort"

// Modules returns the distinct module names used by the tasks, handlers and blocks of the plays.
func Modules(plays []Play) []string {
	seen := map[string]bool{}
	for _, play := range plays {
		collectModules(play.Tasks, seen)
		collectModules(play.Handlers, seen)
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func collectModules(tasks []Task, seen map[string]bool) {
	for _, task := range tasks {
		if task.IsBlock {
			collectModules(task.Block, seen)
			collectModules(task.Rescue, seen)
			collectModules(task.Always, seen)
			continue
		}
		if task.Module != "" {
			seen[task.Module] = true
		}
	}
}
