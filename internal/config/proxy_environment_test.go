package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDeploymentNetworkPolicy(t *testing.T) {
	old := DeploymentBranch
	t.Cleanup(func() { DeploymentBranch = old })
	DeploymentBranch = ""
	root := t.TempDir()
	if deploymentUsesDirectNetwork(root, "https://posta.rocks", false, "") {
		t.Fatal("production proxy routing disabled")
	}
	for _, site := range []string{"", "http://localhost/posta", "http://127.0.0.1:8090", "http://[::1]:8090", "http://posta.local"} {
		if !deploymentUsesDirectNetwork(root, site, false, "") {
			t.Fatalf("local site %s uses proxies", site)
		}
	}
	if !deploymentUsesDirectNetwork(root, "https://posta.rocks", true, "") || !deploymentUsesDirectNetwork(root, "https://posta.rocks", false, "direct") {
		t.Fatal("explicit direct policy ignored")
	}
	if err := os.Mkdir(filepath.Join(root, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "HEAD"), []byte("ref: refs/heads/development\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if !deploymentUsesDirectNetwork(root, "https://posta.rocks", false, "") {
		t.Fatal("development checkout uses proxies")
	}
	DeploymentBranch = "development"
	if !deploymentUsesDirectNetwork(t.TempDir(), "https://posta.rocks", false, "") {
		t.Fatal("development binary uses proxies")
	}
}
