package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/sunliang711/mailserver/internal/app"
	"github.com/sunliang711/mailserver/internal/config"
	"github.com/sunliang711/mailserver/internal/healthcheck"
)

var version = "dev"

func main() {
	configPath := flag.String("config", "", "path to config.yaml")
	port := flag.String("port", "", "override listen port (e.g. 3000)")
	dataDir := flag.String("data-dir", "", "override data directory (default ./data)")
	masterKey := flag.String("master-key", "", "override 32-byte master key (64 hex chars or base64)")
	basePath := flag.String("base-path", "", "override URL base path prefix (e.g. /api/mail)")
	resetAdmin := flag.Bool("reset-admin", false, "reset admin password to a temporary password on startup")
	checkHealth := flag.Bool("healthcheck", false, "check the configured local HTTP server and exit")
	args := os.Args[1:]
	// Docker 探针沿用主进程参数，确保命令行覆盖与服务启动时一致。
	if len(args) == 1 && args[0] == "--healthcheck" {
		serverArgs, err := healthcheck.ContainerArgs()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Health check failed: %v\n", err)
			os.Exit(1)
		}
		args = append(serverArgs, args...)
	}
	if err := flag.CommandLine.Parse(args); err != nil {
		os.Exit(2)
	}

	overrides := map[string]string{}
	if *port != "" {
		overrides["port"] = *port
	}
	if *dataDir != "" {
		overrides["data-dir"] = *dataDir
	}
	if *masterKey != "" {
		overrides["master-key"] = *masterKey
	}
	if *basePath != "" {
		overrides["base-path"] = *basePath
	}
	if *resetAdmin {
		overrides["reset-admin"] = "true"
	}

	if *checkHealth {
		cfg, err := config.Load(*configPath, overrides)
		if err == nil {
			err = healthcheck.Run(cfg)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "Health check failed: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if *configPath == "" && len(overrides) == 0 && len(os.Args) == 1 {
		app.NewWithBootstrap("", nil, version).Run()
		return
	}
	app.NewWithBootstrap(*configPath, overrides, version).Run()
}
