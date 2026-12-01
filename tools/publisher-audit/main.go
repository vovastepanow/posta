// Read actual publisher search results and recent posts; no editorial AI or admission.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"posta/internal/config"
	"posta/internal/jx"
	"posta/internal/posta"
)

func main() {
	if len(os.Args) != 3 && !(len(os.Args) == 5 && os.Args[1] == "--replay") && !(len(os.Args) == 4 && (os.Args[1] == "--search" || os.Args[1] == "--capture")) {
		fmt.Fprintln(os.Stderr, "usage: publisher-audit TOPIC FACET")
		os.Exit(2)
	}
	timeout := 6 * time.Minute
	localModel := os.Getenv("POSTA_PUBLISHER_AUDIT_OLLAMA")
	if localModel != "" {
		timeout = 2 * time.Hour
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cfg := config.LoadServer()
	cfg.ClickHouse = ""
	a, err := posta.NewDiscoveryAudit(ctx, cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "application configuration unavailable")
		os.Exit(1)
	}
	defer a.Close()
	if localModel != "" {
		if err := a.UsePublisherAuditOllama(ctx, localModel); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	if len(os.Args) == 5 && os.Args[1] == "--replay" {
		raw, err := os.ReadFile(os.Args[4])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		var feeds []jx.M
		if err = json.Unmarshal(raw, &feeds); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		result, err := a.PublisherRetrievalReplay(ctx, os.Args[2], os.Args[3], feeds)
		if err != nil {
			result["error"] = err.Error()
		}
		_ = json.NewEncoder(os.Stdout).Encode(result)
		return
	}
	if len(os.Args) == 4 && (os.Args[1] == "--search" || os.Args[1] == "--capture") {
		result, err := a.PublisherLiveRetrievalAudit(ctx, os.Args[2], os.Args[3], os.Args[1] == "--capture")
		if err != nil {
			result["error"] = err.Error()
		}
		_ = json.NewEncoder(os.Stdout).Encode(result)
		return
	}
	result, err := a.PublisherQualityAudit(ctx, os.Args[1], os.Args[2])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	out := json.NewEncoder(os.Stdout)
	out.SetIndent("", "  ")
	_ = out.Encode(result)
}
