package modules

import "errors"

func init() {
	register("fetch", unsupportedModule{"fetch wird nicht unterstützt: Dateien können nicht vom Agent zum Server übertragen werden"})
	register("add_host", unsupportedModule{"add_host wird nicht unterstützt: ein Agent verwaltet genau einen Host"})
	register("group_by", unsupportedModule{"group_by wird nicht unterstützt: Gruppen wirken nicht auf die Host-Zuordnung eines Agents"})
	register("expect", unsupportedModule{"expect wird nicht unterstützt: interaktive Prozesse sind nicht möglich"})
	register("apt_rpm", unsupportedModule{"apt_rpm wird nicht unterstützt: das Modul ist nur für ALT Linux vorgesehen"})
	register("validate_argument_spec", unsupportedModule{"validate_argument_spec wird nicht unterstützt: Rollen werden nicht unterstützt"})
	register("async_status", unsupportedModule{"async_status wird nicht unterstützt: asynchrone Tasks werden nicht unterstützt"})
}

// unsupportedModule rejects a builtin module with a stated reason, both at validation and at run time.
type unsupportedModule struct {
	reason string
}

func (m unsupportedModule) Validate(map[string]any) error {
	return errors.New(m.reason)
}

func (m unsupportedModule) Run(*Env, map[string]any) (Result, error) {
	return Result{}, errors.New(m.reason)
}
