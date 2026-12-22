package auth

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// GcloudConfig represents a named configuration from ~/.config/gcloud/configurations/.
type GcloudConfig struct {
	Name          string
	Project       string
	Account       string
	Region        string
	Zone          string
	ImpersonateSA string
	Active        bool
}

// Scope identifies the active GCP execution context for API calls and gcloud handoffs.
type Scope struct {
	Project       string
	Region        string
	Zone          string
	Account       string
	ConfigName    string
	ImpersonateSA string
	ReadOnly      bool
	Demo          bool
}

var prodPattern = regexp.MustCompile(`(?i)(^|[-_./])(prod|prd|production)([-_./]|$)`)

// IsProdProject returns true if the project ID matches common production naming conventions.
func IsProdProject(project string) bool {
	return prodPattern.MatchString(project)
}

// GcloudConfigDir returns the gcloud configuration directory, honoring CLOUDSDK_CONFIG.
func GcloudConfigDir() string {
	if dir := strings.TrimSpace(os.Getenv("CLOUDSDK_CONFIG")); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "gcloud")
}

// LoadGcloudConfigs reads all named gcloud configurations from configDir.
// If configDir is empty, it defaults to GcloudConfigDir().
func LoadGcloudConfigs(configDir string) ([]GcloudConfig, GcloudConfig) {
	if configDir == "" {
		configDir = GcloudConfigDir()
	}
	activeName := strings.TrimSpace(os.Getenv("CLOUDSDK_ACTIVE_CONFIG_NAME"))
	if activeName == "" && configDir != "" {
		if data, err := os.ReadFile(filepath.Join(configDir, "active_config")); err == nil {
			activeName = strings.TrimSpace(string(data))
		}
	}
	if activeName == "" {
		activeName = "default"
	}

	configsDir := filepath.Join(configDir, "configurations")
	entries, err := os.ReadDir(configsDir)
	if err != nil {
		return nil, GcloudConfig{Name: activeName, Active: true}
	}

	var configs []GcloudConfig
	var active GcloudConfig
	foundActive := false

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "config_") {
			continue
		}
		name := strings.TrimPrefix(entry.Name(), "config_")
		cfg, err := parseGcloudINI(filepath.Join(configsDir, entry.Name()), name)
		if err != nil {
			continue
		}
		if name == activeName {
			cfg.Active = true
			active = cfg
			foundActive = true
		}
		configs = append(configs, cfg)
	}

	sort.Slice(configs, func(i, j int) bool {
		if configs[i].Active != configs[j].Active {
			return configs[i].Active
		}
		return configs[i].Name < configs[j].Name
	})

	if !foundActive && len(configs) > 0 {
		configs[0].Active = true
		active = configs[0]
	} else if !foundActive {
		active = GcloudConfig{Name: activeName, Active: true}
	}
	return configs, active
}

func parseGcloudINI(path, name string) (GcloudConfig, error) {
	f, err := os.Open(path)
	if err != nil {
		return GcloudConfig{}, err
	}
	defer f.Close()

	cfg := GcloudConfig{Name: name}
	section := ""
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := strings.TrimSpace(v)
		switch section {
		case "core":
			switch key {
			case "project":
				cfg.Project = val
			case "account":
				cfg.Account = val
			}
		case "compute":
			switch key {
			case "region":
				cfg.Region = val
			case "zone":
				cfg.Zone = val
			}
		case "auth":
			if key == "impersonate_service_account" {
				cfg.ImpersonateSA = val
			}
		}
	}
	return cfg, scanner.Err()
}

// ResolveInitialScope builds the initial Scope from active gcloud config, env vars, and CLI overrides.
func ResolveInitialScope(active GcloudConfig, projectFlag, regionFlag string, readOnly, demo bool) Scope {
	s := Scope{
		Project:       active.Project,
		Region:        active.Region,
		Zone:          active.Zone,
		Account:       active.Account,
		ConfigName:    active.Name,
		ImpersonateSA: active.ImpersonateSA,
		ReadOnly:      readOnly,
		Demo:          demo,
	}
	if envProj := firstNonEmpty(
		os.Getenv("CLOUDSDK_CORE_PROJECT"),
		os.Getenv("GOOGLE_CLOUD_PROJECT"),
		os.Getenv("GCLOUD_PROJECT"),
	); envProj != "" && s.Project == "" {
		s.Project = envProj
	}
	if projectFlag != "" {
		s.Project = projectFlag
	}
	if regionFlag != "" {
		s.Region = regionFlag
	}
	if s.Region == "" && s.Zone != "" {
		if idx := strings.LastIndex(s.Zone, "-"); idx > 0 {
			s.Region = s.Zone[:idx]
		}
	}
	if demo {
		if projectFlag == "" {
			s.Project = "prod-payments-eu"
		}
		s.Account = "dikesh@corp.dev"
		if regionFlag == "" {
			s.Region = "us-central1"
		}
		s.ConfigName = "prod"
	}
	return s
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
