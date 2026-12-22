package auth

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/cloudresourcemanager/v1"
	"google.golang.org/api/option"
)

const cloudPlatformScope = "https://www.googleapis.com/auth/cloud-platform"

// ProjectInfo summarizes a GCP project for the project switcher.
type ProjectInfo struct {
	ID         string
	Name       string
	ConfigName string // non-empty if linked to a local gcloud configuration
	Source     string // "gcloud" or "api"
}

// ClientFactory caches oauth2 token sources per gcloud configuration so reads never
// repeatedly shell out to gcloud.
type ClientFactory struct {
	mu      sync.Mutex
	sources map[string]oauth2.TokenSource
}

func NewClientFactory() *ClientFactory {
	return &ClientFactory{
		sources: make(map[string]oauth2.TokenSource),
	}
}

// Options returns Google API client options bound to the given Scope.
func (f *ClientFactory) Options(ctx context.Context, scope Scope) ([]option.ClientOption, error) {
	ts, err := f.tokenSource(ctx, scope)
	if err != nil {
		return nil, err
	}
	opts := []option.ClientOption{
		option.WithTokenSource(ts),
	}
	if scope.Project != "" {
		opts = append(opts, option.WithQuotaProject(scope.Project))
	}
	return opts, nil
}

func (f *ClientFactory) tokenSource(ctx context.Context, scope Scope) (oauth2.TokenSource, error) {
	key := scope.ConfigName + "|" + scope.Account + "|" + scope.ImpersonateSA
	f.mu.Lock()
	if ts, ok := f.sources[key]; ok {
		f.mu.Unlock()
		return ts, nil
	}
	f.mu.Unlock()

	var base oauth2.TokenSource

	// Prefer gcloud CLI token when a specific named configuration, account, or impersonation is active,
	// or when ADC is unavailable. Tokens are cached in-memory for ~45 minutes.
	useADC := scope.ImpersonateSA == "" && scope.ConfigName == "" && scope.Account == ""
	if useADC {
		if creds, err := google.FindDefaultCredentials(ctx, cloudPlatformScope); err == nil && creds.TokenSource != nil {
			base = creds.TokenSource
		}
	}
	if base == nil {
		// Check if gcloud binary exists; if not, fall back to ADC anyway.
		if _, err := exec.LookPath("gcloud"); err == nil {
			base = &gcloudCLITokenSource{
				configName:    scope.ConfigName,
				account:       scope.Account,
				impersonateSA: scope.ImpersonateSA,
			}
		} else {
			creds, err := google.FindDefaultCredentials(ctx, cloudPlatformScope)
			if err != nil {
				return nil, fmt.Errorf("no GCP credentials found (install gcloud or run `gcloud auth application-default login`): %w", err)
			}
			base = creds.TokenSource
		}
	}

	// Reuse token until 5 minutes before expiry to avoid redundant gcloud invocations.
	reused := oauth2.ReuseTokenSourceWithExpiry(nil, base, 5*time.Minute)

	f.mu.Lock()
	f.sources[key] = reused
	f.mu.Unlock()
	return reused, nil
}

// Reset clears cached token sources (e.g., after re-authenticating or switching configs).
func (f *ClientFactory) Reset() {
	f.mu.Lock()
	f.sources = make(map[string]oauth2.TokenSource)
	f.mu.Unlock()
}

type gcloudCLITokenSource struct {
	configName    string
	account       string
	impersonateSA string
}

func (g *gcloudCLITokenSource) Token() (*oauth2.Token, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	args := []string{"auth", "print-access-token"}
	if g.configName != "" {
		args = append(args, "--configuration="+g.configName)
	}
	if g.impersonateSA != "" {
		args = append(args, "--impersonate-service-account="+g.impersonateSA)
	} else if g.account != "" {
		args = append(args, "--account="+g.account)
	}

	cmd := exec.CommandContext(ctx, "gcloud", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("gcloud auth print-access-token failed: %s", msg)
	}

	tok := strings.TrimSpace(stdout.String())
	if tok == "" {
		return nil, fmt.Errorf("gcloud returned empty access token; run `gcloud auth login`")
	}
	return &oauth2.Token{
		AccessToken: tok,
		TokenType:   "Bearer",
		Expiry:      time.Now().Add(45 * time.Minute),
	}, nil
}

// ListProjects merges local gcloud configuration projects with live Cloud Resource Manager API projects.
func (f *ClientFactory) ListProjects(ctx context.Context, scope Scope, configs []GcloudConfig) ([]ProjectInfo, error) {
	seen := make(map[string]ProjectInfo)
	for _, cfg := range configs {
		if cfg.Project == "" {
			continue
		}
		if _, ok := seen[cfg.Project]; !ok {
			seen[cfg.Project] = ProjectInfo{
				ID:         cfg.Project,
				Name:       cfg.Project,
				ConfigName: cfg.Name,
				Source:     "gcloud",
			}
		}
	}

	opts, err := f.Options(ctx, scope)
	var apiErr error
	if err == nil {
		svc, svcErr := cloudresourcemanager.NewService(ctx, opts...)
		if svcErr == nil {
			req := svc.Projects.List().Filter("lifecycleState:ACTIVE").PageSize(200)
			if err := req.Pages(ctx, func(resp *cloudresourcemanager.ListProjectsResponse) error {
				for _, p := range resp.Projects {
					if existing, ok := seen[p.ProjectId]; ok {
						if p.Name != "" {
							existing.Name = p.Name
						}
						seen[p.ProjectId] = existing
					} else {
						seen[p.ProjectId] = ProjectInfo{
							ID:     p.ProjectId,
							Name:   p.Name,
							Source: "api",
						}
					}
				}
				return nil
			}); err != nil {
				apiErr = err
			}
		} else {
			apiErr = svcErr
		}
	} else {
		apiErr = err
	}

	out := make([]ProjectInfo, 0, len(seen))
	for _, p := range seen {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if (out[i].ConfigName != "") != (out[j].ConfigName != "") {
			return out[i].ConfigName != ""
		}
		return out[i].ID < out[j].ID
	})
	if len(out) == 0 && apiErr != nil {
		return nil, apiErr
	}
	return out, nil
}
