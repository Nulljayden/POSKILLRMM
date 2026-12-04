// Command poskill-agent is the PoskillRMM device agent.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/nulljayden/poskillrmm/internal/agent"
)

func usage() {
	fmt.Fprintf(os.Stderr, `PoskillRMM agent %s (%s/%s)

Usage:
  poskill-agent install   [--server URL] [--fallback URL,URL] [--token TOKEN] [--pin SHA256] [--transport auto|wss|https] [--disable feat,feat]
  poskill-agent uninstall [--keep-config]
  poskill-agent run                      run in the foreground (used by the service)
  poskill-agent status                   show configuration
  poskill-agent features                 list compiled-in features
  poskill-agent connect [--server URL --api-token TOKEN] [--save]   open saved web pages at 127.0.0.1:<port> on THIS computer
  poskill-agent tunnel --server URL --api-token TOKEN --device ID --target HOST:PORT [--listen 127.0.0.1:PORT] [--pin SHA256]
  poskill-agent version
`, agent.Version, runtime.GOOS, runtime.GOARCH)
}

func main() {
	if len(os.Args) < 2 {
		// started by the Windows SCM without args, or by a user double-click
		if agent.RunAsService(runAgent) {
			return
		}
		// Connector download (server embedded, no enrollment token): double-click
		// starts the web-page connector, asking for an API token the first time.
		if agent.EmbeddedServer != "" && agent.EmbeddedToken == "" {
			cc := agent.LoadConnectorConfig()
			if cc.Server == "" {
				cc.Server = agent.EmbeddedServer
			}
			if cc.Pin == "" {
				cc.Pin = agent.EmbeddedPin
			}
			if cc.APIToken == "" {
				fmt.Printf("PoskillRMM web-page connector for %s\nCreate an API token in PoskillRMM (Profile -> API tokens) and paste it here: ", cc.Server)
				var t string
				fmt.Scanln(&t)
				cc.APIToken = strings.TrimSpace(t)
				if cc.APIToken == "" {
					fatal("no token given")
				}
				cc.Save()
			}
			if err := agent.RunConnector(cc); err != nil {
				if strings.Contains(err.Error(), "401") {
					cc.APIToken = "" // bad / revoked token: ask again next time
					cc.Save()
				}
				fmt.Println("error:", err, "\nPress Enter to exit.")
				fmt.Scanln()
			}
			return
		}
		usage()
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	switch cmd {
	case "run":
		setupLogging()
		if agent.RunAsService(runAgent) {
			return
		}
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		runAgent(ctx)
	case "install":
		fs := flag.NewFlagSet("install", flag.ExitOnError)
		server := fs.String("server", agent.EmbeddedServer, "server URL (https://...)")
		token := fs.String("token", agent.EmbeddedToken, "enrollment token")
		pin := fs.String("pin", agent.EmbeddedPin, "server certificate SHA-256 fingerprint (for self-signed certificates)")
		transport := fs.String("transport", "auto", "auto | wss | https")
		fallback := fs.String("fallback", agent.EmbeddedFallback, "comma-separated fallback server URLs, e.g. https://192.168.1.10:30725")
		disable := fs.String("disable", agent.EmbeddedDisabled, "comma-separated features to hard-disable locally")
		fs.Parse(args)
		if *server == "" {
			fatal("--server is required")
		}
		cfg, err := agent.LoadConfig()
		if err != nil || cfg.Server != strings.TrimRight(*server, "/") || *token != "" && cfg.DeviceID == "" {
			cfg = &agent.Config{}
		}
		cfg.Server = strings.TrimRight(*server, "/")
		cfg.CertPin = *pin
		cfg.Transport = *transport
		cfg.Fallbacks = splitList(*fallback)
		cfg.DisabledFeatures = splitList(*disable)
		if cfg.DeviceID == "" {
			if *token == "" {
				fatal("--token is required for a new installation")
			}
			cfg.EnrollToken = *token
		}
		if err := cfg.Save(); err != nil {
			fatal("save config: %v", err)
		}
		if cfg.DeviceID == "" {
			a := agent.New(cfg)
			if err := a.Enroll(); err != nil {
				fatal("%v", err)
			}
			fmt.Printf("Enrolled as device %s\n", cfg.DeviceID)
		}
		if err := agent.InstallService(); err != nil {
			fatal("install service: %v", err)
		}
		fmt.Println("PoskillRMM agent installed and running.")
	case "uninstall":
		fs := flag.NewFlagSet("uninstall", flag.ExitOnError)
		keep := fs.Bool("keep-config", false, "keep configuration / device identity")
		fs.Parse(args)
		if err := agent.Uninstall(!*keep); err != nil {
			fatal("%v", err)
		}
		fmt.Println("PoskillRMM agent removed.")
	case "status":
		cfg, err := agent.LoadConfig()
		if err != nil {
			fatal("not configured: %v", err)
		}
		fmt.Printf("Config:    %s\nServer:    %s %v\nDevice ID: %s\nTransport: %s\nPinned:    %v\nDisabled:  %v\nFeatures:  %v\n",
			agent.ConfigPath(), cfg.Server, cfg.Fallbacks, cfg.DeviceID, cfg.Transport, cfg.CertPin != "", cfg.DisabledFeatures, agent.CompiledFeatures())
	case "features":
		fmt.Println(strings.Join(agent.CompiledFeatures(), "\n"))
	case "tunnel":
		fs := flag.NewFlagSet("tunnel", flag.ExitOnError)
		server := fs.String("server", agent.EmbeddedServer, "server URL")
		tok := fs.String("api-token", os.Getenv("POSKILL_API_TOKEN"), "personal API token (or $POSKILL_API_TOKEN)")
		pin := fs.String("pin", agent.EmbeddedPin, "server certificate fingerprint")
		dev := fs.String("device", "", "device ID")
		target := fs.String("target", "127.0.0.1:3389", "host:port as seen from the device")
		listen := fs.String("listen", "127.0.0.1:0", "local listen address")
		fs.Parse(args)
		if *dev == "" || *tok == "" {
			fatal("--device and --api-token are required")
		}
		log.Fatal(agent.TunnelClient(*server, *tok, *pin, *dev, *target, *listen))
	case "connect":
		cc := agent.LoadConnectorConfig()
		fs := flag.NewFlagSet("connect", flag.ExitOnError)
		server := fs.String("server", firstNonEmpty(cc.Server, agent.EmbeddedServer), "PoskillRMM server URL")
		tok := fs.String("api-token", firstNonEmpty(os.Getenv("POSKILL_API_TOKEN"), cc.APIToken), "personal API token (Profile -> API tokens)")
		pin := fs.String("pin", firstNonEmpty(cc.Pin, agent.EmbeddedPin), "server certificate fingerprint (self-signed servers)")
		bind := fs.String("bind", firstNonEmpty(cc.Bind, "127.0.0.1"), "local address to listen on")
		save := fs.Bool("save", false, "remember these settings so next time 'poskill-agent connect' is enough")
		fs.Parse(args)
		if *server == "" || *tok == "" {
			fatal("--server and --api-token are required (create a token under Profile -> API tokens)")
		}
		cc = &agent.ConnectorConfig{Server: strings.TrimRight(*server, "/"), APIToken: *tok, Pin: *pin, Bind: *bind}
		if *save {
			if err := cc.Save(); err != nil {
				fatal("save: %v", err)
			}
			fmt.Println("Saved to", agent.ConnectorConfigPath())
		}
		log.Fatal(agent.RunConnector(cc))
	case "version", "--version", "-v":
		fmt.Printf("%s %s/%s\n", agent.Version, runtime.GOOS, runtime.GOARCH)
	default:
		usage()
		os.Exit(2)
	}
}

func runAgent(ctx context.Context) {
	cfg, err := agent.LoadConfig()
	if err != nil {
		if agent.EmbeddedServer != "" && agent.EmbeddedToken != "" {
			cfg = &agent.Config{Server: agent.EmbeddedServer, Fallbacks: splitList(agent.EmbeddedFallback), EnrollToken: agent.EmbeddedToken, CertPin: agent.EmbeddedPin, DisabledFeatures: splitList(agent.EmbeddedDisabled)}
			cfg.Save()
		} else {
			log.Fatalf("no configuration at %s: run 'poskill-agent install' first", agent.ConfigPath())
		}
	}
	log.Printf("PoskillRMM agent %s starting (features: %v)", agent.Version, agent.CompiledFeatures())
	agent.New(cfg).Run(ctx)
}

func setupLogging() {
	if runtime.GOOS == "windows" {
		os.MkdirAll(agent.ConfigDir(), 0o700)
		p := filepath.Join(agent.ConfigDir(), "agent.log")
		if st, err := os.Stat(p); err == nil && st.Size() > 10<<20 {
			os.Rename(p, p+".1")
		}
		if f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			log.SetOutput(io.MultiWriter(os.Stderr, f))
		}
	}
}

func splitList(s string) []string {
	var out []string
	for _, x := range strings.Split(s, ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

func fatal(f string, a ...any) {
	fmt.Fprintf(os.Stderr, "error: "+f+"\n", a...)
	os.Exit(1)
}

func firstNonEmpty(v ...string) string {
	for _, x := range v {
		if x != "" {
			return x
		}
	}
	return ""
}
