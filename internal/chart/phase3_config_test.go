package chart

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	sigsyaml "sigs.k8s.io/yaml"
)

// TestLeaderElectionRBACIsMinimal guards L-5: leader election only needs
// coordinate leases (get/create/update) and event creation, not ConfigMap
// access or full Lease CRUD.
func TestLeaderElectionRBACIsMinimal(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRoot(t), "config", "rbac", "leader_election_role.yaml"))
	if err != nil {
		t.Fatalf("read leader_election_role.yaml: %v", err)
	}
	var role struct {
		Rules []struct {
			APIGroups []string `yaml:"apiGroups"`
			Resources []string `yaml:"resources"`
			Verbs     []string `yaml:"verbs"`
		} `yaml:"rules"`
	}
	if err := sigsyaml.Unmarshal(data, &role); err != nil {
		t.Fatalf("parse leader_election_role.yaml: %v", err)
	}
	foundLease := false
	for _, rule := range role.Rules {
		for _, res := range rule.Resources {
			if res == "configmaps" {
				t.Error("leader election role must not grant ConfigMap privileges")
			}
			if res == "leases" {
				foundLease = true
				want := map[string]bool{"get": true, "create": true, "update": true}
				for _, verb := range rule.Verbs {
					if !want[verb] {
						t.Errorf("leader election lease verb %q is broader than required (get/create/update)", verb)
					}
				}
				for v := range want {
					ok := false
					for _, verb := range rule.Verbs {
						if verb == v {
							ok = true
						}
					}
					if !ok {
						t.Errorf("leader election lease rule missing required verb %q", v)
					}
				}
			}
		}
	}
	if !foundLease {
		t.Error("leader election role missing leases rule")
	}

	// Helm chart leader-election role rules must stay in parity.
	valuesData, err := os.ReadFile(filepath.Join(chartDir(t), "values.yaml"))
	if err != nil {
		t.Fatalf("read values.yaml: %v", err)
	}
	var values struct {
		Roles []struct {
			Name  string `yaml:"name"`
			Rules []struct {
				Resources []string `yaml:"resources"`
				Verbs     []string `yaml:"verbs"`
			} `yaml:"rules"`
		} `yaml:"roles"`
	}
	if err := sigsyaml.Unmarshal(valuesData, &values); err != nil {
		t.Fatalf("parse values.yaml: %v", err)
	}
	foundHelm := false
	for _, role := range values.Roles {
		if role.Name != "leader-election-role" {
			continue
		}
		foundHelm = true
		for _, rule := range role.Rules {
			for _, res := range rule.Resources {
				if res == "configmaps" {
					t.Error("Helm leader-election-role must not grant ConfigMap privileges")
				}
				if res == "leases" {
					for _, verb := range rule.Verbs {
						if verb != "get" && verb != "create" && verb != "update" {
							t.Errorf("Helm leader-election-role lease verb %q is broader than required", verb)
						}
					}
				}
			}
		}
	}
	if !foundHelm {
		t.Error("values.yaml missing leader-election-role")
	}
}

// TestServiceMonitorVerifiesTLS guards M-9: the Prometheus ServiceMonitor
// must not combine bearer-token scraping with insecureSkipVerify.
func TestServiceMonitorVerifiesTLS(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRoot(t), "config", "prometheus", "monitor.yaml"))
	if err != nil {
		t.Fatalf("read monitor.yaml: %v", err)
	}
	text := string(data)
	if strings.Contains(text, "insecureSkipVerify: true") {
		t.Error("ServiceMonitor must not disable TLS verification while sending a bearer token")
	}
	for _, want := range []string{"caFile:", "serverName:", "scheme: https"} {
		if !strings.Contains(text, want) {
			t.Errorf("ServiceMonitor missing secure TLS setting %q", want)
		}
	}
}
