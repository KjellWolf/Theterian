package api

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"thetherian/internal/version"
)

type dependency struct {
	Name      string `json:"name"`
	Version   string `json:"version"`
	Ecosystem string `json:"ecosystem"`
	Scope     string `json:"scope"`
	Source    string `json:"source"`
	Direct    bool   `json:"direct"`
	Status    string `json:"status"`
}

type dependencyInventory struct {
	ScannedAt      string       `json:"scanned_at"`
	ServerVersion  string       `json:"server_version"`
	ScanStatus     string       `json:"scan_status"`
	ScanStartedAt  string       `json:"scan_started_at,omitempty"`
	ScanFinishedAt string       `json:"scan_finished_at,omitempty"`
	NextScanAt     string       `json:"next_scan_at,omitempty"`
	ScanError      string       `json:"scan_error,omitempty"`
	Dependencies   []dependency `json:"dependencies"`
	Images         []dependency `json:"images"`
	Sources        []string     `json:"sources"`
	Warnings       []string     `json:"warnings"`
}

type dependencyScanState struct {
	Status     string
	StartedAt  string
	FinishedAt string
	NextScanAt string
	Error      string
	Findings   map[string][]string
}

func (h *Handler) listDependencies(response http.ResponseWriter, _ *http.Request) {
	inventory := h.buildDependencyInventory()
	h.dependencyMu.RLock()
	scan := h.dependencyScan
	h.dependencyMu.RUnlock()
	inventory.ScanStatus = scan.Status
	inventory.ScanStartedAt = scan.StartedAt
	inventory.ScanFinishedAt = scan.FinishedAt
	inventory.NextScanAt = scan.NextScanAt
	inventory.ScanError = scan.Error
	for index := range inventory.Dependencies {
		applyFinding(&inventory.Dependencies[index], scan.Findings)
	}
	for index := range inventory.Images {
		applyFinding(&inventory.Images[index], scan.Findings)
	}
	jsonResponse(response, http.StatusOK, inventory)
}

func (h *Handler) buildDependencyInventory() dependencyInventory {
	inventory := dependencyInventory{
		ScannedAt:     time.Now().UTC().Format(time.RFC3339),
		ServerVersion: version.Full(),
		Sources:       []string{},
		Warnings:      []string{},
	}
	manifestRoot := []string{"/app", "."}
	goPath, goOK := findManifest(manifestRoot, "go.mod")
	if goOK {
		inventory.Dependencies = append(inventory.Dependencies, readGoDependencies(goPath)...)
		inventory.Sources = append(inventory.Sources, "go.mod")
	} else {
		inventory.Warnings = append(inventory.Warnings, "go.mod nicht gefunden")
	}
	lockPath, lockOK := findManifest(manifestRoot, "package-lock.json")
	if lockOK {
		dependencies, err := readNPMDependencies(lockPath)
		if err != nil {
			inventory.Warnings = append(inventory.Warnings, "package-lock.json konnte nicht gelesen werden")
		} else {
			inventory.Dependencies = append(inventory.Dependencies, dependencies...)
			inventory.Sources = append(inventory.Sources, "package-lock.json")
		}
	} else {
		inventory.Warnings = append(inventory.Warnings, "package-lock.json nicht gefunden")
	}
	for _, name := range []string{"Dockerfile", "compose.yaml"} {
		if path, ok := findManifest(manifestRoot, name); ok {
			inventory.Images = append(inventory.Images, readImages(path)...)
			inventory.Sources = append(inventory.Sources, name)
		} else {
			inventory.Warnings = append(inventory.Warnings, name+" nicht gefunden")
		}
	}
	return inventory
}

func (h *Handler) startDependencyScan() {
	h.dependencyMu.Lock()
	if h.dependencyScan.Status == "running" {
		h.dependencyMu.Unlock()
		return
	}
	started := time.Now().UTC().Format(time.RFC3339)
	h.dependencyScan = dependencyScanState{Status: "running", StartedAt: started, Findings: map[string][]string{}}
	h.dependencyMu.Unlock()
	go func() {
		inventory := h.buildDependencyInventory()
		findings, err := queryOSV(inventory.Dependencies)
		finished := time.Now().UTC().Format(time.RFC3339)
		h.dependencyMu.Lock()
		h.dependencyScan.FinishedAt = finished
		h.dependencyScan.Findings = findings
		if err != nil {
			h.dependencyScan.Status = "partial"
			h.dependencyScan.Error = err.Error()
		} else {
			h.dependencyScan.Status = "succeeded"
			h.dependencyScan.Error = ""
		}
		next := time.Now().UTC().Add(time.Duration(h.cveScanIntervalHours()) * time.Hour)
		h.dependencyScan.NextScanAt = next.Format(time.RFC3339)
		h.dependencyMu.Unlock()
		time.AfterFunc(time.Until(next), h.startDependencyScan)
	}()
}

func applyFinding(item *dependency, findings map[string][]string) {
	if item.Ecosystem == "container" {
		return
	}
	if ids, ok := findings[dependencyKey(*item)]; ok {
		if len(ids) > 0 {
			item.Status = "vulnerable"
			return
		}
		item.Status = "scanned"
	}
}

func dependencyKey(item dependency) string {
	return item.Ecosystem + ":" + item.Name + ":" + item.Version
}

func queryOSV(items []dependency) (map[string][]string, error) {
	type query struct {
		Package struct {
			Name      string `json:"name"`
			Ecosystem string `json:"ecosystem"`
		} `json:"package"`
		Version string `json:"version"`
	}
	type response struct {
		Results []struct {
			Vulnerabilities []struct {
				ID string `json:"id"`
			} `json:"vulns"`
		} `json:"results"`
	}
	queries := []query{}
	keys := []string{}
	for _, item := range items {
		if item.Ecosystem != "Go" && item.Ecosystem != "npm" {
			continue
		}
		current := query{Version: item.Version}
		current.Package.Name = item.Name
		current.Package.Ecosystem = item.Ecosystem
		queries = append(queries, current)
		keys = append(keys, dependencyKey(item))
	}
	findings := map[string][]string{}
	if len(queries) == 0 {
		return findings, nil
	}
	body, err := json.Marshal(map[string]any{"queries": queries})
	if err != nil {
		return findings, err
	}
	request, err := http.NewRequest(http.MethodPost, "https://api.osv.dev/v1/querybatch", bytes.NewReader(body))
	if err != nil {
		return findings, err
	}
	request.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 20 * time.Second}
	result, err := client.Do(request)
	if err != nil {
		return findings, fmt.Errorf("OSV-Abfrage fehlgeschlagen: %w", err)
	}
	defer result.Body.Close()
	if result.StatusCode != http.StatusOK {
		return findings, fmt.Errorf("OSV-Abfrage antwortete mit %s", result.Status)
	}
	var payload response
	if err := json.NewDecoder(result.Body).Decode(&payload); err != nil {
		return findings, err
	}
	for index, result := range payload.Results {
		if index >= len(keys) {
			break
		}
		ids := []string{}
		for _, vulnerability := range result.Vulnerabilities {
			ids = append(ids, vulnerability.ID)
		}
		findings[keys[index]] = ids
	}
	return findings, nil
}

func findManifest(roots []string, name string) (string, bool) {
	for _, root := range roots {
		path := filepath.Join(root, name)
		if _, err := os.Stat(path); err == nil {
			return path, true
		}
	}
	return "", false
}

func readGoDependencies(path string) []dependency {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	var result []dependency
	inRequireBlock := false
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "require (" {
			inRequireBlock = true
			continue
		}
		if inRequireBlock && line == ")" {
			inRequireBlock = false
			continue
		}
		if strings.HasPrefix(line, "require ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "require "))
		} else if !inRequireBlock || line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) < 2 {
			continue
		}
		scope := "direct"
		direct := true
		if len(parts) > 2 && parts[2] == "// indirect" {
			scope = "indirect"
			direct = false
		}
		result = append(result, dependency{Name: parts[0], Version: parts[1], Ecosystem: "Go", Scope: scope, Source: "go.mod", Direct: direct, Status: "unscanned"})
	}
	return result
}

func readNPMDependencies(path string) ([]dependency, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var document struct {
		Packages map[string]struct {
			Version string `json:"version"`
			Dev     bool   `json:"dev"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(content, &document); err != nil {
		return nil, err
	}
	var root struct {
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
	}
	var raw struct {
		Packages map[string]json.RawMessage `json:"packages"`
	}
	if err := json.Unmarshal(content, &raw); err != nil {
		return nil, err
	}
	if rootRaw, ok := raw.Packages[""]; ok {
		if err := json.Unmarshal(rootRaw, &root); err != nil {
			return nil, err
		}
	}
	result := []dependency{}
	for path, item := range document.Packages {
		if path == "" || item.Version == "" {
			continue
		}
		name := strings.TrimPrefix(path, "node_modules/")
		if strings.Contains(name, "/node_modules/") {
			continue
		}
		scope := "runtime"
		if item.Dev {
			scope = "development"
		}
		_, directRuntime := root.Dependencies[name]
		_, directDevelopment := root.DevDependencies[name]
		result = append(result, dependency{Name: name, Version: item.Version, Ecosystem: "npm", Scope: scope, Source: "package-lock.json", Direct: directRuntime || directDevelopment, Status: "unscanned"})
	}
	return result, nil
}

func readImages(path string) []dependency {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	result := []dependency{}
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) >= 2 && strings.EqualFold(fields[0], "FROM") {
			result = append(result, dependency{Name: fields[1], Version: fields[1], Ecosystem: "container", Scope: filepath.Base(path), Source: filepath.Base(path), Direct: true, Status: "unscanned"})
		}
		if len(fields) >= 2 && fields[0] == "image:" {
			image := strings.Trim(fields[1], "'\"")
			result = append(result, dependency{Name: image, Version: image, Ecosystem: "container", Scope: "compose", Source: filepath.Base(path), Direct: true, Status: "unscanned"})
		}
	}
	return result
}
