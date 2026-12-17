package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"thetherian/internal/modules"
	"thetherian/internal/version"
	"time"
)

type agentConfig struct {
	ServerAddress       string
	EnrollmentAddress   string
	ServerCAFile        string
	IdentityFile        string
	EnrollmentTokenFile string
	UpgradeAddress      string
	Tags                []string
	security            *secureAgent
}
type upgradeCommand struct {
	ID        string `json:"id"`
	ServerURL string `json:"server_url"`
	SHA256    string `json:"sha256"`
}
type taskCommand struct {
	ID           string            `json:"id"`
	RunID        string            `json:"run_id"`
	AgentID      string            `json:"agent_id"`
	Name         string            `json:"name"`
	Content      string            `json:"content"`
	Incompatible map[string]string `json:"incompatible,omitempty"`
	Tags         []string          `json:"tags,omitempty"`
	Format       string            `json:"format,omitempty"`
}
type rebootCommand struct {
	TaskID string         `json:"task_id"`
	RunID  string         `json:"run_id"`
	Delay  int            `json:"post_reboot_delay"`
	Test   string         `json:"test_command,omitempty"`
	BootID string         `json:"boot_id,omitempty"`
	Task   *taskCommand   `json:"task,omitempty"`
	Resume []journalEntry `json:"resume,omitempty"`
}
type registrationResponse struct {
	ID      string          `json:"id"`
	Upgrade *upgradeCommand `json:"upgrade"`
	Task    *taskCommand    `json:"task"`
	Reboot  *rebootCommand  `json:"reboot"`
}

func main() {
	configPath := flag.String("config", "/etc/thetherian/agent.conf", "path to the agent configuration")
	enrollStdin := flag.Bool("enroll", false, "read a one-time enrollment token from stdin if identity is missing")
	checkConnection := flag.Bool("check", false, "check whether the existing identity is accepted")
	flag.Parse()
	// Signals are collected from the start, so a shutdown during a reboot wait is not lost.
	signal.Notify(shutdownSignal, syscall.SIGINT, syscall.SIGTERM)
	if _, err := os.Stat(*configPath); err != nil {
		slog.Error("agent configuration unavailable", "path", *configPath, "error", err)
		os.Exit(1)
	}
	configuration, err := loadConfig(*configPath)
	if err != nil {
		slog.Error("agent configuration invalid", "path", *configPath, "error", err)
		os.Exit(1)
	}
	var token string
	if _, err := os.Lstat(configuration.IdentityFile); os.IsNotExist(err) {
		if *enrollStdin {
			data, readErr := io.ReadAll(io.LimitReader(os.Stdin, 4097))
			if readErr != nil || len(data) > 4096 {
				slog.Error("cannot read enrollment token from stdin")
				os.Exit(1)
			}
			token = strings.TrimSpace(string(data))
		} else if configuration.EnrollmentTokenFile != "" {
			info, statErr := os.Lstat(configuration.EnrollmentTokenFile)
			if statErr != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || info.Size() > 4096 {
				slog.Error("enrollment token file must be a regular owner-only file of at most 4096 bytes")
				os.Exit(1)
			}
			data, readErr := os.ReadFile(configuration.EnrollmentTokenFile)
			if readErr != nil {
				slog.Error("cannot read enrollment token file", "error", readErr)
				os.Exit(1)
			}
			token = strings.TrimSpace(string(data))
		}
	}
	configuration.security, err = loadSecureAgent(configuration, token)
	if err != nil {
		slog.Error("agent identity unavailable", "error", err)
		os.Exit(1)
	}
	if *enrollStdin {
		return
	}
	if *checkConnection {
		if err := checkAgentConnection(configuration); err != nil {
			slog.Error("agent identity check failed", "error", err)
			os.Exit(1)
		}
		return
	}
	agentIdentity := configuration.security.identity.ID
	done := make(chan struct{})
	defer close(done)
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			if err := configuration.security.renew(configuration); err != nil {
				slog.Error("agent certificate renewal failed", "error", err)
			}
			select {
			case <-ticker.C:
			case <-done:
				return
			}
		}
	}()
	agentID, upgrade, task, reboot, err := register(configuration, agentIdentity)
	if err != nil {
		slog.Error("agent registration failed", "error", err)
		os.Exit(1)
	}
	if upgrade != nil {
		if err := upgradeAgent(configuration, agentID, *upgrade, *configPath); err != nil {
			reportUpgrade(configuration, agentID, upgrade.ID, err)
			os.Exit(1)
		}
	}
	if reboot != nil {
		if finishReboot(configuration, agentID, *reboot) && reboot.Task != nil {
			executeTaskFrom(configuration, *reboot.Task, reboot.Resume)
		}
	} else if task != nil {
		executeTask(configuration, *task)
	}
	heartbeat := time.NewTicker(5 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-heartbeat.C:
			updatedID, upgrade, task, reboot, err := register(configuration, agentID)
			if err != nil {
				slog.Error("agent heartbeat failed", "error", err)
				continue
			}
			if upgrade != nil {
				if err := upgradeAgent(configuration, updatedID, *upgrade, *configPath); err != nil {
					reportUpgrade(configuration, updatedID, upgrade.ID, err)
				} else {
					return
				}
			} else if reboot != nil {
				if finishReboot(configuration, updatedID, *reboot) && reboot.Task != nil {
					executeTaskFrom(configuration, *reboot.Task, reboot.Resume)
				}
			} else if task != nil {
				executeTask(configuration, *task)
			}
		case <-shutdownSignal:
			return
		}
	}
}

func loadConfig(path string) (agentConfig, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return agentConfig{}, err
	}
	configuration := agentConfig{}
	for _, line := range strings.Split(string(content), "\n") {
		key, value, found := strings.Cut(line, "=")
		if !found {
			continue
		}
		value = strings.TrimSpace(value)
		switch strings.TrimSpace(key) {
		case "server_address":
			configuration.ServerAddress = value
		case "enrollment_address":
			configuration.EnrollmentAddress = value
		case "server_ca_file":
			configuration.ServerCAFile = value
		case "identity_file":
			configuration.IdentityFile = value
		case "enrollment_token_file":
			configuration.EnrollmentTokenFile = value
		case "upgrade_address":
			configuration.UpgradeAddress = value
		case "tags":
			for _, tag := range strings.Split(value, ",") {
				if tag = strings.TrimSpace(tag); tag != "" {
					configuration.Tags = append(configuration.Tags, tag)
				}
			}
		}
	}
	for _, address := range []*string{&configuration.ServerAddress, &configuration.EnrollmentAddress} {
		origin, err := httpsOrigin(*address)
		if err != nil {
			return agentConfig{}, err
		}
		*address = origin
	}
	if configuration.UpgradeAddress != "" {
		origin, err := httpsOrigin(configuration.UpgradeAddress)
		if err != nil {
			return agentConfig{}, err
		}
		configuration.UpgradeAddress = origin
	}
	if configuration.ServerCAFile == "" || configuration.IdentityFile == "" {
		return agentConfig{}, fmt.Errorf("server_ca_file and identity_file are required")
	}
	return configuration, nil
}

func agentHostname() (string, error) {
	hostname := os.Getenv("THETHERIAN_AGENT_HOSTNAME")
	if hostname == "" {
		return os.Hostname()
	}
	return hostname, nil
}

func register(configuration agentConfig, agentID string) (string, *upgradeCommand, *taskCommand, *rebootCommand, error) {
	hostname, err := agentHostname()
	if err != nil {
		return "", nil, nil, nil, err
	}
	primaryIP := localAddress()
	family, distribution, osVersion := operatingSystem(readOSRelease())
	payload := map[string]any{"display_name": hostname, "hostname": hostname, "primary_ip": primaryIP, "agent_version": version.Full(), "os_family": family, "os_distribution": distribution, "os_version": osVersion, "tags": configuration.Tags}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", nil, nil, nil, err
	}
	request, err := http.NewRequest(http.MethodPost, configuration.ServerAddress+"/api/agents", bytes.NewReader(body))
	if err != nil {
		return "", nil, nil, nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := configuration.do(request)
	if err != nil {
		return "", nil, nil, nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", nil, nil, nil, fmt.Errorf("registration returned HTTP %s", response.Status)
	}
	var result registrationResponse
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
		return "", nil, nil, nil, err
	}
	if result.ID != agentID || agentID == "" {
		return "", nil, nil, nil, fmt.Errorf("heartbeat returned a different agent ID")
	}
	if result.Task != nil && result.Task.AgentID != agentID || result.Reboot != nil && result.Reboot.Task != nil && result.Reboot.Task.AgentID != agentID {
		return "", nil, nil, nil, fmt.Errorf("task is assigned to a different agent ID")
	}
	return result.ID, result.Upgrade, result.Task, result.Reboot, nil
}

func checkAgentConnection(configuration agentConfig) error {
	request, err := http.NewRequest(http.MethodGet, strings.TrimRight(configuration.ServerAddress, "/")+"/api/agents/self", nil)
	if err != nil {
		return err
	}
	response, err := configuration.do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("identity check returned HTTP %s", response.Status)
	}
	return nil
}

func postTaskLog(configuration agentConfig, task taskCommand, stream, level, message string, context map[string]any) {
	serverURL := configuration.ServerAddress
	body, _ := json.Marshal(map[string]any{"run_id": task.RunID, "stream": stream, "level": level, "message": message, "context": context})
	request, err := http.NewRequest(http.MethodPost, strings.TrimRight(serverURL, "/")+"/api/tasks/"+task.ID+"/logs", bytes.NewReader(body))
	if err != nil {
		return
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := configuration.do(request)
	if err == nil {
		_ = response.Body.Close()
		if response.StatusCode != http.StatusCreated {
			slog.Error("playbook log report failed", "task_id", task.ID, "status", response.Status)
		}
	} else {
		slog.Error("playbook log report failed", "task_id", task.ID, "error", err)
	}
}

func postTaskResult(configuration agentConfig, taskID string, payload map[string]any) {
	serverURL := configuration.ServerAddress
	body, _ := json.Marshal(payload)
	request, err := http.NewRequest(http.MethodPost, strings.TrimRight(serverURL, "/")+"/api/tasks/"+taskID+"/result", bytes.NewReader(body))
	if err != nil {
		return
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := configuration.do(request)
	if err != nil {
		slog.Error("playbook result report failed", "error", err)
		return
	}
	defer response.Body.Close()
	// 202 bedeutet: Ergebnis gespeichert, Abschluss erfolgt nach dem Reboot-Reconnect.
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusAccepted {
		slog.Error("playbook result report failed", "status", response.Status)
	}
}

func finishReboot(configuration agentConfig, agentID string, command rebootCommand) bool {
	if command.Delay > 0 {
		time.Sleep(time.Duration(command.Delay) * time.Second)
	}
	success := true
	errorMessage := ""
	if command.BootID != "" {
		currentBootID := readBootID()
		if currentBootID == "" || currentBootID == command.BootID {
			success = false
			errorMessage = "Boot-ID hat sich nach dem Reboot nicht geändert"
		}
	}
	if success {
		output, err := (modules.ExecRunner{}).Run(modules.Command{Name: "cat", Args: []string{"/proc/uptime"}})
		if err != nil || output.RC != 0 || strings.TrimSpace(output.Stdout) == "" {
			success = false
			errorMessage = "Uptime-Prüfung nach dem Reboot fehlgeschlagen"
		}
	}
	if command.Test != "" {
		output, err := (modules.ExecRunner{}).Run(modules.Command{Name: "sh", Args: []string{"-c", command.Test}})
		if err != nil || output.RC != 0 {
			success = false
			errorMessage = strings.TrimSpace(output.Stderr)
			if errorMessage == "" && err != nil {
				errorMessage = err.Error()
			}
			if errorMessage == "" {
				errorMessage = fmt.Sprintf("test_command beendet mit rc=%d", output.RC)
			}
		}
	}
	serverURL := configuration.ServerAddress
	body, _ := json.Marshal(map[string]any{"run_id": command.RunID, "agent_id": agentID, "success": success, "error": errorMessage})
	request, err := http.NewRequest(http.MethodPost, strings.TrimRight(serverURL, "/")+"/api/tasks/"+command.TaskID+"/reboot/result", bytes.NewReader(body))
	if err != nil {
		return false
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := configuration.do(request)
	if err != nil {
		slog.Error("reboot result report failed", "error", err)
		return false
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		slog.Error("reboot result report failed", "status", response.Status)
		return false
	}
	return success
}

func cancelReboot(configuration agentConfig, task taskCommand) {
	serverURL := configuration.ServerAddress
	body, _ := json.Marshal(map[string]string{"run_id": task.RunID, "agent_id": task.AgentID})
	request, err := http.NewRequest(http.MethodPost, strings.TrimRight(serverURL, "/")+"/api/tasks/"+task.ID+"/reboot/cancel", bytes.NewReader(body))
	if err != nil {
		return
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := configuration.do(request)
	if err == nil {
		_ = response.Body.Close()
	}
}

func postRebootIntent(configuration agentConfig, task taskCommand, args map[string]any, resume []journalEntry) error {
	serverURL := configuration.ServerAddress
	readInt := func(name string, fallback int) int {
		value, ok := args[name]
		if !ok {
			return fallback
		}
		parsed, err := strconv.Atoi(fmt.Sprint(value))
		if err != nil {
			return fallback
		}
		return parsed
	}
	payload := map[string]any{
		"run_id":            task.RunID,
		"agent_id":          task.AgentID,
		"reboot_timeout":    readInt("reboot_timeout", 600),
		"post_reboot_delay": readInt("post_reboot_delay", 0),
		"test_command":      optionalString(args["test_command"]),
		"boot_id":           readBootID(),
		"resume":            resume,
	}
	body, _ := json.Marshal(payload)
	request, err := http.NewRequest(http.MethodPost, strings.TrimRight(serverURL, "/")+"/api/tasks/"+task.ID+"/reboot", bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := configuration.do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("reboot intent returned HTTP %s", response.Status)
	}
	return nil
}

// optionalString returns the text of a module argument, or an empty string when the argument is absent or null.
func optionalString(value any) string {
	if value == nil {
		return ""
	}
	return fmt.Sprint(value)
}

func readBootID() string {
	content, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(content))
}

func upgradeAgent(configuration agentConfig, agentID string, command upgradeCommand, configPath string) error {
	origin, err := httpsOrigin(command.ServerURL)
	if err != nil || configuration.UpgradeAddress == "" || origin != configuration.UpgradeAddress {
		return fmt.Errorf("upgrade origin does not match configured upgrade_address")
	}
	expected, err := hex.DecodeString(command.SHA256)
	if err != nil || len(expected) != sha256.Size {
		return fmt.Errorf("upgrade instruction lacks a valid SHA-256 digest")
	}
	request, err := http.NewRequest(http.MethodGet, configuration.UpgradeAddress+"/api/deployment/agent", nil)
	if err != nil {
		return err
	}
	response, err := configuration.do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("binary download returned HTTP %s", response.Status)
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(executable), ".thetherian-agent-update-*")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	defer temporary.Close()
	digest := sha256.New()
	const maxUpgradeBytes = 256 << 20
	written, err := io.Copy(io.MultiWriter(temporary, digest), io.LimitReader(response.Body, maxUpgradeBytes+1))
	if err != nil {
		return err
	}
	if written > maxUpgradeBytes {
		return fmt.Errorf("upgrade binary exceeds size limit")
	}
	if !bytes.Equal(digest.Sum(nil), expected) {
		return fmt.Errorf("upgrade SHA-256 digest mismatch")
	}
	if err = temporary.Chmod(0o755); err != nil {
		return err
	}
	if err = temporary.Close(); err != nil {
		return err
	}
	if err = os.Rename(temporaryPath, executable); err != nil {
		return err
	}
	if err = reportUpgrade(configuration, agentID, command.ID, nil); err != nil {
		return err
	}
	return syscall.Exec(executable, []string{executable, "--config", configPath}, os.Environ())
}

func reportUpgrade(configuration agentConfig, agentID, upgradeID string, updateErr error) error {
	serverURL := configuration.ServerAddress
	payload := map[string]any{"success": updateErr == nil}
	if updateErr != nil {
		payload["error"] = updateErr.Error()
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	request, err := http.NewRequest(http.MethodPost, strings.TrimRight(serverURL, "/")+"/api/upgrades/"+upgradeID+"/agents/"+agentID+"/result", bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := configuration.do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("upgrade result returned HTTP %s", response.Status)
	}
	return nil
}

func localAddress() string {
	interfaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, networkInterface := range interfaces {
		if networkInterface.Flags&net.FlagUp == 0 || networkInterface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addresses, _ := networkInterface.Addrs()
		for _, address := range addresses {
			ip, _, err := net.ParseCIDR(address.String())
			if err == nil && ip.To4() != nil {
				return ip.String()
			}
		}
	}
	return ""
}

func (configuration agentConfig) do(request *http.Request) (*http.Response, error) {
	if configuration.security == nil || configuration.security.client == nil || request.URL.Scheme != "https" {
		return nil, fmt.Errorf("authenticated HTTPS client required")
	}
	return configuration.security.client.Do(request)
}
