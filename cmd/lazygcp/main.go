package main

import (
	"flag"
	"fmt"
	"os"

	tea "charm.land/bubbletea/v2"

	"github.com/dikesh/lazygcp/internal/auth"
	"github.com/dikesh/lazygcp/internal/resource"
	"github.com/dikesh/lazygcp/internal/services/certmanager"
	"github.com/dikesh/lazygcp/internal/services/cloudbuild"
	"github.com/dikesh/lazygcp/internal/services/compute"
	"github.com/dikesh/lazygcp/internal/services/demo"
	"github.com/dikesh/lazygcp/internal/services/gke"
	"github.com/dikesh/lazygcp/internal/services/loadbalancing"
	"github.com/dikesh/lazygcp/internal/services/logs"
	"github.com/dikesh/lazygcp/internal/services/run"
	"github.com/dikesh/lazygcp/internal/services/runjobs"
	"github.com/dikesh/lazygcp/internal/services/storage"
	"github.com/dikesh/lazygcp/internal/ui"
)

const version = "0.1.0"

func main() {
	var (
		projectFlag  string
		configFlag   string
		regionFlag   string
		readOnlyFlag bool
		demoFlag     bool
		versionFlag  bool
	)

	flag.StringVar(&projectFlag, "project", "", "Override active GCP project ID")
	flag.StringVar(&configFlag, "config", "", "Use a specific named gcloud configuration")
	flag.StringVar(&regionFlag, "region", "", "Override default GCP region")
	flag.BoolVar(&readOnlyFlag, "read-only", false, "Block all mutating and destructive actions")
	flag.BoolVar(&demoFlag, "demo", false, "Run with realistic offline demo GCP resources")
	flag.BoolVar(&versionFlag, "version", false, "Print LazyGCP version")
	flag.Parse()

	if versionFlag {
		fmt.Printf("lazygcp v%s\n", version)
		return
	}

	configs, active := auth.LoadGcloudConfigs("")
	if configFlag != "" {
		for _, cfg := range configs {
			if cfg.Name == configFlag {
				active = cfg
				break
			}
		}
		active.Name = configFlag
	}
	scope := auth.ResolveInitialScope(active, projectFlag, regionFlag, readOnlyFlag, demoFlag)

	var (
		providers    []resource.Provider
		logFetcher   logs.Fetcher
		factory      *auth.ClientFactory
		demoProjects []auth.ProjectInfo
	)

	if demoFlag {
		providers, logFetcher = demo.NewProviders()
		demoProjects = demo.Projects()
	} else {
		factory = auth.NewClientFactory()
		logFetcher = logs.NewFetcher(factory)
		providers = []resource.Provider{
			compute.New(factory),
			run.New(factory),
			runjobs.New(factory),
			cloudbuild.New(factory),
			storage.New(factory),
			gke.New(factory),
			logs.NewProvider(logFetcher),
			loadbalancing.New(factory),
			certmanager.New(factory),
		}
	}

	model := ui.NewModel(ui.Config{
		Scope:        scope,
		Configs:      configs,
		Factory:      factory,
		Providers:    providers,
		LogFetcher:   logFetcher,
		DemoProjects: demoProjects,
	})

	prog := tea.NewProgram(model)
	if _, err := prog.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "lazygcp: %v\n", err)
		os.Exit(1)
	}
}
